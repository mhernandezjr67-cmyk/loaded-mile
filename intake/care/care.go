// Package care turns a patient care report from another charting product into a
// trip in the words of the claims part. Every fact keeps the element and the line
// it came from. A fact the report does not hold stays missing, so that claims or a
// person can ask for it, and nothing is guessed.
package care

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/intake/nemsis"
)

// Agency is what must be known about an agency to read its reports.
type Agency struct {
	AgencyID     string            `json:"agency_id"`
	Name         string            `json:"name"`
	State        string            `json:"state"`
	StateNumbers []string          `json:"state_numbers"` // dAgency.02 or dAgency.01, as its files say it
	TimeZone     string            `json:"time_zone"`
	Staff        []Person          `json:"staff,omitempty"`
	Places       []Place           `json:"places,omitempty"`
	ALSCalls     []string          `json:"als_calls,omitempty"`     // dispatch reasons its own protocol answers with ALS
	Custom       map[string]string `json:"custom,omitempty"`        // its product's own elements, by what they mean here
	FormAssigns  bool              `json:"form_assigns,omitempty"`  // its signature form assigns benefits
	FormReleases bool              `json:"form_releases,omitempty"` // its signature form releases information
}

// Person is one crew member, under every number the reports may use.
type Person struct {
	Numbers []string `json:"numbers"`
	Name    string   `json:"name"`
	Level   string   `json:"level,omitempty"` // NEMSIS code of the license
}

// Place is one hospital, nursing home or dialysis center the agency goes to.
type Place struct {
	Codes   []string       `json:"codes,omitempty"`
	Name    string         `json:"name"`
	Kind    string         `json:"kind"` // in the words of claims; "nursing home" when nobody said which sort
	Address engine.Address `json:"address"`
}

// Source says where in the file a fact came from.
type Source struct {
	Element string `json:"element"`
	Title   string `json:"title"`
	Value   string `json:"value"`
	Label   string `json:"label,omitempty"`
	Line    int    `json:"line"`
	How     string `json:"how,omitempty"` // when the fact is not the value itself
}

// Question is something in the report that a person must look at.
type Question struct {
	Code  string `json:"code"`
	Field string `json:"field,omitempty"`
	Text  string `json:"text"`
	Stops bool   `json:"stops"` // the trip may not go on until it is settled
	Line  int    `json:"line,omitempty"`
}

// Chart is one report in the words of claims, and what only billing needs.
type Chart struct {
	Trip       engine.Trip         `json:"trip"`
	Sources    map[string][]Source `json:"sources"`
	Questions  []Question          `json:"questions"`
	Report     string              `json:"report_number"`
	Run        string              `json:"run_number"`
	Incident   string              `json:"incident_number"`
	Unit       string              `json:"unit"`
	Phone      string              `json:"phone,omitempty"`
	Method     string              `json:"payment_method,omitempty"`
	Complaint  string              `json:"complaint,omitempty"`
	Words      string              `json:"narrative,omitempty"`
	Emergency  bool                `json:"emergency"`
	NoRide     string              `json:"why_nobody_was_carried,omitempty"`
	Billable   bool                `json:"billable"` // a patient was carried, or died after the unit was sent
	Reasons    []string            `json:"certified_reasons,omitempty"`
	NearestMi  string              `json:"miles_to_closest_hospital,omitempty"`
	StaffNoted []string            `json:"unknown_crew_numbers,omitempty"`
}

type builder struct {
	a    *Agency
	r    *nemsis.Node
	c    *Chart
	zone *time.Location
}

func ptr[T any](v T) *T { return &v }

func (b *builder) note(field string, n *nemsis.Node, how string) {
	if n == nil {
		return
	}
	s := Source{Element: n.Name, Title: nemsis.Title(n.Name), Value: n.Text, Line: n.Line, How: how}
	if l := nemsis.Label(n.Name, n.Text); l != n.Text {
		s.Label = l
	}
	b.c.Sources[field] = append(b.c.Sources[field], s)
}

