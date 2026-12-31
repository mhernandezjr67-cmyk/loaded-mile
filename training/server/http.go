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

	"loadedmile/state/pass"
	"loadedmile/state/site"
	"loadedmile/training/need"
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

// What a sign-in needs. Any one of the permissions is enough. Only those who manage people
// change anything, and see what is about health.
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

// own refuses a person who puts something on their own file.
func own(who, staff string) error {
	if strings.EqualFold(staff, who) {
		return no(403, "own", "Somebody else has to put this on your own file.")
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
		s.reply(w, r, map[string]any{"ok": true, "part": "training"}, nil)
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

	// For a program such as hours, and not for a person. Without a key and without the shared
	// sign-in, only this computer can ask.
	m.HandleFunc("GET /api/v1/attended", func(w http.ResponseWriter, r *http.Request) {
		_, key, _ := r.BasicAuth()
		if (s.Key != "" || s.Gated) && (s.Key == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.Key)) != 1) {
			s.reply(w, r, nil, no(401, "program_key", "This address is for a program with the key in LM_TRAINING_KEY."))
			return
		}
		list, err := s.Attended(r.Context(), r.URL.Query().Get("from"), r.URL.Query().Get("to"))
		s.reply(w, r, map[string]any{"classes": list}, err)
	})

	private := func(q ask) bool { return allowed(q.Request, q.agency, manage) }
	why := func(q ask) (string, error) {
		in, err := read[struct {
			Why string `json:"why"`
		}](q)
		return in.Why, err
	}
	on("GET "+a+"/today", look, func(s *Server, q ask) (any, error) { return s.Today(q.Context(), q.agency, private(q)) })
	on("GET "+a+"/people/{id}", look, func(s *Server, q ask) (any, error) {
		return s.One(q.Context(), q.agency, q.PathValue("id"), private(q))
	})
	person := func(s *Server, q ask) (any, error) {
		in, err := read[Person](q)
		if err != nil {
			return nil, err
		}
		if id := q.PathValue("id"); id != "" {
			in.StaffID = id
		}
		if err := own(q.who, in.StaffID); err != nil { // their level decides what they need
			return nil, err
		}
		id, err := s.SavePerson(q.Context(), q.agency, q.who, in)
		return map[string]any{"staff_id": id}, err
	}
	on("POST "+a+"/people", manage, person)
	on("PUT "+a+"/people/{id}", manage, person)
	on("POST "+a+"/people/{id}/papers", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			need.Paper
			Note string `json:"note"`
		}](q)
		if err == nil {
			err = own(q.who, q.PathValue("id"))
		}
		if err != nil {
			return nil, err
		}
		id, err := s.NewPaper(q.Context(), q.agency, q.who, q.PathValue("id"), Paper{Paper: in.Paper, Note: in.Note})
		return map[string]any{"paper_id": id}, err
	})
	on("POST "+a+"/papers/{id}/checked", manage, func(s *Server, q ask) (any, error) {
		return ok, s.Checked(q.Context(), q.agency, q.who, q.PathValue("id"))
	})
	on("POST "+a+"/papers/{id}/undo", manage, func(s *Server, q ask) (any, error) {
		w, err := why(q)
		if err != nil {
			return nil, err
		}
		return ok, s.Undo(q.Context(), q.agency, q.who, "paper", q.PathValue("id"), w)
	})
	on("POST "+a+"/people/{id}/credits", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			need.Credit
			Approval string `json:"approval"`
		}](q)
		if err == nil {
			err = own(q.who, q.PathValue("id"))
		}
		if err != nil {
			return nil, err
		}
		id, err := s.NewCredit(q.Context(), q.agency, q.who, q.PathValue("id"), Credit{Credit: in.Credit, Approval: in.Approval})
		return map[string]any{"credit_id": id}, err
	})
	on("POST "+a+"/credits/{id}/undo", manage, func(s *Server, q ask) (any, error) {
		w, err := why(q)
		if err != nil {
			return nil, err
		}
		return ok, s.Undo(q.Context(), q.agency, q.who, "credit", q.PathValue("id"), w)
	})
	on("POST "+a+"/files/{of}", manage, func(s *Server, q ask) (any, error) {
		b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, biggest))
		if err != nil {
			return nil, no(413, "too_big", "A file may have up to 10 MB.")
		}
		id, err := s.NewFile(q.Context(), q.agency, q.who, q.PathValue("of"), q.URL.Query().Get("name"), b)
		return map[string]any{"file_id": id}, err
	})
	on("GET "+a+"/files/{id}", look, func(s *Server, q ask) (any, error) {
		f, err := s.file(q.Context(), q.agency, q.PathValue("id"), private(q))
		if err != nil {
			return nil, err
		}
		return f, nil
	})
	on("GET "+a+"/classes", look, func(s *Server, q ask) (any, error) {
		l, err := s.classes(q.Context(), s.DB, q.agency, "")
		return map[string]any{"classes": l}, err
	})
	class := func(s *Server, q ask) (any, error) {
		in, err := read[Class](q)
		if err != nil {
			return nil, err
		}
		in.ClassID = q.PathValue("id")
		id, err := s.SaveClass(q.Context(), q.agency, q.who, in)
		return map[string]any{"class_id": id}, err
	}
	on("POST "+a+"/classes", manage, class)
	on("PUT "+a+"/classes/{id}", manage, class)
	on("POST "+a+"/classes/{id}/hold", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Came []string `json:"came"`
		}](q)
		if err != nil {
			return nil, err
		}
		return s.Hold(q.Context(), q.agency, q.who, q.PathValue("id"), in.Came)
	})
	on("POST "+a+"/classes/{id}/cancel", manage, func(s *Server, q ask) (any, error) {
		return ok, s.Cancel(q.Context(), q.agency, q.who, q.PathValue("id"))
	})
	on("GET "+a+"/gaps", look, func(s *Server, q ask) (any, error) {
		return s.Gaps(q.Context(), q.agency, q.URL.Query().Get("from"), q.URL.Query().Get("to"), private(q))
	})
	on("GET "+a+"/current", look, func(s *Server, q ask) (any, error) {
		return s.Current(q.Context(), q.agency, q.URL.Query().Get("day"))
	})
	on("GET "+a+"/staff-list", manage, func(s *Server, q ask) (any, error) { return s.StaffList(q.Context(), q.agency) })
	kind := func(s *Server, q ask) (any, error) {
		in, err := read[need.Kind](q)
		if err != nil {
			return nil, err
		}
		in.ID = q.PathValue("id")
		id, err := s.SaveKind(q.Context(), q.agency, q.who, in)
		return map[string]any{"kind_id": id}, err
	}
	on("POST "+a+"/kinds", manage, kind)
	on("PUT "+a+"/kinds/{id}", manage, kind)
	on("POST "+a+"/import", manage, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Text  string `json:"text"`
			Apply bool   `json:"apply"`
		}](q)
		if err != nil {
			return nil, err
		}
		return s.Import(q.Context(), q.agency, q.who, in.Text, in.Apply)
	})
	on("POST "+a+"/from-dispatch", manage, func(s *Server, q ask) (any, error) {
		n, err := s.FromDispatch(q.Context(), q.agency, q.who)
		return map[string]any{"papers": n}, err
	})
	on("GET "+a+"/events", manage, (*Server).events)

	var h http.Handler = m
	if s.Gated {
		h = pass.FromEnv("training").Guard([]string{"/healthz", "/api/v1/attended"}, h)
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
	rows, err := s.DB.Query(r.Context(), `SELECT agency_id, name, timezone FROM training.agencies ORDER BY name, agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID     string `json:"agency_id"`
		Name   string `json:"name"`
		Manage bool   `json:"may_manage"`
		Zone   string `json:"zone"`
		Today  string `json:"today"`
	}
	list := []row{}
	var a row
	_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.Name, &a.Zone}, func() error {
		if allowed(r, a.ID, look) {
			a.Manage = allowed(r, a.ID, manage)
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
	rows, err := s.DB.Query(q.Context(), `SELECT * FROM (SELECT e.seq, e.at, e.who, e.what, coalesce(p.name,'') AS person, e.detail FROM training.events e LEFT JOIN training.people p USING (agency_id, staff_id) WHERE e.agency_id=$1 AND ($2=0 OR e.seq<$2) ORDER BY e.seq DESC LIMIT 200) x ORDER BY seq DESC`, q.agency, before)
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
