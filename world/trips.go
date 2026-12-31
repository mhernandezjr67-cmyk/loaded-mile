package world

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// care the crews can give. als marks what the agencies reserve for ALS staff,
// and two marks what makes the higher ALS level by itself.
type procedure struct {
	name, chart string
	als, two    bool
}

var procedures = map[string]procedure{
	"ecg":       {"12_lead_ecg", "268400002", true, false},
	"monitor":   {"cardiac_monitoring", "23852006", true, false},
	"iv":        {"iv_access", "392230005", true, false},
	"cpap":      {"cpap", "47545007", true, false},
	"oxygen":    {"oxygen", "371907003", false, false},
	"glucose":   {"glucose_check", "33747003", false, false},
	"splint":    {"splinting", "79321009", false, false},
	"bandage":   {"bandaging", "182555002", false, false},
	"vitals":    {"vital_signs", "61746007", false, false},
	"intubate":  {"endotracheal_intubation", "450601000124103", true, true},
	"shock":     {"manual_defibrillation_cardioversion", "426220008", true, true},
	"io":        {"intraosseous_line", "430824005", true, true},
	"decompres": {"chest_decompression", "182705007", true, true},
}

type medicine struct {
	name, chart, route, chartRoute, unit string
	dose                                 float64
}

var medicines = map[string]medicine{
	"aspirin":     {"aspirin", "1191", "oral", "9927035", "3706021", 324},
	"nitro":       {"nitroglycerin", "4917", "sublingual", "9927047", "3706021", 0.4},
	"albuterol":   {"albuterol", "435", "inhaled", "9927071", "3706021", 2.5},
	"fentanyl":    {"fentanyl", "4337", "iv_push", "9927023", "3706015", 50},
	"ondansetron": {"ondansetron", "26225", "iv_push", "9927023", "3706021", 4},
	"epinephrine": {"epinephrine", "317361", "iv_push", "9927023", "3706021", 1},
}

// problem is one kind of call. why is what the crew writes about other transport.
type problem struct {
	words, dispatch, dx, symptom, why string
	code                              string // the emergency condition code Texas Medicaid wants for it
	weight, als, two                  int    // als and two in hundredths of calls
	injury, crash, work               bool
	bls, adv, big                     []string // procedures
	meds, bigMeds                     []string
}

// Words says what the call was for. Why is the crew's reason for an ambulance.
func (p *problem) Words() string { return p.words }
func (p *problem) Why() string   { return p.why }

// Hurt says whether somebody was injured, and Cause how, in the chart's own codes.
func (p *problem) Hurt() bool { return p.injury }

func (p *problem) Cause() []string {
	switch {
	case p.crash:
		return []string{"V49.9"} // in a car, in traffic
	case p.work:
		return []string{"W20"} // struck by a falling object
	case p.injury:
		return []string{"W10.9"} // on the stairs
	}
	return nil
}

// Symptom is the code the crew charted for what it saw.
func (p *problem) Symptom() string { return p.symptom }

