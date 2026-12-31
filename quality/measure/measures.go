package measure

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Measure is one national measure.
type Measure struct {
	ID    string   `json:"id"`
	Title string   `json:"title"` // in plain words
	Asks  string   `json:"asks"`  // who counts and what they should get
	Needs []string `json:"needs"` // the NEMSIS fields it rests on
	Of    string   `json:"of"`    // charts, or procedures
	look  func(*Facts) []Result
}

// Result says how one chart did on one measure. A chart that a measure is not about
// gives none.
type Result struct {
	ID    string `json:"id"`
	Met   bool   `json:"met"`
	Group string `json:"group"` // adult, child, or blank when the age is not known
	Why   string `json:"why"`   // what was found, or what was not
}

var (
	call911   = []string{"2205001", "2205003", "2205009"}
	transport = []string{"4230001", "4230003", "4230007"}

	intubation   = []string{"673005", "49077009", "78121007", "112798008", "16883004", "182682004", "232674004", "232677006", "232678001", "232679009", "232682004", "232680007", "241689008", "304341005", "397892004", "429161001", "450601000124103", "1141752008", "285696003", "420311007", "421100004", "44738004", "469919007", "700640001", "701054002", "706013009", "734928009", "879788006"}
	supraglottic = []string{"418613003", "429705000", "424979004", "427753009", "450611000124100"}

	betaAgonists  = []string{"435", "7688", "214199", "237159", "487066", "1154062", "1163444", "1649559", "1165719", "2108209", "2108252"}
	sugar         = []string{"4832", "4850", "377980", "376937", "372326", "237653", "260258", "309778", "1795610", "1795477", "1794567", "1165823", "1165822", "1165819"}
	benzos        = []string{"3322", "6960", "203128", "6470"}
	oxygen        = "7806"
	oxygenTherapy = "57485005"

	twelveLead   = []string{"3304007", "3304009", "3304011", "3304013"}
	traumaCenter = []string{"9908021", "9908023", "9908025", "9908027", "9908029"}
)

const (
	careGiven     = "4228001"
	arrestBefore  = "3001003"
	arrestAfter   = "3001005"
	unresponsive  = "3326007"
	alert         = "3326001"
	waveform      = "4004019"
	longBoard     = "450591000124106"
	noLightsScene = "2224019"
	noLightsTrip  = "4218015"
)

func (f *Facts) is911() bool { return slices.Contains(call911, f.Service) }
func (f *Facts) went() bool  { return slices.Contains(transport, f.Transport) }
func (f *Facts) cared() bool { return f.Eval == careGiven }
func (f *Facts) altered() bool { // less than fully awake at any time
	return f.vital(func(v Vital) bool { return less(v.GCS, 15) || v.AVPU != "" && v.AVPU != alert })
}
func (f *Facts) group() string {
	switch {
	case f.Adult():
		return "adult"
	case f.Minor():
		return "child"
	}
	return ""
}

// simple makes a measure's look from three questions.
func simple(counts func(*Facts) bool, met func(*Facts) bool, yes, no string) func(*Facts) []Result {
	return func(f *Facts) []Result {
		if !counts(f) {
			return nil
		}
		if met(f) {
			return []Result{{Met: true, Group: f.group(), Why: yes}}
		}
		return []Result{{Group: f.group(), Why: no}}
	}
}

