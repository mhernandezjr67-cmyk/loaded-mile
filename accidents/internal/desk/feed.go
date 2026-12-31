package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/accidents/internal/pays"
)

// Feed is one message from the other parts: trips that are new or changed, and letters that went out.
// Sending the same message_id with the same body again changes nothing.
type Feed struct {
	MessageID string `json:"message_id"`
	AgencyID  string `json:"agency_id"`
	Trips     []Trip `json:"trips"`
	Mailed    []Mail `json:"mailed"`
}

// Mail says that one of our letters was mailed.
type Mail struct {
	LetterID string `json:"letter_id"`
	On       string `json:"on"`
}

// Trip is one trip with what is known about how the patient was hurt.
type Trip struct {
	TripID     string        `json:"trip_id"`
	Version    int64         `json:"version"`
	PatientID  string        `json:"patient_id"`
	Patient    string        `json:"patient"`
	Address    string        `json:"address"`
	BirthDate  string        `json:"birth_date"`
	SignedForm bool          `json:"signed_lien_form"` // the patient signed the agency's form with the lien paragraph
	Clues      pays.Clues    `json:"clues"`
	Accident   pays.Accident `json:"accident"` // what the crew or the front office wrote down
	Bill       pays.Trip     `json:"bill"`
}

// Taken says what a message did.
type Taken struct {
	Trips  int            `json:"trips"`
	Mailed int            `json:"mailed"`
	States map[string]int `json:"states"` // where the trips in it stand now
}

func short(max int, list ...string) bool {
	for _, s := range list {
		if len(s) > max || strings.ContainsAny(s, "\x00\r\n") {
			return false
		}
	}
	return true
}

func in(s string, list []string) bool { return s == "" || slices.Contains(list, s) }

func goodTime(s string) bool { _, err := time.Parse("15:04", s); return s == "" || err == nil }

func goodCover(c *pays.Cover) bool {
	yn := []string{"yes", "no", "unknown"}
	return in(c.Has, yn) && in(c.PIP, yn[:2]) && in(c.MedPay, yn[:2]) && short(300, c.Name, c.Claim, c.Address, c.Phone)
}

func checkAccident(a *pays.Accident) string {
	yn := []string{"yes", "no"}
	switch {
	case !in(a.Happened, yn) || !in(a.AtWork, yn) || !in(a.Suit, yn):
		return "happened, at_work and suit are yes or no"
	case a.Date != "" && !goodDay(a.Date) || a.SettledOn != "" && !goodDay(a.SettledOn) || !goodTime(a.Time):
		return "dates are written YYYY-MM-DD and times HH:MM"
	case !in(a.Kind, pays.Kinds) || !in(a.Place, pays.Places) || !in(a.Role, pays.Roles) || !in(a.Fault, pays.Faults):
		return "kind, place, role or fault is not known"
	case !goodCover(&a.Comp) || !goodCover(&a.Auto) || !goodCover(&a.Liable) || !goodCover(&a.Attorney):
		return "an insurance needs has yes, no or unknown, and texts of at most 300 letters"
	case !short(300, a.Employer, a.OtherName):
		return "a text is over 300 letters"
	}
	return ""
}

func checkBill(t *pays.Trip) string {
	switch {
	case !goodDay(t.ServiceDate) || !goodTime(t.ServiceTime):
		return "service_date must be written YYYY-MM-DD and service_time HH:MM"
	case !slices.Contains(pays.HealthKinds, t.Health.Kind):
		return "health.kind is not known"
	case t.Health.Medicaid && t.Health.Kind == "none":
		return "health.medicaid goes with another kind of coverage; for Medicaid alone, health.kind is medicaid"
	case t.Health.FilingDays < 0 || t.Health.FilingDays > 1100:
		return "health.filing_days must be 0 to 1100"
	case t.ChargeCents < 0 || t.ChargeCents > 1e8 || t.OpenCents < 0 || t.OpenCents > t.ChargeCents:
		return "open_cents must be between 0 and charge_cents"
	case !short(100, t.State, t.County, t.Health.Name) || len(t.Bills) > 100:
		return "a text is over 100 letters, or there are more than 100 bills"
	}
	for _, b := range t.Bills {
		if !slices.Contains(pays.BillKinds, b.Kind) || !slices.Contains(pays.Statuses, b.Status) || !goodDay(b.On) || b.Answered != "" && !goodDay(b.Answered) || b.PaidCents < 0 || b.PaidCents > 1e8 || !in(b.Reason, pays.Reasons) {
			return "each bill needs a known kind and status, and the day it was sent"
		}
	}
	return ""
}

