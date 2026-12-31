package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/charting/nemsis"
	"loadedmile/charting/setup"
)

const (
	maxBody  = 16 << 20
	pageSize = 500
)

// Server answers the tablets and the billing software.
type Server struct {
	Store *Store
	Setup *setup.File
	// CheckCommand runs the NEMSIS checker; the file name is added at the end.
	// Empty means exports are reported as not checked.
	CheckCommand []string
	// Access is the shared sign-in part. Without it, the agencies file alone decides who may chart.
	Access *Access

	files map[string]asset
	mu    sync.Mutex
	tries map[string][]time.Time
	stand map[string]standing
}

type asset struct {
	body, zipped []byte
	kind, tag    string
}

// New prepares the tablet app's files. web must hold index.html and the rest.
func New(store *Store, f *setup.File, web fs.FS) (*Server, error) {
	s := &Server{Store: store, Setup: f, files: map[string]asset{}, tries: map[string][]time.Time{}, stand: map[string]standing{}}
	kinds := map[string]string{".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".wasm": "application/wasm",
		".svg": "image/svg+xml", ".png": "image/png", ".woff2": "font/woff2", ".webmanifest": "application/manifest+json", ".txt": "text/plain; charset=utf-8"}
	all := sha256.New()
	var names []string
	err := fs.WalkDir(web, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(path.Base(p), ".") {
			return err
		}
		b, err := fs.ReadFile(web, p)
		if err != nil {
			return err
		}
		if p != "sw.js" {
			names = append(names, "/"+p)
			fmt.Fprintf(all, "%s %d ", p, len(b))
			all.Write(b)
		}
		s.files["/"+p] = asset{body: b, kind: kinds[path.Ext(p)]}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, need := range []string{"/index.html", "/sw.js", "/chart.wasm", "/wasm_exec.js"} {
		if _, ok := s.files[need]; !ok {
			return nil, fmt.Errorf("the tablet app is missing %s; run ./build.sh in the charting folder", need)
		}
	}
	// The service worker names this exact build, so a tablet never mixes files from two versions.
	slices.Sort(names)
	list, _ := json.Marshal(names)
	version := fmt.Sprintf("%x", all.Sum(nil))[:16]
	sw := s.files["/sw.js"]
	sw.body = bytes.Replace(bytes.Replace(sw.body, []byte("__VERSION__"), []byte(version), 1), []byte("__FILES__"), list, 1)
	s.files["/sw.js"] = sw
	for p, a := range s.files {
		if !strings.HasSuffix(p, ".woff2") && !strings.HasSuffix(p, ".png") {
			var b bytes.Buffer
			z, _ := gzip.NewWriterLevel(&b, 9)
			z.Write(a.body)
			z.Close()
			a.zipped = b.Bytes()
		}
		a.tag = fmt.Sprintf(`"%x"`, sha256.Sum256(a.body))[:20] + `"`
		s.files[p] = a
	}
	return s, nil
}

type problem struct {
	status    int
	code, msg string
}

func (p problem) Error() string { return p.msg }

var (
	notSignedIn = problem{401, "sign_in", "Sign in again."}
	letGo       = problem{401, "not_allowed", "You cannot chart now. Ask your manager."}
	notAllowed  = problem{403, "not_allowed", "You do not have access to that."}
	notFound    = problem{404, "not_found", "There is no such chart."}
)

func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	open := func(pattern string, h func(http.ResponseWriter, *http.Request) (any, error)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { answer(w, r, h) })
	}
	signed := func(pattern string, h func(*Person, http.ResponseWriter, *http.Request) (any, error)) {
		open(pattern, func(w http.ResponseWriter, r *http.Request) (any, error) {
			p, err := s.Store.Session(bearer(r))
			if err != nil {
				return nil, err
			}
			if p == nil {
				return nil, notSignedIn
			}
			g, err := s.standing(r.Context(), p)
			if err != nil {
				return nil, err
			}
			if !g.may {
				// Someone who was removed may still send what they charted before that.
				if p.Ended = g.ended; r.URL.Path != "/api/v1/sign-out" && (g.ended.IsZero() || r.URL.Path != "/api/v1/sync") {
					return nil, letGo
				}
			}
			if a := r.PathValue("agency_id"); a != "" && !slices.Contains(p.AgencyIDs, a) {
				return nil, notAllowed
			}
			return h(p, w, r)
		})
	}
	open("GET /api/v1/hello", s.hello)
	open("POST /api/v1/sign-in", s.signIn)
	signed("POST /api/v1/sign-out", func(_ *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]bool{"signed_out": true}, s.Store.SignOut(bearer(r))
	})
	signed("POST /api/v1/sync", s.sync)
	signed("GET /api/v1/agencies/{agency_id}/trips", s.trips)
	signed("GET /api/v1/agencies/{agency_id}/trips/{trip_id}", s.trip)
	signed("GET /api/v1/agencies/{agency_id}/trips/{trip_id}/history", s.history)
	signed("GET /api/v1/agencies/{agency_id}/trips/{trip_id}/nemsis", s.export)
	signed("GET /api/v1/agencies/{agency_id}/trips/{trip_id}/nemsis/check", s.check)
	signed("GET /api/v1/agencies/{agency_id}/refused", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.Store.Refused(r.PathValue("agency_id"))
		return map[string]any{"agency_id": r.PathValue("agency_id"), "refused": list}, err
	})
	open("/api/", func(http.ResponseWriter, *http.Request) (any, error) {
		return nil, problem{404, "not_found", "There is no such address."}
	})
	m.HandleFunc("/", s.file)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		m.ServeHTTP(w, r)
	})
}

