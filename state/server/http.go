package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/state/nemsis"
	"loadedmile/state/pass"
	"loadedmile/state/soap"
)

type asset struct {
	body, small []byte
	kind, tag   string
}

// Files readies the screens.
func (s *Server) Files(web fs.FS) error {
	s.files = map[string]asset{}
	return fs.WalkDir(web, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(web, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		a := asset{body: b, kind: mime.TypeByExtension(path.Ext(p)), tag: `"` + hex.EncodeToString(sum[:8]) + `"`}
		if a.kind == "" {
			a.kind = "application/octet-stream"
		}
		var z bytes.Buffer
		g := gzip.NewWriter(&z)
		g.Write(b) //nolint:errcheck // a Buffer never fails
		g.Close()  //nolint:errcheck // same
		if z.Len() < len(b)*9/10 {
			a.small = z.Bytes()
		}
		s.files["/"+p] = a
		return nil
	})
}

func (s *Server) file2(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/" {
		p = "/index.html"
	}
	a, ok := s.files[p]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", a.kind)
	h.Set("ETag", a.tag)
	h.Set("Cache-Control", "no-cache")
	h.Set("Vary", "Accept-Encoding")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if r.Header.Get("If-None-Match") == a.tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	b := a.body
	if a.small != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		b = a.small
	}
	h.Set("Content-Length", strconv.Itoa(len(b)))
	if r.Method != "HEAD" {
		w.Write(b) //nolint:errcheck // the reader has gone away
	}
}

// What a person needs for each kind of request. Names are those of the access part.
var (
	canSee    = []string{"trips.look"}
	canWork   = []string{"trips.work", "people.manage"}
	canManage = []string{"people.manage"}
)

type ask struct {
	*http.Request
	agency, who string
}

func (s *Server) allowed(r *http.Request, agency string, need []string) error {
	p := pass.From(r.Context())
	if p == nil { // no gate in front: only this computer can reach the program
		return nil
	}
	for _, n := range need {
		if p.Can(n, agency) {
			return nil
		}
	}
	return no(403, "not_allowed", "Your sign-in does not allow this.")
}

func name(r *http.Request) string {
	if p := pass.From(r.Context()); p != nil {
		return p.UserID
	}
	if u := clip(strings.TrimSpace(r.Header.Get("X-User-Id")), 60); u != "" {
		return u
	}
	return "this computer"
}

type fileOut struct {
	name string
	b    []byte
}

