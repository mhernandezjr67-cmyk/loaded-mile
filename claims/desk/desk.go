package desk

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"loadedmile/claims/engine"
)

// Problem is a mistake the person can put right.
type Problem struct {
	Status int
	Text   string
}

func (p *Problem) Error() string { return p.Text }
func bad(format string, a ...any) error {
	return &Problem{400, fmt.Sprintf(format, a...)}
}

// May says whether the person asking may see or work an agency. nil means all.
type May func(agencyID string) bool

func (m May) ok(agencyID string) bool { return m == nil || m(agencyID) }

// Desk is the questions of one batch and the answers so far.
type Desk struct {
	Now func() time.Time

	mu      sync.Mutex
	answers *Answers
	raw     *engine.Batch // as it came
	batch   *engine.Batch // with the answers on it
	report  *engine.Report
	open    map[string]*Question
	order   []*Question
}

// Question is one thing to ask, and every trip that waits for it.
type Question struct {
	QuestionID string          `json:"question_id"`
	What       string          `json:"what"`
	AgencyID   string          `json:"agency_id"`
	AgencyName string          `json:"agency_name"`
	PayerID    string          `json:"office_ally_payer_id,omitempty"`
	PayerName  string          `json:"payer_name,omitempty"`
	AskedOf    []string        `json:"trip_ids,omitempty"` // for a question about certain trips
	Reason     string          `json:"reason"`
	Sources    []engine.Source `json:"sources"`
	Waiting    int             `json:"trips_waiting"`
	Only       int             `json:"trips_with_nothing_else"` // trips this answer alone may free
	FirstTrip  engine.Date     `json:"first_trip_date"`
	Due        engine.Date     `json:"file_by,omitempty"` // the nearest filing deadline among them that can still be met
	Hurry      bool            `json:"hurry,omitempty"`   // that is close, or nobody knows it and the first trip is old
	LastAnswer string          `json:"last_answer_id,omitempty"`

	trips []int // places in the report
}

// New makes a desk. Load gives it trips.
func New(a *Answers) *Desk {
	return &Desk{Now: time.Now, answers: a, open: map[string]*Question{}, raw: &engine.Batch{}, batch: &engine.Batch{}, report: &engine.Report{}}
}

// Load puts a batch on the desk in place of the last one.
func (d *Desk) Load(b *engine.Batch) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.raw = b
	d.work()
}

func (d *Desk) work() {
	d.batch = d.answers.Apply(d.raw)
	d.report = d.batch.Check()
	d.open, d.order = d.ask(d.report)
}

func questionID(agency string, a *engine.Ask) string {
	about := slices.Clone(a.TripIDs)
	sort.Strings(about)
	h := sha256.Sum256([]byte(strings.Join(append([]string{agency, a.What, a.PayerID}, about...), "\x00")))
	return "q" + hex.EncodeToString(h[:8])
}

// hurry is how many days before a filing deadline a question goes to the top. When the
// limit itself is the question, a trip older than unasked days puts it there, because
// some plans give 90 days.
const (
	hurry   = 14
	unasked = 60
)

