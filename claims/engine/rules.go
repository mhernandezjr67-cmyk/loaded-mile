package engine

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// One letter per kind of place, from the Medicare manual.
var placeLetter = map[string]string{
	"diagnostic_site": "D", "custodial_facility": "E", "hospital_dialysis": "G", "hospital": "H", "transfer_point": "I",
	"dialysis_center": "J", "skilled_nursing": "N", "physician_office": "P", "residence": "R", "scene": "S", "physician_stop": "X",
	// 42 CFR 410.40(f) lists these two next to hospitals, and the manual has one letter for a hospital.
	"critical_access_hospital": "H", "rural_emergency_hospital": "H",
	// Not a hospital, and not a doctor's office: the manual's D is a treatment site that is neither.
	EmergencyCenter: "D",
}

// EmergencyCenter is an emergency room that belongs to no hospital. Texas licenses
// many. Medicare paid them only during the pandemic.
const EmergencyCenter = "freestanding_emergency_center"

// IsHospital says whether a kind of place is a hospital of any sort.
func IsHospital(kind string) bool { return placeLetter[kind] == "H" }

var letterWord = map[string]string{
	"D": "a diagnostic or treatment site", "E": "a custodial or assisted living facility", "G": "hospital dialysis", "H": "a hospital", "I": "a transfer point",
	"J": "a dialysis center", "N": "a skilled nursing facility", "P": "a doctor's office", "R": "a home", "S": "a scene", "X": "a stop at a doctor's office",
	"C": "a community mental health center", "F": "a federally qualified health center", "O": "a doctor's office", "U": "an urgent care clinic",
}

// otherDoors are the places Texas Medicaid takes in place of an emergency room, on
// a 911 call that turned out to be no emergency.
var otherDoors = map[string]string{"community_mental_health": "C", "federally_qualified_health_center": "F", "physician_office": "O", "urgent_care": "U"}

func (x *run) neverLoaded() bool { return x.t.Outcome == DiedBeforeLoading }

// diedForTexas puts the day and time of death on the claim note, as Texas
// Medicaid's handbook asks.
func (x *run) diedForTexas(rule string) bool {
	p := x.t.Patient
	if p.DeathDate == "" || !clock.MatchString(p.DeathTime) {
		x.hold(rule, "The patient died before loading. Texas Medicaid wants the day and time of death on the claim. Add death_date and death_time.", "tx-death")
		return false
	}
	d := string(p.DeathDate)
	x.extra = "DIED " + d[5:7] + "/" + d[8:] + "/" + d[:4] + " " + strings.ReplaceAll(p.DeathTime, ":", "")
	x.note(rule, "Texas Medicaid's handbook does not say which modifier to use. The claim carries QL, as Medicare wants. Confirm it with TMHP.", "tx-death", "U17")
	return true
}

func (x *run) places() {
	const rule = "origin_destination"
	t := x.t
	if x.neverLoaded() {
		x.notNeeded(rule, "The patient was never loaded, so there is no trip from one place to another.")
		return
	}
	o, d := placeLetter[t.Origin.Kind], placeLetter[t.Destination.Kind]
	if alt := otherDoors[t.Destination.Kind]; alt != "" && x.emerg && (x.texas() || x.texasPlan()) && has([]string{"D", "E", "J", "P", "R", "S"}, o) {
		x.route = o + alt
		x.pass(rule, x.route+": "+letterWord[o]+" to "+letterWord[alt]+". Texas Medicaid takes such a place in place of an emergency room.")
		x.note(rule, "The agency needs an arrangement with this place made beforehand. If the place was closed or could not help and the crew went on to a hospital, bill one trip, to the hospital.", "tx-alternative")
		return
	}
	if o == "" || d == "" || o == "X" {
		bad := t.Origin
		if o != "" && o != "X" {
			bad = t.Destination
		}
		x.hold(rule, "The kind of place for \""+bad.Name+"\" is \""+bad.Kind+"\". No confirmed origin or destination letter fits it.", "modifiers", "U06")
		return
	}
	x.route = o + d
	word := func(kind string) string {
		if kind == EmergencyCenter {
			return "an emergency center that belongs to no hospital"
		}
		return letterWord[placeLetter[kind]]
	}
	words := word(t.Origin.Kind) + " to " + word(t.Destination.Kind)
	if t.Origin.Kind == EmergencyCenter || t.Destination.Kind == EmergencyCenter {
		x.note(rule, "An emergency center that belongs to no hospital has no letter of its own. The claim says D, a treatment site that is no hospital and no doctor's office. An emergency room that a hospital runs elsewhere is part of the hospital: enter it as hospital.", "modifiers", "U06")
	}
	if !x.medicare() {
		if x.texas() || x.texasPlan() {
			x.inpatient(rule, "tx-inpatient")
		}
		if x.payer != nil && !x.texas() {
			x.note(rule, "Only the letters were checked. This payer's list of covered places was not confirmed.", x.planSource())
		}
		if x.kind() == Tricare {
			x.nearestTricare(rule)
		}
		if x.texas() && x.route == "HH" && !x.emerg {
			lacked := strings.Join(strings.Fields(t.ServiceLacked), " ")
			switch {
			case lacked == "":
				x.askTrip(AskLacked, rule, "For a non-emergency hospital transfer, Texas Medicaid wants to know which service the first hospital lacked. Add it to the trip.", "tx-handbook")
				return
			case len(transferNote+lacked) > x.noteRoom():
				x.askTrip(AskLacked, rule, fmt.Sprintf("The service the first hospital lacked must fit in %d characters. A claim has %d for the whole note.", x.b.LackedRoom(), x.noteRoom()), "tx-file")
				return
			}
			x.extra = transferNote + lacked
			x.note(rule, "The claim note says which service the first hospital lacked. Confirm with TMHP that it reads the note for that.", "tx-file", "note-field", "U17")
		}
		if x.texas() && x.emerg && no(t.NearestAppropriate) {
			if first := x.billedInFull(); first != "" {
				x.note(rule, first+" was billed for all the miles, and this claim has to match its answer. Texas Medicaid pays only as far as the nearer facility.", "tx-nearest")
			} else if !x.nearer(rule, "Texas Medicaid", "tx-nearest") {
				return
			}
		}
		x.pass(rule, x.route+": "+words+".")
		return
	}

	covered, need := x.listed(o, d)
	switch {
	case covered:
	case d == "I" && yes(t.HandedToAir):
		x.partA(o, d, rule)
		x.pass(rule, x.route+": "+words+", where an air ambulance took over. Medicare pays the care given and the miles to that point.")
		x.note(rule, "The air ambulance bills its own part. Keep the flight's name and the hospital it went to with the trip report.", "ground-to-air")
		return
	case d == "I" && unknown(t.HandedToAir):
		x.hold(rule, "This trip ended at a transfer point, and the record does not say whether an air ambulance took over there. If one did, the trip can be billed to that point.", "ground-to-air", "U07")
		return
	case d == "I" || o == "I":
		x.hold(rule, "This trip starts or ends at a transfer point. Whether it is covered depends on the other leg, so a person must look at both.", "places", "U07")
		return
	}
	if need != "" {
		x.hold(rule, need, "places")
		return
	}
	if !covered {
		x.neverCovered(rule, "Medicare does not list "+words+" ("+x.route+") as a covered trip.")
		return
	}
	if unknown(t.NearestAppropriate) {
		x.hold(rule, "The record does not say whether this was the nearest facility able to give the care. Medicare pays only that far.", "nearest")
		return
	}
	if no(t.NearestAppropriate) {
		if !x.nearer(rule, "Medicare", "nearest") {
			return
		}
		x.partA(o, d, rule)
		x.pass(rule, x.route+": "+words+". The miles stop at the nearer place able to give the care.")
		return
	}
	x.partA(o, d, rule)
	x.pass(rule, x.route+": "+words+", the nearest place able to give the care.")
}

// listed says whether Medicare lists the route as a covered trip, or what the
// record has to say first.
func (x *run) listed(o, d string) (covered bool, need string) {
	t := x.t
	facility := func(l string) bool { return l == "H" || l == "N" }
	dialysis := func(l string) bool { return l == "G" || l == "J" }
	home := func(p Place, l string) (is, known bool) {
		if l != "R" && l != "E" {
			return false, true
		}
		return yes(p.IsPatientsHome), p.IsPatientsHome != nil
	}
	oHome, oKnown := home(t.Origin, o)
	dHome, dKnown := home(t.Destination, d)
	switch {
	case facility(d):
		covered = true
	case dialysis(d) || dialysis(o):
		other, isHome, known := o, oHome, oKnown
		if dialysis(o) {
			other, isHome, known = d, dHome, dKnown
		}
		switch {
		case unknown(t.Patient.ESRD):
			need = "The record does not say whether the patient has end-stage kidney disease. Dialysis trips are covered only then."
		case no(t.Patient.ESRD):
		case facility(other) || isHome:
			covered = true
		case !known:
			need = "The record does not say whether this address is the patient's home. Dialysis trips are covered to and from home."
		}
	case facility(o) && (d == "R" || d == "E"):
		covered = dHome
		if !dKnown {
			need = "The record does not say whether the destination is the patient's home."
		}
	}
	if o == "N" && (d == "D" || d == "P") && t.Destination.Kind != EmergencyCenter {
		covered = true // the nearest supplier of care the nursing facility does not have
	}
	return covered, need
}

const transferNote = "1ST HOSP LACKED "

// tmhpNote is how much of a claim note Texas Medicaid's system reads. Its guide to
// claim files says 41 and its manual says 40. The paper form has more room.
const (
	tmhpNote  = 40
	paperNote = 65
)

func (x *run) noteRoom() int { return x.b.noteRoom() }

func (b *Batch) noteRoom() int {
	if b.OnPaper {
		return paperNote
	}
	return tmhpNote
}

// billedInFull names the payer that was billed for all the miles before this one.
// Medicare is not one, unless it was billed for a refusal: its claim stopped at the
// nearer facility too.
func (x *run) billedInFull() string {
	if x.before(Medicare) && !x.refusedRoute() {
		return ""
	}
	_, who := x.answer()
	return who
}

// NearerNamed says whether the record names a nearer facility the miles can stop at.
// One that is farther away than the trip was long cannot be right.
func (t *Trip) NearerNamed(asOf Date) bool {
	n := t.NearestFacility
	return n != nil && !blank(n.Name) && n.LoadedMiles > 0 && signed(n.AnsweredBy, n.Basis, n.AnsweredOn, asOf) && t.NearerFits(n.LoadedMiles)
}

