package prove

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/world"
	compliance "loadedmile/compliance/engine"
)

// The audit reads the program's tables with plain SQL and uses none of the
// program's own code. It holds them against what the payers, the bank and the
// patients wrote down for themselves.

// Check is one question the audit asked.
type Check struct {
	Name   string   `json:"check"`
	Pass   bool     `json:"pass"`
	Detail string   `json:"detail"`
	Bad    []string `json:"examples,omitempty"`
}

// Report is the outcome of one audit.
type Report struct {
	Run       map[string]any            `json:"run,omitempty"`
	Trips     int                       `json:"trips"`
	Outcomes  map[string]int            `json:"trips_by_outcome"`
	Money     map[string]int64          `json:"money_cents"`
	Ways      map[string]int            `json:"what_the_world_threw_at_it"`
	Questions map[string]int            `json:"questions_people_answered"`
	People    map[string]any            `json:"people"`
	Checks    []Check                   `json:"checks"`
	Agency    map[string]map[string]any `json:"by_agency"`
}

func (r *Report) check(name string, bad []string, detail string, a ...any) {
	n := len(bad)
	c := Check{Name: name, Pass: n == 0, Detail: fmt.Sprintf(detail, a...), Bad: bad[:min(n, 8)]}
	if n > 0 {
		c.Detail = fmt.Sprintf("%d wrong. %s", n, c.Detail)
	}
	r.Checks = append(r.Checks, c)
}

// Failed names the checks that did not pass.
func (r *Report) Failed() (out []string) {
	for _, c := range r.Checks {
		if !c.Pass {
			out = append(out, c.Name)
		}
	}
	return
}

func dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

func sorted[V any](m map[string]V) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Print writes the report for a person.
func (r *Report) Print(w io.Writer) {
	for _, k := range sorted(r.Run) {
		fmt.Fprintf(w, "%-40s %v\n", strings.ReplaceAll(k, "_", " "), r.Run[k])
	}
	fmt.Fprintf(w, "\nTrips: %d\n", r.Trips)
	for _, k := range sorted(r.Outcomes) {
		fmt.Fprintf(w, "  %-38s %d\n", strings.ReplaceAll(k, "_", " "), r.Outcomes[k])
	}
	fmt.Fprintln(w, "\nMoney")
	for _, k := range sorted(r.Money) {
		fmt.Fprintf(w, "  %-38s %18s\n", strings.ReplaceAll(k, "_", " "), dollars(r.Money[k]))
	}
	fmt.Fprintln(w, "\nQuestions people answered")
	for _, k := range sorted(r.Questions) {
		fmt.Fprintf(w, "  %-60s %d\n", k, r.Questions[k])
	}
	for _, k := range sorted(r.People) {
		fmt.Fprintf(w, "  %-60s %v\n", strings.ReplaceAll(k, "_", " "), r.People[k])
	}
	fmt.Fprintln(w, "\nChecks")
	for _, c := range r.Checks {
		mark := "ok  "
		if !c.Pass {
			mark = "FAIL"
		}
		fmt.Fprintf(w, "  %s %s: %s\n", mark, c.Name, c.Detail)
		for _, b := range c.Bad {
			fmt.Fprintf(w, "         %s\n", b)
		}
	}
}

