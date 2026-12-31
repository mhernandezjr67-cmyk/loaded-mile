// Command feed runs the made-up year through the real billing software and
// writes the scorecard. The people in the billing office are played too: they
// are slow but never wrong, so money that is lost is lost by the software.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/claims/oa"
	"loadedmile/claims/paper"
	"loadedmile/claims/x12"
	"loadedmile/coding"
	"loadedmile/coverage/status"
	"loadedmile/demo/payments"
	"loadedmile/world"
)

// office is one agency's billing office for the year.
type office struct {
	w        *world.World
	h        *world.House
	a        *world.Agency
	id       string
	day      string
	tick     int
	dir      string
	agency   engine.Agency
	trips    []*file
	byID     map[string]*file
	byNo     map[string]*file // by claim number, and by the second payer's own
	stores   map[string]*month
	names    []string // of stores, in the order they were opened
	past     map[string][]engine.PriorClaim
	byHandNo map[string]bool
	later    []job
	done     map[string]bool

	pay       *payments.Input
	last      *payments.Output
	newFiles  []payments.PaymentFile
	decisions []payments.Decision
	money     map[string]int // claim number to its place in pay.Claims
	folder    map[string]int // trip number to its place in pay.Trips
	payments  int64

	touches  map[string]int            // what people had to do, counted
	touched  map[string]map[string]int // by trip
	why      map[string]int            // reasons no flaw explains
	example  map[string]string
	wrong    map[string][]string // mistakes, with the trips
	problems map[string]int      // what the reply reader complained about
	keep     func(kind, name, body string)
	spent    map[string]time.Duration

	exceptions   map[string]int
	calls        map[string]int   // what payers said on the phone
	paying       map[string]int64 // patient checks in the mail
	october      *planShot        // what the books said about private plans in the middle of the work
	statuses     map[string]int   // what payers answered to questions about claims
	asker        *status.Asker
	review       map[string]int // claims the payments part wanted looked at, by its reason
	seen         map[string]int // how many runs in a row it asked
	patientMoney map[string]int64
	billed       map[string]int64
}

type job struct {
	day string
	do  func()
}

// file is one trip's folder in the office.
type file struct {
	t         *world.Trip
	settled   map[string]bool
	asked     map[string]bool
	in        *engine.Trip // cached
	stage     int          // which payer is billed now
	before    []world.Answered
	prior     []world.Paid
	state     string // new, waiting, held, sent, closed, hand
	since     string
	claimID   string // the first payer's claim number
	why       string // the last hold
	sentOn    string
	firstSent string
	lastClaim *engine.Claim
	with      *file             // the trip whose claim carries this one
	day       []*file           // the other trips this one's claim carries
	twins     []string          // other trips of the same day a person has confirmed
	selfPaid  bool              // billed to the patient, before Texas Medicaid was known
	numbers   map[string]string // the claim number each later payer knows
}

// month is the claims software's state for one month of trips.
type month struct {
	run   *flow.Runner
	inbox map[string]string
	sent  map[string][]string // file name to trips, only for lost files
	fresh bool
	quiet map[string]bool
}