var emergencies = []problem{
	{words: "chest pain", code: "R07.9", dispatch: "2301021", dx: "R07.9", symptom: "R07.9", why: "Crushing chest pain needed heart monitoring and a crew ready to treat it on the way", weight: 13, als: 92, two: 2, bls: []string{"oxygen"}, adv: []string{"ecg", "monitor"}, big: []string{"shock"}, meds: []string{"aspirin", "nitro"}},
	{words: "trouble breathing", code: "R06.02", dispatch: "2301013", dx: "J96.9", symptom: "R06.02", why: "Short of breath at rest and needed oxygen and watching during the trip", weight: 14, als: 74, two: 4, bls: []string{"oxygen"}, adv: []string{"cpap", "monitor"}, big: []string{"intubate"}, meds: []string{"albuterol"}},
	{words: "a fall", code: "R52", dispatch: "2301033", dx: "S79.91", symptom: "S79", why: "Could not bear weight on the injured hip and had to stay flat", weight: 17, als: 30, two: 0, injury: true, bls: []string{"splint"}, adv: []string{"iv"}, meds: []string{"fentanyl"}},
	{words: "a stroke", code: "R41.82", dispatch: "2301067", dx: "I63.9", symptom: "I63.9", why: "New weakness on one side, unable to stand and at risk of losing the airway", weight: 6, als: 88, two: 1, bls: []string{"glucose"}, adv: []string{"iv", "ecg"}, big: []string{"intubate"}},
	{words: "low blood sugar", code: "R41.82", dispatch: "2301027", dx: "E16.2", symptom: "E16.2", why: "Confused with low blood sugar and could not travel without treatment", weight: 5, als: 70, bls: []string{"glucose"}, adv: []string{"iv"}},
	{words: "a seizure", code: "R56.9", dispatch: "2301025", dx: "G40.909", symptom: "G40.89", why: "Not yet awake after a seizure and at risk of another", weight: 6, als: 66, two: 1, bls: []string{"oxygen"}, adv: []string{"iv", "monitor"}, big: []string{"io"}},
	{words: "weakness and fever", code: "R50.9", dispatch: "2301061", dx: "A41.9", symptom: "R50.9", why: "Too weak to sit up, with low blood pressure and a suspected blood infection", weight: 13, als: 58, bls: []string{"vitals"}, adv: []string{"iv"}},
	{words: "a car crash", code: "T07.XXXA", dispatch: "2301069", dx: "T07", symptom: "T07", why: "Neck and back pain after a crash and had to be kept still", weight: 9, als: 34, two: 2, injury: true, crash: true, bls: []string{"bandage", "splint"}, adv: []string{"iv"}, big: []string{"decompres"}, meds: []string{"fentanyl"}},
	{words: "an injury at work", code: "R52", dispatch: "2301073", dx: "S49.9", symptom: "S49.9", why: "Severe shoulder pain with numbness in the hand, needed splinting and pain relief", weight: 2, als: 44, injury: true, work: true, bls: []string{"splint"}, adv: []string{"iv"}, meds: []string{"fentanyl"}},
	{words: "fainting", code: "R55", dispatch: "2301077", dx: "R55", symptom: "R55", why: "Fainted twice and could not sit up without fainting again", weight: 8, als: 76, bls: []string{"vitals"}, adv: []string{"ecg", "monitor"}},
	{words: "belly pain and vomiting", code: "R10.9", dispatch: "2301001", dx: "R10.84", symptom: "R10.84", why: "Constant vomiting and severe pain, unable to sit upright", weight: 6, als: 46, bls: []string{"vitals"}, adv: []string{"iv"}, meds: []string{"ondansetron"}},
	{words: "a cardiac arrest", code: "I46.9", dispatch: "2301019", dx: "I46.9", symptom: "I46.9", why: "In cardiac arrest, with resuscitation going on during the trip", weight: 1, als: 100, two: 100, bls: []string{"oxygen"}, adv: []string{"monitor", "iv"}, big: []string{"shock", "intubate", "io"}, bigMeds: []string{"epinephrine", "epinephrine", "epinephrine"}},
}

var kidneyTrip = problem{words: "going to dialysis", dispatch: "2301071", dx: "N18.6", symptom: "N19", why: "Cannot get up, walk or sit in a chair because of contracted legs, so only a stretcher is safe"}
var homewardTrip = problem{words: "going home from the hospital", dispatch: "2301071", dx: "R53.1", symptom: "R53.1", why: "Cannot sit in a wheelchair after surgery and had to stay lying flat"}
var transferTrips = []problem{
	{words: "a move for heart care", code: "R07.9", dispatch: "2301071", dx: "I21.4", symptom: "I21", why: "Needed heart care this hospital does not have, on a stretcher with a crew watching", weight: 5, als: 70, bls: []string{"oxygen"}, adv: []string{"monitor"}},
	{words: "a move for surgery", code: "R58", dispatch: "2301071", dx: "K92.2", symptom: "R58", why: "Needed surgery this hospital does not do and could not sit up because of bleeding", weight: 4, als: 40, bls: []string{"vitals"}, adv: []string{"iv"}},
	{words: "a move for brain care", code: "R41.82", dispatch: "2301071", dx: "I63.9", symptom: "I63.9", why: "Needed brain surgeons this hospital does not have and had to lie flat with a crew watching", weight: 2, als: 60, bls: []string{"oxygen"}, adv: []string{"monitor"}},
}

// EmergencyCode is the one of Texas Medicaid's emergency condition codes that the
// chart supports.
func (t *Trip) EmergencyCode() string { return t.Problem.code }

// emergencyCode says whether a claim names one of them.
func emergencyCode(dx []string) bool {
	return slices.ContainsFunc(append(append([]problem{}, emergencies...), transferTrips...), func(p problem) bool {
		return slices.Contains(dx, strings.ReplaceAll(p.code, ".", ""))
	})
}

// Kinds of trip.
const (
	Emergency = "emergency"
	Transfer  = "transfer"
	Discharge = "discharge"
	Dialysis  = "dialysis"
	Refusal   = "refusal"
	Cancelled = "cancelled"
)