// text takes the first value of an element for a field.
func (b *builder) text(field, element string) string { return b.from(b.r, field, element) }

func (b *builder) from(n *nemsis.Node, field, element string) string {
	x := n.One(element)
	if x == nil {
		return ""
	}
	b.note(field, x, "")
	return x.Text
}

func (b *builder) ask(code, field string, stops bool, n *nemsis.Node, format string, args ...any) {
	q := Question{Code: code, Field: field, Stops: stops, Text: fmt.Sprintf(format, args...)}
	if n != nil {
		q.Line = n.Line
	}
	for _, o := range b.c.Questions {
		if o.Code == q.Code && o.Text == q.Text {
			return
		}
	}
	b.c.Questions = append(b.c.Questions, q)
}

// one finds the first node with one of these codes.
func (b *builder) one(element string, codes ...string) *nemsis.Node {
	for _, n := range b.r.All(element) {
		for _, c := range codes {
			if n.Text == c {
				return n
			}
		}
	}
	return nil
}

func in(s string, list ...string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// when reads a NEMSIS time and gives it in the agency's own time zone. A time
// without an offset is taken as local, which is how old files write it.
func (b *builder) when(element string) (time.Time, *nemsis.Node) {
	n := b.r.One(element)
	if n == nil {
		return time.Time{}, nil
	}
	return b.clock(n), n
}

func (b *builder) clock(n *nemsis.Node) time.Time {
	if t, err := time.Parse(time.RFC3339, n.Text); err == nil {
		return t.In(b.zone)
	}
	for _, f := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(f, n.Text, b.zone); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ReadChart puts one report into the words of claims.
func ReadChart(a *Agency, tripID string, rep *nemsis.Report) (*Chart, error) {
	zone, err := time.LoadLocation(a.TimeZone)
	if err != nil || a.TimeZone == "" {
		return nil, fmt.Errorf("agency %s has no usable time zone (%q)", a.AgencyID, a.TimeZone)
	}
	b := &builder{a: a, r: rep.Root, zone: zone, c: &Chart{Sources: map[string][]Source{}, Questions: []Question{}, Report: rep.Number}}
	t := &b.c.Trip
	t.AgencyID, t.TripID = a.AgencyID, tripID
	t.Diagnoses, t.Payers = []string{}, []engine.Payer{}
	b.c.Run = b.text("run_number", "eResponse.04")
	b.c.Incident = b.text("incident_number", "eResponse.03")
	if b.c.Unit = b.text("unit", "eResponse.14"); b.c.Unit == "" {
		b.c.Unit = b.text("unit", "eResponse.13")
	}
	b.c.Complaint = b.text("complaint", "eSituation.04")
	b.c.Words = strings.TrimSpace(strings.Join(rep.Root.Values("eNarrative.01"), "\n\n"))
	b.call()
	b.outcome()
	b.times()
	b.patient()
	b.crew()
	b.care()
	b.places()
	b.miles()
	b.need()
	b.diagnoses()
	b.accident()
	b.payers()
	b.certificate()
	b.signature()
	b.draft()
	b.custom()
	b.checkCodes()
	sort.SliceStable(b.c.Questions, func(i, j int) bool { return b.c.Questions[i].Stops && !b.c.Questions[j].Stops })
	return b.c, nil
}

// ---- the call ----

func (b *builder) call() {
	t := &b.c.Trip
	t.Vehicle = "ground"
	if n := b.r.One("eResponse.07"); n != nil {
		b.note("vehicle", n, "")
		switch n.Text {
		case "2207011":
			t.Vehicle = "helicopter"
		case "2207013":
			t.Vehicle = "airplane"
		case "2207025":
			t.Vehicle = "wheelchair_van"
		}
	}
	kind := b.r.One("eResponse.05")
	mode := b.r.One("eResponse.23")
	booked := b.one("eResponse.24", "2224007")
	if kind == nil {
		return
	}
	b.c.Emergency = in(kind.Text, "2205001", "2205003", "2205009")
	b.note("call.emergency_line", kind, "")
	b.note("call.scheduled", kind, "")
	if b.c.Emergency {
		t.Call.EmergencyLine, t.Call.Scheduled = ptr(true), ptr(false)
		start, _ := b.when("eTimes.03")
		moving, went := b.when("eTimes.05")
		switch {
		case booked != nil:
			b.note("call.scheduled", booked, "")
			b.ask("emergency_but_booked", "call", true, booked, "The report calls this an emergency and also a scheduled response. Which was it?")
			t.Call.EmergencyLine, t.Call.Scheduled = nil, nil
		case !start.IsZero() && !moving.IsZero() && moving.Sub(start) > 15*time.Minute:
			b.ask("slow_start", "call.immediate_response", false, went, "The unit left %d minutes after it was sent. Was this an immediate response?", int(moving.Sub(start).Minutes()))
		case mode != nil:
			b.note("call.immediate_response", mode, "")
			t.Call.ImmediateResponse = ptr(true)
		}
		return
	}
	level := b.r.Get("ePayment.50")
	if mode != nil && in(mode.Text, "2223001", "2223007") || in(level, "2650003", "2650009") {
		// A transfer can be an emergency when it came in like a 911 call. The
		// report has no element that says so.
		b.ask("emergency_unclear", "call.emergency_line", false, kind, "The report asks for %q, but the unit answered as for an emergency. Did it come in as a 911 call or the like?", nemsis.Label(kind.Name, kind.Text))
		return
	}
	t.Call.EmergencyLine, t.Call.ImmediateResponse, t.Call.Scheduled = ptr(false), ptr(false), ptr(true)
	if mode != nil {
		b.note("call.immediate_response", mode, "")
	}
}

// ---- how it ended ----

func (b *builder) outcome() {
	t := &b.c.Trip
	no := func(n *nemsis.Node, why string) {
		b.note("outcome", n, "")
		t.Outcome, b.c.NoRide = engine.NoTransport, why
	}
	died := func(n *nemsis.Node) {
		// Only a try at resuscitation proves that the patient died after the unit
		// was sent. Otherwise a person must find out when death was pronounced.
		b.note("outcome", n, "")
		if tried := b.one("eArrest.03", "3003001", "3003003", "3003005"); tried != nil || n.Text == "4212019" {
			b.note("outcome", tried, "the crew tried to save the patient, so death came after the unit was sent")
			t.Outcome, b.c.Billable = engine.DiedBeforeLoading, true
			return
		}
		b.c.NoRide = "the patient died at the scene"
		b.ask("when_pronounced", "outcome", true, n, "The patient died at the scene and nobody tried to resuscitate. Was death pronounced before or after the unit was sent? The report does not say.")
	}
	dead := b.one("eArrest.18", "3018003")
	new, old := b.r.One("eDisposition.30"), b.r.One("eDisposition.12")
	contact := b.one("eDisposition.27", "4227003", "4227005", "4227007", "4227009", "4227011")
	switch {
	case new != nil && in(new.Text, "4230001", "4230003"):
		b.note("outcome", new, "")
		t.Outcome, b.c.Billable = engine.Transported, true
	case new != nil && dead != nil:
		died(dead)
	case new != nil && new.Text == "4230009":
		no(new, "the patient refused transport")
	case contact != nil:
		no(contact, "the call ended without a patient: "+nemsis.Label(contact.Name, contact.Text))
	case new != nil:
		no(new, "nobody was carried: "+nemsis.Label(new.Name, new.Text))
	case old != nil && in(old.Text, "4212033", "4212023"):
		b.note("outcome", old, "")
		t.Outcome, b.c.Billable = engine.Transported, true
	case old != nil && in(old.Text, "4212013", "4212017"):
		b.note("outcome", old, "")
		b.ask("body_carried", "outcome", true, old, "The patient was dead at the scene and was carried. When was death pronounced: before the unit was sent, before loading or after?")
	case old != nil && in(old.Text, "4212015", "4212019"):
		died(old)
	case old != nil:
		no(old, "nobody was carried: "+nemsis.Label(old.Name, old.Text))
	default:
		b.ask("outcome_missing", "outcome", true, nil, "The report does not say whether the patient was carried.")
	}
	if n := b.r.One("eDisposition.11"); n != nil {
		if q, err := whole(n.Text); err == nil {
			b.note("patients_on_board", n, "")
			t.PatientsOnBoard = q
		} else {
			b.ask("patients_on_board", "patients_on_board", false, n, "The number of patients on board reads %q.", n.Text)
		}
	}
	if n := b.r.One("eResponse.07"); n != nil && t.Outcome == engine.Transported && in(n.Text, "2207005", "2207007", "2207009", "2207021", "2207023", "2207027") {
		b.ask("unit_carries_nobody", "vehicle", true, n, "The report says the patient was carried, but the unit is listed as %q.", nemsis.Label(n.Name, n.Text))
	}
}

func whole(s string) (int, error) {
	n, ok := new(big.Int).SetString(s, 10)
	if !ok || !n.IsInt64() || n.Sign() < 0 || n.Int64() > 1_000_000 {
		return 0, fmt.Errorf("%q is not a whole number", s)
	}
	return int(n.Int64()), nil
}

// ---- times ----

func (b *builder) times() {
	t := &b.c.Trip
	left, l := b.when("eTimes.09")
	there, a := b.when("eTimes.11")
	if there.IsZero() {
		there, a = b.when("eTimes.10")
	}
	if !left.IsZero() {
		b.note("pickup_time", l, "")
		b.note("date_of_service", l, "the day the unit left with the patient")
		t.PickupTime, t.DateOfService = left.Format("15:04"), engine.Date(left.Format(time.DateOnly))
	}
	if !there.IsZero() {
		b.note("dropoff_time", a, "")
		t.DropoffTime = there.Format("15:04")
	}
	if t.DateOfService == "" {
		for _, e := range []string{"eTimes.07", "eTimes.06", "eTimes.05", "eTimes.03", "eTimes.14", "eTimes.01"} {
			if at, n := b.when(e); !at.IsZero() {
				b.note("date_of_service", n, "the report has no time of leaving the scene")
				t.DateOfService = engine.Date(at.Format(time.DateOnly))
				if t.Outcome == engine.Transported {
					b.ask("no_departure_time", "pickup_time", false, n, "The report has no time of leaving the scene, so the day of service comes from %q.", nemsis.Title(e))
				}
				break
			}
		}
	}
	if t.DateOfService == "" {
		b.ask("no_date", "date_of_service", true, nil, "The report has no usable time, so the day of service is not known.")
	}
	// A file that writes another offset than the agency's own clock had that day is
	// an hour off somewhere. UTC is no mistake: many products write it.
	for _, e := range []string{"eTimes.09", "eTimes.03"} {
		n := b.r.One(e)
		if n == nil {
			continue
		}
		at, err := time.Parse(time.RFC3339, n.Text)
		if err != nil {
			continue
		}
		_, wrote := at.Zone()
		_, own := at.In(b.zone).Zone()
		if wrote != own && wrote != 0 {
			moved := at.Format(time.DateOnly) != at.In(b.zone).Format(time.DateOnly)
			b.ask("time_offset", "date_of_service", moved, n, "The report writes its times with the offset %s, but the agency's clock had %s then. %s became %s.", at.Format("-07:00"), at.In(b.zone).Format("-07:00"), at.Format("2006-01-02 15:04"), at.In(b.zone).Format("2006-01-02 15:04"))
		}
		break
	}
	// The times of one trip only go forward.
	steps := []string{"eTimes.03", "eTimes.05", "eTimes.06", "eTimes.07", "eTimes.09", "eTimes.11"}
	var last time.Time
	var from *nemsis.Node
	for _, e := range steps {
		at, n := b.when(e)
		if n == nil {
			continue
		}
		if at.IsZero() {
			b.ask("time_unreadable", e, true, n, "%s reads %q.", nemsis.Title(e), n.Text)
			continue
		}
		if from != nil && at.Before(last) {
			b.ask("times_backwards", e, true, n, "%s is %s, earlier than %s at %s.", nemsis.Title(e), at.Format("2006-01-02 15:04"), nemsis.Title(from.Name), last.Format("2006-01-02 15:04"))
		} else if from != nil && at.Sub(last) > 24*time.Hour {
			b.ask("times_far_apart", e, true, n, "%s is %s, more than a day after %s at %s.", nemsis.Title(e), at.Format("2006-01-02 15:04"), nemsis.Title(from.Name), last.Format("2006-01-02 15:04"))
		}
		last, from = at, n
	}
}

// ---- the patient ----

func (b *builder) patient() {
	t := &b.c.Trip
	p := &t.Patient
	p.LastName, p.FirstName, p.MiddleName = b.text("patient.last_name", "ePatient.02"), b.text("patient.first_name", "ePatient.03"), b.text("patient.middle_name", "ePatient.04")
	if x := b.r.Get("ePatient.23"); x != "" && p.LastName != "" { // Jr., III and so on go with the last name on a card
		p.LastName += " " + x
		b.note("patient.last_name", b.r.One("ePatient.23"), "")
	}
	if n := b.r.One("ePatient.17"); n != nil {
		day := engine.Date(n.Text[:min(10, len(n.Text))])
		if !day.Valid() {
			b.ask("birth_date", "patient.birth_date", true, n, "The birth date reads %q.", n.Text)
		} else {
			b.note("patient.birth_date", n, "")
			p.BirthDate = day
			if t.DateOfService != "" && (day.After(t.DateOfService) || engine.Days(day, t.DateOfService) > 120*366) {
				b.ask("birth_date", "patient.birth_date", true, n, "The birth date %s can not be right for a trip on %s.", day, t.DateOfService)
			} else {
				b.age(day)
			}
		}
	}
	sex := b.r.One("ePatient.25")
	if sex == nil {
		sex = b.r.One("ePatient.13") // up to version 3.5.0
	}
	if sex != nil {
		b.note("patient.sex", sex, "")
		switch sex.Text {
		case "9919001", "9906001":
			p.Sex = "F"
		case "9919003", "9906003":
			p.Sex = "M"
		default:
			p.Sex = "U"
		}
	}
	p.Address = b.address(b.r, "patient.address", "ePatient.05", "ePatient.06", "ePatient.08", "ePatient.09")
	b.c.Phone = b.text("phone", "ePatient.18")
	if n := b.r.One("eExam.01"); n != nil {
		if kg, ok := new(big.Rat).SetString(n.Text); ok && kg.Sign() > 0 {
			f, _ := new(big.Rat).Mul(kg, big.NewRat(22046226218, 10000000000)).Float64()
			if lb := int(f + 0.5); lb < 2000 {
				p.WeightLb = lb
				b.note("patient.weight_lb", n, "from kilograms")
			}
		}
	}
	for _, w := range []string{p.LastName, p.FirstName} {
		if in(strings.ToLower(w), "test", "testing", "training", "demo", "testpatient") {
			b.ask("test_report", "patient.last_name", true, b.r.One("ePatient.02"), "The patient is called %q. Is this a practice report?", strings.TrimSpace(p.FirstName+" "+p.LastName))
			break
		}
	}
	if b.c.Billable && (p.LastName == "" || p.FirstName == "") {
		b.ask("no_name", "patient.last_name", false, nil, "The report has no full patient name.")
	}
}

// age compares the birth date with the age the crew wrote.
func (b *builder) age(born engine.Date) {
	n, u := b.r.One("ePatient.15"), b.r.One("ePatient.16")
	day := b.c.Trip.DateOfService
	if n == nil || u == nil || u.Text != "2516009" || day == "" {
		return
	}
	said, err := whole(n.Text)
	if err != nil {
		return
	}
	f, d := born.Time(), day.Time()
	years := d.Year() - f.Year()
	if d.YearDay() < f.YearDay() {
		years--
	}
	if said < years-1 || said > years+1 {
		b.ask("age_differs", "patient.birth_date", false, n, "The birth date %s makes the patient %d, but the report says %d.", born, years, said)
	}
}

//go:embed zips.txt.gz
var zipFile []byte

type city struct{ name, state string }

var zips = func() map[string]city {
	z, err := gzip.NewReader(bytes.NewReader(zipFile))
	if err != nil {
		panic(err)
	}
	m := make(map[string]city, 45000)
	s := bufio.NewScanner(z)
	for s.Scan() {
		p := strings.SplitN(s.Text(), " ", 3)
		m[p[0]] = city{p[2], p[1]}
	}
	return m
}()

var states = map[string]string{"01": "AL", "02": "AK", "04": "AZ", "05": "AR", "06": "CA", "08": "CO", "09": "CT", "10": "DE", "11": "DC", "12": "FL", "13": "GA", "15": "HI", "16": "ID", "17": "IL", "18": "IN", "19": "IA",
	"20": "KS", "21": "KY", "22": "LA", "23": "ME", "24": "MD", "25": "MA", "26": "MI", "27": "MN", "28": "MS", "29": "MO", "30": "MT", "31": "NE", "32": "NV", "33": "NH", "34": "NJ", "35": "NM", "36": "NY", "37": "NC", "38": "ND", "39": "OH",
	"40": "OK", "41": "OR", "42": "PA", "44": "RI", "45": "SC", "46": "SD", "47": "TN", "48": "TX", "49": "UT", "50": "VT", "51": "VA", "53": "WA", "54": "WV", "55": "WI", "56": "WY", "60": "AS", "66": "GU", "69": "MP", "72": "PR", "78": "VI"}

// StateNumber gives the two digits NEMSIS uses for a state.
func StateNumber(letters string) string {
	for n, s := range states {
		if s == letters {
			return n
		}
	}
	return ""
}

// StateLetters gives the two letters for NEMSIS's two digits, or "".
func StateLetters(number string) string { return states[number] }

// CityOf gives the post office's name for a ZIP.
func CityOf(zip string) (name, state string) {
	c := zips[zip[:min(5, len(zip))]]
	return c.name, c.state
}

// address reads one address. NEMSIS writes a city as a number from the Geological
// Survey, so its name comes from the ZIP. Some products write the name anyway.
func (b *builder) address(n *nemsis.Node, field, street, town, state, zip string) engine.Address {
	var x engine.Address
	x.Street = b.from(n, field+".street", street)
	if s := n.One(street); s != nil && strings.TrimSpace(s.Attr["StreetAddress2"]) != "" {
		x.Street = strings.TrimSpace(x.Street + " " + s.Attr["StreetAddress2"])
	}
	if z := n.One(zip); z != nil {
		b.note(field+".zip", z, "")
		x.Zip = z.Text
	}
	named, inState := CityOf(x.Zip)
	if s := n.One(state); s != nil {
		if x.State = states[s.Text]; x.State == "" && len(s.Text) == 2 {
			if up := strings.ToUpper(s.Text); StateNumber(up) != "" {
				x.State = up
			}
		}
		if x.State != "" {
			b.note(field+".state", s, "")
		}
	}
	if x.State != "" && inState != "" && x.State != inState {
		b.ask("zip_other_state", field+".zip", false, n.One(zip), "ZIP %s is in %s, but the report says %s.", x.Zip, inState, x.State)
	}
	if c := n.One(town); c != nil && strings.Trim(c.Text, "0123456789") != "" {
		b.note(field+".city", c, "")
		x.City = c.Text
	} else if named != "" && (x.State == "" || x.State == inState) {
		b.note(field+".city", n.One(zip), "the post office's name for the ZIP")
		x.City = named
	} else if c != nil {
		b.ask("city_number", field+".city", false, c, "The city is written as number %s and the ZIP does not name it.", c.Text)
	}
	if x.State == "" && inState != "" {
		b.note(field+".state", n.One(zip), "from the ZIP")
		x.State = inState
	}
	return x
}
