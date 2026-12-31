package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Strict decodes one JSON object and refuses fields it does not know.
func Strict(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return bad("bad_json", "%s", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return bad("bad_json", "Send exactly one JSON object.")
	}
	return nil
}

// Status is where a trip stands, for other systems.
type Status struct {
	AgencyID string        `json:"agency_id"`
	TripID   string        `json:"trip_id"`
	Stage    string        `json:"stage"`
	Status   string        `json:"status"` // moving, needs_person, finished
	Outcome  string        `json:"outcome"`
	Waiting  *WaitingFor   `json:"waiting_for"` // why a person is needed
	Claims   []ClaimStatus `json:"claims"`
}

type WaitingFor struct {
	Reason string `json:"reason"`
	Detail string `json:"detail"`
	Since  string `json:"since"`
	ActBy  string `json:"act_by"` // the last day it still helps, or empty
}

type ClaimStatus struct {
	ClaimID     string `json:"claim_id"`
	Payer       string `json:"payer"`
	Status      string `json:"status"`
	ChargeCents int64  `json:"charge_cents"`
	PaidCents   int64  `json:"paid_cents"`
	SentOn      string `json:"sent_on"`
	From        string `json:"forwarded_from,omitempty"` // the claim whose payer passed it on
}

func (t *Tx) status(tr *Trip) (*Status, error) {
	out := &Status{AgencyID: t.Agency.ID, TripID: tr.ID, Stage: tr.Stage, Status: tr.Status, Outcome: tr.Outcome, Claims: []ClaimStatus{}}
	task, err := t.openTask(tr.ID)
	if err != nil {
		return nil, err
	}
	if task != nil {
		out.Waiting = &WaitingFor{Reason: task.Reason, Detail: task.Detail, Since: task.Since.In(t.Now.Location()).Format(time.DateOnly)}
		if task.ActBy != nil {
			out.Waiting.ActBy = task.ActBy.Format(time.DateOnly)
		}
	}
	all, err := t.claims(tr.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range all {
		cs := ClaimStatus{ClaimID: c.ID, Payer: c.Payer.Name, Status: c.Status, ChargeCents: c.Charge, PaidCents: c.Paid, From: c.ForwardedFrom}
		if c.SentOn != nil {
			cs.SentOn = c.SentOn.Format(time.DateOnly)
		}
		out.Claims = append(out.Claims, cs)
	}
	return out, nil
}

// Status reports where a trip stands.
func (s *Service) Status(ctx context.Context, agencyID, trip string) (out *Status, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		tr, err := t.Trip(trip)
		if err != nil {
			return err
		}
		out, err = t.status(tr)
		return err
	})
	return
}

// once runs f the first time a message arrives and repeats its answer after
// that. The same message_id with a different body is refused.
func (t *Tx) once(messageID string, raw []byte, f func() (any, error)) (json.RawMessage, error) {
	if !idPattern.MatchString(messageID) {
		return nil, bad("bad_id", "message_id must be 1 to 64 letters, digits, dashes or underscores.")
	}
	if err := t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", t.Agency.ID+"/m/"+messageID); err != nil {
		return nil, err
	}
	var had, out []byte
	err := t.QueryRow(t.ctx, "SELECT body_hash, answer FROM intake WHERE agency_id=$1 AND message_id=$2", t.Agency.ID, messageID).Scan(&had, &out)
	if err == nil {
		if !bytes.Equal(had, hash(string(raw))) {
			return nil, conflict("message_reused", "message_id %s was already used for something else.", messageID)
		}
		return out, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	v, err := f()
	if err != nil {
		return nil, err
	}
	if out, err = json.Marshal(v); err != nil {
		return nil, err
	}
	return out, t.exec("INSERT INTO intake (agency_id, message_id, body_hash, answer, received_at) VALUES ($1,$2,$3,$4,$5)", t.Agency.ID, messageID, hash(string(raw)), out, t.Now)
}

