package core

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type NewPatient struct {
	Name      string `json:"name"`
	BirthDate string `json:"birth_date"`
	Weight    int    `json:"weight_lb"`
}

// NewPlace is an address typed in during the call.
type NewPlace struct {
	Name    string  `json:"name"`
	Kind    string  `json:"kind"`
	Address string  `json:"address"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
}

type ReturnRide struct {
	PickupAt time.Time `json:"pickup_at"`
	WillCall bool      `json:"will_call"`
}

type Booking struct {
	Priority       string      `json:"priority"`
	Level          string      `json:"level"`
	PatientID      string      `json:"patient_id"`
	NewPatient     *NewPatient `json:"new_patient"`
	CallerName     string      `json:"caller_name"`
	CallerPhone    string      `json:"caller_phone"`
	OriginID       string      `json:"origin_id"`
	NewOrigin      *NewPlace   `json:"new_origin"`
	DestinationID  string      `json:"destination_id"`
	PickupAt       *time.Time  `json:"pickup_at"`
	AppointmentAt  *time.Time  `json:"appointment_at"`
	Return         *ReturnRide `json:"return"`
	Reason         string      `json:"reason"`
	WhyAmbulance   string      `json:"why_ambulance"`
	PayerID        string      `json:"payer_id"`
	MemberID       string      `json:"member_id"`
	AllowDuplicate bool        `json:"allow_duplicate"`
}

func null(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (o *op) point(placeID string) (Point, error) {
	var p Point
	err := o.QueryRow(o.ctx, `SELECT lat, lon FROM places WHERE agency_id=$1 AND place_id=$2`, o.AgencyID, placeID).Scan(&p.Lat, &p.Lon)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, bad("unknown_place", "Place %q is not in this agency.", placeID)
	}
	return p, err
}

// estimate gives road miles in tenths and a price in whole cents, rounded half up.
func (o *op) estimate(from, to, level string) (tenths int, cents int64, err error) {
	a, err := o.point(from)
	if err != nil {
		return
	}
	b, err := o.point(to)
	if err != nil {
		return
	}
	tenths = int(math.Round(Miles(a, b) * 10))
	var base, per int64
	err = o.QueryRow(o.ctx, `SELECT base_cents, per_mile_cents FROM rates WHERE agency_id=$1 AND level=$2`, o.AgencyID, level).Scan(&base, &per)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, bad("no_rate", "This agency has no rate for level %q.", level)
	}
	return tenths, base + (per*int64(tenths)+5)/10, err
}

type leg struct {
	repeatID, roundID, name, from, to string
	pickup                            time.Time
	appt                              *time.Time
	willCall                          bool
}

func (o *op) insertTrip(b *Booking, l leg, actor string) (string, error) {
	miles, cents, err := o.estimate(l.from, l.to, b.Level)
	if err != nil {
		return "", err
	}
	id := o.s.NewID("TRP")
	if err := o.exec(`INSERT INTO trips (trip_id, agency_id, repeat_id, round_id, leg, service_date, priority, level, patient_id, caller_name, caller_phone,
		origin_id, destination_id, pickup_at, appointment_at, will_call, reason, why_ambulance, payer_id, member_id, miles_estimated_tenths, quote_cents, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23)`,
		id, o.AgencyID, null(l.repeatID), null(l.roundID), l.name, o.date(l.pickup), b.Priority, b.Level, null(b.PatientID), b.CallerName, b.CallerPhone,
		l.from, l.to, l.pickup, l.appt, l.willCall, strings.TrimSpace(b.Reason), strings.TrimSpace(b.WhyAmbulance), null(b.PayerID), strings.TrimSpace(b.MemberID),
		miles, cents, o.now); err != nil {
		return "", err
	}
	return id, o.log(actor, "booked", id, "%s %s %s", b.Priority, b.Level, l.name)
}

type Booked struct {
	Trips       []*Trip      `json:"trips"`
	Suggestions []Suggestion `json:"suggestions"` // for the first trip
}

// Book takes a call. Missing paperwork is reported back, never a reason to refuse the ride.
func (s *Service) Book(ctx context.Context, agencyID, dispatcher string, b Booking) (*Booked, error) {
	var ids []string
	err := s.run(ctx, agencyID, true, func(o *op) error {
		ids = nil
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if b.Priority != "emergency" && b.Priority != "urgent" && b.Priority != "scheduled" {
			return bad("bad_priority", "Priority is emergency, urgent or scheduled.")
		}
		if levelRank[b.Level] == 0 {
			return bad("bad_level", "Level is WC, BLS, ALS or CCT.")
		}
		if b.Priority == "emergency" && b.Level == "WC" {
			return bad("bad_level", "An emergency cannot go by wheelchair van.")
		}
		pickup := o.now
		if b.PickupAt != nil && b.Priority != "emergency" {
			pickup = b.PickupAt.In(o.loc)
		} else if b.Priority == "scheduled" {
			return bad("pickup_missing", "A scheduled trip needs a pickup time.")
		}
		if pickup.Before(o.now.Add(-2*time.Hour)) || pickup.After(o.now.AddDate(1, 0, 0)) {
			return bad("bad_pickup", "Pickup time is in the past or more than a year away.")
		}
		if b.AppointmentAt != nil && !b.AppointmentAt.After(pickup) {
			return bad("bad_appointment", "The appointment has to be after the pickup.")
		}
		if b.Return != nil && !b.Return.PickupAt.After(pickup) {
			return bad("bad_return", "The return pickup has to be after the first pickup.")
		}
		if b.NewPatient != nil && b.PatientID == "" {
			if strings.TrimSpace(b.NewPatient.Name) == "" {
				return bad("patient_name_missing", "A new patient needs a name.")
			}
			b.PatientID = o.s.NewID("PAT")
			var weight *int
			if b.NewPatient.Weight < 0 || b.NewPatient.Weight > 2000 {
				return bad("bad_weight", "The weight is in pounds, from 1 to 2000. Leave it out when nobody knows it.")
			}
			if b.NewPatient.Weight > 0 {
				weight = &b.NewPatient.Weight
			}
			if err := o.exec(`INSERT INTO patients (patient_id, agency_id, name, birth_date, weight_lb, payer_id, member_id) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
				b.PatientID, o.AgencyID, strings.TrimSpace(b.NewPatient.Name), null(b.NewPatient.BirthDate), weight, null(b.PayerID), strings.TrimSpace(b.MemberID)); err != nil {
				return err
			}
		} else if b.PatientID != "" && b.PayerID == "" { // use the insurance already on file
			var payer *string
			var member string
			err := o.QueryRow(o.ctx, `SELECT payer_id, member_id FROM patients WHERE agency_id=$1 AND patient_id=$2`, o.AgencyID, b.PatientID).Scan(&payer, &member)
			if errors.Is(err, pgx.ErrNoRows) {
				return bad("unknown_patient", "That patient is not in this agency.")
			} else if err != nil {
				return err
			}
			if payer != nil {
				b.PayerID, b.MemberID = *payer, member
			}
		}
		if b.PatientID == "" && b.Priority != "emergency" {
			return bad("patient_missing", "Only an emergency can be booked without a patient.")
		}
		if b.NewOrigin != nil && b.OriginID == "" {
			n := b.NewOrigin
			if n.Kind == "" {
				n.Kind = "scene"
			}
			if n.Lat == 0 && n.Lon == 0 {
				return bad("bad_place", "A new pickup address needs a map position.")
			}
			if math.Abs(n.Lat) > 90 || math.Abs(n.Lon) > 180 {
				return bad("bad_place", "That map position is not on this planet.")
			}
			b.OriginID = o.s.NewID("PLC")
			if err := o.exec(`INSERT INTO places (place_id, agency_id, name, kind, address, lat, lon) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
				b.OriginID, o.AgencyID, n.Name, n.Kind, n.Address, n.Lat, n.Lon); err != nil {
				return err
			}
		}
		if b.PatientID != "" && !b.AllowDuplicate {
			var other string
			err := o.QueryRow(o.ctx, `SELECT trip_id FROM trips WHERE agency_id=$1 AND patient_id=$2 AND status NOT IN ('completed','cancelled')
				AND origin_id=$3 AND pickup_at BETWEEN $4 AND $5 LIMIT 1`, o.AgencyID, b.PatientID, b.OriginID, pickup.Add(-time.Hour), pickup.Add(time.Hour)).Scan(&other)
			if err == nil {
				return conflict("possible_duplicate", "This patient already has trip %s from there within an hour. Send allow_duplicate to book anyway.", other)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		round := ""
		if b.Return != nil {
			round = o.s.NewID("RND")
		}
		id, err := o.insertTrip(&b, leg{roundID: round, name: "out", from: b.OriginID, to: b.DestinationID, pickup: pickup, appt: b.AppointmentAt}, dispatcher)
		if err != nil {
			return err
		}
		ids = append(ids, id)
		if b.Return != nil {
			back := b
			if back.Priority == "emergency" {
				back.Priority = "scheduled"
			}
			id, err := o.insertTrip(&back, leg{roundID: round, name: "return", from: b.DestinationID, to: b.OriginID,
				pickup: b.Return.PickupAt.In(o.loc), willCall: b.Return.WillCall}, dispatcher)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return o.linkPaperwork()
	})
	if err != nil {
		return nil, err
	}
	out := &Booked{Trips: []*Trip{}}
	if out.Suggestions, err = s.Suggest(ctx, agencyID, ids[0]); err != nil {
		return nil, err
	}
	err = s.run(ctx, agencyID, false, func(o *op) error {
		out.Trips, err = o.trips(`AND t.trip_id = ANY($2) ORDER BY t.pickup_at`, ids)
		return err
	})
	return out, err
}

type Repeat struct {
	RepeatID         string  `json:"repeat_id" db:"repeat_id"`
	PatientID        string  `json:"patient_id" db:"patient_id"`
	PatientName      string  `json:"patient_name" db:"patient_name"`
	OriginID         string  `json:"origin_id" db:"origin_id"`
	OriginName       string  `json:"origin_name" db:"origin_name"`
	DestinationID    string  `json:"destination_id" db:"destination_id"`
	DestinationName  string  `json:"destination_name" db:"destination_name"`
	Level            string  `json:"level" db:"level"`
	Weekdays         []int   `json:"weekdays" db:"weekdays"` // 0 is Sunday
	PickupLocal      string  `json:"pickup_local" db:"pickup_local"`
	AppointmentLocal string  `json:"appointment_local" db:"appointment_local"`
	ReturnLocal      *string `json:"return_local" db:"return_local"`
	Reason           string  `json:"reason" db:"reason"`
	WhyAmbulance     string  `json:"why_ambulance" db:"why_ambulance"`
	StartDate        string  `json:"start_date" db:"start_date"`
	EndDate          *string `json:"end_date" db:"end_date"`
	Active           bool    `json:"active" db:"active"`
}

const repeatSelect = `SELECT r.repeat_id, r.patient_id, p.name AS patient_name, r.origin_id, a.name AS origin_name, r.destination_id, b.name AS destination_name,
	r.level, r.weekdays, to_char(r.pickup_local,'HH24:MI') AS pickup_local, to_char(r.appointment_local,'HH24:MI') AS appointment_local,
	to_char(r.return_local,'HH24:MI') AS return_local, r.reason, r.why_ambulance, r.start_date::text AS start_date, r.end_date::text AS end_date, r.active
	FROM repeat_rides r JOIN patients p USING (patient_id) JOIN places a ON a.agency_id = r.agency_id AND a.place_id = r.origin_id JOIN places b ON b.agency_id = r.agency_id AND b.place_id = r.destination_id
	WHERE r.agency_id = $1 `

func (s *Service) Repeats(ctx context.Context, agencyID string) (out []Repeat, err error) {
	err = s.run(ctx, agencyID, false, func(o *op) error {
		out, err = collect[Repeat](o, repeatSelect+`ORDER BY r.active DESC, p.name`, o.AgencyID)
		return err
	})
	return
}

// AddRepeat books a standing ride once. The autopilot creates its trips from then on.
func (s *Service) AddRepeat(ctx context.Context, agencyID, dispatcher string, r Repeat) (id string, err error) {
	err = s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		pick, err := o.wall(r.StartDate, r.PickupLocal, 0)
		if err != nil {
			return err
		}
		appt, err := o.wall(r.StartDate, r.AppointmentLocal, 0)
		if err != nil {
			return err
		}
		if !appt.After(pick) {
			return bad("bad_appointment", "The appointment has to be after the pickup.")
		}
		if r.ReturnLocal != nil {
			back, err := o.wall(r.StartDate, *r.ReturnLocal, 0)
			if err != nil {
				return err
			}
			if !back.After(appt) {
				return bad("bad_return", "The return has to be after the appointment, on the same day.")
			}
		}
		if _, _, err := o.estimate(r.OriginID, r.DestinationID, r.Level); err != nil {
			return err
		}
		id = o.s.NewID("RPT")
		if err := o.exec(`INSERT INTO repeat_rides (repeat_id, agency_id, patient_id, origin_id, destination_id, level, weekdays, pickup_local, appointment_local,
			return_local, reason, why_ambulance, start_date, end_date) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			id, o.AgencyID, r.PatientID, r.OriginID, r.DestinationID, r.Level, r.Weekdays, r.PickupLocal, r.AppointmentLocal, r.ReturnLocal,
			strings.TrimSpace(r.Reason), strings.TrimSpace(r.WhyAmbulance), r.StartDate, r.EndDate); err != nil {
			return err
		}
		if err := o.log(dispatcher, "repeat_added", id, "pickup %s", r.PickupLocal); err != nil {
			return err
		}
		if _, err := o.makeRepeatTrips(); err != nil {
			return err
		}
		return o.linkPaperwork()
	})
	return
}

