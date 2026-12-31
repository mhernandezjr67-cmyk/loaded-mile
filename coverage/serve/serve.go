// Package serve answers coverage questions over HTTP and keeps the proof.
package serve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/status"
)

// Store keeps every question, answer and ruling in a private folder.
type Store struct {
	dir     string
	mu      sync.Mutex
	shown   map[string]string // problem_id to its agency
	rulings map[string]check.Ruling
}

type logged struct {
	At       string         `json:"at"`
	Question check.Question `json:"question"`
	Result   *check.Result  `json:"result"`
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, shown: map[string]string{}, rulings: map[string]check.Ruling{}}
	err := lines(filepath.Join(dir, "checks.jsonl"), func(b []byte) error {
		var l logged
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		for _, p := range l.Result.Problems {
			s.shown[p.ProblemID] = l.Question.AgencyID
		}
		return nil
	})
	if err == nil {
		err = lines(filepath.Join(dir, "rulings.jsonl"), func(b []byte) error {
			var r check.Ruling
			if err := json.Unmarshal(b, &r); err != nil {
				return err
			}
			s.rulings[r.ProblemID] = r
			return nil
		})
	}
	return s, err
}

// lines reads a log. A last line that a crash cut short is dropped and cleaned
// away; damage anywhere else is an error.
func lines(name string, each func([]byte) error) error {
	b, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if i := strings.LastIndexByte(string(b), '\n') + 1; i < len(b) {
		if err := os.Truncate(name, int64(i)); err != nil {
			return err
		}
		b = b[:i]
	}
	for i, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if l == "" {
			continue
		}
		if err := each([]byte(l)); err != nil {
			return fmt.Errorf("%s line %d: %w", filepath.Base(name), i+1, err)
		}
	}
	return nil
}

func (s *Store) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Sync(), f.Close())
}

// Keep saves the raw question and answer under their trace number. The names end
// in 270 and 271 for coverage, 276 and 277 for claims.
func (s *Store) Keep(trace string, question, answer []byte) error {
	return s.keep(trace, ".270", ".271", question, answer)
}

// KeepStatus does the same for questions about claims.
func (s *Store) KeepStatus(trace string, question, answer []byte) error {
	return s.keep(trace, ".276", ".277", question, answer)
}

// KeepAuth does the same for requests to approve rides.
func (s *Store) KeepAuth(trace string, question, answer []byte) error {
	return s.keep(trace, ".278", ".278-answer", question, answer)
}

// LogAuth adds a line to the log of requests to approve rides.
func (s *Store) LogAuth(e auth.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("authorizations.jsonl", e)
}

// Auths reads that log back.
func (s *Store) Auths() (list []auth.Entry, err error) {
	err = lines(filepath.Join(s.dir, "authorizations.jsonl"), func(b []byte) error {
		var e auth.Entry
		if err := json.Unmarshal(b, &e); err != nil {
			return err
		}
		list = append(list, e)
		return nil
	})
	return
}

func (s *Store) keep(trace, asked, told string, question, answer []byte) error {
	base := filepath.Join(s.dir, "files", trace)
	err := os.WriteFile(base+asked, question, 0o600)
	if len(answer) > 0 {
		err = errors.Join(err, os.WriteFile(base+told, answer, 0o600))
	}
	return err
}

func (s *Store) Rulings(q *check.Question) map[string]check.Ruling {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]check.Ruling{}
	for k, r := range s.rulings {
		if r.AgencyID == q.AgencyID {
			out[k] = r
		}
	}
	return out
}

var errRuling = errors.New("ruling")

// Rule takes a person's word on a problem that an earlier check showed.
func (s *Store) Rule(r check.Ruling, today string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.Person, r.Reason = strings.TrimSpace(r.Person), strings.TrimSpace(r.Reason)
	switch {
	case s.shown[r.ProblemID] == "" || s.shown[r.ProblemID] != r.AgencyID:
		return fmt.Errorf("%w: no check at this agency has shown that problem", errRuling)
	case r.Person == "" || r.Reason == "":
		return fmt.Errorf("%w: it needs the person's name and the reason", errRuling)
	case r.Date > today:
		return fmt.Errorf("%w: the date is in the future", errRuling)
	}
	if _, err := time.Parse(time.DateOnly, r.Date); err != nil {
		return fmt.Errorf("%w: date must be written YYYY-MM-DD", errRuling)
	}
	if err := s.write("rulings.jsonl", r); err != nil {
		return err
	}
	s.rulings[r.ProblemID] = r
	return nil
}

func (s *Store) checked(q check.Question, r *check.Result, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.write("checks.jsonl", logged{now.UTC().Format(time.RFC3339), q, r}); err != nil {
		return err
	}
	for _, p := range r.Problems {
		s.shown[p.ProblemID] = q.AgencyID
	}
	return nil
}

// asked logs a question about a claim and its answer.
func (s *Store) asked(q status.Question, r *status.Result, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("claims.jsonl", struct {
		At       string          `json:"at"`
		Question status.Question `json:"question"`
		Result   *status.Result  `json:"result"`
	}{now.UTC().Format(time.RFC3339), q, r})
}

type failure struct {
	Code    string        `json:"code"`
	Message string        `json:"message"`
	Result  *check.Result `json:"result,omitempty"`
}

