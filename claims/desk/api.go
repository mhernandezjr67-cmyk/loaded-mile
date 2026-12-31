package desk

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"loadedmile/claims/pass"
)

//go:embed web
var web embed.FS

const look, work = "trips.look", "trips.work"

type server struct {
	d     *Desk
	keys  pass.Keys
	fresh func() error // reads the batch again when it changed
}

// Handler serves the screen. With keys, it believes only the sign-in about who
// is asking. Without, it takes the name typed on the screen, and must stay on
// this computer.
func Handler(d *Desk, keys pass.Keys, fresh func() error) http.Handler {
	s := &server{d, keys, fresh}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { send(w, map[string]any{"ok": true, "part": "claims"}) })
	m.HandleFunc("GET /api/session", s.session)
	m.HandleFunc("GET /api/questions", s.questions)
	m.HandleFunc("GET /api/questions/{question_id}", s.question)
	m.HandleFunc("GET /api/elsewhere", s.elsewhere)
	m.HandleFunc("GET /api/answers", s.answers)
	m.HandleFunc("POST /api/try", s.give)
	m.HandleFunc("POST /api/answers", s.give)
	m.HandleFunc("POST /api/answers/{answer_id}/take-back", s.takeBack)
	m.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { fail(w, 404, "There is nothing at this address.") })
	files, _ := fs.Sub(web, "web")
	m.Handle("/", http.FileServerFS(files))
	if keys != nil {
		return guard(pass.Guard("claims", keys, []string{"/healthz"}, m))
	}
	return guard(m)
}

// guard keeps other web sites out. A page on the internet cannot send JSON here,
// and a name that was pointed at this computer is not one of ours.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		host := r.Host
		if n, _, err := net.SplitHostPort(host); err == nil {
			host = n
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			fail(w, http.StatusMisdirectedRequest, "This server does not answer to that name.")
			return
		}
		if r.Method == http.MethodPost {
			if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
				fail(w, http.StatusUnsupportedMediaType, "Send JSON.")
				return
			}
			if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" && f != "none" {
				fail(w, http.StatusForbidden, "Another web site may not do this.")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		log.Print("an answer to the browser was cut off: ", err)
	}
}

func fail(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": text})
}

func problem(w http.ResponseWriter, err error) {
	var p *Problem
	if errors.As(err, &p) {
		fail(w, p.Status, p.Text)
		return
	}
	log.Print(err)
	fail(w, 500, "It was not saved. Try again.")
}

func (s *server) may(r *http.Request, what string) May {
	if s.keys == nil {
		return nil
	}
	p := pass.From(r.Context())
	return func(agencyID string) bool { return p.Can(what, agencyID) }
}

func (s *server) who(r *http.Request, name string) Who {
	if p := pass.From(r.Context()); p != nil {
		return Who{p.UserID, p.Name}
	}
	return Who{Name: name}
}

// ready reads a changed batch. When that fails, the last good one stays and the
// screen says so.
func (s *server) ready(w http.ResponseWriter) {
	if s.fresh != nil {
		if err := s.fresh(); err != nil {
			log.Print(err)
			w.Header().Set("X-Stale", "The newest trips could not be read. These are the ones from before.")
		}
	}
}

func page(w http.ResponseWriter, r *http.Request) (offset, limit int, ok bool) {
	limit = 100
	for name, to := range map[string]*int{"offset": &offset, "limit": &limit} {
		if v := r.URL.Query().Get(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || (name == "limit" && n > 500) {
				fail(w, 400, fmt.Sprintf("%s has to be a whole number. limit is 500 at most.", name))
				return 0, 0, false
			}
			*to = n
		}
	}
	return offset, limit, true
}

func (s *server) session(w http.ResponseWriter, r *http.Request) {
	s.ready(w)
	you := s.who(r, "")
	mayWork := []string{}
	agencies, doing := s.d.Agencies(s.may(r, look)), s.may(r, work)
	for _, a := range agencies {
		if doing.ok(a["agency_id"]) {
			mayWork = append(mayWork, a["agency_id"])
		}
	}
	send(w, map[string]any{"signed_in": s.keys != nil, "name": you.Name, "agencies": agencies, "may_answer": mayWork})
}

func (s *server) questions(w http.ResponseWriter, r *http.Request) {
	if o, l, ok := page(w, r); ok {
		s.ready(w)
		send(w, s.d.Questions(s.may(r, look), r.URL.Query().Get("agency_id"), o, l))
	}
}

func (s *server) question(w http.ResponseWriter, r *http.Request) {
	q, err := s.d.Question(s.may(r, look), r.PathValue("question_id"))
	if err != nil {
		problem(w, err)
		return
	}
	send(w, q)
}

func (s *server) elsewhere(w http.ResponseWriter, r *http.Request) {
	s.ready(w)
	send(w, map[string]any{"reasons": s.d.Elsewhere(s.may(r, look), r.URL.Query().Get("agency_id"))})
}

func (s *server) answers(w http.ResponseWriter, r *http.Request) {
	if o, l, ok := page(w, r); ok {
		total, list := s.d.Past(s.may(r, look), r.URL.Query().Get("agency_id"), o, l)
		send(w, map[string]any{"total": total, "answers": list})
	}
}

func body(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil || d.More() {
		why := "there is more after it"
		if err != nil {
			why = err.Error()
		}
		fail(w, 400, "This could not be read: "+why+".")
		return false
	}
	return true
}

func (s *server) give(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Given
		Name string `json:"answered_by"` // only without a sign-in
	}
	if !body(w, r, &in) {
		return
	}
	do := s.d.Give
	if strings.HasSuffix(r.URL.Path, "/try") {
		do = s.d.Try
	}
	e, err := do(s.may(r, work), s.who(r, in.Name), in.Given)
	if err != nil {
		problem(w, err)
		return
	}
	send(w, e)
}

func (s *server) takeBack(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"answered_by"`
		Why  string `json:"why"`
	}
	if !body(w, r, &in) {
		return
	}
	a, err := s.d.TakeBack(s.may(r, work), s.who(r, in.Name), r.PathValue("answer_id"), in.Why)
	if err != nil {
		problem(w, err)
		return
	}
	send(w, a)
}

// Routes lists every address, for the sign-in's own list of what is open to whom.
func Routes() []string {
	r := []string{"GET /healthz", "GET /", "GET /api/session", "GET /api/questions", "GET /api/questions/{question_id}", "GET /api/elsewhere", "GET /api/answers", "POST /api/try", "POST /api/answers", "POST /api/answers/{answer_id}/take-back"}
	slices.Sort(r)
	return r
}
