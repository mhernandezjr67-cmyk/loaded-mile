package chart

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Question points at a fact that is missing or at facts that disagree. It
// says what the chart shows and asks what happened. It never proposes an
// answer, and never mentions payment. TestQuestionsStayNeutral enforces that.
type Question struct {
	ID    string   `json:"question_id"`
	Kind  string   `json:"kind"` // missing, conflict, needed
	Text  string   `json:"question"`
	Paths []string `json:"paths"`
}

const (
	contactMade     = "4227001"
	cancelledBefore = "4227005"
	careGiven       = "4228001"
	refusedCare     = "4228003"
	refusedAll      = "4228007"
	refusedRide     = "4230009"
	noTransport     = "4230013"
	signedSelf      = "4515031"
	signedOther     = "4515033"
	signedPaper     = "4515027"
	died            = "4515003"
	forBilling      = "4513005"
	yes             = "9923003"
)

// Transported reports whether this unit carried the patient.
func (s *State) Transported() bool {
	o := s.Str("transport/outcome")
	return o == "4230001" || o == "4230003"
}

func scheduled(service string) bool {
	return slices.Contains([]string{"2205005", "2205015", "2205017", "2205019", "2205007"}, service)
}

func clock(t time.Time) string { return t.Format("15:04") }

func (s *State) label(path string) string {
	_, _, f := Split(path)
	return Label(f.List, s.Str(path))
}

func lower(s string) string { return strings.ToLower(s[:1]) + s[1:] }

