package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"loadedmile/facilities/internal/owes"
)

// Feed is one message from the other parts: facilities and trips that are new or changed.
// Sending the same message_id with the same body again changes nothing.
type Feed struct {
	MessageID  string     `json:"message_id"`
	AgencyID   string     `json:"agency_id"`
	Facilities []Facility `json:"facilities"`
	Trips      []Trip     `json:"trips"`
}

// Facility is a customer: a hospital, a nursing home, a hospice, or anyone else who agreed to pay.
type Facility struct {
	FacilityID   string `json:"facility_id"`
	Version      int64  `json:"version"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`          // hospital, nursing_home, hospice or other
	PublicEntity bool   `json:"public_entity"` // owned by a county, a hospital district or the state
	MonthlyBoard bool   `json:"monthly_board"` // a public entity whose board meets once a month or less
	Address      string `json:"address"`
	Email        string `json:"email"`
	Contact      string `json:"contact"`
}

// Trip is one trip with what is known about who may owe for it.
type Trip struct {
	TripID      string     `json:"trip_id"`
	Version     int64      `json:"version"`
	Patient     string     `json:"patient"`
	Level       string     `json:"level"` // the billing code of the level of service
	MilesTenths int64      `json:"miles_tenths"`
	Facts       owes.Facts `json:"facts"`
}

// Taken says what a message did.
type Taken struct {
	Facilities int            `json:"facilities"`
	Trips      int            `json:"trips"`
	States     map[string]int `json:"states"` // where the trips in it stand now
}

// Words for people.
var (
	Levels = map[string]string{"A0426": "Advanced life support, planned", "A0427": "Advanced life support, emergency", "A0428": "Basic life support, planned",
		"A0429": "Basic life support, emergency", "A0433": "Advanced life support, level 2", "A0434": "Specialty care transport"}
	LevelList     = []string{"A0428", "A0429", "A0426", "A0427", "A0433", "A0434"}
	FacilityKinds = map[string]string{"hospital": "Hospital", "nursing_home": "Nursing home", "hospice": "Hospice", "other": "Other"}
	StateWords    = map[string]string{"insurer": "Insurance pays", "question": "Needs an answer", "proof": "Needs a paper", "price": "Needs a price", "pay_back": "Insurance must be paid back first",
		"ready": "Ready for the next invoice", "billed": "On an invoice", "changed": "Changed after it was billed"}
)

func short(max int, list ...string) bool {
	for _, s := range list {
		if len(s) > max || strings.ContainsAny(s, "\x00\r\n") {
			return false
		}
	}
	return true
}

func checkFacts(f *owes.Facts) string {
	known := func(s string, list []string) bool { return s == "" || slices.Contains(list, s) }
	switch {
	case !goodDay(f.ServiceDate):
		return "service_date must be written YYYY-MM-DD"
	case !slices.Contains(owes.PayerKinds, f.PayerKind):
		return fmt.Sprintf("payer_kind %q is not known", f.PayerKind)
	case !known(f.Purpose, owes.Purposes):
		return fmt.Sprintf("purpose %q is not known", f.Purpose)
	case !slices.Contains(owes.PlaceKinds, f.From.Kind) || !slices.Contains(owes.PlaceKinds, f.To.Kind):
		return "from.kind and to.kind must name a kind of place"
	case !known(f.Payer.Status, []string{"not_billed", "sent", "paid", "denied"}) || !known(f.Payer.Denial, []string{"no_authorization", "bundled", "other"}):
		return "payer.status or payer.denial is not known"
	case f.Payer.PaidCents < 0 || f.Payer.BillCents < 0 || f.Payer.BillCents > 1e9:
		return "payer amounts cannot be negative"
	case len(f.Stays) > 50 || len(f.Documents) > 200:
		return "that is too many stays or documents"
	}
	ids := []string{f.From.FacilityID, f.To.FacilityID, f.RequestedBy}
	for _, s := range f.Stays {
		if !slices.Contains(owes.StayKinds, s.Kind) || !goodDay(s.From) || s.To != "" && (!goodDay(s.To) || s.To < s.From) {
			return "each stay needs a kind, a first day, and a last day that is not before it"
		}
		ids = append(ids, s.FacilityID)
	}
	if a := f.Agreement; a != nil {
		if a.SignedOn != "" && !goodDay(a.SignedOn) || !short(200, a.SignedBy) {
			return "agreement.signed_on must be written YYYY-MM-DD"
		}
		ids = append(ids, a.FacilityID)
	}
	for _, d := range f.Documents {
		if !slices.Contains(owes.DocumentKinds, d.Kind) || !short(200, d.DocumentID) || d.DocumentID == "" {
			return "each document needs a document_id and a known kind"
		}
	}
	for _, id := range ids {
		if id != "" && !goodID(id) {
			return fmt.Sprintf("facility_id %q is not good", id)
		}
	}
	return ""
}