// Trip is the truth about one call. Software never sees this, only what Given
// makes of it.
type Trip struct {
	Agency            *Agency
	TripID, Date      string
	Added             string // the day Texas Medicaid added the patient, when that was after the trip
	Kind              string
	Minute            int // of the day, when dispatched
	Patient           *Patient
	Crew              [2]*Crew
	Unit              string
	Origin, Dest      *Place
	Miles             int64 // loaded, in tenths
	Odometer          int64 // at pickup, in tenths
	Problem           *problem
	Code              string // the level of service that really happened
	Procs, Meds       []string
	AssessedOnly      bool // ALS because of the assessment alone
	Specialty         bool
	DiedBeforeLoading bool
	DiedAfterLoading  bool
	NearerMiles       int64 // tenths to a nearer hospital that could have helped; 0 when there was none
	FacilityOwes      bool  // the nursing facility's Part A stay covers the trip
	Leg               int   // 1 out, 2 back, 0 neither
	RoundTripID       string
	RidesBefore       int // dialysis: one-way trips before this one
	Covers            []Cover
	Auth              *Auth
	PCS               *PCS
	Sign              string // patient, representative, crew
	ChartDone         string
	Deductible        int64 // still open for the first payer on this trip
	Flaws             []*Flaw
	CopyOf            *Trip // the same call entered twice
	With              *Trip // the other patient in the same ambulance
	pays              bool  // the patient pays a bill that is right
	estate            bool  // the patient dies later in the year, so a person decides about old bills
	seq               int
	flawAt            map[string]*Flaw
	Key               *Key
}

// Auth is an approval that really exists.
type Auth struct{ Number, From, To string }

// PCS is a physician certification that really exists.
type PCS struct {
	Signer, Role, Signed string
	Unavailable          bool // the attending physician could not sign
}

// Flaw is something wrong with the record the software is given.
type Flaw struct {
	Kind string // see flawRules
	Fix  int    // days until a person who asks gets it put right; -1 never
	Note string // what the wrong record says, when a word is not enough
}

// flawRules names the part of a claim check each flaw should show up in, and
// whether only a person can settle it. The others can be put right by software.
var flawRules = map[string]struct {
	Rule   string
	Person bool
}{
	"no_signature":       {"signature", true},
	"no_pcs":             {"pcs", true},
	"wrong_pcs_signer":   {"pcs", true},
	"pcs_lapsed":         {"pcs", true},
	"no_authorization":   {"authorization", true},
	"member_id_typo":     {"patient_identity", false},
	"name_typo":          {"patient_identity", false},
	"birth_date_typo":    {"patient_identity", false},
	"two_details_wrong":  {"patient_identity", true},
	"unchecked_typo":     {"patient_identity", true},
	"coverage_unknown":   {"payer_order", true},
	"job_unknown":        {"payer_order", true},
	"old_coverage":       {"payer_order", true},
	"miles_disagree":     {"mileage", true},
	"no_miles":           {"mileage", true},
	"no_reason":          {"medical_necessity", true},
	"not_needed":         {"medical_necessity", true},
	"no_pickup_zip":      {"claim_data", true},
	"dispatch_unknown":   {"level_of_service", true},
	"crew_level_missing": {"level_of_service", true},
	"stay_unknown":       {"origin_destination", true},
	"facility_owes":      {"origin_destination", true},
	"nearer_hospital":    {"origin_destination", true},
	"entered_twice":      {"duplicate", true},
	"draft_code":         {"level_of_service", false},
	"draft_miles":        {"mileage", false},
	"draft_order":        {"payer_order", false},
	"late_chart":         {"", false},
}

// Has reports whether the trip has a flaw of this kind.
func (t *Trip) Has(kind string) bool { return t.flawAt[kind] != nil }

func (t *Trip) flaw(kind string, fix int, note string) {
	f := &Flaw{kind, fix, note}
	t.Flaws = append(t.Flaws, f)
	if t.flawAt == nil {
		t.flawAt = map[string]*Flaw{}
	}
	t.flawAt[kind] = f
}

func (t *Trip) emergency() bool { return t.Kind == Emergency }
func (t *Trip) transported() bool {
	return t.Kind != Refusal && t.Kind != Cancelled
}
func (t *Trip) route() string {
	if t.DiedBeforeLoading {
		return "QL"
	}
	return t.Origin.Letter() + t.Dest.Letter()
}