func (f *Feed) check() error {
	if !goodID(f.MessageID) || !goodID(f.AgencyID) {
		return bad("bad_id", "message_id and agency_id must be 1 to 64 letters, digits, - or _.")
	}
	for i := range f.Trips {
		x := &f.Trips[i]
		switch {
		case !goodID(x.TripID) || !goodID(x.PatientID) || x.Version < 1:
			return bad("bad_trip", "trips[%d] needs a trip_id, a patient_id and a version of 1 or more.", i)
		case !short(300, x.Patient, x.Address):
			return bad("too_long", "trips[%d] has a text over 300 letters, or one with a line break.", i)
		case x.BirthDate != "" && !validDay(x.BirthDate):
			return bad("bad_date", "trips[%d].birth_date must be written YYYY-MM-DD.", i)
		case len(x.Clues.Codes) > 100 || !short(20, x.Clues.Codes...) || !in(x.Clues.Call, pays.Calls):
			return bad("bad_clues", "trips[%d].clues has a call that is not known, or something that is not a code.", i)
		}
		if why := checkAccident(&x.Accident); why != "" {
			return bad("bad_accident", "trips[%d].accident: %s.", i, why)
		}
		if why := checkBill(&x.Bill); why != "" {
			return bad("bad_bill", "trips[%d].bill: %s.", i, why)
		}
	}
	for i, m := range f.Mailed {
		if !goodID(m.LetterID) || !goodDay(m.On) {
			return bad("bad_mail", "mailed[%d] needs a letter_id and a day.", i)
		}
	}
	return nil
}

func validDay(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

// ReadFeed reads the JSON of a message. An unknown field is an error, so a
// misspelled one cannot be lost without a word.
func ReadFeed(raw []byte) (*Feed, error) {
	f := &Feed{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(f); err != nil {
		return nil, bad("bad_json", "This is not JSON we can read: %v", err)
	}
	if d.More() {
		return nil, bad("bad_json", "Send one JSON object.")
	}
	return f, f.check()
}

// lock lets one transaction at a time work on a patient.
func (t *Tx) lock(patient string) error {
	return t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 2))", t.Agency.ID+" "+patient)
}

// Take stores a message and decides every accident in it. All of it is stored, or none of it.
func (s *Service) Take(ctx context.Context, f *Feed) (*Taken, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	sum := hash(mustJSON(f))
	out := &Taken{}
	return out, s.In(ctx, f.AgencyID, func(t *Tx) error {
		*out = Taken{States: map[string]int{}}
		if err := t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 1))", f.AgencyID+" "+f.MessageID); err != nil {
			return err
		}
		var was, answer []byte
		found, err := t.one("SELECT body_hash, answer FROM messages WHERE agency_id=$1 AND message_id=$2", []any{f.AgencyID, f.MessageID}, &was, &answer)
		if err != nil {
			return err
		}
		if found {
			if !bytes.Equal(was, sum) {
				return clash("message_changed", "Message %s came before with something else in it.", f.MessageID)
			}
			return json.Unmarshal(answer, out)
		}
		// Every patient this touches, in one order for everyone, so two messages cannot wait for each other.
		var patients []string
		for _, x := range f.Trips {
			patients = append(patients, x.PatientID)
			var old string
			if ok, err := t.one("SELECT patient_id FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{f.AgencyID, x.TripID}, &old); err != nil {
				return err
			} else if ok {
				patients = append(patients, old)
			}
		}
		for _, m := range f.Mailed {
			var p string
			if ok, err := t.one("SELECT c.patient_id FROM letters l JOIN cases c USING (agency_id, case_id) WHERE l.agency_id=$1 AND l.letter_id=$2", []any{f.AgencyID, m.LetterID}, &p); err != nil {
				return err
			} else if ok {
				patients = append(patients, p)
			}
		}
		slices.Sort(patients)
		patients = slices.Compact(patients)
		for _, p := range patients {
			if err := t.lock(p); err != nil {
				return err
			}
		}
		for i := range f.Trips {
			x := &f.Trips[i]
			tag, err := t.Exec(ctx, `INSERT INTO trips (agency_id, trip_id, version, patient_id, patient, service_date, body, decided_on) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT (agency_id, trip_id) DO UPDATE SET version=excluded.version, patient_id=excluded.patient_id, patient=excluded.patient, service_date=excluded.service_date, body=excluded.body
				WHERE trips.version < excluded.version`, f.AgencyID, x.TripID, x.Version, x.PatientID, x.Patient, x.Bill.ServiceDate, mustJSON(x), t.Today)
			if err != nil {
				return err
			}
			out.Trips += int(tag.RowsAffected())
		}
		for _, m := range f.Mailed {
			tag, err := t.Exec(ctx, `UPDATE liens SET patient_told=$3, told_how='letter' WHERE agency_id=$1 AND 'lienpatient-'||lien_id=$2 AND patient_told IS NULL AND ended_on IS NULL`, f.AgencyID, m.LetterID, m.On)
			if err != nil {
				return err
			}
			out.Mailed += int(tag.RowsAffected())
		}
		for _, p := range patients {
			if err := t.settle(p); err != nil {
				return err
			}
		}
		for _, x := range f.Trips {
			var state string
			if _, err := t.one("SELECT state FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{f.AgencyID, x.TripID}, &state); err != nil {
				return err
			}
			out.States[state]++
		}
		return t.exec("INSERT INTO messages VALUES ($1,$2,$3,$4,$5)", f.AgencyID, f.MessageID, sum, mustJSON(out), t.Now)
	})
}

