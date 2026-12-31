package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"loadedmile/accidents/internal/pays"
)

func unjson(b []byte, to any) error { return json.Unmarshal(b, to) }

// Answer is something a person found out.
type Answer struct {
	Field string          `json:"field"`
	Value json.RawMessage `json:"value"`
	Why   string          `json:"why"`
}

// TripFields are answered for one trip; every other answer is about the accident.
var TripFields = []string{"happened", "date"}

func checkAnswer(a *Answer, today string) error {
	no := func(s string) error { return bad("bad_answer", "%s", s) }
	if err := reason(a.Why); err != nil {
		return err
	}
	var s string
	pick := func(list ...string) error {
		if json.Unmarshal(a.Value, &s) != nil || !slices.Contains(list, s) {
			return no("Pick one of the answers.")
		}
		return nil
	}
	switch a.Field {
	case "happened", "at_work", "suit", "stop_waiting", "nobody_else":
		return pick("yes", "no")
	case "kind":
		return pick(pays.Kinds...)
	case "place":
		return pick(pays.Places...)
	case "role":
		return pick(pays.Roles...)
	case "fault":
		return pick(pays.Faults...)
	case "choice":
		return pick("medicare", "keep_claim")
	case "date", "settled_on":
		if json.Unmarshal(a.Value, &s) != nil || !goodDay(s) || s > today {
			return no("Give a day that is not in the future.")
		}
	case "time":
		if json.Unmarshal(a.Value, &s) != nil || s == "" || !goodTime(s) {
			return no("Give the time as HH:MM.")
		}
	case "county", "other_name", "employer":
		if json.Unmarshal(a.Value, &s) != nil || strings.TrimSpace(s) == "" || !short(200, s) {
			return no("Write a name of at most 200 letters.")
		}
	case "comp", "auto", "liable", "attorney":
		c := pays.Cover{}
		d := json.NewDecoder(bytes.NewReader(a.Value))
		d.DisallowUnknownFields()
		if d.Decode(&c) != nil || c.Has == "" || !goodCover(&c) {
			return no("Say yes, no, or that nobody could find out.")
		}
		if c.Has == "yes" && strings.TrimSpace(c.Name) == "" {
			return no("Give the name.")
		}
		a.Value = mustJSON(c)
	default:
		return no("There is no question by that name.")
	}
	return nil
}

func (t *Tx) say(who, about string, a Answer) error {
	if err := t.exec("INSERT INTO answers VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (agency_id, about, field) DO UPDATE SET value=excluded.value, why=excluded.why, by_whom=excluded.by_whom, at=excluded.at",
		t.Agency.ID, about, a.Field, []byte(a.Value), strings.TrimSpace(a.Why), who, t.Now); err != nil {
		return err
	}
	return t.log(who, "answered "+a.Field, about, a)
}

// AnswerTrip keeps answers about a trip, or about the accident it belongs to.
func (s *Service) AnswerTrip(ctx context.Context, w *Who, agency, trip string, list ...Answer) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		for i := range list {
			if err := checkAnswer(&list[i], t.Today); err != nil {
				return err
			}
		}
		var patient, cid string
		ok, err := t.one("SELECT patient_id FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{agency, trip}, &patient)
		if err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		if err := t.lock(patient); err != nil {
			return err
		}
		if ok, err := t.one("SELECT coalesce(case_id,'') FROM trips WHERE agency_id=$1 AND trip_id=$2 AND patient_id=$3", []any{agency, trip, patient}, &cid); err != nil {
			return err
		} else if !ok {
			return clash("changed", "This trip changed while you were reading. Look again.")
		}
		// What is said about the trip comes first: it may move the trip to another accident.
		slices.SortStableFunc(list, func(a, b Answer) int { return rank(a.Field) - rank(b.Field) })
		for i, a := range list {
			about := "trip:" + trip
			if !slices.Contains(TripFields, a.Field) {
				if i > 0 && slices.Contains(TripFields, list[i-1].Field) {
					if err := t.settle(patient); err != nil {
						return err
					}
					if _, err := t.one("SELECT coalesce(case_id,'') FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{agency, trip}, &cid); err != nil {
						return err
					}
				}
				if about = cid; cid == "" {
					return clash("no_accident", "This trip has no accident. Say first that it was one.")
				}
			}
			if a.Field == "choice" {
				var asked bool
				if _, err := t.one(`SELECT EXISTS (SELECT 1 FROM trips WHERE agency_id=$1 AND case_id=$2 AND plan->'questions' @> '[{"field":"choice"}]') OR EXISTS (SELECT 1 FROM answers WHERE agency_id=$1 AND about=$2 AND field='choice')`, []any{agency, cid}, &asked); err != nil {
					return err
				}
				if !asked {
					return clash("not_yet", "There is nothing to choose before Medicare's 120 days are over.")
				}
			}
			if err := t.say(w.Name, about, a); err != nil {
				return err
			}
		}
		return t.settle(patient)
	})
}

