package join

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/parts"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Funcs(template.FuncMap{"money": Dollars, "words": func(s string) string { return strings.ReplaceAll(s, "_", " ") }}).Parse(pageHTML))

// Totals is where one agency stands, counted from the books.
type Totals struct {
	AgencyID string           `json:"agency_id"`
	Name     string           `json:"name"`
	Stages   map[string]int   `json:"trips_by_stage"`
	Outcomes map[string]int   `json:"trips_by_outcome"`
	Books    map[string]int64 `json:"books_cents"`
	Asks     int              `json:"questions_in_the_books"`
	Brief    string           `json:"brief"`
}

// Totals adds up one agency.
func (a *App) Totals(ctx context.Context, agency string) (*Totals, error) {
	ag := a.agency(agency)
	if ag == nil {
		return nil, &parts.Refused{Status: 404, Code: "not_found", Text: "No such agency."}
	}
	out := &Totals{AgencyID: agency, Name: ag.Billing.Name, Stages: map[string]int{}, Outcomes: map[string]int{}, Books: map[string]int64{}}
	return out, a.In(ctx, agency, func(t *Tx) error {
		count := func(sql string, f func(string, int64)) error {
			rows, err := t.Query(ctx, sql, agency)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var k string
				var n int64
				if err := rows.Scan(&k, &n); err != nil {
					return err
				}
				f(k, n)
			}
			return rows.Err()
		}
		var brief []byte
		if _, err := t.one("SELECT body FROM briefs WHERE agency_id=$1 ORDER BY date DESC LIMIT 1", []any{agency}, &brief); err != nil {
			return err
		}
		var b struct {
			Headline string `json:"headline"`
		}
		json.Unmarshal(brief, &b) //nolint:errcheck // no brief yet
		out.Brief = b.Headline
		return joinErr(
			count("SELECT stage, count(*) FROM trips WHERE agency_id=$1 GROUP BY 1", func(k string, n int64) { out.Stages[k] = int(n) }),
			count("SELECT outcome, count(*) FROM trips WHERE agency_id=$1 AND outcome<>'' GROUP BY 1", func(k string, n int64) { out.Outcomes[k] = int(n) }),
			count("SELECT account, sum(cents)::bigint FROM entries WHERE agency_id=$1 GROUP BY 1", func(k string, n int64) { out.Books[k] = n }),
			count("SELECT 'open', count(*) FROM asks WHERE agency_id=$1 AND closed_at IS NULL", func(_ string, n int64) { out.Asks = int(n) }))
	})
}

// Step is one line of a trip's history.
type Step struct {
	Seq    int             `json:"seq"`
	At     time.Time       `json:"at"`
	Who    string          `json:"who"`
	What   string          `json:"what"`
	Detail json.RawMessage `json:"detail"`
}