// Audit compares the program's books with the outside world's.
func Audit(ctx context.Context, dsn, dir string) (*Report, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "world.json"))
	if err != nil {
		return nil, err
	}
	var w world.World
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, err
	}
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer c.Close(ctx) //nolint:errcheck // it only read
	r := &Report{Outcomes: map[string]int{}, Money: map[string]int64{}, Ways: map[string]int{}, Questions: w.Handled, People: map[string]any{}, Agency: map[string]map[string]any{}, Trips: len(w.Trips)}
	a := &auditor{log: filepath.Join(dir, "data", "compliance"), c: c, r: r, w: &w, truth: map[string]*world.Truth{}}
	for _, t := range w.Trips {
		a.truth[t.Agency+"/"+t.TripID] = t
		for _, x := range []string{"payer: " + t.Payer, "patient: " + t.Patient, "second payer: " + t.Second, "paper: " + t.Paper, "deposit: " + t.DepositTrouble} {
			if !strings.HasSuffix(x, ": ") {
				r.Ways[x]++
			}
		}
	}
	if w.LostFiles > 0 {
		r.Ways["clearinghouse: lost a claim file"] = w.LostFiles
	}
	if w.Paper > 0 {
		r.Ways["payer: took a claim only on paper"] = w.Paper
	}
	if w.WholeDays > 0 {
		r.Ways["Texas Medicaid: claims that carried more than one ride of a day"] = w.WholeDays
	}
	if w.Stacks > 0 {
		r.Ways["payer: sent notices and checks by mail, and the checks went to the bank in stacks"] = w.Stacks
	}
	if w.Asked > 0 {
		r.Ways["payer: said where a claim stands, when the program asked"] = w.Asked
	}
	if w.KeptBack > 0 {
		r.Ways["payer: kept money back from a check for other claims, or gave it back"] = w.KeptBack
	}
	for _, f := range []func(context.Context) error{a.trips, a.money, a.claims, a.compliance, a.parts, a.people, a.apart} {
		if err := f(ctx); err != nil {
			return nil, err
		}
	}
	return r, nil
}

type auditor struct {
	log   string // the compliance part's folder
	c     *pgx.Conn
	r     *Report
	w     *world.World
	truth map[string]*world.Truth
	books map[string]map[string]int64 // agency/trip, account
}

// each reads rows for one agency at a time, because the database shows no more
// than that to anyone, the owner included.
func (a *auditor) each(ctx context.Context, sql string, f func(agency string, scan func(...any) error) error) error {
	for _, g := range a.w.Set.Agencies {
		if err := pgx.BeginFunc(ctx, a.c, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id',$1,true)", g.AgencyID); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, sql)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				if err := f(g.AgencyID, rows.Scan); err != nil {
					return err
				}
			}
			return rows.Err()
		}); err != nil {
			return fmt.Errorf("%s: %w", strings.Fields(sql)[0]+" "+sql[:min(len(sql), 80)], err)
		}
	}
	return nil
}

func (a *auditor) trips(ctx context.Context) error {
	seen, bad, open, gaps, twice := map[string]bool{}, []string{}, []string{}, []string{}, []string{}
	steps := 0
	if err := a.each(ctx, `SELECT t.trip_id, t.stage, t.outcome, t.steps, count(s.seq), coalesce(max(s.seq),0), count(*) FILTER (WHERE s.what='closed') - count(*) FILTER (WHERE s.what='reopened')
		FROM app.trips t LEFT JOIN app.steps s USING (agency_id, trip_id) GROUP BY t.agency_id, t.trip_id`, func(g string, scan func(...any) error) error {
		var id, stage, outcome string
		var n, count, last, closed int
		if err := scan(&id, &stage, &outcome, &n, &count, &last, &closed); err != nil {
			return err
		}
		k := g + "/" + id
		seen[k] = true
		steps += count
		if a.truth[k] == nil {
			bad = append(bad, k+" never happened")
		}
		if stage != "closed" {
			open = append(open, k+" is at "+stage)
			return nil
		}
		a.r.Outcomes[outcome]++
		if n != count || last != count {
			gaps = append(gaps, fmt.Sprintf("%s has %d steps, the last is %d", k, count, last))
		}
		if closed != 1 {
			twice = append(twice, fmt.Sprintf("%s was closed %d times", k, closed))
		}
		return nil
	}); err != nil {
		return err
	}
	for k := range a.truth {
		if !seen[k] {
			bad = append(bad, k+" was lost")
		}
	}
	a.r.check("Every trip that happened is in the program, once", bad, "%d trips", len(seen))
	a.r.check("Every trip reached closed", open, "%d closed", len(seen)-len(open))
	var mail struct {
		Trips []struct {
			AgencyID string `json:"agency_id"`
			TripID   string `json:"trip_id"`
			MemberID string `json:"member_id"`
			Patient  struct {
				Name string `json:"name"`
			} `json:"patient"`
		} `json:"trips"`
	}
	off := []string{}
	if raw, err := os.ReadFile(filepath.Join(a.w.Dir, "trips.json")); err != nil {
		off = append(off, err.Error())
	} else if err := json.Unmarshal(raw, &mail); err != nil {
		off = append(off, err.Error())
	}
	listed := map[string]bool{}
	for _, x := range mail.Trips {
		if listed[x.TripID] || x.Patient.Name == "" {
			off = append(off, x.TripID+" is listed twice or without a name")
		}
		listed[x.TripID] = true
		if t := a.truth[x.AgencyID+"/"+x.TripID]; t != nil && len(t.Covers) > 0 && !slices.ContainsFunc(t.Covers, func(p world.Policy) bool { return x.MemberID == p.Number || x.MemberID == p.Old }) {
			off = append(off, fmt.Sprintf("%s is listed with member number %q", x.TripID, x.MemberID))
		}
	}
	for k, t := range a.truth {
		if !listed[t.TripID] {
			off = append(off, k+" is missing")
		}
	}
	a.r.check("The mailroom has a list of every trip, to tie papers to", off, "%d trips", len(mail.Trips))
	a.r.check("Every step is saved, numbered without a gap", gaps, "%d steps", steps)
	a.r.check("Every trip was closed exactly once", twice, "a trip reopened by a late payer answer closes again")
	return nil
}

