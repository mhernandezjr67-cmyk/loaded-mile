package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/prove"
	"loadedmile/claims/engine"
	"loadedmile/series/desk"
)

// The parts that answer one question each (enroll, coding, series, owed), and
// rounds, which asks them. They run beside the season and are killed like the
// others. One agency was shut out of Medicare for six days, so there is something
// to find.

const outFrom, outTo = "2026-03-10", "2026-03-15"

func (r *Run) startErrands(ctx context.Context, host string, port int) error {
	bins := map[string]string{}
	for _, x := range [][3]string{{"enroll", "enroll", "./cmd/enroll"}, {"coding", "coding", "./cmd/coding"}, {"owed", "owed", "./cmd/owed"}, {"rounds", "rounds", "."}} {
		b, err := r.build(ctx, x[0], x[1], x[2])
		if err != nil {
			return err
		}
		bins[x[0]] = b
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	at := map[string]string{}
	for i, n := range []string{"enroll", "coding", "owed", "series", "rounds"} {
		at[n] = fmt.Sprintf("%s:%d", host, port+i)
	}
	r.Rounds = "http://" + at["rounds"]
	data := func(n string) string { return filepath.Join(r.Dir, n) }
	r.start("enroll", []string{"LM_TEST=1"}, bins["enroll"], "serve", "-addr", at["enroll"], "-data", data("enroll"))
	r.start("coding", nil, bins["coding"], "serve", "-addr", at["coding"])
	r.start("owed", nil, bins["owed"], "serve", "-addr", at["owed"])
	r.start("series", nil, self, "part-series", "-addr", at["series"], "-data", data("series"), "-clock", r.Clock)
	conf := map[string]any{"test": true, "app_setup": filepath.Join(r.Dir, "setup.json"), "look_back_days": 900,
		"enroll": map[string]any{"url": "http://" + at["enroll"], "every": "20s"}, "coding": map[string]any{"url": "http://" + at["coding"], "every": "20s"},
		"series": map[string]any{"url": "http://" + at["series"], "every": "20s", "dispatch_url": r.World.At.Dispatch, "dispatch_user": "billing"},
		"owed":   map[string]any{"url": "http://" + at["owed"], "every": "20s", "plans": map[string]any{"UNI": map[string]string{"plan_kind": "texas_ppo", "network": "out"}}}}
	if err := write(filepath.Join(r.Dir, "rounds.json"), conf); err != nil {
		return err
	}
	for _, a := range r.World.Set.Agencies {
		payers := []map[string]any{}
		for _, p := range a.Payers {
			kind := string(p.Kind)
			if !slices.Contains([]string{engine.Medicare, engine.MedicareAdvantage, engine.TexasMedicaid}, p.Kind) {
				kind = "commercial"
			}
			x := map[string]any{"payer_id": p.PayerID, "name": p.Name, "kind": kind, "enrollment": "required", "filed_date": "2024-01-02", "approved_date": "2024-02-01", "bill_from_date": "2024-01-02", "direct_deposit": "on", "electronic_payment_files": "on"}
			if p.Kind == engine.TexasMedicaid {
				x["number_issued_date"] = "2024-02-01"
			}
			if p.Kind == engine.Medicare && a.AgencyID == r.World.Set.Agencies[0].AgencyID {
				x["gaps"] = []map[string]string{{"kind": "deactivated", "from": outFrom, "to": outTo}}
			}
			payers = append(payers, x)
		}
		rec := map[string]any{"agency_id": a.AgencyID, "version": 0, "time_zone": a.Timezone, "saved_by": "D. Clerk", "why": "The start", "payers": payers, "changes": []any{},
			"licenses": []map[string]string{{"license_id": "EMS-1", "kind": "ems_provider", "state": "TX", "from": "2025-06-01", "to": "2028-05-31"}}}
		if err := again(ctx, func() error { return request("PUT", "http://"+at["enroll"]+"/v1/records/"+a.AgencyID, rec, nil) }); err != nil {
			return fmt.Errorf("enroll: %w", err)
		}
	}
	r.start("rounds", []string{"APP_DATABASE_URL=" + r.DSN["app"], "LM_TEST=1", "ROUNDS_CLOCK_FILE=" + r.Clock}, bins["rounds"], "serve", "-addr", at["rounds"], "-data", data("rounds"), "-config", filepath.Join(r.Dir, "rounds.json"))
	return r.healthy(ctx, "rounds", r.Rounds+"/healthz")
}

func partSeries(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("part-series", flag.ContinueOnError)
	addr, data, clock := fs.String("addr", "", ""), fs.String("data", "", ""), fs.String("clock", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	s, err := desk.Open(*data, (&prove.FileClock{Path: *clock}).Now)
	if err != nil {
		return err
	}
	return listen(ctx, *addr, desk.Handler(s))
}

type found struct {
	Errand string   `json:"errand"`
	Agency string   `json:"agency_id"`
	Code   string   `json:"code"`
	Trips  []string `json:"trip_ids"`
	Cents  int64    `json:"amount_cents"`
	Say    string   `json:"say"`
}

type visit struct {
	Errand string `json:"errand"`
	Good   string `json:"last_good"`
	Why    string `json:"why"`
	Told   string `json:"told"`
}

// roundsAgree waits until every errand has gone round once more after the season,
// and holds what rounds says about Medicare against the books themselves.
func (r *Run) roundsAgree(ctx context.Context) (reader, error) {
	out := reader{name: "Rounds asked every part, and names exactly the trips Medicare will not pay"}
	var got struct {
		Findings []found `json:"findings"`
		Errands  []visit `json:"errands"`
	}
	from := r.time().UTC().Format(time.RFC3339)
	err := again(ctx, func() error {
		if err := get(r.Rounds+"/v1/findings?all=true", &got); err != nil {
			return err
		}
		if len(got.Errands) != 4 {
			return fmt.Errorf("only %d errands went", len(got.Errands))
		}
		for _, v := range got.Errands {
			if v.Why != "" || v.Good < from {
				return fmt.Errorf("the errand %s has not worked since %s: %s", v.Errand, v.Good, v.Why)
			}
		}
		return nil
	})
	if err != nil {
		out.wrong = append(out.wrong, err.Error())
		return out, nil
	}
	// The season is long over, so the last round found no planned ride. Series
	// keeps what it was handed while there were some.
	kept, err := os.ReadFile(filepath.Join(r.Dir, "series", "entries.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		return out, err
	}
	handed := strings.Count(string(kept), "\n")
	if handed == 0 {
		out.wrong = append(out.wrong, "no planned ride ever reached series")
	}
	a := r.World.Set.Agencies[0].AgencyID
	c, err := pgx.Connect(ctx, r.DSN["app"])
	if err != nil {
		return out, err
	}
	defer c.Close(ctx)
	want := []string{}
	err = pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", a); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT trip_id FROM app.trips t WHERE agency_id=$1 AND service_date BETWEEN $2::date AND $3::date AND record->'order' ? 'MCR' AND outcome NOT IN ('nobody_transported','cancelled')
			AND (stage <> 'closed' OR (SELECT coalesce(sum(paid_cents),0) FROM app.postings p WHERE p.agency_id=t.agency_id AND p.trip_id=t.trip_id AND p.payer_id='MCR') > 0) ORDER BY trip_id`, a, outFrom, outTo)
		if err != nil {
			return err
		}
		want, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return out, err
	}
	said := []string{}
	for _, f := range got.Findings {
		if f.Errand == "enroll" && f.Code == "MCR/deactivated" {
			if f.Agency != a {
				out.wrong = append(out.wrong, f.Agency+" was never shut out")
			}
			said = append(said, f.Trips...)
		}
	}
	slices.Sort(said)
	slices.Sort(want)
	if !slices.Equal(said, want) {
		out.wrong = append(out.wrong, fmt.Sprintf("it names %s; the books say %s", strings.Join(said, " "), strings.Join(want, " ")))
	}
	raw, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		return out, err
	}
	out.good = fmt.Sprintf("%d trips, %d things found in all, %d entries about planned rides", len(want), len(got.Findings), handed)
	return out, os.WriteFile(filepath.Join(r.Dir, "found.json"), raw, 0o600)
}

func request(method, at string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, at, strings.NewReader(string(raw)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("%d: %s", resp.StatusCode, b)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
