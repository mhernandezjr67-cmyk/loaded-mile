package join

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/demo/payments"
)

// Stages of a trip in our books. Core keeps its own eleven stages in between.
const (
	WaitingForChart = "waiting_for_chart"
	Preparing       = "preparing"
	InCore          = "in_core"
	Settling        = "settling" // core is done and some money or question is still open
	Closed          = "closed"
)

// Record is everything we hold on one trip. Sources are kept as they came; the
// claims trip is worked out from them each time, so a better source or a
// person's fix is never lost under an older copy.
type Record struct {
	Chart    *parts.ChartDoc `json:"chart,omitempty"`
	Booking  *parts.Booking  `json:"booking,omitempty"`
	Papers   []Paper         `json:"papers,omitempty"`
	Coverage *parts.Coverage `json:"coverage,omitempty"`
	Card     *newCard        `json:"card,omitempty"`    // the card as a person read it later
	Cards    []*newCard      `json:"cards,omitempty"`   // cards of other insurances, read before that one
	Rulings  []parts.Ruling  `json:"rulings,omitempty"` // for the coverage part, before it is asked again
	Added    []parts.Cover   `json:"added,omitempty"`   // insurance the patient told us about later
	Fixes    json.RawMessage `json:"fixes,omitempty"`   // a person's corrections, laid over the claims trip
	Late     []parts.Late    `json:"late,omitempty"`    // who made them, when and why
	Separate *Separate       `json:"separate,omitempty"`

	Changed  bool     `json:"changed,omitempty"`   // a source changed since core last saw the trip
	Given    int      `json:"given,omitempty"`     // versions handed to core
	GivenSum string   `json:"given_sum,omitempty"` // of the last one
	GivenKey string   `json:"given_key,omitempty"` // what in it decides core's claim
	Asked    []string `json:"asked,omitempty"`     // papers we have asked for

	Order    []string                        `json:"order,omitempty"` // payers in billing order
	Lines    []payments.ClaimLine            `json:"lines,omitempty"`
	Emerg    bool                            `json:"emergency,omitempty"`
	Rates    map[string]map[string]int64     `json:"rates,omitempty"` // official prices, by payer and code
	Fees     map[string]map[string]parts.Fee `json:"fees,omitempty"`  // the same for each whole line, to the cent
	Prepared map[string]string               `json:"prepared,omitempty"`
	Actions  []payments.Action               `json:"actions,omitempty"`
	Shown    map[string]payments.Proposal    `json:"shown,omitempty"`
	Decide   []payments.Decision             `json:"decide,omitempty"` // a person's answers the payments part has not seen yet

	Money      bool              `json:"money,omitempty"`      // something about money changed
	AskCover   bool              `json:"ask_cover,omitempty"`  // a coverage question is on its way; after a crash it is asked again
	CoreKnows  string            `json:"core_knows,omitempty"` // the patient under the name core was given
	Rechecked  []string          `json:"rechecked,omitempty"`  // denials for which we asked the payer again who is covered
	Held       []string          `json:"held,omitempty"`       // what compliance wants a person to decide
	Released   []string          `json:"released,omitempty"`   // what a person let go
	LetGoBy    string            `json:"let_go_by,omitempty"`
	LetGoWords string            `json:"let_go_words,omitempty"`
	Tried      map[string]string `json:"tried,omitempty"`      // the last claim number shown to compliance and not sent, by payer
	Waiting    string            `json:"waiting,omitempty"`    // a corrected claim that waits for compliance's question
	Letters    []string          `json:"letters,omitempty"`    // appeals sent
	Kept       int64             `json:"kept_cents,omitempty"` // kept back from later checks because of this trip, as booked
	KeptMoves  int               `json:"kept_moves,omitempty"`
	KeptTraces []string          `json:"kept_traces,omitempty"` // those checks
	TakenBack  []string          `json:"taken_back,omitempty"`  // payers that took all back, and a person has decided
	LetterOn   string            `json:"letter_on,omitempty"`   // when the last one left
	Terms      int               `json:"terms,omitempty"`       // how often the terms were posted
	Disputed   map[string]string `json:"disputed,omitempty"`    // short payments we wrote to the payer about, and when
	Told       map[string]string `json:"told,omitempty"`        // payers a person told that an earlier payer changed its answer, and when
	Extra      map[string]string `json:"extra,omitempty"`       // money to give back that compliance knows of, by payer
	Bill       json.RawMessage   `json:"bill,omitempty"`        // the last balance patient billing got
	Bills      int               `json:"bills,omitempty"`       // how many of them came from these books and not from core
	BillEnd    string            `json:"bill_end,omitempty"`    // what patient billing made of the last one of ours
	HandOff    int64             `json:"hand_off_cents,omitempty"`
	SelfPay    bool              `json:"self_pay,omitempty"`
	Over       *over             `json:"over,omitempty"`              // the insurer that Medicare passed the claim on to, and nobody had named
	AddedOn    string            `json:"medicaid_added_on,omitempty"` // a person saw that the state gave Medicaid on this day, after the trip
	Stands     map[string]*stand `json:"stands,omitempty"`            // what a silent payer last said about a claim, by claim
	AskStand   bool              `json:"ask_stand,omitempty"`         // the payer is to be asked what became of the claim
	SendAgain  string            `json:"send_again,omitempty"`        // who settled what stopped a claim in core, which may go now
	WaitsFor   []string          `json:"waits_for,omitempty"`         // questions about a plan that must be answered first, here or on another trip

	CoreOutcome string `json:"core_outcome,omitempty"`
	ClosedBy    string `json:"closed_by,omitempty"`
	Swept       bool   `json:"swept,omitempty"` // the claims that were open when a manager closed the trip are given up
}