// NearerFits says whether a facility so many miles from the pickup is nearer than the
// one the trip went to.
func (t *Trip) NearerFits(miles Quantity) bool {
	m := t.Mileage
	switch {
	case m.OdometerAtPickup != nil && m.OdometerAtDestination != nil:
		return miles < *m.OdometerAtDestination-*m.OdometerAtPickup || *m.OdometerAtDestination <= *m.OdometerAtPickup // then the readings are asked about
	case m.Charted != nil:
		return miles < *m.Charted
	}
	return true
}

// LackedRoom is how many letters a claim has for the service that the first
// hospital lacked.
func (b *Batch) LackedRoom() int { return b.noteRoom() - len(transferNote) }

// nearer says whether a person has named the facility the miles must stop at.
func (x *run) nearer(rule, who, src string) bool {
	n := x.t.NearestFacility
	switch {
	case n == nil:
		x.askTrip(AskNearer, rule, "A nearer facility could have given the care. "+who+" pays the miles only to that one. Add its name and its loaded miles to the trip.", src)
	case blank(n.Name) || n.LoadedMiles <= 0 || !signed(n.AnsweredBy, n.Basis, n.AnsweredOn, x.b.AsOf):
		x.askTrip(AskNearer, rule, "The nearer facility needs its name, its loaded miles, what they are based on, and who answered and when.", src)
	default:
		x.near = true
		return true
	}
	return false
}

// partA holds trips that a hospital or nursing facility has to pay for.
func (x *run) partA(o, d, rule string) {
	t := x.t
	x.inpatient(rule, "inpatient")
	if o != "N" && d != "N" {
		return
	}
	if t.SNFStay == nil || unknown(t.SNFStay.PartA) {
		x.hold(rule, "The record does not say whether Medicare Part A was covering the nursing facility stay. If it was, the facility may owe for this trip.", "snf")
		return
	}
	dialysis := strings.ContainsAny(o+d, "GJ")
	if no(t.SNFStay.PartA) || dialysis {
		return
	}
	switch e := t.SNFStay.Exclusion; {
	case e == "admission_day" && d == "N", e == "discharge_home" && o == "N" && (d == "R" || d == "E"), e == "excluded_hospital_service" && (o == "H" || d == "H"):
	default:
		x.hold(rule, "The patient was in a nursing facility stay covered by Part A. Record which exception lets this trip be billed to Part B, or bill the facility.", "snf")
	}
}

// inpatient holds a trip in the middle of a hospital stay.
func (x *run) inpatient(rule, src string) {
	t := x.t
	if s := t.InpatientStay; s != nil && s.Admitted != "" && t.DateOfService.After(s.Admitted) && (s.Discharged == "" || t.DateOfService.Before(s.Discharged)) {
		x.hold(rule, "The patient was a hospital inpatient that day. The hospital pays for ambulance trips between the admission and discharge days.", src)
	}
}

func routePair(m string) bool {
	return len(m) == 2 && strings.Contains("DEGHIJNPRS", m[:1]) && strings.Contains("DEGHIJNPRSXCFOUW", m[1:])
}

func (x *run) modifiers() {
	const rule = "modifiers"
	t := x.t
	if x.code == "" || x.payer == nil || (x.route == "" && !x.neverLoaded()) {
		return
	}
	why, ids := "", []string{"modifiers"}
	if x.neverLoaded() {
		x.mods, why, ids = []string{"QL"}, "QL takes the place of the origin and destination letters when the patient dies before loading.", []string{"death"}
	} else {
		x.mods, why = []string{x.route}, x.route+" says where the trip started and ended."
	}
	if x.denial && x.inst == nil { // a hospital says it for the whole claim, with a condition code
		x.mods = append(x.mods, "GY")
		why += " GY says that Medicare never covers the trip, and asks for its refusal."
		ids = append(ids, "gy")
	}
	if t.PatientsOnBoard < 1 {
		x.hold(rule, "The record does not say how many patients were on board.", "multiple-patients")
		return
	}
	if x.inst != nil {
		m, words := "QN", "the hospital's own ambulance"
		if x.inst.Arrangement == "arranged" {
			m, words = "QM", "an ambulance that works for the hospital"
		}
		x.mods = append(x.mods, m)
		why += " " + m + " says it was " + words + "."
		ids = append(ids, "institutional-codes")
	}
	if t.PatientsOnBoard > 1 && x.inst != nil && x.medicare() {
		x.note(rule, "More than one patient was on board. A hospital says that with value code 32, and not with GM.", "institutional-codes")
	} else if t.PatientsOnBoard > 1 {
		mark, known := x.marksShared(rule)
		if !known {
			return
		}
		if mark {
			x.mods = append(x.mods, "GM")
			why += " GM says more than one patient was on board."
			ids = append(ids, "multiple-patients")
		}
		switch {
		case x.texas() || x.texasPlan():
			ids = append(ids, "tx-handbook")
			if why := x.sharedWith(); why != "" {
				x.hold(rule, why, "tx-shared")
				return
			}
			who := x.payer.Name
			if x.texas() {
				who = "TMHP"
			}
			x.note(rule, "The claim note names the other patients on board. Confirm with "+who+" that it reads the note for that.", "tx-shared", "tx-file", "U17")
		case x.medicare():
			x.note(rule, "Send the Medicare contractor a list of everyone on board, with each Medicare number.", "multiple-patients")
		}
	}
	if (x.texas() || x.texasPlan()) && x.emerg {
		x.mods = append(x.mods, "ET")
		why += " ET marks an emergency for Texas Medicaid."
		ids = append(ids, "tx-handbook")
		if !x.texas() {
			ids = append(ids, "plan-modifiers", "U34")
		}
	}
	if dr := t.Draft; dr != nil && len(dr.Modifiers) > 0 && !same(dr.Modifiers, x.mods) {
		known := map[string]bool{"QL": true, "GM": true, "ET": true, "QM": true, "QN": true, "GY": x.denial}
		for _, m := range dr.Modifiers {
			if !routePair(m) && !known[m] {
				x.hold(rule, "Someone added modifier "+m+". Nothing in the record proves or disproves it, so a person must decide.", "modifiers")
				return
			}
		}
		x.fix(rule, "modifiers", strings.Join(dr.Modifiers, " "), strings.Join(x.mods, " "), why, ids...)
	}
	x.pass(rule, why)
}

// marksShared says whether this payer wants GM on a shared ride. known is false when
// nobody has asked it yet.
func (x *run) marksShared(rule string) (mark, known bool) {
	if x.medicare() || x.texas() || x.texasPlan() || x.outside() {
		return true, true
	}
	c := x.contract()
	switch {
	case c != nil && c.SharedRide == SharedGM:
		return true, true
	case c != nil && c.SharedRide == SharedNone:
		x.note(rule, "More than one patient was on board. "+x.payer.Name+" wants no mark for that, per "+c.Per(AskShared)+".", x.planSource())
		return false, true
	}
	x.askPlan(AskShared, rule, "More than one patient was on board. Whether "+x.payer.Name+" wants GM on such a claim is not on file. One answer settles its later shared rides too.", x.planSource())
	return false, false
}

// sharedWith puts the other patients on the claim note, or says what is missing.
func (x *run) sharedWith() string {
	t := x.t
	if len(t.OtherPatients) != t.PatientsOnBoard-1 {
		return fmt.Sprintf("Texas Medicaid wants the name and Medicaid number of every other patient on board, or that they are not a Medicaid client. The record says %d were on board and names %d others.", t.PatientsOnBoard, len(t.OtherPatients))
	}
	with := []string{}
	for _, o := range t.OtherPatients {
		number := MemberKey(o.MedicaidNumber)
		switch {
		case o.NotMedicaid && number == "":
			with = append(with, "NOT MEDICAID")
		case !o.NotMedicaid && !blank(o.Name) && digits9.MatchString(number):
			with = append(with, strings.Join(strings.Fields(o.Name), " ")+" "+number)
		default:
			return "Another patient on board needs a name and a nine-digit Medicaid number, or the answer that they are not a Medicaid client."
		}
	}
	note := "ALSO " + strings.Join(with, ", ")
	if x.extra != "" {
		note = x.extra + ". " + note
	}
	if room := x.noteRoom(); len(note) > room {
		why := fmt.Sprintf("The names and numbers of the other patients on board take %d characters, and Texas Medicaid reads only the first %d of a claim note.", len(note), tmhpNote)
		if len(note) <= paperNote {
			return why + " They fit on the paper form, so print this claim."
		}
		return why + " The paper form has room for " + fmt.Sprint(paperNote) + ". A person must file this one."
	}
	x.extra = note
	return ""
}

// Medicare's own limits. A claim over one is denied by its computer.
const mostMiles Quantity = 250_000

var mostTrips = map[string]int{"A0426": 2, "A0427": 2, "A0428": 2, "A0429": 2, "A0433": 1, "A0434": 2}

// tooManyTrips warns when the patient already had as many trips of this kind that
// day as Medicare pays without a look.
func (x *run) tooManyTrips(rule string) {
	limit := mostTrips[x.code]
	if !x.medicare() || limit == 0 {
		return
	}
	billed := map[string]bool{}
	for _, h := range x.earlier() {
		if h.Status != "rejected" && h.HCPCS == x.code && h.DateOfService == x.t.DateOfService && MemberKey(h.MemberID) == MemberKey(x.payer.MemberID) && (h.AgencyID != x.t.AgencyID || h.TripID != x.t.TripID) {
			billed[h.AgencyID+"|"+h.TripID] = true
		}
	}
	if len(billed) >= limit {
		x.note(rule, fmt.Sprintf("Medicare pays %d of %s for one patient on one day without a look, and %d went out already. Expect a denial, and keep the run reports for the appeal.", limit, x.code, len(billed)), "mue")
	}
}

func tenth(q Quantity) Quantity { return (q + 99) / 100 * 100 }

// MedicareMiles rounds the way the manual says: up to the next tenth below 100
// miles, up to the next whole mile from 100.
func MedicareMiles(q Quantity) Quantity {
	if q >= 100_000 {
		return (q + 999) / 1000 * 1000
	}
	return tenth(q)
}

// tooFast is a speed, in miles an hour, that no ambulance keeps up over a whole trip.
const tooFast = 100

