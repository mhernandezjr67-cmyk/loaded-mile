// Command pull fills the trips of a supplement report from the joined program's own
// books (the app and patients folders). It only reads. What those books cannot know,
// such as payroll, property and the direct care share, comes from a file the agency keeps.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/supplement"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("pull", flag.ContinueOnError)
	agency, year := f.String("agency", "", "agency ID"), f.Int("year", time.Now().Year(), "federal fiscal year, the one that ends on September 30")
	setup, keep, out := f.String("setup", "data/setup.json", "the app's setup file"), f.String("agency-file", "agency.json", "what the books cannot know: eligibility, policies, staff, property, costs"), f.String("out", "book.json", "where the report's input goes")
	if err := f.Parse(args); err != nil {
		return err
	}
	b, err := readAgency(*keep)
	if err != nil {
		return err
	}
	set, err := readSetup(*setup, *agency)
	if err != nil {
		return err
	}
	src, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL")) // the app's database
	if err != nil {
		return err
	}
	defer src.Close(ctx)
	notes, err := Fill(ctx, src, b, set, *year)
	if err != nil {
		return err
	}
	if err := b.Check(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	for _, n := range notes {
		fmt.Println(n)
	}
	return nil
}

func readAgency(path string) (*supplement.Book, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b := &supplement.Book{}
	if err := json.Unmarshal(raw, b); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(b.Trips) > 0 {
		return nil, fmt.Errorf("%s holds trips. Those come from the books, so leave them out", path)
	}
	return b, nil
}

// Setup is the part of the app's setup file we need for one agency.
type Setup struct {
	AgencyID, Name, Timezone string
	Kinds                    map[string]string // payer ID to kind
}

