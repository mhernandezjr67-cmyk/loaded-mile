package books

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Feed is one message from the billing program: whatever changed at one agency.
// Sending the same message_id with the same body again changes nothing.
type Feed struct {
	MessageID string    `json:"message_id"`
	AgencyID  string    `json:"agency_id"`
	Trips     []Trip    `json:"trips"`
	Runs      []Run     `json:"runs"`
	Entries   []Entry   `json:"entries"`
	Requests  []Request `json:"requests"`
}

// Trip is where one trip stands. An older version never replaces a newer one.
type Trip struct {
	TripID      string `json:"trip_id"`
	Version     int64  `json:"version"`
	ServiceDate string `json:"service_date"` // empty when nobody knows yet
	Patient     string `json:"patient"`
	Unit        string `json:"unit"`
	From        string `json:"from"`
	To          string `json:"to"`
	Payer       string `json:"payer"`
	PayerKind   string `json:"payer_kind"`
	Status      string `json:"status"`
	Reason      string `json:"reason"`
}

// Run is one line of the dispatch log.
type Run struct {
	RunID       string `json:"run_id"`
	Version     int64  `json:"version"`
	ServiceDate string `json:"service_date"`
	Time        string `json:"time"`
	Unit        string `json:"unit"`
	Call        string `json:"call"`
	Outcome     string `json:"outcome"`
	TripID      string `json:"trip_id"`
}

// Entry is one money event. It is taken once and never changed.
type Entry struct {
	EntryID   string `json:"entry_id"`
	TripID    string `json:"trip_id"`
	Date      string `json:"date"`
	Kind      string `json:"kind"`
	Payer     string `json:"payer"`
	PayerKind string `json:"payer_kind"`
	Cents     int64  `json:"amount_cents"`
}

// Request is a paper we need. Status is open or cancelled; the rest happens here.
type Request struct {
	RequestID string `json:"request_id"`
	TripID    string `json:"trip_id"`
	RunID     string `json:"run_id"`
	Kind      string `json:"kind"`
	Why       string `json:"why"`
	AskedOn   string `json:"asked_on"`
	DueOn     string `json:"due_on"`
	Status    string `json:"status"`
}

// Taken says what a message did.
type Taken struct {
	Trips    int `json:"trips"`
	Runs     int `json:"runs"`
	Entries  int `json:"entries"`
	Requests int `json:"requests"`
	Late     int `json:"late_entries"` // money dated in a month that was already closed
}

// Words people read for each code.
var (
	PayerKinds = map[string]string{"medicare": "Medicare", "medicare_advantage": "Medicare Advantage", "medicaid": "Medicaid", "commercial": "Commercial plans",
		"auto": "Auto insurance", "workers_comp": "Workers' compensation", "other": "Other payers", "patient": "Patients"}
	Kinds = []string{"medicare", "medicare_advantage", "medicaid", "commercial", "auto", "workers_comp", "other", "patient"}
	// StatusWords are written for the agency: they say who has the trip now.
	StatusWords = map[string]string{"waiting_for_chart": "Waiting for the chart", "checking": "Being checked", "waiting_for_paper": "Waiting for a paper",
		"sent": "Billed, waiting for the payer", "denied": "Denied, we are working on it", "patient_billed": "Billed to the patient", "closed": "Finished", "not_billed": "Not billed"}
	OutcomeWords = map[string]string{"transported": "Transported", "cancelled": "Cancelled", "refused": "Patient refused transport", "no_patient": "No patient found",
		"standby": "Standby, no patient", "other_unit": "Another unit carried the patient"}
	PaperWords = map[string]string{"chart": "Patient care report", "signature": "Signature form", "pcs": "Physician certification (PCS)", "authorization": "Authorization paperwork",
		"face_sheet": "Hospital face sheet", "dispatch_record": "Dispatch record", "insurance_card": "Insurance card", "other": "Another paper"}
	entryKinds = []string{"charge", "payer_payment", "patient_payment", "contractual", "written_off", "collections", "payer_adjustment"}
)