// speed gives how fast the ambulance must have gone, and the minutes it took. The times
// are whole minutes, so each trip gets one more. It is 0 when a time is missing.
func (t *Trip) speed(miles Quantity) (mph, minutes int) {
	if !clock.MatchString(t.PickupTime) || !clock.MatchString(t.DropoffTime) {
		return 0, 0
	}
	at := func(s string) int {
		h, m, _ := strings.Cut(s, ":")
		hour, _ := strconv.Atoi(h)
		minute, _ := strconv.Atoi(m[:2])
		return hour*60 + minute
	}
	minutes = at(t.DropoffTime) - at(t.PickupTime)
	if minutes < 0 {
		minutes += 24 * 60 // past midnight
	}
	return int(int64(miles) * 60 / 1000 / int64(minutes+1)), minutes
}

func (x *run) mileage() {
	const rule = "mileage"
	t, m := x.t, x.t.Mileage
	if x.neverLoaded() && x.texas() {
		if m.ToPickup == nil || *m.ToPickup <= 0 || *m.ToPickup > 9_999_000 || *m.ToPickup%100 != 0 {
			x.hold(rule, "The patient died before loading. Texas Medicaid pays the miles from the ambulance's start to the pickup, and the record has no usable miles_to_pickup.", "tx-death")
			return
		}
		x.miles = *m.ToPickup
		x.pass(rule, x.miles.String()+" miles to the pickup, where the patient died.")
		return
	}
	if x.neverLoaded() {
		if d := t.Draft; d != nil && d.MileageUnits != nil && *d.MileageUnits > 0 {
			x.fix(rule, "mileage_units", d.MileageUnits.String(), "no mileage line", "The patient was never loaded, so there are no loaded miles.", "death", "loaded-mileage")
		}
		x.notNeeded(rule, "The patient was never loaded, so there are no miles to bill.")
		return
	}
	var miles Quantity
	how := ""
	switch {
	case m.OdometerAtPickup != nil && m.OdometerAtDestination != nil:
		if *m.OdometerAtDestination <= *m.OdometerAtPickup {
			x.hold(rule, "The odometer reading at the destination is not higher than the one at pickup.", "loaded-mileage")
			return
		}
		miles = *m.OdometerAtDestination - *m.OdometerAtPickup
		how = "The odometer shows " + miles.String() + " loaded miles"
		if m.Charted != nil && tenth(*m.Charted) != tenth(miles) {
			x.hold(rule, "The odometer shows "+miles.String()+" loaded miles, but the chart says "+m.Charted.String()+". Ask the crew which is right.", "loaded-mileage")
			return
		}
	case m.Charted != nil && *m.Charted > 0:
		miles, how = *m.Charted, "The chart shows "+m.Charted.String()+" loaded miles"
	default:
		x.hold(rule, "No loaded miles are recorded.", "loaded-mileage")
		return
	}
	if miles > 9_999_000 {
		x.hold(rule, "The loaded miles are too high to be right.", "loaded-mileage")
		return
	}
	if tol := x.a.MapTolerancePct; tol != nil && m.Mapped != nil && *m.Mapped > 0 {
		gap := miles - *m.Mapped
		if gap < 0 {
			gap = -gap
		}
		if int64(gap)*100 > int64(*m.Mapped)*int64(*tol) {
			x.hold(rule, fmt.Sprintf("%s, but the map shows %s. That is past the agency's own limit of %d%%.", how, m.Mapped, *tol), "loaded-mileage", "U08")
			return
		}
	}
	if mph, minutes := t.speed(miles); mph > tooFast {
		x.hold(rule, fmt.Sprintf("%s, and the trip took %d minutes, from %s to %s. That would be %d miles an hour, so the miles or one of the times is wrong. Look for a decimal point in the wrong place.", how, minutes, t.PickupTime, t.DropoffTime, mph), "loaded-mileage")
		return
	}
	if miles >= 1000 && t.samePlace() { // buildings of one campus share an address, and are close
		x.hold(rule, how+", and the pickup and the drop-off have the same address, "+t.Origin.Address.Street+". One of the addresses is wrong.", "loaded-mileage")
		return
	}
	x.whole = miles
	// A payer that comes after Medicare gets the same lines Medicare got, or its
	// claim would not add up.
	// TRICARE follows Medicare's manual for ambulance trips.
	asMedicare := x.medicare() || x.before(Medicare) || x.kind() == Tricare
	if near := t.NearestFacility; x.near || (x.before(Medicare) && !x.refusedRoute() && no(t.NearestAppropriate) && near != nil && near.LoadedMiles > 0 && signed(near.AnsweredBy, near.Basis, near.AnsweredOn, x.b.AsOf)) {
		if near.LoadedMiles >= miles {
			x.askTrip(AskNearer, rule, fmt.Sprintf("The nearer facility is entered as %s miles away, but the trip was %s miles. One of them is wrong.", near.LoadedMiles, miles), "loaded-mileage")
			return
		}
		x.past = MedicareMiles(miles) - MedicareMiles(near.LoadedMiles)
		if past := fmt.Sprintf("%s was nearer, says %s (%s). ", near.Name, near.AnsweredBy, near.Basis); x.billsPast() {
			x.note(rule, past+"The "+x.past.String()+" miles past it have a line of their own (A0888 with GY). Medicare refuses it and leaves the charge to the patient or the next payer.", "miles-past", "miles-past-supplier")
		} else {
			x.past = 0
			x.note(rule, past+fmt.Sprintf("The %s miles past it are not on this claim. Medicare leaves them to the patient. To bill them on a line of their own, give the agency a price for A0888.", miles-near.LoadedMiles), "miles-past")
		}
		how += ", and only the " + near.LoadedMiles.String() + " to " + near.Name + " count"
		miles = near.LoadedMiles
	}
	id := "mileage"
	if asMedicare {
		x.miles = MedicareMiles(miles)
		how += ", billed as " + x.miles.String()
		if x.before(Medicare) {
			how += ", the same as Medicare was billed"
		} else if x.kind() == Tricare {
			id = "tricare-pay"
		}
		how += "."
	} else {
		if miles%100 != 0 {
			x.hold(rule, how+". No confirmed rule says how this payer wants part of a tenth rounded.", "U09")
			return
		}
		x.miles, id = miles, "loaded-mileage"
		how += "."
		if x.texas() {
			id = "tx-handbook"
		}
	}
	if x.medicare() && !x.denial && x.miles > mostMiles {
		x.hold(rule, fmt.Sprintf("%s Medicare denies a line of more than %s miles by itself. Check the miles. If they are right, a person must file this trip.", how, mostMiles), "mue")
		return
	}
	if d := t.Draft; d != nil && d.MileageUnits != nil && *d.MileageUnits != x.miles {
		x.fix(rule, "mileage_units", d.MileageUnits.String(), x.miles.String(), how, id)
	}
	x.pass(rule, how)
}

func (x *run) bedConfined() bool {
	n := x.t.Necessity
	return yes(n.CannotGetUpAlone) && yes(n.CannotWalk) && yes(n.CannotSit)
}

func (x *run) necessity() {
	const rule = "medical_necessity"
	if x.code == "" {
		return
	}
	if x.neverLoaded() {
		x.notNeeded(rule, "The patient died before loading.")
		return
	}
	if x.code == noRideCode {
		x.pass(rule, "The chart shows the care that was given.")
		return
	}
	if x.denial {
		x.notNeeded(rule, "Medicare is billed only for its refusal.")
		return
	}
	if blank(x.t.Necessity.Reason) {
		x.hold(rule, "The chart does not say why another way of travelling was unsafe.", "necessity")
		return
	}
	x.pass(rule, "The chart says why other transport was unsafe: "+x.t.Necessity.Reason+".")
	if x.bedConfined() {
		x.pass(rule, "The patient met all three parts of bed-confined. "+x.t.Necessity.Reason+".")
	}
}

func (x *run) nonEmergency() bool { return x.code == "A0428" || x.code == "A0426" }

// ridesBefore gives how many days ago each ride of this patient was that was no
// emergency, this one first. It reads the claims already sent and the other trips of
// this batch. A ride written down twice counts once.
func (x *run) ridesBefore() []int {
	own := func(agency, trip string) bool { return agency == x.t.AgencyID && trip == x.t.TripID }
	when := func(t *Trip) string {
		return string(t.DateOfService) + "|" + t.PickupTime + "|" + t.Origin.Kind + "|" + t.Destination.Kind
	}
	days, seen := []int{0}, map[string]bool{when(x.t): true}
	for _, h := range x.earlier() {
		if MemberKey(h.MemberID) == MemberKey(x.payer.MemberID) && (h.HCPCS == "A0428" || h.HCPCS == "A0426") && !own(h.AgencyID, h.TripID) && !seen[h.AgencyID+"\x00"+h.TripID] {
			seen[h.AgencyID+"\x00"+h.TripID] = true
			if ago := Days(h.DateOfService, x.t.DateOfService); ago >= 0 {
				days = append(days, ago)
			}
		}
	}
	for _, t := range x.h.rides[MemberKey(x.payer.MemberID)] {
		if own(t.AgencyID, t.TripID) || seen[t.AgencyID+"\x00"+t.TripID] || seen[when(t)] {
			continue
		}
		seen[when(t)] = true
		if ago := Days(t.DateOfService, x.t.DateOfService); ago >= 0 {
			days = append(days, ago)
		}
	}
	return days
}

// isRepetitive uses the crew's word, and the trips on record can prove it on their
// own: three round trips in 10 days, or a round trip in each of three weeks.
func (x *run) isRepetitive() {
	if x.denial || !x.nonEmergency() || x.neverLoaded() || !(x.medicare() || x.planWantsRepeatPCS()) {
		return
	}
	in10, week := 0, [3]int{}
	for _, d := range x.ridesBefore() {
		if d < 10 {
			in10++
		}
		if d < 21 {
			week[d/7]++
		}
	}
	x.repet = yes(x.t.Call.Repetitive)
	if !x.repet && (in10 >= 6 || (week[0] >= 2 && week[1] >= 2 && week[2] >= 2)) {
		x.repet = true
		before := "not recorded"
		if no(x.t.Call.Repetitive) {
			before = "false"
		}
		rule, src := "authorization", "rsnat"
		if !x.medicare() {
			rule, src = "pcs", "ma-coverage"
		}
		x.fix(rule, "call.repetitive", before, "true", "The trips on record show a repeating schedule, so the repetitive trip rules apply.", src)
	}
}

// planWantsRepeatPCS says whether a plan's certification for repeating trips can
// run out. Medicare Advantage plans follow Medicare's coverage conditions, and
// any plan's contract may name its own number of days.
func (x *run) planWantsRepeatPCS() bool {
	c := x.contract()
	if x.outside() && (c == nil || c.PCSForNonEmergency == nil) {
		return true
	}
	return c != nil && yes(c.PCSForNonEmergency) && (x.kind() == MedicareAdvantage || c.PCSRepeatDays != nil)
}

