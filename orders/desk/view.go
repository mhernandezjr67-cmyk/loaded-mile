package desk

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Ride is one way of an order, as it stands in dispatch.
type Ride struct {
	Trip, Leg, Day, Status string
	Pickup                 time.Time
	ETA                    *time.Time
	Vehicle                string
	Done                   *time.Time
}

// Line is one order in a list.
type Line struct {
	Order     Order
	Patient   string
	From, To  string
	Facility  string
	Ride      *Ride  // the next one, or the last when all are over
	Statement string // open, signed, refused, void or empty
	Done      bool   // a ride was driven
}

const lineSQL = `SELECT o.order_id, p.name, a.name, b.name, f.name, coalesce(CASE WHEN s.signed_at IS NOT NULL THEN 'signed' WHEN s.void_at IS NOT NULL THEN 'void' WHEN s.refused_at IS NOT NULL THEN 'refused' WHEN s.statement_id IS NOT NULL THEN 'open' END, ''),
	EXISTS (SELECT 1 FROM rides r WHERE r.agency_id=o.agency_id AND r.order_id=o.order_id AND r.status='completed')
	FROM orders o JOIN patients p ON p.agency_id=o.agency_id AND p.patient_id=o.patient_id JOIN places a ON a.agency_id=o.agency_id AND a.place_id=o.origin_id JOIN places b ON b.agency_id=o.agency_id AND b.place_id=o.destination_id
	JOIN facilities f ON f.agency_id=o.agency_id AND f.facility_id=o.facility_id LEFT JOIN statements s ON s.agency_id=o.agency_id AND s.statement_id=o.statement_id WHERE o.agency_id=$1 `

func (t *Tx) lines(where string, a ...any) ([]Line, error) {
	type words struct {
		ID, Patient, From, To, Facility, Statement string
		Done                                       bool
	}
	w, err := rowsOf[words](t, lineSQL+where, append([]any{t.Agency.ID}, a...)...)
	if err != nil || len(w) == 0 {
		return nil, err
	}
	ids := make([]string, len(w))
	for i, x := range w {
		ids[i] = x.ID
	}
	l, err := t.orders("AND order_id = ANY($2)", ids)
	if err != nil {
		return nil, err
	}
	rows, err := t.Query(t.ctx, "SELECT order_id, trip_id, leg, day::text, status, pickup_at, eta, vehicle, done_at FROM rides WHERE agency_id=$1 AND order_id = ANY($2) ORDER BY pickup_at, trip_id", t.Agency.ID, ids)
	if err != nil {
		return nil, err
	}
	next := map[string]*Ride{}
	var id string
	var r Ride
	if _, err := pgx.ForEachRow(rows, []any{&id, &r.Trip, &r.Leg, &r.Day, &r.Status, &r.Pickup, &r.ETA, &r.Vehicle, &r.Done}, func() error {
		if old := next[id]; old == nil || old.Status == "completed" || old.Status == "cancelled" {
			x := r
			x.in(t.Now.Location())
			next[id] = &x
		}
		return nil
	}); err != nil {
		return nil, err
	}
	out := make([]Line, 0, len(w))
	for _, x := range w {
		i := slices.IndexFunc(l, func(o Order) bool { return o.ID == x.ID })
		out = append(out, Line{l[i], x.Patient, x.From, x.To, x.Facility, next[x.ID], x.Statement, x.Done})
	}
	return out, nil
}

func (r *Ride) in(loc *time.Location) {
	r.Pickup = r.Pickup.In(loc)
	for _, p := range []**time.Time{&r.ETA, &r.Done} {
		if *p != nil {
			x := (**p).In(loc)
			*p = &x
		}
	}
}

// Home is what somebody at a facility sees first.
type Home struct {
	Agency   *Agency
	Facility *Facility
	Coming   []Line // drafts and rides that are still to come
	ToSign   []Line // a signature is missing
	Past     []Line
}

// Home lists a facility's orders.
func (s *Service) Home(ctx context.Context, p *Person) (h *Home, err error) {
	if p == nil {
		return nil, ErrNotFound
	}
	err = s.In(ctx, p.Agency, func(t *Tx) error {
		h = &Home{Agency: t.Agency}
		if h.Facility, err = t.facility(p.Facility); err != nil {
			return err
		}
		if h.Coming, err = t.lines("AND o.facility_id=$2 AND o.state IN ('draft','placed','booked','refused','cancelling') ORDER BY o.pickup_at, o.number LIMIT 300", p.Facility); err != nil {
			return err
		}
		if h.Past, err = t.lines("AND o.facility_id=$2 AND o.state IN ('done','cancelled') ORDER BY o.pickup_at DESC, o.number DESC LIMIT 60", p.Facility); err != nil {
			return err
		}
		h.ToSign, err = t.lines("AND o.facility_id=$2 AND o.state <> 'draft' AND s.statement_id IS NOT NULL AND s.order_id=o.order_id AND s.signed_at IS NULL AND s.void_at IS NULL AND s.refused_at IS NULL AND NOT (s.before_ride AND o.state IN ('done','cancelled')) ORDER BY o.pickup_at LIMIT 300", p.Facility)
		return err
	})
	return h, err
}