// SkipRepeat cancels one day of a standing ride and keeps it from being created again.
func (s *Service) SkipRepeat(ctx context.Context, agencyID, dispatcher, repeatID, date, reason string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if strings.TrimSpace(reason) == "" {
			return bad("reason_missing", "Say why this day is skipped.")
		}
		var ok bool
		if err := o.QueryRow(o.ctx, `SELECT EXISTS (SELECT 1 FROM repeat_rides WHERE agency_id=$1 AND repeat_id=$2)`, o.AgencyID, repeatID).Scan(&ok); err != nil {
			return err
		} else if !ok {
			return missing("Repeat ride")
		}
		if err := o.exec(`INSERT INTO repeat_skips VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, repeatID, date, reason); err != nil {
			return err
		}
		return o.cancelWhere(dispatcher, "skipped: "+reason, `AND t.repeat_id = $2 AND t.service_date = $3::date AND t.status IN ('booked','assigned') AND NOT t.needs_relief`, repeatID, date)
	})
}

// EndRepeat stops a standing ride after a date and cancels the trips already made beyond it.
func (s *Service) EndRepeat(ctx context.Context, agencyID, dispatcher, repeatID, lastDate, reason string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if strings.TrimSpace(reason) == "" {
			return bad("reason_missing", "Say why this ride is ending.")
		}
		tag, err := o.Exec(o.ctx, `UPDATE repeat_rides SET end_date = $3::date, active = ($3::date >= $4::date) WHERE agency_id=$1 AND repeat_id=$2`,
			o.AgencyID, repeatID, lastDate, o.date(o.now))
		if err != nil {
			return err
		} else if tag.RowsAffected() == 0 {
			return missing("Repeat ride")
		}
		if err := o.log(dispatcher, "repeat_ended", repeatID, "last day %s: %s", lastDate, reason); err != nil {
			return err
		}
		return o.cancelWhere(dispatcher, "repeat ride ended: "+reason, `AND t.repeat_id = $2 AND t.service_date > $3::date AND t.status IN ('booked','assigned') AND NOT t.needs_relief`, repeatID, lastDate)
	})
}

func (o *op) cancelWhere(actor, reason, where string, args ...any) error {
	list, err := o.trips(where, args...)
	if err != nil {
		return err
	}
	for _, t := range list {
		if err := o.cancel(t, actor, reason); err != nil {
			return err
		}
	}
	return nil
}

func (o *op) cancel(t *Trip, actor, reason string) error {
	if err := o.exec(`UPDATE trips SET status='cancelled', cancelled_at=$2, cancel_reason=$3, pcs_id=NULL, auth_id=NULL WHERE trip_id=$1`, t.TripID, o.now, reason); err != nil {
		return err
	}
	return o.log(actor, "cancelled", t.TripID, "%s", reason)
}

// makeRepeatTrips creates every standing trip from today to the book-ahead date. Running it again changes nothing.
func (o *op) makeRepeatTrips() (int, error) {
	today := o.date(o.now)
	type due struct {
		Repeat
		Date   string  `db:"day"`
		Payer  *string `db:"payer_id"`
		Member string  `db:"member_id"`
	}
	list, err := collect[due](o, `SELECT q.*, d.day::date::text AS day, p.payer_id, p.member_id FROM (`+repeatSelect+`AND r.active) q
		JOIN patients p USING (patient_id)
		CROSS JOIN generate_series($2::date, $2::date + $3::int, interval '1 day') AS d(day)
		WHERE extract(dow FROM d.day)::int = ANY(q.weekdays) AND d.day >= q.start_date::date AND (q.end_date IS NULL OR d.day <= q.end_date::date)
		AND NOT EXISTS (SELECT 1 FROM repeat_skips k WHERE k.repeat_id = q.repeat_id AND k.service_date = d.day)
		AND NOT EXISTS (SELECT 1 FROM trips t WHERE t.repeat_id = q.repeat_id AND t.service_date = d.day)
		ORDER BY d.day, q.repeat_id`, o.AgencyID, today, o.BookAhead)
	if err != nil {
		return 0, err
	}
	made := 0
	for _, r := range list {
		pickup, err := o.wall(r.Date, r.PickupLocal, 0)
		if err != nil {
			return made, err
		}
		if pickup.Before(o.now) { // set up after today's pickup time; start next time
			continue
		}
		appt, err := o.wall(r.Date, r.AppointmentLocal, 0)
		if err != nil {
			return made, err
		}
		b := &Booking{Priority: "scheduled", Level: r.Level, PatientID: r.PatientID, Reason: r.Reason, WhyAmbulance: r.WhyAmbulance, MemberID: r.Member}
		if r.Payer != nil {
			b.PayerID = *r.Payer
		}
		round := r.RepeatID + "/" + r.Date
		if _, err := o.insertTrip(b, leg{r.RepeatID, round, "out", r.OriginID, r.DestinationID, pickup, &appt, false}, Autopilot); err != nil {
			return made, err
		}
		made++
		if r.ReturnLocal != nil {
			back, err := o.wall(r.Date, *r.ReturnLocal, 0)
			if err != nil {
				return made, err
			}
			if _, err := o.insertTrip(b, leg{r.RepeatID, round, "return", r.DestinationID, r.OriginID, back, nil, true}, Autopilot); err != nil {
				return made, err
			}
			made++
		}
	}
	return made, nil
}

type PCS struct {
	PatientID   string `json:"patient_id"`
	SignerName  string `json:"signer_name"`
	SignerRole  string `json:"signer_role"`
	SignedDate  string `json:"signed_date"`
	ExpiresDate string `json:"expires_date"`
	RepeatUse   bool   `json:"repeat_use"`
}

// RecordPCS files a signed PCS that somebody has in hand.
func (s *Service) RecordPCS(ctx context.Context, agencyID, dispatcher string, p PCS) (id string, err error) {
	err = s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if strings.TrimSpace(p.SignerName) == "" || p.SignedDate == "" {
			return bad("not_signed", "A PCS needs the signer's name and the date they signed. It cannot be filed unsigned.")
		}
		if p.SignedDate > o.date(o.now) {
			return bad("signed_in_future", "The signed date is in the future.")
		}
		id = o.s.NewID("PCS")
		if err := o.exec(`INSERT INTO pcs VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, o.AgencyID, p.PatientID, strings.TrimSpace(p.SignerName), p.SignerRole,
			p.SignedDate, p.ExpiresDate, p.RepeatUse, dispatcher); err != nil {
			return err
		}
		if err := o.log(dispatcher, "pcs_recorded", id, "signed %s, good to %s", p.SignedDate, p.ExpiresDate); err != nil {
			return err
		}
		return o.linkPaperwork()
	})
	return
}

type Authorization struct {
	PatientID    string `json:"patient_id"`
	PayerID      string `json:"payer_id"`
	AuthNumber   string `json:"auth_number"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
	TripsAllowed int    `json:"trips_allowed"`
}

func (s *Service) RecordAuth(ctx context.Context, agencyID, dispatcher string, a Authorization) (id string, err error) {
	err = s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if a.TripsAllowed < 1 || a.TripsAllowed > 10000 {
			return bad("bad_trips_allowed", "The number of trips allowed is from 1 to 10000.")
		}
		id = o.s.NewID("AUT")
		if err := o.exec(`INSERT INTO authorizations VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, o.AgencyID, a.PatientID, a.PayerID,
			strings.TrimSpace(a.AuthNumber), a.StartDate, a.EndDate, a.TripsAllowed, dispatcher); err != nil {
			return err
		}
		if err := o.log(dispatcher, "auth_recorded", id, "%s to %s, %d trips", a.StartDate, a.EndDate, a.TripsAllowed); err != nil {
			return err
		}
		return o.linkPaperwork()
	})
	return
}
