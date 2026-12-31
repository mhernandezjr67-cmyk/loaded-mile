// Package measure works out the national EMS quality measures of the National EMS
// Quality Alliance (NEMSQA) from a care report in NEMSIS 3.5 form.
package measure

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/state/nemsis"
)

// Vital is one set of vital signs. A nil number was not recorded.
type Vital struct {
	At                                                time.Time
	Before                                            bool // taken before this crew arrived
	SBP, DBP, HR, SpO2, RR, ETCO2, Glucose, GCS, Pain *float64
	Motor, AVPU, Effort, StrokeResult, StrokeScale    string
	ECG, Rhythm                                       []string
}

// Med is one medication given.
type Med struct {
	At          time.Time
	Before      bool
	Code, Route string
	Dose        *float64
	Units       string
	By          string
}

// Proc is one procedure.
type Proc struct {
	At       time.Time
	Before   bool
	Code     string
	Attempts *float64
	Success  string // yes, no or blank
	By       string
}

// Airway is one confirmation of an airway device.
type Airway struct {
	At  time.Time
	How []string
}

// Facts is what the measures and the review rules look at.
type Facts struct {
	UUID, Number, Agency string // the chart's own ID, its number, and the agency's number
	Date                 string // YYYY-MM-DD of the call
	Start                time.Time
	Crew                 []string // the crew members' IDs
	Unit                 string

	AgeYears   *float64 // in years, whatever it was written in
	AgeInYears bool     // it was written in years
	Sex        string

	Service              string // eResponse.05
	Mode, ToScene        []string
	SceneDelay           []string
	Injured              string // yes, no or blank
	Complaint            string
	Symptoms             []string
	Primary              string
	Impressions          []string // the primary one first
	Vitals               []Vital
	Meds                 []Med
	Procs                []Proc
	Airways              []Airway
	Lungs, Chest         []string
	Limbs, Neuro, Mental []string
	WeightKG             *float64
	LengthColor          string
	Arrest               string
	High, Moderate       []string // trauma triage
	FallFeet             *float64
	Causes               []string
	TransportMode        []string
	Position             []string
	Alert                []string
	Contact, Eval        string
	Transport            string
	Reason               []string
	Designation          []string
	Destination          string
	Acuity               string
	Asked                bool // the crew asked for a review (eOther.01)

	Times map[string]time.Time // by field name, such as eTimes.06
}

const (
	yes = "9923003"
	no  = "9923001"
)