// tripsFor makes an agency's year.
func (w *World) tripsFor(a *Agency, n int, spec agencySpec) []*Trip {
	var out []*Trip
	d := Roll(w.Seed, "year", a.AgencyID)
	first := w.First
	days := DaysBetween(first, w.Last) + 1
	add := func(t *Trip) *Trip {
		t.Agency, t.seq = a, len(out)
		out = append(out, t)
		return t
	}
	// Standing dialysis riders come first, until they fill their share.
	kidney := n * spec.mix[3] / 100
	for i := 1; len(out)+1 < kidney; i++ {
		p := w.person(a, 90000+i, true, 0)
		a.Patients = append(a.Patients, p)
		k := &dialysis{center: pick(d, a.Units2), days: [3]int{1, 3, 5}, from: first, to: AddDays(first, days-1), minute: pick(d, []int{330, 380, 600, 650, 820}), chairHours: 4}
		if d.Chance(5000) {
			k.days = [3]int{2, 4, 6}
		}
		if d.Chance(3500) {
			k.from = AddDays(first, d.Between(10, 280))
		}
		if d.Chance(2500) {
			k.to = AddDays(k.from, d.Between(30, 220))
		}
		p.dialysis = k
		for day := AddDays(k.from, -d.Between(1, 20)); day <= k.to; day = AddDays(day, d.Between(50, 60)) {
			if d.Chance(900) { // the doctor signs late and leaves a gap
				day = AddDays(day, d.Between(6, 24))
			}
			k.pcs = append(k.pcs, day)
		}
		for day := AddDays(k.from, -d.Between(1, 9)); day <= k.to; day = AddDays(day, 60) {
			from := day
			if d.Chance(700) {
				from = AddDays(day, d.Between(3, 18))
			}
			k.auths = append(k.auths, [3]string{"PA" + d.digits(9), from, AddDays(day, 59)})
		}
		rides := 0
		for day := k.from; day <= k.to && day <= w.Last && len(out)+1 < kidney; day = AddDays(day, 1) {
			wd := int(asTime(day).Weekday())
			if wd != k.days[0] && wd != k.days[1] && wd != k.days[2] || d.Chance(600) { // in the hospital or skipped
				continue
			}
			id := fmt.Sprintf("%s-R%06d", a.AgencyID, len(out))
			miles := int64(d.Between(18, 145))
			for leg := 1; leg <= 2; leg++ {
				t := add(&Trip{Date: day, Kind: Dialysis, Minute: k.minute + (leg-1)*(k.chairHours*60+d.Between(20, 70)), Patient: p, Origin: p.home(), Dest: k.center, Problem: &kidneyTrip, Code: "A0428", Procs: []string{"vitals"}, Leg: leg, RoundTripID: id, RidesBefore: rides, Miles: miles + int64(d.N(4))})
				if leg == 2 {
					t.Origin, t.Dest = t.Dest, t.Origin
				}
				rides++
			}
		}
	}
	people := max(20, n*10/spec.perPatient)
	base := len(a.Patients)
	for i := 1; i <= people; i++ {
		a.Patients = append(a.Patients, w.person(a, i, false, spec.residents))
	}
	for len(out) < n {
		p := a.Patients[base+min(d.N(people), d.N(people))] // some people call more than others
		t := &Trip{Date: AddDays(first, d.N(days)), Patient: p, Minute: d.Between(0, 1439)}
		switch d.weigh(spec.mix[0], spec.mix[1], spec.mix[2]) {
		case 0:
			w.emergencyCall(a, t, d)
		case 1:
			w.transferCall(a, t, d)
		default:
			t.Kind, t.Problem, t.Code, t.Procs = Discharge, &homewardTrip, "A0428", []string{"vitals"}
			t.Origin, t.Dest, t.Minute, t.Miles = pick(d, a.Hospitals), p.home(), d.Between(540, 1180), int64(d.Between(20, 260))
		}
		add(t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Date != y.Date {
			return x.Date < y.Date
		}
		if x.Minute != y.Minute {
			return x.Minute < y.Minute
		}
		return x.seq < y.seq
	})
	for i, t := range out {
		t.TripID = fmt.Sprintf("%s-%02d-%06d", a.AgencyID, w.Year%100, i+1)
		if !(a.Town.area == "urban") {
			t.Miles = t.Miles * 21 / 10
		}
	}
	last := map[*Patient]*Trip{}
	for _, t := range out {
		last[t.Patient] = t
	}
	w.together(out)
	alive := map[*Trip]*Trip{} // each trip's rider's last one
	for _, t := range out {
		alive[t] = last[t.Patient]
	}
	w.turn(out)
	for i, t := range out {
		if alive[t] != t && (t.DiedBeforeLoading || t.DiedAfterLoading) { // they call again later, so they lived
			t.DiedBeforeLoading, t.DiedAfterLoading, t.Code = false, false, "A0433"
			t.Procs, t.Meds = append(append([]string{}, t.Problem.adv...), "shock"), nil
		}
		t.estate = alive[t].DiedBeforeLoading || alive[t].DiedAfterLoading
		w.finish(t, i, out)
	}
	return out
}