// TakeTrip accepts a new trip, or a newer chart for one we have. Facts that a
// later rule needs may be missing: QA finds them. Only what is needed to know
// which trip this is must be right.
func (s *Service) TakeTrip(ctx context.Context, agencyID string, raw []byte) (out json.RawMessage, err error) {
	defer s.rest.end(agencyID) // there is work now
	var in struct {
		MessageID string          `json:"message_id"`
		Trip      json.RawMessage `json:"trip"`
	}
	if err := Strict(raw, &in); err != nil {
		return nil, err
	}
	var parts map[string]json.RawMessage
	var c Chart
	if err := json.Unmarshal(in.Trip, &parts); err != nil || parts == nil {
		return nil, bad("bad_json", "trip must be a JSON object.")
	}
	for k := range parts {
		if strings.HasPrefix(k, "core_") {
			return nil, bad("bad_json", "%s is set by a person here, not by a chart.", k)
		}
	}
	if err := json.Unmarshal(in.Trip, &c); err != nil {
		return nil, bad("bad_json", "%s", err)
	}
	if c.AgencyID != agencyID {
		return nil, forbidden("wrong_agency", "This key belongs to another agency.")
	}
	if !idPattern.MatchString(c.TripID) {
		return nil, bad("bad_id", "trip_id must be 1 to 64 letters, digits, dashes or underscores.")
	}
	service, err := time.Parse(time.DateOnly, c.DateOfService)
	if err != nil {
		return nil, bad("bad_date", "date_of_service must be a date written YYYY-MM-DD.")
	}
	c.Patient.FirstName, c.Patient.LastName = strings.TrimSpace(c.Patient.FirstName), strings.TrimSpace(c.Patient.LastName)
	if c.Outcome == "" {
		return nil, bad("missing", "outcome is needed.")
	}
	if c.Outcome != "no_transport" {
		if birth, err := time.Parse(time.DateOnly, c.Patient.BirthDate); err != nil || birth.After(service) {
			return nil, bad("bad_date", "patient.birth_date must be a date before the trip.")
		}
		if c.Patient.FirstName == "" || c.Patient.LastName == "" {
			return nil, bad("missing", "patient.first_name and patient.last_name are needed.")
		}
	}
	for _, p := range c.Payers {
		if !oneOf(p.Kind, payerKinds...) {
			return nil, bad("bad_value", "payers.kind must be one of: %s.", strings.Join(payerKinds, ", "))
		}
	}
	sum, err := canonical(in.Trip)
	if err != nil {
		return nil, bad("bad_json", "%s", err)
	}
	person := personKey(c.Patient.LastName, c.Patient.FirstName, c.Patient.BirthDate)
	err = s.In(ctx, agencyID, func(t *Tx) error {
		if service.After(t.Today) {
			return bad("bad_date", "date_of_service is in the future.")
		}
		out, err = t.once(in.MessageID, raw, func() (any, error) {
			// One patient at a time, so two copies of a trip see each other.
			if err := t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", agencyID+"/p/"+person); err != nil {
				return nil, err
			}
			tr, err := t.Trip(c.TripID)
			if isNotFound(err) {
				if err := t.exec(`INSERT INTO trips (agency_id, trip_id, stage, status, chart, chart_hash, person_key, patient_name, date_of_service, next_at, stage_since, created_at)
					VALUES ($1,$2,'received','moving',$3,$4,$5,$6,$7,$8,$8,$8)`, agencyID, c.TripID, []byte(in.Trip), sum, person,
					strings.TrimSpace(c.Patient.FirstName+" "+c.Patient.LastName), service, t.Now); err != nil {
					return nil, err
				}
				if err := t.audit(c.TripID, "charting", "received", map[string]any{"message_id": in.MessageID}); err != nil {
					return nil, err
				}
				if tr, err = t.Trip(c.TripID); err != nil {
					return nil, err
				}
				return t.status(tr)
			}
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(tr.ChartHash, sum) {
				if err := t.newChart(tr, &c, parts, []byte(in.Trip), sum, person, service); err != nil {
					return nil, err
				}
			}
			return t.status(tr)
		})
		return err
	})
	return
}