func and(list []string) string {
	if len(list) < 2 {
		return strings.Join(list, "")
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

func (s *State) ask(now time.Time) {
	s.Questions, s.Needed = []Question{}, []Question{}
	missing := func(text string, paths ...string) {
		s.Questions = append(s.Questions, Question{"missing:" + paths[0], "missing", text, paths})
	}
	conflict := func(id, text string, paths ...string) {
		s.Questions = append(s.Questions, Question{"conflict:" + id, "conflict", text, paths})
	}
	needed := func(text string, paths ...string) {
		s.Needed = append(s.Needed, Question{"needed:" + paths[0], "needed", text, paths})
	}
	blank := func(path, text string) {
		if !s.Has(path) {
			missing(text, path)
		}
	}

	contact := s.Str("transport/contact") == contactMade
	evaluation := s.Str("transport/evaluation")
	seen := contact && evaluation != refusedAll
	care := evaluation == careGiven
	rode := s.Transported()
	service := s.Str("trip/service_type")

	// Facts every report must carry. A chart cannot be finished without them.
	for _, c := range s.Conflicts {
		if c.Kind == "two_values" {
			needed(c.Label+" was entered differently on two tablets. Which entry is right?", c.Path)
		} else {
			needed(c.Label+": one tablet removed it and another changed it. Which is right?", c.Path)
		}
	}
	for _, x := range [][2]string{
		{"trip/unit", "Which unit took this call?"},
		{"trip/service_type", "What type of service was requested?"},
		{"trip/dispatch_reason", "What reason did dispatch give?"},
		{"trip/response_mode", "How did the unit respond?"},
		{"times/dispatched", "What time was the unit dispatched?"},
		{"times/available", "What time was the unit back in service?"},
		{"transport/contact", "Did the crew make contact with a patient?"},
	} {
		if !s.Has(x[0]) {
			needed(x[1], x[0])
		}
	}
	crewSigned := false
	for _, id := range s.Items["signatures"] {
		p := "signatures/" + id + "/"
		who := s.Str(p + "signer")
		crewSigned = crewSigned || (who == "4512001" || who == "4512003") && s.Has(p+"strokes")
	}
	if !crewSigned {
		needed("Which crew member is signing this chart?", "signatures")
	}

	// The call.
	blank("trip/run_number", "The dispatch number is blank. What was it?")
	if len(s.Items["crew"]) == 0 {
		missing("No crew members are listed. Who was on the unit?", "crew")
	}
	for _, id := range s.Items["crew"] {
		p := "crew/" + id + "/"
		if !s.Has(p + "user_id") {
			missing("A crew member is listed without a name. Who was it?", p+"user_id")
		} else if !s.Has(p + "level") {
			missing("A crew member is listed without a certification. What is it?", p+"level")
		}
	}

	// Times.
	order := []string{"call_received", "dispatched", "en_route", "at_scene", "at_patient", "left_scene", "at_destination", "transfer_of_care", "available"}
	want := map[string]bool{}
	if s.Has("transport/contact") && s.Str("transport/contact") != cancelledBefore {
		want["en_route"], want["at_scene"], want["left_scene"] = true, true, true
	}
	want["at_patient"] = contact
	if rode {
		want["at_destination"], want["transfer_of_care"] = true, true
	}
	last, first := "", ""
	for _, k := range order {
		p := "times/" + k
		name := lower(fieldByKey[p].Label)
		if !s.Has(p) {
			if want[k] {
				missing(fmt.Sprintf("The time for %q is blank. What time was it?", name), p)
			}
			continue
		}
		t := s.when(p)
		if first == "" {
			first = p
		}
		if last != "" && t.Before(s.when(last)) {
			conflict(p+"<"+last, fmt.Sprintf("%q is %s and %q is %s, which is earlier. Which times are right?",
				lower(fieldByKey[last].Label), clock(s.when(last)), name, clock(t)), last, p)
		} else {
			last = p
		}
		if t.After(now.Add(10 * time.Minute)) {
			conflict(p+">now", fmt.Sprintf("%q is %s, which has not happened yet. Is the date and time right?", name, t.Format("2006-01-02 15:04")), p)
		}
	}
	if first != "" && last != "" && s.when(last).Sub(s.when(first)) > 24*time.Hour {
		conflict("times:long", fmt.Sprintf("The times run from %s to %s. Are the dates right?", s.when(first).Format("2006-01-02 15:04"), s.when(last).Format("2006-01-02 15:04")), first, last)
	}
	if d, t := s.Str("trip/service_date"), s.when("times/dispatched"); d == "" {
		missing("The trip date is blank. What was the date?", "trip/service_date")
	} else if !t.IsZero() && t.Format("2006-01-02") != d {
		conflict("trip/service_date", fmt.Sprintf("The trip date is %s and the unit was dispatched on %s. Are both right?", d, t.Format("2006-01-02")), "trip/service_date", "times/dispatched")
	}

	// The patient.
	if contact {
		if !s.Has("patient/last_name") || !s.Has("patient/first_name") {
			missing("The patient's full name is not recorded. What is it?", "patient/last_name", "patient/first_name")
		}
		if !s.Has("patient/birth_date") {
			missing("The patient's date of birth is blank. What is it?", "patient/birth_date")
		}
		blank("patient/sex", "The patient's sex is blank. What is it?")
		if !s.Has("patient/address") || !s.Has("patient/home_zip") {
			missing("The patient's home address or ZIP code is not recorded. What are they?", "patient/address", "patient/home_zip")
		}
		if !s.Has("coverage/payment_method") && !s.Has("coverage/payer_name") {
			missing("Nothing is recorded about coverage. What did the patient or facility report?", "coverage/payment_method")
		}
		if s.Has("coverage/payer_name") && !s.Has("coverage/member_id") {
			missing(fmt.Sprintf("%s is listed without a member number. Was a card or number seen?", s.Str("coverage/payer_name")), "coverage/member_id")
		}
	}
	if b, err := time.Parse("2006-01-02", s.Str("patient/birth_date")); err == nil {
		if d, err := time.Parse("2006-01-02", s.Str("trip/service_date")); err == nil {
			years := d.Year() - b.Year()
			if d.YearDay() < b.YearDay() && d.Format("01-02") < b.Format("01-02") {
				years--
			}
			if b.After(d) {
				conflict("patient/birth_date", fmt.Sprintf("The date of birth is %s and the trip date is %s. Are both right?", b.Format("2006-01-02"), d.Format("2006-01-02")), "patient/birth_date", "trip/service_date")
			} else if a, ok := s.Number("patient/age"); ok && s.Str("patient/age_units") == "2516009" && math.Abs(a-float64(years)) > 1 {
				conflict("patient/age", fmt.Sprintf("The date of birth makes the patient %d years old and the age says %s. Which is right?", years, Num(a)), "patient/birth_date", "patient/age")
			}
		}
	}

	// What happened.
	if contact {
		blank("transport/evaluation", "The chart does not say whether the patient was evaluated or given care. What happened?")
		blank("transport/crew_outcome", "The chart does not say what this crew did. What happened?")
		blank("transport/outcome", "The chart does not say how the call ended for the patient. What happened?")
	}
	if seen {
		blank("situation/complaint", "The chief complaint is blank. What did the patient or caller say was wrong?")
		blank("situation/impression", "The primary impression is blank. What was the crew's impression?")
		blank("situation/possible_injury", "The chart does not say whether an injury was possible. Was one?")
		if care && service == "2205001" {
			blank("situation/symptom", "The main symptom is blank. What was it?")
			blank("situation/onset", "The time symptoms began is blank. When did they start?")
			blank("situation/acuity", "The patient's condition when first seen is blank. What was it?")
		}
		if len(s.Items["vitals"]) == 0 {
			missing("No vital signs are recorded. Were any taken?", "vitals")
		}
		if len(s.Items["exams"]) == 0 {
			missing("No assessment is recorded. Was the patient assessed?", "exams")
		}
	}
	if s.Str("situation/possible_injury") == "9922005" && !s.Has("situation/injury_cause") {
		missing("An injury is marked as possible and the cause is blank. What was the cause?", "situation/injury_cause")
	}
	if s.Has("transport/contact") {
		blank("narrative/text", "The narrative is blank. What happened on this call?")
	}
	if a := s.Str("situation/cardiac_arrest"); a == "3001003" || a == "3001005" {
		for _, k := range []string{"cause", "attempted", "witnessed", "rosc", "ended"} {
			blank("arrest/"+k, fmt.Sprintf("A cardiac arrest is recorded and %q is blank. What was observed?", lower(fieldByKey["arrest/"+k].Label)))
		}
	}

	// Transport and mileage.
	ends := []string{"transport/destination_name", "transport/destination_zip", "mileage/odo_destination", "mileage/trip_meter"}
	switch {
	case rode:
		blank("transport/pickup_type", "The type of pickup place is blank. Where was the patient picked up?")
		if !s.Has("transport/pickup_address") || !s.Has("transport/pickup_zip") {
			missing("The pickup address or ZIP code is not recorded. Where was the patient picked up?", "transport/pickup_address", "transport/pickup_zip")
		}
		blank("transport/destination_type", "The type of destination is blank. Where was the patient taken?")
		if !s.Has("transport/destination_name") || !s.Has("transport/destination_address") || !s.Has("transport/destination_zip") {
			missing("The destination name, address or ZIP code is not recorded. Where was the patient taken?", "transport/destination_name", "transport/destination_address", "transport/destination_zip")
		}
		blank("transport/destination_reason", "The chart does not say why this destination was chosen. What was the reason?")
		blank("transport/mode", "The driving mode from the scene is blank. How did the unit drive?")
		blank("transport/moved_to_ambulance", "The chart does not say how the patient got to the ambulance. How did they?")
		blank("transport/position", "The patient's position during transport is blank. What was it?")
		blank("transport/final_acuity", "The patient's condition at handover is blank. What was it?")
		blank("transport/patients_in_unit", "The number of patients in this unit is blank. How many were there?")
		able := false
		for _, id := range s.Items["exams"] {
			for _, k := range []string{"could_sit", "could_stand", "could_walk"} {
				able = able || s.Has("exams/"+id+"/"+k)
			}
		}
		if !able {
			missing("The chart does not say whether the patient could sit, stand or walk. What did the crew see?", "exams")
		}
		if scheduled(service) {
			blank("transport/transfer_reason", "The reason for the transfer is blank. What reason was given?")
			blank("transport/pcs", "The chart does not say whether there is a physician certification statement. Is there one?")
		}
		if s.Str("transport/pcs") == "9922005" {
			blank("transport/pcs_date", "A physician certification statement is on hand and its date is blank. What date is on it?")
			blank("transport/pcs_signer_type", "A physician certification statement is on hand and its signer is blank. Who signed it?")
			if t := s.Str("transport/pcs_signer_type"); t != "" && t != "2605005" {
				blank("transport/pcs_physician_could_sign", "Someone other than a physician signed the statement. Was the physician able to sign?")
			}
		}
		if a, b := s.place("pickup"), s.place("destination"); a != "" && a == b {
			conflict("transport/destination_address", "The pickup and destination addresses are the same. Are both right?", "transport/pickup_address", "transport/destination_address")
		}
	case s.Has("transport/outcome"):
		var on []string
		for _, p := range ends {
			if s.Has(p) {
				on = append(on, p)
			}
		}
		if len(on) > 0 {
			conflict("transport/outcome", fmt.Sprintf("The outcome is %q and the chart also has a destination or loaded mileage. Which is right?", s.label("transport/outcome")), append([]string{"transport/outcome"}, on...)...)
		}
	}
	s.askMiles(rode, missing, conflict)

	// Vital signs, treatments and medications.
	reached, handed, dispatched := s.when("times/at_patient"), s.when("times/transfer_of_care"), s.when("times/dispatched")
	when := func(kind, p string) {
		t := s.when(p + "time")
		before := s.Str(p+"before_arrival") == yes
		switch {
		case t.IsZero():
		case before && !reached.IsZero() && t.After(reached):
			conflict(p+"time", fmt.Sprintf("%s at %s is marked as before this crew arrived, and the crew reached the patient at %s. Which is right?", kind, clock(t), clock(reached)), p+"time", p+"before_arrival", "times/at_patient")
		case !before && !reached.IsZero() && t.Before(reached):
			conflict(p+"time", fmt.Sprintf("%s at %s is earlier than reaching the patient at %s. Are both right?", kind, clock(t), clock(reached)), p+"time", "times/at_patient")
		case !before && reached.IsZero() && !dispatched.IsZero() && t.Before(dispatched):
			conflict(p+"time", fmt.Sprintf("%s at %s is earlier than dispatch at %s. Are both right?", kind, clock(t), clock(dispatched)), p+"time", "times/dispatched")
		case !handed.IsZero() && t.After(handed):
			conflict(p+"time", fmt.Sprintf("%s at %s is later than handing over care at %s. Are both right?", kind, clock(t), clock(handed)), p+"time", "times/transfer_of_care")
		}
	}
	gaps := func(name, p string, keys ...string) {
		var out, paths []string
		for _, k := range keys {
			if !s.Has(p + k) {
				_, _, f := Split(p + k)
				out, paths = append(out, lower(f.Label)), append(paths, p+k)
			}
		}
		if len(out) > 0 {
			verb := " is blank. What was it?"
			if len(out) > 1 {
				verb = " are blank. What were they?"
			}
			missing(name+": "+and(out)+verb, paths...)
		}
	}
	for _, id := range s.Items["vitals"] {
		p := "vitals/" + id + "/"
		if !s.Has(p + "time") {
			missing("A set of vital signs has no time. When was it taken?", p+"time")
		}
		when("A set of vital signs", p)
		sys, ok1 := s.Number(p + "sbp")
		dia, ok2 := s.Number(p + "dbp")
		if ok1 && ok2 && dia > sys {
			conflict(p+"sbp", fmt.Sprintf("Blood pressure is recorded as %s over %s. Are both numbers right?", Num(sys), Num(dia)), p+"sbp", p+"dbp")
		}
		if g, ok := s.GCS(id); ok {
			v := s.Str(p + "avpu")
			if v == "3326007" && g >= 14 || v == "3326001" && g <= 5 {
				conflict(p+"avpu", fmt.Sprintf("Responsiveness is %q and the Glasgow score adds up to %d. Are both right?", s.label(p+"avpu"), g), p+"avpu", p+"gcs_eye", p+"gcs_verbal", p+"gcs_motor")
			}
		}
	}
	for _, id := range s.Items["exams"] {
		p := "exams/" + id + "/"
		if !s.Has(p + "time") {
			missing("An assessment has no time. When was it done?", p+"time")
		}
		when("An assessment", p)
	}
	for _, id := range s.Items["treatments"] {
		p := "treatments/" + id + "/"
		name := "A treatment"
		if s.Has(p + "procedure") {
			name = s.label(p + "procedure")
		}
		if s.Str(p+"before_arrival") == yes {
			gaps(name, p, "procedure")
		} else {
			gaps(name, p, "procedure", "time", "successful", "response")
			s.askBy(p, name, missing)
		}
		when(name, p)
	}
	allergies := strings.ToLower(s.Str("situation/allergies"))
	for _, id := range s.Items["medications"] {
		p := "medications/" + id + "/"
		name := "A medication"
		if s.Has(p + "medication") {
			name = s.label(p + "medication")
			for _, w := range regexp.MustCompile(`[A-Za-z]{5,}`).FindAllString(name, -1) {
				if strings.Contains(allergies, strings.ToLower(w)) && !regexp.MustCompile(`\b(no|not|denies)\b[^.;]*`+strings.ToLower(w)).MatchString(allergies) {
					conflict(p+"medication", fmt.Sprintf("%s is recorded as given and the allergies say %q. Are both right?", name, s.Str("situation/allergies")), p+"medication", "situation/allergies")
					break
				}
			}
		}
		if s.Str(p+"before_arrival") == yes {
			gaps(name, p, "medication")
		} else {
			gaps(name, p, "medication", "time", "dose", "dose_unit", "route", "response")
			s.askBy(p, name, missing)
		}
		when(name, p)
	}
	if care && s.when("situation/onset").After(s.when("times/transfer_of_care")) && s.Has("times/transfer_of_care") {
		conflict("situation/onset", "The symptoms are recorded as starting after care was handed over. Are both times right?", "situation/onset", "times/transfer_of_care")
	}
	s.askNarrative(conflict)
	s.askSignatures(contact, evaluation, rode, missing, conflict)
}

func (s *State) place(which string) string {
	a, z := s.Str("transport/"+which+"_address"), s.Str("transport/"+which+"_zip")
	if a == "" || z == "" {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(a), " ")) + "|" + z[:5]
}

func (s *State) askBy(p, name string, missing func(string, ...string)) {
	if !s.Has(p+"by") && !s.Has(p+"by_role") {
		missing(name+": the chart does not say who did it. Who was it?", p+"by")
	}
}

func (s *State) askMiles(rode bool, missing func(string, ...string), conflict func(string, string, ...string)) {
	const a, b, m = "mileage/odo_scene", "mileage/odo_destination", "mileage/trip_meter"
	scene, okA := s.Number(a)
	dest, okB := s.Number(b)
	meter, okM := s.Number(m)
	if rode && !(okA && okB) && !okM {
		switch {
		case okA:
			missing("There is an odometer reading at pickup and none at the destination. What was it?", b)
		case okB:
			missing("There is an odometer reading at the destination and none at pickup. What was it?", a)
		default:
			missing("No mileage is recorded between pickup and destination. What were the readings?", a, b)
		}
	}
	prev := ""
	for _, p := range []string{"mileage/odo_start", a, b, "mileage/odo_end"} {
		n, ok := s.Number(p)
		if !ok {
			continue
		}
		if o, _ := s.Number(prev); prev != "" && n < o {
			conflict(p, fmt.Sprintf("%q reads %s and %q reads %s, which is lower. Which readings are right?", lower(fieldByKey[prev].Label), Num(o), lower(fieldByKey[p].Label), Num(n)), prev, p)
		}
		prev = p
	}
	if okA && okB && okM && dest >= scene {
		if d := tenths(dest) - tenths(scene); d-tenths(meter) > 1 || tenths(meter)-d > 1 {
			conflict(m, fmt.Sprintf("The odometer readings are %s miles apart and the trip meter says %s. Which is right?", Num(float64(d)/10), Num(meter)), a, b, m)
		}
	}
	left, there := s.when("times/left_scene"), s.when("times/at_destination")
	if s.Miles != nil && !left.IsZero() && !there.IsZero() && !there.Before(left) {
		hours := there.Sub(left).Hours()
		from := []string{a, b}
		if s.MilesFrom == "trip_meter" {
			from = []string{m}
		}
		// Times are kept to the minute, so allow one minute of rounding.
		if *s.Miles > 1 && *s.Miles/(hours+1.0/60) > 90 {
			conflict("mileage:speed", fmt.Sprintf("The chart shows %s miles in %d minutes. Are the times and the mileage right?", Num(*s.Miles), int(math.Round(hours*60))), append(from, "times/left_scene", "times/at_destination")...)
		}
		if *s.Miles == 0 && hours > 0.1 {
			conflict("mileage:zero", fmt.Sprintf("The chart shows 0 miles over %d minutes of transport. Are the times and the mileage right?", int(math.Round(hours*60))), append(from, "times/left_scene", "times/at_destination")...)
		}
	}
}

// GCS adds up the three parts when all are recorded.
func (s *State) GCS(vitals string) (int, bool) {
	total := 0
	for _, k := range []string{"gcs_eye", "gcs_verbal", "gcs_motor"} {
		v := s.Str("vitals/" + vitals + "/" + k)
		if len(v) != 1 {
			return 0, false
		}
		total += int(v[0] - '0')
	}
	return total, true
}

var (
	negated = regexp.MustCompile(`(?i)\b(no|not|non|never|without|denie[sd]|declined?|refused?|unable|cannot|could not|couldn't|didn't|unsuccessful)\b[^.;,\n]*$`)
	mention = []struct {
		word *regexp.Regexp
		name string
	}{
		{regexp.MustCompile(`(?i)\b(oxygen|o2 (at|via|by)|nasal cannula|non-?rebreather|nrb)\b`), "oxygen"},
		{regexp.MustCompile(`(?i)\b(intubated|intubation)\b`), "intubation"},
		{regexp.MustCompile(`(?i)\b(iv (access|started|established|placed)|started an iv)\b`), "an IV"},
	}
	walked = regexp.MustCompile(`(?i)\b(ambulatory|walked|ambulated|walks)\b`)
)

func said(text string, re *regexp.Regexp) string {
	for _, m := range re.FindAllStringIndex(text, -1) {
		if !negated.MatchString(text[max(0, m[0]-60):m[0]]) && !strings.HasSuffix(strings.ToLower(text[:m[0]]), "non-") {
			return text[m[0]:m[1]]
		}
	}
	return ""
}

func (s *State) askNarrative(conflict func(string, string, ...string)) {
	text := s.Str("narrative/text")
	if text == "" {
		return
	}
	var listed []string
	for _, id := range s.Items["treatments"] {
		listed = append(listed, strings.ToLower(s.label("treatments/"+id+"/procedure")))
	}
	for _, id := range s.Items["medications"] {
		listed = append(listed, strings.ToLower(s.label("medications/"+id+"/medication")), strings.ToLower(s.label("medications/"+id+"/route")))
	}
	all := strings.Join(listed, "|")
	has := map[string]*regexp.Regexp{
		"oxygen":     regexp.MustCompile(`oxygen`),
		"intubation": regexp.MustCompile(`intubat`),
		"an IV":      regexp.MustCompile(`\biv\b|intravenous|catheter|cannulat|venous|intraosseous`),
	}
	for _, m := range mention {
		if w := said(text, m.word); w != "" && !has[m.name].MatchString(all) {
			conflict("narrative:"+m.name, fmt.Sprintf("The narrative mentions %q and the treatments and medications do not list %s. Are both right?", w, m.name), "narrative/text", "treatments", "medications")
		}
	}
	if w := said(text, walked); w != "" {
		for _, id := range s.Items["exams"] {
			if p := "exams/" + id + "/could_walk"; s.Str(p) == "no" {
				conflict("narrative:walk", fmt.Sprintf("The narrative says %q and an assessment says the patient could not walk. Are both right?", w), "narrative/text", p)
				break
			}
		}
	}
}

func (s *State) askSignatures(contact bool, evaluation string, rode bool, missing func(string, ...string), conflict func(string, string, ...string)) {
	patient, patientSigned, forPatient, received, refusal, patientDied := false, false, false, false, false, false
	for _, id := range s.Items["signatures"] {
		p := "signatures/" + id + "/"
		who, status := s.Str(p+"signer"), s.Str(p+"status")
		drawn := s.Has(p + "strokes")
		signed := status == signedSelf || status == signedOther || status == signedPaper
		if who == "" {
			missing("A signature does not say who signed. Who was it?", p+"signer")
		}
		switch who {
		case "4512015":
			patient = patient || status != "" || drawn
			patientSigned = patientSigned || signed || drawn && status == ""
			patientDied = patientDied || status == died
		case "4512017":
			forPatient = forPatient || signed || drawn
			if !s.Has(p + "relationship") {
				missing("Someone signed for the patient and their relationship is blank. What is it?", p+"relationship")
			}
		case "4512005":
			received = received || signed || drawn
		case "4512001", "4512003":
			// A crew member's own signature on the chart is not one made for the patient. The reason tells them apart.
			if (signed || drawn) && slices.Contains(s.Codes(p+"reasons"), forBilling) {
				forPatient = true
				if !patientDied && !s.Has(p+"others_able") {
					missing("A crew member signed for the patient. Was anyone else there able to sign?", p+"others_able")
				}
			}
		}
		if r := s.Codes(p + "reasons"); slices.Contains(r, "4513009") || slices.Contains(r, "4513021") {
			refusal = refusal || signed || drawn || status == "4515019"
		}
		if status != "" && !signed && drawn {
			conflict(p+"status", fmt.Sprintf("A signature is drawn and its status is %q. Which is right?", Label("eOther.15", status)), p+"status", p+"strokes")
		}
		if (status == signedSelf || status == signedOther) && !drawn {
			conflict(p+"strokes", "A signature is marked as signed and nothing is drawn. Which is right?", p+"status", p+"strokes")
		}
		if drawn {
			if !s.Has(p+"last_name") && !s.Has(p+"user_id") {
				missing("A signature has no printed name. Whose is it?", p+"last_name")
			}
			if !s.Has(p + "time") {
				missing("A signature has no time. When was it signed?", p+"time")
			}
		}
	}
	if !contact {
		return
	}
	if !patient {
		missing("There is no patient signature and no reason recorded for its absence. Did the patient sign?", "signatures")
	} else if !patientSigned && !forPatient && !patientDied && rode {
		s.Questions = append(s.Questions, Question{"missing:signatures:for_patient", "missing", "The patient did not sign. Did anyone sign for the patient?", []string{"signatures"}})
	}
	if rode && !received {
		s.Questions = append(s.Questions, Question{"missing:signatures:received", "missing", "No one at the destination is recorded as receiving the patient. Did anyone sign?", []string{"signatures"}})
	}
	if (evaluation == refusedCare || evaluation == refusedAll || s.Str("transport/outcome") == refusedRide) && !refusal {
		s.Questions = append(s.Questions, Question{"missing:signatures:refusal", "missing", "The patient refused and no refusal signature is recorded. Was one signed?", []string{"signatures"}})
	}
}
