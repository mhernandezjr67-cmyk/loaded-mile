package series

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"
)

// Batch is what a caller sends.
type Batch struct {
	AsOf  string `json:"as_of,omitempty"`
	Cases []Case `json:"cases"`
}

// Answer has one result or one refusal for every case, and all work in one list.
type Answer struct {
	AsOf      string    `json:"as_of"`
	Results   []Result  `json:"results"`
	NotJudged []Refusal `json:"not_judged"`
	Work      []AllWork `json:"work"`
}

// AllWork is one thing to do, with whose it is.
type AllWork struct {
	AgencyID  string `json:"agency_id"`
	PatientID string `json:"patient_id"`
	Work
}

// Refusal is a case with mistakes in it.
type Refusal struct {
	AgencyID  string `json:"agency_id"`
	PatientID string `json:"patient_id"`
	Error     string `json:"error"`
}

// All looks at every case.
func All(b Batch, today string) Answer {
	out := Answer{AsOf: cmp.Or(b.AsOf, today), Results: []Result{}, NotJudged: []Refusal{}, Work: []AllWork{}}
	seen := map[[2]string]bool{}
	for _, c := range b.Cases {
		id := [2]string{c.Agency.AgencyID, c.Patient.PatientID}
		var r *Result
		err := errors.New("the same patient is in this batch twice")
		if !seen[id] {
			r, err = Look(c, out.AsOf)
		}
		seen[id] = true
		if err != nil {
			out.NotJudged = append(out.NotJudged, Refusal{id[0], id[1], err.Error()})
			continue
		}
		out.Results = append(out.Results, *r)
		for _, w := range r.Work {
			out.Work = append(out.Work, AllWork{id[0], id[1], w})
		}
	}
	slices.SortStableFunc(out.Work, func(a, b AllWork) int { return cmp.Compare(a.DueDate, b.DueDate) })
	return out
}

// Read reads a batch strictly.
func Read(b []byte) (q Batch, err error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil {
		return q, err
	}
	if _, err := d.Token(); err != io.EOF {
		return q, errors.New("there is something after the JSON")
	}
	return q, nil
}

// Handler answers over HTTP. It has no sign-in and keeps nothing.
func Handler(now func() time.Time) http.Handler {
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
		send(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/series", func(w http.ResponseWriter, r *http.Request) {
		fail := func(status int, why string) { send(w, status, map[string]string{"error": why}) }
		if k, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); k != "application/json" {
			fail(http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
		if err != nil {
			fail(http.StatusRequestEntityTooLarge, "the request is too big or was cut off")
			return
		}
		q, err := Read(b)
		if err != nil {
			fail(http.StatusBadRequest, "not the JSON the README describes: "+err.Error())
			return
		}
		if len(q.Cases) == 0 || len(q.Cases) > 2000 {
			fail(http.StatusUnprocessableEntity, "send 1 to 2000 cases")
			return
		}
		send(w, http.StatusOK, All(q, now().In(texas).Format(time.DateOnly)))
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