func readSetup(path, agency string) (*Setup, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s struct {
		MadeUp   bool `json:"made_up"`
		Agencies []struct {
			AgencyID string `json:"agency_id"`
			Timezone string `json:"timezone"`
			Billing  struct {
				Name string `json:"name"`
			} `json:"billing"`
			Payers []struct {
				PayerID string `json:"payer_id"`
				Kind    string `json:"kind"`
			} `json:"payers"`
		} `json:"agencies"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, a := range s.Agencies {
		if a.AgencyID == agency {
			x := &Setup{agency, a.Billing.Name, a.Timezone, map[string]string{}}
			for _, p := range a.Payers {
				x.Kinds[p.PayerID] = p.Kind
			}
			return x, nil
		}
	}
	return nil, fmt.Errorf("the setup file has no agency %q", agency)
}

// The report's groups for the app's kinds of payer. The books do not say whether a Texas
// Medicaid patient is in a managed care plan, so all of Medicaid lands in one line.
var groups = map[string]string{"medicare": supplement.Medicare, "medicare_advantage": supplement.Medicare, "texas_medicaid": supplement.MedicaidFFS, "other_medicaid": supplement.OtherClaims,
	"commercial": supplement.OtherPayer, "medicare_supplement": supplement.OtherPayer, "auto_no_fault": supplement.OtherPayer, "liability": supplement.OtherPayer, "workers_comp": supplement.OtherPayer, "va": supplement.OtherPayer, "tricare": supplement.OtherPayer}

// Money that touches a trip, by the app's word for it. A word not listed here stops the
// pull: money nobody understands must not go missing from a sworn report.
const (
	insurer = "insurer"
	patient = "patient"
	none    = ""
)

var events = map[string]string{"payer_payment": insurer, "refund_to_payer": insurer, "refund_after_review": insurer, "patient_payment": patient, "patient_refund": patient,
	"charge": none, "terms": none, "deposit": none, "payer_adjustment": none, "write_off_patient": none, "write_off_by_person": none, "collections": none, "collections_changed": none, "collections_recalled": none, "closed": none, "found": none}

// Fill adds the trips of one fiscal year. It returns what a person should know about them.
func Fill(ctx context.Context, src *pgx.Conn, b *supplement.Book, set *Setup, year int) ([]string, error) {
	zone, err := time.LoadLocation(set.Timezone)
	if err != nil || set.Timezone == "" {
		return nil, fmt.Errorf("agency %s has no usable timezone in the setup file: %q", set.AgencyID, set.Timezone)
	}
	from, to := fmt.Sprintf("%d-10-01", year-1), fmt.Sprintf("%d-09-30", year)
	if e := b.Agency.EligibleFrom; e > from && e <= to {
		from = e // a new agency reports from its first day
	}
	b.Agency.AgencyID, b.Agency.Name, b.Period = set.AgencyID, set.Name, supplement.Period{From: from, To: to}
	tx, err := src.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}) // one moment for everything
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nothing was written
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", set.AgencyID); err != nil {
		return nil, err
	}

	// Free care: a write-off that a named person approved after the patient applied for help.
	free, twice := map[string]*supplement.Charity{}, map[string]int{}
	rows, err := tx.Query(ctx, `SELECT l.trip_id, -l.amount_cents, l.created_at, a.decided_at, coalesce(a.decided_by,''), a.request_id
		FROM patients.ledger l JOIN patients.approvals a ON a.agency_id=l.agency_id AND a.approval_id=l.approval_id
		JOIN patients.requests r ON r.request_id=a.request_id AND r.agency_id=a.agency_id
		WHERE l.agency_id=$1 AND l.kind='write_off' AND a.status='approved' AND r.kind='help' ORDER BY l.entry_id`, set.AgencyID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var trip, who, request string
		var cents int64
		var off, decided time.Time
		if err := rows.Scan(&trip, &cents, &off, &decided, &who, &request); err != nil {
			return nil, err
		}
		day := off.In(zone).Format(time.DateOnly)
		if c := free[trip]; c != nil {
			// Two write-offs on one trip. In the same year they add up. Across years a person decides.
			if inside(c.WrittenOffOn, from, to) == inside(day, from, to) {
				c.Cents += cents
				c.WrittenOffOn, c.ApprovedOn, c.Document = day, decided.In(zone).Format(time.DateOnly), c.Document+", "+request
			} else {
				twice[trip]++
			}
			continue
		}
		if who != "" {
			who = "staff " + who
		}
		free[trip] = &supplement.Charity{ApprovedOn: decided.In(zone).Format(time.DateOnly), ApprovedBy: who, Cents: cents, WrittenOffOn: day, Document: "application " + request}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	paid, bad, badOn := map[string][]supplement.Payment{}, map[string]int64{}, map[string]string{}
	rows, err = tx.Query(ctx, `SELECT x.trip_id, x.kind, x.date::text,
		coalesce(sum(e.cents) FILTER (WHERE e.account IN ('bank','payer_cash_due','card_payments')),0)::bigint, coalesce(sum(e.cents) FILTER (WHERE e.account='collections'),0)::bigint
		FROM app.txns x JOIN app.entries e USING (agency_id, txn_id) WHERE x.agency_id=$1 AND x.trip_id<>'' GROUP BY x.txn_id, x.trip_id, x.kind, x.date ORDER BY x.txn_id`, set.AgencyID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var trip, kind, day string
		var cash, owed int64
		if err := rows.Scan(&trip, &kind, &day, &cash, &owed); err != nil {
			return nil, err
		}
		who, known := events[kind]
		if !known {
			return nil, fmt.Errorf("the books hold a kind of money this program does not know: %q. Add it to events in main.go first", kind)
		}
		if who == none && cash != 0 && kind != "payer_adjustment" {
			return nil, fmt.Errorf("%s moved %d cents of cash on trip %s, which it should not", kind, cash, trip)
		}
		if who != none && cash != 0 {
			paid[trip] = append(paid[trip], supplement.Payment{PaidOn: day, Cents: cash, From: who})
		}
		if owed != 0 {
			bad[trip] += owed
			badOn[trip] = day
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	b.Trips = nil
	var open, odd, elsewhere int
	unknown := map[string]int{}
	rows, err = tx.Query(ctx, `SELECT t.trip_id, coalesce(t.service_date::text,''), t.person, t.stage, t.outcome, coalesce(t.record->'lines','null'), coalesce(t.record->'order','null'), coalesce(t.record->'coverage','null'),
		coalesce((t.record->>'self_pay')::boolean,false), coalesce((SELECT -sum(e.cents) FROM app.entries e WHERE e.agency_id=t.agency_id AND e.trip_id=t.trip_id AND e.account='charges'),0)::bigint
		FROM app.trips t WHERE t.agency_id=$1 ORDER BY t.trip_id`, set.AgencyID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var t supplement.Trip
		var stage, outcome string
		var lines, order, cover []byte
		var self bool
		var charged int64
		if err := rows.Scan(&t.TripID, &t.ServiceDate, &t.PatientRef, &stage, &outcome, &lines, &order, &cover, &self, &charged); err != nil {
			return nil, err
		}
		c := free[t.TripID]
		if c != nil && !inside(c.WrittenOffOn, from, to) {
			c = nil // another year's report
		}
		if !inside(t.ServiceDate, from, to) && c == nil {
			continue
		}
		var ls []struct {
			Code  string `json:"code"`
			Cents int64  `json:"charge_cents"`
		}
		var ids []string
		var found *struct {
			CheckedOn string            `json:"checked_on"`
			Covers    []json.RawMessage `json:"covers"`
		}
		if err := errors.Join(json.Unmarshal(lines, &ls), json.Unmarshal(order, &ids), json.Unmarshal(cover, &found)); err != nil {
			return nil, fmt.Errorf("trip %s: %w", t.TripID, err)
		}
		sum := int64(0)
		for _, l := range ls {
			sum += l.Cents
			t.Lines = append(t.Lines, supplement.Line{Code: l.Code, Description: words(l.Code), ChargeCents: l.Cents})
		}
		if charged == 0 { // not billed: nobody was carried, it was cancelled, or it is still being worked
			if stage != "closed" {
				open++
			}
			continue
		}
		if sum != charged { // the books are what counts
			odd++
			t.Lines = []supplement.Line{{Code: "", Description: "Total charge in the books", ChargeCents: charged}}
		}
		t.RunNumber = t.TripID
		switch {
		case self:
			t.Payer = supplement.SelfPay
		case len(ids) > 0:
			t.PrimaryPlan = ids[0]
			if len(ids) > 1 {
				t.SecondPlan = ids[1]
			}
			if t.Payer = groups[set.Kinds[ids[0]]]; t.Payer == "" {
				t.Payer = supplement.OtherClaims
				unknown[ids[0]]++
			}
		default:
			t.Payer = supplement.OtherClaims
			unknown["no payer"]++
		}
		if found != nil && found.CheckedOn != "" {
			t.Coverage = &supplement.Coverage{CheckedOn: found.CheckedOn, Result: "none"}
			if len(found.Covers) > 0 {
				t.Coverage.Result = "active"
			}
		}
		t.Payments = paid[t.TripID]
		if v := bad[t.TripID]; v > 0 {
			t.BadDebtCents, t.BadDebtOn = v, badOn[t.TripID]
		}
		if c != nil {
			for _, p := range b.Policies { // the policy in force that day. The books do not name one
				if t.ServiceDate >= p.From && (p.To == "" || t.ServiceDate <= p.To) {
					c.PolicyID = p.PolicyID
				}
			}
			t.Charity = c
			if t.Payer != supplement.SelfPay {
				elsewhere++
			}
		}
		b.Trips = append(b.Trips, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	notes := []string{fmt.Sprintf("%d trips of %s from %s to %s.", len(b.Trips), set.AgencyID, from, to)}
	say := func(n int, f string) {
		if n > 0 {
			notes = append(notes, fmt.Sprintf(f, n))
		}
	}
	say(open, "%d trips of the year have no charge yet. Wait for them, or the ratio comes out too high.")
	say(odd, "%d trips have a charge in the books that differs from their lines. The books were used.")
	say(elsewhere, "%d insured patients got financial help. That is not uninsured free care, and the report leaves it out.")
	say(len(twice), "%d trips were written off in parts across two years. Check those by hand.")
	var ps []string
	for p, n := range unknown {
		ps = append(ps, fmt.Sprintf("%s (%d)", p, n))
	}
	if sort.Strings(ps); len(ps) > 0 {
		notes = append(notes, "Payers that fit none of the report's groups were put under all other trips: "+strings.Join(ps, ", ")+".")
	}
	for _, k := range set.Kinds {
		if k == "texas_medicaid" {
			notes = append(notes, "The books do not tell Medicaid managed care from fee for service. All of it is under fee for service. The total is right either way.")
			break
		}
	}
	return notes, nil
}

func inside(d, from, to string) bool { return d >= from && d <= to }

func words(code string) string {
	switch code {
	case "A0425":
		return "Ground mileage"
	case "A0426", "A0427", "A0428", "A0429", "A0433", "A0434":
		return "Ambulance base rate"
	}
	return "Ambulance charge"
}