// Site is the program's own page and JSON interface.
func (a *App) Site() http.Handler {
	m := http.NewServeMux()
	fail := func(w http.ResponseWriter, r *http.Request, err error) {
		if no, ok := parts.IsRefused(err); ok {
			answerJSON(w, no.Status, map[string]string{"code": no.Code, "message": no.Text})
			return
		}
		if r.Context().Err() == nil {
			slog.Warn("request", "path", r.URL.Path, "error", err)
		}
		answerJSON(w, 503, map[string]string{"code": "try_again", "message": "The database did not answer. Nothing was changed. Try again."})
	}
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.DB.Ping(r.Context()); err != nil {
			answerJSON(w, 503, map[string]any{"ok": false})
			return
		}
		answerJSON(w, 200, map[string]any{"ok": true, "mode": "test", "clock": a.Clock.Now().Format(time.RFC3339)})
	})
	// Behind the shared sign-in real people use the program, and nobody without a
	// pass may see what only the tests need.
	test := func(at string, f http.HandlerFunc) {
		if os.Getenv("LM_ACCESS_KEYS") == "" {
			m.HandleFunc(at, f)
		}
	}
	// Tests move the clock and wait here until all work for that moment is done.
	test("GET /v1/idle", func(w http.ResponseWriter, r *http.Request) {
		var at time.Time
		if err := a.DB.QueryRow(r.Context(), "SELECT clock FROM idle").Scan(&at); err != nil && !noRows(err) {
			fail(w, r, err)
			return
		}
		answerJSON(w, 200, map[string]any{"clock": at.UTC().Format(time.RFC3339Nano)})
	})
	// Made-up letters, so a pretend patient can open their mail. There is no live mode.
	test("GET /v1/test/letters", func(w http.ResponseWriter, r *http.Request) {
		after, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("after"))
		if err != nil {
			after = time.Time{}
		}
		out := []any{}
		for i := range a.Setup.Agencies {
			list, err := a.Patients.Letters(r.Context(), a.Setup.Agencies[i].AgencyID, after)
			if err != nil {
				fail(w, r, err)
				return
			}
			for _, l := range list {
				out = append(out, l)
			}
		}
		answerJSON(w, 200, map[string]any{"letters": out})
	})
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		data := struct {
			Clock    string
			Agencies []*Totals
			Links    []Link
			Unsorted []string
		}{Links: a.Links, Clock: a.Clock.Now().Format("January 2, 2006, 15:04")}
		for i := range a.Setup.Agencies {
			t, err := a.Totals(r.Context(), a.Setup.Agencies[i].AgencyID)
			if err != nil {
				fail(w, r, err)
				return
			}
			data.Agencies = append(data.Agencies, t)
		}
		rows, err := a.DB.Query(r.Context(), "SELECT name || ': ' || why FROM unsorted WHERE settled_at IS NULL ORDER BY received_at LIMIT 20")
		if err == nil {
			data.Unsorted, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		if err != nil {
			fail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		page.Execute(w, data) //nolint:errcheck // the reader has gone away
	})
	person := func(f func(ctx context.Context, agency string, who *parts.Person, r *http.Request) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			agency := r.PathValue("agency_id")
			who := a.Who(agency, key)
			if who == nil {
				answerJSON(w, 401, map[string]string{"code": "bad_key", "message": "This key does not open that agency."})
				return
			}
			out, err := f(r.Context(), agency, who, r)
			if err != nil {
				fail(w, r, err)
				return
			}
			answerJSON(w, 200, out)
		}
	}
	m.HandleFunc("GET /v1/agencies/{agency_id}/totals", person(func(ctx context.Context, agency string, _ *parts.Person, _ *http.Request) (any, error) {
		return a.Totals(ctx, agency)
	}))
	m.HandleFunc("GET /v1/agencies/{agency_id}/work", person(func(ctx context.Context, agency string, _ *parts.Person, r *http.Request) (any, error) {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 5000 {
			n = 200
		}
		list, err := a.WorkList(ctx, agency, n)
		return map[string]any{"work": list}, err
	}))
	m.HandleFunc("POST /v1/agencies/{agency_id}/work/{work_id...}", person(func(ctx context.Context, agency string, who *parts.Person, r *http.Request) (any, error) {
		var in Reply
		d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			return nil, &parts.Refused{Status: 400, Code: "bad_json", Text: err.Error()}
		}
		return map[string]bool{"done": true}, a.Answer(ctx, agency, r.PathValue("work_id"), who, in)
	}))
	m.HandleFunc("GET /v1/agencies/{agency_id}/compliance", person(func(ctx context.Context, agency string, _ *parts.Person, _ *http.Request) (out any, err error) {
		err = a.In(ctx, agency, func(t *Tx) (err error) {
			out, err = a.Guard.Report(agency, t.Today)
			return err
		})
		return out, err
	}))
	m.HandleFunc("GET /v1/agencies/{agency_id}/claims/{claim_id}/paper", person(func(ctx context.Context, agency string, _ *parts.Person, r *http.Request) (any, error) {
		return a.Paper(ctx, agency, r.PathValue("claim_id"))
	}))
	m.HandleFunc("GET /v1/agencies/{agency_id}/trips/{trip_id}", person(func(ctx context.Context, agency string, _ *parts.Person, r *http.Request) (any, error) {
		out := struct {
			TripID  string           `json:"trip_id"`
			ClaimID string           `json:"claim_id"`
			Stage   string           `json:"stage"`
			Outcome string           `json:"outcome"`
			Books   map[string]int64 `json:"books_cents"`
			Steps   []Step           `json:"steps"`
		}{Steps: []Step{}}
		return &out, a.In(ctx, agency, func(t *Tx) error {
			tr, err := t.trip(r.PathValue("trip_id"))
			if err != nil {
				return err
			}
			if tr == nil {
				return &parts.Refused{Status: 404, Code: "not_found", Text: "No such trip."}
			}
			out.TripID, out.ClaimID, out.Stage, out.Outcome = tr.ID, tr.Claim, tr.Stage, tr.Outcome
			if out.Books, err = tr.balances(); err != nil {
				return err
			}
			rows, err := t.Query(ctx, "SELECT seq, at, who, what, detail FROM steps WHERE agency_id=$1 AND trip_id=$2 ORDER BY seq", agency, tr.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var s Step
				if err := rows.Scan(&s.Seq, &s.At, &s.Who, &s.What, &s.Detail); err != nil {
					return err
				}
				out.Steps = append(out.Steps, s)
			}
			return rows.Err()
		})
	}))
	return m
}

// Serve listens until ctx ends.
func Serve(ctx context.Context, addr string, h http.Handler) error {
	s := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.Shutdown(c) //nolint:errcheck // the program is ending
	}()
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
