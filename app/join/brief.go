package join

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/learning"
)

// brief asks the learning part for its morning page. That part only advises: it
// never holds, sends or changes a claim, and nothing here acts on what it says.
func (a *App) brief(ctx context.Context, agency string) (int, error) {
	did := 0
	return did, a.In(ctx, agency, func(t *Tx) error {
		did = 0
		last, err := t.cursor("brief")
		if err != nil {
			return err
		}
		if last != "" && t.Today < addDays(last, a.BriefDays) || a.BriefDays <= 0 {
			return nil
		}
		b, err := t.book4learning()
		if err != nil {
			return err
		}
		if err := b.Prepare(); err != nil {
			return fmt.Errorf("learning does not take our records: %w", err)
		}
		var pred *learning.Predictions
		if m, err := learning.Train(b); err == nil { // too little history is not a problem
			p := m.Predict(b)
			pred = &p
		}
		for _, x := range learning.DailyBriefs(b, learning.FindLost(b), pred, &learning.RuleBook{}) {
			if err := t.exec("INSERT INTO briefs (agency_id, date, body) VALUES ($1,$2,$3) ON CONFLICT (agency_id, date) DO UPDATE SET body=excluded.body", agency, t.Today, mustJSON(x)); err != nil {
				return err
			}
		}
		did++
		return t.setCursor("brief", t.Today)
	})
}

var learningKinds = map[string]string{engine.Medicare: "medicare", engine.MedicareAdvantage: "medicare_advantage", engine.TexasMedicaid: "medicaid", engine.OtherMedicaid: "medicaid", engine.AutoNoFault: "auto", engine.Liability: "auto"}

