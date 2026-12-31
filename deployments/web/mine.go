package web

import (
	"net/http"
	"slices"

	"loadedmile/deployments/pass"
	"loadedmile/deployments/rules"
	"loadedmile/deployments/store"
)

// Mine is what somebody sees of their own mission: no pay, and nobody else's day.
type Mine struct {
	Agency   string          `json:"agency_id"`
	ID       string          `json:"mission_id"`
	Name     string          `json:"name"`
	Place    string          `json:"place"`
	Person   string          `json:"person_id"`
	Who      string          `json:"who"`
	From     string          `json:"from"`
	Until    string          `json:"until"`
	Units    []string        `json:"units"`
	Rentals  []string        `json:"rentals"`
	Spans    []rules.Span    `json:"spans"`
	Days     []rules.Today   `json:"days"`
	Receipts []rules.Receipt `json:"receipts"`
	Now      string          `json:"now"`
	Zone     string          `json:"zone"`
}

// mine is the crews' side. A person reaches only what is theirs, by the name in the pass.
func (s *Server) mine(in *http.ServeMux) {
	who := func(r *http.Request) string {
		if s.Keys == nil {
			return r.URL.Query().Get("person") // alone on one computer there is no sign-in
		}
		if from(r) != "" {
			return ""
		}
		return pass.From(r.Context()).UserID
	}
	one := func(r *http.Request, agency, id string) (*Mine, error) {
		w, err := s.Store.Mission(r.Context(), agency, id)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(w.Mission.People, func(p rules.Person) bool { return p.ID == who(r) })
		if i < 0 {
			return nil, store.Problem{Status: 404, Code: "no_mission", Text: "You are not on this mission."}
		}
		p := &w.Mission.People[i]
		m := &Mine{Agency: agency, ID: id, Name: w.Mission.Name, Place: w.Mission.Place, Person: p.ID, Who: p.Name, From: p.From, Until: p.Until, Units: []string{}, Rentals: []string{}, Spans: []rules.Span{}, Receipts: []rules.Receipt{}, Now: w.Now(s.Store.Now()), Zone: w.Settings.Zone}
		for _, u := range w.Mission.Units {
			m.Units = append(m.Units, u.ID)
			if u.Kind == "rental" {
				m.Rentals = append(m.Rentals, u.ID)
			}
		}
		if d := w.Diaries[p.ID]; d != nil {
			m.Spans = append(m.Spans, d.Spans...)
		}
		m.Days = w.Days(p, s.Store.Now())
		slices.Reverse(m.Days)
		for _, x := range w.Receipts {
			if x.By == p.ID {
				m.Receipts = append(m.Receipts, x)
			}
		}
		return m, nil
	}
	in.HandleFunc("GET /v1/my", func(w http.ResponseWriter, r *http.Request) {
		all, err := s.Store.Mine(r.Context(), who(r))
		if err != nil {
			fail(w, r, err)
			return
		}
		out := []*Mine{}
		for a, l := range all {
			for _, id := range l {
				m, err := one(r, a, id)
				if err != nil {
					fail(w, r, err)
					return
				}
				out = append(out, m)
			}
		}
		slices.SortFunc(out, func(a, b *Mine) int { return -cmpText(a.From, b.From) })
		answer(w, 200, map[string]any{"missions": out, "alone": s.Keys == nil, "kinds": rules.KindWords})
	})
	in.HandleFunc("POST /v1/my/{agency_id}/{mission_id}/did", func(w http.ResponseWriter, r *http.Request) {
		var x struct {
			Did []rules.Did `json:"did"`
		}
		err := read(w, r, &x)
		a, id := r.PathValue("agency_id"), r.PathValue("mission_id")
		if err == nil {
			_, err = one(r, a, id) // are they on it?
		}
		if err != nil {
			fail(w, r, err)
			return
		}
		// What is refused is told, and the phone takes it off its list. The rest is in.
		n, err := s.Store.Did(r.Context(), a, id, who(r), x.Did, who(r))
		out := map[string]any{"in": n}
		if err != nil {
			code, text := said(err)
			if code == 500 {
				fail(w, r, err)
				return
			}
			out["refused"] = text
		}
		m, err := one(r, a, id)
		if err != nil {
			fail(w, r, err)
			return
		}
		out["mission"] = m
		answer(w, 200, out)
	})
	in.HandleFunc("POST /v1/my/{agency_id}/{mission_id}/receipts", func(w http.ResponseWriter, r *http.Request) {
		var x struct {
			ID      string        `json:"receipt_id"` // made by the phone, so that twice sent is once kept
			Receipt rules.Receipt `json:"receipt"`
			Photo   upload        `json:"photo"`
		}
		err := read(w, r, &x)
		a, id := r.PathValue("agency_id"), r.PathValue("mission_id")
		var m *Mine
		if err == nil {
			m, err = one(r, a, id)
		}
		if err == nil && (len(x.ID) < 8 || len(x.ID) > 40 || plain.MatchString(x.ID)) {
			err = rules.Refused("receipt_id is missing")
		}
		if err != nil {
			fail(w, r, err)
			return
		}
		x.ID = who(r) + "-" + x.ID
		if !slices.ContainsFunc(m.Receipts, func(v rules.Receipt) bool { return v.ID == x.ID }) {
			x.Receipt.By = who(r)
			if len(x.Receipt.People) == 0 {
				x.Receipt.People = []string{who(r)}
			}
			x.Receipt.File, x.Receipt.Agreement = "", ""
			if err = x.Receipt.Check(); err == nil {
				if x.Receipt.File, err = s.Store.Upload(r.Context(), a, x.Photo.Name, x.Photo.Body, who(r)); err == nil {
					_, err = s.Store.Put(r.Context(), a, id, "receipt", x.ID, &x.Receipt, who(r))
				}
			}
		}
		if err == nil {
			m, err = one(r, a, id)
		}
		if err != nil {
			fail(w, r, err)
			return
		}
		answer(w, 200, map[string]any{"mission": m})
	})
}

func cmpText(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
