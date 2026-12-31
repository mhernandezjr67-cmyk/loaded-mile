package enroll

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata"
)

const maxTrips = 5000

// Handler answers over HTTP. It has no sign-in and is only for this computer.
func Handler(s *Store, now func() time.Time) http.Handler {
	send := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, status int, why string) {
		send(w, status, map[string]string{"error": why})
	}
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return false
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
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
	// today is the agency's own day, not the server's.
	today := func(r *Record, asked string) string {
		if asked != "" {
			return asked
		}
		z, err := time.LoadLocation(r.TimeZone)
		if err != nil {
			z = time.UTC
		}
		return now().In(z).Format(time.DateOnly)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		send(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/records/{agency_id}", func(w http.ResponseWriter, r *http.Request) {
		if rec := s.Get(r.PathValue("agency_id")); rec != nil {
			send(w, http.StatusOK, rec)
		} else {
			fail(w, http.StatusNotFound, "no record for this agency")
		}
	})
	mux.HandleFunc("PUT /v1/records/{agency_id}", func(w http.ResponseWriter, r *http.Request) {
		var in Record
		if !read(w, r, &in) {
			return
		}
		if in.AgencyID != r.PathValue("agency_id") {
			fail(w, http.StatusBadRequest, "agency_id is not the one in the address")
			return
		}
		out, err := s.Save(in)
		switch {
		case errors.Is(err, ErrRecord):
			fail(w, http.StatusUnprocessableEntity, err.Error())
		case errors.Is(err, ErrVersion):
			fail(w, http.StatusConflict, err.Error())
		case err != nil:
			fail(w, http.StatusServiceUnavailable, "the record could not be written; try again")
		default:
			send(w, http.StatusOK, out)
		}
	})
	mux.HandleFunc("POST /v1/may-bill", func(w http.ResponseWriter, r *http.Request) {
		var in Request
		if !read(w, r, &in) {
			return
		}
		if len(in.Trips) == 0 || len(in.Trips) > maxTrips {
			fail(w, http.StatusUnprocessableEntity, "send 1 to 5000 trips")
			return
		}
		out := Response{Answers: []Answer{}, NotAnswered: []NotAnswered{}}
		for _, t := range in.Trips {
			rec := s.Get(t.AgencyID)
			if rec == nil {
				out.NotAnswered = append(out.NotAnswered, NotAnswered{t.AgencyID, t.TripID, t.PayerID, "no record for this agency; do not bill until there is one"})
				continue
			}
			a, err := rec.Check(t, today(rec, in.AsOf))
			if err != nil {
				out.NotAnswered = append(out.NotAnswered, NotAnswered{t.AgencyID, t.TripID, t.PayerID, err.Error()})
				continue
			}
			out.Answers = append(out.Answers, *a)
		}
		send(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /v1/deadlines", func(w http.ResponseWriter, r *http.Request) {
		rec := s.Get(r.FormValue("agency_id"))
		if rec == nil {
			fail(w, http.StatusNotFound, "no record for this agency")
			return
		}
		on := today(rec, r.FormValue("as_of"))
		if _, ok := day(on); !ok {
			fail(w, http.StatusUnprocessableEntity, "as_of must be a date like 2026-12-30")
			return
		}
		send(w, http.StatusOK, Work{rec.AgencyID, on, rec.Version, rec.Deadlines(on)})
	})
	return local(mux)
}

// Request asks about many trips at once.
type Request struct {
	AsOf  string `json:"as_of,omitempty"`
	Trips []Trip `json:"trips"`
}

// Response holds one answer or one refusal for every trip asked about.
type Response struct {
	Answers     []Answer      `json:"answers"`
	NotAnswered []NotAnswered `json:"not_answered"`
}

// NotAnswered is a trip that could not be judged. It is not a yes.
type NotAnswered struct {
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
	PayerID  string `json:"payer_id"`
	Error    string `json:"error"`
}

// Work is the list of deadlines.
type Work struct {
	AgencyID      string `json:"agency_id"`
	AsOf          string `json:"as_of"`
	RecordVersion int    `json:"record_version"`
	Deadlines     []Due  `json:"deadlines"`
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