func (m *month) List() ([]oa.Remote, error) {
	out := []oa.Remote{}
	for n, b := range m.inbox {
		out = append(out, oa.Remote{Name: n, Size: int64(len(b))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
func (m *month) Get(r oa.Remote) ([]byte, error) { return []byte(m.inbox[r.Name]), nil }

type mailbox struct {
	*month
	o *office
}

func (b mailbox) Put(name string, body []byte) error {
	b.o.keep("837", name, string(body))
	b.o.h.Send(name, string(body))
	return nil
}

func (o *office) touch(t string, what string) {
	o.touches[what]++
	if o.touched[t] == nil {
		o.touched[t] = map[string]int{}
	}
	o.touched[t][what]++
}

func (o *office) mistake(kind, trip string) { o.wrong[kind] = append(o.wrong[kind], trip) }

func (o *office) after(days int, f func()) {
	o.later = append(o.later, job{world.AddDays(o.day, days), f})
}

// once is true the first time it is asked about something.
func (o *office) once(parts ...string) bool {
	k := strings.Join(parts, "|")
	if o.done[k] {
		return false
	}
	o.done[k] = true
	return true
}

func strict(v, into any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	return d.Decode(into)
}

func newOffice(w *world.World, agency, dir string, keep func(kind, name, body string)) (*office, error) {
	o := &office{w: w, id: agency, a: w.Agency(agency), h: w.Open(agency, fmt.Sprintf("%d-01-01", w.Year)), day: fmt.Sprintf("%d-01-01", w.Year), dir: dir, byID: map[string]*file{}, byNo: map[string]*file{}, stores: map[string]*month{},
		past: map[string][]engine.PriorClaim{}, byHandNo: map[string]bool{}, done: map[string]bool{}, touches: map[string]int{}, touched: map[string]map[string]int{}, why: map[string]int{}, example: map[string]string{}, wrong: map[string][]string{}, problems: map[string]int{}, money: map[string]int{}, folder: map[string]int{}, keep: keep, spent: map[string]time.Duration{}, exceptions: map[string]int{}, calls: map[string]int{}, statuses: map[string]int{}, paying: map[string]int64{}, review: map[string]int{}, seen: map[string]int{}, patientMoney: map[string]int64{}, billed: map[string]int64{}}
	o.h.Checks = true
	if err := strict(w.GivenAgency(o.a), &o.agency); err != nil {
		return nil, fmt.Errorf("the claims software does not read this agency: %w", err)
	}
	for _, t := range w.Of(agency) {
		f := &file{t: t, settled: map[string]bool{}, asked: map[string]bool{}, state: "new", since: t.ChartDone}
		if t.PCS != nil && t.PCS.Signed > f.since {
			f.since = t.PCS.Signed // the doctor signs a day later
		}
		o.trips = append(o.trips, f)
		o.byID[t.TripID] = f
	}
	o.openPayments()
	for _, f := range o.trips {
		if a := f.t.Added; a != "" { // the hospital or the patient tells, some time after the state did
			o.later = append(o.later, job{world.AddDays(a, world.Roll(w.Seed, "told of late medicaid", f.t.TripID).Between(3, 60)), func() { o.lateMedicaid(f) }})
		}
	}
	if err := o.openStatus(); err != nil {
		return nil, err
	}
	return o, nil
}

// given is today's record of a trip in the claims software's own shape.
func (o *office) given(f *file) (*engine.Trip, error) {
	if f.in == nil {
		var t engine.Trip
		if err := strict(o.w.Given(f.t, func(k string) bool { return f.settled[k] }, f.before), &t); err != nil {
			return nil, fmt.Errorf("trip %s: %w", f.t.TripID, err)
		}
		if f.t.Kind == world.Transfer { // the sending hospital's order says what it could not do
			t.ServiceLacked = strings.TrimPrefix(f.t.Problem.Words(), "a move for ")
		}
		for i := range t.Payers { // read once in each plan's contract: no ride, no payment
			if t.Payers[i].TexasPlan != nil {
				t.Payers[i].Contract = &engine.Contract{Source: "Sample provider manual"}
			}
			if c := t.Payers[i].Contract; c != nil {
				c.PaysNoTransport = ptr(false)
				c.SharedRide = "gm"
			}
		}
		if f.t.NearerMiles > 0 && (f.settled["nearer_hospital"] || f.asked["road miles"]) {
			t.NearestFacility = &engine.NearerPlace{Name: "The nearer hospital", LoadedMiles: engine.Quantity(f.t.NearerMiles * 100), Basis: "both hospitals' road miles", AnsweredBy: clerk, AnsweredOn: engine.Date(o.day)}
		}
		for i, d := range t.Diagnoses { // the crew's short code becomes the full one
			side, written := f.t.Side()
			if !written {
				side = ""
			}
			if full, _, _ := coding.Exact(d, f.t.Date, coding.Details{Side: side}); full != "" {
				t.Diagnoses[i] = full
			}
		}
		if full, _, _ := coding.Exact(f.t.Problem.Symptom(), f.t.Date, coding.Details{}); full != "" { // charted beside the diagnosis
			t.Symptoms = []string{full}
		}
		if f.asked["emergency code"] { // read in the chart
			t.EmergencyCode = f.t.EmergencyCode()
		}
		if f.asked["signer"] {
			t.Answers = append(t.Answers, engine.Answer{Question: "signer_is_not_crew", Basis: "the hospital's staff list", AnsweredBy: clerk, AnsweredOn: engine.Date(o.day)})
		}
		if len(f.twins) > 0 {
			t.Answers = append(t.Answers, engine.Answer{Question: "separate_trips", TripIDs: f.twins, Basis: "a run report for each, with its own times", AnsweredBy: clerk, AnsweredOn: engine.Date(o.day)})
		}
		f.in = &t
	}
	return f.in, nil
}

const clerk = "Sample Clerk"

func ptr[T any](v T) *T { return &v }

func (o *office) settle(f *file, kind string) {
	f.settled[kind], f.in = true, nil
}

// drawer names the state file a trip's claims live in. The claims software
// rewrites the whole file for every reply, so each holds only ten days of trips.
func drawer(date string) string {
	return date[:7] + string("abc"[min(2, (int(date[8]-'0')*10+int(date[9]-'0')-1)/10)])
}

func (o *office) store(f *file) (*month, error) {
	name := drawer(f.t.Date)
	if m := o.stores[name]; m != nil {
		return m, nil
	}
	st, err := flow.OpenStore(filepath.Join(o.dir, "claims-"+o.id, name+".json"))
	if err != nil {
		return nil, err
	}
	st.NextControl = 1 + 1000*len(o.names) // every month's files keep numbers of their own
	m := &month{inbox: map[string]string{}, quiet: map[string]bool{}}
	m.run = &flow.Runner{Store: st, Box: mailbox{m, o}, Sender: x12.Sender{ID: "SAMPLE" + o.id, Name: "Sample Billing Office", ContactName: "Sample Clerk", ContactPhone: "5125550101"}, Test: true,
		Now: func() time.Time { t, _ := time.Parse("2006-01-02", o.day); return t.Add(9 * time.Hour) }}
	o.stores[name] = m
	o.names = append(o.names, name)
	return m, nil
}

func (o *office) close() {
	for _, m := range o.stores {
		m.run.Store.Close()
	}
	os.RemoveAll(filepath.Join(o.dir, "claims-"+o.id))
}

func (o *office) timed(what string, f func() error) error {
	at := time.Now()
	err := f()
	o.spent[what] += time.Since(at)
	return err
}

// year runs from January to the last day, one step at a time.
func (o *office) year(last string, every, payEvery int) error {
	for o.day < last {
		o.tick++
		o.day = min(world.AddDays(o.day, every), last)
		if err := o.timed("world", func() error { o.h.Until(o.day); return nil }); err != nil {
			return err
		}
		o.jobs()
		if err := o.timed("claims", o.replies); err != nil {
			return err
		}
		if err := o.timed("claims", o.bill); err != nil {
			return err
		}
		if o.tick%payEvery == 0 || o.day == last {
			if err := o.timed("payments", o.post); err != nil {
				return err
			}
		}
	}
	for _, f := range o.trips {
		if f.t.Added != "" && o.patientMoney[f.t.TripID] > 0 {
			o.mistake("kept_the_money_of_a_patient_on_medicaid", f.t.TripID)
		}
	}
	return nil
}

func (o *office) jobs() {
	list := o.later
	o.later = nil
	for _, j := range list {
		if j.day <= o.day {
			j.do()
		} else {
			o.later = append(o.later, j)
		}
	}
}

func member(id string) string { return strings.ToUpper(strings.ReplaceAll(id, "-", "")) }

// bill sends every trip that is ready and asks people about the rest.
func (o *office) bill() error {
	groups := map[string][]*file{}
	order := []string{}
	for _, f := range o.trips {
		if (f.state == "new" || f.state == "waiting") && f.since <= o.day {
			if len(covers(f)) == 0 {
				if f.state == "new" {
					o.selfPay(f)
				}
				continue
			}
			k := drawer(f.t.Date)
			if groups[k] == nil {
				order = append(order, k)
			}
			groups[k] = append(groups[k], f)
		}
	}
	split := []string{} // claims to a first payer may hold a whole Texas Medicaid day; what follows a first payer may not
	for _, k := range order {
		first, next := []*file{}, []*file{}
		for _, f := range groups[k] {
			if f.stage == 0 {
				first = append(first, f)
			} else {
				next = append(next, f)
			}
		}
		groups[k], groups[k+" next"] = first, next
		split = append(split, k, k+" next")
	}
	for _, k := range split {
		if len(groups[k]) == 0 {
			continue
		}
		m, err := o.store(groups[k][0])
		if err != nil {
			return err
		}
		b := engine.Batch{AsOf: engine.Date(o.day), TestData: true, WantEmergencyCodes: true, Agencies: []engine.Agency{o.agency}, JoinTexasDays: groups[k][0].stage == 0}
		inBatch, asked := map[string]bool{}, map[string]bool{}
		for _, f := range groups[k] {
			t, err := o.given(f)
			if err != nil {
				return err
			}
			b.Trips = append(b.Trips, *t)
			inBatch[f.t.TripID] = true
		}
		for _, t := range b.Trips { // what this patient was already billed for in other months
			for _, p := range t.Payers {
				if key := member(p.MemberID); !asked[key] {
					asked[key] = true
					for _, h := range o.past[key] {
						if drawer(string(h.DateOfService)) != strings.TrimSuffix(k, " next") || o.byHandNo[h.ClaimID] {
							b.History = append(b.History, h)
						}
					}
				}
			}
		}
		res, err := m.run.Send(&b)
		if err != nil {
			return err
		}
		sent := map[string]bool{}
		for _, x := range res.Files {
			for _, c := range x.Claims {
				sent[c.ClaimID] = true
			}
		}
		for i := range res.Report.Results {
			r := &res.Report.Results[i]
			f := o.byID[r.TripID]
			switch r.Status {
			case engine.Ready:
				rec := m.run.Store.Claims[r.ClaimID]
				if rec == nil || rec.Status == flow.NeedsPerson {
					o.structural(f, r.ClaimID, "the claim file could not be written")
					continue
				}
				if r.BilledWith != "" { // on the claim of another trip of that day
					o.joined(f, o.byID[r.BilledWith], r.ClaimID)
					continue
				}
				o.sent(f, r)
			case engine.NotBillable:
				f.state, f.why = "closed", "not billable"
				if f.t.Key.Payable {
					o.mistake("payable_trip_called_not_billable", r.TripID)
				}
			default:
				o.held(f, r)
			}
		}
	}
	return nil
}

// joined notes that a trip went out on the claim of another trip of its day.
func (o *office) joined(f, first *file, claimID string) {
	f.state, f.sentOn, f.claimID, f.with = "sent", o.day, claimID, first
	first.day = append(first.day, f)
	if f.firstSent == "" {
		f.firstSent = o.day
	}
	if _, ok := o.folder[f.t.TripID]; !ok {
		o.folder[f.t.TripID] = len(o.pay.Trips)
		o.pay.Trips = append(o.pay.Trips, o.moneyTrip(f))
	}
	if !f.t.Key.Payable {
		o.mistake("billed_a_trip_nobody_owes_for", f.t.TripID)
	}
}

// addRide puts a trip found late on the claim of its day (add-trips). It waits
// for the payer's own number, which comes with the payment file.
func (o *office) addRide(f, first *file, weeks int) {
	number := ""
	if o.last != nil {
		for _, p := range o.last.State.Postings {
			if p.ClaimID == first.claimID && p.PayerID == "TXMEDICAID" {
				number = p.PayerClaimNo
			}
		}
	}
	giveUp := func(why string) {
		f.state = "waiting"
		o.structural(f, "", "a ride found late cannot join the claim of its day: "+plainReason(why))
	}
	if number == "" {
		if weeks > 12 {
			giveUp("Texas Medicaid never decided the first claim")
			return
		}
		f.state = "for the claim of its day"
		o.after(7, func() { o.addRide(f, first, weeks+1) })
		return
	}
	m, err := o.store(first)
	if err != nil {
		giveUp(err.Error())
		return
	}
	b := &engine.Batch{AsOf: engine.Date(o.day), TestData: true, WantEmergencyCodes: true, Agencies: []engine.Agency{o.agency}, JoinTexasDays: true}
	for _, g := range append([]*file{first, f}, first.day...) {
		t, err := o.given(g)
		if err != nil {
			giveUp(err.Error())
			return
		}
		b.Trips = append(b.Trips, *t)
	}
	o.touch(f.t.TripID, "added_a_late_ride_to_a_claim")
	res, err := m.run.AddTrips(b, first.claimID, number, "", "Sample Approver")
	if err != nil {
		giveUp(err.Error())
		return
	}
	if len(res.Sent) == 0 {
		giveUp("it was not sent")
		return
	}
	o.joined(f, first, first.claimID)
	rec := m.run.Store.Claims[first.claimID]
	o.addMoney(first, moneyLines(rec.Attempts[len(rec.Attempts)-1].Claim))
}

func (o *office) sent(f *file, r *engine.Result) {
	c := r.Claim
	f.state, f.sentOn, f.lastClaim = "sent", o.day, c
	if f.firstSent == "" {
		f.firstSent = o.day
	}
	o.byNo[c.ClaimID] = f
	key := member(c.Payer.MemberID)
	o.past[key] = append(o.past[key], engine.PriorClaim{ClaimID: c.ClaimID, AgencyID: c.AgencyID, TripID: c.TripID, MemberID: c.Payer.MemberID, NPI: c.Agency.NPI, DateOfService: c.DateOfService, HCPCS: c.Lines[0].HCPCS, RouteModifier: c.Lines[0].Route(), TotalCents: c.TotalCents, Status: "accepted"})
	if f.stage == 0 && f.selfPaid { // the patient was billed first; the books keep that account
		o.check(f, c)
		o.rebook(f, c.ClaimID, moneyLines(c))
	} else if f.stage == 0 {
		f.claimID = c.ClaimID
		o.check(f, c)
		o.addMoney(f, moneyLines(c))
	} else {
		o.sentNext(f)
	}
}

// check holds a claim against the answer key.
func (o *office) check(f *file, c *engine.Claim) {
	k := f.t.Key
	if !k.Payable {
		o.mistake("billed_a_trip_nobody_owes_for", k.TripID)
		return
	}
	if c.Lines[0].HCPCS != k.Lines[0].Code {
		o.mistake("wrong_level_billed", k.TripID)
	}
	if !slices.Equal(c.Lines[0].Modifiers, k.Lines[0].Mods) {
		o.mistake("wrong_modifiers", k.TripID)
	}
	if len(c.Trips) == 0 && len(c.Lines) != len(k.Lines) || len(k.Lines) > 1 && len(c.Lines) > 1 && int64(c.Lines[1].Units)/100 != k.Lines[1].Tenths {
		o.mistake("wrong_miles", k.TripID)
	}
	if c.Payer.OfficeAllyID != o.w.Payer(k.FirstPayer).ClearingID && !f.t.Has("old_coverage") {
		o.mistake("wrong_payer_first", k.TripID)
	}
}

// answers lists the holds each flaw can cause.
var answers = map[string][]string{
	"no_signature": {"signature", "claim_data"}, "no_pcs": {"pcs"}, "wrong_pcs_signer": {"pcs"}, "pcs_lapsed": {"pcs"}, "no_authorization": {"authorization"},
	"old_coverage": {"authorization"}, "two_details_wrong": {"patient_identity"}, "coverage_unknown": {"payer_order"}, "job_unknown": {"payer_order"}, "miles_disagree": {"mileage"}, "no_miles": {"mileage", "claim_data"},
	"no_reason": {"medical_necessity", "claim_data"}, "not_needed": {"medical_necessity"}, "no_pickup_zip": {"claim_data"}, "dispatch_unknown": {"level_of_service"}, "crew_level_missing": {"level_of_service", "record"},
	"stay_unknown": {"origin_destination"}, "facility_owes": {"origin_destination"}, "nearer_hospital": {"origin_destination"}, "entered_twice": {"duplicate"},
}

// held asks a person about each thing that stopped a trip.
func (o *office) held(f *file, r *engine.Result) {
	t := f.t
	if f.state == "closed" { // a person just closed it while looking at its twin
		return
	}
	f.state, f.since = "waiting", o.day
	if r.ClaimID != "" && f.stage == 0 && !f.selfPaid {
		f.claimID = r.ClaimID
	}
	if r.PaperOnly { // nothing is wrong with it; this payer takes it only in the mail
		f.state = "in the mail"
		o.after(1, func() { o.mailIt(f, r.ClaimID) })
		return
	}
	explained, waiting := false, false
	rules := map[string]string{}
	for _, h := range r.Holds {
		if rules[h.Rule] == "" {
			rules[h.Rule] = h.Reason
		}
	}
	f.why = r.Holds[0].Rule + ": " + r.Holds[0].Reason
	for _, x := range t.Flaws {
		if x.Kind == "no_authorization" && o.flaw(f, "old_coverage") != nil && !f.settled["old_coverage"] {
			continue // the plan on the card says first that it does not cover the patient
		}
		if f.settled[x.Kind] || !slices.ContainsFunc(answers[x.Kind], func(rule string) bool { return rules[rule] != "" }) {
			continue
		}
		explained = true
		if f.asked[x.Kind] {
			waiting = true
			continue
		}
		f.asked[x.Kind] = true
		o.touch(t.TripID, "asked_about_"+x.Kind)
		kind := x.Kind
		switch {
		case kind == "nearer_hospital":
			waiting = true // someone looks up the road miles to the nearer one
			o.after(1, func() { o.settle(f, kind) })
		case x.Fix >= 0:
			waiting = true
			o.after(max(x.Fix, 1), func() { o.settle(f, kind) })
		case kind == "no_pcs" && x.Note == "asked":
			waiting = true // proof of asking is enough after 21 days
		case kind == "entered_twice":
			o.shut(f, "entered twice")
			return
		default:
			waiting = true
			o.after(30, func() {
				if f.state == "waiting" {
					o.shut(f, kind+" could not be put right")
				}
			})
		}
	}
	if explained || waiting {
		return
	}
	if strings.Contains(rules["duplicate"], "so this trip waits") { // for another trip of that day
		return
	}
	// A copy of this ride in the same batch holds the good one too, until a person removes it.
	if rules["duplicate"] != "" {
		for _, g := range o.near(t) {
			if g.t.CopyOf == t && (g.state == "waiting" || g.state == "new") {
				o.touch(t.TripID, "asked_about_entered_twice")
				o.shut(g, "entered twice")
				g.asked["entered_twice"] = true
				return
			}
			if t.CopyOf == g.t {
				o.touch(t.TripID, "asked_about_entered_twice")
				o.shut(f, "entered twice")
				return
			}
		}
	}
	// A ride of a day whose claim is already out joins it once Texas Medicaid has decided that claim.
	if strings.Contains(rules["duplicate"], "add-trips") && f.stage == 0 {
		for _, g := range o.near(t) {
			if g.with != nil {
				g = g.with
			}
			if g.claimID != "" && strings.Contains(rules["duplicate"], g.claimID) && o.once("late ride", t.TripID) {
				o.addRide(f, g, 0)
			}
		}
		if f.state == "sent" || o.done["late ride|"+t.TripID] {
			return
		}
	}
	if t.NearerMiles > 0 && !f.asked["road miles"] && strings.Contains(rules["origin_destination"], "nearer facility") {
		o.touch(t.TripID, "asked_about_nearer_hospital")
		o.after(1, func() { f.asked["road miles"], f.in = true, nil })
		return
	}
	if strings.Contains(rules["claim_data"], "emergency condition codes") && !f.asked["emergency code"] {
		o.touch(t.TripID, "asked_for_an_emergency_code")
		o.after(1, func() { f.asked["emergency code"], f.in = true, nil })
		return
	}
	if strings.Contains(rules["pcs"], "same name") && !f.asked["signer"] {
		o.touch(t.TripID, "asked_about_the_signer")
		o.after(1, func() { f.asked["signer"], f.in = true, nil })
		return
	}
	// Two real trips that look alike: someone reads both run reports.
	if why := rules["duplicate"]; why != "" && len(f.twins) == 0 && !strings.Contains(why, "on one claim") {
		list := []string{}
		for _, g := range o.near(t) {
			if g.t.CopyOf == nil {
				list = append(list, g.t.TripID)
			}
		}
		if len(list) > 0 {
			o.touch(t.TripID, "asked_about_two_trips_on_one_day")
			o.after(1, func() { f.twins, f.in = list, nil })
			return
		}
	}
	if rules["pcs"] != "" && strings.Contains(rules["pcs"], "Keep asking until") {
		return
	}
	for _, h := range r.Holds {
		o.structural(f, r.ClaimID, h.Rule+": "+plainReason(h.Reason))
		return
	}
}

func (o *office) near(t *world.Trip) (out []*file) {
	i := sort.Search(len(o.trips), func(i int) bool { return o.trips[i].t.Date >= t.Date })
	for ; i < len(o.trips) && o.trips[i].t.Date == t.Date; i++ {
		if o.trips[i].t.Patient == t.Patient && o.trips[i].t != t {
			out = append(out, o.trips[i])
		}
	}
	return
}

func (o *office) shut(f *file, why string) { f.state, f.why = "closed", why }

// plainReason takes names and numbers out, so equal reasons count together.
func plainReason(s string) string {
	var b strings.Builder
	digit := false
	for _, w := range strings.Fields(s) {
		if strings.ContainsAny(w, "0123456789") || len(w) == 14 && strings.HasPrefix(w, "LM") && w == strings.ToUpper(w) { // a claim number can be all letters
			if !digit {
				b.WriteString("# ")
			}
			digit = true
			continue
		}
		digit = false
		b.WriteString(w + " ")
	}
	return strings.TrimSpace(b.String())
}

// structural is a trip the claims software can never send, whatever people
// find out. A person who knows the truth files it by hand, or closes it.
func (o *office) structural(f *file, claimID, why string) {
	o.why[why]++
	if o.example[why] == "" {
		o.example[why] = f.t.TripID
	}
	if !f.t.Key.Payable {
		o.touch(f.t.TripID, "decided_by_hand")
		o.shut(f, "closed by a person")
		return
	}
	o.touch(f.t.TripID, "claim_filed_by_hand")
	f.state = "hand"
	o.after(3, func() { o.byHand(f, claimID) })
}

func (o *office) byHand(f *file, claimID string) {
	if claimID == "" {
		claimID = "HAND" + strings.ReplaceAll(f.t.TripID[3:], "-", "")
	}
	c := o.h.Truth(f.t, f.stage, claimID, f.prior)
	if f.t.Has("old_coverage") { // whoever files it by hand has the right card, and the books are told
		f.settled["old_coverage"] = true
		if k := o.claim(claimID); k != nil && f.stage == 0 {
			k.Coverages = o.coverages(f)
		}
	}
	o.filed(f, c, o.h.ByHand(c))
}

// filed notes a claim that reached a payer without the claims software sending it.
func (o *office) filed(f *file, c *world.Filed, receipt string) {
	claimID := c.ClaimID
	o.byHandNo[claimID] = true
	key := member(c.Member) // so the claims software knows this ride is already billed
	o.past[key] = append(o.past[key], engine.PriorClaim{ClaimID: claimID, AgencyID: o.id, TripID: f.t.TripID, MemberID: c.Member, NPI: c.NPI, DateOfService: engine.Date(c.Day), HCPCS: c.Lines[0].Code, RouteModifier: c.Lines[0].Mods[0], TotalCents: c.Total, Status: "accepted"})
	f.state, f.sentOn = "sent", o.day
	if f.firstSent == "" {
		f.firstSent = o.day
	}
	o.byNo[claimID] = f
	if f.stage == 0 && f.selfPaid {
		o.rebook(f, claimID, c.Lines)
	} else if f.stage == 0 {
		f.claimID = claimID
		o.addMoney(f, c.Lines)
	} else {
		o.sentNext(f)
		f.numbers[f.t.Covers[f.stage].Payer.PayerID] = claimID
	}
	if receipt != "" {
		o.addPaper(f, payments.Document{Kind: "filing_acceptance", Date: o.day, PayerID: f.t.Covers[f.stage].Payer.PayerID, Reference: receipt})
	}
}

// mailIt prints a claim that a payer takes only on paper, staples the first
// payer's notice to it and puts it in the mail. The payer reads what is printed.
func (o *office) mailIt(f *file, claimID string) {
	giveUp := func(why string) { o.structural(f, claimID, "paper claim: "+plainReason(why)) }
	m, err := o.store(f)
	if err != nil {
		giveUp(err.Error())
		return
	}
	t, err := o.given(f)
	if err != nil {
		giveUp(err.Error())
		return
	}
	b := &engine.Batch{AsOf: engine.Date(o.day), TestData: true, WantEmergencyCodes: true, Agencies: []engine.Agency{o.agency}, Trips: []engine.Trip{*t}}
	list, no := m.run.Paper(b, []string{claimID}, false)
	if len(no) > 0 {
		giveUp(no[0].Reason)
		return
	}
	form := paper.Fill(list[0], &paper.Office{Payers: addresses(o.w), Agencies: map[string]paper.Signer{o.id: signer(o.a)}}, b.AsOf)
	if len(form.Errors) > 0 {
		giveUp(form.Errors[0])
		return
	}
	c, err := o.h.ReadForm(boxesOf(form), f.prior)
	if err != nil {
		o.mistake("paper_claim_a_payer_cannot_read: "+err.Error(), f.t.TripID)
		giveUp("the form cannot be read")
		return
	}
	if err := m.run.Mailed(list[0], "Sample Approver", false); err != nil {
		giveUp(err.Error())
		return
	}
	o.touch(f.t.TripID, "mailed_a_paper_claim")
	f.lastClaim = list[0]
	f.state = "in the mail"
	o.after(4, func() { o.filed(f, c, o.h.Mail(c)) })
}

// shortName fits an agency's name into the 29 letters of box 33.
func shortName(s string) string {
	for len(s) > 29 {
		s = s[:strings.LastIndex(s, " ")]
	}
	return s
}

func signer(a *world.Agency) paper.Signer {
	return paper.Signer{Phone: "555-555-0100", SignatureOnFile: true, NameOnForm: shortName(a.Name)}
}

func boxesOf(form *paper.Form) (pages [][]world.FormBox) {
	for _, p := range form.Pages {
		var boxes []world.FormBox
		for _, x := range p.Boxes {
			boxes = append(boxes, world.FormBox{Box: x.Box, Value: x.Value})
		}
		pages = append(pages, boxes)
	}
	return
}

func addresses(w *world.World) map[string]paper.Address {
	out := map[string]paper.Address{}
	for _, p := range w.Payers {
		out[p.ClearingID] = paper.Address{Name: p.Name, Street: "100 Sample Way", City: "Austin", State: "TX", Zip: "78701"}
	}
	return out
}

// replies hands the software everything that came back, then deals with the
// claims it stops on.
func (o *office) replies() error {
	for _, x := range o.h.Files() {
		o.keep(map[bool]string{true: "835", false: "replies"}[x.For == ""], x.Name, x.Body)
		if x.For == "" {
			o.newFiles = append(o.newFiles, payments.PaymentFile{FileName: x.Name, Content: x.Body})
			continue
		}
		for _, n := range o.names {
			if o.stores[n].run.Store.Files[x.For] != nil {
				o.stores[n].inbox[x.Name], o.stores[n].fresh = x.Body, true
			}
		}
	}
	for _, n := range o.names {
		m := o.stores[n]
		if !m.fresh {
			continue
		}
		m.fresh = false
		b, err := o.today(m)
		if err != nil {
			return err
		}
		res, err := m.run.Poll(b)
		if err != nil {
			return err
		}
		for k := range m.inbox { // read files are not needed again
			delete(m.inbox, k)
		}
		for _, p := range res.Problems {
			o.problems[plainReason(p)]++
		}
		for _, id := range sortedKeys(m.run.Store.Claims) {
			rec := m.run.Store.Claims[id]
			f := o.byID[rec.TripID]
			if n := len(rec.Attempts); n > 0 && rec.Attempts[n-1].Claim != nil && rec.Status != flow.NeedsPerson && n > 1 && o.once("resent", id, fmt.Sprint(n)) {
				if f.stage == 0 {
					o.addMoney(f, moneyLines(rec.Attempts[n-1].Claim))
				}
			}
			if rec.Status == flow.PayerTook && o.once("took", id) {
				o.accepted(f, id, rec)
			}
			if rec.Status == flow.NeedsPerson && o.once("stopped", id, fmt.Sprint(len(rec.Attempts))) {
				o.stopped(f, m, id, rec)
			}
		}
	}
	return o.silence()
}

// today is the batch of current records a poll may need: the trips whose
// claims are out in this store.
func (o *office) today(m *month) (*engine.Batch, error) {
	b := &engine.Batch{AsOf: engine.Date(o.day), TestData: true, WantEmergencyCodes: true, Agencies: []engine.Agency{o.agency}, JoinTexasDays: true}
	for _, id := range sortedKeys(m.run.Store.Claims) {
		rec := m.run.Store.Claims[id]
		if rec.Status == flow.PayerTook {
			continue
		}
		for _, trip := range append([]string{rec.TripID}, rec.TripIDs...) {
			if trip == rec.TripID && len(b.Trips) > 0 && b.Trips[len(b.Trips)-1].TripID == trip {
				continue
			}
			t, err := o.given(o.byID[trip])
			if err != nil {
				return nil, err
			}
			b.Trips = append(b.Trips, *t)
		}
	}
	return b, nil
}

// stopped is a refused claim the software gives to a person, who looks into it,
// corrects the record and lets it go.
func (o *office) stopped(f *file, m *month, id string, rec *flow.Record) {
	reason := rec.Reason
	o.touch(f.t.TripID, "refused_claim_looked_into")
	days := 2
	for _, k := range []string{"unchecked_typo", "old_coverage", "member_id_typo", "name_typo"} {
		if x := o.flaw(f, k); x != nil && !f.settled[k] {
			days = max(days, x.Fix)
			k := k
			o.after(max(days-1, 1), func() { o.settle(f, k) })
		}
	}
	o.after(days+1, func() {
		if m.run.Store.Claims[id].Status != flow.NeedsPerson {
			return
		}
		b, err := o.today(m)
		if err == nil {
			_, err = m.run.Release(b, id, false)
		}
		if err != nil { // the software will not let it go, so it is typed on the payer's page
			k := "refused claim cannot be released: " + plainReason(err.Error())
			o.why[k]++
			if o.example[k] == "" {
				o.example[k] = f.t.TripID + ", " + plainReason(reason)
			}
			if f.t.Key.Payable {
				o.touch(f.t.TripID, "claim_filed_by_hand")
				o.byHand(f, id)
			}
		}
	})
}

func (o *office) flaw(f *file, kind string) *world.Flaw {
	for _, x := range f.t.Flaws {
		if x.Kind == kind {
			return x
		}
	}
	return nil
}

// silence looks for claim files nobody ever answered. A person asks the
// clearinghouse, which says the file never came.
func (o *office) silence() error {
	for _, n := range o.names {
		m := o.stores[n]
		byFile := map[string][]string{}
		for _, id := range sortedKeys(m.run.Store.Claims) {
			rec := m.run.Store.Claims[id]
			a := rec.Attempts[len(rec.Attempts)-1]
			if rec.Status == flow.Sent && !m.quiet[a.FileName] && len(a.SentAt) >= 10 && world.DaysBetween(a.SentAt[:10], o.day) >= 7 {
				byFile[a.FileName] = append(byFile[a.FileName], id)
			}
		}
		for _, name := range sortedKeys(byFile) {
			m.quiet[name] = true
			o.touches["asked_the_clearinghouse_about_a_silent_file"]++
			if !slices.Contains(o.h.Lost, name) {
				continue
			}
			for _, id := range byFile[name] {
				rec := m.run.Store.Claims[id]
				b, err := o.today(m)
				if err != nil {
					return err
				}
				if _, err := m.run.Release(b, id, true); err != nil {
					k := "a claim from a file that never arrived cannot be sent again: " + plainReason(err.Error())
					o.why[k]++
					if o.example[k] == "" {
						o.example[k] = rec.TripID + " in " + name
					}
					f := o.byID[rec.TripID]
					if f.t.Key.Payable {
						o.touch(rec.TripID, "claim_filed_by_hand")
						id := id
						o.after(1, func() { o.byHand(f, id) })
					}
				}
			}
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// covers is the insurance the office knows of today.
func covers(f *file) []world.Cover {
	if f.settled["late_medicaid"] {
		return f.t.Covers
	}
	return f.t.Shown()
}

// lateMedicaid is the day somebody tells the office that the state has taken the
// patient on, from before the trip. From here on the patient owes nothing.
func (o *office) lateMedicaid(f *file) {
	f.settled["late_medicaid"], f.in = true, nil
	if !f.t.Key.Payable {
		return
	}
	o.touch(f.t.TripID, "heard_of_medicaid_added_later")
	o.protect(f)
	if f.state == "sent" { // the patient has the bill
		f.selfPaid, f.state, f.since = true, "waiting", o.day
	}
}

// protect tells the books that the patient may not be billed any more.
func (o *office) protect(f *file) {
	for i := range o.pay.Patients {
		if p := &o.pay.Patients[i]; p.PatientID == f.t.Patient.PatientID && o.once("late medicaid", p.PatientID) {
			p.Protections = append(p.Protections, payments.Protection{Kind: "medicaid", From: f.t.Patient.Late.From})
		}
	}
}

// rebook turns the account of a patient who was billed into one of Texas Medicaid.
func (o *office) rebook(f *file, number string, lines []world.Line) {
	id := f.t.Covers[0].Payer.PayerID
	if f.numbers == nil {
		f.numbers = map[string]string{}
	}
	f.numbers[id] = number
	o.addMoney(f, lines)
	if k := o.claim(f.claimID); k != nil {
		k.Coverages = o.coverages(f)
		k.Coverages[0].ClaimNumbers = append(k.Coverages[0].ClaimNumbers, number)
	}
}
