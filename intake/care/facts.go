package care

import (
	"math/big"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/intake/nemsis"
)

const yes, no = "9923003", "9923001"

// ---- crew ----

var levels = map[string]string{"9925001": "aemt", "9925002": "aemt", "9925017": "aemt", "9925005": "emt", "9925015": "emt",
	"9925007": "paramedic", "9925019": "paramedic", "9925033": "paramedic", "9925035": "paramedic"}

func (b *builder) who(number string) (string, *Person) {
	for i := range b.a.Staff {
		for _, n := range b.a.Staff[i].Numbers {
			if n != "" && strings.EqualFold(n, number) {
				return b.a.Staff[i].Name, &b.a.Staff[i]
			}
		}
	}
	if number != "" {
		for _, n := range b.c.StaffNoted {
			if n == number {
				return "crew member " + number, nil
			}
		}
		b.c.StaffNoted = append(b.c.StaffNoted, number)
		// Claims compares the crew with whoever signed the certification, so the
		// name matters.
		b.ask("crew_unknown", "crew", b.c.Billable, nil, "Nobody on the agency's staff list has the number %s.", number)
		return "crew member " + number, nil
	}
	return "", nil
}

func (b *builder) crew() {
	t := &b.c.Trip
	t.Crew = []engine.CrewMember{}
	seen := map[string]bool{}
	for _, g := range b.groups("eCrew.CrewGroup", "eCrew.01") {
		id, lev := g.One("eCrew.01"), g.One("eCrew.02")
		if id == nil || seen[id.Text] {
			continue
		}
		seen[id.Text] = true
		name, p := b.who(id.Text)
		m := engine.CrewMember{Name: name, Level: "other"}
		code := ""
		if lev != nil {
			code = lev.Text
		} else if p != nil {
			code = p.Level
		}
		if l := levels[code]; l != "" {
			m.Level = l
		}
		b.note("crew", id, name)
		b.note("crew", lev, "")
		if p != nil && lev != nil && p.Level != "" && levels[p.Level] != m.Level && b.c.Billable {
			b.ask("crew_level_differs", "crew", true, lev, "%s is charted as %q, but the staff list says %q.", name, nemsis.Label("eCrew.02", lev.Text), nemsis.Label("eCrew.02", p.Level))
		}
		t.Crew = append(t.Crew, m)
	}
}

// groups returns the groups of a repeating section. Some old files leave the
// group element out, and then the elements stand by themselves.
func (b *builder) groups(group, first string) []*nemsis.Node {
	if g := b.r.All(group); len(g) > 0 {
		return g
	}
	var out []*nemsis.Node
	for _, n := range b.r.All(first) {
		out = append(out, &nemsis.Node{Name: group, Line: n.Line, Kids: []*nemsis.Node{n}})
	}
	return out
}

// ---- care ----

// als2 gives claims' fixed names for the procedures of ALS level 2.
var als2 = map[string]string{"450601000124103": "endotracheal_intubation", "232674004": "endotracheal_intubation", "241689008": "endotracheal_intubation", "232678001": "endotracheal_intubation", "232679009": "endotracheal_intubation", "16883004": "endotracheal_intubation",
	"250980009": "manual_defibrillation_cardioversion", "426220008": "manual_defibrillation_cardioversion", "18590009": "cardiac_pacing", "182705007": "chest_decompression",
	"430824005": "intraosseous_line", "116859006": "prehospital_blood_transfusion"}

// routes gives claims' names for the ways a medicine is given. NEMSIS says only
// "Intravenous", which claims counts as a push. See the README.
var routes = map[string]string{"9927023": "iv_push", "9927069": "iv_infusion", "9927021": "intraosseous", "9927015": "intramuscular", "9927035": "oral", "9927047": "sublingual", "9927009": "inhaled", "9927017": "intranasal"}

// theirs says whether this was done by somebody else, or not done at all. A
// value with a reason beside it, such as Refused, was not given.
func theirs(g *nemsis.Node, what, before, otherUnit string) bool {
	x := g.One(what)
	return x == nil || x.PN != "" || g.Get(before) == yes || g.Get(otherUnit) == yes
}

func named(n *nemsis.Node, kind string) (string, bool) {
	if l := nemsis.Label(n.Name, n.Text); l != n.Text {
		return l, true
	}
	return kind + " " + n.Text, false
}