// Handler is the whole service. It has no sign-in, so it answers this computer only.
func Handler(c *check.Checker, claims *status.Asker, desk *auth.Desk, s *Store) http.Handler {
	mux := http.NewServeMux()
	send := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
		d.DisallowUnknownFields()
		err := d.Decode(v)
		if err == nil {
			if _, e := d.Token(); e != io.EOF {
				err = errors.New("there is text after the JSON")
			}
		}
		if err != nil {
			send(w, 400, failure{Code: "bad_json", Message: err.Error()})
		}
		return err == nil
	}
	look := func(w http.ResponseWriter, r *http.Request) *check.Result {
		var q check.Question
		if !read(w, r, &q) {
			return nil
		}
		out, err := c.Check(r.Context(), q)
		if err != nil {
			send(w, 400, failure{Code: "bad_question", Message: err.Error()})
			return nil
		}
		for i := range out.Covers {
			x := &out.Covers[i]
			if a := desk.For(q.AgencyID, x.PayerID, x.MemberID, q.TripID, q.ServiceDate); a != nil {
				x.Authorization = &check.Approval{Number: a.Number, Decision: a.Status, From: a.ValidFrom, To: a.ValidTo, RequestedBy: "ambulance_company"}
			}
		}
		if err := s.checked(q, out, c.Now()); err != nil {
			send(w, 503, failure{Code: "not_saved", Message: "the result could not be saved, so it does not count"})
			return nil
		}
		return out
	}
	// For the app: 200 only when the search is finished. An unfinished search must
	// never look like "nobody covers this patient".
	mux.HandleFunc("POST /eligibility", func(w http.ResponseWriter, r *http.Request) {
		out := look(w, r)
		if out == nil {
			return
		}
		if out.Complete {
			send(w, 200, out)
			return
		}
		var again, person []string
		for _, p := range out.Problems {
			if p.TryAgain {
				again = append(again, p.Why)
			} else {
				person = append(person, p.Why)
			}
		}
		if len(person) > 0 { // a person can start now, whatever else needs a retry
			send(w, 422, failure{"coverage_needs_person", strings.Join(append(person, again...), ". "), out})
			return
		}
		send(w, 503, failure{"coverage_try_again", strings.Join(again, ". "), out})
	})
	mux.HandleFunc("POST /v1/checks", func(w http.ResponseWriter, r *http.Request) {
		if out := look(w, r); out != nil {
			send(w, 200, out)
		}
	})
	said := func(w http.ResponseWriter, out *auth.Result, err error) {
		clean := func() string {
			m := err.Error()
			for _, p := range []string{"bad: ", "conflict: ", "not sent: ", "setup: "} {
				m = strings.TrimPrefix(m, p)
			}
			return m
		}
		switch {
		case err == nil:
			send(w, 200, out)
		case errors.Is(err, auth.ErrBad):
			send(w, 422, failure{Code: "request_refused", Message: clean()})
		case errors.Is(err, auth.ErrConflict):
			send(w, 409, failure{Code: "does_not_fit", Message: clean()})
		case errors.Is(err, check.ErrSetup):
			send(w, 422, failure{Code: "not_set_up", Message: clean()})
		default:
			send(w, 503, failure{Code: "try_again", Message: clean()})
		}
	}
	mux.HandleFunc("POST /v1/authorizations", func(w http.ResponseWriter, r *http.Request) {
		var q auth.Request
		if read(w, r, &q) {
			out, err := desk.Ask(r.Context(), q)
			said(w, out, err)
		}
	})
	mux.HandleFunc("GET /v1/authorizations/waiting", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, map[string]any{"waiting": desk.Waiting(r.FormValue("agency_id"))})
	})
	mux.HandleFunc("POST /v1/authorizations/again", func(w http.ResponseWriter, r *http.Request) {
		var x struct {
			RequestID string `json:"request_id"`
		}
		if read(w, r, &x) {
			out, err := desk.Again(r.Context(), x.RequestID)
			said(w, out, err)
		}
	})
	mux.HandleFunc("POST /v1/authorizations/decisions", func(w http.ResponseWriter, r *http.Request) {
		var x auth.Decision
		if read(w, r, &x) {
			out, err := desk.Decide(x)
			said(w, out, err)
		}
	})
	mux.HandleFunc("POST /v1/claim-status", func(w http.ResponseWriter, r *http.Request) {
		var q status.Question
		if !read(w, r, &q) {
			return
		}
		out, err := claims.Ask(r.Context(), q)
		if err != nil {
			send(w, 400, failure{Code: "bad_question", Message: err.Error()})
			return
		}
		if err := s.asked(q, out, c.Now()); err != nil {
			send(w, 503, failure{Code: "not_saved", Message: "the answer could not be saved, so it does not count"})
			return
		}
		send(w, 200, out)
	})
	mux.HandleFunc("POST /v1/rulings", func(w http.ResponseWriter, r *http.Request) {
		var x check.Ruling
		if !read(w, r, &x) {
			return
		}
		switch err := s.Rule(x, c.Now().Format(time.DateOnly)); {
		case errors.Is(err, errRuling):
			send(w, 422, failure{Code: "ruling_refused", Message: strings.TrimPrefix(err.Error(), "ruling: ")})
		case err != nil:
			send(w, 503, failure{Code: "not_saved", Message: "the ruling could not be saved"})
		default:
			send(w, 200, map[string]bool{"saved": true})
		}
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, map[string]any{"ok": true, "test": c.Config.Test})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) || r.Header.Get("Origin") != "" {
			send(w, 403, failure{Code: "not_allowed", Message: "this service answers programs on this computer only"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// ReadSetup reads the setup file strictly.
func ReadSetup(r io.Reader) (*check.Config, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var c check.Config
	if err := d.Decode(&c); err != nil {
		return nil, fmt.Errorf("setup: %w", err)
	}
	if err := c.Check(); err != nil {
		return nil, fmt.Errorf("setup: %w", err)
	}
	return &c, nil
}