func (d *Desk) ask(rep *engine.Report) (map[string]*Question, []*Question) {
	names := map[string]string{}
	for _, a := range d.batch.Agencies {
		names[a.AgencyID] = a.Name
	}
	open, order := map[string]*Question{}, []*Question{}
	for i, r := range rep.Results {
		mine := map[string]bool{}
		others := 0
		for _, h := range r.Holds {
			if !h.Ask.Answerable() {
				others++
				continue
			}
			mine[questionID(r.AgencyID, h.Ask)] = true
		}
		for _, h := range r.Holds {
			if h.Ask == nil {
				continue
			}
			id := questionID(r.AgencyID, h.Ask)
			if !mine[id] {
				continue
			}
			alone := others == 0 && len(mine) == 1
			mine[id] = false
			q := open[id]
			if q == nil {
				q = &Question{QuestionID: id, What: h.Ask.What, AgencyID: r.AgencyID, AgencyName: names[r.AgencyID], PayerID: h.Ask.PayerID, PayerName: h.Ask.PayerName, AskedOf: h.Ask.TripIDs, Reason: h.Reason, Sources: h.Sources}
				if a := d.answers.current(id); a != nil {
					q.LastAnswer = a.AnswerID
				}
				open[id] = q
				order = append(order, q)
			}
			q.trips = append(q.trips, i)
			q.Waiting++
			if alone {
				q.Only++
			}
			if on := d.batch.Trips[i].DateOfService; on != "" && (q.FirstTrip == "" || on.Before(q.FirstTrip)) {
				q.FirstTrip = on
			}
			if r.FilingDeadline != "" && !r.FilingDeadline.Before(rep.AsOf) && (q.Due == "" || r.FilingDeadline.Before(q.Due)) {
				q.Due = r.FilingDeadline
				q.Hurry = engine.Days(rep.AsOf, q.Due) <= hurry
			}
		}
	}
	// What would soon be too late comes first, then the answers that free the most trips.
	for _, q := range order {
		if q.What == engine.AskDeadline && q.Due == "" && q.FirstTrip != "" {
			q.Hurry = engine.Days(q.FirstTrip, rep.AsOf) > unasked
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Hurry != b.Hurry {
			return a.Hurry
		}
		if a.Hurry && a.Due != b.Due {
			return b.Due == "" || a.Due != "" && a.Due.Before(b.Due)
		}
		if a.Only != b.Only {
			return a.Only > b.Only
		}
		if a.Waiting != b.Waiting {
			return a.Waiting > b.Waiting
		}
		return a.Due != "" && (b.Due == "" || a.Due.Before(b.Due))
	})
	return open, order
}

// Totals is where the trips stand.
type Totals struct {
	Ready       int `json:"ready"`
	Held        int `json:"held"`
	NotBillable int `json:"not_billable"`
	Questions   int `json:"questions"`
	WaitOnUs    int `json:"trips_waiting_on_answers"` // held only by questions on this screen
}

func (d *Desk) totals(may May, agency string) Totals {
	t := Totals{}
	for _, r := range d.report.Results {
		if !may.ok(r.AgencyID) || (agency != "" && r.AgencyID != agency) {
			continue
		}
		switch r.Status {
		case engine.Ready:
			t.Ready++
		case engine.Held:
			t.Held++
			if !slices.ContainsFunc(r.Holds, func(h engine.Hold) bool { return !h.Ask.Answerable() }) {
				t.WaitOnUs++
			}
		default:
			t.NotBillable++
		}
	}
	for _, q := range d.order {
		if may.ok(q.AgencyID) && (agency == "" || q.AgencyID == agency) {
			t.Questions++
		}
	}
	return t
}

// Page is a part of the list of questions.
type Page struct {
	AsOf      engine.Date `json:"as_of"`
	Totals    Totals      `json:"totals"`
	Total     int         `json:"total"`
	Questions []*Question `json:"questions"`
}

// Questions lists what to ask, the most useful first.
func (d *Desk) Questions(may May, agency string, offset, limit int) Page {
	d.mu.Lock()
	defer d.mu.Unlock()
	all := []*Question{}
	for _, q := range d.order {
		if may.ok(q.AgencyID) && (agency == "" || q.AgencyID == agency) {
			all = append(all, q)
		}
	}
	return Page{d.batch.AsOf, d.totals(may, agency), len(all), cut(all, offset, limit)}
}

func cut[T any](l []T, offset, limit int) []T {
	offset = min(max(offset, 0), len(l))
	return append([]T{}, l[offset:min(len(l), offset+max(limit, 0))]...)
}

// TripLine is a trip as the screen shows it.
type TripLine struct {
	AgencyID string      `json:"agency_id"`
	TripID   string      `json:"trip_id"`
	Date     engine.Date `json:"date_of_service"`
	Patient  string      `json:"patient"`
	From     string      `json:"from"`
	To       string      `json:"to"`
	Pickup   string      `json:"pickup_time,omitempty"`
	Dropoff  string      `json:"dropoff_time,omitempty"`
	Miles    string      `json:"miles,omitempty"`
	Crew     []string    `json:"crew"`
	Due      engine.Date `json:"file_by,omitempty"`
	Status   string      `json:"status"`
	Also     []string    `json:"also_held_by"` // the other reasons
	SoFar    string      `json:"worked_out"`   // everything known about its claim, as plain text
}