func (b *builder) care() {
	t := &b.c.Trip
	c := &t.Care
	c.Procedures, c.Medications = []engine.Procedure{}, []engine.Medication{}
	for _, g := range b.r.All("eProcedures.ProcedureGroup") {
		if theirs(g, "eProcedures.03", "eProcedures.02", "eProcedures.15") {
			continue
		}
		x := g.One("eProcedures.03")
		name, known := named(x, "SNOMED")
		if a := als2[x.Text]; a != "" {
			name = a
			if g.Get("eProcedures.06") == no {
				b.ask("procedure_failed", "care.procedures", false, x, "%s is charted as not successful.", nemsis.Label(x.Name, x.Text))
			}
		} else if !known {
			b.ask("procedure_unnamed", "care.procedures", false, x, "Procedure code %s is not on the short list of names. It goes on as a number.", x.Text)
		}
		by, _ := b.who(g.Get("eProcedures.09"))
		b.note("care.procedures", x, "")
		c.Procedures = append(c.Procedures, engine.Procedure{Name: name, DoneBy: by})
	}
	for _, g := range b.r.All("eMedications.MedicationGroup") {
		if theirs(g, "eMedications.03", "eMedications.02", "eMedications.13") {
			continue
		}
		x := g.One("eMedications.03")
		name, _ := named(x, "RxNorm")
		if d := x.Attr["Description"]; d != "" && strings.HasPrefix(name, "RxNorm ") {
			name = d
		}
		route := ""
		if r := g.One("eMedications.04"); r != nil {
			if route = routes[r.Text]; route == "" {
				route = strings.ToLower(nemsis.Label(r.Name, r.Text))
			}
			unit := g.Get("eMedications.06")
			if route == "iv_push" && strings.Contains(nemsis.Label("eMedications.06", unit), "/") && perTime(nemsis.Label("eMedications.06", unit)) {
				route = "iv_infusion" // a dose per minute or per hour is a drip
			}
			b.note("care.medications", r, "")
		}
		by, _ := b.who(g.Get("eMedications.09"))
		b.note("care.medications", x, "")
		c.Medications = append(c.Medications, engine.Medication{Name: name, Route: route, Administrations: 1, DoneBy: by})
	}
	b.assessment()
	for _, n := range b.r.All("ePayment.42") {
		if n.Text != "" && c.SpecialtyCare == nil {
			c.SpecialtyCare = &engine.SpecialtyCare{Provider: nemsis.Label(n.Name, n.Text)}
			b.note("care.specialty_care", n, "")
		}
	}
	if n := b.r.One("eDispatch.01"); n != nil && len(b.a.ALSCalls) > 0 {
		b.note("call.als_assessment_needed_by_call", n, "the agency's own list of calls that need ALS")
		t.Call.ALSAssessmentNeededByCall = ptr(in(n.Text, b.a.ALSCalls...))
	}
}

func perTime(unit string) bool {
	u := strings.ToLower(unit)
	return strings.Contains(u, "/min") || strings.Contains(u, "/hr") || strings.Contains(u, "per minute") || strings.Contains(u, "per hour") || strings.Contains(u, "/hour")
}

// assessment finds the paramedic who assessed the patient on an emergency.
func (b *builder) assessment() {
	t := &b.c.Trip
	said := b.r.One("ePayment.49")
	if !b.c.Emergency || said != nil && said.Text == no {
		return
	}
	var medic, primary string
	var at *nemsis.Node
	for _, g := range b.r.All("eCrew.CrewGroup") {
		lev := g.Get("eCrew.02")
		if levels[lev] != "paramedic" {
			continue
		}
		name, _ := b.who(g.Get("eCrew.01"))
		if medic == "" {
			medic, at = name, g.One("eCrew.01")
		}
		for _, r := range g.Values("eCrew.03") {
			if primary == "" && in(r, "2403011", "2403013", "2403007", "2403009") {
				primary, at = name, g.One("eCrew.01")
			}
		}
	}
	if medic == "" {
		return
	}
	examined := false
	for _, g := range []string{"eExam.AssessmentGroup", "eVitals.VitalGroup"} {
		for _, x := range b.r.All(g) {
			examined = examined || holds(x)
		}
	}
	switch {
	case primary == "" && len(b.r.Values("eCrew.03")) > 0 && said == nil:
		b.ask("who_assessed", "care.als_assessment_by", false, at, "%s is a paramedic, but the report lists no care role for that person. Who assessed the patient?", medic)
	case said != nil || examined:
		if primary != "" {
			medic = primary
		}
		b.note("care.als_assessment_by", at, medic)
		b.note("care.als_assessment_by", said, "")
		t.Care.ALSAssessmentBy = medic
	}
}

// holds says whether a group has a real value, and not only reasons for blanks.
func holds(n *nemsis.Node) bool {
	for _, k := range n.Kids {
		if k.Text != "" && !strings.HasSuffix(k.Name, ".01") || holds(k) { // .01 of a group is its time
			return true
		}
	}
	return false
}

// ---- places ----

// NursingHome is all a report can say about a building that may or may not be a
// skilled nursing facility.
const NursingHome = "nursing home"