// repeatPCS is how many days a certification for repeating trips is good for,
// and where that comes from.
func (x *run) repeatPCS() (int, []string) {
	if x.medicare() {
		return 60, []string{"pcs-repetitive"}
	}
	if c := x.contract(); c != nil && c.PCSRepeatDays != nil && *c.PCSRepeatDays > 0 {
		return *c.PCSRepeatDays, []string{x.planSource()}
	}
	return 60, []string{"pcs-repetitive", "ma-coverage", "U02"}
}

var certifierRoles = []string{"physician_assistant", "nurse_practitioner", "clinical_nurse_specialist", "registered_nurse", "licensed_practical_nurse", "social_worker", "case_manager", "discharge_planner"}

var always = true

func (x *run) certification() {
	const rule = "pcs"
	t, p := x.t, x.t.PCS
	if x.code == "" || x.payer == nil {
		return
	}
	if x.denial {
		x.notNeeded(rule, "Medicare is billed only for its refusal.")
		return
	}
	if !x.nonEmergency() || x.neverLoaded() {
		x.notNeeded(rule, "Certification applies to the non-emergency codes, A0426 and A0428. This trip is "+x.code+".")
		return
	}
	if !x.medicare() {
		if x.texas() {
			x.notNeeded(rule, "Texas Medicaid uses its own prior authorization for non-emergency trips.")
			return
		}
		if x.kind() == VA {
			x.notNeeded(rule, "VA decides about a non-emergency trip when it approves it.")
			return
		}
		c := x.contract()
		if x.texasPlan() && (c == nil || c.PCSForNonEmergency == nil) {
			x.notNeeded(rule, "A plan that runs Texas Medicaid approves the trip beforehand, and its approval takes the place of a certification.")
			return
		}
		if x.texasComp() && (c == nil || c.PCSForNonEmergency == nil) {
			x.notNeeded(rule, "Texas workers' compensation does not ask for a physician certification.")
			return
		}
		if x.outside() && (c == nil || c.PCSForNonEmergency == nil) {
			c = &Contract{Source: "Medicare's own rule, which holds for a plan without a contract", PCSForNonEmergency: &always}
		}
		if c == nil || c.PCSForNonEmergency == nil {
			x.askPlan(AskPCS, rule, "Whether "+x.payer.Name+" wants a physician certification for non-emergency trips is not on file. Enter it from the plan's contract.", x.planSource())
			return
		}
		if !*c.PCSForNonEmergency {
			x.notNeeded(rule, "The plan does not ask for one, per "+c.Per(AskPCS)+".")
			return
		}
	} else if unknown(t.Call.Repetitive) && !x.repet {
		x.hold(rule, "The record does not say whether this was a scheduled repeating trip. The two kinds have different certification rules.", "pcs-repetitive", "pcs-other")
		return
	}
	if !x.repet && no(t.Patient.UnderPhysicianCare) {
		x.notNeeded(rule, "The patient is not under the direct care of a physician, so no certification is needed.")
		return
	}
	if p == nil {
		x.noPCS(rule)
		return
	}
	if blank(p.SignerName) || p.SignedDate == "" {
		x.hold(rule, "The physician certification is not signed or not dated.", "pcs-who")
		return
	}
	if !yes(p.CertifiesNecessity) {
		x.hold(rule, "The certification does not say that other transport was unsafe for the patient.", "pcs-who")
		return
	}
	attending := p.SignerRole == "attending_physician"
	who := "The attending physician"
	days, repeatSrc := x.repeatPCS()
	if x.planWantsRepeatPCS() && !x.repet && unknown(t.Call.Repetitive) && Days(p.SignedDate, t.DateOfService) > days {
		x.hold(rule, fmt.Sprintf("The certification was signed %d days before the trip, and the record does not say whether this was a repeating trip. If it was, the limit is %d.", Days(p.SignedDate, t.DateOfService), days), repeatSrc...)
		return
	}
	if x.repet {
		if !attending {
			x.hold(rule, "Repeating trips need the attending physician's own signature. This one is signed by "+p.SignerName+", "+strings.ReplaceAll(p.SignerRole, "_", " ")+".", append(repeatSrc, "pcs-who")...)
			return
		}
		got := p.ObtainedDate
		if got == "" {
			got = p.SignedDate
		}
		if got.After(t.DateOfService) || p.SignedDate.After(t.DateOfService) {
			x.hold(rule, "For repeating trips the certification must be in hand before the trip. This one came after.", repeatSrc...)
			return
		}
		if age := Days(p.SignedDate, t.DateOfService); age > days {
			x.hold(rule, fmt.Sprintf("The certification was signed %d days before the trip. The limit is %d.", age, days), repeatSrc...)
			return
		}
		x.pcs = "PCS ON FILE " + p.SignedDate.Compact()
		x.pass(rule, fmt.Sprintf("The attending physician signed on %s, within %d days before the trip.", p.SignedDate, days))
		return
	}
	if !attending {
		role := strings.ReplaceAll(p.SignerRole, "_", " ")
		switch {
		case p.SignerEmployer == "ambulance_company":
			x.hold(rule, p.SignerName+" works for the ambulance company and may not sign the certification.", "pcs-who")
			return
		case x.crewLevel(p.SignerName) != "" && t.answered(SignerIsNotCrew, "", x.b.AsOf) == nil:
			x.askTrip(SignerIsNotCrew, rule, p.SignerName+" signed the certification, and a crew member on this trip has the same name. The crew may not sign it. If they are two people, record who confirmed that.", "pcs-who")
			return
		case !has(certifierRoles, p.SignerRole):
			x.hold(rule, "A "+role+" is not on the list of people who may sign the certification.", "pcs-who")
			return
		case p.SignerEmployer != "attending_physician" && p.SignerEmployer != "treating_facility":
			x.hold(rule, "The signer must work for the attending physician or for the facility the patient left. The record does not show that.", "pcs-who")
			return
		case !yes(p.KnowsPatient):
			x.hold(rule, "The record does not show that the signer knew the patient's condition first hand.", "pcs-who")
			return
		case !yes(p.PhysicianUnavailable):
			x.hold(rule, "A "+role+" signed. That is allowed only when the attending physician's signature could not be had, and the record does not say so.", "pcs-other")
			return
		}
		who = "A " + role + " who may sign"
	} else {
		late, ok := x.within48(p)
		if !ok {
			x.hold(rule, "The physician signed two days after the trip, and the times are missing. The limit is 48 hours, so add the drop-off and signing times.", "pcs-other")
			return
		}
		if late {
			x.hold(rule, "The physician signed more than 48 hours after the trip. A person must decide what the file supports.", "pcs-other")
			return
		}
	}
	if d := Days(t.DateOfService, p.SignedDate); d > 21 {
		x.hold(rule, fmt.Sprintf("The certification was signed %d days after the trip, past the 21 days allowed.", d), "pcs-other")
		return
	}
	if p.SignedDate.After(x.b.AsOf) {
		x.hold(rule, "The certification is dated in the future.", "pcs-who")
		return
	}
	x.pcs = "PCS ON FILE " + p.SignedDate.Compact()
	x.pass(rule, who+" signed on "+string(p.SignedDate)+".")
}

// within48 says whether the physician signed later than 48 hours after drop-off.
// ok is false when only clock times could settle it and they are missing.
func (x *run) within48(p *PCS) (late, ok bool) {
	d := Days(x.t.DateOfService, p.SignedDate)
	if d <= 1 {
		return false, true
	}
	a, okA := moment(x.t.DateOfService, x.t.DropoffTime)
	b, okB := moment(p.SignedDate, p.SignedTime)
	if okA && okB {
		return b.Sub(a) > 48*time.Hour, true
	}
	return d > 2, d > 2
}

func (x *run) noPCS(rule string) {
	t := x.t
	if x.repet {
		x.hold(rule, "Repeating trips need the attending physician's certification before the trip, and none is on file.", "pcs-repetitive")
		return
	}
	src := []string{"pcs-other"}
	if t.Patient.UnderPhysicianCare == nil || no(t.Patient.FacilityResident) {
		src = append(src, "U11")
	}
	waited := Days(t.DateOfService, x.b.AsOf)
	proof := ""
	for _, a := range t.PCSAttempts {
		if has([]string{"signed_return_receipt", "delivery_service_receipt"}, a.Proof) && !a.Date.Before(t.DateOfService) && Days(t.DateOfService, a.Date) <= 21 {
			proof = strings.ReplaceAll(a.Proof, "_", " ") + " from " + string(a.Date)
		}
	}
	switch {
	case waited <= 21:
		x.hold(rule, fmt.Sprintf("No certification is on file. Keep asking until %s. After that, proof that you asked is enough to file.", t.DateOfService.Add(21)), src...)
	case proof == "":
		x.hold(rule, "No certification is on file after 21 days, and there is no signed receipt to prove that you asked for it.", src...)
	default:
		x.pass(rule, "No certification came within 21 days. The file has proof that you asked: "+proof+".")
	}
}

var signerRelations = map[string]string{
	"legal_guardian": "legal guardian", "benefits_payee": "person who receives the patient's benefits",
	"arranges_care": "relative or other person who handles the patient's care or affairs", "care_agency": "agency or facility that also cared for the patient",
}
var facilityProofs = []string{"signed_trip_report", "admission_sheet", "medical_record", "facility_log", "other_internal_record"}

