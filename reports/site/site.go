// Package site shows the reports on a page, as JSON, as spreadsheets and on paper.
package site

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/reports/door"
	"loadedmile/reports/facts"
	"loadedmile/reports/sums"
)

//go:embed web
var web embed.FS

const look = "bills.look"

// Site keeps the facts in memory and reads them again now and then. It writes nothing anywhere.
type Site struct {
	URL  string // of the joined program's database
	Set  *facts.Setup
	Door *door.Door

	mu   sync.RWMutex
	have map[string]*facts.Agency
	at   time.Time
	bad  error
}

// Read takes a new copy of the books. When that fails, the old one stays, and the page says how old it is.
func (s *Site) Read(ctx context.Context) error {
	err := func() error {
		db, err := pgx.Connect(ctx, s.URL)
		if err != nil {
			return errors.New("the joined program's database cannot be reached")
		}
		defer db.Close(ctx)
		now := map[string]*facts.Agency{}
		for _, x := range s.Set.Agencies {
			a, err := facts.Books(ctx, db, s.Set, x.AgencyID)
			if err != nil {
				return err
			}
			now[x.AgencyID] = a
		}
		s.mu.Lock()
		s.have, s.at = now, time.Now()
		s.mu.Unlock()
		return nil
	}()
	s.mu.Lock()
	s.bad = err
	s.mu.Unlock()
	return err
}

func (s *Site) Run(ctx context.Context, every time.Duration) {
	for {
		if err := s.Read(ctx); err != nil && ctx.Err() == nil {
			slog.Error("reading the books", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func (s *Site) agency(id string) *facts.Agency {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.have[id]
}

type problem struct {
	status     int
	Code, Text string
}

func (p *problem) Error() string { return p.Text }

// Pick reads the filter of a request. Left empty, it is the last twelve months up to the newest day in the books.
func Pick(a *facts.Agency, get func(string) string) (f sums.Filter, err error) {
	day := func(name string, other facts.Day) facts.Day {
		v := get(name)
		if v == "" || err != nil {
			return other
		}
		d, e := facts.Date(v)
		if e != nil {
			err = &problem{400, "bad_date", name + ": " + e.Error()}
		}
		return d
	}
	f.AsOf = day("as_of", a.Read)
	if f.AsOf > a.Read && err == nil {
		err = &problem{400, "too_late", "The books end on " + a.Read.String() + "."}
	}
	first := f.AsOf.Time().AddDate(0, 0, 1-f.AsOf.Time().Day()).AddDate(0, -11, 0)
	f.From, f.To = day("from", facts.Of(first)), day("to", f.AsOf)
	f.Payer, f.Level = get("payer"), get("level")
	if err == nil && f.From > f.To {
		err = &problem{400, "bad_dates", "The first day is after the last."}
	}
	return
}

func (s *Site) Handler() http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, out any, err error) {
		status := 200
		var p *problem
		if errors.As(err, &p) {
			status, out = p.status, map[string]string{"code": p.Code, "message": p.Text}
		} else if err != nil {
			slog.Error("request", "error", err)
			status, out = 500, map[string]string{"code": "internal", "message": "Something went wrong here."}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(out)
	}
	// with finds the agency and the filter, and refuses who may not look.
	with := func(r *http.Request) (*facts.Agency, sums.Filter, error) {
		id := r.URL.Query().Get("agency_id")
		if id == "" || !door.Person(r.Context(), id, look) && !door.Program(r.Context()) {
			return nil, sums.Filter{}, &problem{403, "not_allowed", "You are not allowed to see this agency's money."}
		}
		a := s.agency(id)
		if a == nil {
			return nil, sums.Filter{}, &problem{404, "not_found", "There is no such agency, or its books have not been read yet."}
		}
		f, err := Pick(a, r.URL.Query().Get)
		return a, f, err
	}
	file := func(w http.ResponseWriter, kind, name string) {
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	}
	mux.HandleFunc("GET /v1/report", func(w http.ResponseWriter, r *http.Request) {
		a, f, err := with(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, sums.Make(a, f), nil)
	})
	mux.HandleFunc("GET /v1/trips", func(w http.ResponseWriter, r *http.Request) {
		a, f, err := with(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		list := sums.Trips(a, f, r.URL.Query().Get("cell"))
		if r.URL.Query().Get("as") == "csv" {
			file(w, "text/csv; charset=utf-8", "trips.csv")
			List(w, list) //nolint:errcheck // the reader has gone away
			return
		}
		all := len(list)
		slices.SortStableFunc(list, func(x, y sums.Behind) int { return int(x.Service - y.Service) })
		reply(w, map[string]any{"trips": list[:min(all, 500)], "all": all}, nil)
	})
	mux.HandleFunc("GET /v1/report.pdf", func(w http.ResponseWriter, r *http.Request) {
		a, f, err := with(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		raw, err := Paper(sums.Make(a, f), f.AsOf.Time())
		if err != nil {
			reply(w, nil, err)
			return
		}
		file(w, "application/pdf", "billing-report-"+f.AsOf.String()+".pdf")
		w.Write(raw)
	})
	mux.HandleFunc("GET /v1/months.csv", func(w http.ResponseWriter, r *http.Request) {
		a, f, err := with(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		file(w, "text/csv; charset=utf-8", "months-"+f.AsOf.String()+".csv")
		Months(w, sums.Make(a, f)) //nolint:errcheck // the reader has gone away
	})
	mux.HandleFunc("GET /v1/agencies", func(w http.ResponseWriter, r *http.Request) {
		type one struct {
			ID     string            `json:"agency_id"`
			Name   string            `json:"name"`
			Payers []facts.PayerInfo `json:"payers"`
			Read   facts.Day         `json:"read_on"`
		}
		s.mu.RLock()
		defer s.mu.RUnlock()
		out := []one{}
		for _, x := range s.Set.Agencies {
			if a := s.have[x.AgencyID]; a != nil && (door.Person(r.Context(), a.AgencyID, look) || door.Program(r.Context())) {
				out = append(out, one{a.AgencyID, a.Name, a.Payers, a.Read})
			}
		}
		say := ""
		if s.bad != nil {
			say = "The books could not be read again. The numbers are from " + s.at.Format("Jan 2, 15:04") + "."
			if s.have == nil {
				say = "The books could not be read yet."
			}
		}
		reply(w, map[string]any{"agencies": out, "trouble": say, "words": Words, "ages": sums.Ages}, nil)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, nil) // the page works without the books, and says how old they are
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
	inside := s.Door.Guard([]string{"/healthz"}, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "This program answers only on this computer.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		inside.ServeHTTP(w, r)
	})
}
