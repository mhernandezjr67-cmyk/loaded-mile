package desk

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

// DisputeReasons are what facilities say.
var DisputeReasons = map[string]string{"not_our_patient": "Not our patient", "stay_not_covered": "Medicare Part A was not paying for the stay", "not_ordered": "We did not order the ride",
	"insurance_pays": "Insurance should pay", "wrong_price": "Wrong price, level or miles", "already_paid": "Already paid", "duplicate": "Billed twice", "other": "Something else"}

// Pick says what a payment is for: one invoice, or one line of it. Cents 0 means as much as is open.
type Pick struct {
	Invoice  int64  `json:"invoice"`
	ChargeID string `json:"charge_id"`
	Cents    int64  `json:"amount_cents"`
}

// lockMoney keeps two people from moving one facility's money at the same time.
func (t *Tx) lockMoney(facility string) error {
	var ok bool
	found, err := t.one("SELECT true FROM facilities WHERE agency_id=$1 AND facility_id=$2 FOR NO KEY UPDATE", []any{t.Agency.ID, facility}, &ok)
	if err == nil && !found {
		return ErrNotFound
	}
	return err
}

func (t *Tx) apply(payment, charge string, cents int64, day string) error {
	return t.exec("INSERT INTO applied (agency_id, payment_id, charge_id, cents, on_date) VALUES ($1,$2,$3,$4,$5)", t.Agency.ID, payment, charge, cents, day)
}

// Pay writes down money from a facility and puts it on the lines it is for. Without picks it
// is matched only when one answer fits exactly; otherwise it waits for a person.
func (s *Service) Pay(ctx context.Context, w *Who, agency, facility, day string, cents int64, reference string, picks []Pick) (id string, left int64, err error) {
	if err := w.can(agency, Work); err != nil {
		return "", 0, err
	}
	if reference = strings.TrimSpace(reference); reference == "" || len(reference) > 80 {
		return "", 0, bad("reference_missing", "Add the check number or transfer reference.")
	}
	if cents < 1 || cents > 1e11 {
		return "", 0, bad("bad_amount", "The payment must be more than $0.")
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		if err := t.lockMoney(facility); err != nil {
			return err
		}
		if !goodDay(day) || day > t.Today || day < addDays(t.Today, -400) {
			return bad("bad_date", "The day must be today or before, and within the last year.")
		}
		id = newID("pay")
		tag, err := t.Exec(ctx, "INSERT INTO payments (agency_id, payment_id, facility_id, on_date, cents, reference, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING", agency, id, facility, day, cents, reference, w.Name, t.Now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return clash("already_recorded", "A payment with that reference is already written down for this facility.")
		}
		if len(picks) == 0 {
			if picks, err = t.match(facility, cents); err != nil {
				return err
			}
		}
		if left, err = t.spread(id, facility, day, cents, picks); err != nil {
			return err
		}
		return t.log(w.Name, "payment.recorded", id, map[string]any{"facility_id": facility, "amount_cents": cents, "reference": reference, "not_matched_cents": left})
	})
	return
}

// match finds the only invoice, or the only set of all invoices, whose open amount is exactly the payment.
func (t *Tx) match(facility string, cents int64) ([]Pick, error) {
	l, err := t.invoices("AND facility_id=$2 AND number IS NOT NULL ORDER BY number", facility)
	if err != nil {
		return nil, err
	}
	var fit, all []Pick
	var sum int64
	for _, i := range l {
		undisputed := i.Open - i.Disputed
		if i.Open > 0 && (i.Open == cents || undisputed == cents) {
			fit = append(fit, Pick{Invoice: i.Number})
		}
		if undisputed > 0 {
			sum += undisputed
			all = append(all, Pick{Invoice: i.Number})
		}
	}
	switch {
	case len(fit) == 1:
		return fit, nil
	case len(fit) == 0 && sum == cents:
		return all, nil
	}
	return nil, nil
}

