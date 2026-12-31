package desk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/orders/need"
)

// What dispatch and this part say to each other goes through here. The package send does the talking.

// SetPlaces keeps the places and insurers dispatch knows. One that is gone stays for old orders.
func (s *Service) SetPlaces(ctx context.Context, agency string, places []Place, payers []Payer) error {
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.exec("UPDATE places SET gone=true WHERE agency_id=$1 AND NOT gone", agency); err != nil {
			return err
		}
		for _, p := range places {
			if err := t.exec("INSERT INTO places (agency_id, place_id, name, kind) VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, place_id) DO UPDATE SET name=excluded.name, kind=excluded.kind, gone=false", agency, p.ID, cut(p.Name, 200), cut(p.Kind, 40)); err != nil {
				return err
			}
		}
		if err := t.exec("UPDATE payers SET gone=true WHERE agency_id=$1 AND NOT gone", agency); err != nil {
			return err
		}
		for _, p := range payers {
			if err := t.exec("INSERT INTO payers (agency_id, payer_id, name, kind) VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, payer_id) DO UPDATE SET name=excluded.name, kind=excluded.kind, gone=false", agency, p.ID, cut(p.Name, 200), cut(p.Kind, 40)); err != nil {
				return err
			}
		}
		return t.exec("UPDATE agencies SET places_at=$2 WHERE agency_id=$1", agency, t.Now)
	})
}

// SetTrouble notes that dispatch cannot be reached, or empties the note.
func (s *Service) SetTrouble(ctx context.Context, agency, say string) error {
	_, err := s.DB.Exec(ctx, "UPDATE agencies SET trouble=$2 WHERE agency_id=$1 AND trouble<>$2", agency, cut(say, 300))
	return err
}