func (d *Desk) line(i int, but string) TripLine {
	t, r := &d.batch.Trips[i], &d.report.Results[i]
	l := TripLine{AgencyID: t.AgencyID, TripID: t.TripID, Date: t.DateOfService, Patient: strings.Trim(t.Patient.LastName+", "+t.Patient.FirstName, ", "), From: t.Origin.Name, To: t.Destination.Name,
		Pickup: t.PickupTime, Dropoff: t.DropoffTime, Crew: []string{}, Due: r.FilingDeadline, Status: r.Status, Also: []string{}, SoFar: r.Explain(t.DateOfService)}
	switch m := t.Mileage; {
	case m.OdometerAtPickup != nil && m.OdometerAtDestination != nil && *m.OdometerAtDestination > *m.OdometerAtPickup:
		l.Miles = (*m.OdometerAtDestination - *m.OdometerAtPickup).String()
	case m.Charted != nil:
		l.Miles = m.Charted.String()
	}
	for _, c := range t.Crew {
		l.Crew = append(l.Crew, c.Name)
	}
	for _, h := range r.Holds {
		if h.Ask == nil || questionID(r.AgencyID, h.Ask) != but {
			l.Also = append(l.Also, h.Reason)
		}
	}
	return l
}

// Detail is one question with the trips behind it.
type Detail struct {
	*Question
	Trips []TripLine `json:"trips"` // the first 50
	Past  []*Answer  `json:"past_answers"`
}

// Question gives one question.
func (d *Desk) Question(may May, id string) (*Detail, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.open[id]
	if q == nil || !may.ok(q.AgencyID) {
		return nil, &Problem{404, "This question is not open. Someone may have answered it."}
	}
	out := &Detail{Question: q, Trips: []TripLine{}, Past: []*Answer{}}
	seen := map[string]bool{}
	for _, i := range q.trips[:min(50, len(q.trips))] {
		out.Trips = append(out.Trips, d.line(i, id))
		seen[d.report.Results[i].TripID] = true
	}
	for _, other := range q.AskedOf { // the twin may already be on its way
		if seen[other] {
			continue
		}
		for i, r := range d.report.Results {
			if r.AgencyID == q.AgencyID && r.TripID == other {
				out.Trips = append(out.Trips, d.line(i, id))
			}
		}
	}
	for _, a := range d.answers.List {
		if a.QuestionID == id {
			c := *a
			out.Past = append(out.Past, &c)
		}
	}
	return out, nil
}

// Given is an answer as it comes from the screen.
type Given struct {
	QuestionID string      `json:"question_id"`
	Value      Value       `json:"value"`
	Basis      string      `json:"basis"`
	From       engine.Date `json:"from"`
	To         engine.Date `json:"to"`
	LastAnswer string      `json:"last_answer_id"` // what the screen showed as the newest answer
}

// Who is the person answering.
type Who struct{ UserID, Name string }

// Effect is what an answer does to the trips that waited for it.
type Effect struct {
	Answer   *Answer  `json:"answer,omitempty"`
	Ready    int      `json:"now_ready"`
	Closed   int      `json:"now_closed"`   // nothing to bill
	Paper    int      `json:"now_on_paper"` // wait for nothing but the printer
	Held     int      `json:"still_held"`
	Reasons  []Reason `json:"still_held_by"`
	Loosened int      `json:"other_trips_changed"`
}

// Reason counts trips held for one thing.
type Reason struct {
	Rule   string `json:"rule"`
	Text   string `json:"reason"`
	Trips  int    `json:"trips"`
	TripID string `json:"example_trip_id"`
	// Of the trips held for it, the nearest filing deadline that can still be met, and
	// whether it is close. The example is then the trip with that deadline.
	Due   engine.Date `json:"file_by,omitempty"`
	Hurry bool        `json:"hurry,omitempty"`
	Ours  bool        `json:"a_question_here"`
}