// Separate is a person's word that trips of one day really were different trips.
type Separate struct {
	Trips []string `json:"trip_ids"`
	By    string   `json:"by"`
	On    string   `json:"on"`
	Words string   `json:"words"`
}

// Paper is what we keep of one paper from the mailroom.
type Paper struct {
	DocID string            `json:"doc_id"`
	Kind  string            `json:"kind"`
	Date  string            `json:"date"`
	Facts map[string]string `json:"facts"`
}

// Trip is one trip, locked for this transaction.
type Trip struct {
	t                         *Tx
	ID, Claim, Stage, Outcome string
	Person, ServiceDate       string
	Rec                       Record
	Wake                      *time.Time
	steps                     int
	plans                     []ask             // questions about a plan behind the last claim the rules held; not saved
	onPaper                   map[string]string // claims just worked out that the payer takes only on paper, and why; not saved
}

const tripColumns = "trip_id, claim_id, stage, outcome, person, coalesce(service_date::text,''), record, wake_at, steps"

func (t *Tx) scanTrip(sql string, args ...any) (*Trip, error) {
	tr := &Trip{t: t}
	var raw []byte
	ok, err := t.one(sql, args, &tr.ID, &tr.Claim, &tr.Stage, &tr.Outcome, &tr.Person, &tr.ServiceDate, &raw, &tr.Wake, &tr.steps)
	if err != nil || !ok {
		return nil, err
	}
	return tr, json.Unmarshal(raw, &tr.Rec)
}

// trip loads and locks one trip. It returns nil when there is none.
func (t *Tx) trip(id string) (*Trip, error) {
	return t.scanTrip("SELECT "+tripColumns+" FROM trips WHERE agency_id=$1 AND trip_id=$2 FOR UPDATE", t.Agency.AgencyID, id)
}