// together puts two people from one crash in the same ambulance. The next caller
// in the list becomes the second one, so no other trip changes.
func (w *World) together(out []*Trip) {
	for i := 0; i+1 < len(out); i++ {
		t, u := out[i], out[i+1]
		d := Roll(w.Seed, "two in one ambulance", t.TripID)
		if t.Kind != Emergency || !t.Problem.crash || t.With != nil || u.Kind != Emergency || t.Patient == u.Patient ||
			t.DiedBeforeLoading || t.DiedAfterLoading || u.DiedBeforeLoading || u.DiedAfterLoading || !d.Chance(1500) {
			continue
		}
		busy := false // someone who already rides that day, or the day the call moves from
		for j := max(0, i-60); j < min(len(out), i+60); j++ {
			busy = busy || out[j] != u && out[j].Patient == u.Patient && (out[j].Date == t.Date || out[j].Date == u.Date)
		}
		if busy {
			continue
		}
		u.Date, u.Minute, u.Origin, u.Dest, u.Miles, u.NearerMiles, u.Problem = t.Date, t.Minute, t.Origin, t.Dest, t.Miles, t.NearerMiles, t.Problem
		u.Code, u.Procs, u.Meds, u.AssessedOnly, u.Specialty, u.FacilityOwes = "A0429", t.Problem.bls, nil, false, false, false
		t.With, u.With = u, t
	}
}

func (w *World) emergencyCall(a *Agency, t *Trip, d *Dice) {
	t.Kind = Emergency
	weights := make([]int, len(emergencies))
	for i := range emergencies {
		weights[i] = emergencies[i].weight
	}
	t.Problem = &emergencies[d.weigh(weights...)]
	if t.Problem.work && t.birthYearAge() < 18 { // children do not get hurt at work
		t.Problem = &emergencies[2]
	}
	switch x := d.N(100); {
	case x < 8:
		t.Kind = Refusal
	case x < 12:
		t.Kind = Cancelled
	}
	t.Origin, t.Dest = t.Patient.home(), pick(d, a.Hospitals)
	if t.Problem.crash || t.Problem.work || d.N(100) < 17 {
		t.Origin = &Place{"scene", "Roadside", street(d), pick(d, a.Towns), d.digits(4)}
		if t.Problem.work {
			t.Origin.Name = "Job site"
		}
	} else if d.N(100) < 4 {
		t.Origin = &Place{"physician_office", "Sample Family Clinic", street(d), pick(d, a.Towns), d.digits(4)}
	}
	t.Miles = int64(d.Between(8, 190))
	if d.Chance(400) {
		t.Miles = int64(d.Between(200, 640))
	}
	if !t.transported() {
		return
	}
	pr := t.Problem
	t.Code, t.Procs = "A0429", append([]string{}, pr.bls...)
	switch {
	case d.N(100) < pr.two:
		t.Code = "A0433"
		t.Procs = append(t.Procs, pr.adv...)
		if len(pr.bigMeds) > 0 && d.Chance(4000) {
			t.Meds = append(t.Meds, pr.bigMeds...)
		} else {
			t.Procs = append(t.Procs, pick(d, pr.big))
		}
	case d.N(100) < pr.als:
		t.Code = "A0427"
		if d.Chance(1200) {
			t.AssessedOnly = true
			break
		}
		t.Procs = append(t.Procs, pr.adv...)
		if len(pr.meds) > 0 && d.Chance(6000) {
			t.Meds = append(t.Meds, pr.meds...)
		}
	}
	medicare := len(t.Patient.Covers) > 0 && t.Patient.Covers[0].Payer.Kind == "medicare"
	if pr.words == "a cardiac arrest" {
		switch {
		case medicare && d.Chance(3000):
			t.DiedBeforeLoading, t.Code = true, "A0429"
		case d.Chance(5500):
			t.DiedAfterLoading = true
		}
	}
	if !t.DiedBeforeLoading && d.Chance(60) && t.Miles > 80 {
		t.NearerMiles = t.Miles * int64(d.Between(40, 75)) / 100
	}
}

func (w *World) transferCall(a *Agency, t *Trip, d *Dice) {
	t.Kind, t.Problem = Transfer, &transferTrips[d.weigh(5, 4, 2)]
	i := d.N(len(a.Hospitals))
	t.Origin, t.Dest = a.Hospitals[i], a.Hospitals[(i+1+d.N(len(a.Hospitals)-1))%len(a.Hospitals)]
	t.Miles, t.Code, t.Procs = int64(d.Between(30, 420)), "A0428", append([]string{}, t.Problem.bls...)
	switch x := d.N(100); {
	case x < 7:
		t.Code, t.Specialty = "A0434", true
		t.Procs = append(t.Procs, t.Problem.adv...)
	case x < 7+t.Problem.als/2:
		t.Code = "A0426"
		t.Procs = append(t.Procs, t.Problem.adv...)
	}
}