// All lists the measures in the order they are shown.
var All = []Measure{
	{ID: "Stroke-01", Title: "Stroke patients checked with a stroke scale", Asks: "911 patients with a stroke or TIA impression who were not unresponsive. A stroke scale has to be on the chart.", Needs: []string{"eSituation.11", "eSituation.12", "eVitals.23", "eVitals.26", "eVitals.29", "eVitals.30"}, Of: "charts",
		look: simple(func(f *Facts) bool {
			return f.is911() && starts(f.Impressions, "I60", "I61", "I63", "G45", "G46") &&
				!f.vital(func(v Vital) bool { return v.GCS != nil && *v.GCS <= 9 || v.AVPU == unresponsive })
		}, func(f *Facts) bool {
			return f.vital(func(v Vital) bool { return v.StrokeResult != "" || v.StrokeScale != "" })
		},
			"A stroke scale is on the chart.", "No stroke scale is on the chart.")},
	{ID: "Hypoglycemia-01", Title: "Low blood sugar treated", Asks: "911 patients with a low blood sugar impression who were not fully alert, or with altered mental status and a sugar under 60. They have to get glucose, dextrose, glucagon or food.", Needs: []string{"eSituation.11", "eSituation.12", "eVitals.18", "eVitals.23", "eVitals.26", "eMedications.03", "eProcedures.03"}, Of: "charts",
		look: simple(func(f *Facts) bool {
			return f.is911() && !f.newborn() && (starts(f.Impressions, "E13.64", "E16.2") && f.altered() ||
				starts(f.Impressions, "R41.82") && f.vital(func(v Vital) bool { return less(v.Glucose, 60) }))
		}, func(f *Facts) bool { return f.gave(sugar...) || f.did("710925007", "225285007") },
			"Sugar was given.", "No glucose, dextrose, glucagon or food is on the chart.")},
	{ID: "Seizure-02", Title: "Status epilepticus treated with a benzodiazepine", Asks: "911 patients with a status epilepticus impression. They have to get a benzodiazepine.", Needs: []string{"eSituation.11", "eSituation.12", "eMedications.03"}, Of: "charts",
		look: simple(func(f *Facts) bool { return f.is911() && slices.ContainsFunc(f.Impressions, status) },
			func(f *Facts) bool { return f.gave(benzos...) }, "A benzodiazepine was given.", "No diazepam, lorazepam or midazolam is on the chart.")},
	{ID: "Asthma-01", Title: "Asthma treated with a beta agonist", Asks: "911 patients aged 2 or older with an asthma or bronchospasm impression. They have to get an inhaled beta agonist such as albuterol.", Needs: []string{"eSituation.11", "eSituation.12", "eMedications.03", "ePatient.15"}, Of: "charts",
		look: simple(func(f *Facts) bool {
			return f.is911() && starts(f.Impressions, "J45", "J98.01") && f.AgeYears != nil && *f.AgeYears >= 2
		}, func(f *Facts) bool { return f.gave(betaAgonists...) }, "A beta agonist was given.", "No albuterol or similar is on the chart.")},
	{ID: "Respiratory-01", Title: "Trouble breathing checked fully", Asks: "911 patients with a breathing impression. Oxygen level and breathing rate have to be on the chart.", Needs: []string{"eSituation.11", "eSituation.12", "eVitals.12", "eVitals.14"}, Of: "charts",
		look: func(f *Facts) []Result {
			if !f.is911() || !starts(f.Impressions, "I50.9", "J00", "J05", "J18.9", "J20.9", "J44.1", "J45.901", "J80", "J81", "J93.9", "J96", "J98.01", "J98.9", "R05", "R06", "R09.2", "T17.9") {
				return nil
			}
			return []Result{missing(f, "Oxygen level and breathing rate are on the chart.", need{"oxygen level", func(v Vital) bool { return v.SpO2 != nil }}, need{"breathing rate", func(v Vital) bool { return v.RR != nil }})}
		}},
	{ID: "Respiratory-02", Title: "Low oxygen treated with oxygen", Asks: "911 patients whose oxygen level was under 90 percent. They have to get oxygen.", Needs: []string{"eVitals.12", "eMedications.03", "eProcedures.03"}, Of: "charts",
		look: simple(func(f *Facts) bool {
			return f.is911() && !f.newborn() && f.vital(func(v Vital) bool { return less(v.SpO2, 90) })
		}, func(f *Facts) bool { return f.gave(oxygen) || f.did(oxygenTherapy) }, "Oxygen was given.", "The oxygen level was under 90 and no oxygen is on the chart.")},
	{ID: "Syncope-01", Title: "Fainting checked with a 12-lead", Asks: "911 patients who fainted or nearly did. A 12-lead ECG has to be on the chart.", Needs: []string{"eSituation.09", "eSituation.10", "eSituation.11", "eSituation.12", "eVitals.04"}, Of: "charts",
		look: simple(func(f *Facts) bool {
			return f.is911() && starts(append(slices.Clone(f.Symptoms), f.Impressions...), "R55", "R40.4")
		}, func(f *Facts) bool { return f.vital(func(v Vital) bool { return anyOf(v.ECG, twelveLead...) }) }, "A 12-lead is on the chart.", "No 12-lead is on the chart.")},
	{ID: "TBI-01", Title: "Head injury watched for low oxygen and pressure", Asks: "911 patients with a head injury who were not fully alert and were transported. Oxygen level, end-tidal CO2 and blood pressure have to be on the chart.", Needs: []string{"eSituation.11", "eSituation.12", "eVitals.06", "eVitals.12", "eVitals.16", "eVitals.23", "eVitals.26"}, Of: "charts",
		look: func(f *Facts) []Result {
			if !f.is911() || !f.went() || !f.altered() || !starts(f.Impressions, "S02", "S04.4", "S06", "S07.1", "S09.90", "T74.4") {
				return nil
			}
			return []Result{missing(f, "All three are on the chart.", need{"oxygen level", func(v Vital) bool { return v.SpO2 != nil }}, need{"end-tidal CO2", func(v Vital) bool { return v.ETCO2 != nil }}, need{"blood pressure", func(v Vital) bool { return v.SBP != nil }})}
		}},
	{ID: "Trauma-01", Title: "Injured patients asked about pain", Asks: "911 patients who were hurt, fully alert, cared for and transported. A pain score has to be on the chart.", Needs: []string{"eSituation.02", "eVitals.23", "eVitals.26", "eVitals.27"}, Of: "charts",
		look: simple(func(f *Facts) bool {
			return f.is911() && f.Injured == "yes" && f.cared() && f.went() && f.vital(func(v Vital) bool { return v.GCS != nil && *v.GCS == 15 || v.AVPU == alert })
		}, func(f *Facts) bool { return f.vital(func(v Vital) bool { return v.Pain != nil }) }, "A pain score is on the chart.", "No pain score is on the chart.")},
	{ID: "Trauma-03", Title: "Injured patients whose pain went down", Asks: "911 patients who were hurt, had a first pain score above zero, were cared for and transported. The last score has to be lower than the first.", Needs: []string{"eSituation.02", "eVitals.01", "eVitals.27"}, Of: "charts",
		look: func(f *Facts) []Result {
			var pain []float64
			for _, v := range f.Vitals {
				if v.Pain != nil && !v.At.IsZero() {
					pain = append(pain, *v.Pain)
				}
			}
			if !f.is911() || f.Injured != "yes" || !f.cared() || !f.went() || len(pain) == 0 || pain[0] <= 0 {
				return nil
			}
			last := pain[len(pain)-1]
			why := fmt.Sprintf("Pain went from %g to %g.", pain[0], last)
			if len(pain) == 1 {
				why = fmt.Sprintf("Pain was %g and was not asked about again.", pain[0])
			}
			return []Result{{Met: last < pain[0], Group: f.group(), Why: why}}
		}},
	{ID: "Trauma-04", Title: "Badly hurt patients taken to a trauma center", Asks: "911 patients who were hurt, met the national field triage guide and were transported. They have to go to a trauma center.", Needs: []string{"eSituation.02", "eInjury.01", "eInjury.03", "eInjury.04", "eInjury.09", "eVitals.06", "eVitals.10", "eVitals.12", "eVitals.14", "eVitals.15", "eVitals.21", "eExam.16", "eExam.20", "eExam.23", "eExam.25", "eProcedures.03", "eResponse.10", "eDisposition.23"}, Of: "charts",
		look: func(f *Facts) []Result {
			why := f.triage()
			if why == "" {
				return nil
			}
			if anyOf(f.Designation, traumaCenter...) {
				return []Result{{Met: true, Group: f.group(), Why: "Taken to a trauma center. Triage: " + why + "."}}
			}
			return []Result{{Group: f.group(), Why: "The chart does not show a trauma center. Triage: " + why + "."}}
		}},
	{ID: "Trauma-08", Title: "Injured patients with a full set of vitals", Asks: "911 patients who were hurt and transported. Coma score, blood pressure and breathing rate have to be on the chart.", Needs: []string{"eSituation.02", "eVitals.06", "eVitals.14", "eVitals.23"}, Of: "charts",
		look: func(f *Facts) []Result {
			if !f.is911() || f.Injured != "yes" || !f.went() {
				return nil
			}
			return []Result{missing(f, "All three are on the chart.", need{"coma score", func(v Vital) bool { return v.GCS != nil }}, need{"blood pressure", func(v Vital) bool { return v.SBP != nil }}, need{"breathing rate", func(v Vital) bool { return v.RR != nil }})}
		}},
	{ID: "Trauma-14", Title: "Trauma centers warned ahead", Asks: "The same badly hurt patients as Trauma-04. The hospital has to get a trauma alert before they arrive.", Needs: []string{"eDisposition.24"}, Of: "charts",
		look: func(f *Facts) []Result {
			why := f.triage()
			if why == "" {
				return nil
			}
			ok := []string{"4224003", "4224017"}
			if f.AgeYears == nil || *f.AgeYears < 65 {
				ok = append(ok, "4224011")
			}
			if anyOf(f.Alert, ok...) {
				return []Result{{Met: true, Group: f.group(), Why: "A trauma alert was called in. Triage: " + why + "."}}
			}
			return []Result{{Group: f.group(), Why: "No trauma alert is on the chart. Triage: " + why + "."}}
		}},
	{ID: "Pediatrics-03b", Title: "Children's weight written down before medication", Asks: "911 patients under 18 who got a medication. Their weight in kilograms or a length-based color has to be on the chart. One who got only a weight-free medication, such as a cream or a gas, is left out.", Needs: []string{"ePatient.15", "eMedications.03", "eMedications.04", "eExam.01", "eExam.02"}, Of: "charts",
		look: func(f *Facts) []Result {
			if !f.is911() || !f.Minor() || len(f.Meds) == 0 {
				return nil
			}
			if f.WeightKG != nil || f.LengthColor != "" {
				return []Result{{Met: true, Group: "child", Why: "The weight is on the chart."}}
			}
			if slices.ContainsFunc(f.Meds, func(m Med) bool { return m.Route == "9927009" || m.Route == "9927049" }) {
				return nil // inhaled or put on the skin: the national exception
			}
			return []Result{{Group: "child", Why: "A medication was given and no weight is on the chart."}}
		}},
	{ID: "Airway-01", Title: "Breathing tube on the first try, without low oxygen or pressure", Asks: "911 patients who got a breathing tube and were not in cardiac arrest before EMS came. The first try has to work, with a reading of oxygen at 90 or more and a safe blood pressure within 3 minutes before and again within 5 minutes after.", Needs: []string{"eProcedures.01", "eProcedures.03", "eProcedures.05", "eProcedures.06", "eVitals.06", "eVitals.12", "eArrest.01"}, Of: "charts", look: airway01},
	{ID: "Airway-05", Title: "Enough oxygen before a breathing tube", Asks: "Each breathing tube placed in a 911 patient who was not in cardiac arrest before EMS came. Oxygen level of 94 or more in the 3 minutes before.", Needs: []string{"eProcedures.01", "eProcedures.03", "eVitals.12", "eArrest.01"}, Of: "procedures", look: airway05},
	{ID: "Airway-18", Title: "Airway watched with end-tidal CO2", Asks: "911 patients with a breathing tube or other advanced airway that worked. After the last one, end-tidal CO2 of 5 or more has to be on the chart, with waveform confirmation where the chart has a place for it.", Needs: []string{"eProcedures.01", "eProcedures.03", "eProcedures.06", "eVitals.16", "eAirway.02", "eAirway.04"}, Of: "charts", look: airway18},
	{ID: "Safety-01", Title: "Went to the scene without lights and siren", Asks: "Every 911 call. Lights and sirens raise the risk of a crash, so more is better, but not every call should do without.", Needs: []string{"eResponse.24"}, Of: "charts",
		look: simple(func(f *Facts) bool { return f.is911() }, func(f *Facts) bool { return slices.Contains(f.ToScene, noLightsScene) }, "No lights or siren.", "Lights or siren were used, or the chart does not say.")},
	{ID: "Safety-02", Title: "Transported without lights and siren", Asks: "Every 911 patient who was cared for and transported.", Needs: []string{"eDisposition.18"}, Of: "charts",
		look: simple(func(f *Facts) bool { return f.is911() && f.cared() && f.went() }, func(f *Facts) bool { return slices.Contains(f.TransportMode, noLightsTrip) }, "No lights or siren.", "Lights or siren were used, or the chart does not say.")},
	{ID: "Safety-04", Title: "Small children ride in a child restraint", Asks: "Patients under 8 who were transported, except in cardiac arrest, with a severe injury, on a long board or with an airway procedure. They have to ride in a car seat or child restraint.", Needs: []string{"ePatient.15", "eDisposition.14"}, Of: "charts", look: safety04},
	{ID: "TTR-01", Title: "Full vitals before leaving a patient at home", Asks: "911 patients who were not transported and not in cardiac arrest. Blood pressure, pulse, oxygen level, breathing rate, and alertness have to be on the chart.", Needs: []string{"eDisposition.30", "eVitals.06", "eVitals.07", "eVitals.10", "eVitals.12", "eVitals.14", "eVitals.23", "eVitals.26"}, Of: "charts",
		look: func(f *Facts) []Result {
			if !f.is911() || f.Transport != "4230009" && f.Transport != "4230013" || f.Arrest == arrestBefore || f.Contact != "" && f.Contact != "4227001" {
				return nil
			}
			return []Result{missing(f, "Full vitals are on the chart.",
				need{"blood pressure", func(v Vital) bool { return v.SBP != nil }}, need{"diastolic pressure", func(v Vital) bool { return v.DBP != nil }}, need{"pulse", func(v Vital) bool { return v.HR != nil }}, need{"oxygen level", func(v Vital) bool { return v.SpO2 != nil }}, need{"breathing rate", func(v Vital) bool { return v.RR != nil }},
				need{"alertness", func(v Vital) bool { return v.GCS != nil || v.AVPU != "" }})}
		}},
}