// spread puts money on lines, oldest trip first, and undisputed lines before disputed ones.
func (t *Tx) spread(payment, facility, day string, cents int64, picks []Pick) (left int64, err error) {
	left = cents
	for _, p := range picks {
		if left == 0 {
			break
		}
		var l []Charge
		if p.ChargeID != "" {
			l, err = t.charges("AND c.facility_id=$2 AND c.charge_id=$3 AND EXISTS (SELECT 1 FROM invoices i WHERE i.agency_id=c.agency_id AND i.invoice_id=c.invoice_id AND i.number IS NOT NULL)", facility, p.ChargeID)
		} else {
			l, err = t.charges("AND c.facility_id=$2 AND c.invoice_id=(SELECT invoice_id FROM invoices WHERE agency_id=$1 AND number=$3) ORDER BY c.service_date, c.trip_id, c.charge_id", facility, p.Invoice)
			slices.SortStableFunc(l, func(a, b Charge) int { return cmp.Compare(min(len(a.Dispute), 1), min(len(b.Dispute), 1)) })
		}
		if err != nil {
			return 0, err
		}
		if len(l) == 0 {
			return 0, bad("bad_pick", "There is no such invoice or line for this facility.")
		}
		room := left
		if p.Cents > 0 {
			room = min(room, p.Cents)
		}
		for _, c := range l {
			n := min(room, c.Open())
			if p.ChargeID != "" && p.Cents > c.Open() {
				return 0, bad("bad_amount", "Only %s is open on the trip of %s.", Dollars(c.Open()), c.Patient)
			}
			if n <= 0 {
				continue
			}
			if err := t.apply(payment, c.ID, n, day); err != nil {
				return 0, err
			}
			room -= n
			left -= n
		}
	}
	return left, nil
}

// unmatched is what is left of a payment after what was applied, returned or refunded.
func (t *Tx) unmatched(payment string) (facility, day string, left int64, err error) {
	ok, err := t.one(`SELECT p.facility_id, p.on_date::text, (p.cents + (SELECT coalesce(sum(u.cents),0) FROM payments u WHERE u.agency_id=p.agency_id AND u.undoes=p.payment_id)
		- (SELECT coalesce(sum(a.cents),0) FROM applied a WHERE a.agency_id=p.agency_id AND a.payment_id=p.payment_id))::bigint FROM payments p WHERE p.agency_id=$1 AND p.payment_id=$2 AND p.undoes=''`, []any{t.Agency.ID, payment}, &facility, &day, &left)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return
}

// Match puts the rest of a payment on invoices or lines a person picked.
func (s *Service) Match(ctx context.Context, w *Who, agency, payment string, picks []Pick) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		facility, _, _, err := t.unmatched(payment)
		if err != nil {
			return err
		}
		if err := t.lockMoney(facility); err != nil {
			return err
		}
		_, day, left, err := t.unmatched(payment)
		if err != nil {
			return err
		}
		if left <= 0 || len(picks) == 0 {
			return clash("nothing_left", "Nothing of this payment is left to match.")
		}
		rest, err := t.spread(payment, facility, day, left, picks)
		if err != nil {
			return err
		}
		if rest == left {
			return clash("nothing_open", "Nothing is open on what you picked.")
		}
		return t.log(w.Name, "payment.matched", payment, map[string]any{"picks": picks, "amount_cents": left - rest})
	})
}