// Handler gives the screens and the JSON addresses.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	on := func(pattern string, need []string, f func(ask) (any, error)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			a := ask{r, r.PathValue("agency_id"), name(r)}
			err := s.allowed(r, a.agency, need)
			if a.agency == "" && errors.As(err, new(*Refusal)) { // not about one agency
				p := pass.From(r.Context())
				err = no(403, "not_allowed", "Your sign-in does not allow this.")
				for _, n := range need {
					if ids, all := p.Agencies(n); all || len(ids) > 0 {
						err = nil
					}
				}
			}
			var out any
			if err == nil {
				out, err = f(a)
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
		s.reply(w, r, map[string]any{"ok": true, "part": "state", "official_check": s.Official != nil}, nil)
	})
	m.HandleFunc("GET /", s.file2)

	const a = "/api/agencies/{agency_id}"
	on("GET /api/agencies", canSee, s.agencies)
	on("GET /api/dictionary", canSee, s.dictionary)
	on("GET /api/cities", canSee, func(q ask) (any, error) {
		v := q.URL.Query()
		if codes := v.Get("codes"); codes != "" { // names for numbers already chosen
			out := []nemsis.City{}
			for _, c := range strings.Split(codes, ",") {
				if x, ok := nemsis.D().Cities[c]; ok {
					out = append(out, nemsis.City{Code: c, Name: x[0], State: nemsis.D().States[x[1]], Counties: x[2]})
				}
			}
			return map[string]any{"cities": out}, nil
		}
		return map[string]any{"cities": nemsis.D().FindCities(v.Get("q"), v.Get("state"), 12)}, nil
	})
	on("GET "+a+"/overview", canSee, s.overview)
	on("GET "+a+"/missing", canSee, s.missing)
	on("GET "+a+"/sends", canSee, s.sendList)
	on("GET "+a+"/sends/{send_id}", canSee, s.sendOne)
	on("POST "+a+"/sends/{send_id}/again", canWork, s.sendAgain)
	on("GET "+a+"/record", canWork, func(q ask) (any, error) { return s.Agency(q.Context(), q.agency) })
	on("PUT "+a+"/record", canWork, func(q ask) (any, error) {
		var in struct {
			Version int64         `json:"version"`
			Record  nemsis.Record `json:"record"`
			Note    string        `json:"note"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		if in.Record == nil {
			return nil, no(400, "no_record", "There is no record in the request.")
		}
		return s.Save(q.Context(), q.agency, q.who, clip(in.Note, 300), in.Version, in.Record)
	})
	on("POST "+a+"/record/check", canWork, func(q ask) (any, error) {
		var in struct {
			Record nemsis.Record `json:"record"`
		}
		if err := body(q, &in); err != nil {
			return nil, err
		}
		nemsis.Mark(in.Record)
		p, err := s.Problems(q.Context(), in.Record)
		return map[string]any{"problems": p}, err
	})
	on("GET "+a+"/record/history", canWork, func(q ask) (any, error) {
		v, err := s.History(q.Context(), q.agency, 100)
		return map[string]any{"versions": v}, err
	})
	on("GET "+a+"/record/versions/{version}", canWork, func(q ask) (any, error) {
		v, _ := strconv.ParseInt(q.PathValue("version"), 10, 64)
		rec, err := s.OldRecord(q.Context(), q.agency, v)
		return map[string]any{"version": v, "record": rec}, err
	})
	on("GET "+a+"/record/file", canWork, s.recordFile)
	on("POST "+a+"/record/import", canWork, s.importFile)
	on("GET "+a+"/record/fill", canWork, s.fill)
	on("GET "+a+"/places", canSee, func(q ask) (any, error) {
		p, err := s.places(q.Context(), `agency_id=$1`, q.agency)
		return map[string]any{"places": p, "home_only": s.HomeOnly}, err
	})
	on("POST "+a+"/places", canManage, s.savePlace)
	on("PUT "+a+"/places/{place_id}", canManage, s.savePlace)
	on("POST "+a+"/places/{place_id}/resume", canWork, s.resume)
	on("POST "+a+"/places/{place_id}/try", canManage, s.tryPlace)
	on("PUT "+a+"/places/{place_id}/empty-months/{month}", canWork, s.markMonth)
	on("GET "+a+"/events", canWork, func(q ask) (any, error) {
		rows, err := s.DB.Query(q.Context(), `SELECT at, who, what, detail FROM state.events WHERE agency_id=$1 ORDER BY seq DESC LIMIT 200`, q.agency)
		if err != nil {
			return nil, err
		}
		type ev struct {
			At     time.Time `json:"at"`
			Who    string    `json:"who"`
			What   string    `json:"what"`
			Detail string    `json:"detail"`
		}
		out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ev])
		return map[string]any{"events": out}, err
	})
	on("GET "+a+"/setup", canSee, func(q ask) (any, error) {
		rec, err := getAgency(q.Context(), s.DB, q.agency, "")
		if err != nil {
			return nil, err
		}
		x, err := s.setupFor(q.Context(), rec.Record)
		if err != nil {
			return nil, err
		}
		return map[string]any{"setup": setupOut(x)}, nil
	})
	on("POST "+a+"/setup", canManage, s.loadSetup)
	var h http.Handler = m
	if gate := pass.FromEnv("state"); gate != nil {
		h = gate.Guard([]string{"/healthz"}, h)
	}
	return s.sameSite(h)
}

// sameSite refuses a request that another web page made this browser send, and one for
// a name that only pretends to be this computer.
func (s *Server) sameSite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !plain(r) {
			s.reply(w, r, nil, no(400, "bad_letters", "The address has letters that cannot be read."))
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" && strings.HasPrefix(r.URL.Path, "/api/") {
			s.reply(w, r, nil, no(403, "other_site", "Another web page asked for this."))
			return
		}
		if o := r.Header.Get("Origin"); o != "" && r.Method != "GET" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				s.reply(w, r, nil, no(403, "other_site", "Another web page asked for this."))
				return
			}
		}
		if pass.FromEnv("state") == nil {
			h, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				h = r.Host
			}
			ip := net.ParseIP(strings.Trim(h, "[]"))
			if h != "localhost" && (ip == nil || !ip.IsLoopback()) {
				s.reply(w, r, nil, no(403, "not_home", "Without the shared sign-in, this program answers this computer only."))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func body(r ask, to any) error {
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 25<<20))
	if err != nil {
		return no(413, "too_big", "This is too large.")
	}
	d := json.NewDecoder(bytes.NewReader(clean(b)))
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
		h.Set("Content-Type", "application/xml")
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

func (s *Server) agencies(q ask) (any, error) {
	rows, err := s.DB.Query(q.Context(), `SELECT agency_id, name, version FROM state.agencies ORDER BY name, agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		AgencyID string `json:"agency_id"`
		Name     string `json:"name"`
		Version  int64  `json:"version"`
		May      struct {
			Work   bool `json:"work"`
			Manage bool `json:"manage"`
		} `json:"may"`
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.AgencyID, &x.Name, &x.Version)
	})
	if err != nil {
		return nil, err
	}
	out := []row{}
	for _, x := range all {
		if s.allowed(q.Request, x.AgencyID, slices.Concat(canSee, canWork)) != nil {
			continue
		}
		x.May.Work = s.allowed(q.Request, x.AgencyID, canWork) == nil
		x.May.Manage = s.allowed(q.Request, x.AgencyID, canManage) == nil
		out = append(out, x)
	}
	return map[string]any{"agencies": out, "you": name(q.Request), "official_check": s.Official != nil, "charting": s.Charts != nil, "dispatch": s.Dispatch != nil}, nil
}

