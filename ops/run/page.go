package run

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"loadedmile/ops/alert"
	"loadedmile/ops/backup"
	"loadedmile/ops/disk"
	"loadedmile/ops/pg"
)

// Status is everything the page shows. It never holds patient data.
type Status struct {
	Overall  string         `json:"overall"` // good, look, bad
	Headline string         `json:"headline"`
	At       time.Time      `json:"at"`
	Since    time.Time      `json:"since"`
	Testing  bool           `json:"testing"`
	Version  string         `json:"version"`
	Previous string         `json:"previous,omitempty"`
	Doing    string         `json:"doing,omitempty"`
	KeysMade time.Time      `json:"keysMade,omitzero"` // when the parts last got new passwords and keys
	Database string         `json:"database"`
	DBStarts int            `json:"databaseRestarts"`
	Parts    []PartStatus   `json:"parts"`
	Sites    []Site         `json:"sites,omitempty"`
	Missing  []Missing      `json:"notRunning"`
	Commands []string       `json:"commands,omitempty"` // parts that are run when needed
	Room     disk.Room      `json:"disk"`
	Backup   *Attempt       `json:"backup"`
	Backups  int            `json:"backups"`
	Second   *Attempt       `json:"backupCopy,omitempty"`
	Test     *backup.Result `json:"restoreTest"`
	Updates  []Update       `json:"updates"`
	Open     []alert.Alert  `json:"open"`
	Recent   []alert.Alert  `json:"recent"`
	AlertsTo []string       `json:"alertsTo"`
	AlertsNo string         `json:"alertTrouble,omitempty"`
	Hidden   int            `json:"hiddenFromLogs"`
}

// PartStatus is one running program.
type PartStatus struct {
	Name     string    `json:"name"`
	State    State     `json:"state"`
	Why      string    `json:"why,omitempty"`
	Since    time.Time `json:"since"`
	Restarts int       `json:"restarts"`
	Page     string    `json:"page,omitempty"`
	Checked  string    `json:"checked"`
	Pid      int       `json:"pid,omitempty"`
}

// Missing is a folder or program that is not running, and why.
type Missing struct{ Name, Why string }

// Status collects the state of everything.
func (r *Runner) Status() Status {
	list, _ := r.store.List()
	s := Status{At: time.Now(), Since: r.started, Testing: r.Testing, Open: r.desk.Open(), Recent: r.desk.Recent(12), AlertsTo: r.desk.Senders(), AlertsNo: r.desk.Trouble(), Backups: len(list), Parts: []PartStatus{}}
	r.mu.Lock()
	defer r.mu.Unlock()
	s.KeysMade, s.Version, s.Previous, s.Doing, s.DBStarts, s.Room, s.Backup, s.Second, s.Updates, s.Hidden = r.st.KeysAt, r.st.Current, r.st.Previous, r.doing, r.rests, r.room, r.st.Backup, r.st.Second, slices.Clone(r.st.Updates), r.hidden
	s.Sites = slices.Clone(r.doors)
	s.Database = "working"
	if r.dbWhy != "" {
		s.Database = r.dbWhy
	}
	if len(r.st.Tests) > 0 {
		s.Test = &r.st.Tests[0]
	}
	var bad, slow []string
	for _, u := range r.units {
		u.mu.Lock()
		p := PartStatus{Name: u.Name, State: u.state, Why: u.why, Since: u.since, Restarts: u.restarts, Pid: u.pid, Checked: "process only"}
		if !u.Worker && !u.bare {
			p.Page = fmt.Sprintf("http://127.0.0.1:%d/", u.port)
			p.Checked = "page"
		}
		u.mu.Unlock()
		switch p.State {
		case Down:
			bad = append(bad, p.Name)
		case Starting, Unwell:
			slow = append(slow, p.Name)
		}
		s.Parts = append(s.Parts, p)
	}
	for _, p := range r.found {
		if p.Command && r.broken[p.Name] == "" {
			s.Commands = append(s.Commands, p.Name)
		}
		if p.Problem != "" {
			s.Missing = append(s.Missing, Missing{p.Name, p.Problem})
		}
	}
	for name, why := range r.broken {
		s.Missing = append(s.Missing, Missing{name, why})
		bad = append(bad, name)
	}
	slices.SortFunc(s.Missing, func(a, b Missing) int { return strings.Compare(a.Name, b.Name) })
	switch {
	case s.Database != "working":
		s.Overall, s.Headline = "bad", "The database is "+s.Database
	case len(bad) > 0:
		s.Overall, s.Headline = "bad", strings.Join(bad, " and ")+map[bool]string{true: " needs a person", false: " need a person"}[len(bad) == 1]
	case slices.ContainsFunc(s.Open, func(a alert.Alert) bool { return a.Level == alert.Critical }):
		s.Overall, s.Headline = "bad", s.Open[slices.IndexFunc(s.Open, func(a alert.Alert) bool { return a.Level == alert.Critical })].Title
	case len(slow) > 0:
		s.Overall, s.Headline = "look", strings.Join(slow, " and ")+" "+map[bool]string{true: "is", false: "are"}[len(slow) == 1]+" starting"
	case len(s.Open) > 0:
		s.Overall, s.Headline = "look", s.Open[0].Title
	case s.AlertsNo != "":
		s.Overall, s.Headline = "look", "Alerts are not getting through"
	case len(s.Parts) == 0:
		s.Overall, s.Headline = "look", "No parts are installed yet"
	default:
		s.Overall, s.Headline = "good", "Everything is working"
	}
	return s
}

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Funcs(template.FuncMap{
	"ago": func(t time.Time) string {
		if t.IsZero() {
			return "never"
		}
		switch d := time.Since(t); {
		case d < time.Minute:
			return "just now"
		case d < time.Hour:
			return count(int(d.Minutes()), "minute") + " ago"
		case d < 48*time.Hour:
			return count(int(d.Hours()), "hour") + " ago"
		default:
			return count(int(d.Hours()/24), "day") + " ago"
		}
	},
	"clock": func(t time.Time) string { return t.Local().Format("Jan 2, 3:04 PM") },
	"iso":   func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
	"gb": func(n int64) string {
		if n < 1<<30 {
			return fmt.Sprintf("%d MB", n>>20)
		}
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	},
	"used":  func(r disk.Room) int { return int(100 * (1 - r.Share())) },
	"count": count,
	"join":  strings.Join,
	"class": func(s State) string {
		return map[State]string{Well: "ok", Starting: "wait", Unwell: "wait", Down: "bad", Broken: "bad", Stopped: ""}[s]
	},
}).Parse(pageHTML))

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// Control is where a second copy of this program finds the first.
type Control struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
}