func bearer(r *http.Request) string {
	t, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return t
}

func answer(w http.ResponseWriter, r *http.Request, h func(http.ResponseWriter, *http.Request) (any, error)) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	v, err := h(w, r)
	var p problem
	if err != nil && !errors.As(err, &p) {
		log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
		p = problem{500, "server_error", "Something went wrong on the server. Nothing you sent was lost from your tablet."}
	}
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(p.status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": p.code, "message": p.msg}})
		return
	}
	if v == nil {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var out io.Writer = w
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		defer z.Close()
		out = z
	}
	json.NewEncoder(out).Encode(v)
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := r.URL.Path
	if p == "/" {
		p = "/index.html"
	}
	a, ok := s.files[p]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", a.kind)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", a.tag)
	w.Header().Set("Vary", "Accept-Encoding")
	body := a.body
	if a.zipped != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		body = a.zipped
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

func (s *Server) hello(_ http.ResponseWriter, _ *http.Request) (any, error) {
	return map[string]any{"app": "loaded-mile-charting", "version": nemsis.SoftwareVersion, "sample": s.Setup.Sample, "server_time": s.Store.Now().UTC().Format(time.RFC3339)}, nil
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return problem{413, "too_big", "That is too much at once. Send fewer entries."}
		}
		return problem{400, "bad_json", "The request is not valid JSON."}
	}
	return nil
}