// dictionary gives the screens everything they need to draw the forms.
func (s *Server) dictionary(ask) (any, error) {
	d := nemsis.D()
	types := map[string]*nemsis.Type{}
	var walk func(*nemsis.Def)
	walk = func(x *nemsis.Def) {
		if t := d.Types[x.Type]; t != nil {
			types[x.Type] = t
		}
		for _, a := range x.Attributes {
			if t := d.Types[a.Type]; t != nil {
				types[a.Type] = t
			}
		}
		for _, k := range x.Kids {
			walk(k)
		}
	}
	walk(d.Agency)
	named := map[string][]string{}
	for g := range nemsis.Groups {
		named[g] = nemsis.Named(g)
	}
	return map[string]any{"version": d.Version, "sections": nemsis.Sections(), "types": types, "groups": nemsis.Groups, "named": named, "lists": map[string]nemsis.List{"Procedure": d.Lists["Procedure"], "Medication": d.Lists["Medication"]}, "states": d.States, "counties": d.Counties, "names": d.Names}, nil
}

func (s *Server) recordFile(q ask) (any, error) {
	a, err := getAgency(q.Context(), s.DB, q.agency, "")
	if err != nil {
		return nil, err
	}
	setup, err := s.setupFor(q.Context(), a.Record)
	if err != nil {
		return nil, err
	}
	at := s.Now()
	if a.ChangedAt != nil {
		at = *a.ChangedAt
	}
	n, _ := s.build(a.Record, at, setup)
	var b bytes.Buffer
	if err := nemsis.Write(&b, n, true); err != nil {
		return nil, err
	}
	return &fileOut{fmt.Sprintf("%s-agency-data-v%d.xml", q.agency, a.Version), b.Bytes()}, nil
}