func cut(s string, n int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Booking is an order the way dispatch wants it.
type Booking struct {
	Order   Order
	Patient string
	Born    string
	Payer   string
	Member  string
	Caller  string // with the order's number, by which a booking is found again
	Phone   string
	Why     string
	Open    []string // the trips to cancel
}

// Marker is how an order's number stands in dispatch.
func Marker(number int64) string { return fmt.Sprintf("Online order %d,", number) }

// Due lists the orders that dispatch has to hear about now.
func (s *Service) Due(ctx context.Context, agency string) (out []Booking, err error) {
	err = s.In(ctx, agency, func(t *Tx) error {
		out = nil
		l, err := t.orders("AND state IN ('placed','cancelling') AND next_at <= $2 ORDER BY pickup_at, number LIMIT 50", t.Now)
		if err != nil {
			return err
		}
		for _, o := range l {
			b := Booking{Order: o}
			var f string
			if err := t.QueryRow(ctx, "SELECT p.name, p.born::text, p.payer_id, p.member_id, f.phone, f.name FROM patients p JOIN facilities f USING (agency_id, facility_id) WHERE p.agency_id=$1 AND p.patient_id=$2", agency, o.Patient).Scan(&b.Patient, &b.Born, &b.Payer, &b.Member, &b.Phone, &f); err != nil {
				return err
			}
			b.Caller = cut(fmt.Sprintf("%s %s, %s", Marker(o.Number), o.By, f), 120)
			b.Why = why(&o.Answers)
			if b.Open, err = t.words("SELECT trip_id FROM rides WHERE agency_id=$1 AND order_id=$2 AND status IN ('booked','assigned') ORDER BY pickup_at", agency, o.ID); err != nil {
				return err
			}
			out = append(out, b)
		}
		return nil
	})
	return out, err
}

// why says in a line for the crew what the answers say.
func why(a *need.Answers) string {
	var l []string
	for _, x := range [][3]string{{a.Sit, "can sit in a wheelchair", "cannot sit in a wheelchair"}, {a.Up, "gets up alone", "does not get up alone"}, {a.Walk, "walks", "does not walk"}} {
		l = append(l, map[string]string{"yes": x[1], "no": x[2]}[x[0]])
	}
	for _, n := range need.Needs {
		if a.Has(n.Key) {
			l = append(l, strings.ToLower(n.Words[:1])+n.Words[1:])
		}
	}
	s := strings.Join(l, "; ")
	return cut(strings.ToUpper(s[:1])+s[1:]+". "+strings.Join(strings.Fields(a.Why), " "), 600)
}

// Sending notes, before a booking goes out, that it may arrive from now on. After that nothing is
// booked again without looking for the order's number in dispatch first.
//
// It also says what dispatch calls the patient by now. A patient dispatch may just be learning to know
// from another order has to wait for the answer to that one, or dispatch would write them down twice.
func (s *Service) Sending(ctx context.Context, agency, order string) (first bool, patient string, err error) {
	err = s.In(ctx, agency, func(t *Tx) error {
		o, err := t.order(order, "")
		if err != nil {
			return err
		}
		if o.State != "placed" {
			return clash("not_placed", "This order changed in the meantime.")
		}
		first = o.SentAt == nil
		var others int
		if err := t.QueryRow(ctx, "SELECT p.dispatch_patient, (SELECT count(*) FROM orders x WHERE x.agency_id=$1 AND x.patient_id=$2 AND x.order_id<>$3 AND x.sent_at IS NOT NULL AND x.state IN ('placed','cancelling')) FROM patients p WHERE p.agency_id=$1 AND p.patient_id=$2", agency, o.Patient, order).Scan(&patient, &others); err != nil {
			return err
		}
		if patient == "" && others > 0 && first {
			return clash("wait", "Another ride for this patient is being booked.")
		}
		return t.exec("UPDATE orders SET sent_at=coalesce(sent_at, $3) WHERE agency_id=$1 AND order_id=$2", agency, order, t.Now)
	})
	return first, patient, err
}

// Trip is a ride as dispatch reports it.
type Trip struct {
	ID, Leg, Status, Vehicle string
	Day                      string
	Pickup                   time.Time
	ETA, Done                *time.Time
	Patient                  string
	Repeat                   string
	Caller                   string
}

// Booked notes that dispatch has the order.
func (s *Service) Booked(ctx context.Context, agency, order, repeat string, trips []Trip) error {
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		o, err := t.order(order, "")
		if err != nil {
			return err
		}
		for _, x := range trips {
			if err := t.ride(o.ID, x); err != nil {
				return err
			}
			if x.Patient != "" {
				if err := t.exec("UPDATE patients SET dispatch_patient=$3 WHERE agency_id=$1 AND patient_id=$2 AND dispatch_patient=''", agency, o.Patient, x.Patient); err != nil {
					return err
				}
			}
		}
		if o.State != "placed" && o.State != "cancelling" {
			return nil
		}
		// An order that was cancelled while it was being booked has to be cancelled there, too.
		if err := t.exec("UPDATE orders SET state=CASE WHEN state='placed' THEN 'booked' ELSE state END, repeat_id=CASE WHEN $3='' THEN repeat_id ELSE $3 END, trouble='', tries=0 WHERE agency_id=$1 AND order_id=$2", agency, order, repeat); err != nil {
			return err
		}
		return t.log(o.Facility, "Loaded Mile", "Dispatch has the ride", o.ID)
	})
}

func (t *Tx) ride(order string, x Trip) error {
	return t.exec(`INSERT INTO rides (agency_id, trip_id, order_id, leg, day, status, pickup_at, eta, vehicle, done_at, seen_at) VALUES ($1,$2,$3,$4,$5::date,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (agency_id, trip_id) DO UPDATE SET status=excluded.status, day=excluded.day, pickup_at=excluded.pickup_at, eta=excluded.eta, vehicle=excluded.vehicle, done_at=excluded.done_at, seen_at=excluded.seen_at
		WHERE rides.order_id = excluded.order_id AND (rides.status, rides.pickup_at, rides.eta, rides.vehicle, rides.done_at) IS DISTINCT FROM (excluded.status, excluded.pickup_at, excluded.eta, excluded.vehicle, excluded.done_at)`,
		t.Agency.ID, x.ID, order, x.Leg, x.Day, x.Status, x.Pickup, x.ETA, cut(x.Vehicle, 60), x.Done, t.Now)
}

