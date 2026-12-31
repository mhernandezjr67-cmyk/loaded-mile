package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/claims/engine"
	"loadedmile/intake/care"
	"loadedmile/intake/nemsis"
)

// The status of a trip.
const (
	Waiting  = "waiting"   // a question stops it
	Ready    = "ready"     // it waits for the agency's own waiting time
	Released = "released"  // billing has it
	Changed  = "changed"   // billing has it, and something newer has to be looked at
	SetAside = "set_aside" // a person said it is not to be billed
)

// Answer is what a person decided about a question, and what it rests on.
type Answer struct {
	Code   string          `json:"code"`
	Field  string          `json:"field,omitempty"`
	Text   string          `json:"text,omitempty"` // the question as it was asked
	Action string          `json:"action"`         // set, keep or refuse
	Value  json.RawMessage `json:"value,omitempty"`
	Was    json.RawMessage `json:"was,omitempty"` // what the report said then
	Basis  string          `json:"basis"`
	By     string          `json:"by"`
	At     time.Time       `json:"at"`
}

type row struct {
	TripID, ReportKey, Status, Aside string
	Version                          int
	First, Updated                   time.Time
	Answers                          []Answer
	Released                         json.RawMessage
}

func (j *job) row(trip string) (*row, error) {
	r := &row{TripID: trip}
	err := j.tx.QueryRow(j.ctx, "SELECT report_key, version, status, aside, first_at, updated_at, answers, released FROM intake.trip WHERE agency_id = $1 AND trip_id = $2", j.agency, trip).
		Scan(&r.ReportKey, &r.Version, &r.Status, &r.Aside, &r.First, &r.Updated, &r.Answers, &r.Released)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Problem{404, "no_trip", "There is no such trip here."}
	}
	return r, err
}

// judgeRun judges a trip, and then every other trip of the same run, because two
// patients in one ambulance change each other's claim.
func (j *job) judgeRun(trip string) error {
	if err := j.judge(trip); err != nil {
		return err
	}
	ids, err := list[string](j.ctx, j.tx, `SELECT o.trip_id FROM intake.trip t JOIN intake.trip o ON o.agency_id = t.agency_id AND o.trip_id <> t.trip_id AND `+sameRun+`
		WHERE t.agency_id = $1 AND t.trip_id = $2 ORDER BY 1 LIMIT 50`, j.agency, trip)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := j.judge(id); err != nil {
			return err
		}
	}
	return nil
}

// sameRun joins trips t and o that came from one call, or whose reports share a number.
const sameRun = `(o.run = t.run AND o.run <> '' OR o.report = t.report)`