// newChart takes a corrected chart. Before a claim is out the trip starts over
// with the new facts. After that a person must decide, because the payer has
// the old ones.
func (t *Tx) newChart(tr *Trip, c *Chart, parts map[string]json.RawMessage, raw, sum []byte, person string, service time.Time) error {
	if tr.PersonKey != person && tr.PersonKey != "||" {
		return conflict("different_patient", "This trip is on file for a different patient. A person must sort this out.")
	}
	// Where the chart changed, it replaces anything we had laid over that part.
	fixes := maps.Clone(tr.Fixes)
	for k := range fixes {
		if !strings.HasPrefix(k, "core_") && !sameJSON(parts[k], tr.Raw[k]) {
			delete(tr.Fixes, k)
		}
	}
	if !sameJSON(parts["mileage"], tr.Raw["mileage"]) {
		delete(tr.Fixes, "core_miles_ok")
	}
	if !sameJSON(parts["payers"], tr.Raw["payers"]) {
		delete(tr.Fixes, "core_self_pay")
	}
	if !sameJSON(parts["care"], tr.Raw["care"]) {
		delete(tr.Fixes, "core_level")
	}
	tr.Raw, tr.PersonKey, tr.ServiceDate = parts, person, service
	if err := tr.overlay(); err != nil {
		return err
	}
	if err := t.exec(`UPDATE trips SET chart=$3, chart_hash=$4, date_of_service=$5, person_key=$6, patient_name=$7 WHERE agency_id=$1 AND trip_id=$2`,
		t.Agency.ID, tr.ID, raw, sum, service, person, strings.TrimSpace(c.Patient.FirstName+" "+c.Patient.LastName)); err != nil {
		return err
	}
	if err := t.audit(tr.ID, "charting", "chart_changed", map[string]any{"stage": tr.Stage}); err != nil {
		return err
	}
	var out bool // is any claim, or any try at one, with a payer?
	if err := t.QueryRow(t.ctx, `SELECT EXISTS (SELECT 1 FROM claims c WHERE c.agency_id=$1 AND c.trip_id=$2 AND (c.status NOT IN ('ready','rejected')
		OR EXISTS (SELECT 1 FROM sends s WHERE s.agency_id=c.agency_id AND s.claim_id=c.claim_id AND s.state IN ('sending','accepted'))))`, t.Agency.ID, tr.ID).Scan(&out); err != nil {
		return err
	}
	task, err := t.openTask(tr.ID)
	if err != nil {
		return err
	}
	const what = "The chart changed after the claim went out. Compare them, then send a corrected claim or keep the first one."
	if out {
		if task != nil {
			if err := t.exec("UPDATE tasks SET detail = detail || ' ' || $2 WHERE task_id=$1", task.ID, what); err != nil {
				return err
			}
			return t.save(tr)
		}
		return t.move(tr, stuck("chart_changed", "%s", what), "charting")
	}
	if tr.Status == "finished" && tr.Outcome != "nobody_transported" {
		return t.move(tr, stuck("chart_changed", "The chart changed after the trip was finished."), "charting")
	}
	if err := t.exec("UPDATE claims SET status='rejected', denial_text='the chart changed before it was sent' WHERE agency_id=$1 AND trip_id=$2 AND status='ready'", t.Agency.ID, tr.ID); err != nil {
		return err
	}
	if task != nil {
		if err := t.closeTask(task, "charting", "chart_changed", "A new chart came in."); err != nil {
			return err
		}
	}
	tr.State = State{}
	return t.move(tr, Next{Stage: Received, Note: "starting over with the new chart"}, "charting")
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	x, err1 := canonical(a)
	y, err2 := canonical(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// TakeAnswer accepts a payer's decision that someone else read, such as the
// payments folder.
func (s *Service) TakeAnswer(ctx context.Context, agencyID string, raw []byte) (out json.RawMessage, err error) {
	defer s.rest.end(agencyID) // there is work now
	var a ClaimAnswer
	if err := Strict(raw, &a); err != nil {
		return nil, err
	}
	if a.AgencyID != agencyID {
		return nil, forbidden("wrong_agency", "This key belongs to another agency.")
	}
	if err := a.check(); err != nil {
		return nil, err
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		out, err = t.once(a.MessageID, raw, func() (any, error) {
			if err := t.findForwarded(&a); err != nil {
				return nil, err
			}
			var trip string
			err := t.QueryRow(ctx, "SELECT trip_id FROM claims WHERE agency_id=$1 AND claim_id=$2", agencyID, a.ClaimID).Scan(&trip)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, notFound("claim")
			}
			if err != nil {
				return nil, err
			}
			tr, err := t.Trip(trip)
			if err != nil {
				return nil, err
			}
			c, err := t.claim(tr, a.ClaimID)
			if err != nil {
				return nil, err
			}
			task, err := t.openTask(trip)
			if err != nil {
				return nil, err
			}
			expected := tr.Stage == AwaitingPayment && tr.State.ClaimID == c.ID && oneOf(c.Status, "sent", "appealed") &&
				(task == nil || oneOf(task.Reason, "payer_silent", "forwarded_silent", "answer_unclear"))
			if !expected {
				if s := tr.State.Second; c.sameAs(&a) || s != nil && s.ClaimID == a.ClaimID && s.amounts() == a.amounts() {
					return t.status(tr) // told twice; nothing new
				}
				tr.State.Second = &a
				text := c.changed(&a)
				if err := t.audit(trip, "payments", "unexpected_answer", a); err != nil {
					return nil, err
				}
				if task != nil { // first things first: this one comes up after it
					if err = t.save(tr); err == nil {
						err = t.exec("UPDATE tasks SET detail = detail || ' ' || $2 WHERE task_id=$1", task.ID, text)
					}
				} else {
					err = t.move(tr, stuck("unexpected_answer", "%s", text), "payments")
				}
				if err != nil {
					return nil, err
				}
				return t.status(tr)
			}
			if task != nil {
				if err := t.closeTask(task, "payments", "answered", ""); err != nil {
					return nil, err
				}
			}
			n, err := t.applyAnswer(tr, &a)
			if err == nil {
				err = t.move(tr, n, "payments")
			}
			if err != nil {
				return nil, err
			}
			return t.status(tr)
		})
		return err
	})
	return
}