// finish fills in what depends on the trip's number: crew, papers, coverage,
// flaws and, last of all, the answer key.
func (w *World) finish(t *Trip, i int, all []*Trip) {
	a, p := t.Agency, t.Patient
	d := Roll(w.Seed, "trip", t.TripID)
	pair := d.N(len(a.Crew) / 2)
	t.Crew, t.Unit = [2]*Crew{a.Crew[pair*2], a.Crew[pair*2+1]}, pick(d, a.Units)
	t.Odometer = int64(d.Between(100000, 1899999))
	if o := t.With; o != nil && o.Crew[0] != nil { // the other patient's trip is already made
		t.Crew, t.Unit, t.Odometer = o.Crew, o.Unit, o.Odometer
	}
	if _, leave, _ := t.times(); leave >= 1440 { // the date of service is the day the patient was picked up
		t.Minute -= leave - 1439
	}
	t.ChartDone = AddDays(t.Date, d.weigh(62, 24, 9, 5))
	if p.Late == nil && len(p.Covers) == 0 && t.Kind == Emergency && !p.asked {
		p.asked = true
		if l := Roll(w.Seed, "late medicaid", p.PatientID); l.Chance(1400) { // the state's yes counts from the first of the month
			y := &LateMedicaid{From: t.Date[:8] + "01", Added: AddDays(t.Date, l.Between(20, 210)), Member: "0" + l.digits(8)}
			// Nobody applies so late that nothing of it would count, as the rule was until 2026.
			y.Applied = max(t.Date, min(AddDays(y.Added, -l.Between(10, 45)), asTime(y.From).AddDate(0, 4, -1).Format("2006-01-02")))
			y.From = max(y.From, reachBack(y.Applied)) // from 2027 on, the ride itself may be too old
			p.Late = y
		}
	}
	t.Covers = append([]Cover{}, p.Covers...)
	if l := p.Late; l != nil && t.Date >= l.From {
		t.Covers = []Cover{{Payer: w.payer["TXMEDICAID"], Member: l.Member}}
		if t.Date < l.Added {
			t.Added = l.Added
		}
	}
	if t.Kind == Emergency && t.Problem.crash && d.Chance(6000) {
		t.Covers = append([]Cover{{Payer: w.payer["ROADRUNNER"], Member: "0-" + d.digits(9)}}, t.Covers...)
	}
	if t.Kind == Emergency && t.Problem.work && t.birthYearAge() >= 18 {
		t.Covers = []Cover{{Payer: w.payer["BRUSHCOMP"], Member: "0W" + d.digits(8)}}
	}
	if len(t.Covers) > 3 {
		t.Covers = t.Covers[:3]
	}
	kind := ""
	if len(t.Covers) > 0 {
		kind = t.Covers[0].Payer.Kind
	}
	// What is still open of the year's deductible. Most of it is gone by spring.
	month := int(asTime(t.Date).Month())
	switch kind {
	case "medicare":
		if d.N(100) < []int{0, 62, 44, 30, 22, 16, 12, 9, 7, 6, 5, 4, 3}[month] && t.Kind != Dialysis {
			t.Deductible = int64(d.Between(20, int(feesOn(t.Date).deductible/100))) * 100
		}
	case "commercial":
		if d.N(100) < 58-4*month {
			t.Deductible = int64(d.Between(2, 40)) * 2500
		}
	}
	t.Sign = "patient"
	switch {
	case t.emergency() && (t.Problem.dx == "I63.9" || t.Problem.dx == "I46.9" || t.Problem.dx == "G40.909") && d.Chance(6000):
		t.Sign = "crew"
	case p.Home != nil && d.Chance(3000), p.Guardian != "":
		t.Sign = "representative"
	}
	t.pays = d.N(100) < 58
	if len(t.Shown()) == 0 {
		t.pays = d.N(100) < 9
	}
	t.pays = t.pays && !t.estate
	if t.transported() {
		real := t.Covers
		t.Covers = t.Shown() // the record is made by people who know no better
		w.papers(t, d)
		w.plant(t, d, i, all)
		if t.CopyOf != nil { // another trip's patient, entered again
			t.Added = t.CopyOf.Added
		} else if t.Added != "" {
			t.Covers = real
			if p := real[0].Payer; t.needsApproval(p) && t.Auth == nil { // the manual lets it be asked for once the state has added the patient
				t.Auth = &Auth{"PA" + d.digits(9), t.Date, AddDays(t.Date, 7)}
				t.flaw("no_authorization", d.Between(5, 16), "")
			}
		}
	}
	t.Key = w.answer(t)
}

// needsApproval says whether a payer had to approve the ride beforehand. A plan
// that runs Texas Medicaid may not ask for it when the first hospital lacked the
// care the patient needed (1 TAC 353.4).
func (t *Trip) needsApproval(p *Payer) bool {
	return p.AuthNeeded && !t.emergency() && !(p.Kind == "medicaid_plan" && t.Kind == Transfer)
}

func (t *Trip) birthYearAge() int { return DaysBetween(t.Patient.Birth, t.Date) / 365 }