var destinations = map[string]string{"4221001": "residence", "4221003": "hospital", "4221005": "hospital", "4221023": "hospital", "4221025": "dialysis_center", "4221027": "diagnostic_site", "4221007": "physician_office", "4221021": "physician_office",
	"4221029": "custodial_facility", "4221033": NursingHome, "4221011": NursingHome, "4221041": "skilled_nursing", "4221015": "transfer_point", "4221017": "transfer_point"}

func pickupKind(code string) string {
	switch {
	case strings.HasPrefix(code, "Y92.23"):
		return "hospital"
	case strings.HasPrefix(code, "Y92.12"):
		return NursingHome
	case code == "Y92.531":
		return "physician_office"
	case code == "Y92.1", strings.HasPrefix(code, "Y92.10"), strings.HasPrefix(code, "Y92.11"), strings.HasPrefix(code, "Y92.19"):
		return "custodial_facility"
	case strings.HasPrefix(code, "Y92.0"):
		return "residence"
	}
	return ""
}

// PlaceKey is how a place is known when no list names it.
func PlaceKey(name, zip string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " ")) + "|" + zip[:min(5, len(zip))]
}

func (b *builder) listed(name, code, zip string) *Place {
	for i := range b.a.Places {
		p := &b.a.Places[i]
		if code != "" && in(code, p.Codes...) || name != "" && PlaceKey(p.Name, p.Address.Zip) == PlaceKey(name, zip) {
			return p
		}
	}
	return nil
}

var careWords = []string{"dialysis", "hospital", "medical center", "med ctr", "rehab", "nursing", "clinic", "health", "kidney", "renal", "care center", "hospice", "surgery", "imaging", "assisted living", "manor", "er ", "emergency"}

func (b *builder) places() {
	t := &b.c.Trip
	x := &t.Origin
	x.Name = b.text("origin.name", "eScene.13")
	x.Address = b.address(b.r, "origin.address", "eScene.15", "eScene.17", "eScene.18", "eScene.19")
	x.Kind = "scene"
	kind := b.r.One("eScene.09")
	settled := false
	if kind != nil {
		if k := pickupKind(kind.Text); k != "" {
			b.note("origin.kind", kind, "")
			x.Kind, settled = k, true
		}
	}
	b.settle(x, "origin", "eScene.10", settled, kind)
	y := &t.Destination
	y.Name = b.text("destination.name", "eDisposition.01")
	y.Address = b.address(b.r, "destination.address", "eDisposition.03", "eDisposition.04", "eDisposition.05", "eDisposition.07")
	to := b.r.One("eDisposition.21")
	settled = false
	if to != nil {
		if y.Kind = destinations[to.Text]; y.Kind != "" {
			settled = true
		} else {
			y.Kind = strings.ToLower(nemsis.Label(to.Name, to.Text))
		}
		b.note("destination.kind", to, "")
	}
	b.settle(y, "destination", "eDisposition.02", settled, to)
	for _, p := range []*engine.Place{x, y} {
		if p.Kind == "residence" {
			if h := t.Patient.Address; h.Street != "" && p.Address.Street != "" {
				p.IsPatientsHome = ptr(strings.EqualFold(p.Address.Street, h.Street) && (p.Address.Zip == h.Zip || p.Address.Zip == "" || h.Zip == ""))
			}
			if p.Name == "" {
				p.Name = "Residence"
			}
		}
	}
	reasons := map[string]string{"A": "nearest_facility", "B": "preferred_physician", "C": "near_family", "D": "specialized_care", "E": "rehabilitation"}
	why := b.r.One("ePayment.44")
	if why != nil && reasons[why.Text] != "" {
		b.note("transport_reason", why, "")
		t.TransportReason = reasons[why.Text]
	}
	if n := b.one("eDisposition.20", "4220001"); n != nil || t.TransportReason == "nearest_facility" {
		if n == nil {
			n = why
		}
		b.note("nearest_appropriate", n, "")
		t.NearestAppropriate = ptr(true)
	}
	if t.TransportReason == "" {
		for _, w := range [][2]string{{"4220021", "specialized_care"}, {"4220017", "preferred_physician"}, {"4220005", "near_family"}} {
			if n := b.one("eDisposition.20", w[0]); n != nil {
				b.note("transport_reason", n, "")
				t.TransportReason = w[1]
				break
			}
		}
	}
	if n := b.r.One("ePayment.48"); n != nil {
		b.note("miles_to_closest_hospital", n, "")
		b.c.NearestMi = n.Text
	}
}