// Listen opens the status page. It only accepts addresses on this computer,
// because the page has no sign-in of its own.
func (r *Runner) Listen() (string, error) {
	host, _, err := net.SplitHostPort(r.Page)
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", errors.New("the status page only opens on this computer (127.0.0.1). Put a sign-in in front of it to share it")
	}
	l, err := net.Listen("tcp", r.Page)
	if err != nil {
		return "", fmt.Errorf("the status page could not open on %s; another copy may be running: %w", r.Page, err)
	}
	token, err := pg.Secret(r.path("secrets", "control.secret"))
	if err != nil {
		return "", err
	}
	addr := l.Addr().String()
	b, _ := json.Marshal(Control{addr, token})
	if err := os.WriteFile(r.path("control.json"), b, 0o600); err != nil {
		return "", err
	}
	srv := &http.Server{Handler: r.handler(addr, token), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(l) }()
	context.AfterFunc(r.ctx, func() { _ = srv.Close(); _ = os.Remove(r.path("control.json")) })
	return "http://" + addr, nil
}

func (r *Runner) handler(addr, token string) http.Handler {
	_, port, _ := net.SplitHostPort(addr)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = page.Execute(w, r.Status())
	})
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, _ *http.Request) {
		s := r.Status()
		w.Header().Set("Content-Type", "application/json")
		if s.Overall == "bad" {
			w.WriteHeader(http.StatusServiceUnavailable) // so an outside monitor notices
		}
		e := json.NewEncoder(w)
		e.SetIndent("", " ")
		_ = e.Encode(s)
	})
	mux.HandleFunc("POST /do/{what}", func(w http.ResponseWriter, req *http.Request) {
		if subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		arg := req.URL.Query().Get("arg")
		// The work goes on even if the person closes the window that asked for it.
		var err error
		switch req.PathValue("what") {
		case "update":
			_, err = r.Update(r.ctx, arg)
		case "backup":
			_, err = r.Backup(r.ctx, "by-hand")
		case "restore-test":
			if res := r.TestRestore(r.ctx, arg); !res.OK {
				err = errors.New(res.Error)
			}
		case "restore":
			err = r.Restore(r.ctx, arg)
		case "new-keys":
			err = r.NewKeys(r.ctx)
		default:
			http.NotFound(w, req)
			return
		}
		if err != nil {
			http.Error(w, plain(err), http.StatusConflict)
			return
		}
		_, _ = w.Write([]byte("Done\n"))
	})
	mux.HandleFunc("POST /run/{part}", func(w http.ResponseWriter, req *http.Request) {
		if subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		var args []string
		if err := json.NewDecoder(io.LimitReader(req.Body, 1<<20)).Decode(&args); err != nil {
			http.Error(w, "send a list of words", http.StatusBadRequest)
			return
		}
		out, err := r.Command(req.Context(), req.PathValue("part"), args)
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			if len(out) == 0 {
				out = []byte(plain(err) + "\n")
			}
		}
		_, _ = w.Write(out)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// A web page elsewhere must not be able to read this one through the browser.
		if h, p, err := net.SplitHostPort(req.Host); err != nil || p != port || (h != "127.0.0.1" && h != "localhost" && h != "::1" && h != "[::1]") {
			http.Error(w, "wrong address", http.StatusMisdirectedRequest)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'sha256-"+scriptHash+"'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, req)
	})
}

// scriptHash lets the browser run the page's one script and no other.
var scriptHash = func() string {
	_, s, _ := strings.Cut(pageHTML, "<script>")
	s, _, _ = strings.Cut(s, "</script>")
	h := sha256.Sum256([]byte(s))
	return base64.StdEncoding.EncodeToString(h[:])
}()