// tripOrNew makes the row the first time anything is heard about a trip.
func (t *Tx) tripOrNew(id, from string) (*Trip, error) {
	claim := engine.ClaimID(t.Agency.AgencyID, id, "the whole trip")
	tag, err := t.Exec(t.ctx, `INSERT INTO trips (agency_id, trip_id, claim_id, stage, record, created_at) VALUES ($1,$2,$3,$4,'{}',$5) ON CONFLICT DO NOTHING`,
		t.Agency.AgencyID, id, claim, WaitingForChart, t.Now)
	if err != nil {
		return nil, err
	}
	tr, err := t.trip(id)
	if err == nil && tag.RowsAffected() == 1 {
		err = tr.step(from, "trip.started", nil)
	}
	return tr, err
}

// step writes one line of the trip's history. It is saved with the change itself.
func (tr *Trip) step(who, what string, detail any) error {
	tr.steps++
	if detail == nil {
		detail = map[string]any{}
	}
	return tr.t.exec("INSERT INTO steps (agency_id, trip_id, seq, at, who, what, detail) VALUES ($1,$2,$3,$4,$5,$6,$7)",
		tr.t.Agency.AgencyID, tr.ID, tr.steps, tr.t.Now, who, what, mustJSON(detail))
}

// wake says when to look at the trip again. The earliest time wins.
func (tr *Trip) wake(at time.Time) {
	if tr.Wake == nil || at.Before(*tr.Wake) {
		tr.Wake = &at
	}
}

func (tr *Trip) save() error {
	var day any
	if tr.ServiceDate != "" {
		day = tr.ServiceDate
	}
	return tr.t.exec(`UPDATE trips SET stage=$3, outcome=$4, service_date=$5, person=$6, record=$7, steps=$8, wake_at=$9, saved_at=now(),
		closed_at = CASE WHEN $3='closed' THEN coalesce(closed_at, $10) END WHERE agency_id=$1 AND trip_id=$2`,
		tr.t.Agency.AgencyID, tr.ID, tr.Stage, tr.Outcome, day, tr.Person, mustJSON(tr.Rec), tr.steps, tr.Wake, tr.t.Now)
}