// check makes an answer from what came, or says what is wrong with it.
func (d *Desk) check(may May, who Who, g Given) (*Answer, error) {
	q := d.open[g.QuestionID]
	if q == nil || !may.ok(q.AgencyID) {
		return nil, &Problem{409, "This question is not open any more. Someone may have answered it."}
	}
	if q.LastAnswer != g.LastAnswer {
		return nil, &Problem{409, "Someone answered this while it was on your screen. Look at their answer first."}
	}
	name, basis := strings.Join(strings.Fields(who.Name), " "), strings.Join(strings.Fields(g.Basis), " ")
	if name == "" {
		return nil, bad("Say who is answering.")
	}
	if len(basis) < 4 || len(basis) > 300 {
		return nil, bad("Say what the answer rests on, such as a contract page or a call, in 4 to 300 letters.")
	}
	now := d.Now()
	a := &Answer{AnswerID: "a" + strings.ToLower(rand.Text()[:16]), QuestionID: q.QuestionID, What: q.What, AgencyID: q.AgencyID, Basis: basis, AnsweredBy: name, UserID: who.UserID, AnsweredOn: engine.Date(now.Format("2006-01-02")), At: now.Format(time.RFC3339)}
	if a.AnsweredOn.After(d.batch.AsOf) { // the batch may be from yesterday
		a.AnsweredOn = d.batch.AsOf
	}
	text := strings.Join(strings.Fields(g.Value.Text), " ")
	if q.PayerID != "" {
		a.PayerID, a.PayerName, a.From, a.To = q.PayerID, q.PayerName, g.From, g.To
		if a.From != "" && a.To != "" && a.To.Before(a.From) {
			return nil, bad("The last day comes before the first.")
		}
	} else {
		a.TripIDs = slices.Clone(q.AskedOf)
		if g.From != "" || g.To != "" {
			return nil, bad("Dates belong to a plan's terms, not to one trip.")
		}
	}
	switch q.What {
	case engine.AskNoTransport, engine.AskAuth, engine.AskPCS:
		if g.Value.Yes == nil {
			return nil, bad("Choose yes or no.")
		}
		a.Value.Yes = g.Value.Yes
	case engine.AskLetters:
		if text != engine.NoLetters && text != engine.PickupTwice {
			return nil, bad("Choose how the payer wants the letters.")
		}
		a.Value.Text = text
	case engine.AskNotCovered:
		if text != engine.BillForDenial && text != engine.NoMedicareClaim {
			return nil, bad("Choose whether Medicare is billed for its refusal.")
		}
		a.Value.Text = text
	case engine.AskShared:
		if text != engine.SharedGM && text != engine.SharedNone {
			return nil, bad("Choose whether the payer wants GM.")
		}
		a.Value.Text = text
	case engine.AskForm:
		if text != engine.Professional && text != engine.Institutional {
			return nil, bad("Choose one of the two claims.")
		}
		a.Value.Text = text
	case engine.AskDeadline:
		if g.Value.Days < 1 || g.Value.Days > 1100 {
			return nil, bad("Enter the number of days, from 1 to 1100.")
		}
		a.Value.Days = g.Value.Days
	case engine.AskFilingCode:
		if a.Value.Text = strings.ToUpper(text); !engine.FilingCode(a.Value.Text) {
			return nil, bad("That is no claim filing code. Examples: CI for a commercial insurer, BL for Blue Cross, 16 for a Medicare Advantage HMO.")
		}
	case engine.SeparateTrips:
		if g.Value.Keep != "" && !slices.Contains(q.AskedOf, g.Value.Keep) {
			return nil, bad("Choose which of these trips stays.")
		}
		if g.Value.Keep == "" && (g.Value.Yes == nil || !*g.Value.Yes) {
			return nil, bad("Say that they were two trips, or choose the one that stays.")
		}
		if g.Value.Keep != "" && g.Value.Yes != nil && *g.Value.Yes {
			return nil, bad("They cannot be two trips and one trip.")
		}
		a.Value.Yes, a.Value.Keep = g.Value.Yes, g.Value.Keep
	case engine.DenialIsFinal:
		if g.Value.Yes == nil || !*g.Value.Yes {
			return nil, bad("Answer only when Medicare's denial is final. Until then, the appeal comes first.")
		}
		a.Value.Yes = g.Value.Yes
	case engine.LiabilityWithdrawn:
		if g.Value.Yes == nil || !*g.Value.Yes {
			return nil, bad("Answer only when the claim and any lien are withdrawn. To keep them, leave this open.")
		}
		a.Value.Yes = g.Value.Yes
	case engine.SignerIsNotCrew:
		if g.Value.Yes == nil || !*g.Value.Yes {
			return nil, bad("Confirm only when they are two people. If the crew signed, get a new certification.")
		}
		a.Value.Yes = g.Value.Yes
	case engine.AskNearer:
		if text == "" || g.Value.Miles == nil || *g.Value.Miles <= 0 {
			return nil, bad("Enter the nearer facility and its loaded miles from the pickup.")
		}
		for i := range d.batch.Trips {
			if t := &d.batch.Trips[i]; t.AgencyID == q.AgencyID && slices.Contains(q.AskedOf, t.TripID) && !t.NearerFits(*g.Value.Miles) {
				return nil, bad("%s miles is not nearer: trip %s was no longer than that. If the trip's own miles are wrong, they have to be put right on the trip.", g.Value.Miles, t.TripID)
			}
		}
		a.Value.Text, a.Value.Miles = text, g.Value.Miles
	case engine.AskEmergencyCode:
		if a.Value.Text = strings.ToUpper(strings.ReplaceAll(text, ".", "")); !engine.EmergencyCode(a.Value.Text) {
			return nil, bad("That is not on Texas Medicaid's list of emergency condition codes.")
		}
	case engine.AskLacked:
		if text == "" {
			return nil, bad("Enter the service the first hospital did not have.")
		}
		if room := d.batch.LackedRoom(); len(text) > room {
			return nil, bad("The claim has room for %d letters. Make it shorter.", room)
		}
		a.Value.Text = text
	default:
		return nil, bad("This question cannot be answered here.")
	}
	return a, nil
}