func (a *auditor) money(ctx context.Context) error {
	a.books = map[string]map[string]int64{}
	total := map[string]map[string]int64{}
	if err := a.each(ctx, "SELECT trip_id, account, sum(cents)::bigint FROM app.entries GROUP BY 1,2", func(g string, scan func(...any) error) error {
		var trip, account string
		var cents int64
		if err := scan(&trip, &account, &cents); err != nil {
			return err
		}
		k := g + "/" + trip
		if a.books[k] == nil {
			a.books[k] = map[string]int64{}
		}
		a.books[k][account] += cents
		if total[g] == nil {
			total[g] = map[string]int64{}
		}
		total[g][account] += cents
		return nil
	}); err != nil {
		return err
	}
	back := map[string]int64{} // what went back onto patients' cards; the test card network is inside patient billing
	var backSum int64
	if err := a.each(ctx, "SELECT trip_id, sum(amount_cents)::bigint FROM patients.ledger WHERE agency_id=current_setting('app.agency_id') AND kind='refund' GROUP BY 1", func(g string, scan func(...any) error) error {
		var id string
		var cents int64
		if err := scan(&id, &cents); err != nil {
			return err
		}
		back[g+"/"+id] = cents
		backSum += cents
		return nil
	}); err != nil {
		return err
	}
	owed, zero, paid, cards, off := []string{}, []string{}, []string{}, []string{}, []string{}
	var paidSum, cardSum, refunds int64
	forgone, owing := []string{}, 0 // money nobody got, though nothing was wrong
	for k, t := range a.truth {
		b := a.books[k]
		if b["owed"] != 0 {
			owed = append(owed, fmt.Sprintf("%s still shows %s owed", k, dollars(b["owed"])))
		}
		var sum, payers int64
		for _, c := range b {
			sum += c
		}
		if sum != 0 {
			zero = append(zero, fmt.Sprintf("%s adds up to %d cents", k, sum))
		}
		for _, c := range t.PayerPaid {
			payers += c
		}
		if t.Owed() {
			if owing++; payers <= 0 {
				forgone = append(forgone, fmt.Sprintf("%s (%s)", k, t.Kind))
			} else if o := t.OwedSecond(); o != "" && t.PayerPaid[o] <= 0 {
				forgone = append(forgone, fmt.Sprintf("%s (%s) by its second payer", k, t.Kind))
			}
		}
		if got := b["payer_cash_due"]; got != payers {
			paid = append(paid, fmt.Sprintf("%s: payers paid %s, the books say %s", k, dollars(payers), dollars(got)))
		}
		if got := b["card_payments"]; got != t.PatientPaid-back[k] {
			cards = append(cards, fmt.Sprintf("%s: the patient paid %s and got back %s, the books say %s", k, dollars(t.PatientPaid), dollars(back[k]), dollars(got)))
		}
		if back[k] > t.PatientPaid {
			cards = append(cards, k+": the patient got back more than they paid")
		}
		if got := -b["bank"]; got != t.Refunded {
			cards = append(cards, fmt.Sprintf("%s: refunds of %s left, the payer got %s", k, dollars(got), dollars(t.Refunded)))
		}
		charge := -b["charges"]
		if rest := b["payer_cash_due"] + b["card_payments"] + b["bank"] + b["contractual"] + b["written_off"] + b["collections"]; rest != charge {
			off = append(off, fmt.Sprintf("%s: %s charged, %s accounted for", k, dollars(charge), dollars(rest)))
		}
		paidSum, cardSum, refunds = paidSum+payers, cardSum+t.PatientPaid, refunds+t.Refunded
	}
	a.r.check("Nothing is owed on any closed trip", owed, "every balance is zero")
	a.r.check("Every trip's entries add up to zero", append(zero, off...), "charge = payers + patients + contract + write-offs + collections, trip by trip")
	a.r.check("Payer money matches the payers' own records, trip by trip", paid, "%s paid", dollars(paidSum))
	a.r.check("Every trip a payer surely owed for was paid", forgone, "%d trips", owing)
	a.r.check("Patient money and refunds match, trip by trip", cards, "%s by card, %s of it put back, %s refunded to payers", dollars(cardSum), dollars(backSum), dollars(refunds))

	// The bank, by agency.
	bank, unmatched := []string{}, []string{}
	for _, g := range a.w.Set.Agencies {
		var checks, interest, deposits int64
		for _, c := range a.w.Checks {
			if c.Agency == g.AgencyID {
				checks, interest = checks+c.Cents, interest+c.Interest
			}
		}
		last := map[string]int64{} // the bank corrects a deposit by sending it again
		for _, d := range a.w.Deposits {
			if d.AgencyID == g.AgencyID {
				last[d.DepositID] = d.AmountCents
			}
		}
		for _, c := range last {
			deposits += c
		}
		var refund int64
		for _, t := range a.w.Trips {
			if t.Agency == g.AgencyID {
				refund += t.Refunded
			}
		}
		b := total[g.AgencyID]
		if checks != deposits || b["bank"] != deposits-refund {
			bank = append(bank, fmt.Sprintf("%s: payments %s, bank %s less refunds %s, books %s", g.AgencyID, dollars(checks), dollars(deposits), dollars(refund), dollars(b["bank"])))
		}
		if b["payer_cash_due"] != 0 || -b["payer_adjustments"] != interest {
			unmatched = append(unmatched, fmt.Sprintf("%s: %s waits for a deposit; interest %s, books %s", g.AgencyID, dollars(b["payer_cash_due"]), dollars(interest), dollars(-b["payer_adjustments"])))
		}
		m := map[string]any{}
		for _, k := range sorted(b) {
			m[k+"_cents"] = b[k]
			a.r.Money[k] += b[k]
		}
		a.r.Agency[g.AgencyID] = m
	}
	a.r.check("Every deposit at the bank is in the books, to the cent", bank, "%s in %d deposits", dollars(a.r.Money["bank"]+refunds), len(a.w.Deposits))
	a.r.check("No payer payment waits for a deposit, and interest is booked", unmatched, "%s interest", dollars(-a.r.Money["payer_adjustments"]))
	a.r.Money["charges"] = -a.r.Money["charges"]
	a.r.Money["payer_interest"] = -a.r.Money["payer_adjustments"]
	a.r.Money["paid_by_payers"], a.r.Money["refunded_to_payers"] = paidSum, refunds
	delete(a.r.Money, "payer_adjustments")
	return nil
}