// settle lets the agency's own list of places decide what a building is. When
// nothing does, a person is asked once, and the answer goes on that list.
func (b *builder) settle(p *engine.Place, field, codeElement string, settled bool, said *nemsis.Node) {
	code := b.r.One(codeElement)
	num := ""
	if code != nil {
		num = code.Text
	}
	if l := b.listed(p.Name, num, p.Address.Zip); l != nil {
		if p.Name == "" {
			b.note(field+".name", code, "from the agency's list of places")
			p.Name = l.Name
		}
		if p.Address.Street == "" && l.Address.Street != "" {
			p.Address = l.Address
		}
		if l.Kind != "" && l.Kind != NursingHome {
			if l.Kind != p.Kind {
				b.c.Sources[field+".kind"] = append(b.c.Sources[field+".kind"], Source{Element: "agency", Title: "The agency's list of places", Value: l.Kind})
			}
			p.Kind = l.Kind
			return
		}
		if l.Kind == NursingHome && !settled {
			p.Kind = NursingHome
		}
	}
	if !b.c.Billable || field == "destination" && b.c.Trip.Outcome != engine.Transported {
		return
	}
	health := false
	for _, w := range careWords {
		health = health || strings.Contains(strings.ToLower(p.Name)+" ", w)
	}
	switch {
	case p.Kind == NursingHome:
		b.ask("place_kind", field+".kind", true, said, "Is %s a skilled nursing facility, or a home that only looks after people? The report does not say.", or(p.Name, "the "+field))
	case !settled && field == "destination":
		b.ask("place_kind", field+".kind", true, said, "What kind of place is %s? The report says %q.", or(p.Name, "the destination"), or(p.Kind, "nothing"))
	case !settled && (health || said != nil && strings.HasPrefix(said.Text, "Y92.53")):
		b.ask("place_kind", field+".kind", true, said, "What kind of place is %s? The report does not say it clearly enough for a claim.", or(p.Name, "the pickup"))
	}
}

func or(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

// ---- miles ----

// thousandths reads a number without rounding it.
func thousandths(s string) (*engine.Quantity, bool) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok || r.Sign() < 0 || strings.ContainsAny(s, "eE/") {
		return nil, false
	}
	r.Mul(r, big.NewRat(1000, 1))
	n := new(big.Int).Quo(r.Num(), r.Denom())
	if !n.IsInt64() || n.Int64() > 9_999_999_000 {
		return nil, false
	}
	return ptr(engine.Quantity(n.Int64())), true
}

func (b *builder) miles() {
	m := &b.c.Trip.Mileage
	read := func(field, e string) (*engine.Quantity, *nemsis.Node) {
		n := b.r.One(e)
		if n == nil {
			return nil, nil
		}
		q, ok := thousandths(n.Text)
		if !ok {
			b.ask("miles", field, b.c.Billable, n, "%s reads %q.", nemsis.Title(e), n.Text)
			return nil, n
		}
		return q, n
	}
	from, f := read("mileage.odometer_at_pickup", "eResponse.20")
	to, t := read("mileage.odometer_at_destination", "eResponse.21")
	if !b.c.Billable || from == nil || to == nil {
		return
	}
	switch d := *to - *from; {
	case d < 0:
		b.ask("miles", "mileage", true, t, "The odometer went back, from %s at the scene to %s at the destination.", from, to)
	case d == 0 && *from == 0:
		b.ask("miles", "mileage", false, t, "Both odometer readings are 0.")
	case d > 500_000:
		b.ask("miles", "mileage", true, t, "The odometer readings make %s loaded miles.", d)
	default:
		b.note("mileage.odometer_at_pickup", f, "")
		b.note("mileage.odometer_at_destination", t, "")
		m.OdometerAtPickup, m.OdometerAtDestination = from, to
	}
}

// ---- why an ambulance ----