// status says whether an impression is status epilepticus, as NEMSQA counts it: any G40
// code except those whose sixth character says "without status epilepticus". So "Seizure,
// NOS" (G40.89) counts too.
func status(code string) bool {
	if !starts([]string{code}, "G40") {
		return false
	}
	if len(code) < 7 { // G40.x or G40.xy: NEMSIS's short list says "status epilepticus" for G40.901
		return true
	}
	return !strings.ContainsRune("249", rune(code[6]))
}

type need struct {
	what string
	has  func(Vital) bool
}

func missing(f *Facts, all string, needs ...need) Result {
	var gone []string
	for _, n := range needs {
		if !f.vital(n.has) {
			gone = append(gone, n.what)
		}
	}
	if len(gone) == 0 {
		return Result{Met: true, Group: f.group(), Why: all}
	}
	return Result{Group: f.group(), Why: "Not on the chart: " + and(gone) + "."}
}

func and(s []string) string {
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0]
	}
	out := ""
	for i, x := range s[:len(s)-1] {
		if i > 0 {
			out += ", "
		}
		out += x
	}
	return out + " and " + s[len(s)-1]
}

func (f *Facts) triedTube(codes []string) []Proc {
	var out []Proc
	for _, p := range f.Procs {
		if slices.Contains(codes, p.Code) && !p.Before {
			out = append(out, p)
		}
	}
	return out
}