func rank(f string) int {
	if i := slices.Index(TripFields, f); i >= 0 {
		return i
	}
	return len(TripFields)
}

// Offer is what the other side wants to pay.
type Offer struct {
	ID, CaseID, From          string
	Cents, Open               int64
	Rest, Why, By, MadeOn     string
	ApprovedBy, Decided, Paid string
	State                     string // waiting, approved, refused or paid
	MadeBy                    string
}

const offerColumns = `offer_id, case_id, from_name, cents, open_cents, rest, why, made_by_name, (made_at AT TIME ZONE (SELECT timezone FROM agencies a WHERE a.agency_id=offers.agency_id))::date::text, approved_by_name, coalesce((coalesce(approved_at, refused_at) AT TIME ZONE (SELECT timezone FROM agencies a WHERE a.agency_id=offers.agency_id))::date::text,''), coalesce(paid_on::text,''),
	CASE WHEN paid_on IS NOT NULL THEN 'paid' WHEN refused_at IS NOT NULL THEN 'refused' WHEN approved_at IS NOT NULL THEN 'approved' ELSE 'waiting' END, made_by`

type part struct {
	TripID string `json:"trip_id"`
	Cents  int64  `json:"amount_cents"`
}

// share splits cents over the trips by what each still owes, to the cent.
func share(cents int64, open []part) []part {
	var all, given int64
	for _, x := range open {
		all += x.Cents
	}
	out := slices.Clone(open)
	for i := range out {
		out[i].Cents = cents * open[i].Cents / all
		given += out[i].Cents
	}
	for i := 0; given < cents; i = (i + 1) % len(out) {
		if out[i].Cents < open[i].Cents {
			out[i].Cents++
			given++
		}
	}
	return out
}

type openTrip struct {
	TripID string
	Body   []byte
	State  string
}

func (t *Tx) caseTrips(cid string) ([]openTrip, error) {
	return rowsOf[openTrip](t, "SELECT trip_id, body, state FROM trips WHERE agency_id=$1 AND case_id=$2 ORDER BY service_date, trip_id", t.Agency.ID, cid)
}

func paidByOthers(b *pays.Trip) (n int64) {
	for _, x := range b.Bills {
		if x.Kind == "liability" {
			n += x.PaidCents
		}
	}
	return
}

