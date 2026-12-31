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

	"loadedmile/hiring/law"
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
		s.reply(w, r, map[string]any{"ok": true, "part": "hiring"}, nil)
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

	keyed := func(l [][2]string) []map[string]string {
		out := []map[string]string{}
		for _, x := range l {
			out = append(out, map[string]string{"key": x[0], "name": x[1]})
		}
		return out
	}
	type person struct {
		Version int       `json:"version"`
		Name    string    `json:"name"`
		Opening string    `json:"opening_id"`
		Facts   law.Facts `json:"facts"`
		Form    Form      `json:"form"`
	}
	// These pages hold what people wrote about themselves, so they are for those who manage people.
	on("GET "+a+"/people", manage, func(s *Server, q ask) (any, error) {
		out, err := s.People(q.Context(), q.agency)
		if err == nil {
			out["jobs"], out["parts"] = keyed(law.Jobs), keyed(law.Parts)
		}
		return out, err
	})
	on("GET "+a+"/due", manage, func(s *Server, q ask) (any, error) { return s.Due(q.Context(), q.agency) })
	on("POST "+a+"/people", manage, func(s *Server, q ask) (any, error) {
		in, err := read[person](q)
		if err != nil {
			return nil, err
		}
		id, err := s.Add(q.Context(), q.agency, q.who, in.Name, in.Opening, in.Facts, in.Form)
		return map[string]any{"person_id": id}, err
	})
	on("GET "+a+"/people/{id}", manage, func(s *Server, q ask) (any, error) { return s.One(q.Context(), q.agency, q.PathValue("id")) })
	on("PUT "+a+"/people/{id}", manage, func(s *Server, q ask) (any, error) {
		in, err := read[person](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Save(q.Context(), q.agency, q.who, q.PathValue("id"), in.Version, in.Name, in.Opening, in.Facts, in.Form)
	})
	on("POST "+a+"/people/{id}/notes", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Words string `json:"words"`
		}](q)
		if err != nil {
			return nil, err
		}
		id, err := s.Note(q.Context(), q.agency, q.who, q.PathValue("id"), in.Words)
		return map[string]any{"note_id": id}, err
	})
	on("POST "+a+"/people/{id}/erase", manage, func(s *Server, q ask) (any, error) {
		return ok, s.Erase(q.Context(), q.agency, q.who, q.PathValue("id"))
	})
	on("POST "+a+"/people/{id}/files", manage, func(s *Server, q ask) (any, error) {
		b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, biggest))
		if err != nil {
			return nil, no(413, "too_big", "A file may have up to 10 MB.")
		}
		id, err := s.NewFile(q.Context(), q.agency, q.who, q.PathValue("id"), q.URL.Query().Get("name"), b)
		return map[string]any{"file_id": id}, err
	})
	on("GET "+a+"/files/{id}", manage, func(s *Server, q ask) (any, error) {
		f, err := s.file(q.Context(), q.agency, q.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return f, nil
	})
	on("POST "+a+"/people/{id}/steps/{step}", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			On     string `json:"done_on"`
			Needed bool   `json:"needed"`
			Note   string `json:"note"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Did(q.Context(), q.agency, q.who, q.PathValue("id"), q.PathValue("step"), in.On, in.Needed, in.Note)
	})
	on("POST "+a+"/people/{id}/steps/{step}/undo", manage, func(s *Server, q ask) (any, error) {
		return ok, s.Undo(q.Context(), q.agency, q.who, q.PathValue("id"), q.PathValue("step"))
	})
	on("POST "+a+"/openings", manage, func(s *Server, q ask) (any, error) {
		in, err := read[Opening](q)
		if err != nil {
			return nil, err
		}
		id, err := s.SaveOpening(q.Context(), q.agency, q.who, in)
		return map[string]any{"opening_id": id}, err
	})
	on("GET "+a+"/numbers", manage, func(s *Server, q ask) (any, error) {
		return s.Numbers(q.Context(), q.agency, q.URL.Query().Get("from"), q.URL.Query().Get("to"))
	})
	on("GET "+a+"/settings", manage, func(s *Server, q ask) (any, error) {
		set, v, err := s.settings(q.Context(), s.DB, q.agency)
		return map[string]any{"version": v, "settings": set, "dispatch": s.Dispatch != nil, "parts": keyed(law.Parts)}, err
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
		h = pass.FromEnv("hiring").Guard([]string{"/healthz"}, h)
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
	rows, err := s.DB.Query(r.Context(), `SELECT agency_id, name, timezone FROM hiring.agencies ORDER BY name, agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID    string `json:"agency_id"`
		Name  string `json:"name"`
		Zone  string `json:"zone"`
		Today string `json:"today"`
	}
	list := []row{}
	var a row
	_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.Name, &a.Zone}, func() error {
		if allowed(r, a.ID, manage) {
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
	rows, err := s.DB.Query(q.Context(), `SELECT * FROM (SELECT e.seq, e.at, e.who, e.what, e.staff_id, coalesce(p.name,'') AS person, e.detail FROM hiring.events e LEFT JOIN hiring.people p ON p.person_id=e.staff_id WHERE e.agency_id=$1 AND ($2=0 OR e.seq<$2) ORDER BY e.seq DESC LIMIT 200) x ORDER BY seq DESC`, q.agency, before)
	if err != nil {
		return nil, err
	}
	type row struct {
		Seq    int64     `json:"seq"`
		At     time.Time `json:"at"`
		Who    string    `json:"who"`
		What   string    `json:"what"`
		Of     string    `json:"person_id"`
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