func (f *Feed) check() error {
	if !goodID(f.MessageID) || !goodID(f.AgencyID) {
		return bad("bad_id", "message_id and agency_id must be 1 to 64 letters, digits, - or _.")
	}
	short := func(max int, list ...string) bool {
		for _, s := range list {
			if len(s) > max || strings.ContainsAny(s, "\x00\n\r") {
				return false
			}
		}
		return true
	}
	for i, x := range f.Trips {
		at := fmt.Sprintf("trips[%d]", i)
		switch {
		case !goodID(x.TripID) || x.Version < 1:
			return bad("bad_trip", "%s needs a trip_id and a version of 1 or more.", at)
		case x.ServiceDate != "" && !goodDay(x.ServiceDate):
			return bad("bad_date", "%s.service_date must be written YYYY-MM-DD.", at)
		case StatusWords[x.Status] == "":
			return bad("bad_status", "%s.status %q is not known.", at, x.Status)
		case x.Status == "not_billed" && x.Reason == "":
			return bad("reason_missing", "%s is not billed, so it needs a reason.", at)
		case x.PayerKind != "" && PayerKinds[x.PayerKind] == "":
			return bad("bad_payer_kind", "%s.payer_kind %q is not known.", at, x.PayerKind)
		case !short(200, x.Patient, x.Unit, x.From, x.To, x.Payer, x.Reason):
			return bad("too_long", "%s has a text over 200 letters, or one with a line break.", at)
		}
	}
	for i, x := range f.Runs {
		at := fmt.Sprintf("runs[%d]", i)
		switch {
		case !goodID(x.RunID) || x.Version < 1 || x.TripID != "" && !goodID(x.TripID):
			return bad("bad_run", "%s needs a run_id and a version of 1 or more.", at)
		case !goodDay(x.ServiceDate):
			return bad("bad_date", "%s.service_date must be written YYYY-MM-DD.", at)
		case OutcomeWords[x.Outcome] == "":
			return bad("bad_outcome", "%s.outcome %q is not known.", at, x.Outcome)
		case !short(200, x.Time, x.Unit, x.Call):
			return bad("too_long", "%s has a text over 200 letters, or one with a line break.", at)
		}
	}
	for i, x := range f.Entries {
		at := fmt.Sprintf("entries[%d]", i)
		switch {
		case !goodKey(x.EntryID) || x.TripID != "" && !goodID(x.TripID):
			return bad("bad_entry", "%s needs an entry_id.", at)
		case !goodDay(x.Date):
			return bad("bad_date", "%s.date must be written YYYY-MM-DD.", at)
		case !oneOf(x.Kind, entryKinds...):
			return bad("bad_kind", "%s.kind %q is not known.", at, x.Kind)
		case PayerKinds[x.PayerKind] == "":
			return bad("bad_payer_kind", "%s.payer_kind %q is not known.", at, x.PayerKind)
		case x.TripID == "" && x.Kind != "payer_adjustment":
			return bad("trip_missing", "%s must name its trip.", at)
		case x.Cents == 0 || x.Cents > 1e11 || x.Cents < -1e11:
			return bad("bad_amount", "%s.amount_cents must be a whole number of cents, not zero.", at)
		case !short(200, x.Payer):
			return bad("too_long", "%s.payer is too long.", at)
		}
	}
	for i, x := range f.Requests {
		at := fmt.Sprintf("requests[%d]", i)
		switch {
		case !goodKey(x.RequestID) || x.TripID != "" && !goodID(x.TripID) || x.RunID != "" && !goodID(x.RunID) || x.TripID+x.RunID == "":
			return bad("bad_request", "%s needs a request_id, and a trip_id or a run_id.", at)
		case PaperWords[x.Kind] == "":
			return bad("bad_kind", "%s.kind %q is not known.", at, x.Kind)
		case !goodDay(x.AskedOn) || !goodDay(x.DueOn) || x.DueOn < x.AskedOn:
			return bad("bad_date", "%s needs asked_on and due_on, in that order, written YYYY-MM-DD.", at)
		case !oneOf(x.Status, "open", "cancelled"):
			return bad("bad_status", "%s.status must be open or cancelled.", at)
		case !short(400, x.Why):
			return bad("too_long", "%s.why is too long.", at)
		}
	}
	return nil
}