func texts(n []*nemsis.Node) []string {
	var out []string
	for _, x := range n {
		if t := strings.TrimSpace(x.Text); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func when(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

func number(s string) *float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return nil
	}
	return &v
}

// carbon gives an end-tidal CO2 in mmHg, whichever of the three units it was sent in.
func carbon(n *nemsis.Node) *float64 {
	if n == nil {
		return nil
	}
	v := number(n.Text)
	if v == nil {
		return nil
	}
	switch n.Attr("ETCO2Type") {
	case "3340003": // percent of the air
		*v *= 7.6
	case "3340005": // kPa
		*v *= 7.50062
	}
	*v = math.Round(*v*10) / 10
	return v
}

func yesNo(s string) string {
	switch s {
	case yes:
		return "yes"
	case no:
		return "no"
	}
	return ""
}

// Read takes the facts out of every care report in a NEMSIS file.
func Read(top *nemsis.Node) []*Facts {
	out := []*Facts{}
	for _, h := range top.All("Header") {
		agency := h.Value("DemographicGroup", "dAgency.02")
		for _, p := range h.All("PatientCareReport") {
			out = append(out, facts(p, agency))
		}
	}
	return out
}

func facts(p *nemsis.Node, agency string) *Facts {
	list := func(names ...string) []string { return texts(p.All(names...)) }
	one := func(names ...string) string { return strings.TrimSpace(p.Value(names...)) }
	f := &Facts{
		UUID: p.Attr("UUID"), Number: one("eRecord", "eRecord.01"), Agency: agency,
		Unit: one("eResponse", "eResponse.14"), Service: one("eResponse", "eResponse.ServiceGroup", "eResponse.05"),
		Mode: list("eResponse", "eResponse.23"), ToScene: list("eResponse", "eResponse.24"), SceneDelay: list("eResponse", "eResponse.10"),
		Complaint: one("eSituation", "eSituation.PatientComplaintGroup", "eSituation.04"),
		Primary:   one("eSituation", "eSituation.11"), Symptoms: append(list("eSituation", "eSituation.09"), list("eSituation", "eSituation.10")...),
		Impressions: append(list("eSituation", "eSituation.11"), list("eSituation", "eSituation.12")...),
		Acuity:      one("eSituation", "eSituation.13"),
		Lungs:       list("eExam", "eExam.AssessmentGroup", "eExam.LungGroup", "eExam.23"), Chest: list("eExam", "eExam.AssessmentGroup", "eExam.ChestGroup", "eExam.25"),
		Limbs: list("eExam", "eExam.AssessmentGroup", "eExam.ExtremityGroup", "eExam.16"),
		Neuro: list("eExam", "eExam.AssessmentGroup", "eExam.20"), Mental: list("eExam", "eExam.AssessmentGroup", "eExam.19"),
		WeightKG: number(one("eExam", "eExam.01")), LengthColor: one("eExam", "eExam.02"),
		Arrest: one("eArrest", "eArrest.01"),
		High:   list("eInjury", "eInjury.03"), Moderate: list("eInjury", "eInjury.04"), Causes: list("eInjury", "eInjury.01"), FallFeet: number(one("eInjury", "eInjury.09")),
		TransportMode: list("eDisposition", "eDisposition.18"), Position: list("eDisposition", "eDisposition.14"), Alert: list("eDisposition", "eDisposition.HospitalTeamActivationGroup", "eDisposition.24"),
		Contact: one("eDisposition", "eDisposition.IncidentDispositionGroup", "eDisposition.27"), Eval: one("eDisposition", "eDisposition.IncidentDispositionGroup", "eDisposition.28"),
		Transport: one("eDisposition", "eDisposition.IncidentDispositionGroup", "eDisposition.30"), Reason: list("eDisposition", "eDisposition.IncidentDispositionGroup", "eDisposition.31"),
		Designation: list("eDisposition", "eDisposition.23"), Destination: one("eDisposition", "eDisposition.DestinationGroup", "eDisposition.01"),
		Asked: one("eOther", "eOther.01") == yes,
		Times: map[string]time.Time{},
	}
	switch one("eSituation", "eSituation.02") {
	case "9922005":
		f.Injured = "yes"
	case "9922001":
		f.Injured = "no"
	}
	switch one("ePatient", "ePatient.25") + one("ePatient", "ePatient.13") {
	case "9919001", "9906001":
		f.Sex = "female"
	case "9919003", "9906003":
		f.Sex = "male"
	}
	if a := number(one("ePatient", "ePatient.AgeGroup", "ePatient.15")); a != nil {
		per := map[string]float64{"2516009": 1, "2516007": 12, "2516001": 365.25, "2516003": 365.25 * 24, "2516005": 365.25 * 24 * 60}[one("ePatient", "ePatient.AgeGroup", "ePatient.16")]
		if per > 0 {
			v := *a / per
			f.AgeYears, f.AgeInYears = &v, per == 1
		}
	}
	for _, c := range p.All("eCrew", "eCrew.CrewGroup", "eCrew.01") {
		if t := strings.TrimSpace(c.Text); t != "" && !slices.Contains(f.Crew, t) {
			f.Crew = append(f.Crew, t)
		}
	}
	if e := p.One("eTimes"); e != nil {
		for _, t := range e.Kids {
			if x := when(t.Text); !x.IsZero() {
				f.Times[t.Name] = x
			}
		}
	}
	for _, name := range []string{"eTimes.03", "eTimes.01", "eTimes.02", "eTimes.05", "eTimes.06", "eTimes.07"} {
		if t, ok := f.Times[name]; ok {
			f.Start, f.Date = t, t.Format(time.DateOnly)
			break
		}
	}
	for _, g := range p.All("eVitals", "eVitals.VitalGroup") {
		n := func(names ...string) *float64 { return number(g.Value(names...)) }
		v := Vital{At: when(g.Value("eVitals.01")), Before: g.Value("eVitals.02") == yes,
			SBP: n("eVitals.BloodPressureGroup", "eVitals.06"), DBP: n("eVitals.BloodPressureGroup", "eVitals.07"), HR: n("eVitals.HeartRateGroup", "eVitals.10"),
			SpO2: n("eVitals.12"), RR: n("eVitals.14"), ETCO2: carbon(g.One("eVitals.16")), Glucose: n("eVitals.18"), GCS: n("eVitals.GlasgowScoreGroup", "eVitals.23"), Pain: n("eVitals.PainScaleGroup", "eVitals.27"),
			Motor: strings.TrimSpace(g.Value("eVitals.GlasgowScoreGroup", "eVitals.21")), AVPU: strings.TrimSpace(g.Value("eVitals.26")), Effort: strings.TrimSpace(g.Value("eVitals.15")),
			StrokeResult: strings.TrimSpace(g.Value("eVitals.StrokeScaleGroup", "eVitals.29")), StrokeScale: strings.TrimSpace(g.Value("eVitals.StrokeScaleGroup", "eVitals.30")),
			ECG: texts(g.All("eVitals.CardiacRhythmGroup", "eVitals.04")), Rhythm: texts(g.All("eVitals.CardiacRhythmGroup", "eVitals.03"))}
		if strings.TrimSpace(g.Value("eVitals.18")) == "Low" { // the meter's own word for too low to measure
			z := 0.0
			v.Glucose = &z
		}
		f.Vitals = append(f.Vitals, v)
	}
	slices.SortStableFunc(f.Vitals, func(a, b Vital) int { return a.At.Compare(b.At) })
	for _, g := range p.All("eMedications", "eMedications.MedicationGroup") {
		m := Med{At: when(g.Value("eMedications.01")), Before: g.Value("eMedications.02") == yes, Code: strings.TrimSpace(g.Value("eMedications.03")), Route: strings.TrimSpace(g.Value("eMedications.04")),
			Dose: number(g.Value("eMedications.DosageGroup", "eMedications.05")), Units: strings.TrimSpace(g.Value("eMedications.DosageGroup", "eMedications.06")), By: strings.TrimSpace(g.Value("eMedications.09"))}
		if g.One("eMedications.03") != nil && g.One("eMedications.03").Attr("PN") == "" && m.Code != "" { // a refused one was not given
			f.Meds = append(f.Meds, m)
		}
	}
	slices.SortStableFunc(f.Meds, func(a, b Med) int { return a.At.Compare(b.At) })
	for _, g := range p.All("eProcedures", "eProcedures.ProcedureGroup") {
		x := Proc{At: when(g.Value("eProcedures.01")), Before: g.Value("eProcedures.02") == yes, Code: strings.TrimSpace(g.Value("eProcedures.03")), Attempts: number(g.Value("eProcedures.05")), Success: yesNo(strings.TrimSpace(g.Value("eProcedures.06"))), By: strings.TrimSpace(g.Value("eProcedures.09"))}
		if g.One("eProcedures.03") != nil && g.One("eProcedures.03").Attr("PN") == "" && x.Code != "" {
			f.Procs = append(f.Procs, x)
		}
	}
	slices.SortStableFunc(f.Procs, func(a, b Proc) int { return a.At.Compare(b.At) })
	for _, g := range p.All("eAirway", "eAirway.AirwayGroup", "eAirway.ConfirmationGroup") {
		f.Airways = append(f.Airways, Airway{when(g.Value("eAirway.02")), texts(g.All("eAirway.04"))})
	}
	return f
}

// Adult and Minor say which side of 18 the patient is. Both are false when the age is
// not on the chart.
func (f *Facts) Adult() bool { return f.AgeYears != nil && *f.AgeYears >= 18 }

// Minor is under 18.
func (f *Facts) Minor() bool { return f.AgeYears != nil && *f.AgeYears < 18 }

func (f *Facts) newborn() bool { return f.AgeYears != nil && *f.AgeYears < 1/365.25 }

func anyOf[T comparable](have []T, want ...T) bool {
	return slices.ContainsFunc(have, func(x T) bool { return slices.Contains(want, x) })
}

func (f *Facts) vital(test func(Vital) bool) bool { return slices.ContainsFunc(f.Vitals, test) }

func (f *Facts) gave(codes ...string) bool {
	return slices.ContainsFunc(f.Meds, func(m Med) bool { return slices.Contains(codes, m.Code) })
}

func (f *Facts) did(codes ...string) bool {
	return slices.ContainsFunc(f.Procs, func(p Proc) bool { return slices.Contains(codes, p.Code) })
}

func less[T cmp.Ordered](p *T, x T) bool { return p != nil && *p < x }
func more[T cmp.Ordered](p *T, x T) bool { return p != nil && *p > x }

func starts(codes []string, with ...string) bool {
	return slices.ContainsFunc(codes, func(c string) bool {
		return slices.ContainsFunc(with, func(w string) bool { return strings.HasPrefix(strings.ToUpper(c), w) })
	})
}