// Full is one order with everything about it.
type Full struct {
	Line
	Agency     *Agency
	Fac        *Facility
	Born       string
	Payer      string
	Member     string
	Physician  string // the ID of the patient's
	Rides      []Ride
	Cert       *Statement
	Tries      []Try
	Physicians []Physician // of this facility
	Log        []Entry
	Versions   []Version
	Uncovered  []string // days that a signature does not reach
}

// Version is one set of answers.
type Version struct {
	N       int
	Vehicle string
	By      string
	At      time.Time
}

// Entry is one line of the log.
type Entry struct {
	At        time.Time
	Who, What string
	About     string
}

func (t *Tx) full(id, facility string, office bool) (*Full, error) {
	l, err := t.lines("AND o.order_id=$2 AND ($3='' OR o.facility_id=$3)", id, facility)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, ErrNotFound
	}
	f := &Full{Line: l[0], Agency: t.Agency}
	if f.Fac, err = t.facility(f.Order.Facility); err != nil {
		return nil, err
	}
	if err := t.QueryRow(t.ctx, "SELECT p.born::text, coalesce(y.name, ''), p.member_id, p.physician_id FROM patients p LEFT JOIN payers y USING (agency_id, payer_id) WHERE p.agency_id=$1 AND p.patient_id=$2", t.Agency.ID, f.Order.Patient).Scan(&f.Born, &f.Payer, &f.Member, &f.Physician); err != nil {
		return nil, err
	}
	loc := t.Now.Location()
	if f.Rides, err = rowsOf[Ride](t, "SELECT trip_id, leg, day::text, status, pickup_at, eta, vehicle, done_at FROM rides WHERE agency_id=$1 AND order_id=$2 ORDER BY pickup_at, trip_id", t.Agency.ID, id); err != nil {
		return nil, err
	}
	for i := range f.Rides {
		f.Rides[i].in(loc)
	}
	if f.Order.Statement != "" {
		if f.Cert, err = t.statement(f.Order.Statement); err != nil {
			return nil, err
		}
		if f.Tries, err = rowsOf[Try](t, "SELECT n, at, how, whom, by_whom, note FROM tries WHERE agency_id=$1 AND statement_id=$2 ORDER BY n", t.Agency.ID, f.Order.Statement); err != nil {
			return nil, err
		}
		for i := range f.Tries {
			f.Tries[i].At = f.Tries[i].At.In(loc)
		}
		if f.Cert.Signed != nil && f.Cert.Physician {
			signed := f.Cert.Signed.Format(time.DateOnly)
			for _, d := range f.Order.Days() {
				if d < signed || f.Cert.Good != nil && d > *f.Cert.Good {
					f.Uncovered = append(f.Uncovered, d)
				}
			}
		}
	}
	if f.Physicians, err = rowsOf[Physician](t, "SELECT physician_id, name, credential, npi, email FROM physicians WHERE agency_id=$1 AND facility_id=$2 AND active ORDER BY name", t.Agency.ID, f.Order.Facility); err != nil {
		return nil, err
	}
	if f.Versions, err = rowsOf[Version](t, "SELECT version, vehicle, by_whom, at FROM answers WHERE agency_id=$1 AND order_id=$2 ORDER BY version", t.Agency.ID, id); err != nil {
		return nil, err
	}
	f.Log, err = rowsOf[Entry](t, "SELECT at, who, what, about FROM log WHERE agency_id=$1 AND about=$2 AND ($3 OR facility_id<>'') ORDER BY id DESC LIMIT 100", t.Agency.ID, id, office)
	for i := range f.Log {
		f.Log[i].At = f.Log[i].At.In(loc)
	}
	return f, err
}

// One is an order for somebody at its facility.
func (s *Service) One(ctx context.Context, p *Person, id string) (f *Full, err error) {
	if p == nil {
		return nil, ErrNotFound
	}
	err = s.In(ctx, p.Agency, func(t *Tx) error { f, err = t.full(id, p.Facility, false); return err })
	return f, err
}