func readFile(q ask, want string) (*nemsis.Node, error) {
	b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, 50<<20))
	if err != nil {
		return nil, no(413, "too_big", "This file is too large.")
	}
	n, err := nemsis.Read(bytes.NewReader(b))
	if err != nil {
		return nil, no(400, "not_xml", "%s", sentence(err.Error()))
	}
	if n.Name != want {
		kinds := map[string]string{"DEMDataSet": "an agency's data (DEMDataSet)", "EMSDataSet": "care reports (EMSDataSet)", "StateDataSet": "a state's setup (StateDataSet)"}
		is := kinds[n.Name]
		if is == "" {
			is = "something else (" + clip(n.Name, 60) + ")"
		}
		return nil, no(400, "wrong_file", "This file holds %s. What is needed here is %s.", is, kinds[want])
	}
	return n, nil
}

// importFile reads an agency file from another program. It saves nothing: the screen
// shows it, and a person saves.
func (s *Server) importFile(q ask) (any, error) {
	n, err := readFile(q, "DEMDataSet")
	if err != nil {
		return nil, err
	}
	type one struct {
		Name     string           `json:"name"`
		Number   string           `json:"agency_number"`
		Record   nemsis.Record    `json:"record"`
		Problems []nemsis.Problem `json:"problems"`
	}
	out := []one{}
	for _, r := range n.All("DemographicReport") {
		if len(out) == 200 {
			return nil, no(413, "too_many", "This file holds more than 200 agencies.")
		}
		rec := nemsis.ToRecord(n, r)
		nemsis.Mark(rec)
		p, err := s.Problems(q.Context(), rec)
		if err != nil {
			return nil, err
		}
		out = append(out, one{r.Value("dAgency", "dAgency.03"), r.Value("dAgency", "dAgency.02"), rec, p})
	}
	if len(out) == 0 {
		return nil, no(400, "empty", "There is no agency in this file.")
	}
	lost := []string{} // parts this program could not place, which would be left behind
	for _, p := range nemsis.Structure(n) {
		if strings.HasPrefix(p.Message, "This does not belong") {
			lost = append(lost, p.Path)
		}
	}
	return map[string]any{"agencies": out, "left_out": lost}, nil
}

func setupOut(x *nemsis.Setup) any {
	if x == nil {
		return nil
	}
	fields := []string{}
	for f := range x.Wants {
		if strings.HasPrefix(f, "d") {
			fields = append(fields, f)
		}
	}
	slices.Sort(fields)
	effective, _ := x.Record["@effectiveDate"].(string)
	q := x.Questions
	if q == nil {
		q = []any{}
	}
	return map[string]any{"state": x.State, "name": nemsis.D().Say("ANSIStateCode", x.State), "effective": effective, "fields": fields, "levels": x.Levels, "procedures": x.Procedures, "medications": x.Meds, "protocols": x.Protocols, "questions": q}
}

func (s *Server) loadSetup(q ask) (any, error) {
	n, err := readFile(q, "StateDataSet")
	if err != nil {
		return nil, err
	}
	if p := nemsis.Structure(n); len(p) > 0 {
		return nil, &Refusal{400, "bad_file", "This file's structure is wrong, so it was not loaded. Ask the state for a new one.", map[string]any{"problems": p[:min(len(p), 20)]}}
	}
	rec := nemsis.SetupJSON(n)
	x := nemsis.ReadSetup(rec)
	b, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	effective, _ := rec["@effectiveDate"].(string)
	err = pgx.BeginFunc(q.Context(), s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(q.Context(), `INSERT INTO state.setups (state_code, record, effective, at, by_whom) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (state_code) DO UPDATE SET record=EXCLUDED.record, effective=EXCLUDED.effective, at=EXCLUDED.at, by_whom=EXCLUDED.by_whom`, x.State, b, effective, s.Now(), q.who); err != nil {
			return err
		}
		return s.event(q.Context(), tx, q.agency, q.who, "loaded a state's setup", nemsis.D().Say("ANSIStateCode", x.State)+" "+effective)
	})
	return map[string]any{"setup": setupOut(x)}, err
}