// goodKey allows the longer, dotted numbers other parts give to money events.
func goodKey(s string) bool {
	return s != "" && len(s) <= 200 && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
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

// Take stores a message. All of it is stored, or none of it.
func (s *Service) Take(ctx context.Context, f *Feed) (*Taken, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	sum := hash(mustJSON(f))
	out := &Taken{}
	return out, s.In(ctx, f.AgencyID, func(t *Tx) error {
		*out = Taken{}
		closed, err := t.lockMonth(false)
		if err != nil {
			return err
		}
		var was, answer []byte
		tag, err := t.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", f.AgencyID+" "+f.MessageID)
		if _ = tag; err != nil {
			return err
		}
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
		for _, x := range f.Trips {
			tag, err := t.Exec(ctx, `INSERT INTO trips (agency_id, trip_id, version, service_date, patient, unit, from_name, to_name, payer, payer_kind, status, reason)
				VALUES ($1,$2,$3,nullif($4,'')::date,$5,$6,$7,$8,$9,$10,$11,$12)
				ON CONFLICT (agency_id, trip_id) DO UPDATE SET version=excluded.version, service_date=excluded.service_date, patient=excluded.patient, unit=excluded.unit,
				from_name=excluded.from_name, to_name=excluded.to_name, payer=excluded.payer, payer_kind=excluded.payer_kind, status=excluded.status, reason=excluded.reason
				WHERE trips.version < excluded.version`,
				f.AgencyID, x.TripID, x.Version, x.ServiceDate, x.Patient, x.Unit, x.From, x.To, x.Payer, x.PayerKind, x.Status, x.Reason)
			if err != nil {
				return err
			}
			out.Trips += int(tag.RowsAffected())
		}
		for _, x := range f.Runs {
			tag, err := t.Exec(ctx, `INSERT INTO runs (agency_id, run_id, version, service_date, time, unit, call, outcome, trip_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (agency_id, run_id) DO UPDATE SET version=excluded.version, service_date=excluded.service_date, time=excluded.time, unit=excluded.unit,
				call=excluded.call, outcome=excluded.outcome, trip_id=excluded.trip_id WHERE runs.version < excluded.version`,
				f.AgencyID, x.RunID, x.Version, x.ServiceDate, x.Time, x.Unit, x.Call, x.Outcome, x.TripID)
			if err != nil {
				return err
			}
			out.Runs += int(tag.RowsAffected())
		}
		for _, x := range f.Entries {
			period := x.Date[:7]
			late := period <= closed
			if late {
				period = NextMonth(closed)
			}
			tag, err := t.Exec(ctx, `INSERT INTO entries (agency_id, entry_id, trip_id, on_date, period, kind, payer, payer_kind, cents, saved_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT DO NOTHING`,
				f.AgencyID, x.EntryID, x.TripID, x.Date, period+"-01", x.Kind, x.Payer, x.PayerKind, x.Cents, t.Now)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				out.Entries++
				if late {
					out.Late++
				}
				continue
			}
			var same bool // the same event in another message is fine; a different one under the same name is not
			if _, err := t.one("SELECT (trip_id, on_date::text, kind, payer, payer_kind, cents) = ($3::text,$4::text,$5::text,$6::text,$7::text,$8::bigint) FROM entries WHERE agency_id=$1 AND entry_id=$2",
				[]any{f.AgencyID, x.EntryID, x.TripID, x.Date, x.Kind, x.Payer, x.PayerKind, x.Cents}, &same); err != nil {
				return err
			}
			if !same {
				return clash("entry_changed", "Money entry %s came before with something else in it. Send a new entry for the difference.", x.EntryID)
			}
		}
		for _, x := range f.Requests {
			tag, err := t.Exec(ctx, `INSERT INTO requests (agency_id, request_id, trip_id, run_id, kind, why, asked_on, due_on, status) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (agency_id, request_id) DO UPDATE SET status='cancelled' WHERE excluded.status='cancelled' AND requests.status IN ('open','sent')`,
				f.AgencyID, x.RequestID, x.TripID, x.RunID, x.Kind, x.Why, x.AskedOn, x.DueOn, x.Status)
			if err != nil {
				return err
			}
			out.Requests += int(tag.RowsAffected())
		}
		return t.exec("INSERT INTO messages (agency_id, message_id, body_hash, answer, at) VALUES ($1,$2,$3,$4,$5)", f.AgencyID, f.MessageID, sum, mustJSON(out), t.Now)
	})
}

// AddKey makes a machine key for one agency. It is shown once and kept only as a hash.
func (s *Service) AddKey(ctx context.Context, agency, label string) (string, error) {
	key := "lmc_" + newToken()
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
func (s *Service) Events(ctx context.Context, agency string, limit int) ([]Event, error) {
	var out []Event
	return out, s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = rowsOf[Event](t, `SELECT event_id, type, to_char(at,'YYYY-MM-DD"T"HH24:MI:SS"Z"'), body FROM outbox WHERE agency_id=$1 AND taken_at IS NULL ORDER BY seq LIMIT $2`, agency, limit)
		return
	})
}

// Ack takes an event off the list. Doing it twice is harmless.
func (s *Service) Ack(ctx context.Context, agency, id string) error {
	return s.In(ctx, agency, func(t *Tx) error {
		var n int
		if _, err := t.one("SELECT count(*) FROM outbox WHERE agency_id=$1 AND event_id=$2", []any{agency, id}, &n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return t.exec("UPDATE outbox SET taken_at=$3 WHERE agency_id=$1 AND event_id=$2 AND taken_at IS NULL", agency, id, t.Now)
	})
}

// EntryCents lists every money entry we hold for an agency, with its amount.
func (s *Service) EntryCents(ctx context.Context, agency string) (map[string]int64, error) {
	out := map[string]int64{}
	return out, s.In(ctx, agency, func(t *Tx) error {
		l, err := rowsOf[struct {
			ID    string
			Cents int64
		}](t, "SELECT entry_id, cents FROM entries WHERE agency_id=$1", agency)
		for _, e := range l {
			out[e.ID] = e.Cents
		}
		return err
	})
}