// Choices is what the form offers.
type Choices struct {
	Agency   *Agency
	Facility *Facility
	Places   []Place
	Payers   []Payer
	Patients []Patient
}

// Choices lists places, insurers and the facility's patients.
func (s *Service) Choices(ctx context.Context, p *Person) (c *Choices, err error) {
	if p == nil {
		return nil, ErrNotFound
	}
	err = s.In(ctx, p.Agency, func(t *Tx) error {
		c = &Choices{Agency: t.Agency}
		if c.Facility, err = t.facility(p.Facility); err != nil {
			return err
		}
		if c.Places, err = rowsOf[Place](t, "SELECT place_id, name, kind FROM places WHERE agency_id=$1 AND NOT gone AND kind<>'base' AND place_id<>$2 ORDER BY name", p.Agency, c.Facility.PlaceID); err != nil {
			return err
		}
		if c.Payers, err = rowsOf[Payer](t, "SELECT payer_id, name, kind FROM payers WHERE agency_id=$1 AND NOT gone ORDER BY name", p.Agency); err != nil {
			return err
		}
		c.Patients, err = rowsOf[Patient](t, "SELECT patient_id, name, born::text, payer_id, member_id, physician_id FROM patients WHERE agency_id=$1 AND facility_id=$2 ORDER BY name, born LIMIT 2000", p.Agency, p.Facility)
		return err
	})
	return c, err
}

// Board is what the office sees of one agency.
type Board struct {
	Agency     *Agency
	Trouble    []Line // not booked, or something is in the way
	Refused    []Line // somebody did not sign because it is not right
	Missing    []Line // driven, and no signature
	Switched   []Line // the answers were changed after somebody saw what they lead to
	Coming     []Line
	Letters    []Line // a certified letter has to go out
	Facilities []Score
}

// Score is how a facility does.
type Score struct {
	Facility
	Orders int
	Driven int // with a certification that Medicare wants
	Before int // of those, signed before the ride
	Signed int
	Van    int // asked for, and a wheelchair van was enough
	People int
}

// Board gathers it.
func (s *Service) Board(ctx context.Context, o *Office, agency string) (b *Board, err error) {
	if err := o.must(agency, "look"); err != nil {
		return nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		b = &Board{Agency: t.Agency}
		for _, x := range []struct {
			to    *[]Line
			where string
			args  []any
		}{
			{&b.Trouble, "AND (o.state='refused' AND o.pickup_at > $2 OR o.state IN ('placed','cancelling') AND o.trouble<>'') ORDER BY o.pickup_at LIMIT 200", []any{t.Now.Add(-48 * time.Hour)}},
			{&b.Refused, "AND s.refused_at IS NOT NULL AND s.void_at IS NULL AND s.signed_at IS NULL AND s.order_id=o.order_id ORDER BY o.pickup_at LIMIT 200", nil},
			{&b.Missing, "AND s.signed_at IS NULL AND s.void_at IS NULL AND s.statement_id IS NOT NULL AND s.order_id=o.order_id AND EXISTS (SELECT 1 FROM rides r WHERE r.agency_id=o.agency_id AND r.order_id=o.order_id AND r.status='completed') ORDER BY o.pickup_at LIMIT 200", nil},
			{&b.Switched, "AND o.state<>'draft' AND o.placed_at > $2 AND (SELECT count(DISTINCT vehicle) FROM answers w WHERE w.agency_id=o.agency_id AND w.order_id=o.order_id AND w.vehicle<>'ask') > 1 ORDER BY o.placed_at DESC LIMIT 100", []any{t.Now.AddDate(0, 0, -30)}},
			{&b.Coming, "AND o.state IN ('placed','booked') ORDER BY o.pickup_at LIMIT 200", nil},
			{&b.Letters, "AND s.signed_at IS NULL AND s.void_at IS NULL AND s.order_id=o.order_id AND EXISTS (SELECT 1 FROM outbox e WHERE e.agency_id=o.agency_id AND e.event_id='letter-' || s.statement_id) AND NOT EXISTS (SELECT 1 FROM tries y WHERE y.agency_id=o.agency_id AND y.statement_id=s.statement_id AND y.how='certified_mail') ORDER BY o.pickup_at LIMIT 200", nil},
		} {
			if *x.to, err = t.lines(x.where, x.args...); err != nil {
				return err
			}
		}
		rows, err := t.Query(ctx, `SELECT f.facility_id, f.name, f.place_id, f.phone, f.active, p.kind,
			(SELECT count(*) FROM orders o WHERE o.agency_id=$1 AND o.facility_id=f.facility_id AND o.placed_at > $2)::int,
			coalesce(c.driven, 0)::int, coalesce(c.before, 0)::int, coalesce(c.signed, 0)::int,
			(SELECT count(*) FROM orders o WHERE o.agency_id=$1 AND o.facility_id=f.facility_id AND o.placed_at > $2 AND o.advice->>'vehicle'='van')::int,
			(SELECT count(*) FROM people x WHERE x.agency_id=$1 AND x.facility_id=f.facility_id AND x.active)::int
			FROM facilities f JOIN places p USING (agency_id, place_id)
			LEFT JOIN LATERAL (SELECT count(*) AS driven, count(*) FILTER (WHERE s.signed_at <= d.at) AS before, count(*) FILTER (WHERE s.signed_at IS NOT NULL) AS signed FROM orders o JOIN statements s USING (agency_id, statement_id),
				LATERAL (SELECT min(pickup_at) AS at FROM rides r WHERE r.agency_id=$1 AND r.order_id=o.order_id AND r.status='completed') d WHERE o.agency_id=$1 AND o.facility_id=f.facility_id AND o.placed_at > $2 AND d.at IS NOT NULL) c ON true
			WHERE f.agency_id=$1 ORDER BY f.name`, agency, t.Now.AddDate(0, 0, -90))
		if err != nil {
			return err
		}
		b.Facilities, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (x Score, err error) {
			err = r.Scan(&x.ID, &x.Name, &x.PlaceID, &x.Phone, &x.Active, &x.Kind, &x.Orders, &x.Driven, &x.Before, &x.Signed, &x.Van, &x.People)
			return x, err
		})
		return err
	})
	return b, err
}