// Return undoes a payment the bank sent back. Every line it paid is open again.
func (s *Service) Return(ctx context.Context, w *Who, agency, payment, why string) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	if len(strings.TrimSpace(why)) < 5 {
		return bad("reason_missing", "Say what the bank said.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		facility, _, _, err := t.unmatched(payment)
		if err != nil {
			return err
		}
		if err := t.lockMoney(facility); err != nil {
			return err
		}
		var cents int64
		var gone bool
		if _, err := t.one("SELECT cents, EXISTS (SELECT 1 FROM payments u WHERE u.agency_id=$1 AND u.undoes=$2) FROM payments WHERE agency_id=$1 AND payment_id=$2", []any{agency, payment}, &cents, &gone); err != nil {
			return err
		}
		if gone {
			return clash("already_returned", "This payment was already returned or refunded.")
		}
		if err := t.exec("INSERT INTO payments (agency_id, payment_id, facility_id, on_date, cents, reference, undoes, why, by_whom, at) VALUES ($1,$2,$3,$4,$5,'returned',$6,$7,$8,$9)", agency, newID("pay"), facility, t.Today, -cents, payment, why, w.Name, t.Now); err != nil {
			return err
		}
		// Taken off on the day it was put on: money that never came did not stop any interest.
		if err := t.exec("INSERT INTO applied (agency_id, payment_id, charge_id, cents, on_date) SELECT agency_id, payment_id, charge_id, -sum(cents), on_date FROM applied WHERE agency_id=$1 AND payment_id=$2 GROUP BY 1,2,3,5 HAVING sum(cents) <> 0 ORDER BY charge_id, on_date", agency, payment); err != nil {
			return err
		}
		return t.log(w.Name, "payment.returned", payment, map[string]string{"why": why})
	})
}

// Refund sends money back that no line needs.
func (s *Service) Refund(ctx context.Context, w *Who, agency, payment string, cents int64, reference string) error {
	if err := w.can(agency, Approve); err != nil {
		return err
	}
	if strings.TrimSpace(reference) == "" {
		return bad("reference_missing", "Add the check number or transfer reference of the refund.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		facility, _, _, err := t.unmatched(payment)
		if err != nil {
			return err
		}
		if err := t.lockMoney(facility); err != nil {
			return err
		}
		_, _, left, err := t.unmatched(payment)
		if err != nil {
			return err
		}
		if cents < 1 || cents > left {
			return bad("bad_amount", "Only %s of this payment is not matched to a trip.", Dollars(left))
		}
		if err := t.exec("INSERT INTO payments (agency_id, payment_id, facility_id, on_date, cents, reference, undoes, why, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,'refund',$8,$9)", agency, newID("pay"), facility, t.Today, -cents, reference, payment, w.Name, t.Now); err != nil {
			return err
		}
		return t.log(w.Name, "payment.refunded", payment, map[string]any{"amount_cents": cents, "reference": reference})
	})
}

// sent finds a line on an invoice that has gone out, and locks its facility's money.
func (t *Tx) sent(charge string) (*Charge, error) {
	find := func() (*Charge, error) {
		l, err := t.charges("AND c.charge_id=$2 AND EXISTS (SELECT 1 FROM invoices i WHERE i.agency_id=c.agency_id AND i.invoice_id=c.invoice_id AND i.number IS NOT NULL)", charge)
		if err == nil && len(l) == 0 {
			err = ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		return &l[0], nil
	}
	c, err := find()
	if err != nil {
		return nil, err
	}
	if c.TripID != "" { // the trip first, as everywhere, so two people cannot wait for each other
		if err := t.exec("SELECT 1 FROM trips WHERE agency_id=$1 AND trip_id=$2 FOR UPDATE", t.Agency.ID, c.TripID); err != nil {
			return nil, err
		}
	}
	if err := t.lockMoney(c.FacilityID); err != nil {
		return nil, err
	}
	return find()
}

// Dispute writes down that a facility does not agree with a line. Reminders and interest stop for it.
func (s *Service) Dispute(ctx context.Context, w *Who, agency, charge, reason, says, day string) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	if DisputeReasons[reason] == "" || len(says) < 5 || len(says) > 1000 {
		return bad("reason_missing", "Pick a reason and write what the facility said.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		c, err := t.sent(charge)
		if err != nil {
			return err
		}
		switch {
		case c.Dispute != "":
			return clash("already_open", "This line is already in dispute.")
		case c.Cents == c.Credited:
			return clash("credited", "This line was credited in full.")
		case !goodDay(day) || day > t.Today:
			return bad("bad_date", "The day must be today or before.")
		}
		id := newID("dsp")
		if err := t.exec("INSERT INTO disputes (agency_id, dispute_id, charge_id, reason, says, opened_on, opened_by) VALUES ($1,$2,$3,$4,$5,$6,$7)", agency, id, charge, reason, says, day, w.Name); err != nil {
			return err
		}
		return t.log(w.Name, "dispute.opened", charge, map[string]string{"reason": reason, "says": says})
	})
}