func (x *run) signature() {
	const rule = "signature"
	t, s := x.t, x.t.Signature
	if x.payer == nil {
		return
	}
	if !x.medicare() {
		x.note(rule, "Only Medicare's signature rule was confirmed, so this payer's own rule was not checked.", "U18")
		x.notNeeded(rule, "Medicare's signature rule does not apply to this payer.")
		return
	}
	if t.Outcome == DiedBeforeLoading || t.Outcome == DiedAfterLoading || (t.Patient.DeathDate != "" && !t.Patient.DeathDate.After(x.b.AsOf)) {
		x.notNeeded(rule, "The patient has died, so Medicare does not need a patient signature.")
		return
	}
	if s == nil {
		x.hold(rule, "No signature is on file for billing Medicare.", "signature")
		return
	}
	switch s.Kind {
	case "patient":
		switch {
		case s.SignedDate == "" || !yes(s.AuthorizesBilling):
			x.hold(rule, "The patient's form is not dated, or does not say that it lets the agency bill Medicare.", "signature")
		case s.SignedDate.Before(t.DateOfService) && yes(s.CoversLaterTrips):
			x.pass(rule, "The patient signed on "+string(s.SignedDate)+" a form that holds until the patient takes it back.")
			x.note(rule, "Keep the signed form. Medicare lets one statement on file cover later trips.", "signature-on-file")
		case s.SignedDate.Before(t.DateOfService):
			x.hold(rule, "The patient signed before this trip. That counts only when the form says that it covers later trips too. Read the form, and mark covers_later_trips if it does.", "signature", "signature-on-file")
		case s.SignedDate.After(x.b.AsOf):
			x.hold(rule, "The patient's signature is dated in the future.", "signature")
		default:
			x.pass(rule, "The patient signed on "+string(s.SignedDate)+".")
		}
	case "representative":
		rel, ok := signerRelations[s.Relationship]
		switch {
		case !ok:
			x.hold(rule, "The record does not show that "+s.SignerName+" is someone who may sign for the patient.", "signature")
		case blank(s.WhyPatientCouldNot):
			x.hold(rule, "Someone else signed, but the record does not say why the patient could not.", "signature")
		case blank(s.SignerName) || s.SignedDate == "" || !yes(s.AuthorizesBilling):
			x.hold(rule, "The representative's form has no name or date, or does not say that it lets the agency bill Medicare.", "signature")
		case s.SignedDate.Before(t.DateOfService) || s.SignedDate.After(x.b.AsOf):
			x.hold(rule, "The representative's signature is dated before the trip or in the future.", "signature")
		default:
			x.pass(rule, s.SignerName+", "+rel+", signed for the patient. Reason: "+s.WhyPatientCouldNot+".")
		}
	case "crew":
		x.crewSignature(rule, s)
	default:
		x.hold(rule, "The record does not say who signed: the patient, a representative or the crew.", "signature")
	}
}

func (x *run) crewSignature(rule string, s *Signature) {
	missing := []string{}
	if x.crewLevel(s.CrewMember) == "" || s.CrewStatementDate == "" {
		missing = append(missing, "a dated statement signed by a crew member on this trip")
	} else if s.CrewStatementDate != x.t.DateOfService && s.CrewStatementDate != x.t.DateOfService.Add(1) {
		missing = append(missing, "a crew statement written at the time of the trip")
	}
	if blank(s.WhyPatientCouldNot) {
		missing = append(missing, "why the patient could not sign")
	}
	if !yes(s.NobodyElseCouldSign) {
		missing = append(missing, "that nobody else was available or willing to sign")
	}
	if blank(s.ReceivingFacility) || s.ReceivedDate == "" || !clock.MatchString(s.ReceivedTime) {
		missing = append(missing, "the receiving facility and when the patient arrived")
	}
	switch {
	case s.FacilityProof == "facility_statement":
		if s.FacilityProofDate == "" || s.FacilityProofDate != s.ReceivedDate {
			missing = append(missing, "a facility statement signed when the patient arrived")
		}
	case has(facilityProofs, s.FacilityProof):
		if s.FacilityProofDate == "" || s.FacilityProofDate.After(x.b.AsOf) {
			missing = append(missing, "the date the facility's record was obtained")
		}
	default:
		missing = append(missing, "the facility's signed statement or one of its records, such as the admission sheet")
	}
	if len(missing) > 0 {
		x.hold(rule, "The crew signed for the patient. The file still needs "+strings.Join(missing, "; ")+".", "signature-crew")
		return
	}
	x.note(rule, "Keep the crew's statement and the facility's record for at least four years from the trip.", "signature-crew")
	x.pass(rule, "The patient could not sign ("+s.WhyPatientCouldNot+"). The crew statement and "+strings.ReplaceAll(s.FacilityProof, "_", " ")+" are on file.")
}

const nursingOwes = " When the nursing facility asked for the ride without one, bill the nursing facility."

func (x *run) authorization() {
	const rule = "authorization"
	t := x.t
	if x.code == "" || x.payer == nil {
		return
	}
	switch {
	case x.denial:
		x.notNeeded(rule, "Medicare is billed only for its refusal.")
	case x.medicare():
		if !x.repet || !x.nonEmergency() {
			x.notNeeded(rule, "Medicare asks for prior authorization only on scheduled, repeating, non-emergency trips.")
			return
		}
		a, bad := x.findAuth("medicare_rsnat")
		if a != nil {
			x.auth = a.Number
			x.pass(rule, "Medicare approved these trips. Tracking number "+a.Number+" goes on the claim.")
			return
		}
		known := -1 // this ride itself is on the list
		for _, d := range x.ridesBefore() {
			if d <= 30 {
				known++
			}
		}
		if t.RepetitiveBefore != nil && *t.RepetitiveBefore >= 0 && *t.RepetitiveBefore < 6 && known >= 6 {
			x.hold(rule, fmt.Sprintf("The record says that %d one-way trips came before this one, and the trips on record show %d in the last 30 days. Only the first six can go without authorization.", *t.RepetitiveBefore, known), "rsnat")
			return
		}
		if t.RepetitiveBefore != nil && *t.RepetitiveBefore >= 0 && *t.RepetitiveBefore < 6 {
			x.pass(rule, fmt.Sprintf("This is one-way trip %d of the first six, which can be billed without authorization.", *t.RepetitiveBefore+1))
			return
		}
		if bad == "" {
			bad = "No approved authorization is on file for this repeating trip."
			if t.RepetitiveBefore == nil {
				bad += " The record also does not say how many earlier trips there were. The first three round trips do not need one."
			}
		}
		x.hold(rule, bad+" Without it Medicare reviews the claim before paying.", "rsnat")
	case x.texas():
		if x.emerg {
			if x.a.Address.State != "TX" {
				x.hold(rule, "Texas Medicaid wants prior authorization from agencies outside Texas even for emergencies, with some exceptions.", "tx-handbook")
				return
			}
			x.notNeeded(rule, "Texas Medicaid does not ask for authorization for emergencies.")
			return
		}
		if yes(x.payer.QMBOnly) {
			x.notNeeded(rule, "The patient has only Qualified Medicare Beneficiary coverage, which needs no Medicaid authorization.")
			return
		}
		if first := x.medicarePaid(); first != "" && !yes(x.payer.StarPlus) {
			x.notNeeded(rule, first+" covered the trip, so Texas Medicaid is asked only for the deductible and coinsurance.")
			x.note(rule, "Texas Medicaid's handbook asks for its own authorization in case Medicare denies the trip. "+first+" did not. Mark star_plus on the coverage when the patient is in STAR+PLUS, which has its own rule.", "tx-dual", "U25")
			return
		}
		a, bad := x.findAuth("texas_medicaid")
		if a == nil {
			if bad == "" {
				bad = "Texas Medicaid needs a prior authorization number for a non-emergency trip, and none is on file."
			}
			if t.Origin.Kind == "skilled_nursing" {
				x.hold(rule, bad+nursingOwes, "tx-authorization", "tx-handbook", "tx-nursing")
				return
			}
			x.hold(rule, bad, "tx-authorization", "tx-handbook")
			return
		}
		if a.RequestedBy == "ambulance_company" || blank(a.RequestedBy) {
			x.hold(rule, "The record must show that the physician or facility asked for authorization "+a.Number+". The ambulance company may not ask for it.", "tx-authorization", "tx-handbook")
			return
		}
		x.auth = a.Number
		x.pass(rule, "Texas Medicaid approved the trip. Number "+a.Number+" goes on the claim.")
	case x.kind() == VA:
		x.authorizationVA(rule)
	case x.texasPlan():
		x.authorizationPlan(rule)
	case x.texasComp() && (x.contract() == nil || x.contract().AuthForNonEmergency == nil):
		a, _ := x.findAuth("plan")
		if a != nil {
			x.auth = a.Number
			x.pass(rule, x.payer.Name+" approved the trip. Number "+a.Number+" goes on the claim.")
			return
		}
		x.notNeeded(rule, "No rule was found by which Texas workers' compensation approves ambulance rides beforehand.")
		if !x.emerg {
			x.note(rule, "This was a planned ride. Ask "+x.payer.Name+" before the next one whether it wants to approve them. The state's list of care that needs approval names no ambulance.", "comp-approval", "U37")
		}
	default:
		if x.emerg {
			x.notNeeded(rule, "This was an emergency. Authorization is checked only for non-emergency trips.")
			if x.outside() {
				x.note(rule, x.payer.Name+" has to pay for an emergency whether or not the agency has a contract, and may not ask for authorization. It owes what Medicare would pay.", "ma-ambulance", "ma-no-contract")
			}
			return
		}
		a, bad := x.findAuth("plan")
		c := x.contract()
		if a != nil {
			x.auth = a.Number
			x.pass(rule, x.payer.Name+" approved the trip. Number "+a.Number+" goes on the claim.")
		} else if c == nil || c.AuthForNonEmergency == nil {
			x.askPlan(AskAuth, rule, "Whether "+x.payer.Name+" needs authorization for non-emergency trips is not on file. Enter it from the plan's contract.", x.planSource())
		} else if *c.AuthForNonEmergency {
			if bad == "" {
				bad = x.payer.Name + " needs authorization for this trip, and none is on file."
			}
			x.hold(rule, bad, x.planSource())
		} else {
			x.notNeeded(rule, "The plan does not ask for authorization, per "+c.Per(AskAuth)+".")
		}
	}
}

// medicarePaid names the Medicare payer that already covered every line, by
// paying it or by leaving it to a deductible, coinsurance or copay.
func (x *run) medicarePaid() string {
	for i := 0; i < x.at; i++ {
		p := x.ordered[i]
		if (p.Kind != Medicare && p.Kind != MedicareAdvantage) || p.Adjudication == nil || len(p.Adjudication.Lines) == 0 {
			continue
		}
		all := true
		for _, l := range p.Adjudication.Lines {
			covered := l.PaidCents > 0
			for _, a := range l.Adjustments {
				covered = covered || (a.Group == "PR" && has([]string{"1", "2", "3"}, a.Reason) && a.AmountCents > 0)
			}
			all = all && covered
		}
		if all {
			return p.Name
		}
	}
	return ""
}