// rejudge judges every trip that fits, and says how many.
func (j *job) rejudge(trip, where string) (int, error) {
	ids, err := list[string](j.ctx, j.tx, "SELECT trip_id FROM intake.trip WHERE agency_id = $1 AND ($2 = '' OR trip_id = $2) AND "+where+" ORDER BY trip_id", j.agency, trip)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := j.judge(id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

type sibling struct {
	TripID, Number, Run, Unit, Last, First, Birth, Status, Day, Pickup string
	Billable                                                           bool
	Payers                                                             []engine.Payer
}

// judge reads the newest report again with what is known now, puts the answers on
// it, and decides where the trip stands.
func (j *job) judge(trip string) error {
	r, err := j.row(trip)
	if err != nil {
		return err
	}
	s, err := j.settings()
	if err != nil {
		return err
	}
	var body []byte
	var number, uuid string
	if err := j.tx.QueryRow(j.ctx, "SELECT number, uuid, body FROM intake.report WHERE agency_id = $1 AND report_key = $2 AND version = $3", j.agency, r.ReportKey, r.Version).Scan(&number, &uuid, &body); err != nil {
		return err
	}
	root, err := readNode(body)
	if err != nil {
		return err
	}
	c, err := care.ReadChart(&s.Agency, trip, &nemsis.Report{Number: number, UUID: uuid, Root: root})
	if err != nil {
		return err
	}
	if err := j.together(c, r); err != nil {
		return err
	}
	if err := settle(c, r.Answers); err != nil {
		return err
	}
	stops, asks := false, []string{}
	for _, q := range c.Questions {
		stops = stops || q.Stops
		asks = append(asks, q.Code)
	}
	tripJSON := toJSON(c.Trip)
	status := Waiting
	switch {
	case r.Status == SetAside:
		status = SetAside
	case r.Released != nil:
		status = Changed
		if len(Differences(r.Released, tripJSON)) == 0 && !stops || refused(r.Answers, tripJSON) {
			status = Released
		}
	case !stops:
		status = Ready
	}
	if _, err := j.tx.Exec(j.ctx, `UPDATE intake.trip SET status = $3, day = $4, run = $5, incident = $6, unit = $7, patient = $8, billable = $9, chart = $10, report = $11, asks = $12 WHERE agency_id = $1 AND trip_id = $2`,
		j.agency, trip, status, c.Trip.DateOfService, c.Run, c.Incident, c.Unit, strings.TrimSpace(c.Trip.Patient.LastName+", "+c.Trip.Patient.FirstName), c.Billable, toJSON(c), c.Report, asks); err != nil {
		return err
	}
	if status == Ready && !j.now.Before(r.Updated.Add(time.Duration(s.HoldHours)*time.Hour)) {
		return j.release(trip, "new", "intake", nil)
	}
	return nil
}

// refused says whether a person already chose to keep what billing has over
// exactly this newer version.
func refused(answers []Answer, trip []byte) bool {
	for _, a := range answers {
		if a.Action == "refuse" && string(a.Value) == `"`+short(string(trip))+`"` {
			return true
		}
	}
	return false
}

// together compares a report with the others of the same call.
func (j *job) together(c *care.Chart, r *row) error {
	rows, err := j.tx.Query(j.ctx, `SELECT trip_id, report, run, unit, chart#>>'{trip,patient,last_name}', chart#>>'{trip,patient,first_name}', coalesce(chart#>>'{trip,patient,birth_date}',''), status, day,
		coalesce(chart#>>'{trip,pickup_time}',''), billable, coalesce(chart#>'{trip,payers}','[]') FROM intake.trip
		WHERE agency_id = $1 AND trip_id <> $2 AND status <> 'set_aside' AND chart <> '{}' AND (run = $3 AND run <> '' OR report = $4) ORDER BY trip_id LIMIT 50`, j.agency, r.TripID, c.Run, c.Report)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (s sibling, err error) {
		err = r.Scan(&s.TripID, &s.Number, &s.Run, &s.Unit, &s.Last, &s.First, &s.Birth, &s.Status, &s.Day, &s.Pickup, &s.Billable, &s.Payers)
		return
	})
	if err != nil {
		return err
	}
	p := &c.Trip.Patient
	riders := 1
	for _, o := range all {
		same := strings.EqualFold(o.Last, p.LastName) && strings.EqualFold(o.First, p.FirstName) && o.Birth == string(p.BirthDate)
		sameDay := near(o.Day, string(c.Trip.DateOfService))
		sameUnit := o.Unit == "" || c.Unit == "" || strings.EqualFold(o.Unit, c.Unit)
		if o.Number == c.Report && sameDay {
			c.Questions = append(c.Questions, care.Question{Code: "number_used_twice", Stops: true,
				Text: fmt.Sprintf("Report number %s is also on trip %s, for %s. Are these two trips, or one report sent twice?", c.Report, o.TripID, name(o.First, o.Last))})
			continue
		}
		if o.Run != c.Run || !sameDay || !o.Billable || !c.Billable {
			continue
		}
		switch {
		case same:
			c.Questions = append(c.Questions, care.Question{Code: "same_trip_twice", Stops: true,
				Text: fmt.Sprintf("Trip %s is the same patient on the same call (%s), and both reports say they carried the patient. Which one is billed?", o.TripID, c.Run)})
		case sameUnit && (o.Pickup == "" || c.Trip.PickupTime == "" || o.Pickup == c.Trip.PickupTime || apart(o.Pickup, c.Trip.PickupTime) <= 30):
			riders++
			x := engine.OtherPatient{Name: name(o.First, o.Last)}
			for _, y := range o.Payers {
				if y.Kind == engine.TexasMedicaid {
					x.MedicaidNumber = y.MemberID
				}
			}
			c.Trip.OtherPatients = append(c.Trip.OtherPatients, x)
			c.Sources["other_patients"] = append(c.Sources["other_patients"], care.Source{Element: "other report", Title: "Another report of the same call and unit", Value: o.Number, Label: o.TripID})
		}
	}
	if riders > 1 {
		switch n := c.Trip.PatientsOnBoard; {
		case n == 0:
			c.Trip.PatientsOnBoard = riders
			c.Sources["patients_on_board"] = append(c.Sources["patients_on_board"], care.Source{Element: "other report", Title: "Reports of the same call and unit", Value: fmt.Sprint(riders)})
		case n < riders:
			c.Questions = append(c.Questions, care.Question{Code: "patients_on_board", Field: "patients_on_board", Stops: true,
				Text: fmt.Sprintf("The report says %d patient on board, but %d reports of this call have the same unit and pickup time. How many were on board?", n, riders)})
		}
	}
	if n := c.Trip.PatientsOnBoard; c.Billable && n > riders {
		// The other report usually follows within hours, and it changes this claim.
		// After the agency's own time limit the trip goes on without it.
		c.Questions = append(c.Questions, care.Question{Code: "other_report_missing", Field: "patients_on_board", Stops: r.Released == nil && j.now.Before(r.First.Add(time.Duration(j.set.LateHours)*time.Hour)),
			Text: fmt.Sprintf("The report says %d patients were on board, but only %d of their reports arrived.", n, riders)})
	}
	return nil
}

func name(first, last string) string {
	if s := strings.TrimSpace(first + " " + last); s != "" {
		return s
	}
	return "a patient with no name"
}

func near(a, b string) bool {
	x, y := engine.Date(a), engine.Date(b)
	if !x.Valid() || !y.Valid() {
		return a == b
	}
	n := engine.Days(x, y)
	return n >= -1 && n <= 1
}

func apart(a, b string) int {
	x, e1 := time.Parse("15:04", a)
	y, e2 := time.Parse("15:04", b)
	if e1 != nil || e2 != nil {
		return 0
	}
	n := int(x.Sub(y).Minutes())
	if n < 0 {
		n = -n
	}
	return min(n, 1440-n)
}

// settle puts the answers on a chart. A question that was answered goes away. When
// the report itself changed after a person set a fact, the question comes back.
func settle(c *care.Chart, answers []Answer) error {
	tree := map[string]any{}
	d := json.NewDecoder(bytes.NewReader(toJSON(c.Trip)))
	d.UseNumber()
	if err := d.Decode(&tree); err != nil {
		return err
	}
	set := map[string]Answer{}
	for _, a := range answers {
		if a.Action == "set" {
			set[a.Field] = a // the last word counts
		} else if a.Action == "keep" && a.Field != "" {
			delete(set, a.Field)
		}
	}
	fields := keys(set)
	settled := map[string]bool{}
	for _, f := range fields {
		a := set[f]
		now := toJSON(at(tree, f))
		if !bytes.Equal(now, compact(a.Was)) && !bytes.Equal(now, compact(a.Value)) {
			c.Questions = append(c.Questions, care.Question{Code: "report_disagrees", Field: f, Stops: true,
				Text: fmt.Sprintf("%s set %s to %s when the report said %s. A newer report says %s. Which is right?", a.By, f, a.Value, a.Was, now)})
			continue
		}
		var v any
		d := json.NewDecoder(bytes.NewReader(a.Value))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			return err
		}
		put(tree, f, v)
		settled[f] = true
		c.Sources[f] = append(c.Sources[f], care.Source{Element: "person", Title: "Set by " + a.By, Value: string(a.Value), How: a.Basis})
	}
	var t engine.Trip
	s := json.NewDecoder(bytes.NewReader(toJSON(tree)))
	s.DisallowUnknownFields()
	if err := s.Decode(&t); err != nil {
		return fmt.Errorf("an answer does not fit: %w", err)
	}
	c.Trip = t
	if settled["outcome"] {
		c.Billable = in(t.Outcome, engine.Transported, engine.DiedBeforeLoading, engine.DiedAfterLoading)
	}
	c.Questions = slices.DeleteFunc(c.Questions, func(q care.Question) bool {
		if q.Field != "" && settled[q.Field] && q.Code != "report_disagrees" {
			return true
		}
		for _, a := range answers {
			if a.Code == q.Code && a.Text == q.Text && (a.Action == "keep" || a.Action == "set" && settled[a.Field]) {
				return true
			}
		}
		return false
	})
	sort.SliceStable(c.Questions, func(i, k int) bool { return c.Questions[i].Stops && !c.Questions[k].Stops })
	return nil
}