// AddKey makes a machine key for one agency. It is shown once and kept only as a hash.
func (s *Service) AddKey(ctx context.Context, agency, label string) (string, error) {
	key := "lma_" + strings.TrimPrefix(newID(""), "_") + strings.TrimPrefix(newID(""), "_")
	_, err := s.DB.Exec(ctx, "INSERT INTO api_keys (key_hash, agency_id, label) VALUES ($1,$2,$3)", hash([]byte(key)), agency, label)
	return key, err
}

// KeyAgency says which agency a machine key opens.
func (s *Service) KeyAgency(ctx context.Context, key string) (string, error) {
	agency := ""
	err := s.DB.QueryRow(ctx, "SELECT agency_id FROM api_keys WHERE key_hash=$1", hash([]byte(key))).Scan(&agency)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", &Problem{401, "bad_key", "This key does not open anything."}
	}
	return agency, err
}

// Event is something another part should know.
type Event struct {
	EventID string          `json:"event_id"`
	Type    string          `json:"type"`
	At      string          `json:"at"`
	Body    json.RawMessage `json:"body"`
}

// Events lists what nobody has taken yet, oldest first.
func (s *Service) Events(ctx context.Context, agency string, limit int) (out []Event, err error) {
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = rowsOf[Event](t, `SELECT event_id, type, to_char(at,'YYYY-MM-DD"T"HH24:MI:SS"Z"'), body FROM outbox WHERE agency_id=$1 AND taken_at IS NULL ORDER BY seq LIMIT $2`, agency, limit)
		return
	})
	return
}

// Ack takes an event off the list. Doing it twice is harmless.
func (s *Service) Ack(ctx context.Context, agency, id string) error {
	return s.In(ctx, agency, func(t *Tx) error {
		tag, err := t.Exec(ctx, "UPDATE outbox SET taken_at=coalesce(taken_at,$3) WHERE agency_id=$1 AND event_id=$2", agency, id, t.Now)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

// Decide answers one case that is not stored anywhere.
func Decide(a *pays.Accident, trips []*pays.Trip, c *pays.Case, today string) (plans []*pays.Plan, lien pays.LienView, err error) {
	if !goodDay(today) || len(trips) == 0 || len(trips) > 50 {
		return nil, lien, bad("bad_case", "Give today as YYYY-MM-DD, and 1 to 50 trips.")
	}
	if why := checkAccident(a); why != "" {
		return nil, lien, bad("bad_accident", "accident: %s.", why)
	}
	for _, d := range []string{c.AskedOn, c.LienFiledOn, c.Turns18On} {
		if d != "" && !goodDay(d) {
			return nil, lien, bad("bad_case", "Dates are written YYYY-MM-DD.")
		}
	}
	if !in(c.Choice, []string{"medicare", "keep_claim"}) {
		return nil, lien, bad("bad_case", "choice is medicare or keep_claim.")
	}
	for i, t := range trips {
		if t == nil {
			return nil, lien, bad("bad_bill", "trips[%d] is empty.", i)
		}
		if why := checkBill(t); why != "" {
			return nil, lien, bad("bad_bill", "trips[%d]: %s.", i, why)
		}
		plans = append(plans, pays.Decide(a, t, c, today))
	}
	return plans, pays.Lien(a, trips, c, today), nil
}