// lowest is the systolic pressure that counts as safe at an age.
func (f *Facts) lowest() float64 {
	switch {
	case f.AgeYears == nil || *f.AgeYears >= 10:
		return 90
	case *f.AgeYears >= 1:
		return 70 + 2*float64(int(*f.AgeYears))
	case *f.AgeYears*365.25 >= 28:
		return 70
	}
	return 60
}

func (f *Facts) between(from, to time.Time, test func(Vital) bool) bool {
	return f.vital(func(v Vital) bool { return !v.At.IsZero() && !v.At.Before(from) && !v.At.After(to) && test(v) })
}

func airway01(f *Facts) []Result {
	if !f.is911() || f.Arrest == arrestBefore || f.newborn() {
		return nil
	}
	i := slices.IndexFunc(f.Procs, func(p Proc) bool {
		return !p.Before && !p.At.IsZero() && slices.Contains(intubation, p.Code)
	})
	if i < 0 {
		return nil
	}
	p := f.Procs[i] // they are in order of time, so this is the first
	var bad, also []string
	if p.Attempts != nil && *p.Attempts != 1 || p.Success != "yes" {
		bad = append(bad, "it did not work on the first try")
	}
	for _, w := range []struct {
		say      string
		from, to time.Time
	}{{"in the 3 minutes before", p.At.Add(-3 * time.Minute), p.At}, {"in the 5 minutes after", p.At, p.At.Add(5 * time.Minute)}} {
		for _, n := range []struct {
			say   string
			least float64
			of    func(Vital) *float64
		}{{"oxygen level", 90, func(v Vital) *float64 { return v.SpO2 }}, {"systolic pressure", f.lowest(), func(v Vital) *float64 { return v.SBP }}} {
			if !f.between(w.from, w.to, func(v Vital) bool { x := n.of(v); return x != nil && *x >= n.least }) {
				bad = append(bad, fmt.Sprintf("no %s of %g or more %s", n.say, n.least, w.say))
			} else if f.between(w.from, w.to, func(v Vital) bool { return less(n.of(v), n.least) }) {
				also = append(also, fmt.Sprintf("%s under %g %s", n.say, n.least, w.say))
			}
		}
	}
	if len(bad) > 0 {
		return []Result{{Group: f.group(), Why: capital(and(bad)) + "."}}
	}
	why := "It worked on the first try, with safe oxygen and pressure."
	if len(also) > 0 { // the measure asks only for one safe reading
		why += " Also on the chart: " + and(also) + "."
	}
	return []Result{{Met: true, Group: f.group(), Why: why}}
}

