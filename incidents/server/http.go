package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/incidents/law"
	"loadedmile/state/pass"
	"loadedmile/state/site"
)

// Files readies the screens.
func (s *Server) Files(web fs.FS) (err error) {
	s.files, err = site.Read(web)
	return err
}

type ask struct {
	*http.Request
	agency, who string
}

// What a sign-in needs. Any one of the permissions is enough.
var (
	look   = []string{"dispatch.look", "dispatch.work", "people.manage"}
	manage = []string{"people.manage"}
)

func allowed(r *http.Request, agency string, need []string) bool {
	p := pass.From(r.Context())
	if p == nil { // no gate in front: only this computer can reach the program
		return true
	}
	for _, n := range need {
		if p.Can(n, agency) {
			return true
		}
	}
	return false
}

func name(r *http.Request) string {
	if p := pass.From(r.Context()); p != nil {
		return p.UserID
	}
	if u := clip(r.Header.Get("X-User-Id"), 60); u != "" {
		return u
	}
	return "this computer"
}

func read[T any](q ask) (v T, err error) {
	b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, 1<<20))
	if err != nil {
		return v, no(413, "too_big", "This is too large.")
	}
	d := json.NewDecoder(bytes.NewReader(site.Clean(b)))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, no(400, "bad_request", "The request could not be read: %v.", err)
	}
	return v, nil
}

