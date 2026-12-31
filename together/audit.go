package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/prove"
)

// tell writes down what the payers, the bank and the post saw.
func (r *Run) tell() error {
	arrived := 0
	r.Front.mu.Lock()
	for range r.Front.arrived {
		arrived++
	}
	letters := len(r.Front.letters)
	r.Front.mu.Unlock()
	died := map[string]int64{}
	for n, p := range r.Parts {
		died[n] = p.Died.Load()
	}
	v := map[string]any{"made_up_days": r.SimDays, "real_minutes": r.Took.Minutes(), "seed": r.Seed, "died": died, "payers": r.Payers, "front": r.Front, "bank": &r.Bank, "mailroom": r.Papers, "clients": r.Office, "desk": r.Desk, "approvals": r.Schedule, "on_paper": r.Paper, "letters_written": letters, "letters_arrived": arrived}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return os.WriteFile(filepath.Join(r.Dir, "together.json"), raw, 0o600)
}

func (r *Run) audit(ctx context.Context) error {
	errands, err := r.roundsAgree(ctx)
	if err != nil {
		return err
	}
	debts, err := r.collectionsAgree(ctx)
	if err != nil {
		return err
	}
	approvals, err := r.approvalsAgree(ctx)
	if err != nil {
		return err
	}
	for _, n := range []string{"paperpay", "approvals", "rounds", "collections", "app"} { // the books are copied below, and that wants everybody out
		r.Parts[n].halt()
	}
	if r.Papers.bin != "" { // app's list of trips went to the real mailroom; its own check looks beside the world
		raw, err := os.ReadFile(r.Papers.book())
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(r.Dir, "world", "trips.json"), raw, 0o600); err != nil {
			return err
		}
	}
	rep, err := prove.Audit(ctx, r.DSN["app"], r.Dir)
	if err != nil {
		return err
	}
	rep.Print(os.Stdout)
	bad := rep.Failed()
	fmt.Println("\nBetween the parts")
	line := func(name string, wrong []string, good string) {
		if len(wrong) > 0 {
			bad = append(bad, name)
			fmt.Printf("  FAIL %s: %d wrong\n", name, len(wrong))
			for _, w := range wrong[:min(8, len(wrong))] {
				fmt.Println("         " + w)
			}
			return
		}
		fmt.Printf("  ok   %s: %s\n", name, good)
	}
	wrong, n, err := r.deposits(ctx)
	if err != nil {
		return err
	}
	line("Every deposit the bank booked is in the gateway and in app, to the cent", wrong, fmt.Sprintf("%d payment numbers", n))
	if wrong, n, err = r.Office.compare(ctx, r.LastMonth); err != nil {
		return err
	}
	line("What the agencies' monthly statements say is what the books say, to the cent", wrong, fmt.Sprintf("%d statements to %s", n, r.LastMonth))
	list, err := r.readers(ctx)
	if err != nil {
		return err
	}
	for _, x := range append(list, errands, debts, approvals, r.paperAgrees()) {
		line(x.name, x.wrong, x.good)
	}
	insured := []string{}
	for _, t := range r.World.Trips {
		if len(t.Covers) > 0 && !t.Covers[0].Ended && len(t.Taken) == 0 && t.PatientPaid+t.Agreed > 0 {
			insured = append(insured, fmt.Sprintf("%s paid %s, and nobody ever sent their insurance a claim", t.TripID, money(t.PatientPaid+t.Agreed)))
		}
	}
	line("No insured patient was billed before their insurance", insured, fmt.Sprintf("%d trips", len(r.World.Trips)))
	lost := []string{}
	for id, l := range r.Front.letters {
		if !r.Front.arrived[id] {
			lost = append(lost, fmt.Sprintf("%s letter %s for %s", l.Kind, id, l.ClaimNumber))
		}
	}
	sort.Strings(lost)
	line("Every letter app wrote reached its reader, once", lost, fmt.Sprintf("%d letters", len(r.Front.letters)))
	line("The mailroom tied no scanned paper to a wrong trip", r.Papers.Wrong, fmt.Sprintf("%d papers", len(r.Papers.drawn)))
	line("The payers understood every question about coverage", r.Payers.Broken, fmt.Sprintf("%d questions", r.Payers.Asked))
	if len(bad) > 0 {
		return errors.New(fmt.Sprint(len(bad), " checks failed"))
	}
	return nil
}

// deposits compares three books by payment number: the bank's, gateway's and app's.
func (r *Run) deposits(ctx context.Context) (wrong []string, n int, err error) {
	bank := map[string]int64{}
	last := map[string]int64{} // the world lists a deposit again when it changes
	trace := map[string]string{}
	for _, d := range r.World.Deposits {
		last[d.DepositID], trace[d.DepositID] = d.AmountCents, d.AgencyID+" "+d.Trace
	}
	for id, c := range last {
		bank[trace[id]] += c
	}
	sums := func(dsn, sql string) (map[string]int64, error) {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return nil, err
		}
		defer c.Close(ctx)
		out := map[string]int64{}
		for _, a := range r.World.Set.Agencies {
			tx, err := c.Begin(ctx)
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id',$1,true)", a.AgencyID); err != nil {
				return nil, err
			}
			rows, err := tx.Query(ctx, sql, a.AgencyID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var k string
				var v int64
				if err := rows.Scan(&k, &v); err != nil {
					return nil, err
				}
				out[a.AgencyID+" "+k] += v
			}
			if rows.Err() != nil {
				return nil, rows.Err()
			}
			tx.Rollback(ctx) //nolint:errcheck // it only read
		}
		return out, nil
	}
	gate, err := sums(r.DSN["gateway"], "SELECT trace, amount_cents FROM (SELECT DISTINCT ON (deposit_id) trace, amount_cents FROM gateway.deposits WHERE agency_id=$1 ORDER BY deposit_id, seq DESC) x")
	if err != nil {
		return nil, 0, err
	}
	app, err := sums(r.DSN["app"], "SELECT trace, amount_cents FROM app.deposits WHERE agency_id=$1")
	if err != nil {
		return nil, 0, err
	}
	all := map[string]bool{}
	for _, m := range []map[string]int64{bank, gate, app} {
		for k := range m {
			all[k] = true
		}
	}
	for k := range all {
		if bank[k] != gate[k] || gate[k] != app[k] {
			wrong = append(wrong, fmt.Sprintf("%s: the bank %d, gateway %d, app %d cents", k, bank[k], gate[k], app[k]))
		}
	}
	sort.Strings(wrong)
	return wrong, len(all), nil
}