func airway05(f *Facts) []Result {
	if !f.is911() || f.Arrest == arrestBefore || f.newborn() {
		return nil
	}
	var out []Result
	for _, p := range f.triedTube(intubation) {
		if p.At.IsZero() {
			continue
		}
		if f.between(p.At.Add(-3*time.Minute), p.At, func(v Vital) bool { return v.SpO2 != nil && *v.SpO2 >= 94 }) {
			out = append(out, Result{Met: true, Group: f.group(), Why: "The oxygen level was 94 or more just before."})
		} else {
			out = append(out, Result{Group: f.group(), Why: "No oxygen level of 94 or more in the 3 minutes before."})
		}
	}
	return out
}

func airway18(f *Facts) []Result {
	if !f.is911() {
		return nil
	}
	var last *Proc
	for _, p := range f.triedTube(slices.Concat(intubation, supraglottic)) {
		if p.Success == "yes" && !p.At.IsZero() {
			last = &p
		}
	}
	if last == nil {
		return nil
	}
	co2 := f.vital(func(v Vital) bool { return !v.At.Before(last.At) && v.ETCO2 != nil && *v.ETCO2 >= 5 })
	wave := len(f.Airways) == 0 || slices.ContainsFunc(f.Airways, func(a Airway) bool { return !a.At.Before(last.At) && slices.Contains(a.How, waveform) })
	switch {
	case co2 && wave:
		return []Result{{Met: true, Group: f.group(), Why: "End-tidal CO2 is on the chart after the airway was placed."}}
	case co2:
		return []Result{{Group: f.group(), Why: "End-tidal CO2 is on the chart, but no waveform confirmation after the airway was placed."}}
	}
	return []Result{{Group: f.group(), Why: "No end-tidal CO2 of 5 or more after the airway was placed."}}
}