func (t *Tx) casePatient(cid string) (string, error) {
	var patient string
	ok, err := t.one("SELECT patient_id FROM cases WHERE agency_id=$1 AND case_id=$2", []any{t.Agency.ID, cid}, &patient)
	if err == nil && !ok {
		err = ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return patient, t.lock(patient)
}

// Propose writes down an offer. Taking less than what is owed waits for another person.
// rest says what happens to what is left: forgive, or patient when the patient still owes it.
func (s *Service) Propose(ctx context.Context, w *Who, agency, cid, from string, cents int64, rest, why string) (string, error) {
	if err := w.can(agency, Work); err != nil {
		return "", err
	}
	if err := reason(why); err != nil {
		return "", err
	}
	if strings.TrimSpace(from) == "" || !short(200, from) || cents <= 0 || !oneOf(rest, "forgive", "patient") {
		return "", bad("bad_offer", "An offer needs who made it, an amount, and what happens to the rest.")
	}
	oid := newID("offer")
	return oid, s.In(ctx, agency, func(t *Tx) error {
		patient, err := t.casePatient(cid)
		if err != nil {
			return err
		}
		trips, err := t.caseTrips(cid)
		if err != nil {
			return err
		}
		var open []part
		var total, before int64
		for _, x := range trips {
			b := Trip{}
			if err := unjson(x.Body, &b); err != nil {
				return err
			}
			before += paidByOthers(&b.Bill)
			if x.State != "liability" || b.Bill.OpenCents == 0 {
				continue
			}
			if rest == "patient" && (b.Bill.Health.Kind != "none" && b.Bill.Health.Kind != "commercial" || b.Bill.Health.Protected()) {
				return clash("patient_protected", "This patient's own coverage does not let us bill the rest, so it has to be forgiven.")
			}
			open = append(open, part{x.TripID, b.Bill.OpenCents})
			total += b.Bill.OpenCents
		}
		switch {
		case total == 0:
			return clash("no_claim", "There is no claim against the other side here.")
		case cents > total:
			return bad("too_much", "Only %s is owed.", Dollars(total))
		}
		var busy bool
		if _, err := t.one("SELECT EXISTS (SELECT 1 FROM offers WHERE agency_id=$1 AND case_id=$2 AND refused_at IS NULL AND paid_on IS NULL)", []any{agency, cid}, &busy); err != nil {
			return err
		}
		if busy {
			return clash("offer_open", "Another offer is still open. Decide that one first.")
		}
		if err := t.exec("INSERT INTO offers (agency_id, offer_id, case_id, from_name, cents, open_cents, rest, split, paid_before, why, made_by, made_by_name, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)",
			agency, oid, cid, strings.TrimSpace(from), cents, total, rest, mustJSON(share(cents, open)), before, strings.TrimSpace(why), w.ID, w.Name, t.Now); err != nil {
			return err
		}
		if err := t.log(w.Name, "wrote down an offer", cid, map[string]any{"offer_id": oid, "amount_cents": cents, "owed_cents": total, "rest": rest}); err != nil {
			return err
		}
		if cents == total { // nothing is given up
			if err := t.approve(w, oid); err != nil {
				return err
			}
		}
		return t.settle(patient)
	})
}

func (t *Tx) approve(w *Who, oid string) error {
	if err := t.exec("UPDATE offers SET approved_by=$3, approved_by_name=$4, approved_at=$5 WHERE agency_id=$1 AND offer_id=$2", t.Agency.ID, oid, w.ID, w.Name, t.Now); err != nil {
		return err
	}
	var cid, from, rest string
	var cents int64
	var split []byte
	if _, err := t.one("SELECT case_id, from_name, cents, rest, split FROM offers WHERE agency_id=$1 AND offer_id=$2", []any{t.Agency.ID, oid}, &cid, &from, &cents, &rest, &split); err != nil {
		return err
	}
	return t.tell("settlement-"+oid, "settlement", map[string]any{"offer_id": oid, "case_id": cid, "from": from, "amount_cents": cents, "rest": rest, "trips": json.RawMessage(split)})
}

// DecideOffer accepts or refuses an offer someone else wrote down.
func (s *Service) DecideOffer(ctx context.Context, w *Who, agency, oid string, yes bool) error {
	if err := w.can(agency, Approve); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		var cid string
		ok, err := t.one("SELECT case_id FROM offers WHERE agency_id=$1 AND offer_id=$2", []any{agency, oid}, &cid)
		if err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		patient, err := t.casePatient(cid)
		if err != nil {
			return err
		}
		l, err := rowsOf[Offer](t, "SELECT "+offerColumns+" FROM offers WHERE agency_id=$1 AND offer_id=$2", agency, oid)
		if err != nil {
			return err
		}
		o := l[0]
		switch {
		case o.State != "waiting":
			return clash("offer_decided", "This offer is decided already.")
		case yes && o.MadeBy == w.ID:
			return clash("same_person", "Somebody else has to approve taking less.")
		case yes:
			err = t.approve(w, oid)
		default:
			err = t.exec("UPDATE offers SET refused_at=$3 WHERE agency_id=$1 AND offer_id=$2", agency, oid, t.Now)
		}
		if err != nil {
			return err
		}
		if err := t.log(w.Name, map[bool]string{true: "approved an offer", false: "refused an offer"}[yes], cid, map[string]string{"offer_id": oid}); err != nil {
			return err
		}
		return t.settle(patient)
	})
}

// settleOffer sees that the agreed money came, and lets go of the rest if that was agreed.
func (t *Tx) settleOffer(c *caseRow, rides []*ride) error {
	var oid, rest string
	var cents, before int64
	var split []byte
	ok, err := t.one("SELECT offer_id, rest, cents, paid_before, split FROM offers WHERE agency_id=$1 AND case_id=$2 AND approved_at IS NOT NULL AND paid_on IS NULL", []any{t.Agency.ID, c.CaseID}, &oid, &rest, &cents, &before, &split)
	if err != nil || !ok {
		return err
	}
	var paid int64
	for _, r := range rides {
		paid += paidByOthers(&r.Trip.Bill)
	}
	if paid-before < cents {
		return nil
	}
	if err := t.exec("UPDATE offers SET paid_on=$3 WHERE agency_id=$1 AND offer_id=$2", t.Agency.ID, oid, t.Today); err != nil {
		return err
	}
	if rest != "forgive" {
		return nil
	}
	var parts, off []part
	if err := unjson(split, &parts); err != nil {
		return err
	}
	for _, r := range rides {
		if r.Trip.Bill.OpenCents > 0 && slices.ContainsFunc(parts, func(p part) bool { return p.TripID == r.tripRow.TripID }) {
			off = append(off, part{r.tripRow.TripID, r.Trip.Bill.OpenCents})
		}
	}
	if len(off) == 0 {
		return nil
	}
	return t.tell("writeoff-"+oid, "write_off", map[string]any{"offer_id": oid, "case_id": c.CaseID, "trips": off, "why": "Agreed with the other side"})
}