// OfficeOne is an order for the office.
func (s *Service) OfficeOne(ctx context.Context, o *Office, agency, id string) (f *Full, err error) {
	if err := o.must(agency, "look"); err != nil {
		return nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) error { f, err = t.full(id, "", true); return err })
	return f, err
}

// FacilityPage is a facility with its people, for the office.
type FacilityPage struct {
	Agency   *Agency
	Facility *Facility
	People   []Person
	Places   []Place
}

// Facility finds one for the office.
func (s *Service) Facility(ctx context.Context, o *Office, agency, id string) (f *FacilityPage, err error) {
	if err := o.must(agency, "look"); err != nil {
		return nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		f = &FacilityPage{Agency: t.Agency}
		if f.Facility, err = t.facility(id); err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		f.People, err = s.People(ctx, agency, id)
	}
	return f, err
}

// FreePlaces are places of dispatch that are no facility here yet.
func (s *Service) FreePlaces(ctx context.Context, o *Office, agency string) (l []Place, a *Agency, err error) {
	if err := o.must(agency, "look"); err != nil {
		return nil, nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		a = t.Agency
		l, err = rowsOf[Place](t, "SELECT place_id, name, kind FROM places p WHERE agency_id=$1 AND NOT gone AND kind IN ('nursing_home','hospital','dialysis','clinic') AND NOT EXISTS (SELECT 1 FROM facilities f WHERE f.agency_id=$1 AND f.place_id=p.place_id) ORDER BY name", agency)
		return err
	})
	return l, a, err
}

// AddFacility lets a place order here.
func (s *Service) AddFacility(ctx context.Context, o *Office, agency, place, phone string) (id string, err error) {
	if err := o.must(agency, "manage"); err != nil {
		return "", err
	}
	if !text(phone, 0, 40) {
		return "", bad("bad_phone", "The phone number is too long.")
	}
	id = newID("FAC-")
	return id, s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		tag, err := t.Exec(ctx, "INSERT INTO facilities (agency_id, facility_id, name, place_id, phone) SELECT $1, $2, name, place_id, $4 FROM places p WHERE agency_id=$1 AND place_id=$3 AND NOT gone AND kind<>'base' AND NOT EXISTS (SELECT 1 FROM facilities f WHERE f.agency_id=$1 AND f.place_id=p.place_id)", agency, id, place, phone)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return clash("no_place", "This place is not in dispatch, or it orders here already.")
		}
		return t.log("", o.Name, "Let a facility order here", id)
	})
}

// SetFacility opens or closes a facility's orders.
func (s *Service) SetFacility(ctx context.Context, o *Office, agency, id string, active bool) error {
	if err := o.must(agency, "manage"); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		tag, err := t.Exec(ctx, "UPDATE facilities SET active=$3 WHERE agency_id=$1 AND facility_id=$2", agency, id, active)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return t.log("", o.Name, map[bool]string{true: "Opened orders for the facility", false: "Closed orders for the facility"}[active], id)
	})
}