func (x *run) duplicates() {
	const rule = "duplicate"
	if x.payer == nil || x.code == "" {
		return
	}
	route := x.route
	if len(x.mods) > 0 && x.mods[0] == "QL" {
		route = "QL"
	}
	x.tooManyTrips(rule)
	if x.texas() {
		for _, h := range x.earlier() { // on the claim of another trip of that day
			if h.Status != "rejected" && h.ClaimID != x.r.ClaimID && h.AgencyID == x.t.AgencyID && h.TripID == x.t.TripID && MemberKey(h.MemberID) == MemberKey(x.payer.MemberID) {
				x.hold(rule, "This trip was already sent on claim "+h.ClaimID+", which holds the trips of that day, and is marked "+h.Status+".", "duplicates")
				return
			}
		}
		x.r.texasDay = x.texasKey(*x.payer)
	}
	for _, h := range x.earlier() {
		if h.Status == "rejected" {
			continue // it never entered the payer's system
		}
		if h.ClaimID == x.r.ClaimID {
			x.hold(rule, "Claim "+h.ClaimID+" for this trip and payer was already sent and is marked "+h.Status+".", "duplicates")
			return
		}
		if MemberKey(h.MemberID) != MemberKey(x.payer.MemberID) || h.DateOfService != x.t.DateOfService || (h.AgencyID == x.t.AgencyID && h.TripID == x.t.TripID) {
			continue
		}
		if x.texas() {
			if h.AgencyID != x.t.AgencyID {
				continue // another agency bills its own trips
			}
			x.hold(rule, "Trip "+h.TripID+" carried the same patient that day and was already billed on claim "+h.ClaimID+". Texas Medicaid wants every trip of one day on one claim. Once it has decided that claim, send it again with both trips (add-trips).", "tx-one-claim")
			return
		}
		if h.HCPCS == x.code && (h.RouteModifier == route || h.RouteModifier == "") {
			if a := x.t.answered(SeparateTrips, h.TripID, x.b.AsOf); a != nil {
				x.note(rule, twoTrips(h.TripID, a), "duplicates")
				continue
			}
			x.ask(Ask{What: SeparateTrips, TripIDs: []string{x.t.TripID, h.TripID}}, rule, "Trip "+h.TripID+" on the same day has the same patient, service and route. Medicare denies exact copies, so confirm there were two trips.", "duplicates")
			return
		}
	}
	x.pass(rule, "No other claim matches this patient, day, service and route.")
}

func twoTrips(other string, a *Answer) string {
	return a.AnsweredBy + " confirmed on " + string(a.AnsweredOn) + " that this and trip " + other + " were two trips (" + a.Basis + "). The payer may still take the second for a copy, so keep both run reports ready."
}

// holdTwins catches two trips in the same batch that look like one.
func holdTwins(b *Batch, rep *Report) {
	if b.JoinTexasDays {
		joinDays(b, rep)
	}
	first := map[string][]int{}
	// Either trip's record may carry the answer.
	separate := func(i, j int) bool {
		a := apart(b, rep, i, j)
		if a != nil {
			for _, k := range []int{i, j} {
				other := rep.Results[i+j-k].TripID
				rep.Results[k].Notes = append(rep.Results[k].Notes, Note{"duplicate", twoTrips(other, a), Src("duplicates")})
			}
		}
		return a != nil
	}
	mark := func(i, j int) {
		r := &rep.Results[i]
		why, src := "Trip "+rep.Results[j].TripID+" in this batch has the same patient, day, service and route. Confirm there were two trips.", "duplicates"
		if r.Claim != nil && r.Claim.Payer.Kind == TexasMedicaid {
			why, src = "Trip "+rep.Results[j].TripID+" in this batch carried the same patient that day. Texas Medicaid wants every trip of one day on one claim, and this engine makes one claim for each trip.", "tx-one-claim"
		}
		ask := &Ask{What: SeparateTrips, TripIDs: []string{r.TripID, rep.Results[j].TripID}}
		if src == "tx-one-claim" {
			ask = nil
		}
		r.holdOn("duplicate", why, ask, src)
	}
	for i := range rep.Results {
		c := rep.Results[i].Claim
		if c == nil {
			continue
		}
		k := strings.Join([]string{c.Payer.MemberID, string(c.DateOfService), c.Lines[0].HCPCS, c.Lines[0].Route()}, "|")
		if c.Payer.Kind == TexasMedicaid {
			if b.JoinTexasDays {
				continue // already on one claim
			}
			k = rep.Results[i].texasDay
		}
		for _, j := range first[k] {
			if c.Payer.Kind != TexasMedicaid && separate(i, j) {
				continue
			}
			mark(i, j)
			if rep.Results[j].Status == Ready {
				mark(j, i)
			}
			break
		}
		first[k] = append(first[k], i)
	}
}