// Failed notes that dispatch said no, or did not answer. A no for good waits for a person.
func (s *Service) Failed(ctx context.Context, agency, order, say string, forGood bool) error {
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		o, err := t.order(order, "")
		if err != nil {
			return err
		}
		if forGood && o.State == "placed" {
			if err := t.exec("UPDATE orders SET state='refused', trouble=$3 WHERE agency_id=$1 AND order_id=$2", agency, order, cut(say, 300)); err != nil {
				return err
			}
			if err := t.void(o, "The ride was not booked"); err != nil {
				return err
			}
			if err := t.warn("refused-"+order, o, "A ride you ordered is not booked", "Dispatch did not take it."); err != nil {
				return err
			}
			return t.log(o.Facility, "Loaded Mile", "Dispatch did not take the ride: "+cut(say, 300), order)
		}
		if o.Tries >= 4 && o.State == "placed" { // two and a half minutes
			if err := t.warn("stuck-"+order, o, "A ride you ordered has not reached dispatch yet", "We keep trying."); err != nil {
				return err
			}
		}
		wait := min(10*time.Minute, 5*time.Second<<min(o.Tries, 8))
		return t.exec("UPDATE orders SET tries=tries+1, next_at=$3, trouble=$4 WHERE agency_id=$1 AND order_id=$2", agency, order, t.Now.Add(wait), cut(say, 300))
	})
}

// warn writes to whoever ordered a ride, because nobody watches a page all day. The mail names no patient.
func (t *Tx) warn(id string, o *Order, subject, what string) error {
	var to string
	ok, err := t.one("SELECT email FROM people WHERE person_id=$1 AND agency_id=$2 AND active", []any{o.ByID, t.Agency.ID}, &to)
	if err != nil {
		return err
	}
	var l []string
	if ok {
		l = []string{to}
	} else if l, err = t.words("SELECT email FROM people WHERE agency_id=$1 AND facility_id=$2 AND active ORDER BY email", t.Agency.ID, o.Facility); err != nil {
		return err
	}
	for i, to := range l {
		if err := t.tell(fmt.Sprintf("%s-%d", id, i), "mail", map[string]any{"to": to, "subject": subject, "text": fmt.Sprintf("Order %d, %s: %s Call %s now if the patient has to ride. Everything about it: %s/orders/%s", o.Number, o.Pickup.Format("January 2, 3:04 PM"), what, t.Agency.Phone, t.site, o.ID)}); err != nil {
			return err
		}
	}
	return nil
}

// Called notes that dispatch cancelled what could be cancelled. How each ride ended is read from dispatch, because one may have been on its way.
func (s *Service) Called(ctx context.Context, agency, order, note string) error {
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		o, err := t.order(order, "")
		if err != nil || o.State != "cancelling" {
			return err
		}
		if err := t.exec("UPDATE orders SET state='cancelled', trouble=$3, tries=0 WHERE agency_id=$1 AND order_id=$2", agency, order, cut(note, 300)); err != nil {
			return err
		}
		if err := t.unridden(); err != nil {
			return err
		}
		return t.log(o.Facility, "Loaded Mile", "Dispatch cancelled the ride", order)
	})
}

// watched are the orders whose rides dispatch is asked about: the open ones, and cancelled ones while a ride was on its way.
const watched = `(o.state IN ('placed','booked','cancelling') OR o.state='cancelled' AND EXISTS (SELECT 1 FROM rides y WHERE y.agency_id=o.agency_id AND y.order_id=o.order_id AND y.status NOT IN ('completed','cancelled')))`