// covers lists every policy we know of, newest knowledge last.
func (r *Record) covers() []parts.Cover {
	var out []parts.Cover
	if r.Coverage != nil {
		out = append(out, r.Coverage.Covers...)
	}
	for _, c := range r.Added {
		if !slices.ContainsFunc(out, func(x parts.Cover) bool { return x.OfficeAllyID == c.OfficeAllyID }) {
			out = append(out, c)
		}
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func yes(b *bool) bool { return b != nil && *b }

// Facts is the claims trip and what else billing needs, worked out from a record.
type Facts struct {
	engine.Trip
	Phone     string
	Words     string
	Image     string
	Review    []string
	PaysAlone bool   // the crew wrote that the patient has no insurance
	Card      string // the insurance the chart names
	Inexact   string // why the main diagnosis cannot go on a claim yet
	NoRide    string
	MovedFor  string       // why the patient went from one hospital to another, as the crew was told
	Unknown   []string     // payers that are not on the agency's list
	Late      []parts.Late // changes made after the crew finished the chart
}

// facts joins chart, booking, papers and coverage, then lays a person's fixes over them.
func (tr *Trip) facts() (*Facts, error) {
	r, a := &tr.Rec, tr.t.Agency
	if r.Chart == nil {
		return nil, fmt.Errorf("trip %s has no finished chart", tr.ID)
	}
	c, err := parts.TranslateChart(a, tr.ID, r.Chart.Doc)
	if err != nil {
		return nil, err
	}
	f := &Facts{Trip: c.Trip, Phone: c.Phone, Words: c.Words, Image: c.Image, Review: c.Review, Inexact: c.Inexact, PaysAlone: c.Method == "self_pay" && c.PayerName == "", Card: c.PayerName, NoRide: c.NoRide, MovedFor: c.MovedFor, Late: append(c.Changes, r.Late...)}
	t := &f.Trip
	if b := r.Booking; b != nil {
		if t.Necessity.Reason == "" {
			t.Necessity.Reason = b.WhyAmbulance
		}
		if t.Mileage.Charted == nil && b.MilesLoaded != nil {
			t.Mileage.Charted = ptr(engine.Quantity(*b.MilesLoaded * 100)) // tenths into thousandths
		}
		if t.Patient.WeightLb == 0 && b.Weight != nil {
			t.Patient.WeightLb = *b.Weight
		}
		if b.Priority != "emergency" {
			t.Call.Repetitive = ptr(b.RepeatID != nil || yes(t.Call.Repetitive))
		}
	}
	for _, p := range r.Papers {
		on := engine.Date(p.Facts["signed_on"])
		switch p.Kind {
		case "pcs": // a person read this page and said who signed
			t.PCS = &engine.PCS{SignerName: p.Facts["signer_name"], SignerRole: p.Facts["signer_role"], SignerEmployer: "treating_facility", KnowsPatient: ptr(true),
				PhysicianUnavailable: ptr(true), SignedDate: on, ObtainedDate: engine.Date(p.Date), CertifiesNecessity: ptr(true)}
			if t.PCS.SignerRole == "attending_physician" {
				t.PCS.SignerEmployer = "attending_physician"
			}
		case "signature":
			t.Signature = &engine.Signature{Kind: "patient", SignerName: p.Facts["signer_name"], SignedDate: on, AuthorizesBilling: ptr(true), AssignsBenefits: ptr(a.FormAssigns), ReleasesInformation: ptr(a.FormReleases)}
			if rel := p.Facts["relationship"]; rel != "" {
				t.Signature.Kind, t.Signature.Relationship, t.Signature.WhyPatientCouldNot = "representative", rel, p.Facts["why"]
			}
		}
	}
	day := string(t.DateOfService)
	terms, err := tr.t.planTerms()
	if err != nil {
		return nil, err
	}
	for _, cv := range r.covers() {
		p := a.PayerByOA(cv.OfficeAllyID)
		if p == nil {
			f.Unknown = append(f.Unknown, cv.OfficeAllyID)
			continue
		}
		x := engine.Payer{Kind: p.Kind, Name: p.Name, OfficeAllyID: p.OfficeAllyID, MemberID: cv.MemberID, Active: ptr(true), FilingCode: p.FilingCode, GroupPlan: cv.GroupPlan,
			QMBOnly: cv.QMBOnly, TexasPlan: p.TexasPlan, TexasRegulated: cv.TexasPlan, CoversThisInjury: cv.CoversInjury,
			Eligibility: &engine.Eligibility{CheckedDate: engine.Date(r.Coverage.CheckedOn), MemberID: cv.MemberID, LastName: cv.LastName, FirstName: cv.FirstName, BirthDate: engine.Date(cv.BirthDate), Sex: cv.Sex}}
		if d := or(cv.AddedOn, r.AddedOn); d > day && texas(p) {
			x.AddedDate = engine.Date(d)
		}
		if s := cv.Insured; s != nil && s.LastName != "" {
			x.Subscriber = &s.Subscriber // the claims rules hold the payer's answer against the policy holder
			x.Eligibility.LastName, x.Eligibility.FirstName, x.Eligibility.BirthDate, x.Eligibility.Sex = s.LastName, s.FirstName, s.BirthDate, s.Sex
			if x.MemberID == "" {
				x.MemberID = s.MemberID
			}
		}
		if p.ContractID != "" {
			x.Contract = &engine.Contract{Source: "contract " + p.ContractID, FilingLimitDays: ptr(p.FilingDays), AuthForNonEmergency: p.AuthNonEmergency, PCSForNonEmergency: p.PCSNonEmergency, SharedRide: p.SharedRide}
		}
		for i := range terms {
			terms[i].onPayer(&x, t.DateOfService)
		}
		if cv.MedicareBasis != "" {
			t.Patient.MedicareBasis = cv.MedicareBasis
		}
		if cv.SNFPartA != nil {
			t.SNFStay = &engine.SNFStay{PartA: cv.SNFPartA}
		}
		if z := cv.Authorization; z != nil && z.Number != "" {
			kind := map[string]string{engine.Medicare: "medicare_rsnat", engine.TexasMedicaid: "texas_medicaid"}[p.Kind]
			if kind == "" {
				kind = "plan"
			}
			t.Authorizations = append(t.Authorizations, engine.Authorization{Kind: kind, Number: z.Number, Decision: z.Decision, ValidFrom: engine.Date(z.From), ValidTo: engine.Date(z.To), RequestedBy: z.RequestedBy})
		}
		t.Payers = append(t.Payers, x)
	}
	approvedInDispatch(t, r.Booking)

	if s := r.Separate; s != nil && len(s.Trips) > 0 {
		t.Answers = append(t.Answers, engine.Answer{Question: engine.SeparateTrips, TripIDs: s.Trips, Basis: s.Words, AnsweredBy: s.By, AnsweredOn: engine.Date(s.On)})
	}
	if len(r.Fixes) > 0 {
		var m, patch map[string]any
		if err := json.Unmarshal(mustJSON(t), &m); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(r.Fixes, &patch); err != nil {
			return nil, err
		}
		fixed := engine.Trip{}
		if err := json.Unmarshal(mustJSON(merge(m, patch)), &fixed); err != nil {
			return nil, fmt.Errorf("the correction does not fit the trip: %w", err)
		}
		f.Trip = fixed
		t = &f.Trip
		if patch["diagnoses"] != nil {
			f.Inexact = ""
			if len(t.Diagnoses) > 0 {
				f.Inexact = parts.Heading(t.Diagnoses[0])
			}
		}
	}
	tr.ServiceDate = day
	tr.Person = personKey(&t.Patient)
	return f, nil
}

// approvedInDispatch takes over the approval that dispatch keeps for a whole
// series of rides, when the coverage check shows none.
func approvedInDispatch(t *engine.Trip, b *parts.Booking) {
	if b == nil || str(b.AuthNumber) == "" || b.PayerName == nil {
		return
	}
	for _, x := range t.Payers {
		kind := map[string]string{engine.Medicare: "medicare_rsnat", engine.TexasMedicaid: "texas_medicaid"}[x.Kind]
		if kind == "" {
			kind = "plan"
		}
		if x.Name == *b.PayerName && !slices.ContainsFunc(t.Authorizations, func(z engine.Authorization) bool { return z.Kind == kind }) {
			t.Authorizations = append(t.Authorizations, engine.Authorization{Kind: kind, Number: *b.AuthNumber, Decision: "approved", ValidFrom: engine.Date(str(b.AuthFrom)), ValidTo: engine.Date(str(b.AuthTo))})
		}
	}
}

func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// merge lays patch over base. A null removes a value.
func merge(base, patch map[string]any) map[string]any {
	if base == nil {
		base = map[string]any{}
	}
	for k, v := range patch {
		if v == nil {
			delete(base, k)
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			was, _ := base[k].(map[string]any)
			base[k] = merge(was, sub)
			continue
		}
		base[k] = v
	}
	return base
}

func personKey(p *engine.Patient) string {
	n := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	if p.LastName == "" {
		return ""
	}
	return sum(n(p.LastName), n(p.FirstName), string(p.BirthDate))
}

// batch wraps one trip the way the claims part wants to see it.
func (t *Tx) batch(trips []engine.Trip, history []engine.PriorClaim) *engine.Batch {
	return &engine.Batch{AsOf: engine.Date(t.Today), TestData: true, WantEmergencyCodes: true, Agencies: []engine.Agency{t.Agency.Billing}, Trips: trips, History: history}
}

// history lists what we sent for the same people lately, for the duplicate and
// repeating trip rules.
func (t *Tx) history(people []string, except []string) ([]engine.PriorClaim, error) {
	rows, err := t.Query(t.ctx, `SELECT f.engine_id, f.trip_id, f.status, f.flow->'attempts'->-1->'claim' FROM trips t JOIN filings f USING (agency_id, trip_id)
		WHERE t.agency_id=$1 AND t.person = ANY($2) AND NOT t.trip_id = ANY($3) AND f.flow IS NOT NULL AND f.status NOT IN ('replaced','given_up')`, t.Agency.AgencyID, people, except)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []engine.PriorClaim{}
	for rows.Next() {
		var p engine.PriorClaim
		var raw []byte
		if err := rows.Scan(&p.ClaimID, &p.TripID, &p.Status, &raw); err != nil {
			return nil, err
		}
		var c engine.Claim
		if err := json.Unmarshal(raw, &c); err != nil || len(c.Lines) == 0 {
			continue
		}
		p.AgencyID, p.MemberID, p.NPI, p.DateOfService = t.Agency.AgencyID, c.Payer.MemberID, c.Agency.NPI, c.DateOfService
		p.HCPCS, p.TotalCents = c.Lines[0].HCPCS, c.TotalCents
		if len(c.Lines[0].Modifiers) > 0 {
			p.RouteModifier = c.Lines[0].Modifiers[0]
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ask keeps one question for a person open. It is one question however often it is raised.
type ask struct {
	Code, Subject, Why string
	Cents              int64
	Actions            []string
	Body               any
}

func (t *Tx) ask(trip string, q ask) error {
	if q.Body == nil {
		q.Body = map[string]any{}
	}
	if len(q.Actions) == 0 {
		q.Actions = []string{"done"}
	}
	return t.exec(`INSERT INTO asks (ask_id, agency_id, trip_id, code, subject, why, amount_cents, actions, body, opened_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (agency_id, trip_id, code, subject) WHERE closed_at IS NULL DO NOTHING`, newID("ask"), t.Agency.AgencyID, trip, q.Code, q.Subject, q.Why, q.Cents, q.Actions, mustJSON(q.Body), t.Now)
}

// answeredLately says whether a person answered this kind of question about a trip
// in the last few days, so that nobody is asked the same thing every morning.
func (t *Tx) answeredLately(trip, code string, days int) (yes bool, err error) {
	err = t.QueryRow(t.ctx, "SELECT EXISTS (SELECT 1 FROM asks WHERE agency_id=$1 AND trip_id=$2 AND code=$3 AND closed_by <> 'the program' AND closed_at > $4)", t.Agency.AgencyID, trip, code, t.Now.AddDate(0, 0, -days)).Scan(&yes)
	return
}

// closeAsk closes a question that has settled itself.
func (t *Tx) closeAsk(trip, code string) error {
	return t.exec("UPDATE asks SET closed_at=$4, closed_by='the program', action='settled itself' WHERE agency_id=$1 AND trip_id=$2 AND code=$3 AND closed_at IS NULL", t.Agency.AgencyID, trip, code, t.Now)
}

// asks makes the open questions of one group match what is still true. A
// question that settled itself is closed without troubling anyone.
func (tr *Trip) asks(group string, now []ask) error {
	t := tr.t
	keep := []string{}
	for _, q := range now {
		q.Subject = group + ":" + q.Subject
		keep = append(keep, q.Code+"|"+q.Subject)
		if err := t.ask(tr.ID, q); err != nil {
			return err
		}
	}
	return t.exec(`UPDATE asks SET closed_at=$4, closed_by='the program', action='settled itself' WHERE agency_id=$1 AND trip_id=$2 AND closed_at IS NULL
		AND subject LIKE $3 || ':%' AND NOT (code || '|' || subject) = ANY($5)`, t.Agency.AgencyID, tr.ID, group, t.Now, keep)
}