// Stand closes a dispute: the line is owed as billed, and interest counts from the first day.
func (s *Service) Stand(ctx context.Context, w *Who, agency, charge, note string) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	if len(note) < 5 || len(note) > 1000 {
		return bad("reason_missing", "Say what shows that the bill is right. The facility will read it.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		c, err := t.sent(charge)
		if err != nil {
			return err
		}
		if c.Dispute == "" {
			return clash("not_open", "This line is not in dispute.")
		}
		var waiting bool
		if _, err := t.one("SELECT EXISTS (SELECT 1 FROM credits WHERE agency_id=$1 AND charge_id=$2 AND number IS NULL AND dropped_at IS NULL)", []any{agency, charge}, &waiting); err != nil {
			return err
		}
		if waiting {
			return clash("credit_waits", "A credit for this line waits for approval. Drop it first.")
		}
		if err := t.exec("UPDATE disputes SET outcome='stands', note=$3, closed_on=$4, closed_by=$5 WHERE agency_id=$1 AND dispute_id=$2", agency, c.Dispute, note, t.Today, w.Name); err != nil {
			return err
		}
		if err := t.tell("dispute-"+c.Dispute, "dispute.closed", map[string]any{"charge_id": charge, "trip_id": c.TripID, "facility_id": c.FacilityID, "outcome": "stands", "note": note}); err != nil {
			return err
		}
		return t.log(w.Name, "dispute.stands", charge, map[string]string{"note": note})
	})
}

// Ways to credit a line.
const (
	Reduce  = "reduce"  // it was too much
	Release = "release" // the facility never owed it
	Replace = "replace" // take it back, and bill it again as the trip stands now
)

// Credit drafts a credit for a line. Someone else approves it.
func (s *Service) Credit(ctx context.Context, w *Who, agency, charge, way string, cents int64, why string) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	if len(why) < 5 || len(why) > 1000 {
		return bad("reason_missing", "Say what the credit is for. The facility will read it.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		c, err := t.sent(charge)
		if err != nil {
			return err
		}
		var waiting bool
		if _, err := t.one("SELECT EXISTS (SELECT 1 FROM credits WHERE agency_id=$1 AND charge_id=$2 AND number IS NULL AND dropped_at IS NULL)", []any{agency, charge}, &waiting); err != nil {
			return err
		}
		left := c.Cents - c.Credited
		switch {
		case waiting:
			return clash("credit_waits", "A credit for this line already waits for approval.")
		case !oneOf(way, Reduce, Release, Replace):
			return bad("bad_way", "Pick what kind of credit it is.")
		case way != Reduce && c.Kind != "trip":
			return bad("bad_way", "Interest can only be reduced.")
		case way != Reduce:
			cents = left
		}
		if cents < 1 || cents > left || way == Reduce && c.Kind == "trip" && cents == left {
			return bad("bad_amount", "The credit must be more than $0 and less than %s. To take back all of it, say that the facility never owed it.", Dollars(left))
		}
		id := newID("crd")
		if err := t.exec("INSERT INTO credits (agency_id, credit_id, charge_id, dispute_id, cents, why, release, made_by, made_by_name, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)",
			agency, id, charge, c.Dispute, cents, way+"|"+why, way != Reduce, w.ID, w.Name, t.Now); err != nil {
			return err
		}
		return t.log(w.Name, "credit.drafted", charge, map[string]any{"way": way, "amount_cents": cents, "why": why})
	})
}