// Seen takes in how rides stand. A trip belongs to an order by the number in the caller's name, or by the repeat.
func (s *Service) Seen(ctx context.Context, agency string, trips []Trip) error {
	return s.In(ctx, agency, func(t *Tx) error {
		type key struct {
			ID     string
			Number int64
			Repeat string
		}
		l, err := rowsOf[key](t, "SELECT order_id, number, repeat_id FROM orders o WHERE agency_id=$1 AND "+watched, agency)
		if err != nil {
			return err
		}
		off, err := t.words("SELECT r.trip_id FROM rides r JOIN orders o USING (agency_id, order_id) WHERE r.agency_id=$1 AND r.status='cancelled' AND "+watched, agency)
		if err != nil {
			return err
		}
		gone := map[string]bool{}
		for _, x := range off {
			gone[x] = true
		}
		byRepeat, byNumber := map[string]string{}, map[string]string{}
		for _, o := range l {
			if o.Repeat != "" {
				byRepeat[o.Repeat] = o.ID
			}
			byNumber[Marker(o.Number)] = o.ID
		}
		for _, x := range trips {
			id := byRepeat[x.Repeat]
			if i := strings.IndexByte(x.Caller, ','); id == "" && i > 0 {
				id = byNumber[x.Caller[:i+1]]
			}
			if id == "" {
				continue
			}
			if x.Status == "cancelled" && !gone[x.ID] {
				o, err := t.order(id, "")
				if err != nil {
					return err
				}
				if o.State == "booked" { // nobody here asked for that
					if err := t.warn("lost-"+x.ID, o, "Dispatch cancelled a ride you ordered", "The ride on "+nice(x.Day)+" was cancelled by the ambulance service."); err != nil {
						return err
					}
					if err := t.log(o.Facility, "Loaded Mile", "Dispatch cancelled the ride on "+nice(x.Day), id); err != nil {
						return err
					}
				}
			}
			if err := t.ride(id, x); err != nil {
				return err
			}
		}
		if err := t.exec("UPDATE agencies SET watched_at=$2 WHERE agency_id=$1", agency, t.Now); err != nil {
			return err
		}
		// An order is over when every ride is, and no more are to come.
		today := t.Now.Format(time.DateOnly)
		if err := t.exec(`UPDATE orders o SET state=CASE WHEN EXISTS (SELECT 1 FROM rides r WHERE r.agency_id=$1 AND r.order_id=o.order_id AND r.status='completed') THEN 'done' ELSE 'cancelled' END WHERE agency_id=$1 AND state='booked' AND EXISTS (SELECT 1 FROM rides r WHERE r.agency_id=$1 AND r.order_id=o.order_id)
			AND NOT EXISTS (SELECT 1 FROM rides r WHERE r.agency_id=$1 AND r.order_id=o.order_id AND r.status NOT IN ('completed','cancelled')) AND (until IS NULL OR until < $2::date)`, agency, today); err != nil {
			return err
		}
		return t.unridden()
	})
}

// Range is the days on which open orders ride, to know what to ask dispatch for. Empty when there are none.
func (s *Service) Range(ctx context.Context, agency string) (from, to string, err error) {
	err = s.In(ctx, agency, func(t *Tx) error {
		var a, b *string
		zone := t.Now.Location().String()
		if err := t.QueryRow(ctx, "SELECT min((pickup_at AT TIME ZONE $2)::date)::text, max(greatest(until, (coalesce(return_at, pickup_at) AT TIME ZONE $2)::date))::text FROM orders o WHERE agency_id=$1 AND state<>'placed' AND "+watched, agency, zone).Scan(&a, &b); err != nil || a == nil {
			return err
		}
		today := t.Now.Format(time.DateOnly)
		// Rides far ahead are not asked for each time. Old ones are, back to the last time we looked
		// and to the oldest ride that was not over then, also when this program was off for weeks.
		var since, still *string
		if err := t.QueryRow(ctx, "SELECT (watched_at AT TIME ZONE $2)::date::text, (SELECT min(day)::text FROM rides r JOIN orders o USING (agency_id, order_id) WHERE r.agency_id=$1 AND o.state IN ('booked','cancelling','cancelled') AND r.status NOT IN ('completed','cancelled')) FROM agencies WHERE agency_id=$1", agency, zone).Scan(&since, &still); err != nil {
			return err
		}
		from, to = *a, min(*b, shift(today, 16))
		if since != nil {
			back := shift(*since, -2)
			if still != nil {
				back = min(back, *still)
			}
			from = max(from, back)
		}
		if to < from {
			to = from
		}
		return nil
	})
	return from, to, err
}

// Unfiled is a signed certification dispatch does not have yet.
type Unfiled struct {
	Statement, Patient, Name, Credential, Signed, Good string
	Repeat                                             bool
}

// Unfiled lists them, once dispatch knows the patient.
func (s *Service) Unfiled(ctx context.Context, agency string) (out []Unfiled, err error) {
	err = s.In(ctx, agency, func(t *Tx) error {
		out, err = rowsOf[Unfiled](t, `SELECT s.statement_id, p.dispatch_patient, s.signer->>'name', s.signer->>'credential', (s.signed_at AT TIME ZONE $2)::date::text, s.good_until::text, s.physician_only
			FROM statements s JOIN patients p USING (agency_id, patient_id) WHERE s.agency_id=$1 AND s.signed_at IS NOT NULL AND s.filed_at IS NULL AND p.dispatch_patient <> '' ORDER BY s.signed_at LIMIT 50`, agency, t.Now.Location().String())
		return err
	})
	return out, err
}