func (b *builder) need() {
	t := &b.c.Trip
	n := &t.Necessity
	set := func(p **bool, field string, x *nemsis.Node) {
		if x != nil {
			b.note("necessity."+field, x, "")
			*p = ptr(true)
		}
	}
	set(&n.CannotSit, "cannot_sit_in_chair", b.one("ePayment.41", "2641001"))
	set(&n.CannotGetUpAlone, "cannot_get_up_without_help", b.one("ePayment.41", "2641003"))
	set(&n.CannotWalk, "cannot_walk", b.one("ePayment.41", "2641005"))
	if x := b.r.One("eDisposition.13"); x != nil {
		b.note("necessity.moved_by_stretcher", x, "")
		n.Stretcher = ptr(b.one("eDisposition.13", "9909013") != nil)
	}
	if x := b.one("ePayment.47", "04"); x != nil && n.Stretcher != nil && !*n.Stretcher {
		b.ask("stretcher", "necessity.moved_by_stretcher", false, x, "The billing codes say the patient was moved by stretcher, but the report says %q.", nemsis.Label("eDisposition.13", b.r.Get("eDisposition.13")))
		n.Stretcher = nil
	} else {
		set(&n.Stretcher, "moved_by_stretcher", x)
	}
	set(&n.Unconscious, "unconscious_or_in_shock", b.one("eVitals.26", "3326007"))
	set(&n.Unconscious, "unconscious_or_in_shock", b.one("ePayment.47", "05"))
	set(&n.Restrained, "physically_restrained", b.one("ePayment.47", "07"))
	set(&n.Bleeding, "visible_bleeding", b.one("ePayment.47", "08"))
	for _, g := range b.r.All("eProcedures.ProcedureGroup") {
		if x := g.One("eProcedures.03"); x != nil && x.Text == "386423001" && x.PN == "" {
			set(&n.Restrained, "physically_restrained", x)
		}
	}
	for _, x := range b.r.All("ePayment.04") {
		if x.Text != "" {
			b.c.Reasons = append(b.c.Reasons, nemsis.Label(x.Name, x.Text))
			b.note("necessity.why_other_transport_unsafe", x, "")
		}
	}
	for _, e := range []string{"ePayment.46"} { // why a stretcher
		if x := b.r.One(e); x != nil {
			b.note("necessity.why_other_transport_unsafe", x, "")
			n.Reason = x.Text
		}
	}
	if len(b.c.Reasons) > 0 {
		n.Reason = strings.TrimSpace(strings.TrimSuffix(n.Reason, ".") + ". On the certification: " + strings.Join(b.c.Reasons, "; ") + ".")
		n.Reason = strings.TrimPrefix(n.Reason, ". ")
	}
	if !b.c.Emergency {
		place := func(k string) bool { return t.Origin.Kind == k || t.Destination.Kind == k }
		if t.Call.EmergencyLine != nil {
			t.Call.Repetitive = ptr(place("dialysis_center") || place("hospital_dialysis"))
		}
		if place("skilled_nursing") || place("custodial_facility") {
			t.Patient.FacilityResident = ptr(true)
		}
	}
	for _, e := range []string{"eSituation.11", "eSituation.12", "eHistory.08"} {
		for _, x := range b.r.All(e) {
			if (x.Text == "N18.6" || x.Text == "Z99.2") && t.Patient.ESRD == nil {
				b.note("patient.esrd", x, "")
				t.Patient.ESRD = ptr(true)
			}
		}
	}
}

func (b *builder) diagnoses() {
	t := &b.c.Trip
	seen := map[string]bool{}
	for _, e := range []string{"eSituation.11", "eSituation.12", "eSituation.09", "eSituation.10"} {
		for _, x := range b.r.All(e) {
			code := strings.ToUpper(strings.TrimSpace(x.Text))
			if code == "" || x.PN != "" || seen[code] || len(t.Diagnoses) == 12 {
				continue
			}
			seen[code] = true
			b.note("diagnoses", x, "")
			t.Diagnoses = append(t.Diagnoses, code)
		}
	}
}

// accident reads the cause of an injury. V-codes for people in or hit by a
// motor vehicle on a public road make it an auto accident.
func (b *builder) accident() {
	t := &b.c.Trip
	if t.DateOfService == "" {
		return
	}
	day := t.DateOfService
	if at, n := b.when("eSituation.01"); !at.IsZero() && !engine.Date(at.Format(time.DateOnly)).After(day) {
		day = engine.Date(at.Format(time.DateOnly))
		b.note("accident.date", n, "")
	}
	if b.r.Get("eSituation.02") == "9922001" {
		return
	}
	work := b.one("eSituation.14", "9922005")
	var auto *nemsis.Node
	for _, x := range b.r.All("eInjury.01") {
		if c := strings.ToUpper(x.Text); len(c) > 2 && c[0] == 'V' && (c >= "V30" && c < "V80" || len(c) > 4 && (strings.HasPrefix(c, "V03.1") || strings.HasPrefix(c, "V13.4") || strings.HasPrefix(c, "V23.4") || strings.HasPrefix(c, "V87") || strings.HasPrefix(c, "V89.2"))) && auto == nil {
			auto = x
		}
	}
	switch {
	case work != nil:
		b.note("accident.kind", work, "")
		t.Accident = &engine.Accident{Kind: "work", Date: day}
	case auto != nil:
		b.note("accident.kind", auto, "")
		t.Accident = &engine.Accident{Kind: "auto", Date: day, State: t.Origin.Address.State}
	default:
		delete(b.c.Sources, "accident.date")
	}
}

// ---- insurance ----