func (s *Server) savePlace(q ask) (any, error) {
	var in struct {
		State       string  `json:"state"`
		Name        string  `json:"name"`
		URL         string  `json:"url"`
		Username    string  `json:"username"`
		Password    *string `json:"password"` // left out: keep the one there is
		Org         string  `json:"organization"`
		Version     string  `json:"schema_version"`
		Extra       *string `json:"additional_info"`
		Active      bool    `json:"active"`
		SendCharts  bool    `json:"send_charts"`
		SendAgency  bool    `json:"send_agency_data"`
		From        string  `json:"from_date"`
		Days        int     `json:"days_allowed"`
		EmptyMonths bool    `json:"report_empty_months"`
	}
	if err := body(q, &in); err != nil {
		return nil, err
	}
	in.URL, in.Name, in.Username, in.Org = strings.TrimSpace(in.URL), strings.TrimSpace(in.Name), strings.TrimSpace(in.Username), strings.TrimSpace(in.Org)
	bad := func(field, form string, a ...any) error {
		return &Refusal{400, "bad_field", fmt.Sprintf(form, a...), map[string]any{"field": field}}
	}
	if nemsis.D().States[in.State] == "" {
		return nil, bad("state", "Choose a state.")
	}
	if in.Name == "" {
		in.Name = nemsis.D().Say("ANSIStateCode", in.State)
	}
	if why := soap.Allowed(in.URL); why != "" {
		return nil, bad("url", "%s", why)
	}
	if in.Username == "" {
		return nil, bad("username", "Type the user name the state gave.")
	}
	if in.Org == "" {
		return nil, bad("organization", "Type the organization the state knows this agency by. In Texas it is the six-digit DSHS ID.")
	}
	if in.Version != "3.5.1" && in.Version != "3.5.0" {
		return nil, bad("schema_version", "Choose 3.5.1 or 3.5.0.")
	}
	if _, err := time.Parse(time.DateOnly, in.From); err != nil {
		return nil, bad("from_date", "Type the first trip date to send, like 2027-01-01.")
	}
	if in.Days < 1 || in.Days > 3650 {
		return nil, bad("days_allowed", "Type how many days the state gives, like 90.")
	}
	if len(in.URL)+len(in.Name)+len(in.Username)+len(in.Org) > 2000 {
		return nil, bad("name", "Something here is far too long.")
	}
	id := q.PathValue("place_id")
	fresh := id == ""
	if fresh {
		if in.Password == nil || *in.Password == "" {
			return nil, bad("password", "Type the password the state gave.")
		}
		id = "PLC-" + strings.ToUpper(strings.ReplaceAll(nemsis.NewUUID(), "-", "")[:12])
	}
	err := pgx.BeginFunc(q.Context(), s.DB, func(tx pgx.Tx) error {
		if fresh {
			if _, err := tx.Exec(q.Context(), `INSERT INTO state.places (place_id, agency_id, state_code, name, url, username, organization, version, active, send_charts, send_agency, from_date, days, empty_months) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
				id, q.agency, in.State, in.Name, in.URL, in.Username, in.Org, in.Version, in.Active, in.SendCharts, in.SendAgency, in.From, in.Days, in.EmptyMonths); err != nil {
				return err
			}
		} else {
			var was string
			err := tx.QueryRow(q.Context(), `SELECT url FROM state.places WHERE place_id=$1 AND agency_id=$2 FOR UPDATE`, id, q.agency).Scan(&was)
			if errors.Is(err, pgx.ErrNoRows) {
				return no(404, "no_place", "There is no such place.")
			}
			if err != nil {
				return err
			}
			if was != in.URL && (in.Password == nil || *in.Password == "") {
				return bad("password", "The address changed, so type the password again. That way a password never goes to an address it was not meant for.")
			}
			if _, err := tx.Exec(q.Context(), `UPDATE state.places SET state_code=$2, name=$3, url=$4, username=$5, organization=$6, version=$7, active=$8, send_charts=$9, send_agency=$10, from_date=$11, days=$12, empty_months=$13, stopped='', fails=0, rest_until=NULL, limit_at=NULL WHERE place_id=$1`,
				id, in.State, in.Name, in.URL, in.Username, in.Org, in.Version, in.Active, in.SendCharts, in.SendAgency, in.From, in.Days, in.EmptyMonths); err != nil {
				return err
			}
		}
		for _, x := range []struct {
			col  string
			text *string
		}{{"password", in.Password}, {"extra", in.Extra}} {
			if x.text == nil || x.col == "password" && *x.text == "" {
				continue
			}
			if _, err := tx.Exec(q.Context(), `UPDATE state.places SET `+x.col+`=$2 WHERE place_id=$1`, id, s.Seal.Close(*x.text, id)); err != nil {
				return err
			}
		}
		what := "changed where to send"
		if fresh {
			what = "added where to send"
		}
		detail := in.Name + ", " + in.URL + ", " + in.Username
		if !in.Active {
			detail += ", switched off"
		}
		if in.Password != nil && *in.Password != "" {
			detail += ", new password"
		}
		return s.event(q.Context(), tx, q.agency, q.who, what, detail)
	})
	if err != nil {
		return nil, err
	}
	s.Kick()
	return s.onePlace(q, id)
}

func (s *Server) onePlace(q ask, id string) (*Place, error) {
	p, err := s.places(q.Context(), `place_id=$1 AND agency_id=$2`, id, q.agency)
	if err != nil {
		return nil, err
	}
	if len(p) == 0 {
		return nil, no(404, "no_place", "There is no such place.")
	}
	return &p[0], nil
}

func (s *Server) resume(q ask) (any, error) {
	id := q.PathValue("place_id")
	p, err := s.onePlace(q, id)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(q.Context(), s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(q.Context(), `UPDATE state.places SET stopped='', fails=0, rest_until=NULL, limit_at=NULL WHERE place_id=$1`, id); err != nil {
			return err
		}
		return s.event(q.Context(), tx, q.agency, q.who, "started sending again", p.Name)
	})
	if err != nil {
		return nil, err
	}
	s.Kick()
	return s.onePlace(q, id)
}

// tryPlace asks a state's service its size limit. That proves the address and the
// sign-in without sending anything about a patient.
func (s *Server) tryPlace(q ask) (any, error) {
	p, err := s.onePlace(q, q.PathValue("place_id"))
	if err != nil {
		return nil, err
	}
	if s.HomeOnly && !soap.Home(p.URL) {
		return nil, no(409, "home_only", "This copy of the program only talks to this computer.")
	}
	c, err := s.client(q.Context(), *p)
	if err != nil {
		return nil, no(409, "sealed", "%s", sentence(err.Error()))
	}
	ctx, stop := context.WithTimeout(q.Context(), 30*time.Second)
	defer stop()
	began := time.Now()
	kb, code, err := c.Limit(ctx)
	if err != nil {
		if e := s.request(q.Context(), *p, nil, "QueryLimit", nil, err.Error(), began); e != nil {
			return nil, e
		}
		return map[string]any{"ok": false, "said": sentence(err.Error())}, nil
	}
	what, say := soap.Meaning(code)
	if e := s.request(q.Context(), *p, nil, "QueryLimit", &code, say, began); e != nil {
		return nil, e
	}
	out := map[string]any{"ok": what == soap.Accepted, "code": code, "said": say}
	if kb > 0 {
		out["limit_kb"] = kb
	}
	return out, nil
}

func (s *Server) sendList(q ask) (any, error) {
	v := q.URL.Query()
	where, args := `agency_id=$1`, []any{q.agency}
	add := func(cond string, x any) {
		args = append(args, x)
		where += fmt.Sprintf(" AND "+cond, len(args))
	}
	if x := v.Get("place_id"); x != "" {
		add("place_id=$%d", x)
	}
	if x := v.Get("status"); x != "" {
		add("status=ANY($%d)", strings.Split(x, ","))
	}
	if x := v.Get("kind"); x != "" {
		add("kind=$%d", x)
	}
	if x := v.Get("subject"); x != "" {
		add("subject=$%d", x)
	}
	if x := v.Get("before"); x != "" {
		n, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return nil, no(400, "bad_request", "before should be a send_id.")
		}
		add("send_id<$%d", n)
	}
	const most = 100
	out, err := s.sends(q.Context(), where+` ORDER BY send_id DESC LIMIT `+strconv.Itoa(most+1), args...)
	if err != nil {
		return nil, err
	}
	more := len(out) > most
	if more {
		out = out[:most]
	}
	return map[string]any{"sends": out, "more": more}, nil
}

func (s *Server) oneSend(q ask) (*Send, error) {
	id, _ := strconv.ParseInt(q.PathValue("send_id"), 10, 64)
	x, err := s.sends(q.Context(), `send_id=$1 AND agency_id=$2`, id, q.agency)
	if err != nil {
		return nil, err
	}
	if len(x) == 0 {
		return nil, no(404, "no_send", "There is nothing sent with this number.")
	}
	return &x[0], nil
}

func (s *Server) sendOne(q ask) (any, error) {
	x, err := s.oneSend(q)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(q.Context(), `SELECT at, what, code, result, ms FROM state.requests WHERE send_id=$1 ORDER BY seq DESC LIMIT 100`, x.SendID)
	if err != nil {
		return nil, err
	}
	type req struct {
		At     time.Time `json:"at"`
		What   string    `json:"what"`
		Code   *int      `json:"code"`
		Result string    `json:"result"`
		MS     int       `json:"ms"`
	}
	reqs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[req])
	return map[string]any{"send": x, "requests": reqs}, err
}

// sendAgain puts something a state refused, or lost, back in line.
func (s *Server) sendAgain(q ask) (any, error) {
	x, err := s.oneSend(q)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(q.Context(), s.DB, func(tx pgx.Tx) error {
		t, err := tx.Exec(q.Context(), `UPDATE state.sends SET status='waiting', said='', next_at=$2, done_at=NULL, lost_once=false, asks=0 WHERE send_id=$1 AND status IN ('waiting','held','refused','too_big','lost','partly')
			AND NOT EXISTS (SELECT 1 FROM state.sends n WHERE n.place_id=$3 AND n.kind=$4 AND n.subject=$5 AND n.version>$6)`, x.SendID, s.Now(), x.PlaceID, x.Kind, x.Subject, x.Version)
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return no(409, "not_now", "This one is already with the state, or a newer version has taken its place.")
		}
		return s.event(q.Context(), tx, q.agency, q.who, "asked to send again", x.Kind+" "+x.Subject)
	})
	if err != nil {
		return nil, err
	}
	s.Kick()
	return s.sendOne(q)
}

func (s *Server) markMonth(q ask) (any, error) {
	p, err := s.onePlace(q, q.PathValue("place_id"))
	if err != nil {
		return nil, err
	}
	month := q.PathValue("month")
	if _, err := time.Parse("2006-01", month); err != nil {
		return nil, no(400, "bad_month", "Write the month like 2026-12.")
	}
	var in struct {
		Note string `json:"note"`
	}
	if err := body(q, &in); err != nil {
		return nil, err
	}
	_, err = s.DB.Exec(q.Context(), `INSERT INTO state.empty_months (place_id, month, at, by_whom, note) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, p.PlaceID, month, s.Now(), q.who, clip(in.Note, 300))
	return map[string]any{"ok": err == nil}, err
}