// Filed notes that dispatch has a certification, and tells the other parts what was signed.
func (s *Service) Filed(ctx context.Context, agency, statement, pcs string) error {
	return s.In(ctx, agency, func(t *Tx) error {
		x, o, err := t.both(statement, "")
		if err != nil {
			return err
		}
		if err := t.exec("UPDATE statements SET pcs_id=$3, filed_at=$4 WHERE agency_id=$1 AND statement_id=$2", agency, statement, pcs, t.Now); err != nil {
			return err
		}
		trips, err := t.words("SELECT r.trip_id FROM rides r JOIN orders o USING (agency_id, order_id) WHERE r.agency_id=$1 AND o.statement_id=$2 AND r.status<>'cancelled' ORDER BY r.pickup_at", agency, statement)
		if err != nil {
			return err
		}
		return t.tell("signed-"+statement, "statement_signed", map[string]any{"statement_id": statement, "order_id": o.ID, "trip_ids": trips, "pcs_id": pcs, "words": x.Words, "oath": x.Oath, "signer": x.Signer, "signed_at": x.Signed, "how": x.How, "late": x.Late, "good_until": x.Good, "fingerprint": x.SignedHash, "physician_only": x.Physician})
	})
}

// Chase asks again for signatures that are missing, and says after 21 days that the proof is complete. It says how many it asked for.
func (s *Service) Chase(ctx context.Context, agency string) (n int, err error) {
	err = s.In(ctx, agency, func(t *Tx) error {
		n = 0
		if err := t.lock(); err != nil {
			return err
		}
		type open struct {
			ID, Order, Facility string
			Before              bool
			Pickup              time.Time
			Done                *time.Time
			Auto                int    // tries of ours so far
			Physician           string // the patient's
			Told                bool
			Over                bool // no ride of the order is to come
		}
		l, err := rowsOf[open](t, `SELECT s.statement_id, o.order_id, o.facility_id, s.before_ride, o.pickup_at, (SELECT min(done_at) FROM rides r WHERE r.agency_id=$1 AND r.order_id=o.order_id AND r.status='completed'),
			(SELECT count(*) FROM tries x WHERE x.agency_id=$1 AND x.statement_id=s.statement_id AND x.by_whom='Loaded Mile')::int, coalesce((SELECT physician_id FROM physicians h WHERE h.agency_id=$1 AND h.physician_id=p.physician_id AND h.active), ''),
			EXISTS (SELECT 1 FROM outbox e WHERE e.agency_id=$1 AND e.event_id='missing-' || s.statement_id), o.state <> 'booked'
			FROM statements s JOIN orders o ON o.agency_id=s.agency_id AND o.statement_id=s.statement_id AND o.order_id=s.order_id JOIN patients p ON p.agency_id=s.agency_id AND p.patient_id=s.patient_id
			WHERE s.agency_id=$1 AND s.signed_at IS NULL AND s.void_at IS NULL AND s.refused_at IS NULL AND o.state IN ('booked','done','cancelled')`, agency)
		if err != nil {
			return err
		}
		for _, x := range l {
			if x.Done == nil {
				// The day before the ride, once.
				if x.Auto == 0 && t.Now.After(x.Pickup.Add(-24*time.Hour)) && t.Now.Before(x.Pickup) {
					if err := t.remind(x.ID, x.Order, x.Facility, x.Physician, false, "The ride is tomorrow"); err != nil {
						return err
					}
					n++
				}
				continue
			}
			since := t.Now.Sub(*x.Done)
			// A signature that had to come before the rides cannot come anymore once all are over. Only a paper that was signed in time still helps.
			if since > 21*24*time.Hour || x.Before && x.Over {
				if x.Told {
					continue
				}
				tries, err := rowsOf[Try](t, "SELECT n, at, how, whom, by_whom, note FROM tries WHERE agency_id=$1 AND statement_id=$2 ORDER BY n", agency, x.ID)
				if err != nil {
					return err
				}
				trips, err := t.words("SELECT trip_id FROM rides WHERE agency_id=$1 AND order_id=$2 AND status='completed' ORDER BY pickup_at", agency, x.Order)
				if err != nil {
					return err
				}
				if err := t.tell("missing-"+x.ID, "statement_missing", map[string]any{"statement_id": x.ID, "order_id": x.Order, "trip_ids": trips, "had_to_be_before": x.Before, "tries": tries,
					"certified_mail": slices.ContainsFunc(tries, func(y Try) bool { return y.How == "certified_mail" })}); err != nil {
					return err
				}
				if err := t.log("", "Loaded Mile", map[bool]string{true: "The rides are over, and the physician did not sign before them", false: "21 days are over without a signature"}[x.Before && x.Over], x.Order); err != nil {
					return err
				}
				continue
			}
			due := 0
			mail := func(y struct {
				After time.Duration
				Mail  bool
			}) bool {
				return y.Mail
			}
			for _, y := range need.Tries {
				if since >= y.After {
					due++
				}
			}
			made := x.Auto
			if made > 0 { // the one from the day before does not count
				var early int
				if err := t.QueryRow(ctx, "SELECT count(*) FROM tries WHERE agency_id=$1 AND statement_id=$2 AND by_whom='Loaded Mile' AND at < $3", agency, x.ID, *x.Done).Scan(&early); err != nil {
					return err
				}
				made -= early
			}
			if made >= due {
				continue
			}
			if err := t.remind(x.ID, x.Order, x.Facility, x.Physician, slices.ContainsFunc(need.Tries[made:due], mail), fmt.Sprintf("%s after the ride", many(max(1, int(since.Hours()/24)), "day", "days"))); err != nil {
				return err
			}
			// When this program was away for days, one try stands for all it missed.
			for made++; made < due; made++ {
				if _, err := t.try(x.ID, "none", "Nobody", "Loaded Mile", "This try fell out, because the program was not running"); err != nil {
					return err
				}
			}
			n++
		}
		return nil
	})
	return n, err
}

