package server

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"slices"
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

// What a sign-in needs. Any one of the permissions is enough. Who writes and signs is looked
// up besides: the setup names the medical directors.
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

func manager(q ask) bool { return allowed(q.Request, q.agency, manage) }

// inside says whether this person writes or signs: a manager or a medical director.
func (s *Server) inside(q ask) (bool, error) {
	if manager(q) {
		return true, nil
	}
	set, _, err := s.settings(q.Context(), s.DB, q.agency)
	return set.director(q.who) != nil, err
}

func (s *Server) mayWrite(q ask) error {
	yes, err := s.inside(q)
	if err == nil && !yes {
		err = no(403, "not_allowed", "Only managers and medical directors may do this.")
	}
	return err
}

// self is the staff ID of whoever asks, or nothing when they are not on the staff list.
func (s *Server) self(q ask) (id string, err error) {
	err = s.DB.QueryRow(q.Context(), `SELECT staff_id FROM protocols.people WHERE agency_id=$1 AND lower(staff_id)=lower($2) AND active`, q.agency, q.who).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return id, err
}

func (s *Server) dayOr(day string) (string, error) {
	if day == "" {
		return s.today().Format(isoDay), nil
	}
	_, err := s.day(day)
	return day, err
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
		s.reply(w, r, map[string]any{"ok": true, "part": "protocols"}, nil)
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

	// For the crew program, which carries the book to the phones, and for others such as quality.
	// Without a key and without the shared sign-in, only this computer can ask.
	program := func(pattern string, f func(*Server, *http.Request, string) (any, error)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			_, key, _ := r.BasicAuth()
			if (s.Key != "" || s.Gated) && (s.Key == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.Key)) != 1) {
				s.reply(w, r, nil, no(401, "program_key", "This address is for a program with the key in LM_PROTOCOLS_KEY."))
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
	program("GET /api/v1/book", func(s *Server, r *http.Request, agency string) (any, error) {
		day, err := s.dayOr(r.URL.Query().Get("day"))
		if err != nil {
			return nil, err
		}
		l, err := s.Book(r.Context(), agency, day, r.URL.Query().Get("staff_id"))
		return map[string]any{"agency_id": agency, "day": day, "documents": l}, err
	})
	program("GET /api/v1/file", func(s *Server, r *http.Request, agency string) (any, error) {
		f, err := s.file(r.Context(), agency, r.URL.Query().Get("version_id"))
		if err != nil {
			return nil, err
		}
		return f, nil
	})
	program("POST /api/v1/read", func(s *Server, r *http.Request, agency string) (any, error) {
		in, err := read[struct {
			StaffID   string    `json:"staff_id"`
			VersionID string    `json:"version_id"`
			Answers   []int     `json:"answers"`
			At        time.Time `json:"read_at"`
		}](ask{Request: r})
		if err != nil {
			return nil, err
		}
		return ok, s.Read(r.Context(), agency, in.StaffID, in.VersionID, in.StaffID, in.Answers, in.At, false)
	})

	on("GET "+a+"/book", look, func(s *Server, q ask) (any, error) {
		day, err := s.dayOr(q.URL.Query().Get("day"))
		if err != nil {
			return nil, err
		}
		me, err := s.self(q)
		if err != nil {
			return nil, err
		}
		l, err := s.Book(q.Context(), q.agency, day, me)
		return map[string]any{"day": day, "staff_id": me, "documents": l}, err
	})
	on("GET "+a+"/documents/{id}", look, func(s *Server, q ask) (any, error) {
		d, err := s.doc(q.Context(), s.DB, q.agency, q.PathValue("id"))
		if err != nil {
			return nil, err
		}
		inside, err := s.inside(q)
		if err != nil {
			return nil, err
		}
		if !inside { // a draft is for those who write and sign
			d.Versions = slices.DeleteFunc(d.Versions, func(v Version) bool { return v.SignedAt == nil })
		}
		me, err := s.self(q)
		if err != nil {
			return nil, err
		}
		got, err := s.reads(q.Context(), s.DB, q.agency, me)
		if err != nil {
			return nil, err
		}
		mine := map[string]time.Time{}
		for _, v := range d.Versions {
			if t, ok := got[v.VersionID+"|"+me]; ok && me != "" {
				mine[v.VersionID] = t
			}
		}
		now := d.on(s.today().Format(isoDay))
		id := ""
		if now != nil {
			id = now.VersionID
		}
		return map[string]any{"document": d, "in_force": id, "read": mine, "staff_id": me}, nil
	})
	doc := func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Kind    string   `json:"kind"`
			Section string   `json:"section"`
			Title   string   `json:"title"`
			Subject string   `json:"subject"`
			Levels  []string `json:"levels"`
		}](q)
		if err == nil {
			err = s.mayWrite(q)
		}
		if err != nil {
			return nil, err
		}
		id, err := s.SaveDoc(q.Context(), q.agency, q.who, q.PathValue("id"), Doc{Kind: in.Kind, Section: in.Section, Title: in.Title, Subject: in.Subject, Levels: in.Levels})
		return map[string]any{"doc_id": id}, err
	}
	on("POST "+a+"/documents", look, doc)
	on("PUT "+a+"/documents/{id}", look, doc)
	on("POST "+a+"/documents/{id}/draft", look, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Saves     int        `json:"saves"`
			Text      string     `json:"text"`
			Questions []Question `json:"questions"`
			From      string     `json:"from_date"`
			Change    string     `json:"change"`
			MustRead  bool       `json:"must_read"`
		}](q)
		if err == nil {
			err = s.mayWrite(q)
		}
		if err != nil {
			return nil, err
		}
		id, err := s.Draft(q.Context(), q.agency, q.who, q.PathValue("id"), Version{Saves: in.Saves, Text: in.Text, Questions: in.Questions, From: in.From, Change: in.Change, MustRead: in.MustRead})
		return map[string]any{"version_id": id, "saves": in.Saves + 1}, err
	})
	on("POST "+a+"/documents/{id}/draft/file", look, func(s *Server, q ask) (any, error) {
		if err := s.mayWrite(q); err != nil {
			return nil, err
		}
		b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, biggest))
		if err != nil {
			return nil, no(413, "too_big", "A file may have up to 20 MB.")
		}
		if len(b) == 0 {
			return nil, no(400, "bad_file", "The file is empty.")
		}
		return ok, s.DraftFile(q.Context(), q.agency, q.who, q.PathValue("id"), q.URL.Query().Get("name"), b)
	})
	on("POST "+a+"/documents/{id}/draft/file/remove", look, func(s *Server, q ask) (any, error) {
		if err := s.mayWrite(q); err != nil {
			return nil, err
		}
		return ok, s.DraftFile(q.Context(), q.agency, q.who, q.PathValue("id"), "", nil)
	})
	on("POST "+a+"/documents/{id}/draft/drop", look, func(s *Server, q ask) (any, error) {
		if err := s.mayWrite(q); err != nil {
			return nil, err
		}
		return ok, s.Drop(q.Context(), q.agency, q.who, q.PathValue("id"))
	})
	on("POST "+a+"/documents/{id}/draft/sign", look, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Saves int    `json:"saves"`
			Name  string `json:"name"`
			Title string `json:"title"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Sign(q.Context(), q.agency, q.who, q.PathValue("id"), in.Saves, in.Name, in.Title, manager(q))
	})
	on("POST "+a+"/documents/{id}/end", look, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			LastDay string `json:"last_day"`
			Why     string `json:"why"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.End(q.Context(), q.agency, q.who, q.PathValue("id"), in.LastDay, in.Why, manager(q))
	})
	on("POST "+a+"/versions/{id}/reviewed", look, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Note string `json:"note"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Reviewed(q.Context(), q.agency, q.who, q.PathValue("id"), in.Note, manager(q))
	})
	on("POST "+a+"/versions/{id}/read", look, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			StaffID string `json:"staff_id"` // of somebody else, whose signature is on paper
			Answers []int  `json:"answers"`
		}](q)
		if err != nil {
			return nil, err
		}
		me, err := s.self(q)
		if err != nil {
			return nil, err
		}
		if in.StaffID != "" && in.StaffID != me {
			if !manager(q) {
				return nil, no(403, "not_allowed", "Your sign-in does not allow this.")
			}
			return ok, s.Read(q.Context(), q.agency, q.who, q.PathValue("id"), in.StaffID, nil, time.Time{}, true)
		}
		if me == "" {
			return nil, no(409, "nobody", "This sign-in belongs to nobody on the staff list, so there is nobody to write it down for.")
		}
		return ok, s.Read(q.Context(), q.agency, q.who, q.PathValue("id"), me, in.Answers, time.Time{}, false)
	})
	on("GET "+a+"/files/{id}", look, func(s *Server, q ask) (any, error) {
		_, v, err := s.ofVersion(q.Context(), s.DB, q.agency, q.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if inside, err := s.inside(q); err != nil || v.SignedAt == nil && !inside {
			return nil, cmp.Or(err, no(404, "no_file", "There is no such file."))
		}
		f, err := s.file(q.Context(), q.agency, q.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return f, nil
	})
	on("GET "+a+"/work", look, func(s *Server, q ask) (any, error) {
		if err := s.mayWrite(q); err != nil {
			return nil, err
		}
		return s.Desk(q.Context(), q.agency, q.who)
	})
	on("GET "+a+"/readers", look, func(s *Server, q ask) (any, error) {
		if err := s.mayWrite(q); err != nil {
			return nil, err
		}
		return s.Readers(q.Context(), q.agency)
	})
	on("POST "+a+"/import", look, func(s *Server, q ask) (any, error) {
		in, err := read[struct {
			Kind  string `json:"kind"`
			Text  string `json:"text"`
			Apply bool   `json:"apply"`
		}](q)
		if err == nil {
			err = s.mayWrite(q)
		}
		if err != nil {
			return nil, err
		}
		return s.Import(q.Context(), q.agency, q.who, in.Kind, in.Text, in.Apply)
	})
	on("GET "+a+"/people", manage, func(s *Server, q ask) (any, error) {
		l, err := s.people(q.Context(), s.DB, q.agency)
		return map[string]any{"people": l}, err
	})
	person := func(s *Server, q ask) (any, error) {
		in, err := read[Person](q)
		if err != nil {
			return nil, err
		}
		id, err := s.SavePerson(q.Context(), q.agency, q.who, q.PathValue("id"), in)
		return map[string]any{"staff_id": id}, err
	}
	on("POST "+a+"/people", manage, person)
	on("PUT "+a+"/people/{id}", manage, person)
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
		h = pass.FromEnv("protocols").Guard([]string{"/healthz", "/api/v1/book", "/api/v1/file", "/api/v1/read"}, h)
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
	rows, err := s.DB.Query(r.Context(), `SELECT agency_id, name, timezone, settings FROM protocols.agencies ORDER BY name, agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID     string `json:"agency_id"`
		Name   string `json:"name"`
		Manage bool   `json:"may_manage"`
		Write  bool   `json:"may_write"` // and sign policies, or protocols for a medical director
		Doctor bool   `json:"director"`
		Zone   string `json:"zone"`
		Today  string `json:"today"`
	}
	list := []row{}
	var a row
	var set Settings
	_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.Name, &a.Zone, &set}, func() error {
		if allowed(r, a.ID, look) {
			a.Manage = allowed(r, a.ID, manage)
			a.Doctor = set.director(name(r)) != nil
			a.Write = a.Manage || a.Doctor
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
	rows, err := s.DB.Query(q.Context(), `SELECT * FROM (SELECT e.seq, e.at, e.who, e.what, coalesce(p.name,'') AS person, e.detail FROM protocols.events e LEFT JOIN protocols.people p USING (agency_id, staff_id) WHERE e.agency_id=$1 AND ($2=0 OR e.seq<$2) ORDER BY e.seq DESC LIMIT 200) x ORDER BY seq DESC`, q.agency, before)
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