// Handler gives the screens and the JSON addresses.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	const a = "/api/agencies/{agency_id}"
	on := func(pattern string, need []string, f func(*Server, ask) (any, error)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			agency := r.PathValue("agency_id")
			if !allowed(r, agency, need) {
				s.reply(w, r, nil, no(403, "not_allowed", "Your sign-in does not allow this."))
				return
			}
			one, err := s.at(r.Context(), agency)
			if err != nil {
				s.reply(w, r, nil, err)
				return
			}
			out, err := f(one, ask{r, agency, name(r)})
			s.reply(w, r, out, err)
		})
	}
	ok := map[string]any{"ok": true}
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, stop := context.WithTimeout(r.Context(), 3*time.Second)
		defer stop()
		if err := s.DB.Ping(ctx); err != nil {
			s.reply(w, r, nil, no(503, "no_database", "The database does not answer."))
			return
		}
		s.reply(w, r, map[string]any{"ok": true, "part": "incidents"}, nil)
	})
	m.Handle("GET /", s.files)
	m.HandleFunc("GET /api/agencies", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.agencies(r)
		s.reply(w, r, out, err)
	})
	m.HandleFunc("POST /api/agencies", func(w http.ResponseWriter, r *http.Request) {
		in, err := read[struct {
			AgencyID string `json:"agency_id"`
			Name     string `json:"name"`
			Zone     string `json:"timezone"`
		}](ask{Request: r})
		if err == nil && !allowed(r, in.AgencyID, manage) {
			err = no(403, "not_allowed", "Your sign-in does not allow this.")
		}
		if err == nil {
			err = s.AddAgency(r.Context(), strings.TrimSpace(in.AgencyID), clip(in.Name, 100), strings.TrimSpace(in.Zone))
		}
		s.reply(w, r, ok, err)
	})

	// For the crew program, whose phones report from the road. Without a key and without the
	// shared sign-in, only this computer can ask.
	program := func(pattern string, f func(*Server, *http.Request, string) (any, error)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			_, key, _ := r.BasicAuth()
			if (s.Key != "" || s.Gated) && (s.Key == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.Key)) != 1) {
				s.reply(w, r, nil, no(401, "program_key", "This address is for a program with the key in LM_INCIDENTS_KEY."))
				return
			}
			agency := r.URL.Query().Get("agency_id")
			one, err := s.at(r.Context(), agency)
			if err != nil {
				s.reply(w, r, nil, err)
				return
			}
			out, err := f(one, r, agency)
			s.reply(w, r, out, err)
		})
	}
	program("POST /api/v1/reports", func(s *Server, r *http.Request, agency string) (any, error) {
		in, err := read[struct {
			ReportID string    `json:"report_id"`
			StaffID  string    `json:"staff_id"`
			Unnamed  bool      `json:"unnamed"`
			Facts    law.Facts `json:"facts"`
			Form     Form      `json:"form"`
		}](ask{Request: r})
		if err != nil {
			return nil, err
		}
		c, err := s.Report(r.Context(), agency, in.StaffID, in.ReportID, in.Unnamed, in.Facts, in.Form)
		return map[string]any{"case_id": c.CaseID}, err
	})

	list := func(l [][2]string) []map[string]string {
		out := []map[string]string{}
		for _, x := range l {
			out = append(out, map[string]string{"key": x[0], "name": x[1]})
		}
		return out
	}
	// Reporting has to be easy, so everyone who works in dispatch may. What became of it is
	// for those who manage people, and for the reviewers whom the setup names.
	inside := func(pattern string, f func(*Server, ask) (any, error)) {
		on(pattern, look, func(s *Server, q ask) (any, error) {
			if !allowed(q.Request, q.agency, manage) {
				set, _, err := s.settings(q.Context(), s.DB, q.agency)
				if err != nil {
					return nil, err
				}
				if !set.reviewer(q.who) {
					return nil, no(403, "not_allowed", "Only managers and the reviewers of the setup may see this.")
				}
			}
			return f(s, q)
		})
	}
	on("GET "+a+"/lists", look, func(s *Server, q ask) (any, error) {
		n, err := s.names(q.Context(), q.agency)
		return map[string]any{"staff": list(n.staff), "vehicles": list(n.vehicles), "kinds": list(law.Kinds), "harm": list(law.Harm), "roles": list(Roles), "outcomes": list(Outcomes), "causes": list(Causes), "hotline": law.Hotline}, err
	})
	on("POST "+a+"/reports", look, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			ReportID string    `json:"report_id"`
			Unnamed  bool      `json:"unnamed"`
			Facts    law.Facts `json:"facts"`
			Form     Form      `json:"form"`
		}](q)
		if err != nil {
			return nil, err
		}
		c, err := s.Report(q.Context(), q.agency, q.who, in.ReportID, in.Unnamed, in.Facts, in.Form)
		if err != nil {
			return nil, err
		}
		now := []map[string]any{}
		for _, x := range c.Steps {
			if x.Hour {
				now = append(now, map[string]any{"title": x.Title, "due_at": x.Due, "why": x.Why})
			}
		}
		return map[string]any{"case_id": c.CaseID, "number": c.Number, "now": now}, nil
	})
	inside("GET "+a+"/today", func(s *Server, q ask) (any, error) { return s.Today(q.Context(), q.agency, q.who) })
	inside("GET "+a+"/cases", func(s *Server, q ask) (any, error) {
		v := q.URL.Query()
		y, err := strconv.Atoi(v.Get("year"))
		if err != nil {
			return nil, no(400, "bad_year", "A year has to look like 2026.")
		}
		l, err := s.cases(q.Context(), s.DB, q.agency, `AND extract(year FROM happened_on)=$2`, y)
		return map[string]any{"cases": hide(l, q.who), "year": y}, err
	})
	inside("GET "+a+"/cases/{id}", func(s *Server, q ask) (any, error) { return s.One(q.Context(), q.agency, q.who, q.PathValue("id")) })
	inside("PUT "+a+"/cases/{id}", func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Version int       `json:"version"`
			Facts   law.Facts `json:"facts"`
			Form    Form      `json:"form"`
			Review  Review    `json:"review"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Save(q.Context(), q.agency, q.who, q.PathValue("id"), in.Version, in.Facts, in.Form, in.Review)
	})
	inside("POST "+a+"/cases/{id}/close", func(s *Server, q ask) (any, error) {
		return ok, s.Close(q.Context(), q.agency, q.who, q.PathValue("id"), true)
	})
	inside("POST "+a+"/cases/{id}/reopen", func(s *Server, q ask) (any, error) {
		return ok, s.Close(q.Context(), q.agency, q.who, q.PathValue("id"), false)
	})
	inside("POST "+a+"/cases/{id}/files", func(s *Server, q ask) (any, error) {
		b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, biggest))
		if err != nil {
			return nil, no(413, "too_big", "A file may have up to 10 MB.")
		}
		id, err := s.NewFile(q.Context(), q.agency, q.who, q.PathValue("id"), q.URL.Query().Get("name"), b)
		return map[string]any{"file_id": id}, err
	})
	inside("GET "+a+"/files/{id}", func(s *Server, q ask) (any, error) {
		f, err := s.file(q.Context(), q.agency, q.who, q.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return f, nil
	})
	inside("POST "+a+"/steps/{of}/{step}", func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			At     time.Time `json:"done_at"`
			Needed bool      `json:"needed"`
			Note   string    `json:"note"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Did(q.Context(), q.agency, q.who, q.PathValue("of"), q.PathValue("step"), in.At, in.Needed, in.Note)
	})
	inside("POST "+a+"/steps/{of}/{step}/undo", func(s *Server, q ask) (any, error) {
		return ok, s.Undo(q.Context(), q.agency, q.who, q.PathValue("of"), q.PathValue("step"))
	})
	inside("GET "+a+"/trends", func(s *Server, q ask) (any, error) {
		return s.Trends(q.Context(), q.agency, q.URL.Query().Get("from"), q.URL.Query().Get("to"))
	})
	on("POST "+a+"/people", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			StaffID string `json:"staff_id"`
			Name    string `json:"name"`
			Job     string `json:"job"`
		}](q)
		if err != nil {
			return nil, err
		}
		id, err := s.NewPerson(q.Context(), q.agency, q.who, in.StaffID, in.Name, in.Job)
		return map[string]any{"staff_id": id}, err
	})
	on("GET "+a+"/settings", manage, func(s *Server, q ask) (any, error) {
		set, v, err := s.settings(q.Context(), s.DB, q.agency)
		return map[string]any{"version": v, "settings": set, "dispatch": s.Dispatch != nil}, err
	})
	on("PUT "+a+"/settings", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Version  int      `json:"version"`
			Settings Settings `json:"settings"`
		}](q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"version": in.Version + 1}, s.SaveSettings(q.Context(), q.agency, q.who, in.Version, in.Settings)
	})
	on("GET "+a+"/events", manage, (*Server).events)

	var h http.Handler = m
	if s.Gated {
		h = pass.FromEnv("incidents").Guard([]string{"/healthz", "/api/v1/reports"}, h)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status, code, words := site.Refused(r, s.Gated); status != 0 {
			s.reply(w, r, nil, no(status, code, "%s", words))
			return
		}
		h.ServeHTTP(w, r)
	})
}