func (b *builder) payerKind(g *nemsis.Node, name string) string {
	low := strings.ToLower(name)
	medicaid := func() string {
		if s := b.c.Trip.Patient.Address.State; strings.Contains(low, "texas") || strings.Contains(low, "tmhp") || s == "TX" || s == "" && b.a.State == "TX" {
			return "texas_medicaid"
		}
		return "other_medicaid"
	}
	switch code := g.Get("ePayment.57"); code {
	case "MA", "MB":
		return "medicare"
	case "16":
		return "medicare_advantage"
	case "MC":
		return medicaid()
	case "WC":
		return "workers_comp"
	case "AM":
		return "auto_no_fault"
	case "LM":
		return "liability"
	case "VA":
		return "va"
	case "CH":
		return "tricare"
	case "CI", "BL", "HM", "12", "13", "14", "15":
		return "commercial"
	case "":
	default:
		return ""
	}
	switch {
	case low == "medicare", low == "medicare part b", strings.HasPrefix(low, "novitas"), strings.HasPrefix(low, "palmetto"):
		return "medicare"
	case strings.Contains(low, "medicare") && strings.Contains(low, "advantage"):
		return "medicare_advantage"
	case strings.Contains(low, "medicaid"), strings.Contains(low, "tmhp"):
		return medicaid()
	case strings.Contains(low, "tricare"), strings.Contains(low, "champus"):
		return "tricare"
	case strings.Contains(low, "veterans"):
		return "va"
	}
	return ""
}

func (b *builder) payers() {
	t := &b.c.Trip
	if n := b.r.One("ePayment.01"); n != nil {
		b.note("payment_method", n, "")
		b.c.Method = map[string]string{"2601005": "medicare", "2601003": "medicaid", "2601001": "insurance", "2601011": "self_pay", "2601021": "self_pay", "2601013": "workers_comp", "2601015": "facility", "2601017": "contract"}[n.Text]
	}
	rank := map[string]int{"2611003": 1, "2611005": 2, "2611007": 3}
	type entry struct {
		p engine.Payer
		r int
	}
	var list []entry
	first := 0
	for _, g := range b.r.All("ePayment.InsuranceGroup") {
		name, member := g.One("ePayment.10"), g.One("ePayment.18")
		if name == nil && member == nil {
			continue
		}
		p := engine.Payer{}
		if name != nil {
			b.note("payers", name, "")
			p.Name = name.Text
		}
		if member != nil {
			b.note("payers", member, "")
			p.MemberID = strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(member.Text, " ", ""), "-", ""))
		}
		p.GroupNumber = b.from(g, "payers", "ePayment.17")
		p.Kind = b.payerKind(g, p.Name)
		if x := g.One("ePayment.57"); x != nil {
			b.note("payers", x, "")
		}
		if p.Kind == "" {
			b.ask("payer_kind", "payers", false, or2(name, member), "What kind of insurance is %s?", or(p.Name, "the one with member number "+p.MemberID))
		}
		if p.Name == "" {
			b.ask("payer_name", "payers", false, member, "The report has member number %s but no name of the insurance.", p.MemberID)
		}
		if rel := g.One("ePayment.22"); rel != nil && rel.Text != "2622001" {
			code := map[string]string{"2622003": "01", "2622005": "19", "2622011": "20", "2622017": "21", "2622013": "53", "2622009": "40", "2622015": "39", "2622019": "G8"}[rel.Text]
			s := &engine.Subscriber{Relationship: code, LastName: b.from(g, "payers", "ePayment.19"), FirstName: b.from(g, "payers", "ePayment.20")}
			if d := engine.Date(g.Get("ePayment.60")); d.Valid() {
				s.BirthDate = d
			}
			b.note("payers", rel, "")
			p.Subscriber = s
		}
		r := rank[g.Get("ePayment.11")]
		if r == 0 {
			r = 4
		}
		if r == 1 {
			first++
		}
		list = append(list, entry{p, r})
	}
	if first > 1 {
		b.ask("two_first_payers", "payers", false, nil, "The report calls %d insurances primary.", first)
	}
	for r := 1; r <= 4; r++ {
		for _, e := range list {
			if e.r == r {
				t.Payers = append(t.Payers, e.p)
			}
		}
	}
	if n := b.r.One("ePayment.53"); n != nil {
		who := b.r.Get("ePayment.54")
		kind := "plan"
		for _, p := range t.Payers {
			if who == "" && len(t.Payers) == 1 || who != "" && strings.EqualFold(p.Name, who) {
				kind = map[string]string{"medicare": "medicare_rsnat", "texas_medicaid": "texas_medicaid"}[p.Kind]
				if kind == "" {
					kind = "plan"
				}
			}
		}
		b.note("authorizations", n, "")
		t.Authorizations = []engine.Authorization{{Kind: kind, Number: n.Text}} // the report does not say whether it was approved
	}
}

func or2(a, b *nemsis.Node) *nemsis.Node {
	if a != nil {
		return a
	}
	return b
}

// ---- papers ----

var roles = map[string]string{"2605001": "clinical_nurse_specialist", "2605003": "discharge_planner", "2605005": "attending_physician", "2605007": "physician_assistant",
	"2605009": "registered_nurse", "2605011": "nurse_practitioner", "2605013": "licensed_practical_nurse", "2605015": "case_manager", "2605017": "social_worker"}