// DecideCredit approves a credit someone else wrote, or drops it.
func (s *Service) DecideCredit(ctx context.Context, w *Who, agency, id string, yes bool) error {
	if err := w.can(agency, Approve); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		var charge, maker, why string
		var cents int64
		var number int64
		if yes { // the counter first, as in Send
			if _, err := t.one("SELECT last_number+1 FROM agencies WHERE agency_id=$1 FOR NO KEY UPDATE", []any{agency}, &number); err != nil {
				return err
			}
		}
		const find = "SELECT charge_id, made_by, why, cents FROM credits WHERE agency_id=$1 AND credit_id=$2 AND number IS NULL AND dropped_at IS NULL"
		ok, err := t.one(find, []any{agency, id}, &charge, &maker, &why, &cents)
		if err != nil {
			return err
		}
		if !ok {
			return clash("already_decided", "This credit is already approved or dropped.")
		}
		c, err := t.sent(charge)
		if err != nil {
			return err
		}
		if ok, err = t.one(find+" FOR UPDATE", []any{agency, id}, &charge, &maker, &why, &cents); err != nil {
			return err
		}
		if !ok {
			return clash("already_decided", "This credit is already approved or dropped.")
		}
		if !yes {
			if err := t.exec("UPDATE credits SET dropped_at=$3 WHERE agency_id=$1 AND credit_id=$2", agency, id, t.Now); err != nil {
				return err
			}
			return t.log(w.Name, "credit.dropped", charge, nil)
		}
		if maker == w.ID {
			return clash("second_person", "Someone else has to approve a credit you wrote.")
		}
		way, words, _ := strings.Cut(why, "|")
		if err := t.exec("UPDATE credits SET number=$3, issued_on=$4, approved_by=$5 WHERE agency_id=$1 AND credit_id=$2", agency, id, number, t.Today, w.ID); err != nil {
			return err
		}
		if err := t.exec("UPDATE agencies SET last_number=$2 WHERE agency_id=$1", agency, number); err != nil {
			return err
		}
		// What was paid beyond the new amount is free again, newest payment first.
		if over := c.Paid - (c.Cents - c.Credited - cents); over > 0 {
			l, err := rowsOf[struct {
				Payment string
				Cents   int64
				Day     string
			}](t, "SELECT payment_id, sum(cents)::bigint, max(on_date)::text FROM applied WHERE agency_id=$1 AND charge_id=$2 GROUP BY 1 HAVING sum(cents) > 0 ORDER BY max(seq) DESC", agency, charge)
			if err != nil {
				return err
			}
			for _, p := range l {
				if n := min(over, p.Cents); n > 0 {
					if err := t.apply(p.Payment, charge, -n, p.Day); err != nil {
						return err
					}
					over -= n
				}
			}
		}
		outcome := "reduced"
		if way != Reduce {
			outcome = "released"
			if err := t.exec("UPDATE charges SET released=true WHERE agency_id=$1 AND charge_id=$2", agency, charge); err != nil {
				return err
			}
		}
		if c.Dispute != "" {
			if err := t.exec("UPDATE disputes SET outcome=$3, note=$4, closed_on=$5, closed_by=$6 WHERE agency_id=$1 AND dispute_id=$2", agency, c.Dispute, outcome, words, t.Today, w.Name); err != nil {
				return err
			}
		}
		if way == Release {
			var by string
			if _, err := t.one("SELECT made_by_name FROM credits WHERE agency_id=$1 AND credit_id=$2", []any{agency, id}, &by); err != nil {
				return err
			}
			if err := t.exec(`INSERT INTO answers VALUES ($1,$2,'released',$3,$4,$5,$6) ON CONFLICT (agency_id, trip_id, field) DO UPDATE SET value=excluded.value, why=excluded.why, by_whom=excluded.by_whom, at=excluded.at`,
				agency, c.TripID, mustJSON(released{c.FacilityID, words, by}), words, by, t.Now); err != nil {
				return err
			}
		}
		if c.TripID != "" {
			if _, err := t.settle(c.TripID); err != nil {
				return err
			}
		}
		if err := t.tell("credit-"+fmt.Sprint(number), "credit.issued", map[string]any{"number": number, "charge_id": charge, "trip_id": c.TripID, "facility_id": c.FacilityID, "amount_cents": cents, "why": words, "patient": c.Patient, "service_date": c.ServiceDate}); err != nil {
			return err
		}
		return t.log(w.Name, "credit.approved", charge, map[string]int64{"number": number, "amount_cents": cents})
	})
}