// book4learning writes the last half year the way learning reads it: numbers and
// codes only, never a name, a birth date or a member number.
func (t *Tx) book4learning() (*learning.Book, error) {
	a := t.Agency
	b := &learning.Book{MadeUp: t.a.Setup.MadeUp, AsOf: t.Today, Agencies: []learning.Agency{{AgencyID: a.AgencyID, Name: a.Billing.Name}},
		Payers: []learning.Payer{{PayerID: "SELF", Name: "Self pay", Kind: "self_pay"}}}
	for _, p := range a.Payers {
		kind := learningKinds[p.Kind]
		if kind == "" {
			kind = "commercial"
		}
		b.Payers = append(b.Payers, learning.Payer{PayerID: p.PayerID, Name: p.Name, Kind: kind, FilingLimitDays: p.FilingDays, AppealLimitDays: p.AppealDays})
	}
	rows, err := t.Query(t.ctx, `SELECT trip_id, service_date::text, record->'lines', record->'order', coalesce((record->>'emergency')::bool,false), record->'rates', outcome, created_at
		FROM trips WHERE agency_id=$1 AND service_date > $2::date - 180 AND record->'chart' IS NOT NULL ORDER BY trip_id`, a.AgencyID, t.Today)
	if err != nil {
		return nil, err
	}
	known := map[string]int64{}
	for rows.Next() {
		x := learning.Trip{AgencyID: a.AgencyID, PayerID: "SELF", CrewID: "not given"}
		var lines, order, rates []byte
		var outcome string
		var made time.Time
		if err := rows.Scan(&x.TripID, &x.ServiceDate, &lines, &order, &x.Emergency, &rates, &outcome, &made); err != nil {
			rows.Close()
			return nil, err
		}
		done := max(made.Format(time.DateOnly), x.ServiceDate)
		x.ChartDoneOn = &done
		var ls []struct {
			Code  string   `json:"code"`
			Mods  []string `json:"modifiers"`
			Units int64    `json:"units_tenths"`
			Cents int64    `json:"charge_cents"`
		}
		var ids []string
		json.Unmarshal(lines, &ls)  //nolint:errcheck // a trip that was never coded has none
		json.Unmarshal(order, &ids) //nolint:errcheck // a trip nobody covers has none
		if len(ids) > 0 {
			x.PayerID = ids[0]
		}
		for _, l := range ls {
			if l.Code == "A0425" {
				x.MilesTenths = int(l.Units)
			} else {
				x.BaseCode = l.Code
				if len(l.Mods) > 0 && len(l.Mods[0]) == 2 {
					x.Origin, x.Destination = l.Mods[0][:1], l.Mods[0][1:]
				}
			}
			known[x.TripID] += l.Cents
		}
		if len(ls) == 0 && outcome != "" {
			x.NotBillableReason = outcome
		}
		b.Trips = append(b.Trips, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	list, err := t.filings("status <> 'replaced' AND trip_id IN (SELECT trip_id FROM trips WHERE agency_id=$1 AND service_date > $2::date - 180 AND record->'chart' IS NOT NULL)", t.Today)
	if err != nil {
		return nil, err
	}
	for _, f := range list {
		c := learning.Claim{ClaimID: f.ID, TripID: f.Trip, AgencyID: a.AgencyID, PayerID: f.Payer, CreatedOn: t.Today, ChargeCents: known[f.Trip],
			Facts: learning.Facts{Authorization: "not_needed", Certification: "not_needed", Signature: "on_file", Eligibility: "active", PickupAddress: "complete", RunReport: "attached"}}
		if f.SentOn != "" {
			c.SentOn, c.CreatedOn = &f.SentOn, f.SentOn
		}
		b.Claims = append(b.Claims, c)
		var ans Answer
		if len(f.Answer) == 0 || json.Unmarshal(f.Answer, &ans) != nil {
			continue
		}
		if ans.Result == "paid" {
			b.Payments = append(b.Payments, learning.Payment{PaymentID: "pay-" + f.ID, ClaimID: f.ID, TripID: f.Trip, AgencyID: a.AgencyID, PaidOn: ans.AnsweredOn, PaidCents: ans.Paid,
				AllowedCents: ans.Paid + ans.Deductible + ans.Coinsurance + ans.Copay, PatientCents: ans.Deductible + ans.Coinsurance + ans.Copay})
		} else {
			b.Denials = append(b.Denials, learning.Denial{DenialID: "den-" + f.ID, ClaimID: f.ID, TripID: f.Trip, AgencyID: a.AgencyID, DeniedOn: ans.AnsweredOn, ReasonCode: firstCode(ans.DenialText), AmountCents: known[f.Trip]})
		}
	}
	return b, nil
}

func firstCode(s string) string {
	for i, r := range s {
		if r == '.' || r == ',' {
			return s[:i]
		}
	}
	return s
}

// hand delivers one saved message.
func (a *App) hand(ctx context.Context, agency, kind, trip string, body []byte) error {
	switch kind {
	case "core_trip":
		return a.Core.Give(ctx, agency, body)
	case "letter":
		var l parts.Letter
		if err := json.Unmarshal(body, &l); err != nil {
			return err
		}
		return a.Post.Send(ctx, l)
	case "compliance_sent":
		var m sentClaim
		if err := json.Unmarshal(body, &m); err != nil {
			return err
		}
		return a.Guard.Sent(m.Today, m.Claim)
	case "compliance_done":
		var m struct {
			ClaimID string `json:"claim_id"`
			Date    string `json:"date"`
			Outcome string `json:"outcome"`
			Paid    int64  `json:"paid_cents"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			return err
		}
		return a.Guard.Finished(agency, m.ClaimID, m.Date, m.Outcome, m.Paid)
	case "compliance_extra":
		var x parts.Extra
		if err := json.Unmarshal(body, &x); err != nil {
			return err
		}
		return a.Guard.Extra(&x)
	case "patient_bill":
		if _, err := a.Patients.Bill(ctx, agency, body); err != nil {
			return err
		}
		raw, err := a.Patients.Status(ctx, agency, trip)
		if err != nil {
			return err
		}
		var st struct {
			Status  string `json:"status"`
			Balance int64  `json:"balance_cents"` // below zero: a refund to the patient waits for its approver
		}
		if err := json.Unmarshal(raw, &st); err != nil || st.Balance < 0 || st.Status != "not_billable" && st.Status != "collections" {
			return err
		}
		var b struct {
			MessageID string `json:"message_id"`
		}
		if err := json.Unmarshal(body, &b); err != nil {
			return err
		}
		return a.In(ctx, agency, func(t *Tx) error { // the law says no: what is left is ours to settle
			tr, err := t.trip(trip)
			if err != nil {
				return err
			}
			if st.Status == "collections" { // the collector now looks for the new amount
				now, err := tr.balances()
				if err != nil {
					return err
				}
				if _, err := t.book("collections:"+b.MessageID, tr.ID, "collections_changed", t.Today, "", entry{"collections", now["owed"]}, entry{"owed", -now["owed"]}); err != nil {
					return err
				}
			}
			tr.Rec.BillEnd, tr.Rec.Money = st.Status, true
			tr.wake(t.Now)
			return tr.save()
		})
	case "dispatch_claim":
		var m map[string]string
		if err := json.Unmarshal(body, &m); err != nil {
			return err
		}
		booked := false
		if err := a.In(ctx, agency, func(t *Tx) error {
			_, err := t.one("SELECT record->'booking' IS NOT NULL FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{agency, trip}, &booked)
			return err
		}); err != nil || !booked || a.Bookings == nil {
			return err
		}
		return a.Bookings.SetClaim(ctx, agency, trip, m["claim_id"])
	}
	return fmt.Errorf("no such kind of message %q", kind)
}