// papers sets the certification and authorization that really exist.
func (w *World) papers(t *Trip, d *Dice) {
	if t.emergency() || t.DiedBeforeLoading {
		return
	}
	p := t.Patient
	if k := p.dialysis; t.Kind == Dialysis {
		for _, s := range k.pcs {
			if s <= t.Date {
				t.PCS = &PCS{Signer: p.Doctor, Role: "attending_physician", Signed: s}
			}
		}
		if needs := len(t.Covers) > 0 && t.Covers[0].Payer.PCSNeeded; needs && (t.PCS == nil || DaysBetween(t.PCS.Signed, t.Date) > 60) {
			t.flaw("pcs_lapsed", -1, "")
		}
		for _, x := range k.auths {
			if t.Date >= x[1] && t.Date <= x[2] {
				t.Auth = &Auth{x[0], x[1], x[2]}
			}
		}
		return
	}
	t.PCS = &PCS{Signer: p.Doctor, Role: "attending_physician", Signed: AddDays(t.Date, d.weigh(80, 20))}
	if d.Chance(4500) {
		t.PCS.Signer, t.PCS.Role, t.PCS.Unavailable = pick(d, firstNames)+" "+pick(d, lastNames), pick(d, []string{"registered_nurse", "discharge_planner", "case_manager"}), true
	}
	if len(t.Covers) > 0 && t.needsApproval(t.Covers[0].Payer) {
		t.Auth = &Auth{"PA" + d.digits(9), t.Date, AddDays(t.Date, 7)}
	}
}

// plant puts mistakes in the record. careless agencies make more of them.
func (w *World) plant(t *Trip, d *Dice, i int, all []*Trip) {
	odds := func(n int) bool { return d.Chance(n * t.Agency.care / 100) }
	fixed := func(never int, lo, hi int) int { // days to put right, or never
		if d.N(100) < never {
			return -1
		}
		return d.Between(lo, hi)
	}
	if len(t.Covers) == 0 {
		return
	}
	first := t.Covers[0]
	medicare := first.Payer.Kind == "medicare"
	if i > 0 && d.Chance(25) && t.Kind != Dialysis { // the same call typed in twice
		for j := i - 1; j >= 0 && j > i-40; j-- {
			if o := all[j]; o.Kind == t.Kind && o.transported() && o.CopyOf == nil && len(o.Covers) > 0 && o.Kind != Dialysis && !o.DiedBeforeLoading {
				id, seq, done := t.TripID, t.seq, t.ChartDone
				flaws := o.Flaws
				*t = *o
				t.TripID, t.seq, t.CopyOf, t.ChartDone = id, seq, o, max(done, o.ChartDone)
				t.Flaws, t.flawAt = nil, nil
				for _, f := range flaws {
					if f.Kind != "entered_twice" {
						t.flaw(f.Kind, f.Fix, f.Note)
					}
				}
				t.flaw("entered_twice", -1, o.TripID)
				return
			}
		}
	}
	if odds(180) {
		late := d.Between(18, 80)
		if d.Chance(1200) {
			late = d.Between(96, 190)
		}
		t.ChartDone = AddDays(t.Date, late)
		t.flaw("late_chart", 0, "")
	}
	if !t.DiedBeforeLoading && !t.DiedAfterLoading && odds(450) {
		t.flaw("no_signature", fixed(11, 3, 45), "")
	}
	needsPCS := !t.emergency() && (t.Code == "A0428" || t.Code == "A0426") && first.Payer.PCSNeeded
	if needsPCS && t.Kind != Dialysis {
		if odds(800) {
			t.flaw("no_pcs", fixed(24, 2, 18), "")
			if t.flawAt["no_pcs"].Fix < 0 && d.Chance(6000) {
				t.flawAt["no_pcs"].Note = "asked" // a signed receipt proves the agency asked
			}
		} else if odds(200) {
			t.flaw("wrong_pcs_signer", fixed(12, 5, 20), "")
		}
	}
	needsAuth := t.needsApproval(first.Payer) || t.Kind == Dialysis && medicare && t.RidesBefore >= 6
	if needsAuth {
		if t.Auth == nil {
			t.flaw("no_authorization", -1, "")
		} else if odds(420) {
			t.flaw("no_authorization", fixed(35, 1, 14), "")
			if t.flawAt["no_authorization"].Fix < 0 {
				t.Auth = nil
			}
		}
	}
	switch x := d.N(10000) * 100 / t.Agency.care; {
	case t.Patient.since != "" && first.Payer.Kind == "commercial" && len(t.Covers) == 1 && x < 3500: // the old card is still in the wallet
		t.flaw("old_coverage", d.Between(3, 12), "")
	case x < 280:
		t.flaw("member_id_typo", 0, swapDigits(first.Member, d))
	case x < 480:
		t.flaw("name_typo", 0, swapLetters(t.holder().Last))
	case x < 560:
		t.flaw("birth_date_typo", 0, AddDays(t.holder().Birth, d.Between(1, 9)))
	case x < 610:
		t.flaw("two_details_wrong", d.Between(1, 5), swapDigits(first.Member, d))
	case x < 720:
		t.flaw("unchecked_typo", d.Between(1, 6), swapDigits(first.Member, d))
	case x < 880:
		t.flaw("coverage_unknown", d.Between(1, 7), "")
	case x < 960 && first.Payer.Kind == "commercial" && len(t.Covers) == 1:
		t.flaw("old_coverage", d.Between(3, 12), "")
	case x < 1000 && len(t.Covers) > 1:
		t.flaw("draft_order", 0, "")
	}
	if first.Job && len(t.Covers) > 1 && d.Chance(2500) {
		t.flaw("job_unknown", d.Between(2, 14), "")
	}
	if !t.DiedBeforeLoading {
		switch x := d.N(10000) * 100 / t.Agency.care; {
		case x < 110:
			t.flaw("miles_disagree", d.Between(1, 9), fmt.Sprint(t.Miles+int64(d.Between(7, 90))))
		case x < 190:
			t.flaw("no_miles", d.Between(1, 9), "")
		case x < 480:
			t.flaw("draft_miles", 0, fmt.Sprint(t.Miles+int64(d.Between(3, 60))))
		}
		if odds(170) {
			t.flaw("no_reason", d.Between(2, 14), "")
		} else if !t.emergency() && t.Kind != Dialysis && odds(130) {
			t.flaw("not_needed", -1, "") // the patient could have gone by wheelchair van
		}
		if odds(80) {
			t.flaw("no_pickup_zip", d.Between(1, 4), "")
		}
	}
	if odds(500) {
		wrong := "A0429"
		if t.Code == "A0429" {
			wrong = "A0427"
		} else if t.Code == "A0428" {
			wrong = "A0426"
		}
		t.flaw("draft_code", 0, wrong)
	}
	if t.emergency() && odds(60) {
		t.flaw("dispatch_unknown", d.Between(1, 5), "")
	}
	if als := t.Code != "A0429" && t.Code != "A0428" && !t.Specialty; als && odds(35) {
		t.flaw("crew_level_missing", d.Between(1, 6), "")
	}
	if medicare && t.Kind != Dialysis && (t.Origin.Kind == "skilled_nursing" || t.Dest.Kind == "skilled_nursing") {
		if d.Chance(180) && !t.emergency() {
			t.FacilityOwes = true
			t.flaw("facility_owes", -1, "")
		} else if odds(110) {
			t.flaw("stay_unknown", d.Between(1, 8), "")
		}
	}
	if t.NearerMiles > 0 && medicare {
		t.flaw("nearer_hospital", -1, "")
	}
}

