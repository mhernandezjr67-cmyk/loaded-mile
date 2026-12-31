// Package web is the JSON interface and the one page over it.
package web

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/privacy/book"
	"loadedmile/privacy/door"
	"loadedmile/privacy/law"
	"loadedmile/privacy/letters"
	"loadedmile/privacy/store"
)

//go:embed index.html
var page []byte

//go:embed app.js
var script []byte

//go:embed style.css
var style []byte

// The words of the shared sign-in. Settings, the end of a hold, the second word on a
// destruction and everything about breaches need manage.
const look, work, manage, logs = "mail.look", "mail.work", "people.manage", "log.look"

// Server answers over HTTP.
type Server struct {
	Store *store.Store
	Door  *door.Door
}

var refused = book.Refusal{Code: "not_allowed", Text: "Your job does not include that here."}

// Handler serves everything.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	file := func(kind string, b []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind+"; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(b) //nolint:errcheck // the reader has gone away
		}
	}
	m.HandleFunc("GET /{$}", file("text/html", page))
	m.HandleFunc("GET /app.js", file("text/javascript", script))
	m.HandleFunc("GET /style.css", file("text/css", style))
	on := func(route string, f func(r *http.Request) (any, error)) {
		m.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	on("GET /healthz", func(r *http.Request) (any, error) { return map[string]bool{"ok": true}, s.Store.DB.Ping(r.Context()) })
	on("GET /v1/me", s.me)

	// people and programs. agency checks the right at the agency in the address.
	agency := func(route, need string, programs bool, f func(r *http.Request, a string) (any, error)) {
		on(route, func(r *http.Request) (any, error) {
			a := r.PathValue("agency_id")
			if !(programs && door.Program(r.Context())) && !door.Person(r.Context(), a, need) {
				return nil, refused
			}
			return f(r, a)
		})
	}
	const a = "/v1/agencies/{agency_id}"
	agency("GET "+a+"/work", look, false, s.work)
	agency("GET "+a+"/settings", look, false, func(r *http.Request, a string) (any, error) { return s.Store.Agency(r.Context(), a) })
	agency("PUT "+a+"/settings", manage, false, func(r *http.Request, a string) (any, error) {
		in, err := body[struct {
			book.Agency
			By string `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		in.AgencyID, in.SetBy, in.SetOn = a, "", ""
		if err := s.Store.SaveAgency(r.Context(), door.Name(r.Context(), in.By), in.Agency); err != nil {
			return nil, err
		}
		return s.Store.Agency(r.Context(), a)
	})
	agency("PUT "+a+"/trips", work, true, func(r *http.Request, a string) (any, error) {
		in, err := body[struct {
			Trips []book.Trip `json:"trips"`
		}](r)
		if err != nil {
			return nil, err
		}
		return map[string]int{"saved": len(in.Trips)}, s.Store.SaveTrips(r.Context(), a, in.Trips)
	})

	agency("GET "+a+"/requests", look, false, func(r *http.Request, a string) (any, error) {
		list, err := s.requests(r.Context(), a)
		return map[string]any{"requests": list}, err
	})
	agency("POST "+a+"/requests", work, false, func(r *http.Request, a string) (any, error) {
		in, err := body[struct {
			book.Request
			By string `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		in.AgencyID = a
		if err := s.Store.AddRequest(r.Context(), door.Name(r.Context(), in.By), &in.Request); err != nil {
			return nil, err
		}
		return s.request(r, a, in.RequestID)
	})
	agency("GET "+a+"/requests/{request_id}", look, false, func(r *http.Request, a string) (any, error) { return s.request(r, a, r.PathValue("request_id")) })
	agency("POST "+a+"/requests/{request_id}/events", work, false, func(r *http.Request, a string) (any, error) {
		e, err := body[book.Event](r)
		if err != nil {
			return nil, err
		}
		e.By = door.Name(r.Context(), e.By)
		if _, err := s.Store.Happened(r.Context(), a, r.PathValue("request_id"), e); err != nil {
			return nil, err
		}
		return s.request(r, a, r.PathValue("request_id"))
	})
	agency("GET "+a+"/requests/{request_id}/letters/{which}", look, false, func(r *http.Request, a string) (any, error) {
		x, err := s.Store.Request(r.Context(), a, r.PathValue("request_id"))
		if err != nil {
			return nil, err
		}
		ag, err := s.Store.Agency(r.Context(), a)
		if err != nil {
			return nil, err
		}
		var l book.List
		if x.Kind == "list" {
			if l, err = s.Store.List(r.Context(), x); err != nil {
				return nil, err
			}
		}
		t, err := letters.ForRequest(r.PathValue("which"), ag, x, l)
		return map[string]any{"letter": t, "for_staff": l.Staff}, err
	})

	agency("GET "+a+"/sent", look, false, func(r *http.Request, a string) (any, error) {
		list, err := s.Store.Sent(r.Context(), a, r.URL.Query().Get("trip_id"), 500)
		return map[string]any{"sent": list}, err
	})
	agency("POST "+a+"/sent", work, true, func(r *http.Request, a string) (any, error) {
		x, err := body[book.Sent](r)
		if err != nil {
			return nil, err
		}
		x.AgencyID, x.By = a, door.Name(r.Context(), x.By)
		if x.Source == "" || !door.Program(r.Context()) || door.Signed(r.Context()) {
			x.Source, x.SourceID = "typed", ""
		}
		added, err := s.Store.AddSent(r.Context(), &x)
		return map[string]any{"added": added, "seq": x.Seq}, err
	})
	agency("POST "+a+"/sent/{seq}/strike", work, false, func(r *http.Request, a string) (any, error) {
		in, err := body[reason](r)
		if err != nil {
			return nil, err
		}
		n, _ := strconv.ParseInt(r.PathValue("seq"), 10, 64)
		return map[string]bool{"ok": true}, s.Store.Strike(r.Context(), a, n, door.Name(r.Context(), in.By), in.Why)
	})
	agency("GET "+a+"/pauses", look, false, func(r *http.Request, a string) (any, error) {
		list, err := s.Store.Pauses(r.Context(), a)
		return map[string]any{"pauses": list}, err
	})
	agency("POST "+a+"/pauses", work, false, func(r *http.Request, a string) (any, error) {
		p, err := body[book.Pause](r)
		if err != nil {
			return nil, err
		}
		p.AgencyID, p.By = a, door.Name(r.Context(), p.By)
		return &p, s.Store.AddPause(r.Context(), &p)
	})
	agency("POST "+a+"/may", look, true, func(r *http.Request, a string) (any, error) {
		x, err := body[book.Ask](r)
		if err != nil {
			return nil, err
		}
		x.AgencyID = a
		return s.Store.May(r.Context(), x)
	})

	agency("GET "+a+"/keeping", look, false, func(r *http.Request, a string) (any, error) { return s.Store.Keep(r.Context(), a) })
	agency("GET "+a+"/keeping/{trip_id}", look, true, func(r *http.Request, a string) (any, error) {
		return s.Store.KeptTrip(r.Context(), a, r.PathValue("trip_id"))
	})
	agency("GET "+a+"/holds", look, false, func(r *http.Request, a string) (any, error) {
		list, err := s.Store.Holds(r.Context(), a)
		return map[string]any{"holds": list}, err
	})
	agency("POST "+a+"/holds", work, true, func(r *http.Request, a string) (any, error) {
		h, err := body[book.Hold](r)
		if err != nil {
			return nil, err
		}
		h.AgencyID, h.By = a, door.Name(r.Context(), h.By)
		return &h, s.Store.AddHold(r.Context(), &h)
	})
	agency("POST "+a+"/holds/{hold_id}/end", manage, false, func(r *http.Request, a string) (any, error) {
		in, err := body[reason](r)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.Store.EndHold(r.Context(), a, r.PathValue("hold_id"), door.Name(r.Context(), in.By), in.Why)
	})
	agency("GET "+a+"/lots", look, true, func(r *http.Request, a string) (any, error) {
		list, err := s.Store.Batches(r.Context(), a)
		return map[string]any{"lots": lots(list)}, err
	})
	agency("POST "+a+"/lots", work, false, func(r *http.Request, a string) (any, error) {
		in, err := body[struct {
			TripIDs []string `json:"trip_ids"`
			By      string   `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		return s.Store.AddBatch(r.Context(), a, door.Name(r.Context(), in.By), in.TripIDs)
	})
	agency("POST "+a+"/lots/{batch_id}", work, false, func(r *http.Request, a string) (any, error) {
		in, err := body[struct {
			store.Step
			By string `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		if in.Do == "approve" && !door.Person(r.Context(), a, manage) {
			return nil, refused
		}
		return s.Store.MoveBatch(r.Context(), a, r.PathValue("batch_id"), door.Name(r.Context(), in.By), in.Step)
	})
	agency("GET "+a+"/log", look, false, func(r *http.Request, a string) (any, error) {
		list, err := s.Store.Did(r.Context(), a)
		return map[string]any{"log": list}, err
	})
	s.breaches(on)

	inside := s.Door.Guard([]string{"/healthz"}, m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			reply(w, r, nil, book.Refusal{Code: "only_here", Text: "This program answers only on this computer."})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" {
				reply(w, r, nil, book.Refusal{Code: "other_site", Text: "Another web site may not write here."})
				return
			}
			if t, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); t != "application/json" {
				reply(w, r, nil, book.Refusal{Code: "send_json", Text: "Send JSON, with Content-Type application/json."})
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		inside.ServeHTTP(w, r)
	})
}

type reason struct {
	Why string `json:"why"`
	By  string `json:"by"`
}

// Lot is a batch with its state in a word.
type Lot struct {
	*book.Batch
	State string `json:"state"`
}

func lots(list []*book.Batch) []Lot {
	out := []Lot{}
	for _, b := range list {
		out = append(out, Lot{b, b.State()})
	}
	return out
}

/* ---- breaches belong to the billing company, across its agencies ---- */

func (s *Server) breaches(on func(string, func(*http.Request) (any, error))) {
	see := func(r *http.Request) bool { return door.Person(r.Context(), "", manage, logs) }
	may := func(r *http.Request) bool { return door.Person(r.Context(), "", manage) }
	on("GET /v1/breaches", func(r *http.Request) (any, error) {
		if !see(r) {
			return nil, refused
		}
		list, err := s.breachList(r.Context())
		return map[string]any{"breaches": list}, err
	})
	// For the part safeguards: how many are open, and whether a day was missed. No names.
	on("GET /v1/counts", func(r *http.Request) (any, error) {
		if !door.Program(r.Context()) {
			return nil, book.Refusal{Code: "not_allowed", Text: "Only another program may ask this."}
		}
		list, err := s.breachList(r.Context())
		if err != nil {
			return nil, err
		}
		open, late := 0, 0
		for _, b := range list {
			if b.View.Closed != "" {
				continue
			}
			open++
			if slices.ContainsFunc(b.View.Due, func(d book.Due) bool { return d.State == "missed" && d.Kind == "must" }) {
				late++
			}
		}
		return map[string]int{"open": open, "late": late}, nil
	})
	on("POST /v1/breaches", func(r *http.Request) (any, error) {
		if !may(r) {
			return nil, refused
		}
		in, err := body[struct {
			book.Breach
			By string `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		if err := s.known(r.Context(), in.People); err != nil {
			return nil, err
		}
		if err := s.Store.AddBreach(r.Context(), door.Name(r.Context(), in.By), &in.Breach); err != nil {
			return nil, err
		}
		return s.breach(r, in.BreachID)
	})
	on("GET /v1/breaches/{breach_id}", func(r *http.Request) (any, error) {
		if !see(r) {
			return nil, refused
		}
		return s.breach(r, r.PathValue("breach_id"))
	})
	on("POST /v1/breaches/{breach_id}/change", func(r *http.Request) (any, error) {
		if !may(r) {
			return nil, refused
		}
		in, err := body[struct {
			Words  map[string]string `json:"words"`
			People []book.Person     `json:"people"`
			By     string            `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		if err := s.known(r.Context(), in.People); err != nil {
			return nil, err
		}
		if _, err := s.Store.EditBreach(r.Context(), r.PathValue("breach_id"), door.Name(r.Context(), in.By), in.Words, in.People); err != nil {
			return nil, err
		}
		return s.breach(r, r.PathValue("breach_id"))
	})
	on("POST /v1/breaches/{breach_id}/events", func(r *http.Request) (any, error) {
		if !may(r) {
			return nil, refused
		}
		e, err := body[book.BreachEvent](r)
		if err != nil {
			return nil, err
		}
		e.By = door.Name(r.Context(), e.By)
		if _, err := s.Store.BreachHappened(r.Context(), r.PathValue("breach_id"), e); err != nil {
			return nil, err
		}
		return s.breach(r, r.PathValue("breach_id"))
	})
	on("GET /v1/breaches/{breach_id}/letters/{n}", func(r *http.Request) (any, error) {
		if !see(r) {
			return nil, refused
		}
		b, err := s.Store.Breach(r.Context(), r.PathValue("breach_id"))
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil || n < 0 || n >= len(b.People) {
			return nil, store.None("person in it")
		}
		a, err := s.Store.Agency(r.Context(), b.People[n].AgencyID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"letter": letters.ForBreach(b, a, b.People[n])}, nil
	})
}

func (s *Server) known(ctx context.Context, list []book.Person) error {
	all, err := s.Store.Agencies(ctx)
	if err != nil {
		return err
	}
	for i, p := range list {
		if _, ok := all[p.AgencyID]; !ok {
			return book.Refusal{Code: "agency_id", Text: "Person " + strconv.Itoa(i+1) + " is at an agency that is not on file: " + p.AgencyID + "."}
		}
	}
	return nil
}

type breachLine struct {
	BreachID string          `json:"breach_id"`
	Title    string          `json:"title"`
	FoundOn  string          `json:"found_on"`
	View     book.BreachView `json:"view"`
}

func (s *Server) breachList(ctx context.Context) ([]breachLine, error) {
	list, err := s.Store.Breaches(ctx)
	if err != nil {
		return nil, err
	}
	ags, err := s.Store.Agencies(ctx)
	if err != nil {
		return nil, err
	}
	out := []breachLine{}
	for _, b := range list {
		out = append(out, breachLine{b.BreachID, b.Title, b.FoundOn, b.Look(ags, s.Store.Company())})
	}
	return out, nil
}

func (s *Server) breach(r *http.Request, id string) (any, error) {
	b, err := s.Store.Breach(r.Context(), id)
	if err != nil {
		return nil, err
	}
	ags, err := s.Store.Agencies(r.Context())
	if err != nil {
		return nil, err
	}
	return map[string]any{"breach": b, "view": b.Look(ags, s.Store.Company())}, nil
}

/* ---- requests ---- */

type requestLine struct {
	RequestID string       `json:"request_id"`
	Kind      string       `json:"kind"`
	Patient   book.Patient `json:"patient"`
	Received  string       `json:"received_on"`
	TripIDs   []string     `json:"trip_ids"`
	View      book.View    `json:"view"`
}

func (s *Server) requests(ctx context.Context, a string) ([]requestLine, error) {
	ag, err := s.Store.Agency(ctx, a)
	if err != nil {
		return nil, err
	}
	list, err := s.Store.Requests(ctx, a, "")
	if err != nil {
		return nil, err
	}
	today, out := s.Store.Today(ag), []requestLine{}
	for _, r := range list {
		out = append(out, requestLine{r.RequestID, r.Kind, r.Patient, r.ReceivedOn, r.TripIDs, r.Look(ag.State, today)})
	}
	slices.SortStableFunc(out, func(x, y requestLine) int {
		return cmp.Or(cmp.Compare(cmp.Or(x.View.Next, "9"), cmp.Or(y.View.Next, "9")), cmp.Compare(y.Received, x.Received), cmp.Compare(x.RequestID, y.RequestID))
	})
	return out, nil
}

func (s *Server) request(r *http.Request, a, id string) (any, error) {
	x, err := s.Store.Request(r.Context(), a, id)
	if err != nil {
		return nil, err
	}
	ag, err := s.Store.Agency(r.Context(), a)
	if err != nil {
		return nil, err
	}
	return map[string]any{"request": x, "view": x.Look(ag.State, s.Store.Today(ag))}, nil
}

// Work is one thing on the first page.
type Work struct {
	On     string `json:"on"` // empty: no day, but it needs a person
	What   string `json:"what"`
	About  string `json:"about"`
	Late   bool   `json:"late"`
	Ours   bool   `json:"ours"` // a day we chose, not the law
	Rule   string `json:"rule"`
	Kind   string `json:"kind"` // request, breach, lot or settings
	ID     string `json:"id"`
	TripID string `json:"trip_id,omitempty"`
}

// work gathers all that is open, the most urgent first.
func (s *Server) work(r *http.Request, a string) (any, error) {
	ctx := r.Context()
	ag, err := s.Store.Agency(ctx, a)
	if err != nil {
		return nil, err
	}
	out := []Work{}
	list, err := s.requests(ctx, a)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		about := book.Kinds[x.Kind] + " for " + x.Patient.Name
		before := len(out)
		for _, d := range x.View.Due {
			if d.Open() {
				out = append(out, Work{On: d.On, What: d.What, About: about, Late: d.State == "missed", Ours: d.Kind == "ours", Rule: d.Source, Kind: "request", ID: x.RequestID})
			}
		}
		if len(out) == before {
			for _, t := range x.View.Do {
				out = append(out, Work{What: t, About: about, Kind: "request", ID: x.RequestID})
			}
		}
	}
	if door.Person(ctx, "", manage, logs) {
		all, err := s.breachList(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range all {
			for _, d := range b.View.Due {
				if d.Open() && b.View.Closed == "" {
					out = append(out, Work{On: d.On, What: d.What, About: b.Title, Late: d.State == "missed", Ours: d.Kind == "ours", Rule: d.Source, Kind: "breach", ID: b.BreachID})
				}
			}
		}
	}
	lots, err := s.Store.Batches(ctx, a)
	if err != nil {
		return nil, err
	}
	for _, b := range lots {
		switch b.State() {
		case "waiting":
			out = append(out, Work{What: "Approve the destruction of papers, or stop it", About: plural(len(b.TripIDs), "trip") + ", chosen by " + b.MadeBy, Kind: "lot", ID: b.BatchID})
		case "approved":
			out = append(out, Work{What: "Have the papers destroyed and write down the proof", About: plural(len(b.TripIDs), "trip"), Kind: "lot", ID: b.BatchID})
		}
	}
	if ag.SetOn == "" {
		out = append(out, Work{What: "Set how long papers are kept, with a lawyer", About: "Until then, nothing may be destroyed", Kind: "settings"})
	}
	if ag.Contact == "" {
		out = append(out, Work{What: "Name the privacy contact and a telephone number", About: "Letters of refusal need it", Kind: "settings"})
	}
	slices.SortStableFunc(out, func(x, y Work) int { return cmp.Compare(cmp.Or(x.On, "9"), cmp.Or(y.On, "9")) })
	return map[string]any{"today": s.Store.Today(ag), "work": out}, nil
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// me says who is asking, what they may do, and every list the page needs.
func (s *Server) me(r *http.Request) (any, error) {
	all, err := s.Store.Agencies(r.Context())
	if err != nil {
		return nil, err
	}
	type one struct {
		ID     string `json:"agency_id"`
		Name   string `json:"name"`
		Work   bool   `json:"work"`
		Manage bool   `json:"manage"`
	}
	ctx, list := r.Context(), []one{}
	for _, a := range all {
		if door.Person(ctx, a.AgencyID, look) {
			list = append(list, one{a.AgencyID, a.Name, door.Person(ctx, a.AgencyID, work), door.Person(ctx, a.AgencyID, manage)})
		}
	}
	slices.SortFunc(list, func(x, y one) int { return cmp.Compare(x.Name, y.Name) })
	you := ""
	if door.Signed(ctx) {
		you = door.Name(ctx, "")
	}
	types := map[string]any{}
	for k, t := range book.Types {
		types[k] = map[string]any{"text": t.Text, "kinds": t.Kinds}
	}
	return map[string]any{"you": you, "agencies": list, "breaches": map[string]bool{"look": door.Person(ctx, "", manage, logs), "work": door.Person(ctx, "", manage)}, "today": s.Store.Company(),
		"kinds": book.Kinds, "events": types, "no_copy": law.NoCopy, "no_correction": law.NoAmend, "bases": law.Bases, "exceptions": law.Exceptions, "factors": law.Factors, "rules": law.Sources, "new_access": law.NewAccess}, nil
}

/* ---- plumbing ---- */

func body[T any](r *http.Request) (T, error) {
	var in T
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return in, book.Refusal{Code: "bad_json", Text: "The request cannot be read: " + err.Error()}
	}
	return in, nil
}

var statuses = map[string]int{"not_found": 404, "not_allowed": 403, "only_here": 403, "other_site": 403, "send_json": 415}

func reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	status := 200
	if err != nil {
		var x book.Refusal
		var pg *pgconn.PgError
		switch {
		case errors.As(err, &x):
			status, out = cmp.Or(statuses[x.Code], 400), map[string]string{"code": x.Code, "error": x.Text}
		case errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22"): // letters no database can keep
			status, out = 400, map[string]string{"code": "bad_value", "error": "Something in it cannot be kept, such as a zero byte."}
		default:
			if r.Context().Err() == nil {
				slog.Error("request", "path", r.URL.Path, "error", err)
			}
			status, out = 500, map[string]string{"code": "server", "error": "Something went wrong here. Nothing was changed."}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out) //nolint:errcheck // the reader has gone away
}
