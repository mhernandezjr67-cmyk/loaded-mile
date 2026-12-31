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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/quality/measure"
	"loadedmile/state/pass"
	"loadedmile/state/site"
)

// Files readies the screens.
func (s *Server) Files(web fs.FS) (err error) {
	s.files, err = site.Read(web)
	return err
}

const cookie = "lm_quality"

type ask struct {
	*http.Request
	w http.ResponseWriter
	p *Person // who is asking; nil only where nobody has to be signed in
}

type fileOut struct {
	name, kind string
	b          []byte
}

// who finds the person behind a request at an agency.
func (s *Server) who(r *http.Request, agency string) (*Person, error) {
	if s.Gated {
		p := pass.From(r.Context())
		if p == nil {
			return nil, nil
		}
		return s.person(r.Context(), `agency_id=$1 AND user_id=upper($2)`, agency, p.UserID)
	}
	token := ""
	if c, err := r.Cookie(cookie); err == nil {
		token = c.Value
	}
	if token == "" {
		return nil, nil
	}
	var id string
	err := s.DB.QueryRow(r.Context(), `SELECT person_id FROM quality.sessions WHERE token_hash=$1 AND expires_at>$2`, digest(token), s.Now()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := s.person(r.Context(), `person_id=$1`, id)
	if p != nil && agency != "" && p.AgencyID != agency {
		return nil, no(403, "not_allowed", "Your sign-in is for another agency.")
	}
	return p, err
}

var (
	errSignIn = no(401, "sign_in", "Sign in first.")
	errTeam   = no(403, "not_on_team", "You are not on this agency's quality team. Ask the medical director to add you.")
)

// Handler gives the screens and the JSON addresses.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	on := func(pattern string, roles string, f func(ask) (any, error)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			p, err := s.who(r, r.PathValue("agency_id"))
			if err == nil && roles != "" {
				switch {
				case p == nil && s.Gated:
					err = errTeam
				case p == nil:
					err = errSignIn
				case !slices.Contains(strings.Fields(roles), p.Role):
					err = no(403, "not_allowed", "Your part in quality work does not include this.")
				}
			}
			var out any
			if err == nil {
				out, err = f(ask{r, w, p})
			}
			s.reply(w, r, out, err)
		})
	}
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, stop := context.WithTimeout(r.Context(), 3*time.Second)
		defer stop()
		if err := s.DB.Ping(ctx); err != nil {
			s.reply(w, r, nil, &Refusal{503, "no_database", "The database does not answer.", nil})
			return
		}
		s.reply(w, r, map[string]any{"ok": true, "part": "quality"}, nil)
	})
	m.Handle("GET /", s.files)

	const (
		a        = "/api/agencies/{agency_id}"
		team     = "director reviewer"
		director = "director"
		anyone   = "director reviewer crew"
	)
	on("GET /api/me", "", s.me)
	on("POST /api/sign-in", "", s.signIn)
	on("POST /api/sign-out", "", func(q ask) (any, error) {
		if c, err := q.Cookie(cookie); err == nil {
			if _, err := s.DB.Exec(q.Context(), `DELETE FROM quality.sessions WHERE token_hash=$1`, digest(c.Value)); err != nil {
				return nil, err
			}
		}
		http.SetCookie(q.w, &http.Cookie{Name: cookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		return map[string]any{"signed_out": true}, nil
	})
	on("POST "+a+"/start", "", s.start)

	on("GET "+a+"/reviews", team, func(q ask) (any, error) {
		v := q.URL.Query()
		from, _ := strconv.Atoi(v.Get("from"))
		list, more, err := s.Reviews(q.Context(), q.p, Find{v.Get("status"), v.Get("reason"), v.Get("crew"), clip(v.Get("q"), 100), from})
		if err != nil {
			return nil, err
		}
		counts, err := s.counts(q.Context(), q.p)
		return map[string]any{"reviews": list, "more": more, "counts": counts}, err
	})
	on("POST "+a+"/reviews/next", team, func(q ask) (any, error) {
		trip, err := s.Next(q.Context(), q.p)
		return map[string]any{"trip_id": trip}, err
	})
	on("GET "+a+"/reviews/{trip_id}", team, func(q ask) (any, error) { return s.Look(q.Context(), q.p, q.PathValue("trip_id")) })
	act := func(name string, f func(ask, string) error) {
		on("POST "+a+"/reviews/{trip_id}/"+name, team, func(q ask) (any, error) {
			return map[string]any{"ok": true}, f(q, q.PathValue("trip_id"))
		})
	}
	act("open", func(q ask, trip string) error { return s.Open(q.Context(), q.p, trip) })
	act("put-back", func(q ask, trip string) error { return s.PutBack(q.Context(), q.p, trip) })
	act("send-up", func(q ask, trip string) error {
		var in struct {
			Note string `json:"note"`
		}
		if err := body(q, &in); err != nil {
			return err
		}
		return s.SendUp(q.Context(), q.p, trip, in.Note)
	})
	act("finish", func(q ask, trip string) error {
		var in struct {
			Outcome string `json:"outcome"`
			Note    string `json:"note"`
		}
		if err := body(q, &in); err != nil {
			return err
		}
		return s.Finish(q.Context(), q.p, trip, in.Outcome, in.Note)
	})
	act("notes", func(q ask, trip string) error {
		var in struct {
			Kind string `json:"kind"`
			Body string `json:"body"`
		}
		if err := body(q, &in); err != nil {
			return err
		}
		return s.Write(q.Context(), q.p, trip, in.Kind, in.Body)
	})
	on("PUT "+a+"/reviews/{trip_id}/answers", team, func(q ask) (any, error) {
		var in struct {
			Edits   int      `json:"edits"`
			Answers []Answer `json:"answers"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		n, err := s.Save(q.Context(), q.p, q.PathValue("trip_id"), in.Edits, in.Answers)
		return map[string]any{"edits": n}, err
	})

	on("GET "+a+"/charts", team, s.charts)
	on("POST "+a+"/charts/{trip_id}/review", team, func(q ask) (any, error) {
		var in struct {
			Why string `json:"why"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.Pick(q.Context(), q.p, q.PathValue("trip_id"), in.Why)
	})
	on("POST "+a+"/files", team, func(q ask) (any, error) {
		b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, 200<<20))
		if err != nil {
			return nil, no(413, "too_big", "A file may have up to 200 MB.")
		}
		got, err := s.Take(q.Context(), q.p.AgencyID, "", b)
		if err != nil {
			return nil, err
		}
		return got, s.event(q.Context(), s.DB, q.p, "file_read", "", got)
	})

	on("GET "+a+"/months", team, func(q ask) (any, error) {
		m, err := s.Months(q.Context(), q.p.AgencyID)
		return map[string]any{"months": m}, err
	})
	on("GET "+a+"/report", team, func(q ask) (any, error) {
		r, err := s.Report(q.Context(), q.p.AgencyID, q.URL.Query().Get("month"))
		if err != nil {
			return nil, err
		}
		if q.URL.Query().Get("as") == "csv" {
			return &fileOut{"quality-" + r.Month + ".csv", "text/csv; charset=utf-8", r.CSV()}, s.event(q.Context(), s.DB, q.p, "report_saved", "", map[string]string{"month": r.Month})
		}
		return r, nil
	})
	on("GET "+a+"/measures/{measure}", team, func(q ask) (any, error) {
		return s.Measure(q.Context(), q.p, q.PathValue("measure"), q.URL.Query().Get("month"))
	})
	on("GET "+a+"/tasks", team, func(q ask) (any, error) {
		t, err := s.tasks(q.Context(), `t.agency_id=$1`, q.p.AgencyID, s.today())
		return map[string]any{"tasks": t}, err
	})
	on("POST "+a+"/tasks", team, func(q ask) (any, error) {
		var in struct {
			TripID string `json:"trip_id"`
			CrewID string `json:"crew_id"`
			What   string `json:"what"`
			Due    string `json:"due"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		id, err := s.NewTask(q.Context(), q.p, Task{TripID: in.TripID, CrewID: in.CrewID, What: in.What, Due: in.Due})
		return map[string]any{"task_id": id}, err
	})
	on("POST "+a+"/tasks/{task_id}/done", team, func(q ask) (any, error) {
		var in struct {
			Note string `json:"note"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.DoneTask(q.Context(), q.p, q.PathValue("task_id"), in.Note)
	})

	on("GET "+a+"/mine", anyone, func(q ask) (any, error) { return s.Mine(q.Context(), q.p) })
	on("GET "+a+"/mine/{trip_id}", anyone, func(q ask) (any, error) { return s.MyCall(q.Context(), q.p, q.PathValue("trip_id")) })
	on("POST "+a+"/mine/{trip_id}/reply", anyone, func(q ask) (any, error) {
		var in struct {
			Body string `json:"body"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.Reply(q.Context(), q.p, q.PathValue("trip_id"), in.Body)
	})

	on("GET "+a+"/settings", team, func(q ask) (any, error) {
		set, v, err := s.settings(q.Context(), s.DB, q.p.AgencyID)
		if err != nil {
			return nil, err
		}
		var readAt *time.Time
		var trouble string
		if err := s.DB.QueryRow(q.Context(), `SELECT read_at, read_error FROM quality.agencies WHERE agency_id=$1`, q.p.AgencyID).Scan(&readAt, &trouble); err != nil {
			return nil, err
		}
		type about struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Asks  string `json:"asks"`
		}
		ms := []about{}
		for _, d := range measure.All {
			ms = append(ms, about{d.ID, d.Title, d.Asks})
		}
		crew, err := s.crewNames(q.Context(), q.p.AgencyID)
		return map[string]any{"version": v, "settings": set, "reasons": measure.Reasons, "measures": ms, "crew": crew, "charting": map[string]any{"connected": s.Charts != nil, "read_at": readAt, "error": trouble}}, err
	})
	on("PUT "+a+"/settings", director, func(q ask) (any, error) {
		var in struct {
			Version  int      `json:"version"`
			Settings Settings `json:"settings"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		return map[string]any{"version": in.Version + 1}, s.SaveSettings(q.Context(), q.p, in.Version, in.Settings)
	})
	on("GET "+a+"/people", director, func(q ask) (any, error) {
		p, err := s.People(q.Context(), q.p.AgencyID)
		return map[string]any{"people": p, "gated": s.Gated}, err
	})
	save := func(q ask) (any, error) {
		var in struct {
			UserID string `json:"user_id"`
			Name   string `json:"name"`
			Role   string `json:"role"`
			CrewID string `json:"crew_id"`
			Active *bool  `json:"active"`
			PIN    string `json:"pin"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		p := Person{PersonID: q.PathValue("person_id"), AgencyID: q.p.AgencyID, UserID: in.UserID, Name: in.Name, Role: in.Role, CrewID: in.CrewID, Active: in.Active == nil || *in.Active}
		if p.PersonID == "" && in.PIN == "" && !s.Gated {
			return nil, no(400, "no_pin", "Give them a PIN of at least 6 characters.")
		}
		return s.SavePerson(q.Context(), q.p, p, in.PIN)
	}
	on("POST "+a+"/people", director, save)
	on("PUT "+a+"/people/{person_id}", director, save)
	on("GET "+a+"/events", director, s.events)

	var h http.Handler = m
	if s.Gated {
		h = pass.FromEnv("quality").Guard([]string{"/healthz"}, h)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status, code, words := site.Refused(r, s.Gated); status != 0 {
			s.reply(w, r, nil, no(status, code, "%s", words))
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) crewNames(ctx context.Context, agency string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := s.DB.Query(ctx, `SELECT crew_id, name FROM quality.crew WHERE agency_id=$1`, agency)
	if err != nil {
		return nil, err
	}
	var id, name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error { out[id] = name; return nil })
	return out, err
}

type agencyFor struct {
	AgencyID string  `json:"agency_id"`
	Name     string  `json:"name"`
	Person   *Person `json:"person"`    // this person's part there, or null
	MayStart bool    `json:"may_start"` // they may become the first medical director here
}

// me says who is asking and where they have a part.
func (s *Server) me(q ask) (any, error) {
	rows, err := s.DB.Query(q.Context(), `SELECT a.agency_id, a.name, EXISTS (SELECT 1 FROM quality.people p WHERE p.agency_id=a.agency_id AND p.role='director' AND p.active) FROM quality.agencies a ORDER BY a.name, a.agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID, Name string
		Has      bool
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return nil, err
	}
	out := []agencyFor{}
	if s.Gated {
		g := pass.From(q.Context())
		for _, a := range all {
			p, err := s.who(q.Request, a.ID)
			if err != nil {
				return nil, err
			}
			start := !a.Has && g.Can("people.manage", a.ID)
			if p != nil || start {
				out = append(out, agencyFor{a.ID, a.Name, p, start})
			}
		}
		return map[string]any{"gated": true, "user_id": g.UserID, "name": g.Name, "agencies": out}, nil
	}
	p, err := s.who(q.Request, "")
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		if p == nil {
			out = append(out, agencyFor{AgencyID: a.ID, Name: a.Name})
		} else if a.ID == p.AgencyID {
			out = append(out, agencyFor{a.ID, a.Name, p, false})
		}
	}
	return map[string]any{"gated": false, "signed_in": p != nil, "agencies": out}, nil
}

func (s *Server) signIn(q ask) (any, error) {
	if s.Gated {
		return nil, no(400, "gated", "The shared sign-in is used here.")
	}
	var in struct {
		AgencyID string `json:"agency_id"`
		UserID   string `json:"user_id"`
		PIN      string `json:"pin"`
	}
	if err := body(q, &in); err != nil {
		return nil, err
	}
	token, p, err := s.SignIn(q.Context(), in.AgencyID, in.UserID, in.PIN)
	if err != nil {
		return nil, err
	}
	http.SetCookie(q.w, &http.Cookie{Name: cookie, Value: token, Path: "/", MaxAge: int(sessionLength.Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: q.TLS != nil})
	return map[string]any{"person": p}, nil
}

// start makes the first medical director at an agency, for someone who may manage
// people in the shared sign-in. After that, only the director adds people.
func (s *Server) start(q ask) (any, error) {
	g := pass.From(q.Context())
	id := q.PathValue("agency_id")
	if !s.Gated || !g.Can("people.manage", id) {
		return nil, no(403, "not_allowed", "Your sign-in does not allow this.")
	}
	var in struct {
		UserID string `json:"user_id"`
		Name   string `json:"name"`
	}
	if err := body(q, &in); err != nil {
		return nil, err
	}
	var has bool
	if err := s.DB.QueryRow(q.Context(), `SELECT EXISTS (SELECT 1 FROM quality.people WHERE agency_id=$1 AND role='director' AND active)`, id).Scan(&has); err != nil {
		return nil, err
	}
	if has {
		return nil, no(409, "has_director", "This agency has a medical director here already, who adds the others.")
	}
	return s.SavePerson(q.Context(), nil, Person{AgencyID: id, UserID: in.UserID, Name: in.Name, Role: "director"}, "")
}

func (s *Server) counts(ctx context.Context, p *Person) (map[string]int, error) {
	out := map[string]int{"waiting": 0, "open": 0, "director": 0, "done": 0}
	rows, err := s.DB.Query(ctx, `SELECT status, count(*)::int FROM quality.reviews WHERE agency_id=$1 GROUP BY 1`, p.AgencyID)
	if err != nil {
		return nil, err
	}
	var k string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&k, &n}, func() error { out[k] = n; return nil }); err != nil {
		return nil, err
	}
	var mine, news, late int
	err = s.DB.QueryRow(ctx, `SELECT (count(*) FILTER (WHERE status='open' AND person_id=$2))::int, (count(*) FILTER (WHERE news IS NOT NULL))::int, (count(*) FILTER (WHERE status<>'done' AND due<$3::date))::int FROM quality.reviews WHERE agency_id=$1`, p.AgencyID, p.PersonID, s.today()).Scan(&mine, &news, &late)
	out["mine"], out["news"], out["late"] = mine, news, late
	return out, err
}

// charts finds any chart, reviewed or not.
func (s *Server) charts(q ask) (any, error) {
	v := q.URL.Query()
	from, _ := strconv.Atoi(v.Get("from"))
	rows, err := s.DB.Query(q.Context(), `SELECT c.trip_id, c.run_number, to_char(c.service_date,'YYYY-MM-DD') AS service_date, c.about, c.crew, c.unit, coalesce(r.status,'') AS review FROM quality.charts c LEFT JOIN quality.reviews r USING (agency_id, trip_id)
		WHERE c.agency_id=$1 AND ($2='' OR position(lower($2) in lower(c.run_number||' '||c.about||' '||c.unit||' '||to_char(c.service_date,'YYYY-MM-DD')||' '||c.trip_id))>0) AND ($3='' OR c.crew @> ARRAY[$3]) ORDER BY c.service_date DESC, c.trip_id DESC LIMIT $4 OFFSET $5`,
		q.p.AgencyID, strings.TrimSpace(clip(v.Get("q"), 100)), v.Get("crew"), pageSize+1, max(from, 0))
	if err != nil {
		return nil, err
	}
	type row struct {
		TripID      string   `json:"trip_id" db:"trip_id"`
		RunNumber   string   `json:"run_number" db:"run_number"`
		ServiceDate string   `json:"service_date" db:"service_date"`
		About       string   `json:"about" db:"about"`
		Crew        []string `json:"crew" db:"crew"`
		Unit        string   `json:"unit" db:"unit"`
		Review      string   `json:"review" db:"review"`
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[row])
	if err != nil {
		return nil, err
	}
	more := len(list) > pageSize
	return map[string]any{"charts": list[:min(len(list), pageSize)], "more": more}, nil
}

func (s *Server) events(q ask) (any, error) {
	before, _ := strconv.ParseInt(q.URL.Query().Get("before"), 10, 64)
	rows, err := s.DB.Query(q.Context(), `SELECT e.seq, e.at, coalesce(p.name,'This program'), e.what, e.trip_id, coalesce(c.run_number,''), e.detail FROM quality.events e LEFT JOIN quality.people p USING (person_id) LEFT JOIN quality.charts c ON c.agency_id=e.agency_id AND c.trip_id=e.trip_id
		WHERE e.agency_id=$1 AND ($2=0 OR e.seq<$2) AND ($3='' OR e.trip_id=$3) ORDER BY e.seq DESC LIMIT 200`, q.p.AgencyID, before, q.URL.Query().Get("trip_id"))
	if err != nil {
		return nil, err
	}
	type event struct {
		Seq       int64           `json:"seq"`
		At        time.Time       `json:"at"`
		By        string          `json:"by"`
		What      string          `json:"what"`
		TripID    string          `json:"trip_id"`
		RunNumber string          `json:"run_number"`
		Detail    json.RawMessage `json:"detail"`
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[event])
	return map[string]any{"events": list}, err
}

func body(r ask, to any) error {
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 2<<20))
	if err != nil {
		return no(413, "too_big", "This is too large.")
	}
	d := json.NewDecoder(bytes.NewReader(site.Clean(b)))
	d.DisallowUnknownFields()
	if err := d.Decode(to); err != nil {
		return no(400, "bad_request", "The request could not be read: %v.", err)
	}
	return nil
}

func (s *Server) reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if f, ok := out.(*fileOut); ok && err == nil {
		h.Set("Content-Type", f.kind)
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
			no = &Refusal{500, "failed", "Something went wrong here. Nothing was changed. Try again.", nil}
		}
		status = no.Status
		m := map[string]any{"code": no.Code, "error": no.Words}
		for k, v := range no.More {
			m[k] = v
		}
		out = m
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
