package join

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/demo/payments"
	"loadedmile/demo/payments/edi835"
)

func noRows(err error) bool { return err == pgx.ErrNoRows }

// ---- the books ----

type entry struct {
	Account string
	Cents   int64
}

// book writes one balanced entry set. The key names the one event behind it, so
// a second try changes nothing. It reports whether anything was written.
func (t *Tx) book(key, trip, kind, date, memo string, list ...entry) (bool, error) {
	by := map[string]int64{}
	for _, e := range list {
		by[e.Account] += e.Cents
	}
	names := []string{}
	for n, c := range by {
		if c != 0 {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return false, nil
	}
	sort.Strings(names)
	var id int64
	ok, err := t.one("INSERT INTO txns (agency_id, once_key, trip_id, kind, date, memo) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (agency_id, once_key) DO NOTHING RETURNING txn_id",
		[]any{t.Agency.AgencyID, key, trip, kind, date, memo}, &id)
	if err != nil || !ok {
		return false, err
	}
	for _, n := range names {
		if err := t.exec("INSERT INTO entries (agency_id, txn_id, trip_id, account, cents) VALUES ($1,$2,$3,$4,$5)", t.Agency.AgencyID, id, trip, n, by[n]); err != nil {
			return false, err
		}
	}
	return true, nil
}

// balances gives every account of one trip.
func (tr *Trip) balances() (map[string]int64, error) {
	rows, err := tr.t.Query(tr.t.ctx, "SELECT account, sum(cents)::bigint FROM entries WHERE agency_id=$1 AND trip_id=$2 GROUP BY account", tr.t.Agency.AgencyID, tr.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var a string
		var c int64
		if err := rows.Scan(&a, &c); err != nil {
			return nil, err
		}
		out[a] = c
	}
	return out, rows.Err()
}

// charge books what the trip costs, once. A corrected claim with another price
// books only the difference.
func (tr *Trip) charge(c *engine.Claim) error {
	t := tr.t
	var was int64
	for _, l := range tr.Rec.Lines {
		was += l.ChargeCents
	}
	lines := []payments.ClaimLine{}
	for i, l := range c.Lines {
		// Claims counts miles in thousandths and payments in tenths.
		lines = append(lines, payments.ClaimLine{LineID: fmt.Sprint(i + 1), TripID: tr.ID, Code: l.HCPCS, Modifiers: l.Modifiers, UnitsTenths: int64(l.Units) / 100,
			UnitChargeCents: t.Agency.Billing.PricesCents[l.HCPCS], ChargeCents: l.ChargeCents})
	}
	key := "charge:" + tr.Claim
	if len(tr.Rec.Lines) > 0 {
		if was == c.TotalCents {
			return nil
		}
		key += fmt.Sprintf(":%d", len(tr.Rec.Order)+tr.steps)
	}
	tr.Rec.Lines = lines
	if _, err := t.book(key, tr.ID, "charge", t.Today, "", entry{"owed", c.TotalCents - was}, entry{"charges", was - c.TotalCents}); err != nil {
		return err
	}
	return tr.step("the program", "charged", map[string]any{"charge_cents": c.TotalCents, "code": c.Lines[0].HCPCS})
}

func (tr *Trip) charged() (n int64) {
	for _, l := range tr.Rec.Lines {
		n += l.ChargeCents
	}
	return
}

// ---- the payments part ----

var paymentKinds = map[string]string{engine.Medicare: "medicare", engine.MedicareAdvantage: "medicare_advantage", engine.MedicareSupp: "supplement", engine.TexasMedicaid: "medicaid",
	engine.OtherMedicaid: "medicaid", engine.Commercial: "commercial", engine.AutoNoFault: "auto", engine.Liability: "auto", engine.WorkersComp: "workers_comp"}

// payInput writes trips the way the payments part reads them. That part wants
// everything in one JSON and gives everything back; it works just as well on the
// few claims in hand, with their share of what it remembered.
func (t *Tx) payInput(trips []*Trip) (*payments.Input, error) {
	a := t.Agency
	in := &payments.Input{AsOf: t.Today, Agencies: []payments.Agency{{AgencyID: a.AgencyID, Name: a.Billing.Name, PayeeIDs: []string{a.Billing.NPI}, ChargesCents: a.Billing.PricesCents}},
		State: &payments.State{Version: 1, Shown: map[string]payments.Proposal{}, Prepared: map[string]string{}}}
	for _, p := range a.People {
		x := payments.Approver{Person: p.Name}
		for _, m := range p.May {
			if m != "answer" {
				x.May = append(x.May, m)
			}
		}
		in.Approvers = append(in.Approvers, x)
	}
	rates := map[string]map[string]int64{}
	if len(trips) == 1 {
		rates = trips[0].Rec.Rates // official prices depend on the pickup place, so they are given only trip by trip
	}
	for _, p := range a.Payers {
		x := payments.Payer{PayerID: p.PayerID, Name: p.Name, Kind: paymentKinds[p.Kind], RemitIDs: p.RemitIDs, PayDays: p.PayDays, AppealDays: p.AppealDays, FilingDays: p.FilingDays,
			CorrectionDays: p.CorrectionDays, TakebackDisputeDays: p.DisputeDays, AcceptsReplacement: p.AcceptsReplacement, Contracts: []payments.Contract{}}
		c := payments.Contract{ContractID: p.ContractID, From: "2024-01-01", Authorization: p.AuthNonEmergency}
		switch {
		case p.Kind == engine.MedicareSupp:
			c.Method, c.PercentBps = "patient_share", 10000
		case p.PercentBps > 0:
			c.Method, c.PercentBps = "percent_of_charge", p.PercentBps
		case len(p.RatesCents) > 0:
			c.Method, c.RatesCents = "fee_schedule", p.RatesCents
		case len(rates[p.PayerID]) > 0:
			c.Method, c.RatesCents = "fee_schedule", rates[p.PayerID]
			if p.MedicareBps == 0 {
				c.ContractID = "official fee schedule"
			}
			if p.Kind == engine.Medicare {
				c.CoinsuranceBps, c.SequestrationBps = 2000, 200
			}
		default:
			c.Method = ""
		}
		if c.Method != "" {
			if c.ContractID == "" {
				c.ContractID = p.PayerID
			}
			x.Contracts = append(x.Contracts, c)
		}
		in.Payers = append(in.Payers, x)
	}
	claims, traces := []string{}, []string{}
	for _, tr := range trips {
		sound, err := tr.payTrip(in)
		if err != nil {
			return nil, err
		}
		if !sound && len(trips) > 1 { // one bad record must not stop everyone else's money
			continue
		}
		claims = append(claims, tr.Claim)
		for k, v := range tr.Rec.Shown {
			in.State.Shown[k] = v
		}
		for k, v := range tr.Rec.Prepared {
			in.State.Prepared[k] = v
		}
		in.State.Actions = append(in.State.Actions, tr.Rec.Actions...)
		traces = append(traces, tr.Rec.KeptTraces...)
		in.Decisions = append(in.Decisions, tr.Rec.Decide...)
	}
	raws, err := rowsOf[[]byte](t, "SELECT body FROM postings WHERE agency_id=$1 AND claim_id = ANY($2) ORDER BY seq", a.AgencyID, claims)
	if err != nil {
		return nil, err
	}
	for _, raw := range raws {
		var p payments.Posting
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		in.State.Postings = append(in.State.Postings, p)
		traces = append(traces, p.Trace)
	}
	return in, t.payMoney(in, traces)
}

// payMoney adds the checks and deposits behind some trace numbers.
func (t *Tx) payMoney(in *payments.Input, traces []string) error {
	raws, err := rowsOf[[]byte](t, "SELECT body FROM payments WHERE agency_id=$1 AND trace = ANY($2) ORDER BY seq", t.Agency.AgencyID, traces)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, p := range in.State.Payments {
		have[p.PaymentID] = true
	}
	for _, raw := range raws {
		p := &payments.PaymentRecord{}
		if err := json.Unmarshal(raw, p); err != nil {
			return err
		}
		if !have[p.PaymentID] {
			in.State.Payments = append(in.State.Payments, p)
		}
	}
	rows, err := t.Query(t.ctx, "SELECT deposit_id, date::text, amount_cents, trace FROM deposits WHERE agency_id=$1 AND trace = ANY($2) ORDER BY deposit_id", t.Agency.AgencyID, traces)
	if err != nil {
		return err
	}
	defer rows.Close()
	got := map[string]bool{}
	for _, d := range in.Deposits {
		got[d.DepositID] = true
	}
	for rows.Next() {
		d := payments.Deposit{AgencyID: t.Agency.AgencyID}
		if err := rows.Scan(&d.DepositID, &d.Date, &d.AmountCents, &d.Trace); err != nil {
			return err
		}
		if !got[d.DepositID] {
			in.Deposits = append(in.Deposits, d)
		}
	}
	return rows.Err()
}

// payTrip adds one trip, its patient, its papers and its claim. Payments refuses
// a whole list for one bad record, so each trip is tried alone first. One that
// would be refused is left out, and a person hears about it.
func (tr *Trip) payTrip(in *payments.Input) (sound bool, err error) {
	one := &payments.Input{AsOf: in.AsOf, Agencies: in.Agencies, Payers: in.Payers, Approvers: in.Approvers, State: &payments.State{Version: 1, Shown: map[string]payments.Proposal{}, Prepared: map[string]string{}}}
	if err := tr.payRecords(one); err != nil {
		return false, err
	}
	bad := one.Validate()
	if bad != nil && len(one.Trips) == 1 { // papers help an appeal; without them the money can still be posted
		one.Trips[0].Documents = nil
		bad = one.Validate()
	}
	if bad != nil {
		return false, tr.t.ask(tr.ID, ask{Code: "record_refused", Subject: "payments", Why: "The payments part cannot use this trip's record: " + bad.Error(), Actions: []string{"fix", "try_again"}})
	}
	for _, p := range one.Patients {
		if !slices.ContainsFunc(in.Patients, func(x payments.Patient) bool { return x.PatientID == p.PatientID }) {
			in.Patients = append(in.Patients, p)
		}
	}
	in.Trips, in.Claims, in.PatientPayments = append(in.Trips, one.Trips...), append(in.Claims, one.Claims...), append(in.PatientPayments, one.PatientPayments...)
	return true, nil
}

func (tr *Trip) payRecords(in *payments.Input) error {
	t, r, a := tr.t, &tr.Rec, tr.t.Agency
	f, err := tr.facts()
	if err != nil {
		return err
	}
	day := string(f.DateOfService)
	pid := "P-" + tr.Person
	{
		p := payments.Patient{PatientID: pid, LastName: f.Patient.LastName, FirstName: f.Patient.FirstName, BirthDate: string(f.Patient.BirthDate), Deceased: f.Patient.DeathDate != ""}
		if r.Coverage != nil {
			p.CoverageCheckedOn = r.Coverage.CheckedOn
		}
		for _, c := range r.covers() {
			if c.QMB {
				p.Protections = append(p.Protections, payments.Protection{Kind: "qmb", From: day, To: day})
			}
		}
		in.Patients = append(in.Patients, p)
	}
	letter := func(k string) string {
		if l := parts.PlaceLetter(k); l != "" {
			return l
		}
		return "S"
	}
	x := payments.Trip{TripID: tr.ID, AgencyID: a.AgencyID, PatientID: pid, ServiceDate: day, OriginType: letter(f.Origin.Kind), DestinationType: letter(f.Destination.Kind),
		PickupZip: f.Origin.Address.Zip, Emergency: r.Emerg, PatientsOnBoard: f.PatientsOnBoard}
	list, err := t.filings("trip_id=$2", tr.ID)
	if err != nil {
		return err
	}
	level := ""
	for _, l := range r.Lines {
		if l.Code == "A0425" {
			x.LoadedMilesTenth = l.UnitsTenths
		} else {
			level = l.Code
		}
	}
	doc := func(kind, date string, d payments.Document) {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return // a paper without a date proves nothing
		}
		d.Kind, d.Date, d.DocumentID = kind, date, fmt.Sprintf("%s-%s-%d", tr.ID, kind, len(x.Documents)+1)
		x.Documents = append(x.Documents, d)
	}
	words := []string{}
	for _, w := range []string{f.Necessity.Reason, f.Words} {
		if w != "" {
			words = append(words, w)
		}
	}
	doc("run_report", day, payments.Document{LevelCode: level, Facts: words, Supports: []string{"medical_necessity", "level_of_service", "closest_facility"}})
	if r.Emerg || r.Booking != nil {
		fact := "The call was answered at once as an emergency."
		if !r.Emerg {
			fact = "The ride was booked ahead."
		}
		doc("dispatch_record", day, payments.Document{Facts: []string{fact}})
	}
	if f.PCS != nil {
		doc("physician_certification", string(f.PCS.SignedDate), payments.Document{Signed: true, Facts: []string{f.PCS.SignerName + " certified that other transport was unsafe."}})
	}
	if s := f.Signature; s != nil {
		on := s.SignedDate
		if on == "" { // a crew member's statement has a date of its own
			on = s.CrewStatementDate
		}
		doc("signature", string(on), payments.Document{Signed: true})
	}
	c := payments.Claim{ClaimID: tr.Claim, AgencyID: a.AgencyID, PatientID: pid, PickupZip: f.Origin.Address.Zip, Lines: r.Lines, Coverages: []payments.Coverage{}}
	for i, id := range r.Order {
		p := a.Payer(id)
		cv := payments.Coverage{PayerID: id}
		for _, z := range f.Payers {
			if z.OfficeAllyID == p.OfficeAllyID {
				cv.MemberID = clean(z.MemberID)
				doc("eligibility", max(day, r.Coverage.CheckedOn), payments.Document{PayerID: id, MemberID: clean(z.MemberID), From: day, To: day, Primary: i == 0})
			}
		}
		kind := map[string]string{engine.Medicare: "medicare_rsnat", engine.TexasMedicaid: "texas_medicaid"}[p.Kind]
		if kind == "" {
			kind = "plan"
		}
		now := ""
		if !r.Emerg {
			for _, z := range f.Authorizations {
				if z.Kind == kind {
					now = z.Number
					doc("prior_authorization", string(z.ValidFrom), payments.Document{PayerID: id, Reference: z.Number, From: string(z.ValidFrom), To: string(z.ValidTo)})
				}
			}
		}
		cv.Authorization = now
		if p.Kind == engine.Medicare && !r.Emerg && f.Call.Repetitive != nil && !*f.Call.Repetitive {
			doc("authorization_not_needed", day, payments.Document{PayerID: id, From: day, To: day, Reference: "CMS MLN6805343", Facts: []string{"Medicare asks for prior authorization only for scheduled, repeating trips, and this was not one"}})
		}
		for _, l := range r.Lines { // the exact official price, when it was worked out for these same units
			if fee, ok := r.Fees[id][l.Code]; ok && fee.Tenths == l.UnitsTenths {
				if cv.AllowedCents == nil {
					cv.AllowedCents = map[string]int64{}
				}
				cv.AllowedCents[l.LineID] = fee.Cents
			}
		}
		for _, g := range list { // what was really filed stands over today's records
			if g.Payer != id || g.SentOn == "" {
				continue
			}
			first := cv.SubmittedOn == ""
			if first || i > 0 { // for a later payer, the day it last got the numbers of the ones before it
				cv.SubmittedOn = max(cv.SubmittedOn, g.SentOn)
			}
			if first {
				doc("filing_acceptance", g.SentOn, payments.Document{PayerID: id, Reference: g.ID})
			}
			if g.Rec != nil && len(g.Rec.Attempts) > 0 {
				sent := g.Rec.Attempts[len(g.Rec.Attempts)-1].Claim
				cv.MemberID, cv.Authorization = sent.Payer.MemberID, sent.Authorization
			}
		}
		if cv.SubmittedOn != "" {
			cv.SubmittedOn = max(cv.SubmittedOn, r.Told[id])
		}
		c.Coverages = append(c.Coverages, cv)
	}
	if len(r.Order) == 0 && r.Coverage != nil {
		doc("eligibility", max(day, r.Coverage.CheckedOn), payments.Document{NoCoverageFound: true})
	}
	in.Trips = append(in.Trips, x)
	in.Claims = append(in.Claims, c)
	paid, err := tr.patientPaid()
	if err != nil {
		return err
	}
	if paid > 0 {
		in.PatientPayments = append(in.PatientPayments, payments.PatientPayment{PatientPaymentID: "net-" + tr.ID, ClaimID: tr.Claim, Date: t.Today, AmountCents: paid})
	}
	return nil
}

