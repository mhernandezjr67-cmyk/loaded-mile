package desk

import (
	"context"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/orders/need"
)

// Place is a place as dispatch knows it.
type Place struct{ ID, Name, Kind string }

// Payer is an insurer as dispatch knows it.
type Payer struct{ ID, Name, Kind string }

// Facility is a nursing home, hospital or dialysis center that orders here.
type Facility struct {
	ID, Name, PlaceID, Phone string
	Active                   bool
	Kind                     string // of its place
}

func (t *Tx) facility(id string) (*Facility, error) {
	f := &Facility{}
	ok, err := t.one("SELECT f.facility_id, f.name, f.place_id, f.phone, f.active, p.kind FROM facilities f JOIN places p USING (agency_id, place_id) WHERE f.agency_id=$1 AND f.facility_id=$2", []any{t.Agency.ID, id}, &f.ID, &f.Name, &f.PlaceID, &f.Phone, &f.Active, &f.Kind)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return f, err
}

func rowsOf[T any](t *Tx, sql string, a ...any) ([]T, error) {
	rows, err := t.Query(t.ctx, sql, a...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}

// words reads one column of text.
func (t *Tx) words(sql string, a ...any) ([]string, error) {
	rows, err := t.Query(t.ctx, sql, a...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Order is a ride somebody ordered, one way, there and back, or again and again.
type Order struct {
	ID          string
	Number      int64
	Facility    string
	Patient     string
	Origin      string
	Destination string
	Pickup      time.Time
	Appointment *time.Time
	Return      *time.Time
	WillCall    bool
	Weekdays    []int
	Until       *string
	Reason      string
	Answers     need.Answers
	Advice      need.Advice
	Paper       need.Paper
	State       string
	SentAt      *time.Time
	RepeatID    string
	Trouble     string
	Tries       int
	Statement   string
	By          string
	Made        time.Time
	Placed      *time.Time
	Version     int
	ByID        string
}

const orderColumns = `order_id, number, facility_id, patient_id, origin_id, destination_id, pickup_at, appointment_at, return_at, will_call, weekdays, until::text, reason, answers, advice, paper, state, sent_at, repeat_id, trouble, tries, statement_id, by_whom, made_at, placed_at, version, by_id`

func scanOrder(loc *time.Location) func(pgx.CollectableRow) (Order, error) {
	return func(r pgx.CollectableRow) (o Order, err error) {
		var a, d, p []byte
		err = r.Scan(&o.ID, &o.Number, &o.Facility, &o.Patient, &o.Origin, &o.Destination, &o.Pickup, &o.Appointment, &o.Return, &o.WillCall, &o.Weekdays, &o.Until, &o.Reason, &a, &d, &p, &o.State, &o.SentAt, &o.RepeatID, &o.Trouble, &o.Tries, &o.Statement, &o.By, &o.Made, &o.Placed, &o.Version, &o.ByID)
		for _, x := range []struct {
			b  []byte
			to any
		}{{a, &o.Answers}, {d, &o.Advice}, {p, &o.Paper}} {
			if err == nil {
				err = json.Unmarshal(x.b, x.to)
			}
		}
		for _, x := range []*time.Time{&o.Pickup, o.Appointment, o.Return, &o.Made, o.Placed} {
			if x != nil {
				*x = x.In(loc)
			}
		}
		return o, err
	}
}

func (t *Tx) orders(where string, a ...any) ([]Order, error) {
	rows, err := t.Query(t.ctx, "SELECT "+orderColumns+" FROM orders WHERE agency_id=$1 "+where, append([]any{t.Agency.ID}, a...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanOrder(t.Now.Location()))
}

// order finds one, only at the facility when one is named.
func (t *Tx) order(id, facility string) (*Order, error) {
	l, err := t.orders("AND order_id=$2 AND ($3='' OR facility_id=$3) FOR UPDATE", id, facility)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, ErrNotFound
	}
	return &l[0], nil
}

// Patient is somebody a facility ordered for.
type Patient struct {
	ID, Name, Born, Payer, Member, Physician string
}

// Input is an order as it is typed.
type Input struct {
	Once        string // from the page, so that a form that is sent twice is one order
	PatientID   string // one the facility ordered for before, or empty for a new one
	Name, Born  string
	Payer       string
	Member      string
	Destination string
	FromThere   bool // the ride goes from the other place to the facility
	Pickup      time.Time
	Appointment *time.Time
	Return      *time.Time
	WillCall    bool
	Weekdays    []int
	Until       string
	Reason      string
	Answers     need.Answers
}

const longestRepeat = 56 // days, so that one signature can cover all of it

func (t *Tx) check(in *Input, f *Facility) error {
	day := func(x time.Time) string { return x.In(t.Now.Location()).Format(time.DateOnly) }
	born, err := time.Parse(time.DateOnly, in.Born)
	switch {
	case in.PatientID == "" && !text(in.Name, 3, 100):
		return bad("no_patient", "Write the patient's full name.")
	case in.PatientID == "" && (err != nil || born.After(t.Now) || born.Year() < 1890):
		return bad("no_birth_date", "Write the patient's date of birth.")
	case !text(in.Member, 0, 40):
		return bad("bad_member", "The insurance number is too long.")
	case in.Destination == "" || in.Destination == f.PlaceID:
		return bad("no_place", "Pick the other place.")
	case !text(in.Reason, 3, 200):
		return bad("no_reason", "Say what the ride is for.")
	case !text(in.Answers.Why, 0, 1000):
		return bad("too_long", "Describe the condition in at most 1,000 letters.")
	case in.Pickup.Before(t.Now.Add(time.Duration(t.Agency.Notice) * time.Minute)):
		return bad("too_soon", "Rides sooner than %s from now are ordered by phone: %s.", span(t.Agency.Notice), t.Agency.Phone)
	case in.Pickup.After(t.Now.AddDate(0, 0, 90)):
		return bad("too_far", "Rides can be ordered 90 days ahead.")
	case in.Appointment != nil && (!in.Appointment.After(in.Pickup) || in.Appointment.Sub(in.Pickup) > 12*time.Hour):
		return bad("bad_appointment", "The appointment has to be after the pickup, on the same day.")
	case in.Return != nil && (!in.Return.After(in.Pickup) || in.Return.Sub(in.Pickup) > 24*time.Hour):
		return bad("bad_return", "The way back has to be after the pickup, within a day.")
	case in.Appointment != nil && in.Return != nil && in.Return.Before(*in.Appointment):
		return bad("bad_return", "The way back has to be after the appointment.")
	}
	for _, d := range in.Weekdays {
		if d < 0 || d > 6 {
			return bad("bad_days", "Pick the days of the week.")
		}
	}
	if len(in.Weekdays) == 0 {
		return nil
	}
	until, err := time.Parse(time.DateOnly, in.Until)
	first, _ := time.Parse(time.DateOnly, day(in.Pickup))
	switch {
	case err != nil || until.Before(first) || until.Sub(first) > longestRepeat*24*time.Hour:
		return bad("bad_until", "A ride that repeats needs a last day, at most eight weeks after the first.")
	case !slices.Contains(in.Weekdays, int(first.Weekday())):
		return bad("bad_days", "The first ride is on a %s, and that is not one of the days you picked.", first.Weekday())
	case in.Appointment == nil:
		return bad("no_appointment", "A ride that repeats needs the time of the appointment.")
	case in.WillCall:
		return bad("bad_return", "A ride that repeats needs the time of the way back. The crew still waits for your call that the patient is ready.")
	case in.Return != nil && (day(*in.Return) != day(in.Pickup) || !in.Return.After(*in.Appointment)):
		return bad("bad_return", "For a ride that repeats, the way back has to be after the appointment, on the same day.")
	}
	return nil
}

func span(minutes int) string {
	if minutes%60 == 0 && minutes > 0 {
		return many(minutes/60, "hour", "hours")
	}
	return many(minutes, "minute", "minutes")
}

func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

// Days are the days an order rides on.
func (o *Order) Days() []string {
	d := o.Pickup
	if len(o.Weekdays) == 0 || o.Until == nil {
		return []string{d.Format(time.DateOnly)}
	}
	var out []string
	for ; d.Format(time.DateOnly) <= *o.Until; d = d.AddDate(0, 0, 1) {
		if slices.Contains(o.Weekdays, int(d.Weekday())) {
			out = append(out, d.Format(time.DateOnly))
		}
	}
	return out
}

// Round says whether the patient also comes back.
func (o *Order) Round() bool { return o.Return != nil || o.WillCall }

// repeating looks at this order together with what else is ordered for the patient three weeks around it.
func (t *Tx) repeating(o *Order) (bool, error) {
	days := o.Days()
	if !o.Round() {
		return false, nil // Medicare counts round trips
	}
	l, err := t.orders("AND patient_id=$2 AND order_id<>$3 AND state NOT IN ('draft','cancelled','cancelling','refused') AND (return_at IS NOT NULL OR will_call)", o.Patient, o.ID)
	if err != nil {
		return false, err
	}
	first, last := days[0], days[len(days)-1]
	near := days
	for _, x := range l {
		for _, d := range x.Days() {
			if d >= shift(first, -21) && d <= shift(last, 21) {
				near = append(near, d)
			}
		}
	}
	return need.Repeating(slices.Compact(slices.Sorted(slices.Values(near)))), nil
}

func shift(day string, n int) string {
	t, _ := time.Parse(time.DateOnly, day)
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

// Save writes a draft, or changes one. What follows from the answers is worked out each time, and
// every set of answers is kept. version is the one the person saw, 0 for a new draft.
func (s *Service) Save(ctx context.Context, p *Person, id string, version int, in Input) (order string, err error) {
	if p == nil {
		return "", ErrNotFound
	}
	err = s.In(ctx, p.Agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		f, err := t.facility(p.Facility)
		if err != nil {
			return err
		}
		if !f.Active {
			return clash("closed", "This facility does not order here at the moment. Call %s.", t.Agency.Phone)
		}
		if err := t.check(&in, f); err != nil {
			return err
		}
		if l := in.Answers.Check(); len(l) > 0 && !in.Answers.Emergency {
			return bad("more_answers", "%s", strings.Join(l, " "))
		}
		var kind string
		if ok, err := t.one("SELECT kind FROM places WHERE agency_id=$1 AND place_id=$2 AND NOT gone AND kind <> 'base'", []any{p.Agency, in.Destination}, &kind); err != nil {
			return err
		} else if !ok {
			return bad("no_place", "Pick the other place from the list. If it is not there, call %s.", t.Agency.Phone)
		}
		if in.Payer != "" {
			var n string
			if ok, err := t.one("SELECT name FROM payers WHERE agency_id=$1 AND payer_id=$2 AND NOT gone", []any{p.Agency, in.Payer}, &n); err != nil {
				return err
			} else if !ok {
				return bad("no_payer", "Pick the insurance from the list, or leave it empty.")
			}
		}
		patient, err := t.patient(p, &in)
		if err != nil {
			return err
		}
		o := &Order{ID: newID("ORD-"), Facility: p.Facility, Patient: patient, Origin: f.PlaceID, Destination: in.Destination, Pickup: in.Pickup.In(t.Now.Location()), Appointment: in.Appointment, Return: in.Return, WillCall: in.WillCall, Weekdays: in.Weekdays, Reason: strings.TrimSpace(in.Reason), Answers: in.Answers}
		if in.FromThere {
			o.Origin, o.Destination, kind = in.Destination, f.PlaceID, f.Kind
		}
		if len(in.Weekdays) > 0 {
			o.Until = &in.Until
		} else {
			o.Weekdays = []int{}
		}
		before := &Order{}
		if id != "" {
			if before, err = t.order(id, p.Facility); err != nil {
				return err
			}
			switch {
			case before.State != "draft":
				return clash("ordered", "This ride is ordered already. Cancel it and order it again when something is different.")
			case before.Version != version:
				return clash("changed", "Somebody changed this draft in the meantime. Open it again.")
			}
			o.ID, o.Number = id, before.Number
		}
		o.Advice = *need.Advise(&o.Answers, kind)
		again, err := t.repeating(o)
		if err != nil {
			return err
		}
		o.Paper = need.PaperFor(o.Advice.Level, o.Answers.Lives, o.Answers.Inpatient, again)
		a, d, w := mustJSON(o.Answers), mustJSON(o.Advice), mustJSON(o.Paper)
		if id == "" {
			if in.Once != "" {
				o.ID = "ORD-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash([]byte(p.Agency + "\n" + p.Facility + "\n" + in.Once))[:10])
				if _, err := t.order(o.ID, p.Facility); err == nil {
					order = o.ID
					return nil
				} else if !errors.Is(err, ErrNotFound) {
					return err
				}
			}
			if err := t.QueryRow(ctx, "UPDATE agencies SET last_order=last_order+1 WHERE agency_id=$1 RETURNING last_order", p.Agency).Scan(&o.Number); err != nil {
				return err
			}
			o.Version = 1
			err = t.exec(`INSERT INTO orders (agency_id, order_id, number, facility_id, patient_id, origin_id, destination_id, pickup_at, appointment_at, return_at, will_call, weekdays, until, reason, answers, advice, paper, state, by_whom, by_id, made_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::date,$14,$15,$16,$17,'draft',$18,$19,$20)`, p.Agency, o.ID, o.Number, o.Facility, o.Patient, o.Origin, o.Destination, o.Pickup, o.Appointment, o.Return, o.WillCall, o.Weekdays, o.Until, o.Reason, a, d, w, p.Name, p.ID, t.Now)
		} else {
			o.Version = version + 1
			err = t.exec(`UPDATE orders SET patient_id=$3, origin_id=$4, destination_id=$5, pickup_at=$6, appointment_at=$7, return_at=$8, will_call=$9, weekdays=$10, until=$11::date, reason=$12, answers=$13, advice=$14, paper=$15, by_whom=$16, by_id=$17, version=version+1
				WHERE agency_id=$1 AND order_id=$2`, p.Agency, o.ID, o.Patient, o.Origin, o.Destination, o.Pickup, o.Appointment, o.Return, o.WillCall, o.Weekdays, o.Until, o.Reason, a, d, w, p.Name, p.ID)
		}
		if err != nil {
			return err
		}
		if err := t.exec("INSERT INTO answers (agency_id, order_id, version, answers, vehicle, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7)", p.Agency, o.ID, o.Version, a, o.Advice.Vehicle, p.Name, t.Now); err != nil {
			return err
		}
		what := "Wrote a draft"
		if id != "" {
			what = "Changed the draft"
			if !need.Same(&before.Answers, &o.Answers) {
				what = fmt.Sprintf("Changed answers after seeing what they lead to (%s, now %s)", before.Advice.Vehicle, o.Advice.Vehicle)
			}
		}
		order = o.ID
		return t.log(p.Facility, p.Name, what, o.ID)
	})
	return order, err
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only our own types go in
	}
	return b
}

func (t *Tx) patient(p *Person, in *Input) (id string, err error) {
	if in.PatientID != "" {
		ok, err := t.one("UPDATE patients SET payer_id=CASE WHEN $4='' THEN payer_id ELSE $4 END, member_id=CASE WHEN $5='' THEN member_id ELSE $5 END WHERE agency_id=$1 AND facility_id=$2 AND patient_id=$3 RETURNING patient_id", []any{p.Agency, p.Facility, in.PatientID, in.Payer, strings.TrimSpace(in.Member)}, &id)
		if err == nil && !ok {
			err = ErrNotFound
		}
		return id, err
	}
	err = t.QueryRow(t.ctx, `INSERT INTO patients (agency_id, patient_id, facility_id, name, born, payer_id, member_id, at) VALUES ($1,$2,$3,$4,$5::date,$6,$7,$8)
		ON CONFLICT (agency_id, facility_id, lower(name), born) DO UPDATE SET payer_id=CASE WHEN excluded.payer_id='' THEN patients.payer_id ELSE excluded.payer_id END, member_id=CASE WHEN excluded.member_id='' THEN patients.member_id ELSE excluded.member_id END RETURNING patient_id`,
		p.Agency, newID("PAT-"), p.Facility, strings.Join(strings.Fields(in.Name), " "), in.Born, in.Payer, strings.TrimSpace(in.Member), t.Now).Scan(&id)
	return id, err
}

// Order places a draft. From here on dispatch gets it, and a certification waits for its signature.
func (s *Service) Order(ctx context.Context, p *Person, id string, version int) error {
	if p == nil {
		return ErrNotFound
	}
	return s.In(ctx, p.Agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		o, err := t.order(id, p.Facility)
		if err != nil {
			return err
		}
		switch {
		case o.State != "draft":
			return nil // pressed twice
		case o.Version != version:
			return clash("changed", "Somebody changed this draft in the meantime. Look at it again.")
		case o.Advice.Vehicle == need.Call:
			return clash("call", "An emergency is not ordered here. Call %s now.", t.Agency.Phone)
		case o.Advice.Vehicle == need.Ask:
			return clash("unclear", "Some answers do not fit together. Settle them first, or call %s.", t.Agency.Phone)
		case o.Pickup.Before(t.Now.Add(time.Duration(t.Agency.Notice) * time.Minute)):
			return clash("too_soon", "It is too late to order this online. Call %s.", t.Agency.Phone)
		}
		if f, err := t.facility(p.Facility); err != nil {
			return err
		} else if !f.Active {
			return clash("closed", "This facility does not order here at the moment. Call %s.", t.Agency.Phone)
		}
		// Another order may have been placed since the draft was written, and make this a ride that repeats.
		again, err := t.repeating(o)
		if err != nil {
			return err
		}
		o.Paper = need.PaperFor(o.Advice.Level, o.Answers.Lives, o.Answers.Inpatient, again)
		if err := t.exec("UPDATE orders SET state='placed', placed_at=$3, next_at=$3, paper=$4 WHERE agency_id=$1 AND order_id=$2", p.Agency, id, t.Now, mustJSON(o.Paper)); err != nil {
			return err
		}
		if err := t.log(p.Facility, p.Name, "Ordered the ride", id); err != nil {
			return err
		}
		if o.Paper.Needed {
			if err := t.certify(o); err != nil {
				return err
			}
		}
		if !again {
			return nil
		}
		return t.stricter(o)
	})
}

// stricter looks at the patient's other rides to come. The order that was just placed can make
// them rides that repeat, and then a nurse's signature is not enough for them either.
func (t *Tx) stricter(o *Order) error {
	l, err := t.orders("AND patient_id=$2 AND order_id<>$3 AND state IN ('placed','booked') AND pickup_at > $4 AND NOT (paper->>'physician_only')::boolean ORDER BY pickup_at, number", o.Patient, o.ID, t.Now)
	if err != nil {
		return err
	}
	for _, x := range l {
		again, err := t.repeating(&x)
		if err != nil {
			return err
		}
		if !again || x.Advice.Level == "WC" {
			continue
		}
		if x.Statement != "" { // there is none for somebody who lives at home and rode only now and then
			old, err := t.statement(x.Statement)
			if err != nil {
				return err
			}
			if old.State() == "signed" && need.Physician(old.Signer.Credential) {
				continue // the physician signed this one already
			}
		}
		if err := t.void(&x, "The patient rides again and again now, so the attending physician has to sign"); err != nil {
			return err
		}
		x.Paper = need.PaperFor(x.Advice.Level, x.Answers.Lives, x.Answers.Inpatient, true)
		if err := t.exec("UPDATE orders SET paper=$3 WHERE agency_id=$1 AND order_id=$2", t.Agency.ID, x.ID, mustJSON(x.Paper)); err != nil {
			return err
		}
		if err := t.log(x.Facility, "Loaded Mile", "The patient rides again and again now, so the attending physician has to sign", x.ID); err != nil {
			return err
		}
		if err := t.certify(&x); err != nil {
			return err
		}
	}
	return nil
}

// certify looks for a signature that already covers the order, or writes a new certification.
func (t *Tx) certify(o *Order) error {
	days := o.Days()
	if o.Paper.Physician {
		l, err := rowsOf[struct {
			ID    string
			Order string
		}](t, "SELECT statement_id, order_id FROM statements WHERE agency_id=$1 AND patient_id=$2 AND physician_only AND signed_at IS NOT NULL AND void_at IS NULL AND good_until >= $3::date ORDER BY good_until DESC", t.Agency.ID, o.Patient, days[len(days)-1])
		if err != nil {
			return err
		}
		for _, x := range l {
			old, err := t.order(x.Order, "")
			if err != nil {
				return err
			}
			if ends(old, o) && need.Same(&old.Answers, &o.Answers) {
				if err := t.exec("UPDATE orders SET statement_id=$3 WHERE agency_id=$1 AND order_id=$2", t.Agency.ID, o.ID, x.ID); err != nil {
					return err
				}
				return t.log(o.Facility, "Loaded Mile", "The physician's certification from before covers this ride too", o.ID)
			}
		}
	}
	f, err := t.facility(o.Facility)
	if err != nil {
		return err
	}
	// The answers are of whoever gave them, on the day they did, and not of whoever pressed the button.
	x := need.Facts{Facility: f.Name}
	var credential string
	var at time.Time
	if err := t.QueryRow(t.ctx, "SELECT w.by_whom, w.at, coalesce((SELECT credential FROM people WHERE person_id=$4 AND agency_id=$1), '') FROM answers w WHERE w.agency_id=$1 AND w.order_id=$2 AND w.version=$3", t.Agency.ID, o.ID, o.Version, o.ByID).Scan(&x.By, &at, &credential); err != nil {
		return err
	}
	x.ByRole, x.Answered, x.When = credentialWords(credential), at.In(t.Now.Location()).Format(time.DateOnly), "on "+o.Pickup.Format("January 2, 2006")
	if o.Until != nil {
		x.When = "from " + o.Pickup.Format("January 2, 2006") + " to " + nice(*o.Until) + ", every " + weekdays(o.Weekdays)
	}
	if err := t.QueryRow(t.ctx, "SELECT p.name, p.born::text, a.name, b.name FROM patients p, places a, places b WHERE p.agency_id=$1 AND p.patient_id=$2 AND a.agency_id=$1 AND a.place_id=$3 AND b.agency_id=$1 AND b.place_id=$4", t.Agency.ID, o.Patient, o.Origin, o.Destination).Scan(&x.Patient, &x.Born, &x.From, &x.To); err != nil {
		return err
	}
	if o.Round() {
		x.To += " and back"
	}
	words := need.Text(&o.Answers, &x, o.Paper)
	id := newID("CRT-")
	if err := t.exec("INSERT INTO statements (agency_id, statement_id, order_id, patient_id, words, words_hash, physician_only, before_ride, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)",
		t.Agency.ID, id, o.ID, o.Patient, words, hex.EncodeToString(hash([]byte(words))), o.Paper.Physician, o.Paper.Before, t.Now); err != nil {
		return err
	}
	if err := t.exec("UPDATE orders SET statement_id=$3 WHERE agency_id=$1 AND order_id=$2", t.Agency.ID, o.ID, id); err != nil {
		return err
	}
	// The patient's physician, when one is known, is asked at once.
	var ph string
	if ok, err := t.one("SELECT h.physician_id FROM patients p JOIN physicians h USING (agency_id, physician_id) WHERE p.agency_id=$1 AND p.patient_id=$2 AND h.active", []any{t.Agency.ID, o.Patient}, &ph); err != nil || !ok {
		return err
	}
	return t.ask(id, ph, o.By, "")
}

// ends says whether two orders ride between the same two places.
func ends(a, b *Order) bool {
	return a.Origin == b.Origin && a.Destination == b.Destination || a.Origin == b.Destination && a.Destination == b.Origin
}

func nice(day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	return t.Format("January 2, 2006")
}

func weekdays(l []int) string {
	var out []string
	for _, d := range slices.Sorted(slices.Values(l)) {
		out = append(out, time.Weekday(d).String())
	}
	if n := len(out); n > 1 {
		return strings.Join(out[:n-1], ", ") + " and " + out[n-1]
	}
	return strings.Join(out, "")
}

func credentialWords(c string) string {
	for _, x := range need.Credentials {
		if x.Key == c {
			return x.Words
		}
	}
	return "staff"
}

// Cancel takes an order back. When dispatch has it already, dispatch is told.
func (s *Service) Cancel(ctx context.Context, p *Person, id, why string) error {
	if p == nil {
		return ErrNotFound
	}
	if !text(why, 3, 200) {
		return bad("no_reason", "Say why the ride is cancelled.")
	}
	return s.In(ctx, p.Agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		o, err := t.order(id, p.Facility)
		if err != nil {
			return err
		}
		var busy int
		if _, err := t.one("SELECT count(*) FROM rides WHERE agency_id=$1 AND order_id=$2 AND status IN ('enroute','on_scene','transporting','arrived')", []any{p.Agency, id}, &busy); err != nil {
			return err
		}
		switch {
		case o.State == "done", busy > 0 && len(o.Weekdays) == 0:
			return clash("too_late", "The ambulance is on its way or was there. Call %s.", t.Agency.Phone)
		case o.State == "cancelled", o.State == "cancelling":
			return nil
		}
		state := "cancelling"
		if o.State == "draft" || o.State == "refused" || o.State == "placed" && o.SentAt == nil {
			state = "cancelled" // nobody else knows of it
		}
		if err := t.exec("UPDATE orders SET state=$3, trouble='', tries=0, next_at=$4 WHERE agency_id=$1 AND order_id=$2", p.Agency, id, state, t.Now); err != nil {
			return err
		}
		if state == "cancelled" {
			if err := t.unridden(); err != nil {
				return err
			}
		}
		return t.log(p.Facility, p.Name, "Cancelled the ride: "+strings.TrimSpace(why), id)
	})
}

// unridden closes the certifications of cancelled orders of which no ride was driven, and none is on its way.
func (t *Tx) unridden() error {
	return t.exec(`UPDATE statements s SET void_at=$2, void_why='No ride was driven' WHERE agency_id=$1 AND signed_at IS NULL AND void_at IS NULL AND EXISTS (SELECT 1 FROM orders o WHERE o.agency_id=$1 AND o.order_id=s.order_id AND o.state='cancelled')
		AND NOT EXISTS (SELECT 1 FROM rides r WHERE r.agency_id=$1 AND r.order_id=s.order_id AND r.status<>'cancelled')`, t.Agency.ID, t.Now)
}

// void closes a certification that nobody signed, unless a ride of the order was driven already.
func (t *Tx) void(o *Order, why string) error {
	return t.exec(`UPDATE statements s SET void_at=$3, void_why=$4 WHERE agency_id=$1 AND statement_id=$2 AND order_id=$5 AND signed_at IS NULL AND void_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM rides r WHERE r.agency_id=$1 AND r.order_id=$5 AND r.status='completed')`, t.Agency.ID, o.Statement, t.Now, why, o.ID)
}