func safety04(f *Facts) []Result {
	severe := []string{"2903001", "2903003", "2903005", "2903007", "2903009", "2903011", "2903013", "2903015", "2903017", "2903019", "2903021"}
	air := []string{"16883004", "182682004", "232674004", "232678001", "232682004", "232685002", "304341005", "418613003", "424979004", "427753009", "429161001", "450611000124100"}
	if f.AgeYears == nil || *f.AgeYears >= 8 || !f.went() || f.Arrest == arrestBefore || f.Arrest == arrestAfter || anyOf(f.High, severe...) || f.did(longBoard) || f.did(air...) {
		return nil
	}
	if anyOf(f.Position, "4214001", "4214021", "4214023", "4214025", "4214027") {
		return []Result{{Met: true, Group: "child", Why: "The child rode in a restraint."}}
	}
	return []Result{{Group: "child", Why: "No car seat or child restraint is on the chart."}}
}

// triage says why an injured 911 patient meets the national guide for field triage, or
// "" when the chart shows no reason.
func (f *Facts) triage() string {
	if !f.is911() || f.Injured != "yes" || !f.went() || f.AgeYears == nil {
		return ""
	}
	age := *f.AgeYears
	young, old := age < 10, age >= 65
	switch {
	case f.vital(func(v Vital) bool { return v.Motor != "" && v.Motor >= "1" && v.Motor <= "5" }):
		return "could not follow commands"
	case anyOf(f.Lungs, "3523001", "3523003", "3523011"):
		return "lung sounds or effort"
	case anyOf(f.Chest, "3525005", "3525023", "3525039"):
		return "chest wall"
	case f.vital(func(v Vital) bool { return v.Effort != "" && v.Effort != "3315007" }):
		return "breathing effort"
	case f.did("243142003", "47545007", "429705000", "427753009", "424979004", "232674004", "450601000124103", "241689008", "450611000124100"):
		return "help with breathing"
	case (young || old) && f.vital(func(v Vital) bool { return less(v.SpO2, 90) }):
		return "oxygen level under 90"
	case old && f.vital(func(v Vital) bool { return less(v.SBP, 110) }):
		return "systolic pressure under 110 at 65 or older"
	case !young && f.vital(func(v Vital) bool { return v.HR != nil && v.SBP != nil && *v.HR > *v.SBP }):
		return "pulse higher than the systolic pressure"
	case young && f.vital(func(v Vital) bool { return less(v.RR, 10) || more(v.RR, 29) }):
		return "breathing rate"
	case young && f.vital(func(v Vital) bool { return less(v.SBP, 70+2*age) }):
		return "low pressure for the child's age"
	case anyOf(f.High, "2903001", "2903003", "2903005", "2903009", "2903011", "2903013", "2903015", "2903021", "2903023", "2903033", "2903035", "2903037", "2903039", "2903041") || !young && anyOf(f.High, "2903017", "2903025") || old && anyOf(f.High, "2903027") || !old && !young && anyOf(f.High, "2903019", "2903031") || young && anyOf(f.High, "2903029"):
		return "high-risk triage criteria"
	case anyOf(f.Limbs, "3516043", "3516067") || anyOf(f.Neuro, "3520017", "3520019", "3520043", "3520045"):
		return "weakness or no feeling"
	case f.did("20655006", "24173005", "241731009", "241733007", "241734001", "241735000", "241736004", "398260007", "447686008"):
		return "tourniquet or pressure on a wound"
	case anyOf(f.Moderate, "2904001", "2904007", "2904009", "2904011", "2904013", "2904029", "2904031", "2904035"):
		return "how it happened"
	case more(f.FallFeet, 10):
		return "a fall of more than 10 feet"
	case slices.Contains(f.SceneDelay, "2210011"):
		return "had to be cut out"
	case starts(f.Causes, "V2", "V30", "V31", "V32", "V33", "V34", "V35", "V36", "V37", "V38", "V39", "V80", "V86"):
		return "how it happened"
	}
	return ""
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]-32) + s[1:]
}

// Look gives every measure's results for one chart.
func Look(f *Facts) []Result {
	out := []Result{}
	for _, m := range All {
		for _, r := range m.look(f) {
			r.ID = m.ID
			out = append(out, r)
		}
	}
	return out
}

// ByID gives a measure, or nil.
func ByID(id string) *Measure {
	for i := range All {
		if All[i].ID == id {
			return &All[i]
		}
	}
	return nil
}