// agencies lists where this person may look, and what they may do there.
func (s *Server) agencies(r *http.Request) (any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT agency_id, name, timezone, settings FROM incidents.agencies ORDER BY name, agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID     string `json:"agency_id"`
		Name   string `json:"name"`
		Manage bool   `json:"may_manage"`
		Review bool   `json:"may_review"` // open incidents and work on them
		Zone   string `json:"zone"`
		Today  string `json:"today"`
	}
	list := []row{}
	var a row
	var set Settings
	_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.Name, &a.Zone, &set}, func() error {
		if allowed(r, a.ID, look) {
			a.Manage = allowed(r, a.ID, manage)
			a.Review = a.Manage || set.reviewer(name(r))
			z, err := time.LoadLocation(a.Zone)
			if a.Zone == "" || err != nil {
				z, a.Zone = s.Zone, s.Zone.String()
			}
			a.Today = s.Now().In(z).Format(isoDay)
			list = append(list, a)
		}
		set = Settings{}
		return nil
	})
	return map[string]any{"agencies": list, "user_id": name(r), "gated": s.Gated}, err
}

func (s *Server) events(q ask) (any, error) {
	before, _ := strconv.ParseInt(q.URL.Query().Get("before"), 10, 64)
	rows, err := s.DB.Query(q.Context(), `SELECT * FROM (SELECT e.seq, e.at, e.who, e.what, coalesce(p.name,'') AS person, e.detail FROM incidents.events e LEFT JOIN incidents.people p USING (agency_id, staff_id) WHERE e.agency_id=$1 AND ($2=0 OR e.seq<$2) ORDER BY e.seq DESC LIMIT 200) x ORDER BY seq DESC`, q.agency, before)
	if err != nil {
		return nil, err
	}
	type row struct {
		Seq    int64     `json:"seq"`
		At     time.Time `json:"at"`
		Who    string    `json:"who"`
		What   string    `json:"what"`
		Person string    `json:"person"`
		Detail string    `json:"detail"`
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	return map[string]any{"events": list}, err
}
func (s *Server) reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if f, ok := out.(*scan); ok && err == nil {
		h.Set("Content-Type", f.kind)
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.name}))
		w.Write(f.b) //nolint:errcheck // the reader has gone away
		return
	}
	h.Set("Content-Type", "application/json")
	status := 200
	if err != nil {
		var no *Refusal
		if !errors.As(err, &no) {
			if r.Context().Err() == nil {
				s.Log("%s %s: %v", r.Method, r.URL.Path, err)
			}
			no = &Refusal{500, "failed", "Something went wrong here. Nothing was changed. Try again."}
		}
		status = no.Status
		out = map[string]any{"code": no.Code, "error": no.Words}
	}
	b, err := json.Marshal(out)
	if err != nil {
		s.Log("%s %s: %v", r.Method, r.URL.Path, err)
		status, b = 500, []byte(`{"code":"failed","error":"Something went wrong here."}`)
	}
	if len(b) > 2000 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		w.WriteHeader(status)
		g := gzip.NewWriter(w)
		g.Write(b) //nolint:errcheck // the reader has gone away
		g.Close()  //nolint:errcheck // same
		return
	}
	w.WriteHeader(status)
	w.Write(b) //nolint:errcheck // the reader has gone away
}