// patientPaid is what the patient has paid for this trip, less what went back.
func (tr *Trip) patientPaid() (cents int64, err error) {
	_, err = tr.t.one("SELECT coalesce(sum(cents),0)::bigint FROM entries WHERE agency_id=$1 AND trip_id=$2 AND account='card_payments'", []any{tr.t.Agency.AgencyID, tr.ID}, &cents)
	return
}

// ---- a payment file ----

// post reads one 835 file: every line goes to its claim, every cent to the books.
func (t *Tx) post(name string, body []byte, put *placement) (string, error) {
	agency := t.Agency.AgencyID
	parsed := edi835.Parse(string(body))
	answered := []string{}
	for _, tx := range parsed.Transactions {
		for _, c := range tx.Claims {
			answered = append(answered, c.ID)
		}
	}
	body, rides, err := t.takeApart(body, answered) // one answer for a whole day becomes one for each ride
	if err != nil {
		return "", err
	}
	if len(rides) > 0 {
		parsed = edi835.Parse(string(body))
	}
	numbers, traces := []string{}, []string{}
	theirs, members, days := []string{}, []string{}, []string{} // other ways to know whose an answer is
	for _, tx := range parsed.Transactions {
		traces = append(traces, tx.Trace)
		for _, a := range tx.PLB { // money kept back for a claim that need not be in this file
			for _, w := range strings.Fields(a.Ref) {
				numbers, theirs = append(numbers, w), append(theirs, w)
			}
		}
		for _, c := range tx.Claims {
			numbers, theirs, members = append(numbers, c.ID), append(theirs, c.PayerControl), append(members, clean(c.MemberID))
			days = append(days, c.Date)
			for _, l := range c.Lines {
				days = append(days, l.Date)
			}
		}
	}
	// The payer answers under core's claim number. The books use one number for the trip.
	rows, err := t.Query(t.ctx, "SELECT f.filing_id, f.trip_id, t.claim_id, f.payer_id FROM filings f JOIN trips t USING (agency_id, trip_id) WHERE f.agency_id=$1 AND f.filing_id = ANY($2)", agency, numbers)
	if err != nil {
		return "", err
	}
	ids, swap := rides, []string{}
	whose := map[string][2]string{} // the trip and the payer of each of our numbers
	for rows.Next() {
		var filing, trip, claim, payer string
		if err := rows.Scan(&filing, &trip, &claim, &payer); err != nil {
			rows.Close()
			return "", err
		}
		ids, swap, whose[filing] = append(ids, trip), append(swap, filing, claim), [2]string{trip, payer}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	// A payer that lost our number may still give its own from before, or the
	// member and the day. Payments then decides whether that is proof enough.
	days = slices.DeleteFunc(days, func(d string) bool { _, err := time.Parse(time.DateOnly, d); return err != nil })
	for _, q := range []struct {
		sql  string
		args []any
	}{{"SELECT DISTINCT trip_id FROM postings WHERE agency_id=$1 AND body->>'payer_claim_number' = ANY($2)", []any{theirs}},
		{`SELECT trip_id FROM trips WHERE agency_id=$1 AND service_date = ANY($2::text[]::date[]) AND EXISTS (SELECT 1 FROM jsonb_array_elements(coalesce(record->'coverage'->'covers','[]') || coalesce(record->'added','[]')) c
			WHERE upper(replace(replace(c->>'member_id','-',''),' ','')) = ANY($3))`, []any{days, members}}} {
		more, err := rowsOf[string](t, q.sql, append([]any{agency}, q.args...)...)
		if err != nil {
			return "", err
		}
		ids = append(ids, more...)
	}
	if put != nil {
		ids = append(ids, put.trip)
	}
	trips, err := t.lockTrips(ids)
	if err != nil {
		return "", err
	}
	if err := t.hears(parsed, trips, whose); err != nil {
		return "", err
	}
	list := []*Trip{}
	for _, tr := range trips {
		if len(tr.Rec.Lines) == 0 { // another ride of this patient, not billed yet: no money can be for it
			continue
		}
		list = append(list, tr)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	in, err := t.payInput(list)
	if err != nil {
		return "", err
	}
	if err := t.payMoney(in, traces); err != nil {
		return "", err
	}
	in.Decisions = nil
	if put != nil {
		p := put.Placement
		p.AgencyID, p.ClaimID, p.Date = agency, trips[put.trip].Claim, t.Today
		in.Placements = []payments.Placement{p}
	}
	old := map[string]bool{}
	for _, p := range in.State.Postings {
		old[p.PostingID] = true
	}
	in.PaymentFiles = []payments.PaymentFile{{FileName: name, Content: strings.NewReplacer(swap...).Replace(string(body))}}
	out, err := payments.Run(in)
	if err != nil {
		return "", err
	}
	touched := map[string]int64{}
	for _, p := range out.State.Postings {
		if old[p.PostingID] {
			continue
		}
		if err := t.exec("INSERT INTO postings (agency_id, posting_id, trip_id, claim_id, payer_id, trace, paid_cents, body) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)",
			agency, p.PostingID, p.TripID, p.ClaimID, p.PayerID, p.Trace, p.PaidCents, mustJSON(p)); err != nil {
			return "", err
		}
		if _, err := t.book("posting:"+p.PostingID, p.TripID, "payer_payment", p.Date, p.PayerID+" "+p.Trace, entry{"payer_cash_due", p.PaidCents}, entry{"owed", -p.PaidCents}); err != nil {
			return "", err
		}
		touched[p.TripID] += p.PaidCents
	}
	for _, p := range out.State.Payments {
		if err := t.savePayment(p, true); err != nil {
			return "", err
		}
		for i, x := range p.Provider { // interest and money the payer moved outside any claim
			wrote, err := t.book(fmt.Sprintf("payer_adjustment:%s:%d", p.PaymentID, i), "", "payer_adjustment", p.Date, x.Code+" "+x.Meaning, entry{"payer_cash_due", -x.AmountCents}, entry{"payer_adjustments", x.AmountCents})
			if err != nil {
				return "", err
			}
			for _, tr := range list { // its account then moves it to the trip, if no reversal has done that already
				if wrote && x.ClaimID == tr.Claim && x.ClaimID != "" {
					touched[tr.ID] += 0
					tr.Rec.KeptTraces = append(tr.Rec.KeptTraces, p.Trace)
				}
			}
		}
	}
	for _, f := range out.Files {
		if f.Status == "rejected" || len(f.Problems) > 0 {
			if err := t.ask("", ask{Code: "payment_file_problem", Subject: "file:" + name, Why: strings.Join(f.Problems, " ")}); err != nil {
				return "", err
			}
		}
	}
	for _, tr := range list {
		if _, ok := touched[tr.ID]; !ok {
			continue
		}
		tr.Rec.Money = true
		tr.wake(t.Now)
		if tr.Stage == Closed {
			tr.Stage, tr.Outcome = Settling, ""
			if err := tr.step("the program", "reopened", map[string]any{"why": "a payer sent another answer"}); err != nil {
				return "", err
			}
		}
		if err := joinErr(tr.step("payments", "payer.answered", map[string]any{"file": name, "paid_cents": touched[tr.ID]}), tr.save()); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("posted to %d trips", len(touched)), nil
}

// savePayment keeps one check as the payments part sees it now, and asks a
// person about anything on it that could not be used.
func (t *Tx) savePayment(p *payments.PaymentRecord, held bool) error {
	if err := t.exec(`INSERT INTO payments (agency_id, payment_id, payer_id, trace, amount_cents, status, body) VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (agency_id, payment_id) DO UPDATE SET status=excluded.status, body=excluded.body`, t.Agency.AgencyID, p.PaymentID, p.PayerID, p.Trace, p.PaymentCents, p.Status, mustJSON(p)); err != nil {
		return err
	}
	if !held {
		return nil
	}
	return t.askHeld(p)
}

// ---- the bank ----

func (t *Tx) takeDeposit(d parts.Deposit) error {
	agency := t.Agency.AgencyID
	var was int64
	seen, err := t.one("SELECT amount_cents FROM deposits WHERE agency_id=$1 AND deposit_id=$2 FOR UPDATE", []any{agency, d.DepositID}, &was)
	if err != nil {
		return err
	}
	var rest int64 // the other checks of a stack, when it was split
	if err := t.QueryRow(t.ctx, "SELECT coalesce(sum(amount_cents),0)::bigint FROM deposits WHERE agency_id=$1 AND starts_with(deposit_id, $2)", agency, d.DepositID+"/").Scan(&rest); err != nil {
		return err
	}
	was += rest
	key, kind := "deposit:"+d.DepositID, "deposit"
	if seen {
		key, kind = fmt.Sprintf("%s:%d", key, d.Seq), "deposit_corrected"
	}
	if err := t.exec(`INSERT INTO deposits (agency_id, deposit_id, date, amount_cents, trace) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (agency_id, deposit_id) DO UPDATE SET amount_cents=excluded.amount_cents, trace=CASE WHEN $6 THEN deposits.trace ELSE excluded.trace END`, agency, d.DepositID, d.Date, d.AmountCents-rest, d.Trace, rest != 0); err != nil {
		return err
	}
	if _, err := t.book(key, "", kind, d.Date, d.Trace, entry{"bank", d.AmountCents - was}, entry{"payer_cash_due", was - d.AmountCents}); err != nil {
		return err
	}
	return t.wakeTrace(d.Trace)
}

// wakeTrace looks again at every trip paid under one trace number.
func (t *Tx) wakeTrace(trace string) error {
	ids, err := rowsOf[string](t, "SELECT DISTINCT trip_id FROM postings WHERE agency_id=$1 AND trace=$2", t.Agency.AgencyID, trace)
	if err != nil {
		return err
	}
	trips, err := t.lockTrips(ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		tr := trips[id]
		tr.Rec.Money = true
		tr.wake(t.Now)
		if err := tr.save(); err != nil {
			return err
		}
	}
	return nil
}

const daysForDeposit = 7

// matchBank asks a person about checks with no deposit and deposits with no
// check, and closes the question when the other half turns up.
func (t *Tx) matchBank() error {
	if err := t.splitStacks(); err != nil {
		return err
	}
	agency := t.Agency.AgencyID
	late := addDays(t.Today, -daysForDeposit)
	asked, checks := []string{"asked_the_bank"}, []string{"asked_the_bank", "these_checks"}
	for _, q := range []struct {
		do             []string
		code, why, sql string
	}{
		{asked, "payment_without_deposit", "The payer says it paid, and the bank has no deposit for it yet.", `SELECT p.trace, sum(p.amount_cents)::bigint FROM payments p
			WHERE p.agency_id=$1 AND (p.body->>'date') <= $2 AND NOT EXISTS (SELECT 1 FROM deposits d WHERE d.agency_id=$1 AND d.trace=p.trace) GROUP BY 1 HAVING sum(p.amount_cents) > 0`},
		{checks, "deposit_without_payment", "The bank has money from a payer, and no payment file explains it. If it is a stack of checks, name them.", `SELECT d.trace, sum(d.amount_cents)::bigint FROM deposits d
			WHERE d.agency_id=$1 AND d.date <= $2::date AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.agency_id=$1 AND p.trace=d.trace) GROUP BY 1`},
		{asked, "bank_does_not_match", "The deposit is not the amount the payer's file gives.", `SELECT p.trace, (SELECT sum(amount_cents) FROM deposits d WHERE d.agency_id=$1 AND d.trace=p.trace)::bigint - sum(p.amount_cents)::bigint
			FROM payments p WHERE p.agency_id=$1 AND (p.body->>'date') <= $2 AND EXISTS (SELECT 1 FROM deposits d WHERE d.agency_id=$1 AND d.trace=p.trace) GROUP BY 1
			HAVING sum(p.amount_cents) <> (SELECT sum(amount_cents) FROM deposits d WHERE d.agency_id=$1 AND d.trace=p.trace)`},
	} {
		rows, err := t.Query(t.ctx, q.sql, agency, late)
		if err != nil {
			return err
		}
		found := map[string]int64{}
		for rows.Next() {
			var trace string
			var cents int64
			if err := rows.Scan(&trace, &cents); err != nil {
				rows.Close()
				return err
			}
			found[trace] = cents
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		keep := []string{}
		for trace, cents := range found {
			keep = append(keep, "trace:"+trace)
			var asked bool // give the bank a month to answer
			if err := t.QueryRow(t.ctx, "SELECT EXISTS (SELECT 1 FROM asks WHERE agency_id=$1 AND code=$2 AND subject=$3 AND closed_at > $4 AND closed_by <> 'the program')", agency, q.code, "trace:"+trace, t.Now.AddDate(0, 0, -30)).Scan(&asked); err != nil {
				return err
			}
			if asked {
				continue
			}
			if err := t.ask("", ask{Code: q.code, Subject: "trace:" + trace, Why: q.why, Cents: cents, Actions: q.do, Body: map[string]string{"trace": trace}}); err != nil {
				return err
			}
		}
		if err := t.exec("UPDATE asks SET closed_at=$4, closed_by='the program', action='settled itself' WHERE agency_id=$1 AND code=$2 AND closed_at IS NULL AND NOT subject = ANY($3)", agency, q.code, keep, t.Now); err != nil {
			return err
		}
	}
	return nil
}

// ---- earlier payers ----

// answers lists what one payer said about a trip, oldest first, without what it took back.
func (tr *Trip) answers(payer string) ([][]payments.Posting, error) {
	raws, err := rowsOf[[]byte](tr.t, "SELECT body FROM postings WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3 ORDER BY seq", tr.t.Agency.AgencyID, tr.ID, payer)
	if err != nil {
		return nil, err
	}
	back := map[string]bool{}
	order, by := []string{}, map[string][]payments.Posting{}
	for _, raw := range raws {
		var p payments.Posting
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Reverses != "" {
			back[p.Reverses] = true
			continue
		}
		if by[p.AnswerID] == nil {
			order = append(order, p.AnswerID)
		}
		by[p.AnswerID] = append(by[p.AnswerID], p)
	}
	out := [][]payments.Posting{}
	for _, id := range order {
		if !back[id] {
			out = append(out, by[id])
		}
	}
	return out, nil
}

// standing picks the answer that counts: the first with money, else the latest.
func standing(list [][]payments.Posting) []payments.Posting {
	if len(list) == 0 {
		return nil
	}
	for _, a := range list {
		for _, p := range a {
			if p.PaidCents > 0 {
				return a
			}
		}
	}
	return list[len(list)-1]
}

func (tr *Trip) crossedOver(payer string) (bool, error) {
	list, err := tr.answers(payer)
	if err != nil {
		return false, err
	}
	for _, p := range standing(list) {
		if p.ClaimStatus == "19" || p.ClaimStatus == "20" || p.ClaimStatus == "21" {
			return true, nil
		}
	}
	return false, nil
}

func (tr *Trip) payerNumber(payer string) (string, error) {
	list, err := tr.answers(payer)
	if err != nil || len(list) == 0 {
		return "", err
	}
	return list[len(list)-1][0].PayerClaimNo, nil
}

// adjudicate puts the answers of the payers before this one onto the claims
// trip. The claims part then bills the next one.
func (tr *Trip) adjudicate(x *engine.Trip, cover int) error {
	a := tr.t.Agency
	for i := 0; i < cover && i < len(tr.Rec.Order); i++ {
		list, err := tr.answers(tr.Rec.Order[i])
		if err != nil {
			return err
		}
		ans := standing(list)
		if ans == nil {
			return fmt.Errorf("trip %s: %s has not answered, so the next payer cannot be billed", tr.ID, tr.Rec.Order[i])
		}
		z := &engine.Adjudication{Date: engine.Date(ans[0].Date)}
		for _, l := range tr.Rec.Lines {
			y := engine.AdjudicatedLine{HCPCS: l.Code, Adjustments: []engine.Adjustment{}}
			for _, p := range ans {
				if p.LineID != l.LineID {
					continue
				}
				y.PaidCents += p.PaidCents
				for _, j := range p.Adjustments {
					y.Adjustments = append(y.Adjustments, engine.Adjustment{Group: j.Group, Reason: j.Reason, AmountCents: j.AmountCents})
				}
			}
			z.Lines = append(z.Lines, y)
		}
		oaID := a.Payer(tr.Rec.Order[i]).OfficeAllyID
		for k := range x.Payers {
			if x.Payers[k].OfficeAllyID == oaID {
				x.Payers[k].Adjudication = z
			}
		}
	}
	return nil
}

// ---- working out where a trip's money stands ----

// recheck are denials that a fresh coverage answer may explain.
var recheck = []string{"eligibility", "missing_information", "authorization", "wrong_payer"}

// account runs the payments part over one trip and carries out what it says:
// it books the terms, answers core, corrects and refiles, and asks a person
// about anything that part leaves to a named person.
// It returns a coverage question when one must be asked first.
func (tr *Trip) account() (*parts.CoverageQuestion, error) {
	t, r := tr.t, &tr.Rec
	if len(r.Lines) == 0 {
		r.Money = false
		return nil, tr.finish(nil)
	}
	in, err := t.payInput([]*Trip{tr})
	if err != nil {
		return nil, err
	}
	out, err := payments.Run(in)
	if err != nil {
		return nil, err
	}
	for _, d := range out.Denials {
		if slices.Contains(recheck, d.Cause) && !slices.Contains(r.Rechecked, d.DenialID) {
			r.Rechecked = append(r.Rechecked, d.DenialID)
			f, err := tr.facts()
			if err != nil {
				return nil, err
			}
			q := tr.question(f)
			r.AskCover = true
			tr.wake(t.Now)
			return &q, tr.save()
		}
	}
	r.Actions, r.Decide, r.Prepared, r.Shown = out.State.Actions, nil, out.State.Prepared, map[string]payments.Proposal{}
	for _, p := range out.Approvals {
		r.Shown[p.ApprovalID] = p
	}
	for _, p := range out.State.Payments {
		if err := t.savePayment(p, false); err != nil {
			return nil, err
		}
	}
	if err := tr.proven(out); err != nil {
		return nil, err
	}
	acct := out.Claims[0]
	if err := tr.keptBack(&acct); err != nil {
		return nil, err
	}
	if err := tr.terms(&acct, out); err != nil {
		return nil, err
	}
	if err := tr.refileDenied(out); err != nil {
		return nil, err
	}
	if err := tr.billNextAgain(out); err != nil {
		return nil, err
	}
	if err := tr.tellCore(&acct, out); err != nil {
		return nil, err
	}
	if err := tr.approvals(out); err != nil {
		return nil, err
	}
	r.Money = false
	if sent, err := tr.billAgain(out); err != nil || sent {
		return nil, err
	}
	return nil, tr.finish(out)
}

// proven notes that a payer has a claim once it has answered it. Some never say
// so at the front door, and only an accepted claim can be corrected or appealed.
func (tr *Trip) proven(out *payments.Output) error {
	list, err := tr.t.filings("trip_id=$2 AND status IN ('sent','received','at_payer') AND answer IS NULL", tr.ID)
	if err != nil {
		return err
	}
	for _, f := range list {
		if tr.newAnswer(f, out.State.Postings) {
			f.Status = "accepted"
			if err := tr.t.saveFiling(f); err != nil {
				return err
			}
		}
	}
	return nil
}

// keptBack moves money a payer kept back from a later check to the trip it was
// about. The check's own entry could only say that some money was missing.
func (tr *Trip) keptBack(acct *payments.ClaimAccount) error {
	n := acct.WithheldCents - tr.Rec.Kept
	if n == 0 {
		return nil
	}
	tr.Rec.Kept = acct.WithheldCents
	tr.Rec.KeptMoves++
	key := fmt.Sprintf("kept_back:%s:%d", tr.Claim, tr.Rec.KeptMoves)
	if _, err := tr.t.book(key+":check", "", "payer_adjustment", tr.t.Today, "belongs to "+tr.ID, entry{"payer_cash_due", n}, entry{"payer_adjustments", -n}); err != nil {
		return err
	}
	if _, err := tr.t.book(key, tr.ID, "payer_payment", tr.t.Today, "kept back from a later check", entry{"payer_cash_due", -n}, entry{"owed", n}); err != nil {
		return err
	}
	if err := tr.step("payments", "payer.kept_back", map[string]any{"cents": n}); err != nil {
		return err
	}
	if n < 0 { // the payer gave it back, so nobody has to ask for it
		return tr.t.exec("UPDATE asks SET closed_at=$3, closed_by='the program', action='settled itself' WHERE agency_id=$1 AND trip_id=$2 AND code='balance_left' AND subject LIKE 'crossed:%' AND closed_at IS NULL", tr.t.Agency.AgencyID, tr.ID, tr.t.Now)
	}
	// When our refund had left already, the payer has the money twice. Nobody waits
	// with that until the patient has paid.
	x, err := tr.twiceReturned(n)
	if err != nil || x == nil {
		return err
	}
	return tr.t.ask(tr.ID, x.ask(tr, "crossed:"+strconv.Itoa(tr.Rec.KeptMoves), n))
}

// ask is the question what to do about it.
func (x *crossed) ask(tr *Trip, subject string, cents int64) ask {
	return ask{Code: "balance_left", Subject: subject, Cents: cents, Actions: []string{"ask_it_back", "refund_never_left", "write_off"}, Body: map[string]any{"payer_id": x.Payer},
		Why: fmt.Sprintf("%s has its money back twice. We returned %s on %s, and on %s it also kept %s back from another payment. Ask the payer to send one of them back. If our check was stopped or never cashed, say so.", tr.t.Agency.Payer(x.Payer).Name, Dollars(x.Sent), x.On, x.KeptOn, Dollars(x.Kept))}
}

// terms books what the payers' answers and people's decisions do to the
// balance: contract reductions, write-offs and refunds to payers.
func (tr *Trip) terms(acct *payments.ClaimAccount, out *payments.Output) error {
	t := tr.t
	for _, a := range out.State.Actions {
		if a.Type == "refund" && a.Status == "approved" && a.Party != "patient" {
			wrote, err := t.book("refund:"+a.ApprovalID, tr.ID, "refund_to_payer", t.Today, a.Party, entry{"owed", a.AmountCents}, entry{"bank", -a.AmountCents})
			if err != nil {
				return err
			}
			if wrote {
				p := t.Agency.Payer(a.Party)
				no, err := tr.payerNumber(a.Party)
				if err != nil {
					return err
				}
				ours, err := t.knownAs(tr.ID, a.Party)
				if err != nil {
					return err
				}
				ride, err := tr.whichRide(a.Party)
				if err != nil {
					return err
				}
				// The refund settles what a new claim to this payer asked for, so nobody waits for its answer.
				if err := t.exec("UPDATE filings SET status='given_up' WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3 AND attempt>1 AND core_claim=filing_id AND answer IS NULL AND status IN ('sent','received','at_payer','accepted')", t.Agency.AgencyID, tr.ID, a.Party); err != nil {
					return err
				}
				if err := joinErr(tr.step(a.Person, "refund.approved", map[string]any{"cents": a.AmountCents, "to": p.Name}),
					t.send("letter", a.ApprovalID, tr.ID, parts.Letter{LetterID: a.ApprovalID, Kind: "refund", AgencyID: t.Agency.AgencyID, NPI: t.Agency.Billing.NPI, ClaimNumber: ours, PayerID: p.OfficeAllyID, PayerClaim: no, AmountCents: a.AmountCents, Text: a.Why + ride}),
					tr.extra(a.Party, a.ApprovalID, a.Why, "returned", a.Person, a.Note, a.AmountCents)); err != nil {
					return err
				}
			}
		}
	}
	now, err := tr.balances()
	if err != nil {
		return err
	}
	var byHand, byPatients int64 // write-offs that did not come through the payments part
	if err := t.QueryRow(t.ctx, `SELECT coalesce(sum(e.cents) FILTER (WHERE x.kind IN ('write_off_by_person','refund_after_review')),0)::bigint, coalesce(sum(e.cents) FILTER (WHERE x.kind='write_off_patient'),0)::bigint
		FROM entries e JOIN txns x USING (agency_id, txn_id) WHERE e.agency_id=$1 AND e.trip_id=$2 AND e.account='written_off'`, t.Agency.AgencyID, tr.ID).Scan(&byHand, &byPatients); err != nil {
		return err
	}
	contract := acct.ContractualCents - now["contractual"]
	off := acct.WrittenOffCents + byHand + byPatients - now["written_off"]
	if contract == 0 && off == 0 {
		return nil
	}
	tr.Rec.Terms++
	if _, err := t.book(fmt.Sprintf("terms:%s:%d", tr.Claim, tr.Rec.Terms), tr.ID, "terms", t.Today, "", entry{"contractual", contract}, entry{"written_off", off}, entry{"owed", -contract - off}); err != nil {
		return err
	}
	return tr.step("payments", "terms.booked", map[string]any{"contractual_cents": contract, "written_off_cents": off})
}

// refileDenied sends again what our own records can correct. Core is not
// troubled: to core the claim is still with the payer.
func (tr *Trip) refileDenied(out *payments.Output) error {
	t := tr.t
	for _, cc := range out.CorrectedClaims {
		list, err := t.filings("trip_id=$2 AND payer_id=$3 AND status='accepted'", tr.ID, cc.PayerID)
		if err != nil {
			return err
		}
		if len(list) == 0 || !tr.newAnswer(list[len(list)-1], out.State.Postings) {
			continue
		}
		f := list[len(list)-1]
		if tr.Rec.Waiting == f.ID || tr.Rec.Waiting == "no "+f.ID {
			continue
		}
		c, why, err := tr.claimNow(f.Cover)
		if err != nil {
			return err
		}
		if c == nil || c.TotalCents != tr.charged() || f.Attempt >= 3 {
			if err := tr.step("payments", "claim.not_corrected", map[string]any{"claim_id": f.ID, "why": why}); err != nil {
				return err
			}
			continue
		}
		frequency, no := "1", ""
		if cc.Submission == "replacement" {
			frequency, no = "7", cc.Claim.OriginalPayerNo
		}
		id := tr.againID(cc.PayerID, f.Attempt+1)
		x, err := tr.facts()
		if err != nil {
			return err
		}
		if held, err := tr.guard(x, c, id, f.ID); err != nil {
			return err
		} else if held != "" {
			tr.Rec.Waiting = f.ID // core is not told yet, so it does not start on the denial
			if err := t.ask(tr.ID, ask{Code: "compliance_question", Subject: "filing:" + f.ID, Why: "The denied claim can be corrected and sent again. " + held, Actions: []string{"let_it_go", "do_not_send"}, Body: map[string]any{"claim_id": f.ID}}); err != nil {
				return err
			}
			continue
		}
		f.Status = "replaced"
		if err := joinErr(t.saveFiling(f), tr.addFiling(id, f.Core, f.Payer, f.Cover, f.Attempt+1, frequency, no, "queued", c),
			tr.step("payments", "claim.corrected", map[string]any{"claim_id": id, "replaces": f.ID, "changes": cc.Changes})); err != nil {
			return err
		}
	}
	return nil
}

// againID is the number of a claim that these books send again.
func (tr *Trip) againID(payer string, attempt int) string {
	return engine.ClaimID(tr.t.Agency.AgencyID, tr.ID, fmt.Sprintf("%s again %d", payer, attempt))
}

// billNextAgain sends a later payer the new numbers after an earlier one changed
// its answer. Core orders each payer's first claim and is done with this trip by
// then, so it never hears of these.
func (tr *Trip) billNextAgain(out *payments.Output) error {
	t := tr.t
	for _, n := range out.NextPayerClaims {
		if n.Submission != "replacement" {
			if err := tr.billLate(n.PayerID); err != nil {
				return err
			}
			continue
		}
		list, err := t.filings("trip_id=$2 AND payer_id=$3", tr.ID, n.PayerID)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			continue
		}
		f := list[len(list)-1]
		if f.Status != "answered" && len(f.Answer) == 0 || tr.Rec.Waiting == f.ID {
			continue // it has not answered the last one yet
		}
		c, why, err := tr.claimNow(f.Cover)
		if err != nil {
			return err
		}
		if c == nil || c.TotalCents != tr.charged() || f.Attempt >= 4 {
			if why == "" {
				why = "It was already sent again several times, or its charge changed."
			}
			if err := t.ask(tr.ID, tr.tellPayer(n.PayerID, "The program cannot send a new claim: "+why)); err != nil {
				return err
			}
			continue
		}
		id := tr.againID(n.PayerID, f.Attempt+1)
		x, err := tr.facts()
		if err != nil {
			return err
		}
		if held, err := tr.guard(x, c, id, f.ID); err != nil {
			return err
		} else if held != "" {
			tr.Rec.Waiting = f.ID
			if err := t.ask(tr.ID, ask{Code: "compliance_question", Subject: "filing:" + f.ID, Why: "An earlier payer changed its answer, so " + t.Agency.Payer(n.PayerID).Name + " must get the claim again with the new numbers. " + held,
				Actions: []string{"let_it_go", "do_not_send"}, Body: map[string]any{"claim_id": f.ID, "payer_id": n.PayerID}}); err != nil {
				return err
			}
			continue
		}
		if f.Status != "answered" {
			f.Status = "replaced"
			if err := t.saveFiling(f); err != nil {
				return err
			}
		}
		if err := joinErr(tr.addFiling(id, id, f.Payer, f.Cover, f.Attempt+1, "7", n.OriginalPayerNo, "queued", c),
			tr.step("payments", "claim.sent_again", map[string]any{"claim_id": id, "replaces": f.ID, "why": "an earlier payer changed its answer"})); err != nil {
			return err
		}
	}
	return nil
}

// billLate makes the first claim to a later payer when core is done with the trip:
// a person had given up on an earlier payer, and then its answer came after all.
func (tr *Trip) billLate(payer string) error {
	t := tr.t
	cover := slices.Index(tr.Rec.Order, payer)
	if tr.Rec.CoreOutcome == "" || cover < 1 {
		return nil // core sees to it
	}
	list, err := t.filings("trip_id=$2 AND payer_id=$3", tr.ID, payer)
	if err != nil || len(list) > 0 {
		return err
	}
	c, why, err := tr.claimNow(cover)
	if err != nil {
		return err
	}
	if c == nil || c.TotalCents != tr.charged() {
		if why = or(why, "Its charge changed."); slices.Contains(tr.Rec.Letters, "late "+payer+why) {
			return nil
		}
		tr.Rec.Letters = append(tr.Rec.Letters, "late "+payer+why) // said once
		return tr.step("claims", "claim.not_made", map[string]any{"payer": t.Agency.Payer(payer).Name, "why": why})
	}
	x, err := tr.facts()
	if err != nil {
		return err
	}
	id, status := tr.againID(payer, 1), "queued"
	if over, err := tr.crossedOver(tr.Rec.Order[cover-1]); err != nil {
		return err
	} else if over {
		status = "crossed_over"
	}
	held, err := tr.guard(x, c, id, "")
	if err != nil {
		return err
	}
	if held != "" {
		status = "needs_person"
	}
	if err := joinErr(tr.addFiling(id, id, payer, cover, 1, "1", "", status, c),
		tr.step("payments", "claim.made_late", map[string]any{"claim_id": id, "why": "the payer before " + t.Agency.Payer(payer).Name + " answered after the trip was given up"})); err != nil || held == "" {
		return err
	}
	made, err := t.filings("filing_id=$2", id)
	if err != nil || len(made) == 0 {
		return err
	}
	return tr.filingAsk(made[0], "Compliance holds it. "+held)
}

// outOfDate asks a person to call a payer that takes no replacement claims, or
// that paid on a claim the payer before it has refused since.
func (tr *Trip) outOfDate(out *payments.Output) ([]ask, error) {
	if !slices.ContainsFunc(out.Exceptions, func(x payments.Exception) bool { return x.Code == "later_payer_out_of_date" }) {
		return nil, nil
	}
	changed := "" // when a payer before this one last answered
	for i, id := range tr.Rec.Order {
		list, err := tr.answers(id)
		if err != nil {
			return nil, err
		}
		if i > 0 && len(list) > 0 && list[len(list)-1][0].Date < changed && tr.Rec.Told[id] < changed {
			for _, x := range out.Exceptions {
				if x.Code == "later_payer_out_of_date" {
					q := tr.tellPayer(id, capital(x.Why)+".")
					q.Cents = max(x.AmountCents, 0)
					return []ask{q}, nil
				}
			}
		}
		for _, a := range list {
			changed = max(changed, a[0].Date)
		}
	}
	return nil, nil
}

func (tr *Trip) tellPayer(payer, why string) ask {
	return ask{Code: "payer_out_of_date", Subject: payer, Why: why, Actions: []string{"told_the_payer"}, Body: map[string]any{"payer_id": payer}}
}

// newAnswer reports whether the payer has said anything since this filing or
// since the last appeal.
func (tr *Trip) newAnswer(f *filing, posts []payments.Posting) bool {
	said := map[string]bool{}
	for _, p := range posts {
		if p.PayerID == f.Payer {
			said[p.AnswerID] = true
		}
	}
	return len(said) > f.Heard
}

var denialWords = map[string]string{"eligibility": "coverage_inactive", "wrong_payer": "coverage_inactive", "medical_necessity": "not_medically_necessary", "not_covered": "not_covered", "benefit_limit": "not_covered",
	"missing_information": "provider_error", "authorization": "provider_error", "timely_filing": "provider_error", "duplicate": "provider_error", "coding": "provider_error", "level_of_service": "provider_error",
	"bundled": "provider_error", "records_requested": "provider_error"}

// tellCore turns payments' line-by-line account into the one total core wants,
// but only once the bank confirms the money and no correction is on its way.
func (tr *Trip) tellCore(acct *payments.ClaimAccount, out *payments.Output) error {
	t, r := tr.t, &tr.Rec
	list, err := t.filings("trip_id=$2 AND status IN ('sent','received','at_payer','accepted','crossed_over')", tr.ID)
	if err != nil {
		return err
	}
	need := []ask{}
	for _, f := range list { // a payer that answered has the claim, whatever its front door told us
		if len(f.Answer) > 0 || r.Waiting == f.ID || !tr.newAnswer(f, out.State.Postings) {
			continue
		}
		if wait, q := tr.waitsForOver(f.Payer); wait {
			need = append(need, q...)
			continue
		}
		wait := ""
		for _, p := range out.State.Payments {
			if p.PayerID == f.Payer && (p.Status == "waiting_for_deposit" || p.Status == "out_of_balance") && slices.ContainsFunc(out.State.Postings, func(x payments.Posting) bool { return x.PayerID == f.Payer && x.Trace == p.Trace }) {
				wait = "the bank has not confirmed payment " + p.Trace
			}
		}
		if wait != "" {
			tr.wake(t.Now.AddDate(0, 0, daysForDeposit+1))
			continue
		}
		if tr.disputing(f.Payer, out) { // the patient's share may still change, so nobody is billed yet
			continue
		}
		said, err := tr.answers(f.Payer)
		if err != nil {
			return err
		}
		a := &Answer{AgencyID: t.Agency.AgencyID, ClaimID: f.Core, Result: "paid", AnsweredOn: t.Today}
		charge := tr.charged()
		var allowed bool
		for _, p := range standing(said) {
			a.AnsweredOn = p.Date
			a.Paid += p.PaidCents
			allowed = allowed || p.PaidCents > 0
			for _, j := range p.Adjustments {
				if j.Group != "PR" {
					continue
				}
				switch j.Reason {
				case "1", "66":
					a.Deductible += j.AmountCents
				case "2":
					a.Coinsurance += j.AmountCents
				case "3":
					a.Copay += j.AmountCents
				}
			}
		}
		allowed = allowed || a.Deductible+a.Coinsurance+a.Copay > 0
		uncovered := "" // nothing allowed, and the patient named as the one who owes it
		if !allowed {
			for _, p := range standing(said) {
				for _, j := range p.Adjustments {
					if j.Group == "PR" && j.AmountCents > 0 && uncovered != "coverage_inactive" {
						uncovered = "not_covered"
						if slices.Contains([]string{"22", "26", "27", "31", "32", "33"}, j.Reason) {
							uncovered = "coverage_inactive"
						}
					}
				}
			}
		}
		a.MessageID = "pay-" + sum(f.ID, fmt.Sprint(len(said)))
		denied := (*payments.Denial)(nil)
		for i := range out.Denials {
			if out.Denials[i].PayerID == f.Payer {
				denied = &out.Denials[i]
			}
		}
		if denied != nil && !allowed {
			a.Result, a.Paid = "denied", 0
			if a.DenialReason = denialWords[denied.Cause]; a.DenialReason == "" {
				a.DenialReason = "other"
			}
			a.DenialText = strings.Join(denied.Codes, ", ") + ". " + denied.Why
			for _, x := range out.Appeals {
				if x.Subject == denied.DenialID && x.Letter != "" {
					a.DenialText += " A letter is ready."
				}
			}
		} else if uncovered != "" {
			a.Result, a.DenialReason, a.DenialText = "denied", uncovered, "The payer says the patient owes all of it."
		} else {
			// A second payer's own numbers. What earlier payers paid counts as settled.
			a.Adjustment = charge - a.Paid - a.Deductible - a.Coinsurance - a.Copay
			if a.Adjustment < 0 {
				if err := t.ask(tr.ID, ask{Code: "paid_too_much", Subject: "filing:" + f.ID, Why: "The payer's answer is more than the charge.", Cents: -a.Adjustment}); err != nil {
					return err
				}
				continue
			}
		}
		if at := slices.Index(r.Order, f.Payer); a.Result == "denied" && a.DenialReason == "not_covered" && at >= 0 && at+1 < len(r.Order) {
			// Core would stop here and offer to bill the patient. Another insurance
			// comes first, so core hears that all of it is left for the next payer.
			a.Result, a.DenialReason, a.Coinsurance = "paid", "", charge
		}
		if err := t.exec("UPDATE filings SET answer=$3, status = CASE WHEN $4='paid' THEN 'answered' ELSE status END WHERE agency_id=$1 AND filing_id=$2", t.Agency.AgencyID, f.ID, mustJSON(a), a.Result); err != nil {
			return err
		}
		if err := t.send("compliance_done", a.MessageID, tr.ID, map[string]any{"claim_id": f.ID, "date": t.Today, "outcome": a.Result, "paid_cents": a.Paid}); err != nil {
			return err
		}
		if err := tr.step("payments", "answer."+a.Result, map[string]any{"claim_id": f.Core, "paid_cents": a.Paid, "why": a.DenialText}); err != nil {
			return err
		}
	}
	return tr.asks("over", need)
}

// approvals puts what the payments part wants a named person to approve in the
// queue. A denial is left to core while core holds it, so nobody is asked twice.
// takenBack finds payers that paid and later took all of it back. Payments may
// then call the loss a contract reduction, and core is long done with the trip,
// so without this question nobody would hear of it.
func (tr *Trip) takenBack(list []payments.Takeback) ([]ask, error) {
	out, kept := []ask{}, map[string]int64{}
	for _, b := range list {
		if b.Kind == "withheld_without_reversal" && b.ClaimID == tr.Claim {
			kept[b.PayerID] += b.AmountCents
		}
	}
	for _, id := range tr.Rec.Order {
		if key := "kept:" + id; kept[id] > 0 && tr.Rec.Kept > 0 && !slices.Contains(tr.Rec.TakenBack, key) {
			out = append(out, ask{Code: "all_taken_back", Subject: key, Cents: kept[id], Why: tr.t.Agency.Payer(id).Name + " kept back " + Dollars(kept[id]) + " from a later check because of this trip. It never sent a reversal, so it has not said why.",
				Actions: []string{"appeal_it", "accept_it"}, Body: map[string]any{"payer_id": id, "taken_back": key}})
		}
	}
	for _, id := range tr.Rec.Order {
		if slices.Contains(tr.Rec.TakenBack, id) {
			continue
		}
		var gone int64
		if err := tr.t.QueryRow(tr.t.ctx, `SELECT CASE WHEN sum(paid_cents)=0 THEN coalesce(sum(paid_cents) FILTER (WHERE paid_cents>0),0) ELSE 0 END::bigint
			FROM postings WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3`, tr.t.Agency.AgencyID, tr.ID, id).Scan(&gone); err != nil {
			return nil, err
		}
		if gone > 0 {
			p := tr.t.Agency.Payer(id)
			out = append(out, ask{Code: "all_taken_back", Subject: id, Cents: gone, Why: p.Name + " paid " + Dollars(gone) + " and took all of it back. Its codes are in the trip's payments.",
				Actions: []string{"appeal_it", "accept_it"}, Body: map[string]any{"payer_id": id}})
		}
	}
	return out, nil
}

func (tr *Trip) approvals(out *payments.Output) error {
	need, extra := []ask{}, map[string]bool{}
	denials := map[string]payments.Denial{}
	for _, d := range out.Denials {
		denials[d.DenialID] = d
	}
	for _, p := range out.Approvals {
		if p.Status != "waiting" || p.Party == "patient" { // the patients part refunds patients
			continue
		}
		if _, ok := denials[p.Subject]; ok {
			continue
		}
		if p.Type == "write_off" && tr.Rec.CoreOutcome == "" {
			continue // the patient's side is not finished yet
		}
		q := ask{Code: "approve_" + p.Type, Subject: p.ApprovalID, Why: p.Why, Cents: p.AmountCents, Actions: []string{"approve", "reject"}, Body: map[string]any{"approval_id": p.ApprovalID, "party": p.Party, "about": p.Subject}}
		if p.Type == "refund" {
			extra[p.Party] = true
			q.Why += refundWarning(tr.t.Agency.Payer(p.Party))
			if err := tr.extra(p.Party, p.ApprovalID, p.Why, "", "", "", p.AmountCents); err != nil {
				return err
			}
		}
		need = append(need, q)
	}
	back, err := tr.takenBack(out.Takebacks)
	if err != nil {
		return err
	}
	need = append(append(need, back...), tr.extraGone(extra)...)
	late, err := tr.outOfDate(out)
	if err != nil {
		return err
	}
	need = append(need, late...)
	for _, x := range out.Appeals { // an approved letter about a short payment goes out here; core sends the others
		if x.Status != "approved_to_send" || slices.Contains(tr.Rec.Letters, x.ApprovalID) || denials[x.Subject].DenialID != "" {
			continue
		}
		if err := tr.mailAppeal(x.PayerID, x.ApprovalID, x.Letter, x.AmountCents); err != nil {
			return err
		}
		if tr.Rec.Disputed == nil {
			tr.Rec.Disputed = map[string]string{}
		}
		tr.Rec.Disputed[x.ApprovalID] = tr.t.Today
	}
	return tr.asks("money", need)
}

// daysForAppeal is how long we wait for a payer to answer a letter.
const daysForAppeal = 75

// disputing says whether we still argue with a payer about a payment it made.
func (tr *Trip) disputing(payer string, out *payments.Output) bool {
	for _, x := range out.Appeals {
		if x.PayerID != payer || slices.ContainsFunc(out.Denials, func(d payments.Denial) bool { return d.DenialID == x.Subject }) {
			continue
		}
		switch on := tr.Rec.Disputed[x.ApprovalID]; {
		case x.Status == "waiting_for_approval", x.Status == "approved_to_send" && on == "":
			return true
		case x.Status == "approved_to_send" && tr.t.Today < addDays(on, daysForAppeal):
			tr.wake(at(addDays(on, daysForAppeal)).Add(18 * time.Hour))
			return true
		}
	}
	return false
}

func (tr *Trip) mailAppeal(payer, id, letter string, cents int64) error {
	t := tr.t
	p := t.Agency.Payer(payer)
	no, err := tr.payerNumber(payer)
	if err != nil {
		return err
	}
	last, err := t.knownAs(tr.ID, payer)
	if err != nil {
		return err
	}
	ride, err := tr.whichRide(payer)
	if err != nil {
		return err
	}
	letter += ride
	tr.Rec.Letters, tr.Rec.LetterOn = append(tr.Rec.Letters, id), t.Today
	tr.wake(tr.t.Now.AddDate(0, 0, daysForAppeal))
	return joinErr(t.send("letter", id, tr.ID, parts.Letter{LetterID: id, Kind: "appeal", AgencyID: t.Agency.AgencyID, NPI: t.Agency.Billing.NPI, ClaimNumber: last, PayerID: p.OfficeAllyID, PayerClaim: no, AmountCents: cents, Text: letter}),
		tr.step("the program", "appeal.mailed", map[string]any{"payer": p.Name, "cents": cents}))
}

// gaveUp marks an answer we wrote ourselves, for a claim no payer ever took.
const gaveUp = "gave-up-"

// takeAppeal is a person's "appeal" in core. Payments drafted the letter from
// the records and wants a named person to approve it; that person just did.
func (tr *Trip) takeAppeal(q sendAsk, who string) (*sendAnswer, error) {
	t := tr.t
	list, err := t.filings("trip_id=$2 AND core_claim=$3 AND status IN ('accepted','crossed_over') AND answer IS NOT NULL", tr.ID, q.ClaimID)
	if err != nil {
		return nil, err
	}
	again := false
	if len(list) == 0 { // it went again since, with another ride of its day, and the letter goes with it
		if list, err = t.filings("trip_id=$2 AND core_claim=$3 AND filing_id<>core_claim AND status IN ('queued','in_file','sent','received','at_payer','accepted') AND answer IS NULL", tr.ID, q.ClaimID); err != nil {
			return nil, err
		}
		again = true
	}
	if len(list) == 0 {
		return refused("Claim %s is not with a payer.", q.ClaimID), nil
	}
	f := list[len(list)-1]
	var a Answer
	if again {
		a.Result = "denied"
	} else if len(f.Answer) == 0 || json.Unmarshal(f.Answer, &a) != nil || a.Result != "denied" {
		return refused("Claim %s was not denied.", q.ClaimID), nil
	}
	said, err := tr.answers(f.Payer)
	if err != nil {
		return nil, err
	}
	if len(said) == 0 && strings.HasPrefix(a.MessageID, gaveUp) { // we gave it up ourselves, so there is no decision to argue with
		return refused("%s never took this claim, so it has decided nothing. Nobody can appeal that.", t.Agency.Payer(f.Payer).Name), nil
	}
	in, err := t.payInput([]*Trip{tr})
	if err != nil {
		return nil, err
	}
	out, err := payments.Run(in)
	if err != nil {
		return nil, err
	}
	letter, cents, id := q.Letter, tr.charged(), "appeal-"+q.SendID
	for _, x := range out.Appeals {
		if x.PayerID != f.Payer || x.ApprovalID == "" || x.Letter == "" {
			continue
		}
		if p := t.Agency.Person(who); p != nil && p.Can("appeal") {
			tr.Rec.Decide = append(tr.Rec.Decide, payments.Decision{ApprovalID: x.ApprovalID, Decision: "approve", Person: who, Date: t.Today, AmountCents: x.AmountCents})
		}
		letter, cents = x.Letter+"\n"+q.Letter, x.AmountCents
	}
	if err := tr.mailAppeal(f.Payer, id, letter, cents); err != nil {
		return nil, err
	}
	if err := t.exec("UPDATE filings SET answer=NULL, heard=(SELECT count(DISTINCT body->>'answer_id') FROM postings WHERE agency_id=$1 AND trip_id=$3 AND payer_id=$4) WHERE agency_id=$1 AND filing_id=$2", t.Agency.AgencyID, f.ID, tr.ID, f.Payer); err != nil {
		return nil, err
	}
	tr.Rec.Money = true
	return &sendAnswer{Status: "accepted", Ref: id}, nil
}

// ---- the end ----

// finish closes a trip when core is done with it, nothing is owed, nothing is
// open and no question waits. Until then it says what is missing.
func (tr *Trip) finish(out *payments.Output) error {
	t, r := tr.t, &tr.Rec
	if r.CoreOutcome == "" || tr.Stage == Closed {
		return nil
	}
	now, err := tr.balances()
	if err != nil {
		return err
	}
	owed := now["owed"]
	if owed < 0 { // money came for a balance a person had already given up
		var gave int64
		if err := t.QueryRow(t.ctx, `SELECT coalesce(sum(e.cents),0)::bigint FROM entries e JOIN txns x USING (agency_id, txn_id)
			WHERE e.agency_id=$1 AND e.trip_id=$2 AND e.account='written_off' AND x.kind='write_off_by_person'`, t.Agency.AgencyID, tr.ID).Scan(&gave); err != nil {
			return err
		}
		if back := min(-owed, gave); back > 0 {
			if _, err := t.book(fmt.Sprintf("found:%s:%d", tr.Claim, tr.steps), tr.ID, "write_off_by_person", t.Today, "undone: a payer paid after all", entry{"written_off", -back}, entry{"owed", back}); err != nil {
				return err
			}
			if err := tr.step("the program", "write_off.undone", map[string]any{"cents": back}); err != nil {
				return err
			}
			owed += back
		}
	}
	if r.CoreOutcome == "closed_by_manager" && !r.Swept { // once: a claim made after a late answer counts
		r.Swept = true
		if err := t.exec("UPDATE filings SET status='given_up' WHERE agency_id=$1 AND trip_id=$2 AND status IN ('queued','sent','received','at_payer','accepted','refused','needs_person','crossed_over')", t.Agency.AgencyID, tr.ID); err != nil {
			return err
		}
	}
	if owed > 0 && r.CoreOutcome == "closed_by_manager" {
		// The manager gave up the money when closing the trip in core.
		if _, err := t.book("closed:"+tr.Claim+fmt.Sprintf(":%d", tr.steps), tr.ID, "write_off_by_person", t.Today, r.ClosedBy, entry{"written_off", owed}, entry{"owed", -owed}); err != nil {
			return err
		}
		if err := tr.step(r.ClosedBy, "written_off", map[string]any{"cents": owed}); err != nil {
			return err
		}
		if now, err = tr.balances(); err != nil {
			return err
		}
		owed = now["owed"]
	}
	if owed == 0 { // whatever was missing has turned up
		if err := tr.asks("rest", nil); err != nil {
			return err
		}
	}
	if out != nil && slices.ContainsFunc(out.State.Payments, func(p *payments.PaymentRecord) bool {
		return (p.Status == "waiting_for_deposit" || p.Status == "out_of_balance") && p.PaymentCents != 0
	}) {
		tr.wake(t.Now.AddDate(0, 0, daysForDeposit+1)) // the money itself is still on its way, or the bank has yet to put its amount right
		return nil
	}
	var open, live int
	if err := t.QueryRow(t.ctx, "SELECT count(*) FROM asks WHERE agency_id=$1 AND trip_id=$2 AND closed_at IS NULL AND subject NOT LIKE 'duty:%'", t.Agency.AgencyID, tr.ID).Scan(&open); err != nil {
		return err
	}
	if err := t.QueryRow(t.ctx, "SELECT count(*) FROM filings WHERE agency_id=$1 AND trip_id=$2 AND status IN ('queued','in_file','sent','received','at_payer','accepted','refused','needs_person','crossed_over') AND answer IS NULL", t.Agency.AgencyID, tr.ID).Scan(&live); err != nil {
		return err
	}
	if owed != 0 && r.BillEnd == "open" { // patient billing has our new amount and is working it
		tr.wake(t.Now.AddDate(0, 0, 30))
		return nil
	}
	if owed > 0 && r.LetterOn != "" && t.Today < addDays(r.LetterOn, daysForAppeal) { // a payer may still answer our letter
		tr.wake(at(addDays(r.LetterOn, daysForAppeal)).Add(18 * time.Hour))
		return nil
	}
	if owed != 0 && open == 0 && live == 0 && out != nil {
		// Core and patient billing say nobody else pays, and the books disagree.
		q := ask{Code: "balance_left", Subject: tr.Claim, Why: "Everyone is done with this trip (" + strings.ReplaceAll(r.CoreOutcome, "_", " ") + ") and " + Dollars(owed) + " is still on the books.", Cents: owed, Actions: []string{"write_off"}}
		if x, err := tr.twiceReturned(owed); err != nil {
			return err
		} else if x != nil {
			q = x.ask(tr, tr.Claim, owed)
		}
		return tr.asks("rest", []ask{q})
	}
	if owed != 0 || open > 0 || live > 0 || len(r.Decide) > 0 {
		tr.wake(t.Now.AddDate(0, 0, 7))
		return nil
	}
	outcome := map[string]string{"nobody_transported": "nobody_transported", "duplicate": "duplicate"}[r.CoreOutcome]
	switch {
	case outcome != "":
	case len(r.Lines) == 0:
		outcome = "not_billed"
	case now["collections"] > 0:
		outcome = "collections"
	case now["written_off"] == tr.charged():
		outcome = "written_off"
	case now["written_off"] > 0:
		outcome = "paid_in_part"
	default:
		outcome = "paid"
	}
	return tr.close(outcome, "")
}

// crossed is a refund of ours and money the same payer kept back, for one mistake.
type crossed struct {
	Payer, On, KeptOn string
	Sent, Kept        int64
}

// twiceReturned finds out whether what is left on the books is money that a payer
// got back twice: by our refund, and by keeping it from a later payment.
func (tr *Trip) twiceReturned(owed int64) (*crossed, error) {
	if owed <= 0 {
		return nil, nil
	}
	var x crossed
	ok, err := tr.t.one(`WITH b AS (SELECT x.kind, x.memo, x.date, e.cents FROM entries e JOIN txns x USING (agency_id, txn_id) WHERE e.agency_id=$1 AND e.trip_id=$2 AND e.account='owed'),
		s AS (SELECT memo, min(date) AS day, sum(cents)::bigint AS cents FROM b WHERE kind='refund_to_payer' GROUP BY memo HAVING sum(cents) > 0)
		SELECT s.memo, s.day::text, s.cents, k.day::text, k.cents FROM s, LATERAL (SELECT max(date) AS day, sum(cents)::bigint AS cents FROM b WHERE kind='payer_payment' AND b.cents > 0 AND b.date >= s.day) k
		WHERE k.cents >= $3 AND s.cents >= $3 LIMIT 1`, []any{tr.t.Agency.AgencyID, tr.ID, owed}, &x.Payer, &x.On, &x.Sent, &x.KeptOn, &x.Kept)
	if err != nil || !ok || tr.t.Agency.Payer(x.Payer) == nil {
		return nil, err
	}
	return &x, nil
}

// billAgain sends patient billing a new balance when a payer changed its answer
// after the patient was billed. Patient billing then asks for more, or offers a refund.
func (tr *Trip) billAgain(out *payments.Output) (bool, error) {
	t, r := tr.t, &tr.Rec
	if len(r.Bill) == 0 || r.CoreOutcome == "closed_by_manager" || tr.Stage == Closed {
		return false, nil // the patient has no bill, or a person ended the matter
	}
	if !slices.Contains([]string{"bill_patient", "refund_review", "done"}, out.Claims[0].Next) {
		return false, nil // a payer still has a say in what the patient owes
	}
	for _, p := range out.State.Payments {
		if p.Status == "waiting_for_deposit" && p.PaymentCents != 0 {
			return false, nil
		}
	}
	list, err := t.filings("trip_id=$2 AND status IN ('queued','in_file','sent','received','at_payer','accepted','refused','needs_person','crossed_over') AND answer IS NULL", tr.ID)
	if err != nil || len(list) > 0 {
		return false, err
	}
	now, err := tr.balances()
	if err != nil {
		return false, err
	}
	var b map[string]any
	if err := json.Unmarshal(r.Bill, &b); err != nil {
		return false, err
	}
	m, _ := b["amounts"].(map[string]any)
	was, _ := m["patient_responsibility_cents"].(float64)
	owes := patientShare(b, &out.Claims[0])
	paid, charge := now["payer_cash_due"]+now["bank"], tr.charged()
	if int64(was) == owes || paid < 0 || charge-paid-owes < 0 {
		return false, nil
	}
	r.Bills++
	b["message_id"], b["as_of"] = fmt.Sprintf("books-%s-%d", sum(t.Agency.AgencyID, tr.ID), r.Bills), t.Today
	b["amounts"] = map[string]any{"charge_cents": charge, "insurance_paid_cents": paid, "adjustment_cents": charge - paid - owes, "deductible_cents": 0, "coinsurance_cents": owes, "copay_cents": 0, "patient_responsibility_cents": owes}
	r.Bill, r.BillEnd = mustJSON(b), "open"
	tr.wake(t.Now.AddDate(0, 0, 30))
	return true, joinErr(t.send("patient_bill", fmt.Sprint(b["message_id"]), tr.ID, b), tr.step("payments", "patient.billed_again", map[string]any{"was_cents": int64(was), "cents": owes}))
}

func (tr *Trip) close(outcome, why string) error {
	tr.Stage, tr.Outcome, tr.Wake = Closed, outcome, nil
	tr.Rec.Changed, tr.Rec.Money = false, false
	if err := tr.step("the program", "closed", map[string]any{"outcome": outcome, "why": why}); err != nil {
		return err
	}
	return tr.save()
}

func at(day string) time.Time { d, _ := time.Parse(time.DateOnly, day); return d }
