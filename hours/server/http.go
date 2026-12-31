package server

import (
	"bytes"
	"compress/gzip"
	"context"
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

type fileOut struct {
	name string
	b    []byte
}

// What a sign-in needs. Any one of the permissions is enough. What people earn is for
// those who manage people, and for nobody else.
var (
	look   = []string{"dispatch.look", "dispatch.work", "people.manage"}
	change = []string{"dispatch.work", "people.manage"}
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

// own refuses a person who changes their own time.
func (s *Server) own(q ask, duty, staff string) error {
	if staff == "" {
		if err := s.DB.QueryRow(q.Context(), `SELECT staff_id FROM hours.duties WHERE agency_id=$1 AND duty_id=$2`, q.agency, duty).Scan(&staff); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if staff != "" && strings.EqualFold(staff, q.who) {
		return no(403, "own", "Somebody else has to change your own time.")
	}
	return nil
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
		s.reply(w, r, map[string]any{"ok": true, "part": "hours"}, nil)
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

	on("GET "+a+"/week", look, func(s *Server, q ask) (any, error) {
		return s.Week(q.Context(), q.agency, q.URL.Query().Get("day"), allowed(q.Request, q.agency, manage))
	})
	on("GET "+a+"/fix", look, func(s *Server, q ask) (any, error) { return s.Fix(q.Context(), q.agency) })
	on("GET "+a+"/time", look, func(s *Server, q ask) (any, error) {
		v := q.URL.Query()
		return s.Time(q.Context(), q.agency, v.Get("from"), v.Get("to"), v.Get("staff_id"))
	})
	on("POST "+a+"/duties", change, func(s *Server, q ask) (any, error) {
		in, err := read[Change](q)
		if err == nil {
			err = s.own(q, "", in.StaffID)
		}
		if err != nil {
			return nil, err
		}
		id, err := s.NewDuty(q.Context(), q.agency, q.who, in)
		return map[string]any{"duty_id": id}, err
	})
	on("PUT "+a+"/duties/{id}", change, func(s *Server, q ask) (any, error) {
		in, err := read[Change](q)
		if err == nil {
			err = s.own(q, q.PathValue("id"), "")
		}
		if err != nil {
			return nil, err
		}
		return ok, s.ChangeDuty(q.Context(), q.agency, q.who, q.PathValue("id"), in)
	})
	on("GET "+a+"/duties/{id}/changes", look, func(s *Server, q ask) (any, error) { return s.fixes(q.Context(), q.agency, q.PathValue("id")) })
	on("POST "+a+"/duties/{id}/remove", change, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Why string `json:"why"`
		}](q)
		if err == nil {
			err = s.own(q, q.PathValue("id"), "")
		}
		if err != nil {
			return nil, err
		}
		return ok, s.RemoveDuty(q.Context(), q.agency, q.who, q.PathValue("id"), in.Why)
	})
	on("POST "+a+"/duties/{id}/okay", change, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Code string `json:"code"`
		}](q)
		if err == nil {
			err = s.own(q, q.PathValue("id"), "")
		}
		if err != nil {
			return nil, err
		}
		return ok, s.Okay(q.Context(), q.agency, q.who, q.PathValue("id"), in.Code)
	})
	on("POST "+a+"/shifts/{id}/not-worked", change, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			StaffID string `json:"staff_id"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.NotWorked(q.Context(), q.agency, q.who, q.PathValue("id"), in.StaffID)
	})

	on("POST "+a+"/classes/{id}/not-work", change, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			StaffID string `json:"staff_id"`
			Why     string `json:"why"`
		}](q)
		if err != nil {
			return nil, err
		}
		if in.StaffID == q.who {
			return nil, no(403, "own", "Somebody else has to settle your own time.")
		}
		return ok, s.NotWork(q.Context(), q.agency, q.who, q.PathValue("id"), in.StaffID, in.Why)
	})

	on("GET "+a+"/periods", manage, func(s *Server, q ask) (any, error) {
		list, err := s.Periods(q.Context(), q.agency)
		return map[string]any{"periods": list}, err
	})
	on("GET "+a+"/periods/{day}", manage, func(s *Server, q ask) (any, error) {
		sh, err := s.PeriodSheet(q.Context(), s.DB, q.agency, q.PathValue("day"))
		if err != nil || q.URL.Query().Get("as") != "csv" {
			return sh, err
		}
		if sh.Approved == nil {
			return nil, no(409, "not_approved", "Approve the period first. Until then the numbers can change.")
		}
		return &fileOut{"hours-" + sh.First + ".csv", sh.CSV()}, nil
	})
	on("POST "+a+"/periods/{day}/approve", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Cents int64 `json:"cents"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Approve(q.Context(), q.agency, q.who, q.PathValue("day"), in.Cents)
	})
	on("GET "+a+"/others", manage, func(s *Server, q ask) (any, error) {
		v := q.URL.Query()
		if _, err := s.day(v.Get("from")); err != nil {
			return nil, err
		}
		if _, err := s.day(v.Get("to")); err != nil {
			return nil, err
		}
		list, err := s.others(q.Context(), s.DB, q.agency, v.Get("from"), v.Get("to"))
		return map[string]any{"others": list, "kinds": OtherKinds}, err
	})
	on("POST "+a+"/others", manage, func(s *Server, q ask) (any, error) {
		in, err := read[Other](q)
		if err == nil {
			err = s.own(q, "", in.StaffID)
		}
		if err != nil {
			return nil, err
		}
		id, err := s.NewOther(q.Context(), q.agency, q.who, in)
		return map[string]any{"other_id": id}, err
	})
	on("POST "+a+"/others/{id}/undo", manage, func(s *Server, q ask) (any, error) {
		return ok, s.UndoOther(q.Context(), q.agency, q.who, q.PathValue("id"))
	})
	on("GET "+a+"/staff-hours", manage, func(s *Server, q ask) (any, error) {
		return s.StaffHours(q.Context(), q.agency, q.URL.Query().Get("from"), q.URL.Query().Get("to"))
	})

	on("GET "+a+"/people", manage, func(s *Server, q ask) (any, error) {
		p, err := s.people(q.Context(), s.DB, q.agency)
		return map[string]any{"people": p}, err
	})
	person := func(s *Server, q ask) (any, error) {
		in, err := read[Person](q)
		if err != nil {
			return nil, err
		}
		if id := q.PathValue("id"); id != "" {
			in.StaffID = id
		}
		if err := s.own(q, "", in.StaffID); err != nil { // the sleep agreement and overtime are pay
			return nil, err
		}
		id, err := s.SavePerson(q.Context(), q.agency, q.who, in)
		return map[string]any{"staff_id": id}, err
	}
	on("POST "+a+"/people", manage, person)
	on("PUT "+a+"/people/{id}", manage, person)
	on("POST "+a+"/people/{id}/rates", manage, func(s *Server, q ask) (any, error) {
		in, err := read[Rate](q)
		if err == nil {
			err = s.own(q, "", q.PathValue("id"))
		}
		if err != nil {
			return nil, err
		}
		return ok, s.SaveRate(q.Context(), q.agency, q.who, q.PathValue("id"), in)
	})
	on("GET "+a+"/settings", look, func(s *Server, q ask) (any, error) {
		set, v, err := s.settings(q.Context(), s.DB, q.agency)
		if err != nil {
			return nil, err
		}
		var trouble string
		var d, c *time.Time
		err = s.DB.QueryRow(q.Context(), `SELECT trouble, dispatch_at, crew_at FROM hours.agencies WHERE agency_id=$1`, q.agency).Scan(&trouble, &d, &c)
		return map[string]any{"version": v, "settings": set, "other_kinds": OtherKinds, "other_parts": map[string]any{"dispatch": s.Dispatch != nil, "crew": s.Crews != nil, "training": s.Training != nil, "dispatch_at": d, "crew_at": c, "trouble": trouble}}, err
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
		h = pass.FromEnv("hours").Guard([]string{"/healthz"}, h)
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
	rows, err := s.DB.Query(r.Context(), `SELECT agency_id, name, timezone FROM hours.agencies ORDER BY name, agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID     string `json:"agency_id"`
		Name   string `json:"name"`
		Work   bool   `json:"may_work"`
		Manage bool   `json:"may_manage"`
		Zone   string `json:"zone"`
		Today  string `json:"today"`
	}
	list := []row{}
	var a row
	_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.Name, &a.Zone}, func() error {
		if allowed(r, a.ID, look) {
			a.Work, a.Manage = allowed(r, a.ID, change), allowed(r, a.ID, manage)
			z, err := time.LoadLocation(a.Zone)
			if a.Zone == "" || err != nil {
				z, a.Zone = s.Zone, s.Zone.String()
			}
			a.Today = s.Now().In(z).Format(isoDay)
			list = append(list, a)
		}
		return nil
	})
	return map[string]any{"agencies": list, "user_id": name(r), "gated": s.Gated}, err
}

func (s *Server) events(q ask) (any, error) {
	before, _ := strconv.ParseInt(q.URL.Query().Get("before"), 10, 64)
	rows, err := s.DB.Query(q.Context(), `SELECT * FROM (SELECT e.seq, e.at, e.who, e.what, coalesce(p.name,'') AS person, e.detail FROM hours.events e LEFT JOIN hours.people p USING (agency_id, staff_id) WHERE e.agency_id=$1 AND ($2=0 OR e.seq<$2) ORDER BY e.seq DESC LIMIT 200) x ORDER BY seq DESC`, q.agency, before)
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
	if f, ok := out.(*fileOut); ok && err == nil {
		h.Set("Content-Type", "text/csv; charset=utf-8")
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