// effect compares the report before and after for the trips of a question.
func (d *Desk) effect(q *Question, after *engine.Report) Effect {
	e := Effect{Reasons: []Reason{}}
	mine := map[int]bool{}
	for _, i := range q.trips {
		mine[i] = true
	}
	count := map[string]*Reason{}
	for i, r := range after.Results {
		if !mine[i] {
			if r.Status != d.report.Results[i].Status {
				e.Loosened++
			}
			continue
		}
		switch r.Status {
		case engine.Ready:
			e.Ready++
		case engine.NotBillable:
			e.Closed++
		default:
			if r.PaperOnly {
				e.Paper++
				continue
			}
			e.Held++
			tally(count, &r, after.AsOf)
		}
	}
	e.Reasons = ranked(count)
	return e
}

func tally(count map[string]*Reason, r *engine.Result, asOf engine.Date) {
	seen := map[string]bool{}
	for _, h := range r.Holds {
		k := h.Rule + "\x00" + Plain(h.Reason)
		if seen[k] {
			continue
		}
		seen[k] = true
		if count[k] == nil {
			count[k] = &Reason{Rule: h.Rule, Text: Plain(h.Reason), TripID: r.TripID, Ours: h.Ask.Answerable()}
		}
		count[k].Trips++
		if x, due := count[k], r.FilingDeadline; due != "" && !due.Before(asOf) && (x.Due == "" || due.Before(x.Due)) {
			x.Due, x.TripID, x.Hurry = due, r.TripID, engine.Days(asOf, due) <= hurry
		}
	}
}

func ranked(count map[string]*Reason) []Reason {
	out := []Reason{}
	for _, x := range count {
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Trips != out[j].Trips {
			return out[i].Trips > out[j].Trips
		}
		return out[i].Text < out[j].Text
	})
	return out
}

var figures = regexp.MustCompile(`\$?\b[\w.,-]*\d[\w.,/-]*%?`)