func (a *auditor) claims(ctx context.Context) error {
	type filed struct {
		trip, status, freq string
		cents              int64
	}
	ours, bad := map[string]filed{}, []string{}
	files, files2 := 0, []string{}
	if err := a.each(ctx, "SELECT coalesce(nullif(joined,''), filing_id), trip_id, status, frequency, charge_cents FROM app.filings", func(g string, scan func(...any) error) error {
		var id string
		var f filed
		if err := scan(&id, &f.trip, &f.status, &f.freq, &f.cents); err != nil {
			return err
		}
		f.trip = g + "/" + f.trip
		ours[id+"|"+f.trip] = f // one number may stand for several rides of a day
		return nil
	}); err != nil {
		return err
	}
	taken := 0
	for k, t := range a.truth {
		for _, c := range t.Taken {
			taken++
			f, ok := ours[c.ClaimID+"|"+k]
			if !ok || f.trip != k || f.cents != c.Cents || f.freq != c.Frequency {
				bad = append(bad, fmt.Sprintf("%s: payer %s has claim %s for %s, we have %+v", k, c.OA, c.ClaimID, dollars(c.Cents), f))
			}
		}
	}
	a.r.check("Every claim a payer took is one we meant to send", bad, "%d claims taken", taken)
	a.r.check("No payer was billed twice and nobody got the wrong bill", a.w.Problems, "the payers, patients and mail carrier watched for it themselves")
	if err := a.each(ctx, "SELECT name, status FROM app.files WHERE note <> 'held by compliance'", func(_ string, scan func(...any) error) error {
		var n, s string
		if err := scan(&n, &s); err != nil {
			return err
		}
		if files++; s != "answered" && s != "sent" {
			files2 = append(files2, n+" is "+s)
		}
		return nil
	}); err != nil {
		return err
	}
	twice := []string{}
	for _, q := range []string{"SELECT body->>'answer_id' || ' ' || (body->>'line_id'), count(*) FROM app.postings GROUP BY 1 HAVING count(*) > 1", "SELECT once_key, count(*) FROM app.txns GROUP BY 1 HAVING count(*) > 1",
		"SELECT 'message ' || message_id, tries FROM app.outbox WHERE done_at IS NULL", "SELECT 'reply ' || name, 0 FROM app.inbox WHERE done_at IS NULL"} {
		if err := a.each(ctx, q, func(g string, scan func(...any) error) error {
			var k *string
			var n int
			if err := scan(&k, &n); err != nil {
				return err
			}
			if k != nil {
				twice = append(twice, fmt.Sprintf("%s %s (%d)", g, *k, n))
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var lost int
	if err := a.c.QueryRow(ctx, "SELECT count(*) FROM app.unsorted WHERE settled_at IS NULL").Scan(&lost); err != nil {
		return err
	}
	if lost > 0 {
		files2 = append(files2, fmt.Sprintf("%d files name no agency", lost))
	}
	a.r.check("Every claim file got through", files2, "%d files", files)
	a.r.check("Nothing was posted twice and nothing is left half done", twice, "postings, entries, messages and replies")
	return nil
}

// compliance reads that part's own log, which shows any line that was changed.
func (a *auditor) compliance(ctx context.Context) error {
	v, err := compliance.Verify(a.log, compliance.VerifyIn{})
	if err != nil {
		return err
	}
	bad, reads := []string{}, 0
	for _, p := range v.Problems {
		bad = append(bad, p.Where+": "+p.Why)
	}
	raw, err := os.Open(filepath.Join(a.log, "log.jsonl"))
	if err != nil {
		return err
	}
	defer raw.Close()
	checked, sent := map[string]bool{}, map[string]bool{}
	drawn := map[string]bool{}                                 // agency and month
	finished, pooled := map[string]string{}, map[string]bool{} // the month each claim was last decided, and the claims a sample was drawn from
	unread, flags, names := map[string]bool{}, map[string]bool{}, map[string]bool{}
	type overpaid struct {
		Trip   string `json:"trip_id"`
		Found  string `json:"found_by"`
		Status string `json:"status"`
		Cents  int64  `json:"amount_cents"`
		From   string `json:"identified_on"`
		Back   string `json:"returned_on"`
	}
	extra := map[string]overpaid{}
	var clock time.Time
	if err := a.c.QueryRow(ctx, "SELECT clock FROM app.idle").Scan(&clock); err != nil {
		return err
	}
	now := clock.Format("2006-01") // a month that is not over has no sample yet
	d := json.NewDecoder(raw)
	for d.More() {
		var e struct {
			Action string
			Agency string `json:"agency_id"`
			Claim  string `json:"claim_id"`
			Ref    string
			Data   json.RawMessage
		}
		if err := d.Decode(&e); err != nil {
			return err
		}
		switch e.Action {
		case "claim_checked":
			checked[e.Agency+"/"+e.Claim] = true
		case "claim_sent":
			sent[e.Agency+"/"+e.Claim] = true
		case "claim_finished":
			var v struct {
				On string `json:"on"`
			}
			if err := json.Unmarshal(e.Data, &v); err != nil || len(v.On) != 10 {
				return fmt.Errorf("claim_finished: %s %w", e.Data, err)
			}
			finished[e.Agency+"/"+e.Claim] = e.Agency + " " + v.On[:7]
		case "sample_drawn":
			var v struct {
				Month  string
				Claims []string
			}
			if err := json.Unmarshal(e.Data, &v); err != nil {
				return err
			}
			drawn[e.Agency+" "+v.Month] = true
			for c, m := range finished {
				if m == e.Agency+" "+v.Month || drawn[m] {
					pooled[c] = true // a claim is drawn from once, and one that came late joins the next month
				}
			}
			for _, c := range v.Claims {
				unread[e.Agency+"/"+c] = true
			}
			reads += len(v.Claims)
		case "sample_reviewed":
			delete(unread, e.Agency+"/"+e.Claim)
		case "pattern_flagged":
			flags[e.Ref] = true
		case "pattern_answered":
			delete(flags, e.Ref)
		case "staff_screened":
			var v struct{ Result string }
			if err := json.Unmarshal(e.Data, &v); err != nil {
				return err
			}
			if names[e.Agency+" "+e.Ref] = true; v.Result == "not_on_list" {
				delete(names, e.Agency+" "+e.Ref)
			}
		case "overpayment_saved":
			var v overpaid
			if err := json.Unmarshal(e.Data, &v); err != nil {
				return err
			}
			v.Trip = e.Agency + "/" + v.Trip
			extra[e.Ref] = v
		}
	}
	idle := []string{}
	for c, m := range finished {
		if !pooled[c] && !drawn[m] && !strings.HasSuffix(m, now) && !slices.Contains(idle, m+" was never sampled") {
			idle = append(idle, m+" was never sampled")
		}
	}
	for c := range unread {
		idle = append(idle, "claim "+c+" was sampled and nobody read it")
	}
	for f := range flags {
		idle = append(idle, "nobody explained "+f)
	}
	for s := range names {
		idle = append(idle, "nobody settled whether staff member "+s+" is on the exclusion list")
	}
	a.r.check("Compliance's monthly work was done", idle, "%d samples, %d finished claims read", len(drawn), reads)
	back, wrong, byReading := map[string]int64{}, []string{}, 0
	for id, o := range extra {
		if strings.HasPrefix(o.Found, "sample ") {
			byReading++
		}
		switch o.Status {
		case "returned":
			back[o.Trip] += o.Cents
			if from, err := time.Parse(time.DateOnly, o.From); err != nil || o.Back > from.AddDate(0, 0, 60).Format(time.DateOnly) {
				wrong = append(wrong, fmt.Sprintf("%s was known on %s and returned on %s", id, o.From, o.Back))
			}
		case "not_owed":
		default:
			wrong = append(wrong, id+" is still "+o.Status)
		}
	}
	for k, t := range a.truth {
		if back[k] != t.Refunded+t.Stopped {
			wrong = append(wrong, fmt.Sprintf("%s: compliance saw %s go back, the payers got %s", k, dollars(back[k]), dollars(t.Refunded)))
		}
	}
	a.r.check("Money paid by mistake went back within 60 days, and compliance's list matches the payers'", wrong, "%d overpayments, %d of them found by reading claims", len(extra), byReading)
	for k, t := range a.truth {
		for _, c := range t.Taken {
			if id := t.Agency + "/" + c.ClaimID; !checked[id] || !sent[id] {
				bad = append(bad, fmt.Sprintf("%s: claim %s went out without a pass", k, c.ClaimID))
			}
		}
	}
	clash := 0
	for k, t := range a.truth {
		if t.Clash > 0 {
			clash++
			if o := a.w.Trips[t.Clash-1]; len(t.Taken) > 0 && len(o.Taken) > 0 {
				bad = append(bad, k+" and "+o.TripID+" were both billed, and their charts have the same crew at the same time")
			}
		}
	}
	if clash > 0 {
		a.r.Ways["charts: same crew at the same time"] = clash
	}
	a.r.check("Compliance passed every claim before a payer got it, and its log is unbroken", bad, "%d log lines, %d claims passed", v.Entries, len(sent))
	return nil
}

// parts holds core's and patient billing's own records against ours.
func (a *auditor) parts(ctx context.Context) error {
	core, pat := []string{}, []string{}
	if err := a.each(ctx, "SELECT trip_id, status FROM core.trips WHERE agency_id=current_setting('app.agency_id') AND status <> 'finished'", func(g string, scan func(...any) error) error {
		var id, s string
		if err := scan(&id, &s); err != nil {
			return err
		}
		core = append(core, g+"/"+id+" is "+s)
		return nil
	}); err != nil {
		return err
	}
	a.r.check("Core has finished every trip it was given", core, "core keeps its own list")
	var n int
	if err := a.each(ctx, "SELECT trip_id, sum(amount_cents) FILTER (WHERE kind='payment')::bigint, sum(amount_cents) FILTER (WHERE kind='refund')::bigint FROM patients.ledger WHERE agency_id=current_setting('app.agency_id') GROUP BY 1", func(g string, scan func(...any) error) error {
		var id string
		var paid, back *int64
		if err := scan(&id, &paid, &back); err != nil {
			return err
		}
		var net int64
		if back != nil {
			net += *back // compare what was paid in; refunds are checked against the books
		}
		if paid != nil {
			net -= *paid
		}
		if back != nil {
			net -= *back
		}
		n++
		if t := a.truth[g+"/"+id]; t == nil || net != t.PatientPaid {
			pat = append(pat, fmt.Sprintf("%s/%s: patient billing has %s", g, id, dollars(net)))
		}
		return nil
	}); err != nil {
		return err
	}
	a.r.check("Patient billing's own ledger agrees with the cards", pat, "%d patient accounts", n)
	return nil
}

func (a *auditor) people(ctx context.Context) error {
	touched := map[string]bool{}
	for k, t := range a.truth {
		if len(t.Asked) > 0 {
			touched[k] = true
		}
	}
	all := 0
	for _, n := range a.w.Handled {
		all += n
	}
	a.r.People["questions answered in all"] = all
	a.r.People["trips closed with nobody asked anything (monthly checks aside)"] = fmt.Sprintf("%d of %d (%.1f%%)", len(a.truth)-len(touched), len(a.truth), 100*float64(len(a.truth)-len(touched))/float64(max(1, len(a.truth))))
	odd := []string{}
	for k, n := range a.w.Surprises {
		odd = append(odd, fmt.Sprintf("%s (%d)", k, n))
	}
	sort.Strings(odd)
	a.r.check("People were asked only things they could answer", odd, "%d answers", all)
	open := []string{}
	if err := a.each(ctx, "SELECT code, trip_id FROM app.asks WHERE closed_at IS NULL", func(g string, scan func(...any) error) error {
		var code, trip string
		if err := scan(&code, &trip); err != nil {
			return err
		}
		open = append(open, g+"/"+trip+" "+code)
		return nil
	}); err != nil {
		return err
	}
	a.r.check("No question is left open", open, "the work list is empty")
	return nil
}

// apart tries to read and write across agencies as the program's own login does.
func (a *auditor) apart(ctx context.Context) error {
	bad, tables := []string{}, []string{}
	rows, err := a.c.Query(ctx, "SELECT table_name::text FROM information_schema.columns WHERE table_schema='app' AND column_name='agency_id' ORDER BY 1")
	if err != nil {
		return err
	}
	if tables, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return err
	}
	tables = slices.DeleteFunc(tables, func(t string) bool { return t == "routes" }) // which agency a file belongs to; no patient facts
	first := a.w.Set.Agencies[0].AgencyID
	for _, t := range tables {
		for _, who := range []string{"", first} {
			if err := pgx.BeginFunc(ctx, a.c, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id',$1,true)", who); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "SET LOCAL ROLE join_app"); err != nil {
					return err
				}
				var n int
				if err := tx.QueryRow(ctx, "SELECT count(*) FROM app."+pgx.Identifier{t}.Sanitize()+" WHERE agency_id <> $1", who).Scan(&n); err != nil {
					return err
				}
				if n > 0 {
					bad = append(bad, fmt.Sprintf("signed in as %q, %d rows of others in %s", who, n, t))
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	err = pgx.BeginFunc(ctx, a.c, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id',$1,true)", first); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE join_app"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO app.cursors VALUES ($1,'audit','')", a.w.Set.Agencies[1].AgencyID)
		return err
	})
	if err == nil {
		bad = append(bad, "one agency could write a row for another")
	}
	a.r.check("The database keeps each agency's rows apart", bad, "%d tables tried as nobody and as %s, and one write across", len(tables), first)
	return nil
}