func (f *Feed) check() error {
	if !goodID(f.MessageID) || !goodID(f.AgencyID) {
		return bad("bad_id", "message_id and agency_id must be 1 to 64 letters, digits, - or _.")
	}
	for i, x := range f.Facilities {
		switch {
		case !goodID(x.FacilityID) || x.Version < 1 || strings.TrimSpace(x.Name) == "":
			return bad("bad_facility", "facilities[%d] needs a facility_id, a name and a version of 1 or more.", i)
		case FacilityKinds[x.Kind] == "":
			return bad("bad_kind", "facilities[%d].kind %q is not known.", i, x.Kind)
		case x.MonthlyBoard && !x.PublicEntity:
			return bad("bad_facility", "facilities[%d].monthly_board is only for a public entity.", i)
		case !short(300, x.Name, x.Address, x.Email, x.Contact):
			return bad("too_long", "facilities[%d] has a text over 300 letters, or one with a line break.", i)
		}
	}
	for i, x := range f.Trips {
		switch {
		case !goodID(x.TripID) || x.Version < 1:
			return bad("bad_trip", "trips[%d] needs a trip_id and a version of 1 or more.", i)
		case Levels[x.Level] == "":
			return bad("bad_level", "trips[%d].level %q is not known.", i, x.Level)
		case x.MilesTenths < 0 || x.MilesTenths > 50000:
			return bad("bad_miles", "trips[%d].miles_tenths must be 0 to 50000.", i)
		case !short(200, x.Patient):
			return bad("too_long", "trips[%d].patient is too long.", i)
		}
		if why := checkFacts(&x.Facts); why != "" {
			return bad("bad_facts", "trips[%d].facts: %s.", i, why)
		}
	}
	return nil
}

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

// Take stores a message and decides every trip in it. All of it is stored, or none of it.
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
		for _, x := range f.Facilities {
			tag, err := t.Exec(ctx, `INSERT INTO facilities VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
				ON CONFLICT (agency_id, facility_id) DO UPDATE SET version=excluded.version, name=excluded.name, kind=excluded.kind, public_entity=excluded.public_entity,
				monthly_board=excluded.monthly_board, address=excluded.address, email=excluded.email, contact=excluded.contact WHERE facilities.version < excluded.version`,
				f.AgencyID, x.FacilityID, x.Version, x.Name, x.Kind, x.PublicEntity, x.MonthlyBoard, x.Address, x.Email, x.Contact)
			if err != nil {
				return err
			}
			out.Facilities += int(tag.RowsAffected())
		}
		slices.SortStableFunc(f.Trips, func(a, b Trip) int { return strings.Compare(a.TripID, b.TripID) }) // one order for everyone, so two messages cannot wait for each other
		for i := range f.Trips {
			x := &f.Trips[i]
			tag, err := t.Exec(ctx, `INSERT INTO trips (agency_id, trip_id, version, service_date, patient, level, miles_tenths, facts, verdict, state, since)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'{}','question',$9)
				ON CONFLICT (agency_id, trip_id) DO UPDATE SET version=excluded.version, service_date=excluded.service_date, patient=excluded.patient, level=excluded.level,
				miles_tenths=excluded.miles_tenths, facts=excluded.facts WHERE trips.version < excluded.version`,
				f.AgencyID, x.TripID, x.Version, x.Facts.ServiceDate, x.Patient, x.Level, x.MilesTenths, mustJSON(x.Facts), t.Today)
			if err != nil {
				return err
			}
			var state string
			if tag.RowsAffected() > 0 {
				out.Trips++
				if state, err = t.settle(x.TripID); err != nil {
					return err
				}
			} else if _, err := t.one("SELECT state FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{f.AgencyID, x.TripID}, &state); err != nil {
				return err
			}
			out.States[state]++
		}
		return t.exec("INSERT INTO messages VALUES ($1,$2,$3,$4,$5)", f.AgencyID, f.MessageID, sum, mustJSON(out), t.Now)
	})
}

// AddKey makes a machine key for one agency. It is shown once and kept only as a hash.
func (s *Service) AddKey(ctx context.Context, agency, label string) (string, error) {
	key := "lmf_" + strings.TrimPrefix(newID(""), "_") + strings.TrimPrefix(newID(""), "_")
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

// CheckFacts refuses facts that make no sense.
func CheckFacts(f *owes.Facts) error {
	if why := checkFacts(f); why != "" {
		return bad("bad_facts", "%s.", strings.ToUpper(why[:1])+why[1:])
	}
	return nil
}