// Plain takes the numbers out of a reason, so equal ones count together.
func Plain(s string) string {
	return strings.TrimSpace(figures.ReplaceAllStringFunc(s, func(w string) string {
		if strings.HasPrefix(w, "A0") || w == "U.S." {
			return w
		}
		tail := ""
		if strings.HasSuffix(w, ".") || strings.HasSuffix(w, ",") {
			tail = w[len(w)-1:]
		}
		return "#" + tail
	}))
}

// Try says what an answer would do, and saves nothing.
func (d *Desk) Try(may May, who Who, g Given) (*Effect, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.TrimSpace(who.Name) == "" {
		who.Name = "Someone"
	}
	if len(strings.TrimSpace(g.Basis)) < 4 {
		g.Basis = "not said yet"
	}
	a, err := d.check(may, who, g)
	if err != nil {
		return nil, err
	}
	rest := slices.DeleteFunc(d.answers.standing(), func(x *Answer) bool { return x.QuestionID == a.QuestionID && x.From == a.From })
	e := d.effect(d.open[g.QuestionID], apply(d.raw, append([]*Answer{a}, rest...)).Check())
	return &e, nil
}

// Give saves an answer.
func (d *Desk) Give(may May, who Who, g Given) (*Effect, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, err := d.check(may, who, g)
	if err != nil {
		return nil, err
	}
	q, before := d.open[g.QuestionID], d.report
	if err := d.answers.add(line{Answer: a}); err != nil {
		return nil, err
	}
	d.work()
	after := d.report
	d.report = before
	e := d.effect(q, after)
	d.report, e.Answer = after, a
	return &e, nil
}

// TakeBack withdraws an answer. What was sent in the meantime stays sent.
func (d *Desk) TakeBack(may May, who Who, answerID, why string) (*Answer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.answers.byID[answerID]
	switch why = strings.Join(strings.Fields(why), " "); {
	case a == nil || !may.ok(a.AgencyID):
		return nil, &Problem{404, "There is no such answer."}
	case a.Withdrawn != nil:
		return nil, &Problem{409, a.Withdrawn.By + " already took this back."}
	case strings.TrimSpace(who.Name) == "":
		return nil, bad("Say who is taking it back.")
	case why == "" || len(why) > 300:
		return nil, bad("Say why, in up to 300 letters.")
	}
	if err := d.answers.add(line{Withdraw: answerID, Taken: &Withdrawal{By: who.Name, UserID: who.UserID, At: d.Now().Format(time.RFC3339), Why: why}}); err != nil {
		return nil, err
	}
	d.work()
	c := *a
	return &c, nil
}

// Past lists the answers given, newest first.
func (d *Desk) Past(may May, agency string, offset, limit int) (total int, out []*Answer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	all := []*Answer{}
	for i := len(d.answers.List) - 1; i >= 0; i-- {
		if a := d.answers.List[i]; may.ok(a.AgencyID) && (agency == "" || a.AgencyID == agency) {
			c := *a
			all = append(all, &c)
		}
	}
	return len(all), cut(all, offset, limit)
}

// Elsewhere counts the holds this screen cannot settle: facts for the crew, the
// patient or the payer.
func (d *Desk) Elsewhere(may May, agency string) []Reason {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := map[string]*Reason{}
	for i := range d.report.Results {
		r := &d.report.Results[i]
		if r.Status == engine.Held && may.ok(r.AgencyID) && (agency == "" || r.AgencyID == agency) {
			tally(count, r, d.report.AsOf)
		}
	}
	out := slices.DeleteFunc(ranked(count), func(r Reason) bool { return r.Ours })
	slices.SortStableFunc(out, func(a, b Reason) int { // what would soon be too late comes first
		switch {
		case a.Hurry != b.Hurry && a.Hurry:
			return -1
		case a.Hurry != b.Hurry:
			return 1
		case a.Hurry:
			return strings.Compare(string(a.Due), string(b.Due))
		}
		return 0
	})
	return out
}

// Agencies lists the agencies of the batch that the person may see.
func (d *Desk) Agencies(may May) []map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []map[string]string{}
	for _, a := range d.batch.Agencies {
		if may.ok(a.AgencyID) {
			out = append(out, map[string]string{"agency_id": a.AgencyID, "name": a.Name})
		}
	}
	return out
}