func (s *Server) signIn(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		UserID   string `json:"user_id"`
		PIN      string `json:"pin"`
		DeviceID string `json:"device_id"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.UserID = strings.ToUpper(strings.TrimSpace(in.UserID))
	if !chart.GoodID(in.DeviceID) || !chart.GoodID(in.UserID) || in.PIN == "" {
		return nil, problem{400, "missing", "Enter your crew ID and PIN."}
	}
	if !s.mayTry(in.UserID) {
		return nil, problem{429, "wait", "Too many tries. Wait one minute."}
	}
	p, err := s.Store.Who(in.UserID, in.PIN)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, problem{401, "wrong", "That crew ID and PIN do not match."}
	}
	if g, err := s.standing(r.Context(), p); err != nil {
		return nil, err
	} else if !g.may {
		return nil, letGo
	}
	token, expires, err := s.Store.Begin(p, in.DeviceID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	delete(s.tries, in.UserID)
	s.mu.Unlock()
	agencies := []setup.Agency{}
	for _, id := range p.AgencyIDs {
		agencies = append(agencies, *s.Setup.Agency(id))
	}
	return map[string]any{"token": token, "expires_at": expires.Format(time.RFC3339), "user": p, "agencies": agencies, "areas": s.Setup.Areas, "server_time": s.Store.Now().UTC().Format(time.RFC3339)}, nil
}

// mayTry allows five PIN attempts a minute for each user ID.
func (s *Server) mayTry(user string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Store.Now()
	if len(s.tries) > 10000 {
		s.tries = map[string][]time.Time{}
	}
	keep := slices.DeleteFunc(s.tries[user], func(t time.Time) bool { return now.Sub(t) > time.Minute })
	if len(keep) >= 5 {
		s.tries[user] = keep
		return false
	}
	s.tries[user] = append(keep, now)
	return true
}

type syncIn struct {
	DeviceTime string            `json:"device_time"`
	Events     []json.RawMessage `json:"events"`
	Pull       []struct {
		AgencyID string `json:"agency_id"`
		TripID   string `json:"trip_id"`
		After    int64  `json:"after"`
	} `json:"pull"`
}

// sync saves what the tablet sends, then returns what it has not seen.
func (s *Server) sync(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
	if p.Role != "crew" {
		return nil, notAllowed
	}
	var in syncIn
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if len(in.Events) > 1000 || len(in.Pull) > 500 {
		return nil, problem{413, "too_big", "That is too much at once. Send fewer entries."}
	}
	now := s.Store.Now()
	var offset int64
	if t, err := time.Parse(time.RFC3339, in.DeviceTime); err == nil {
		offset = t.Sub(now).Milliseconds()
	}
	results := []Result{}
	if len(in.Events) > 0 {
		var err error
		if results, err = s.Store.Add(p, in.Events, offset); err != nil {
			return nil, err
		}
	}
	records, more := []chart.Record{}, false
	if !p.Ended.IsZero() {
		in.Pull = nil // nothing goes out to them any more
	}
	for _, q := range in.Pull {
		if !slices.Contains(p.AgencyIDs, q.AgencyID) {
			return nil, notAllowed
		}
		if len(records) >= pageSize {
			more = true
			break
		}
		got, rest, err := s.Store.Records(q.AgencyID, q.TripID, q.After, pageSize)
		if err != nil {
			return nil, err
		}
		if q.After == 0 && len(got) > 0 {
			if err := s.Store.Looked(p, q.AgencyID, q.TripID, "tablet"); err != nil {
				return nil, err
			}
		}
		records, more = append(records, got...), more || rest
	}
	return map[string]any{"server_time": now.UTC().Format(time.RFC3339Nano), "results": results, "records": records, "more": more, "ended": !p.Ended.IsZero()}, nil
}

// load finds a chart and records that someone read it. Billing sees finished charts only.
func (s *Server) load(p *Person, r *http.Request, what string) (*chart.State, error) {
	a, t := r.PathValue("agency_id"), r.PathValue("trip_id")
	st, err := s.Store.Chart(a, t)
	if err != nil {
		return nil, err
	}
	if st == nil || p.Role == "billing" && st.Status != "finished" {
		return nil, notFound
	}
	return st, s.Store.Looked(p, a, t, what)
}

func (s *Server) trips(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after_seq"), 10, 64)
	for _, k := range []string{"from", "to"} {
		if v := q.Get(k); v != "" {
			if _, err := time.Parse("2006-01-02", v); err != nil {
				return nil, problem{400, "bad_date", k + " must be a date such as 2026-12-30."}
			}
		}
	}
	if v := q.Get("status"); v != "" && v != "open" && v != "finished" {
		return nil, problem{400, "bad_status", "status must be open or finished."}
	}
	agency, status := r.PathValue("agency_id"), q.Get("status")
	if p.Role == "billing" {
		if status == "open" {
			return map[string]any{"agency_id": agency, "trips": []any{}}, nil
		}
		status = "finished"
	}
	ids, err := s.Store.Trips(agency, status, after)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	runs := map[string][]string{}
	for _, id := range ids {
		st, err := s.Store.Chart(agency, id)
		if err != nil {
			return nil, err
		}
		if st == nil {
			continue
		}
		d := st.Str("trip/service_date")
		if f := q.Get("from"); f != "" && d < f || q.Get("to") != "" && d > q.Get("to") {
			continue
		}
		run := st.Str("trip/run_number")
		out = append(out, map[string]any{"agency_id": agency, "trip_id": id, "service_date": st.Values["trip/service_date"], "status": st.Status, "run_number": st.Values["trip/run_number"],
			"unit_id": st.Values["trip/unit"], "patient_initials": initials(st), "loaded_miles": st.Miles, "last_seq": st.LastSeq, "needs_review": st.Review(), "same_run_as": []string{}})
		if run != "" {
			runs[d+"|"+run] = append(runs[d+"|"+run], id)
		}
	}
	// Two tablets that both started a chart for one call show up here side by side.
	for _, t := range out {
		if run, ok := t["run_number"].(string); ok {
			d, _ := t["service_date"].(string)
			for _, other := range runs[d+"|"+run] {
				if other != t["trip_id"] {
					t["same_run_as"] = append(t["same_run_as"].([]string), other)
				}
			}
		}
	}
	return map[string]any{"agency_id": agency, "trips": out}, nil
}

func (s *Server) trip(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
	st, err := s.load(p, r, "chart")
	if err != nil {
		return nil, err
	}
	return st.Document(), nil
}

func (s *Server) history(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
	if _, err := s.load(p, r, "history"); err != nil {
		return nil, err
	}
	rec, _, err := s.Store.Records(r.PathValue("agency_id"), r.PathValue("trip_id"), 0, 1<<30)
	return map[string]any{"agency_id": r.PathValue("agency_id"), "trip_id": r.PathValue("trip_id"), "records": rec}, err
}

func (s *Server) xml(p *Person, r *http.Request, what string) ([]byte, error) {
	st, err := s.load(p, r, what)
	if err != nil {
		return nil, err
	}
	if st.Status == "finished" && slices.Contains(st.Review(), "late_entries_waiting") {
		return nil, problem{409, "cannot_export", "Entries that arrived after the chart was finished are waiting for a decision."}
	}
	out, err := nemsis.Export(st, s.Setup.Agency(st.AgencyID))
	if err != nil {
		return nil, problem{409, "cannot_export", strings.ToUpper(err.Error()[:1]) + err.Error()[1:]}
	}
	return out, nil
}

func (s *Server) export(p *Person, w http.ResponseWriter, r *http.Request) (any, error) {
	out, err := s.xml(p, r, "nemsis")
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+r.PathValue("agency_id")+"-"+r.PathValue("trip_id")+`.xml"`)
	w.Write(out)
	return nil, nil
}

// check runs the official rules over the export. When the checker is not set
// up it says so; it never reports a pass that did not happen.
func (s *Server) check(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
	out, err := s.xml(p, r, "nemsis_check")
	if err != nil {
		return nil, err
	}
	res := map[string]any{"nemsis_version": nemsis.Version, "checked": false, "passed": nil, "reason": "The NEMSIS checker is not set up on this server.", "report": nil}
	if len(s.CheckCommand) == 0 {
		return res, nil
	}
	dir, err := os.MkdirTemp("", "nemsis-export-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	f := filepath.Join(dir, "export.xml")
	if err := os.WriteFile(f, out, 0o600); err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(r.Context(), 2*time.Minute)
	defer stop()
	raw, err := exec.CommandContext(ctx, s.CheckCommand[0], append(slices.Clone(s.CheckCommand[1:]), f)...).Output()
	var reports []map[string]any
	if json.Unmarshal(raw, &reports) != nil || len(reports) != 1 {
		log.Printf("nemsis check did not run: %v", err)
		res["reason"] = "The NEMSIS checker did not run."
		return res, nil
	}
	delete(reports[0], "file")
	res["checked"], res["passed"], res["reason"], res["report"] = true, reports[0]["passed"], "", reports[0]
	return res, nil
}