// holder is who the first policy is written on.
func (t *Trip) holder() person { return t.holderOf(0) }

// holderOf is who a policy is written on: a parent, for a child on a family plan.
func (t *Trip) holderOf(i int) person {
	p := t.Patient
	if p.Guardian != "" && i < len(t.Covers) && t.Covers[i].Payer.Kind == "commercial" {
		return person{p.Last, p.Guardian, p.GuardianBirth, "F"}
	}
	return person{p.Last, p.First, p.Birth, p.Sex}
}

// Holder is the same, for the office that has to ask about the policy.
func (t *Trip) Holder(i int) person { return t.holderOf(i) }

type person struct{ Last, First, Birth, Sex string }

func swapDigits(s string, d *Dice) string { // changes one digit in the middle, keeping the pattern
	b := []byte(s)
	for i := 3 + d.N(max(1, len(b)-4)); ; i = (i + 1) % len(b) {
		if i > 1 && b[i] >= '0' && b[i] <= '9' {
			b[i] = '0' + (b[i]-'0'+byte(1+d.N(8)))%10
			return string(b)
		}
	}
}

func swapLetters(s string) string {
	b := []byte(s)
	for i := 1; i+1 < len(b); i++ {
		if b[i] != b[i+1] && b[i] >= 'a' && b[i+1] >= 'a' {
			b[i], b[i+1] = b[i+1], b[i]
			return string(b)
		}
	}
	return s + "e"
}

// Shown is the insurance anybody could know of on the day of the trip.
func (t *Trip) Shown() []Cover {
	if t.Added == "" {
		return t.Covers
	}
	out := []Cover{}
	for _, c := range t.Covers {
		if c.Payer.Kind != "texas_medicaid" {
			out = append(out, c)
		}
	}
	return out
}

// FileBy is a payer's last day for this trip. Texas Medicaid counts from the day
// it added the patient (1 TAC 354.1003), and never past a year.
func (t *Trip) FileBy(p *Payer) string {
	if t.Added != "" && p.Kind == "texas_medicaid" {
		return min(AddDays(t.Added, 95), AddDays(t.Date, 365))
	}
	return p.FileBy(t.Date)
}

// PaysBeforeMedicaid says whether the patient pays a bill that came before Texas
// Medicaid did. That money has to go back.
func (t *Trip) PaysBeforeMedicaid() bool { return t.Added != "" && t.pays }