func (b *builder) certificate() {
	have := b.r.One("ePayment.02")
	if have == nil || have.Text != "9922005" {
		return
	}
	p := &engine.PCS{CertifiesNecessity: ptr(true)}
	b.note("pcs", have, "")
	p.SignerName = strings.TrimSpace(b.text("pcs.signer_name", "ePayment.07") + " " + b.text("pcs.signer_name", "ePayment.06"))
	if r := b.r.One("ePayment.05"); r != nil {
		b.note("pcs.signer_role", r, "")
		p.SignerRole = roles[r.Text]
	}
	if d := b.r.One("ePayment.03"); d != nil {
		day := engine.Date(d.Text[:min(10, len(d.Text))])
		if at := b.clock(d); !at.IsZero() && !strings.Contains(d.Text, "T00:00:00") { // midnight stands for a day without a time
			day = engine.Date(at.Format(time.DateOnly))
		}
		if day.Valid() {
			b.note("pcs.signed_date", d, "")
			p.SignedDate = day
		}
	}
	// The report does not say who the signer works for, whether the signer knew
	// the patient, or when the paper arrived. Claims asks when it needs them.
	b.c.Trip.PCS = p
}

// relations puts the people who sign for a patient into the groups of the Medicare
// rule (42 CFR 424.36(b)). A relative counts as one who arranges the patient's care,
// and somebody from another place of care as that place's representative. A friend, a
// police officer and "other" stay open, so claims asks.
var relations = map[string]string{"4514019": "legal_guardian", "4514039": "arranges_care",
	"4514001": "arranges_care", "4514003": "arranges_care", "4514005": "arranges_care", "4514009": "arranges_care", "4514011": "arranges_care", "4514015": "arranges_care", "4514017": "arranges_care", "4514021": "arranges_care",
	"4514027": "arranges_care", "4514041": "arranges_care", "4514045": "arranges_care", "4514047": "arranges_care", "4514049": "arranges_care", "4514051": "arranges_care",
	"4514007": "care_agency", "4514025": "care_agency", "4514029": "care_agency", "4514031": "care_agency", "4514033": "care_agency", "4514037": "care_agency"}

// signature finds the paper that allows billing: the patient's own signature,
// somebody's who may sign for the patient, or the crew's statement that nobody could.
func (b *builder) signature() {
	t := &b.c.Trip
	signed := func(g *nemsis.Node) bool { return in(g.Get("eOther.15"), "4515031", "4515033", "4515027") }
	reason := func(g *nemsis.Node, code string) bool { return in(code, g.Values("eOther.13")...) }
	name := func(g *nemsis.Node) string {
		return strings.TrimSpace(g.Get("eOther.21") + " " + g.Get("eOther.20"))
	}
	day := func(g *nemsis.Node) (engine.Date, string) {
		if n := g.One("eOther.19"); n != nil {
			if at := b.clock(n); !at.IsZero() {
				return engine.Date(at.Format(time.DateOnly)), at.Format("15:04")
			}
		}
		return "", ""
	}
	groups := b.r.All("eOther.SignatureGroup")
	why := ""
	for _, g := range groups {
		if g.Get("eOther.12") == "4512015" && !signed(g) && g.Get("eOther.15") != "" {
			why = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(nemsis.Label("eOther.15", g.Get("eOther.15")), "Not Signed"), " "))
			why = strings.TrimSpace(strings.TrimLeft(why, "- "))
			b.note("signature.why_patient_could_not_sign", g.One("eOther.15"), "")
			break
		}
	}
	find := func(who ...string) *nemsis.Node {
		for _, g := range groups {
			if in(g.Get("eOther.12"), who...) && signed(g) && reason(g, "4513005") {
				return g
			}
		}
		return nil
	}
	paper := func(g *nemsis.Node, kind string) *engine.Signature {
		d, _ := day(g)
		b.note("signature", g.One("eOther.12"), "")
		b.note("signature", g.One("eOther.15"), "")
		return &engine.Signature{Kind: kind, SignerName: name(g), SignedDate: d, AuthorizesBilling: ptr(true), AssignsBenefits: ptr(b.a.FormAssigns), ReleasesInformation: ptr(b.a.FormReleases)}
	}
	if g := find("4512015"); g != nil {
		if g.Get("eOther.15") == "4515033" {
			b.ask("who_signed", "signature", true, g.One("eOther.15"), "The signature is entered as the patient's, but its status says somebody else signed. Who did?")
			return
		}
		t.Signature = paper(g, "patient")
		return
	}
	if g := find("4512017"); g != nil {
		s := paper(g, "representative")
		s.WhyPatientCouldNot = why
		if r := g.One("eOther.14"); r != nil {
			b.note("signature.relationship", r, "")
			s.Relationship = relations[r.Text]
		}
		t.Signature = s
		return
	}
	if g := find("4512001", "4512003"); g != nil {
		s := paper(g, "crew")
		s.CrewMember, s.CrewStatementDate, s.WhyPatientCouldNot = s.SignerName, s.SignedDate, why
		s.SignerName, s.SignedDate, s.AuthorizesBilling = "", "", nil
		s.ReceivingFacility = t.Destination.Name
		if at, n := b.when("eTimes.11"); !at.IsZero() {
			b.note("signature.received_date", n, "")
			s.ReceivedDate, s.ReceivedTime = engine.Date(at.Format(time.DateOnly)), at.Format("15:04")
		}
		for _, h := range groups { // the facility's own signature on the trip report
			if g := h.Get("eOther.12"); g == "4512005" && signed(h) && reason(h, "4513007") {
				b.note("signature.facility_proof", h.One("eOther.12"), "")
				s.FacilityProof = "signed_trip_report"
				s.FacilityProofDate, _ = day(h)
			}
		}
		// Whether nobody else could have signed is not in a report. Claims asks.
		t.Signature = s
	}
}

