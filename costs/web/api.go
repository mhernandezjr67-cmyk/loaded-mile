package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"loadedmile/costs/calc"
	"loadedmile/costs/desk"
)

func answer(r http.ResponseWriter, status int, v any) {
	r.Header().Set("Content-Type", "application/json")
	r.WriteHeader(status)
	json.NewEncoder(r).Encode(v) //nolint:errcheck // the reader has gone away
}

// api is for other programs. One key opens it for the whole office.
func (w *server) api(m *http.ServeMux, key string) {
	m.HandleFunc("GET /healthz", func(r http.ResponseWriter, q *http.Request) {
		if _, err := w.s.DB.Exec(q.Context(), "SELECT 1 FROM agencies LIMIT 1"); err != nil {
			answer(r, 503, map[string]any{"ok": false})
			return
		}
		answer(r, 200, map[string]any{"ok": true, "part": Part, "mode": "test"})
	})
	want := sha256.Sum256([]byte(key))
	keyed := func(f func(q *http.Request, id string) (any, error)) http.HandlerFunc {
		return func(r http.ResponseWriter, q *http.Request) {
			t, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
			got := sha256.Sum256([]byte(t))
			var out any
			err := error(&desk.Problem{Status: 401, Code: "bad_key", Text: "This key does not open anything."})
			if len(key) >= 24 && subtle.ConstantTimeCompare(want[:], got[:]) == 1 {
				q.Body = http.MaxBytesReader(r, q.Body, 4<<20)
				out, err = f(q, q.PathValue("id"))
			}
			if err != nil {
				pr := problem(q, err)
				answer(r, pr.Status, map[string]string{"code": pr.Code, "message": pr.Text})
				return
			}
			answer(r, 200, out)
		}
	}
	read := func(q *http.Request, to any) error {
		d := json.NewDecoder(q.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(to); err != nil {
			return &desk.Problem{Status: 400, Code: "bad_json", Text: "This is not JSON we can read: " + strings.ToValidUTF8(err.Error(), "?")}
		}
		return nil
	}
	m.HandleFunc("GET /v1/agencies/{id}", keyed(func(q *http.Request, id string) (any, error) { return w.s.Agency(q.Context(), id) }))
	m.HandleFunc("PUT /v1/agencies/{id}", keyed(func(q *http.Request, id string) (any, error) {
		a := desk.Agency{}
		if err := read(q, &a); err != nil {
			return nil, err
		}
		if a.ID != id {
			return nil, wrong("agency_id must be the same as in the address.")
		}
		if err := w.s.PutAgency(q.Context(), a); err != nil {
			return nil, err
		}
		return w.s.Agency(q.Context(), id)
	}))
	m.HandleFunc("POST /v1/agencies/{id}/trips", keyed(func(q *http.Request, id string) (any, error) {
		in := struct {
			Trips []desk.Trip `json:"trips"`
		}{}
		if err := read(q, &in); err != nil {
			return nil, err
		}
		return w.s.TakeTrips(q.Context(), id, in.Trips)
	}))
	m.HandleFunc("POST /v1/agencies/{id}/duties", keyed(func(q *http.Request, id string) (any, error) {
		in := struct {
			Duties []desk.Duty `json:"duties"`
		}{}
		if err := read(q, &in); err != nil {
			return nil, err
		}
		return w.s.TakeDuties(q.Context(), id, in.Duties)
	}))
	m.HandleFunc("POST /v1/agencies/{id}/costs", keyed(func(q *http.Request, id string) (any, error) {
		in := struct {
			Source string      `json:"source"`
			Costs  []desk.Line `json:"costs"`
		}{}
		if err := read(q, &in); err != nil {
			return nil, err
		}
		if s := strings.TrimSpace(in.Source); s == "" || len(s) > 60 || strings.Contains(s, "\x00") {
			return nil, wrong("source says which part sends this, in at most 60 letters.")
		}
		return w.s.TakeLines(q.Context(), id, strings.TrimSpace(in.Source), in.Costs)
	}))
	m.HandleFunc("GET /v1/agencies/{id}/months/{month}", keyed(func(q *http.Request, id string) (any, error) {
		m, err := w.s.MonthFor(q.Context(), id, q.PathValue("month"))
		if err != nil {
			return nil, err
		}
		rides := map[string]*calc.Cost{}
		if q.URL.Query().Get("rides") == "1" {
			rides = m.Done.Of
		}
		return map[string]any{"month": m.Month, "state": m.State, "cost_cents": m.Done.Total, "not_spread_cents": m.Done.Left, "other_income_cents": m.Income, "sum": m.All, "ambulances": append([]calc.Pool{}, m.Done.Pools...), "questions": append([]desk.Question{}, m.Questions...), "rides": rides}, nil
	}))
	m.HandleFunc("GET /v1/agencies/{id}/year", keyed(func(q *http.Request, id string) (any, error) {
		y, err := w.s.YearFor(q.Context(), id, q.URL.Query().Get("to"))
		if err != nil {
			return nil, err
		}
		months := []string{}
		for _, m := range y.Used {
			months = append(months, m.Month)
		}
		list := func(l []*calc.Sum) []*calc.Sum { return append([]*calc.Sum{}, l...) }
		return map[string]any{"months": months, "approved": y.Sure, "cost_cents": y.Cost, "other_income_cents": y.Income, "all": y.All, "break_even": y.Even, "ambulances": append([]desk.Pool{}, y.Pools...), "contracts": list(y.Contracts), "payers": list(y.Payers), "levels": list(y.Levels)}, nil
	}))
	m.HandleFunc("GET /v1/agencies/{id}/prices", keyed(func(q *http.Request, id string) (any, error) { return w.s.Prices(q.Context(), id) }))
	m.HandleFunc("POST /v1/agencies/{id}/offer", keyed(func(q *http.Request, id string) (any, error) {
		o := &calc.Offer{}
		if err := read(q, o); err != nil {
			return nil, err
		}
		y, err := w.s.YearFor(q.Context(), id, "")
		if err != nil {
			return nil, err
		}
		return y.Weigh(o)
	}))
}
