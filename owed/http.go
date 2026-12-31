package owed

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"
)

// SampleRates is a made-up list of published rates.
//
//go:embed testdata/rates.json
var SampleRates []byte

// StateRates is the state's list as last downloaded with "owed update".
//
//go:embed data/rates.json
var StateRates []byte

// Request is a batch of cases.
type Request struct {
	AsOf  string `json:"as_of,omitempty"`
	Cases []Case `json:"cases"`
}

// Response has one result or one refusal for every case.
type Response struct {
	AsOf      string    `json:"as_of"`
	Results   []Result  `json:"results"`
	NotJudged []Refusal `json:"not_judged"`
	Totals    []Total   `json:"totals"`
}

// Refusal is a case with mistakes in it.
type Refusal struct {
	AgencyID string `json:"agency_id"`
	ClaimID  string `json:"claim_id"`
	Error    string `json:"error"`
}

// Total adds up what one plan owes one agency.
type Total struct {
	AgencyID     string `json:"agency_id"`
	PayerID      string `json:"payer_id"`
	Claims       int    `json:"claims"`
	ShortCents   int64  `json:"short_cents"`
	PenaltyCents int64  `json:"penalty_cents"`
}

// Answer judges a whole batch.
func (t *Table) Answer(q Request, today string) Response {
	out := Response{AsOf: cmp.Or(q.AsOf, today), Results: []Result{}, NotJudged: []Refusal{}, Totals: []Total{}}
	sum := map[[2]string]*Total{}
	seen := map[[3]string]bool{}
	for _, c := range q.Cases {
		// Both legs of a round trip can be on one claim.
		if one := [3]string{c.AgencyID, c.ClaimID, c.TripID}; seen[one] {
			out.NotJudged = append(out.NotJudged, Refusal{c.AgencyID, c.ClaimID, "the same trip and claim are in this batch twice"})
			continue
		} else {
			seen[one] = true
		}
		r, err := t.Judge(c, out.AsOf)
		if err != nil {
			out.NotJudged = append(out.NotJudged, Refusal{c.AgencyID, c.ClaimID, err.Error()})
			continue
		}
		out.Results = append(out.Results, *r)
		if r.Result != "owed" {
			continue
		}
		k := [2]string{c.AgencyID, c.PayerID}
		if sum[k] == nil {
			sum[k] = &Total{AgencyID: c.AgencyID, PayerID: c.PayerID}
		}
		sum[k].Claims++
		sum[k].ShortCents += r.ShortCents
		if r.Penalty != nil {
			sum[k].PenaltyCents += r.Penalty.Cents
		}
	}
	for _, x := range sum {
		out.Totals = append(out.Totals, *x)
	}
	slices.SortFunc(out.Totals, func(a, b Total) int {
		return cmp.Or(cmp.Compare(b.ShortCents+b.PenaltyCents, a.ShortCents+a.PenaltyCents), cmp.Compare(a.AgencyID, b.AgencyID), cmp.Compare(a.PayerID, b.PayerID))
	})
	return out
}

// Handler answers over HTTP. It has no sign-in and keeps nothing.
func Handler(t *Table, now func() time.Time) http.Handler {
	send := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	texas, err := time.LoadLocation("America/Chicago")
	if err != nil {
		panic(err) // the time zones are built in
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		send(w, http.StatusOK, map[string]string{"status": "ok", "rates_through": t.Complete})
	})
	fail := func(w http.ResponseWriter, status int, why string) { send(w, status, map[string]string{"error": why}) }
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if k, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); k != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return false
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
		if err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "the request is too big or was cut off")
			return false
		}
		if err := strict(b, v); err != nil {
			fail(w, http.StatusBadRequest, "not the JSON the README describes: "+err.Error())
			return false
		}
		return true
	}
	today := func() string { return now().In(texas).Format(time.DateOnly) }
	mux.HandleFunc("POST /v1/owed", func(w http.ResponseWriter, r *http.Request) {
		var q Request
		if !read(w, r, &q) {
			return
		}
		if len(q.Cases) == 0 || len(q.Cases) > 5000 {
			fail(w, http.StatusUnprocessableEntity, "send 1 to 5000 cases")
			return
		}
		send(w, http.StatusOK, t.Answer(q, today()))
	})
	mux.HandleFunc("POST /v1/takebacks", func(w http.ResponseWriter, r *http.Request) {
		var q TakebackRequest
		if !read(w, r, &q) {
			return
		}
		if len(q.Takebacks) == 0 || len(q.Takebacks) > 5000 {
			fail(w, http.StatusUnprocessableEntity, "send 1 to 5000 takebacks")
			return
		}
		send(w, http.StatusOK, AnswerTakebacks(q, today()))
	})
	return local(mux)
}

// local refuses callers that are not programs on this computer. Without it a web
// page could point its own name at 127.0.0.1 and read the answers in a browser here.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) || r.Header.Get("Origin") != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"this answers programs on this computer only"}`+"\n")
			return
		}
		next.ServeHTTP(w, r)
	})
}