// Try is one time somebody was asked for a signature.
type Try struct {
	N    int       `json:"n"`
	At   time.Time `json:"at"`
	How  string    `json:"how"`
	Whom string    `json:"whom"`
	By   string    `json:"by"`
	Note string    `json:"note"`
}

// remind asks the physician when one is known, and else everybody at the facility who may sign.
func (t *Tx) remind(statement, order, facility, physician string, mail bool, note string) error {
	if mail {
		// The letter is for a person to print and to bring to the post office, who writes the receipt's number down.
		if err := t.tell("letter-"+statement, "certified_letter", map[string]any{"statement_id": statement, "order_id": order, "facility_id": facility, "text": "Send the certification by certified mail with a return receipt, and write the number down with the order."}); err != nil {
			return err
		}
	}
	if physician != "" {
		return t.ask(statement, physician, "Loaded Mile", note)
	}
	l, err := t.words("SELECT email FROM people WHERE agency_id=$1 AND facility_id=$2 AND active AND credential<>'' ORDER BY email", t.Agency.ID, facility)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		if l, err = t.words("SELECT email FROM people WHERE agency_id=$1 AND facility_id=$2 AND active ORDER BY email", t.Agency.ID, facility); err != nil {
			return err
		}
	}
	if len(l) == 0 {
		_, err := t.try(statement, "none", "Nobody", "Loaded Mile", note+". Nobody at the facility has a login")
		return err
	}
	n, err := t.try(statement, "email", strings.Join(l, ", "), "Loaded Mile", note)
	if err != nil {
		return err
	}
	for i, to := range l {
		if err := t.tell(fmt.Sprintf("mail-%s-%d-%d", statement, n, i), "mail", map[string]any{"to": to, "subject": "A ride still needs a signature", "text": fmt.Sprintf("A ride you ordered with %s has no signed certification yet. Sign in to read and sign it: %s/orders/%s", t.Agency.Name, t.site, order)}); err != nil {
			return err
		}
	}
	return nil
}

// Event is a message for another part.
type Event struct {
	ID     string         `json:"event_id"`
	Agency string         `json:"agency_id"`
	Type   string         `json:"type"`
	At     time.Time      `json:"at"`
	Body   map[string]any `json:"body"`
}

// Events lists what nobody took yet, the oldest first.
func (s *Service) Events(ctx context.Context, n int) ([]Event, error) {
	rows, err := s.DB.Query(ctx, "SELECT event_id, agency_id, type, at, body FROM outbox WHERE taken_at IS NULL ORDER BY seq LIMIT $1", n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.Agency, &e.Type, &e.At, &e.Body); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Ack takes one off the list. The words of a mail are dropped then, because a link in them opens a certification.
func (s *Service) Ack(ctx context.Context, agency, id string) error {
	tag, err := s.DB.Exec(ctx, "UPDATE outbox SET taken_at=coalesce(taken_at, $3), body=CASE WHEN type='mail' THEN body - 'text' ELSE body END WHERE agency_id=$1 AND event_id=$2", agency, id, s.Clock())
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNotFound
	}
	return err
}