func in(s string, l ...string) bool { return slices.Contains(l, s) }

func compact(b []byte) []byte {
	if len(b) == 0 {
		return []byte("null")
	}
	var w bytes.Buffer
	if json.Compact(&w, b) != nil {
		return b
	}
	return w.Bytes()
}

func at(tree map[string]any, field string) any {
	var v any = tree
	for _, k := range strings.Split(field, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func put(tree map[string]any, field string, v any) {
	p := strings.Split(field, ".")
	for _, k := range p[:len(p)-1] {
		m, ok := tree[k].(map[string]any)
		if !ok {
			m = map[string]any{}
			tree[k] = m
		}
		tree = m
	}
	if v == nil {
		delete(tree, p[len(p)-1])
		return
	}
	tree[p[len(p)-1]] = v
}

// Difference is one fact that changed.
type Difference struct {
	Field string          `json:"field"`
	Was   json.RawMessage `json:"was"`
	Now   json.RawMessage `json:"now"`
}

// Differences compares two trips fact by fact.
func Differences(was, now []byte) []Difference {
	a, b := map[string]any{}, map[string]any{}
	for i, x := range [][]byte{was, now} {
		d := json.NewDecoder(bytes.NewReader(x))
		d.UseNumber()
		if d.Decode([]*map[string]any{&a, &b}[i]) != nil {
			return []Difference{{Field: "", Was: was, Now: now}}
		}
	}
	out := []Difference{}
	var walk func(string, any, any)
	walk = func(path string, a, b any) {
		x, ok1 := a.(map[string]any)
		y, ok2 := b.(map[string]any)
		if !ok1 || !ok2 {
			if !bytes.Equal(toJSON(a), toJSON(b)) {
				out = append(out, Difference{path, toJSON(a), toJSON(b)})
			}
			return
		}
		all := map[string]bool{}
		for k := range x {
			all[k] = true
		}
		for k := range y {
			all[k] = true
		}
		for _, k := range keys(all) {
			walk(strings.TrimPrefix(path+"."+k, "."), x[k], y[k])
		}
	}
	walk("", a, b)
	return out
}

// release hands a trip on to billing.
func (j *job) release(trip, kind, by string, extra map[string]any) error {
	var c care.Chart
	var version int
	var key string
	var before json.RawMessage
	if err := j.tx.QueryRow(j.ctx, "SELECT chart, version, report_key, released FROM intake.trip WHERE agency_id = $1 AND trip_id = $2", j.agency, trip).Scan(&c, &version, &key, &before); err != nil {
		return err
	}
	doc := map[string]any{"trip": c.Trip, "report_number": c.Report, "report_version": version, "billable": c.Billable, "why_nobody_was_carried": c.NoRide, "emergency": c.Emergency,
		"payment_method": c.Method, "phone": c.Phone, "complaint": c.Complaint, "narrative": c.Words, "certified_reasons": c.Reasons, "run_number": c.Run, "incident_number": c.Incident, "unit": c.Unit, "questions": c.Questions, "sources": c.Sources}
	if before != nil {
		doc["differences"] = Differences(before, toJSON(c.Trip))
	}
	for k, v := range extra {
		doc[k] = v
	}
	var seq int64
	if err := j.tx.QueryRow(j.ctx, "INSERT INTO intake.feed SELECT $1, coalesce(max(seq),0)+1, $2, $3, $4, $5 FROM intake.feed WHERE agency_id = $1 RETURNING seq", j.agency, trip, kind, j.now, doc).Scan(&seq); err != nil {
		return err
	}
	status, released := Released, any(toJSON(c.Trip))
	if kind == "withdrawn" {
		status, released = SetAside, nil
	}
	if _, err := j.tx.Exec(j.ctx, "UPDATE intake.trip SET status = $3, released = $4, released_at = $5 WHERE agency_id = $1 AND trip_id = $2", j.agency, trip, status, released, j.now); err != nil {
		return err
	}
	return j.log(trip, by, "handed_on", map[string]any{"seq": seq, "kind": kind, "report_version": version})
}

// Reply is one decision of a person about a trip.
type Reply struct {
	Action string          `json:"action"` // set, keep, set_aside, bring_back, send_change or refuse_change
	Code   string          `json:"code"`
	Text   string          `json:"text"`
	Field  string          `json:"field"`
	Value  json.RawMessage `json:"value"`
	Basis  string          `json:"basis"`
	Place  *care.Place     `json:"place,omitempty"`  // for place_kind: the building, for the agency's list
	Person *care.Person    `json:"person,omitempty"` // for crew_unknown: who has the number
}

// mustSet are the questions that can not be answered with "leave it as it is",
// because the report says nothing a claim could rest on.
var mustSet = []string{"outcome_missing", "when_pronounced", "body_carried", "no_date", "time_unreadable", "place_kind", "crew_unknown", "report_disagrees", "emergency_but_booked", "same_trip_twice"}

// Reply takes a person's decision.
func (d *Desk) Reply(ctx context.Context, agency, trip string, a Reply, by string) error {
	a.Basis = strings.TrimSpace(a.Basis)
	if a.Basis == "" {
		return bad("no_basis", "Say what this rests on, such as a call to the station or a paper you saw.")
	}
	return d.change(ctx, agency, func(j *job) error {
		r, err := j.row(trip)
		if err != nil {
			return err
		}
		var c care.Chart
		if err := j.tx.QueryRow(ctx, "SELECT chart FROM intake.trip WHERE agency_id = $1 AND trip_id = $2", agency, trip).Scan(&c); err != nil {
			return err
		}
		if err := j.log(trip, by, a.Action, a); err != nil {
			return err
		}
		add := func(x Answer) error {
			x.Basis, x.By, x.At = a.Basis, by, j.now
			_, err := j.tx.Exec(ctx, "UPDATE intake.trip SET answers = answers || $3::jsonb WHERE agency_id = $1 AND trip_id = $2", agency, trip, toJSON([]Answer{x}))
			return err
		}
		asked := func() *care.Question {
			for i := range c.Questions {
				if q := &c.Questions[i]; q.Code == a.Code && (a.Text == "" || q.Text == a.Text) && (a.Field == "" || q.Field == "" || q.Field == a.Field) {
					return q
				}
			}
			return nil
		}
		switch a.Action {
		case "set":
			if err := j.set1(&c, a, asked(), by, add); err != nil {
				return err
			}
		case "keep":
			q := asked()
			if q == nil {
				return Problem{409, "no_question", "That question is not open on this trip."}
			}
			if in(q.Code, mustSet...) {
				return bad("needs_an_answer", "This one needs an answer. The report can not be left as it is.")
			}
			if err := add(Answer{Code: q.Code, Text: q.Text, Action: "keep"}); err != nil {
				return err
			}
		case "set_aside":
			if r.Status == SetAside {
				return Problem{409, "already", "The trip is already set aside."}
			}
			if _, err := j.tx.Exec(ctx, "UPDATE intake.trip SET aside = $3 WHERE agency_id = $1 AND trip_id = $2", agency, trip, a.Basis); err != nil {
				return err
			}
			if r.Released != nil {
				if err := j.release(trip, "withdrawn", by, map[string]any{"reason": a.Basis}); err != nil {
					return err
				}
			} else if _, err := j.tx.Exec(ctx, "UPDATE intake.trip SET status = 'set_aside' WHERE agency_id = $1 AND trip_id = $2", agency, trip); err != nil {
				return err
			}
		case "bring_back":
			if r.Status != SetAside {
				return Problem{409, "not_aside", "The trip is not set aside."}
			}
			if _, err := j.tx.Exec(ctx, "UPDATE intake.trip SET aside = '', status = 'waiting' WHERE agency_id = $1 AND trip_id = $2", agency, trip); err != nil {
				return err
			}
		case "send_change", "refuse_change":
			if r.Status != Changed {
				return Problem{409, "no_change", "Nothing on this trip waits to be sent on."}
			}
			if a.Action == "refuse_change" {
				if err := add(Answer{Action: "refuse", Value: toJSON(short(string(toJSON(c.Trip))))}); err != nil {
					return err
				}
				break
			}
			for _, q := range c.Questions {
				if q.Stops {
					return Problem{409, "questions_open", "Answer the open questions first."}
				}
			}
			return j.release(trip, "changed", by, nil)
		default:
			return bad("bad_action", "action must be set, keep, set_aside, bring_back, send_change or refuse_change.")
		}
		return j.judgeRun(trip)
	})
}

// never are the fields nobody can set by hand here.
var never = []string{"agency_id", "trip_id", "draft", "answers", "payers"}

func (j *job) set1(c *care.Chart, a Reply, q *care.Question, by string, add func(Answer) error) error {
	switch {
	case a.Person != nil:
		if err := j.savePeople([]care.Person{*a.Person}, by); err != nil {
			return err
		}
		_, err := j.rejudge("", "status = 'waiting' AND 'crew_unknown' = ANY(asks)")
		return err
	case a.Place != nil:
		if a.Place.Kind == "" || a.Place.Kind == care.NursingHome {
			return bad("bad_place", "Say what kind of place it is.")
		}
		if err := j.savePlaces([]care.Place{*a.Place}, by, true); err != nil {
			return err
		}
		_, err := j.rejudge("", "status = 'waiting' AND 'place_kind' = ANY(asks)")
		return err
	}
	if a.Field == "" && q != nil {
		a.Field = q.Field
	}
	root, _, _ := strings.Cut(a.Field, ".")
	if a.Field == "" || in(root, never...) || len(a.Value) == 0 {
		return bad("bad_field", "Say which fact to set and to what. These can not be set here: %s.", strings.Join(never, ", "))
	}
	// Try it on the trip first, so that a wrong word is refused now.
	tree := map[string]any{}
	d := json.NewDecoder(bytes.NewReader(toJSON(c.Trip)))
	d.UseNumber()
	if err := d.Decode(&tree); err != nil {
		return err
	}
	was := toJSON(at(tree, a.Field))
	for i := len(c.Sources[a.Field]) - 1; i >= 0; i-- { // the report's own value, not an earlier answer
		if c.Sources[a.Field][i].Element == "person" {
			r, err := j.row(c.Trip.TripID)
			if err != nil {
				return err
			}
			for _, old := range r.Answers {
				if old.Action == "set" && old.Field == a.Field {
					was = compact(old.Was)
				}
			}
			break
		}
	}
	if q != nil && q.Code == "report_disagrees" {
		was = toJSON(at(tree, a.Field)) // the newer report's value; the answer now stands against that
	}
	var v any
	vd := json.NewDecoder(bytes.NewReader(a.Value))
	vd.UseNumber()
	if err := vd.Decode(&v); err != nil {
		return bad("bad_value", "value is not JSON.")
	}
	put(tree, a.Field, v)
	var t engine.Trip
	s := json.NewDecoder(bytes.NewReader(toJSON(tree)))
	s.DisallowUnknownFields()
	if err := s.Decode(&t); err != nil {
		return bad("bad_value", "%s can not be %s: %v.", a.Field, a.Value, err)
	}
	if t.Outcome != "" && !in(t.Outcome, engine.Transported, engine.DiedBeforeCall, engine.DiedBeforeLoading, engine.DiedAfterLoading, engine.NoTransport) {
		return bad("bad_value", "outcome must be transported, died_before_dispatch, died_before_loading, died_after_loading or no_transport.")
	}
	if k := map[string]string{"origin.kind": t.Origin.Kind, "destination.kind": t.Destination.Kind}[a.Field]; strings.HasSuffix(a.Field, ".kind") && Kinds[k] == "" {
		return bad("bad_value", "A place must be one of: %s.", strings.Join(keys(Kinds), ", "))
	}
	return add(Answer{Code: a.Code, Field: a.Field, Text: a.Text, Action: "set", Value: compact(a.Value), Was: was})
}
