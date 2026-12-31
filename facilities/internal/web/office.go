package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"loadedmile/facilities/internal/desk"
)

// Office is for one program, the agencies part: it starts an agency here, or corrects its
// name and address. Its key opens it. Without a key of 24 letters or more it stays shut.
func Office(s *desk.Service, key string) http.Handler {
	m := http.NewServeMux()
	say := func(r http.ResponseWriter, status int, v any) {
		r.Header().Set("Content-Type", "application/json")
		r.Header().Set("Cache-Control", "no-store")
		r.WriteHeader(status)
		json.NewEncoder(r).Encode(v) //nolint:errcheck // the reader has gone away
	}
	open := func(f func(q *http.Request, id string) (any, error)) http.HandlerFunc {
		want := sha256.Sum256([]byte(key))
		return func(r http.ResponseWriter, q *http.Request) {
			t, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
			got := sha256.Sum256([]byte(t))
			if len(key) < 24 || subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
				say(r, 401, map[string]string{"code": "bad_key", "message": "This key does not open anything."})
				return
			}
			q.Body = http.MaxBytesReader(r, q.Body, 1<<16)
			v, err := f(q, q.PathValue("id"))
			var pr *desk.Problem
			switch {
			case err == nil:
				say(r, 200, v)
			case errors.As(err, &pr):
				say(r, pr.Status, map[string]string{"code": pr.Code, "message": pr.Text})
			default:
				if q.Context().Err() == nil {
					slog.Error("request", "path", "/v1/agencies", "error", err)
				}
				say(r, 503, map[string]string{"code": "try_again", "message": "Nothing was changed. Send it again."})
			}
		}
	}
	m.HandleFunc("GET /v1/agencies/{id}", open(func(q *http.Request, id string) (any, error) {
		if !keepable(q.URL.Query()) || !keepable(map[string][]string{"": {id}}) {
			return nil, desk.ErrNotFound
		}
		return s.Agency(q.Context(), id)
	}))
	m.HandleFunc("PUT /v1/agencies/{id}", open(func(q *http.Request, id string) (any, error) {
		a := desk.Agency{}
		d := json.NewDecoder(q.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&a); err != nil || a.ID != id {
			return nil, &desk.Problem{Status: 400, Code: "bad_json", Text: "Send the agency as JSON, with the same agency_id as in the address."}
		}
		if err := s.PutAgency(q.Context(), a); err != nil {
			return nil, err
		}
		return s.Agency(q.Context(), id)
	}))
	// The costs part says what a trip costs by the agency's books.
	m.HandleFunc("PUT /v1/agencies/{id}/cost", open(func(q *http.Request, id string) (any, error) {
		c := desk.Measured{}
		d := json.NewDecoder(q.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&c); err != nil || c.AgencyID != id {
			return nil, &desk.Problem{Status: 400, Code: "bad_json", Text: "Send the costs as JSON, with the same agency_id as in the address."}
		}
		return map[string]bool{"done": true}, s.PutMeasured(q.Context(), c)
	}))
	m.HandleFunc("GET /v1/agencies/{id}/rides", open(func(q *http.Request, id string) (any, error) {
		v := q.URL.Query()
		if !keepable(v) || !keepable(map[string][]string{"": {id}}) {
			return nil, desk.ErrNotFound
		}
		l, err := s.Rides(q.Context(), id, v.Get("from"), v.Get("to"))
		return map[string]any{"rides": append([]desk.Ride{}, l...)}, err
	}))
	return m
}
