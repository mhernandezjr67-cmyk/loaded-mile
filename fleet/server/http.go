package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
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

// What a sign-in needs. Any one of the permissions is enough.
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
	b, err := io.ReadAll(http.MaxBytesReader(nil, q.Body, 2<<20))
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
	on := func(pattern string, need []string, f func(ask) (any, error)) {
		method, path, _ := strings.Cut(pattern, " ")
		m.HandleFunc(method+" /api/agencies/{agency_id}"+path, func(w http.ResponseWriter, r *http.Request) {
			agency := r.PathValue("agency_id")
			if !allowed(r, agency, need) {
				s.reply(w, r, nil, no(403, "not_allowed", "Your sign-in does not allow this."))
				return
			}
			out, err := f(ask{r, agency, name(r)})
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
		s.reply(w, r, map[string]any{"ok": true, "part": "fleet"}, nil)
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
		}](ask{Request: r})
		if err == nil && !allowed(r, in.AgencyID, manage) {
			err = no(403, "not_allowed", "Your sign-in does not allow this.")
		}
		if err == nil {
			err = s.AddAgency(r.Context(), strings.TrimSpace(in.AgencyID), clip(in.Name, 100))
		}
		s.reply(w, r, ok, err)
	})

	on("GET /today", look, func(q ask) (any, error) { return s.Today(q.Context(), q.agency) })
	on("GET /vehicles/{id}", look, func(q ask) (any, error) { return s.VehiclePage(q.Context(), q.agency, q.PathValue("id")) })
	on("POST /vehicles", change, func(q ask) (any, error) {
		in, err := read[Vehicle](q)
		if err != nil {
			return nil, err
		}
		in.VehicleID = ""
		id, err := s.SaveVehicle(q.Context(), q.agency, q.who, in)
		return map[string]any{"vehicle_id": id}, err
	})
	on("PUT /vehicles/{id}", change, func(q ask) (any, error) {
		in, err := read[Vehicle](q)
		if err != nil {
			return nil, err
		}
		in.VehicleID = q.PathValue("id")
		_, err = s.SaveVehicle(q.Context(), q.agency, q.who, in)
		return ok, err
	})
	on("POST /vehicles/{id}/reading", change, func(q ask) (any, error) {
		in, err := read[struct {
			Tenths int64 `json:"odometer_tenths"`
			Sure   bool  `json:"sure"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Reading(q.Context(), q.agency, q.who, q.PathValue("id"), in.Tenths, in.Sure)
	})
	on("POST /vehicles/{id}/status", change, func(q ask) (any, error) {
		in, err := read[struct {
			Status string `json:"status"`
			Note   string `json:"note"`
		}](q)
		if err != nil {
			return nil, err
		}
		if err := s.SetStatus(q.Context(), q.agency, q.who, q.PathValue("id"), in.Status, in.Note); err != nil {
			return nil, err
		}
		s.soon()
		return ok, nil
	})
	on("POST /vehicles/{id}/faults", change, func(q ask) (any, error) {
		in, err := read[struct {
			What   string `json:"what"`
			Unsafe bool   `json:"unsafe"`
		}](q)
		if err != nil {
			return nil, err
		}
		id, err := s.NewFault(q.Context(), q.agency, q.who, q.PathValue("id"), in.What, in.Unsafe)
		return map[string]any{"fault_id": id}, err
	})
	on("POST /vehicles/{id}/services", change, func(q ask) (any, error) {
		in, err := read[struct {
			ServiceID string `json:"service_id"`
			OnDate    string `json:"on_date"`
			Tenths    int64  `json:"odometer_tenths"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.LogDone(q.Context(), q.agency, q.who, q.PathValue("id"), in.ServiceID, in.OnDate, in.Tenths)
	})
	on("POST /vehicles/{id}/work", change, func(q ask) (any, error) {
		in, err := read[struct {
			What    string   `json:"what"`
			Shop    string   `json:"shop"`
			Faults  []string `json:"faults"`
			OffRoad bool     `json:"off_road"`
		}](q)
		if err != nil {
			return nil, err
		}
		id, err := s.OpenWork(q.Context(), q.agency, q.who, q.PathValue("id"), in.What, in.Shop, in.Faults, in.OffRoad)
		if err != nil {
			return nil, err
		}
		s.soon()
		return map[string]any{"work_id": id}, nil
	})
	on("POST /faults/{id}/none", change, func(q ask) (any, error) {
		in, err := read[struct {
			Note string `json:"note"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Dismiss(q.Context(), q.agency, q.who, q.PathValue("id"), in.Note)
	})
	on("GET /work", look, func(q ask) (any, error) {
		list, err := s.work(q.Context(), s.DB, `agency_id=$1`, q.agency)
		if err != nil {
			return nil, err
		}
		vs, err := s.vehicles(q.Context(), s.DB, `agency_id=$1`, q.agency)
		if err != nil {
			return nil, err
		}
		open, err := s.faults(q.Context(), s.DB, `agency_id=$1 AND status='open'`, q.agency)
		if err != nil {
			return nil, err
		}
		due, err := s.due(q.Context(), q.agency, "")
		return map[string]any{"work": list, "vehicles": vs, "faults": open, "services": due}, err
	})
	on("POST /work/{id}/finish", change, func(q ask) (any, error) {
		in, err := read[Finish](q)
		if err != nil {
			return nil, err
		}
		if err := s.FinishWork(q.Context(), q.agency, q.who, q.PathValue("id"), in); err != nil {
			return nil, err
		}
		s.soon()
		return ok, nil
	})
	on("POST /work/{id}/cancel", change, func(q ask) (any, error) {
		in, err := read[struct {
			Note string `json:"note"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.CancelWork(q.Context(), q.agency, q.who, q.PathValue("id"), in.Note)
	})

	on("GET /costs", look, func(q ask) (any, error) {
		v := q.URL.Query()
		out, err := s.Costs(q.Context(), q.agency, v.Get("from"), v.Get("to"))
		if err != nil || v.Get("as") != "csv" {
			return out, err
		}
		lines := [][]string{{"Vehicle", "Fuel", "Repair", "Tires", "Insurance", "Other", "Total", "Miles", "Cost a mile", "Miles a gallon", "Days off the road", "Supplies used"}}
		for _, l := range append(out["vehicles"].([]*CostLine), out["total"].(*CostLine)) {
			row := []string{l.Name}
			for _, k := range []string{"fuel", "repair", "tires", "insurance", "other"} {
				row = append(row, money(l.Kinds[k]))
			}
			per, mpg := "", ""
			if l.PerMile != nil {
				per = fmt.Sprintf("%d.%04d", *l.PerMile/10000, *l.PerMile%10000)
			}
			if l.MPG != nil {
				mpg = fmt.Sprintf("%d.%d", *l.MPG/10, *l.MPG%10)
			}
			lines = append(lines, append(row, money(l.Cents), fmt.Sprintf("%d.%d", l.Tenths/10, l.Tenths%10), per, mpg, fmt.Sprint(l.DownDays), money(l.Supplies)))
		}
		return table("vehicle-costs-"+v.Get("from")+"-"+v.Get("to")+".csv", lines), nil
	})
	on("POST /costs", change, func(q ask) (any, error) {
		in, err := read[Cost](q)
		if err != nil {
			return nil, err
		}
		id, err := s.NewCost(q.Context(), q.agency, q.who, in)
		return map[string]any{"cost_id": id}, err
	})
	on("POST /costs/{id}/undo", change, func(q ask) (any, error) {
		return ok, s.UndoCost(q.Context(), q.agency, q.who, q.PathValue("id"))
	})

	on("GET /supplies", look, func(q ask) (any, error) {
		out, err := s.Supplies(q.Context(), q.agency)
		if err != nil || q.URL.Query().Get("as") != "csv" {
			return out, err
		}
		names := map[string]Item{}
		for _, i := range out["items"].([]Item) {
			names[i.ItemID] = i
		}
		lines := [][]string{{"Item", "Order", "Unit", "On the shelf", "Vehicles are waiting for", "On the way", "Used in 90 days", "Price each", "Price"}}
		for _, o := range out["order"].([]OrderLine) {
			i := names[o.ItemID]
			lines = append(lines, []string{i.Name, fmt.Sprint(o.N), i.Unit, fmt.Sprint(o.Shelf), fmt.Sprint(o.Bring), fmt.Sprint(o.Coming), fmt.Sprint(o.Used), money(i.Cents), money(o.Cents)})
		}
		return table("order-"+s.today().Format(isoDay)+".csv", lines), nil
	})
	on("POST /orders", change, func(q ask) (any, error) {
		in, err := read[struct {
			Items map[string]int64 `json:"items"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Ordered(q.Context(), q.agency, q.who, in.Items)
	})
	on("POST /orders/{id}/close", change, func(q ask) (any, error) {
		return ok, s.NotComing(q.Context(), q.agency, q.who, q.PathValue("id"))
	})
	on("GET /places/{id}", look, func(q ask) (any, error) { return s.Sheet(q.Context(), q.agency, q.PathValue("id")) })
	on("GET /places/{id}/moves", look, func(q ask) (any, error) { return s.moves(q.Context(), q.agency, q.PathValue("id")) })
	on("POST /places/{id}/receive", change, func(q ask) (any, error) {
		in, err := read[struct {
			ItemID  string `json:"item_id"`
			Lot     string `json:"lot"`
			Expires string `json:"expires"`
			N       int64  `json:"n"`
			Note    string `json:"note"`
			GTIN    string `json:"gtin"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Receive(q.Context(), q.agency, q.who, q.PathValue("id"), in.ItemID, in.Lot, in.Expires, in.N, in.Note, in.GTIN)
	})
	on("POST /places/{id}/move", change, func(q ask) (any, error) {
		in, err := read[struct {
			LotID string `json:"lot_id"`
			To    string `json:"to_place"`
			Why   string `json:"why"`
			N     int64  `json:"n"`
			Note  string `json:"note"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Move(q.Context(), q.agency, q.who, q.PathValue("id"), in.To, in.LotID, in.N, in.Why, in.Note)
	})
	on("POST /places/{id}/restock", change, func(q ask) (any, error) {
		in, err := read[struct {
			From  string           `json:"from_place"`
			Items map[string]int64 `json:"items"`
		}](q)
		if err != nil {
			return nil, err
		}
		moved, short, err := s.Restock(q.Context(), q.agency, q.who, q.PathValue("id"), in.From, in.Items)
		return map[string]any{"moved": moved, "short": short}, err
	})
	on("POST /places/{id}/count", change, func(q ask) (any, error) {
		in, err := read[struct {
			Items []string    `json:"items"`
			Lines []CountLine `json:"lines"`
		}](q)
		if err != nil {
			return nil, err
		}
		n, err := s.CountPlace(q.Context(), q.agency, q.who, q.PathValue("id"), in.Items, in.Lines)
		return map[string]any{"changes": n}, err
	})
	on("GET /places/{id}/want", look, func(q ask) (any, error) {
		p, err := s.oneOf(q.Context(), s.DB, q.agency, q.PathValue("id"))
		if err != nil {
			return nil, err
		}
		items, err := s.items(q.Context(), s.DB, q.agency)
		if err != nil {
			return nil, err
		}
		w, err := s.wants(q.Context(), s.DB, q.agency, items, []Place{p})
		return map[string]any{"want": w[p.PlaceID]}, err
	})
	on("PUT /places/{id}/want/{item_id}", change, func(q ask) (any, error) {
		in, err := read[struct {
			Want *int64 `json:"want"`
		}](q)
		if err != nil {
			return nil, err
		}
		return ok, s.Want(q.Context(), q.agency, q.who, q.PathValue("id"), q.PathValue("item_id"), in.Want)
	})
	shelf := func(q ask) (any, error) {
		in, err := read[Place](q)
		if err != nil {
			return nil, err
		}
		in.PlaceID = q.PathValue("id")
		id, err := s.SaveShelf(q.Context(), q.agency, q.who, in)
		return map[string]any{"place_id": id}, err
	}
	on("POST /places", change, shelf)
	on("PUT /places/{id}", change, shelf)
	item := func(q ask) (any, error) {
		in, err := read[Item](q)
		if err != nil {
			return nil, err
		}
		in.ItemID = q.PathValue("id")
		id, err := s.SaveItem(q.Context(), q.agency, q.who, in)
		return map[string]any{"item_id": id}, err
	}
	on("POST /items", change, item)
	on("PUT /items/{id}", change, item)
	on("GET /lots", look, func(q ask) (any, error) { return s.FindLot(q.Context(), q.agency, q.URL.Query().Get("q")) })

	on("GET /setup", look, s.setup)
	service := func(q ask) (any, error) {
		in, err := read[Service](q)
		if err != nil {
			return nil, err
		}
		in.ServiceID = q.PathValue("id")
		id, err := s.SaveService(q.Context(), q.agency, q.who, in)
		return map[string]any{"service_id": id}, err
	}
	on("POST /services", change, service)
	on("PUT /services/{id}", change, service)
	paper := func(q ask) (any, error) {
		in, err := read[Paper](q)
		if err != nil {
			return nil, err
		}
		in.PaperID = q.PathValue("id")
		id, err := s.SavePaper(q.Context(), q.agency, q.who, in)
		return map[string]any{"paper_id": id}, err
	}
	on("POST /papers", change, paper)
	on("PUT /papers/{id}", change, paper)
	on("PUT /settings", manage, func(q ask) (any, error) {
		in, err := read[struct {
			Version  int      `json:"version"`
			Settings Settings `json:"settings"`
		}](q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"version": in.Version + 1}, s.SaveSettings(q.Context(), q.agency, q.who, in.Version, in.Settings)
	})
	on("POST /usual", change, s.usual)
	on("GET /events", look, s.events)

	var h http.Handler = m
	if s.Gated {
		h = pass.FromEnv("fleet").Guard([]string{"/healthz"}, h)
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
	rows, err := s.DB.Query(r.Context(), `SELECT agency_id, name FROM fleet.agencies ORDER BY name, agency_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID     string `json:"agency_id"`
		Name   string `json:"name"`
		Work   bool   `json:"may_work"`
		Manage bool   `json:"may_manage"`
	}
	list := []row{}
	var a row
	_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.Name}, func() error {
		if allowed(r, a.ID, look) {
			a.Work, a.Manage = allowed(r, a.ID, change), allowed(r, a.ID, manage)
			list = append(list, a)
		}
		return nil
	})
	return map[string]any{"agencies": list, "user_id": name(r), "gated": s.Gated, "today": s.today().Format(isoDay)}, err
}

func (s *Server) setup(q ask) (any, error) {
	ctx := q.Context()
	set, v, err := s.settings(ctx, s.DB, q.agency)
	if err != nil {
		return nil, err
	}
	services, err := s.services(ctx, s.DB, q.agency)
	if err != nil {
		return nil, err
	}
	items, err := s.items(ctx, s.DB, q.agency)
	if err != nil {
		return nil, err
	}
	places, err := s.places(ctx, s.DB, q.agency)
	if err != nil {
		return nil, err
	}
	papers, err := s.papers(ctx, q.agency, "")
	if err != nil {
		return nil, err
	}
	vs, err := s.vehicles(ctx, s.DB, `agency_id=$1`, q.agency)
	if err != nil {
		return nil, err
	}
	var people json.RawMessage
	err = s.DB.QueryRow(ctx, `SELECT dispatchers FROM fleet.agencies WHERE agency_id=$1`, q.agency).Scan(&people)
	return map[string]any{"dispatchers": people, "version": v, "settings": set, "services": services, "items": items, "places": places, "papers": papers, "vehicles": vs, "usual_papers": UsualPapers}, err
}

// usual adds the starting lists where there is nothing yet.
func (s *Server) usual(q ask) (any, error) {
	in, err := read[struct {
		Services bool `json:"services"`
		Items    bool `json:"items"`
	}](q)
	if err != nil {
		return nil, err
	}
	n := 0
	if in.Services {
		have, err := s.services(q.Context(), s.DB, q.agency)
		if err != nil {
			return nil, err
		}
		if len(have) > 0 {
			return nil, no(409, "not_empty", "There are services here already.")
		}
		for _, v := range UsualServices {
			if _, err := s.SaveService(q.Context(), q.agency, q.who, v); err != nil {
				return nil, err
			}
			n++
		}
	}
	if in.Items {
		have, err := s.items(q.Context(), s.DB, q.agency)
		if err != nil {
			return nil, err
		}
		if len(have) > 0 {
			return nil, no(409, "not_empty", "There are items here already.")
		}
		for _, v := range UsualItems {
			if _, err := s.SaveItem(q.Context(), q.agency, q.who, v); err != nil {
				return nil, err
			}
			n++
		}
	}
	return map[string]any{"added": n}, nil
}

// moves gives the newest changes of one place.
func (s *Server) moves(ctx context.Context, agency, place string) (any, error) {
	rows, err := s.DB.Query(ctx, `SELECT m.at, m.item_id, coalesce(l.lot,'') AS lot, coalesce(m.from_place,'') AS from_place, coalesce(m.to_place,'') AS to_place, m.n, m.why, m.by_whom, m.trip_id, m.note FROM fleet.moves m LEFT JOIN fleet.lots l USING (lot_id) WHERE m.agency_id=$1 AND (m.from_place=$2 OR m.to_place=$2) ORDER BY m.move_id DESC LIMIT 200`, agency, place)
	if err != nil {
		return nil, err
	}
	type row struct {
		At     time.Time `json:"at"`
		ItemID string    `json:"item_id"`
		Lot    string    `json:"lot"`
		From   string    `json:"from_place"`
		To     string    `json:"to_place"`
		N      int64     `json:"n"`
		Why    string    `json:"why"`
		By     string    `json:"by"`
		TripID string    `json:"trip_id"`
		Note   string    `json:"note"`
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	return map[string]any{"moves": list}, err
}

func (s *Server) events(q ask) (any, error) {
	before, _ := strconv.ParseInt(q.URL.Query().Get("before"), 10, 64)
	rows, err := s.DB.Query(q.Context(), `SELECT e.seq, e.at, e.who, e.what, e.vehicle_id, coalesce(v.name,''), e.detail FROM fleet.events e LEFT JOIN fleet.vehicles v USING (vehicle_id) WHERE e.agency_id=$1 AND ($2=0 OR e.seq<$2) ORDER BY e.seq DESC LIMIT 200`, q.agency, before)
	if err != nil {
		return nil, err
	}
	type row struct {
		Seq       int64     `json:"seq"`
		At        time.Time `json:"at"`
		Who       string    `json:"who"`
		What      string    `json:"what"`
		VehicleID string    `json:"vehicle_id"`
		Vehicle   string    `json:"vehicle"`
		Detail    string    `json:"detail"`
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	return map[string]any{"events": list}, err
}

func money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, c/100, c%100)
}

// table makes a file a spreadsheet can open. Words that a spreadsheet would run as a
// formula get a mark in front.
func table(name string, lines [][]string) *fileOut {
	var b bytes.Buffer
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	for _, l := range lines {
		for i, c := range l {
			if c != "" && strings.ContainsRune("=+@\t\r", rune(c[0])) || strings.HasPrefix(c, "-") && strings.Trim(c, "-0123456789.") != "" {
				l[i] = "'" + c
			}
		}
		w.Write(l) //nolint:errcheck // into memory
	}
	w.Flush()
	return &fileOut{name, b.Bytes()}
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