// MedicareDeadline is one calendar year after the trip, moved past weekends and
// Federal holidays.
func MedicareDeadline(dos Date) Date {
	t := dos.Time()
	last := time.Date(t.Year()+1, t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if t.Month() == time.February && t.Day() == 29 {
		last = time.Date(t.Year()+1, time.February, 28, 0, 0, 0, 0, time.UTC)
	}
	return nextWorkday(Date(last.Format(dayFormat)), federalHoliday)
}

func (x *run) deadline() {
	const rule = "filing_deadline"
	t, p := x.t, x.payer
	if p == nil || t.DateOfService == "" {
		return
	}
	start, startWord := t.DateOfService, "the trip"
	if x.at > 0 {
		start, startWord = x.answeredOn(&x.ordered[x.at-1])
	}
	var last Date
	limit, src := "", ""
	switch {
	case p.Kind == Medicare:
		last, limit, src = MedicareDeadline(t.DateOfService), "one calendar year after the trip", "deadline-medicare"
	case p.Kind == TexasMedicaid:
		if since := x.a.TexasMedicaidSince; x.at == 0 && since.After(start) {
			start, startWord = since, "the day the agency's enrollment was complete"
		}
		if x.at == 0 && p.AddedDate != "" && p.AddedDate.After(start) {
			start, startWord = p.AddedDate, "the day Medicaid was added"
		}
		last, limit, src = start.Add(95), "95 days after "+startWord, "deadline-tx-medicaid"
		if last.After(t.DateOfService.Add(365)) { // whoever answered before, and whenever Medicaid was added
			last, limit = t.DateOfService.Add(365), "365 days after the trip"
		}
		last = nextWorkday(last, texasHoliday)
		if outer := t.DateOfService.Add(365); x.a.Address.State != "TX" && x.b.AsOf.After(last) && !x.b.AsOf.After(outer) {
			last, limit = outer, "365 days after the trip, for an agency outside Texas"
			x.note(rule, "Texas Medicaid gives an agency outside Texas 365 days. It may not count one near the border as outside, so confirm that it does.", "tx-110-days")
		}
	case p.Kind == Tricare:
		last, limit, src = yearAfter(t.DateOfService), "one year after the trip", "tricare-deadline"
	case p.Kind == VA && (x.contract() == nil || x.contract().FilingLimitDays == nil):
		last, limit, src = x.deadlineVA()
	case x.outside() && (x.contract() == nil || x.contract().FilingLimitDays == nil):
		last, limit, src = t.DateOfService.Add(365), "365 days after the trip", "U36"
	case x.texasComp(): // no contract can change it
		last, limit, src = t.DateOfService.Add(95), "95 days after the trip", "comp-deadline"
	case x.texasPlan() && (x.contract() == nil || x.contract().FilingLimitDays == nil):
		if x.at == 0 && p.AddedDate != "" && p.AddedDate.After(start) {
			start, startWord = p.AddedDate, "the day Medicaid was added"
		}
		last, limit, src = start.Add(95), "95 days after "+startWord, "plan-claims"
		if last.After(t.DateOfService.Add(365)) {
			last, limit = t.DateOfService.Add(365), "365 days after the trip"
		}
	default:
		c := x.contract()
		switch {
		case c != nil && c.FilingLimitDays != nil && *c.FilingLimitDays > 0:
			last, limit, src = start.Add(*c.FilingLimitDays), fmt.Sprintf("%d days after %s, per %s", *c.FilingLimitDays, startWord, c.Per(AskDeadline)), x.planSource()
		case p.Kind == Commercial && yes(p.TexasRegulated):
			last, limit, src = start.Add(95), "95 days after "+startWord, "deadline-tx-plans"
		default:
			x.askPlan(AskDeadline, rule, "The filing limit for "+p.Name+" is not on file. Enter it from the plan's contract.", x.planSource())
			return
		}
	}
	if d, ok := x.b.Refile[t.TripID]; ok {
		last, limit = d, "the payer's last day for a corrected claim"
	}
	x.r.FilingDeadline = last
	left := Days(x.b.AsOf, last)
	if left < 0 {
		x.hold(rule, fmt.Sprintf("The filing deadline was %s, %s. That was %d days ago. A person must check whether an exception applies.", last, limit, -left), src)
		if p.Kind == VA {
			x.note(rule, "VA allows two years when the trip was for a service-connected condition. If that is proven, enter 730 days with its source under the payer's contract.", "va-two-years")
		}
		return
	}
	if left <= 30 {
		x.note(rule, fmt.Sprintf("Only %d days are left to file.", left), src)
	}
	x.pass(rule, fmt.Sprintf("File by %s, %s.", last, limit))
}

var reasonCode = map[string]string{"nearest_facility": "A", "preferred_physician": "B", "near_family": "C", "specialized_care": "D", "rehabilitation": "E"}

// patientPaid puts on the claim what the patient has already paid toward it. Medicaid's
// payment is the whole payment, so there the money goes back.
func (x *run) patientPaid(c *Claim) {
	const rule = "claim_data"
	n := x.t.PatientPaidCents
	switch kind := c.Payer.Kind; {
	case n == 0:
	case n < 0:
		x.hold(rule, "What the patient paid cannot be less than nothing. Correct the amount.", "edits")
	case kind == TexasMedicaid || kind == OtherMedicaid:
		x.note(rule, "The patient already paid "+money(n)+" for this trip. Medicaid's payment is the whole payment, so give the money back once Medicaid has paid.", "medicaid-in-full-any", "medicaid-in-full")
	case n > c.TotalCents:
		x.hold(rule, "The patient paid "+money(n)+", and the whole claim is "+money(c.TotalCents)+". Correct the amount, or put only this trip's part on it.", "edits")
	case c.Institutional != nil:
		x.note(rule, "The patient already paid "+money(n)+" for this trip. A hospital's claim has no place for that, so compare it with what the insurer leaves to the patient.", "patient-paid")
	default:
		c.PatientPaid = n
		x.note(rule, "The claim says that the patient already paid "+money(n)+". Compare it with what the insurer leaves to the patient, and give back the rest.", "patient-paid")
	}
}

// leastCents is what no ambulance charges for a ride or for a mile. A price below it was
// typed in dollars.
var leastCents = map[string]int64{"A0426": 5000, "A0427": 5000, "A0428": 5000, "A0429": 5000, "A0433": 5000, "A0434": 5000, "A0425": 100, "A0888": 100}

// claim builds the claim itself. It returns nil when anything it needs is missing.
func (x *run) claim() *Claim {
	const rule = "claim_data"
	t, a, p := x.t, x.a, x.payer
	if p == nil || x.code == "" || (len(x.mods) == 0 && x.code != noRideCode) {
		return nil
	}
	edit := func(why string) { x.hold(rule, why, "edits") }
	c := &Claim{ClaimID: x.r.ClaimID, AgencyID: t.AgencyID, TripID: t.TripID, TestData: x.b.TestData, DateOfService: t.DateOfService, FilingDeadline: x.r.FilingDeadline,
		Agency:      ClaimAgency{a.Name, a.NPI, strings.ReplaceAll(a.TaxID, "-", ""), a.Taxonomy, a.Address},
		Patient:     ClaimPerson{t.Patient.LastName, t.Patient.FirstName, t.Patient.MiddleName, t.Patient.BirthDate, t.Patient.DeathDate, t.Patient.Sex, t.Patient.Address},
		OtherPayers: []ClaimPayer{}, Authorization: x.auth, PCSNote: x.pcs, Note: x.extra, Accident: t.Accident}

	// Addresses
	address := func(what string, ad Address, src string) {
		if blank(ad.Street) || len(strings.TrimSpace(ad.City)) < 2 || !stateCode.MatchString(ad.State) || !digits59.MatchString(ad.Zip) {
			x.hold(rule, "The "+what+" address needs a street or description, city, two-letter state and ZIP code.", src)
		}
	}
	address("agency's", a.Address, "edits")
	if digits5.MatchString(a.Address.Zip) {
		edit("The agency's ZIP code needs all nine digits.")
	}
	if up := strings.ToUpper(strings.ReplaceAll(a.Address.Street, ".", "")); strings.Contains(up, "PO BOX") {
		x.hold(rule, "The agency's address must be a street address, not a PO box.", "office-ally")
	}
	address("patient's", t.Patient.Address, "edits")
	if blank(a.Name) {
		edit("The agency's name is missing.")
	}
	if !x.nobodyRides() {
		address("pickup", t.Origin.Address, "pickup-zip")
		address("drop-off", t.Destination.Address, "pickup-zip")
	} else {
		address("pickup", t.Origin.Address, "pickup-zip")
	}

	x.pickupZIP()

	// Diagnoses
	for _, d := range t.Diagnoses {
		clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(d), ".", ""))
		if !icd10.MatchString(clean) {
			x.hold(rule, "\""+d+"\" is not written like an ICD-10 code.", "diagnosis")
		} else {
			clean = x.diagnosis(clean)
		}
		if has(c.Diagnoses, clean) {
			x.fix(rule, "diagnoses", d, "removed", "The same code is listed twice.", "edits")
			continue
		}
		c.Diagnoses = append(c.Diagnoses, clean)
	}
	if len(c.Diagnoses) > 0 && externalCause(c.Diagnoses[0]) {
		if i := slices.IndexFunc(c.Diagnoses, func(d string) bool { return !externalCause(d) }); i > 0 {
			x.fix(rule, "diagnoses", c.Diagnoses[0], c.Diagnoses[i], "The code for how it happened may not come first, so the injury does.", "external-cause")
			first := c.Diagnoses[i]
			c.Diagnoses = append([]string{first}, slices.Delete(slices.Clone(c.Diagnoses), i, i+1)...)
		} else {
			x.hold(rule, "The only diagnosis, "+c.Diagnoses[0]+", says how it happened and not what was wrong with the patient. Add the injury or the symptom.", "external-cause")
		}
	}
	if len(c.Diagnoses) == 0 {
		x.hold(rule, "The trip has no diagnosis code. An electronic ambulance claim is refused without one.", "diagnosis")
	} else if len(c.Diagnoses) > 12 {
		edit("The trip has more than 12 diagnosis codes.")
	}
	x.emergencyCode(c)

	// Lines and money
	price := func(code string) int64 {
		v, ok := a.PricesCents[code]
		if !ok || v <= 0 {
			edit("The agency has no price for " + code + ".")
			return 0
		}
		if v > mostCents {
			edit("The agency's price for " + code + " is above " + money(mostCents) + ", so it was typed wrong.")
			return 0
		}
		if least := leastCents[code]; v < least {
			edit("The agency's price for " + code + " is " + money(v) + ". Prices are in cents, so 165000 is $1,650.00. This one looks like dollars.")
			return 0
		}
		return v
	}
	c.Lines = []ClaimLine{{HCPCS: x.code, Modifiers: x.mods, Units: 1000, ChargeCents: price(x.code)}}
	if x.miles > 0 {
		c.Lines = append(c.Lines, ClaimLine{HCPCS: "A0425", Modifiers: x.mods, Units: x.miles, ChargeCents: (price("A0425")*int64(x.miles) + 500) / 1000})
	}
	if x.past > 0 && x.miles > 0 {
		charge := int64(0)
		if _, set := x.firstMiles(); !set {
			charge = (price(pastCode)*int64(x.past) + 500) / 1000
		}
		c.Lines = append(c.Lines, ClaimLine{HCPCS: pastCode, Modifiers: append(slices.Clone(x.mods), "GY"), Units: x.past, ChargeCents: charge})
	}
	if first, set := x.firstMiles(); set && x.miles > 0 {
		if all := (price("A0425")*int64(first) + 500) / 1000; x.past > 0 {
			c.Lines[2].ChargeCents = max(0, all-c.Lines[1].ChargeCents)
		} else if x.miles == x.whole || x.miles == MedicareMiles(x.whole) {
			c.Lines[1].ChargeCents = all
		}
	}
	if x.code != noRideCode {
		c.Lines = append(c.Lines, x.extraLines(c.Lines[0].ChargeCents)...)
		c.Note = x.extra
	}
	for _, l := range c.Lines {
		c.TotalCents += l.ChargeCents
	}
	if x.medicare() && c.TotalCents > 9_999_999 {
		edit("The total charge is higher than Medicare's electronic claims accept.")
	}

	// Assignment and release
	s := t.Signature
	died := t.Outcome == DiedBeforeLoading || t.Outcome == DiedAfterLoading
	if s != nil && s.AssignsBenefits != nil {
		c.AssignsBenefit = *s.AssignsBenefits
	} else if x.medicare() && (died || s != nil) {
		c.AssignsBenefit = true // Medicare ambulance claims are always assigned
	} else if x.texas() && died {
		c.AssignsBenefit = true // Texas Medicaid pays nobody but the provider
	} else {
		edit("The record does not say whether the patient assigned the payment to the agency.")
	}
	if s != nil && no(s.ReleasesInformation) {
		edit("The patient did not agree to release information, so the claim cannot be sent.")
	} else if (s == nil || s.ReleasesInformation == nil) && !died {
		edit("The record does not say whether the patient agreed to release information for billing.")
	}
	c.ReleaseCode = "Y"
	if s == nil || !yes(s.ReleasesInformation) {
		c.ReleaseCode = "I"
	}
	c.AssignmentCode = "A"
	if p.Kind != Medicare && p.Kind != TexasMedicaid && p.Kind != OtherMedicaid && !x.outside() && !x.texasComp() {
		if a.AcceptsAssignment == nil {
			edit("The agency record does not say whether it accepts the plan's payment terms.")
		} else if !*a.AcceptsAssignment {
			c.AssignmentCode = "C"
		}
	}

	if ac := t.Accident; ac != nil {
		if !has([]string{"auto", "work", "other"}, ac.Kind) || ac.Date == "" || ac.Date.After(t.DateOfService) || (ac.Kind == "auto" && !stateCode.MatchString(ac.State)) {
			edit("The accident record needs its kind, its date and, for a car crash, the state.")
		}
	}

	if x.inst != nil {
		x.hospital(c)
	}

	// Payers
	for i := range x.ordered {
		cp := x.claimPayer(i)
		if i == x.at {
			c.Payer = cp
		} else {
			c.OtherPayers = append(c.OtherPayers, cp)
			x.checkPaid(cp, c.Lines)
		}
	}

	x.afterAnother(c)
	if x.texas() {
		x.texasFile(c)
	}
	if x.texasComp() {
		x.compFile(c)
	}

	// Ambulance details
	amb := Ambulance{Origin: t.Origin, Destination: t.Destination, Miles: x.miles, WeightLb: x.weight(), PatientsOnBoard: t.PatientsOnBoard, Transported: !x.nobodyRides(), Emergency: x.emerg, ConditionCodes: []string{}}
	if amb.Transported {
		amb.TransportCode = reasonCode[t.TransportReason]
		if no(t.NearestAppropriate) && t.TransportReason == "nearest_facility" { // whoever pays, the claim must not say so
			x.hold(rule, "The reason for this destination says it was the nearest facility, but the record also says a nearer one could have given the care.", "nearest")
		}
		if amb.TransportCode == "" {
			if yes(t.NearestAppropriate) && blank(t.TransportReason) && t.Destination.Kind != "residence" && t.Destination.Kind != "custodial_facility" {
				amb.TransportCode = "A"
			} else {
				x.hold(rule, "The claim needs a reason for this destination, such as nearest facility or specialized care, and the record does not give one.", "edits", "U15")
			}
		}
		n := t.Necessity
		for _, q := range []struct {
			on   bool
			code string
		}{{x.emerg, "06"}, {x.bedConfined(), "12"}, {yes(n.Stretcher), "04"}, {yes(n.Unconscious), "05"}, {yes(n.Restrained), "07"}, {yes(n.Bleeding), "08"}, {!blank(n.Reason), "09"}} {
			if q.on && len(amb.ConditionCodes) < 5 {
				amb.ConditionCodes = append(amb.ConditionCodes, q.code)
			}
		}
		sort.Strings(amb.ConditionCodes)
	}
	c.Ambulance = amb
	if s := t.InpatientStay; s != nil && s.Admitted != "" && !t.DateOfService.Before(s.Admitted) && (s.Discharged == "" || !t.DateOfService.After(s.Discharged)) {
		c.AdmittedOn = s.Admitted
	}
	x.patientPaid(c)
	x.pass(rule, "The claim has every field the electronic file needs. Total "+money(c.TotalCents)+".")
	return c
}