// ---- what the crew or its software had already coded ----

var hcpcs = map[string]string{"2650001": "A0426", "2650003": "A0427", "2650005": "A0433", "2650007": "A0428", "2650009": "A0429", "2650011": "A0430", "2650013": "A0432", "2650015": "A0434", "2650017": "A0431"}

func (b *builder) draft() {
	if n := b.r.One("ePayment.50"); n != nil && hcpcs[n.Text] != "" {
		b.note("draft.hcpcs", n, "")
		b.c.Trip.Draft = &engine.Draft{HCPCS: hcpcs[n.Text]}
	}
}

// Meanings are the facts an agency may keep in elements of its own.
var Meanings = map[string]string{
	"charted_miles":        "loaded miles as the crew wrote them",
	"standing_order":       "whether the trip is part of a repeating series: yes or no",
	"under_physician_care": "whether a physician looks after the patient: yes or no",
	"pcs_received_date":    "the day the certification arrived",
	"dispatch_trip_id":     "the trip_id our dispatch gave the call",
}

func (b *builder) custom() {
	t := &b.c.Trip
	for _, g := range b.r.All("eCustomResults.ResultsGroup") {
		id, v := g.Get("eCustomResults.02"), g.One("eCustomResults.01")
		if v == nil || v.Text == "" {
			continue
		}
		yesNo := func() *bool {
			switch strings.ToLower(v.Text) {
			case "yes", "y", "true", "1", yes, "9922005":
				return ptr(true)
			case "no", "n", "false", "0", no, "9922001":
				return ptr(false)
			}
			return nil
		}
		for meaning, element := range b.a.Custom {
			if element != id {
				continue
			}
			how := "the agency's own element " + id
			switch meaning {
			case "charted_miles":
				if q, ok := thousandths(v.Text); ok {
					t.Mileage.Charted = q
					b.note("mileage.charted_miles", v, how)
				} else {
					b.ask("miles", "mileage.charted_miles", false, v, "The loaded miles read %q.", v.Text)
				}
			case "standing_order":
				if y := yesNo(); y != nil {
					t.Call.Repetitive = y
					b.note("call.repetitive", v, how)
				}
			case "under_physician_care":
				if y := yesNo(); y != nil {
					t.Patient.UnderPhysicianCare = y
					b.note("patient.under_physician_care", v, how)
				}
			case "pcs_received_date":
				if d := engine.Date(v.Text[:min(10, len(v.Text))]); d.Valid() && t.PCS != nil {
					t.PCS.ObtainedDate = d
					b.note("pcs.obtained_date", v, how)
				}
			}
		}
	}
}

// used are the coded elements this program relies on.
var used = strings.Fields(`eResponse.05 eResponse.07 eResponse.23 eResponse.24 eDisposition.12 eDisposition.13 eDisposition.20 eDisposition.21 eDisposition.27 eDisposition.30
ePatient.13 ePatient.25 ePatient.16 eCrew.02 eMedications.02 eMedications.04 eProcedures.02 ePayment.01 ePayment.02 ePayment.04 ePayment.05 ePayment.11 ePayment.22 ePayment.41 ePayment.44 ePayment.47
ePayment.50 ePayment.57 eOther.12 eOther.13 eOther.14 eOther.15 eVitals.26 eArrest.03 eArrest.18`)

func (b *builder) checkCodes() {
	for _, e := range used {
		for _, n := range b.r.All(e) {
			if n.Text != "" && !nemsis.Known(e, n.Text) {
				b.ask("code_unknown", e, false, n, "%s has the code %q, which is not on the official list. It was left out.", nemsis.Title(e), n.Text)
			}
		}
	}
}