func (x *run) claimPayer(i int) ClaimPayer {
	const rule = "claim_data"
	p, pt := x.ordered[i], x.t.Patient
	cp := ClaimPayer{Position: []string{"P", "S", "T"}[i], Kind: p.Kind, Name: p.Name, OfficeAllyID: p.OfficeAllyID, MemberID: MemberKey(p.MemberID), GroupNumber: p.GroupNumber,
		Relationship: "18", Subscriber: ClaimPerson{pt.LastName, pt.FirstName, pt.MiddleName, pt.BirthDate, pt.DeathDate, pt.Sex, pt.Address}, Adjudication: p.Adjudication, BilledOn: x.silent(&p), PhoneDenial: x.deniedByPhone(&p), Phone: p.Phone, Address: p.Address, ClaimNumber: strings.TrimSpace(p.ClaimNumber)}
	if p.Kind == WorkersComp && p.Employer != nil {
		cp.Employer = p.Employer
	}
	if s := p.Subscriber; s != nil && s.Relationship != "18" {
		cp.Relationship = s.Relationship
		cp.Subscriber = ClaimPerson{LastName: s.LastName, FirstName: s.FirstName, BirthDate: s.BirthDate, Sex: s.Sex, Address: s.Address}
		if len(s.Relationship) != 2 || blank(s.LastName) || blank(s.FirstName) || s.BirthDate == "" || !has([]string{"M", "F", "U"}, s.Sex) || blank(s.Address.Street) || !digits59.MatchString(s.Address.Zip) || !stateCode.MatchString(s.Address.State) || len(s.Address.City) < 2 {
			x.hold(rule, "The details of the person who holds the "+p.Name+" policy are incomplete.", "edits")
		}
	}
	cp.FilingCode = p.FilingCode
	if cp.FilingCode == "" {
		cp.FilingCode = map[string]string{Medicare: "MB", TexasMedicaid: "MC", OtherMedicaid: "MC", WorkersComp: "WC", Commercial: "CI", VA: "VA", Tricare: "CH"}[p.Kind]
	}
	if cp.FilingCode != "" && !FilingCode(cp.FilingCode) {
		x.ask(Ask{What: AskFilingCode, PayerID: p.OfficeAllyID, PayerName: p.Name}, rule, "\""+cp.FilingCode+"\" is no claim filing code. Correct it for "+p.Name+".", "edits", "U14")
	}
	if cp.FilingCode == "" {
		x.ask(Ask{What: AskFilingCode, PayerID: p.OfficeAllyID, PayerName: p.Name}, rule, "The claim filing code for "+p.Name+" is not on file. The clearinghouse or plan can supply it.", "edits", "U14")
	} else if p.Kind == Medicare && x.inst != nil && i == x.at {
		cp.FilingCode = "MA" // the hospital side of Medicare, though Part B pays
	} else if p.Kind == Medicare && cp.FilingCode != "MB" {
		x.fix(rule, "claim_filing_code", cp.FilingCode, "MB", "Medicare Part B claims must use MB.", "edits")
		cp.FilingCode = "MB"
	}
	if len(p.OfficeAllyID) < 2 {
		x.hold(rule, "The Office Ally payer ID for "+p.Name+" is missing. Look it up on Office Ally's payer list.", "office-ally")
	}
	if p.Kind == VA {
		x.memberVA(&p, i == x.at)
	}
	if blank(p.Name) || blank(p.MemberID) && !(p.Kind == WorkersComp && yes(p.TexasRegulated)) {
		x.hold(rule, "A payer on this trip has no name or member ID.", "edits")
	} else if n := len(strings.TrimSpace(p.MemberID)); n == 1 {
		x.hold(rule, "The member ID for "+p.Name+" is one character long, and a claim file needs at least two.", "edits")
	}
	if p.Kind == Medicare && i > 0 {
		first := x.ordered[0].Kind
		switch {
		case first == AutoNoFault:
			cp.InsuranceType = "14"
		case first == WorkersComp:
			cp.InsuranceType = "15"
		case first == Liability:
			cp.InsuranceType = "47"
		case pt.MedicareBasis == "esrd":
			cp.InsuranceType = "13"
		case pt.MedicareBasis == "disability":
			cp.InsuranceType = "43"
		default:
			cp.InsuranceType = "12"
		}
	}
	return cp
}

var filingCodes = strings.Fields("11 12 13 14 15 16 17 AM BL CH CI DS FI HM LM MA MB MC OF TV VA WC ZZ")

// FilingCode says whether a claim file may carry this claim filing code.
func FilingCode(s string) bool { return has(filingCodes, s) }

// externalCause says whether a code tells how an injury came about (V00 to Y99).
func externalCause(d string) bool { return d != "" && d[0] >= 'V' && d[0] <= 'Y' }

// mostCents is the highest price that can be real, for one service or one mile.
const mostCents = 100_000_00

// texasFile says what Texas Medicaid's guide to claim files asks for and the
// record lacks.
func (x *run) texasFile(c *Claim) {
	const rule = "claim_data"
	short := []string{}
	for _, p := range []struct {
		what string
		at   Place
	}{{"pickup", x.t.Origin}, {"drop-off", x.t.Destination}} {
		if digits5.MatchString(p.at.Address.Zip) && (p.what == "pickup" || !x.nobodyRides()) {
			short = append(short, p.what)
		}
	}
	if len(short) > 0 {
		x.note(rule, "Texas Medicaid asks for the nine-digit ZIP code of the "+strings.Join(short, " and ")+". The record has five digits. The post office's website gives the other four.", "tx-file")
	}
	if blank(c.Agency.Taxonomy) {
		x.note(rule, "The agency's taxonomy code is not on file. Texas Medicaid denies a claim without it. Use the one it has on record for the agency.", "tx-file", "tx-comments")
	}
	if at := x.t.Destination; IsHospital(at.Kind) && !x.nobodyRides() {
		switch {
		case blank(at.NPI):
			x.note(rule, "Texas Medicaid asks for the hospital's NPI. Add it to the drop-off place.", "tx-hospital-npi")
		case !NPIValid(at.NPI):
			x.note(rule, "The hospital's NPI "+at.NPI+" fails its check digit, so it is left off the claim. Texas Medicaid asks for it.", "tx-hospital-npi", "npi")
		case len(onlyDigits(at.Address.Zip)) != 9:
			x.note(rule, "The hospital's NPI can go on the claim only with the hospital's nine-digit ZIP code.", "tx-hospital-npi")
		}
	}
	if yes(x.t.Necessity.Restrained) {
		x.note(rule, "The patient was restrained. Texas Medicaid wants the chart to say what kind of restraint, from when to when, and the patient's condition.", "tx-restraint")
	}
	for _, p := range c.OtherPayers {
		switch {
		case p.Adjudication == nil && p.PhoneDenial == nil:
		case p.Kind == MedicareAdvantage:
			x.note(rule, "Texas Medicaid wants "+p.Name+"'s explanation of benefits as an electronic attachment to this claim. Ask Office Ally how to send it. If this claim has to be corrected later, that one must go on paper.", "tx-file", "U31")
		case p.Kind != Medicare && !p.contact():
			x.note(rule, "Texas Medicaid wants "+p.Name+"'s phone number and address on this claim, because it was billed first. Add payer_phone and payer_address to the trip's coverage.", "tx-file")
		}
	}
}

// contact says whether a claim can carry the payer's phone number and address.
func (p ClaimPayer) contact() bool {
	return len(onlyDigits(p.Phone)) == 10 && p.Address.Whole()
}

// Whole says whether an address can go on a claim.
func (a *Address) Whole() bool {
	return a != nil && !blank(a.Street) && len(strings.TrimSpace(a.City)) > 1 && stateCode.MatchString(a.State) && digits59.MatchString(a.Zip)
}

func onlyDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

// reasonShape is what a claim adjustment reason code looks like.
var reasonShape = regexp.MustCompile(`^[0-9A-Z]{1,5}$`)

// checkPaid makes sure an earlier payer's answer adds up to what is billed now.
func (x *run) checkPaid(p ClaimPayer, lines []ClaimLine) {
	if p.Adjudication == nil || x.heldOn("mileage") || x.heldOn("level_of_service") {
		return // what is billed is not settled yet, so there is nothing to compare
	}
	const rule = "claim_data"
	if len(p.Adjudication.Lines) != len(lines) || p.Adjudication.Date == "" || p.Adjudication.Date.After(x.b.AsOf) {
		x.hold(rule, p.Name+"'s answer does not cover the same lines as this claim, or has no usable date.", "edits")
		return
	}
	if d := p.Adjudication.Dates; len(d) > 0 && (len(d) != len(lines) || slices.ContainsFunc(d, func(d Date) bool { return d == "" || d.After(x.b.AsOf) })) {
		x.hold(rule, p.Name+"'s answer has dates for its lines (line_dates), and they do not fit the lines.", "edits")
		return
	}
	for i, l := range p.Adjudication.Lines {
		sum, real := l.PaidCents, l.PaidCents <= 2*mostCents && l.PaidCents >= -2*mostCents
		for _, a := range l.Adjustments {
			real = real && a.AmountCents <= 2*mostCents && a.AmountCents >= -2*mostCents
			sum += a.AmountCents
			if !has([]string{"CO", "CR", "OA", "PI", "PR"}, a.Group) || !reasonShape.MatchString(a.Reason) {
				x.hold(rule, "An adjustment in "+p.Name+"'s answer has no usable group or reason code.", "edits")
			}
		}
		if l.HCPCS != lines[i].HCPCS {
			x.hold(rule, p.Name+" answered for "+l.HCPCS+", but this claim bills "+lines[i].HCPCS+".", "edits")
		} else if !real {
			x.hold(rule, "An amount in "+p.Name+"'s answer is too large to be right.", "edits")
		} else if all := (x.a.PricesCents["A0425"]*int64(x.whole) + 500) / 1000; sum != lines[i].ChargeCents && l.HCPCS == "A0425" && x.medicare() && MedicareMiles(x.whole) > x.miles && sum == all {
			near, rest := x.t.NearestFacility, MedicareMiles(x.whole)-x.miles
			x.hold(rule, fmt.Sprintf("%s was billed for all %s miles, and Medicare covers the %s to %s. Write its answer for the miles as two lines, one after the other: A0425 with %s of the charge, and A0888 with the other %s, for the %s miles past it. A person has to say how much of the payment and of each adjustment belongs to each.", p.Name, x.whole, x.miles, near.Name, money(lines[i].ChargeCents), money(all-lines[i].ChargeCents), rest), "miles-past", "miles-past-supplier")
		} else if sum != lines[i].ChargeCents {
			x.hold(rule, fmt.Sprintf("%s's payment and adjustments on %s add up to %s, but the charge is %s.", p.Name, l.HCPCS, money(sum), money(lines[i].ChargeCents)), "edits")
		}
	}
}
