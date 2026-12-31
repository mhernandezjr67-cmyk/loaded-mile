package chart

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/quality/measure"
	"loadedmile/state/nemsis"
)

// Story is a call in order of time, for the picture above the chart.
type Story struct {
	Age    string    `json:"age"`
	Sex    string    `json:"sex"`
	Times  []Moment  `json:"times"`
	Vitals []Reading `json:"vitals"`
	Events []Moment  `json:"events"`
}

// Moment is something that happened at a time.
type Moment struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // time, medication or procedure
	Text string    `json:"text"`
}

// Reading is one set of vital signs. What was not taken is null.
type Reading struct {
	At      time.Time `json:"at"`
	Before  bool      `json:"before"` // before this crew came
	SBP     *float64  `json:"sbp"`
	DBP     *float64  `json:"dbp"`
	HR      *float64  `json:"hr"`
	RR      *float64  `json:"rr"`
	SpO2    *float64  `json:"spo2"`
	ETCO2   *float64  `json:"etco2"` // mmHg
	Glucose *float64  `json:"glucose"`
	GCS     *float64  `json:"gcs"`
	Pain    *float64  `json:"pain"`
}

var moments = [][2]string{{"eTimes.01", "Call received"}, {"eTimes.03", "Unit told"}, {"eTimes.05", "On the way"}, {"eTimes.06", "On the scene"}, {"eTimes.07", "At the patient"}, {"eTimes.09", "Left the scene"}, {"eTimes.11", "At the destination"}, {"eTimes.12", "Handed over"}, {"eTimes.13", "Back in service"}}

// Tell puts a call in order.
func Tell(f *measure.Facts) Story {
	d := nemsis.D()
	s := Story{Age: f.Age(), Sex: f.Sex, Times: []Moment{}, Vitals: []Reading{}, Events: []Moment{}}
	for _, m := range moments {
		if t, ok := f.Times[m[0]]; ok {
			s.Times = append(s.Times, Moment{t, "time", m[1]})
		}
	}
	for _, v := range f.Vitals {
		if v.At.IsZero() {
			continue
		}
		s.Vitals = append(s.Vitals, Reading{v.At, v.Before, v.SBP, v.DBP, v.HR, v.RR, v.SpO2, v.ETCO2, v.Glucose, v.GCS, v.Pain})
	}
	for _, m := range f.Meds {
		if m.At.IsZero() {
			continue
		}
		t := name(d.Say("Medication", m.Code), d.Say("snomed", m.Code), m.Code)
		if m.Dose != nil {
			t += " " + dose(*m.Dose) + " " + short(d.Say("MedicationDosageUnits", m.Units))
		}
		if m.Route != "" {
			t += ", " + d.Say("CurrentMedicationAdministrationRoute", m.Route)
		}
		if m.Before {
			t += " (before this crew)"
		}
		s.Events = append(s.Events, Moment{m.At, "medication", strings.TrimSpace(t)})
	}
	for _, p := range f.Procs {
		if p.At.IsZero() {
			continue
		}
		t := name(d.Say("snomed", p.Code), "", p.Code)
		if p.Attempts != nil && *p.Attempts > 1 {
			t += ", " + dose(*p.Attempts) + " tries"
		}
		if p.Success == "no" {
			t += ", did not work"
		}
		if p.Before {
			t += " (before this crew)"
		}
		s.Events = append(s.Events, Moment{p.At, "procedure", t})
	}
	slices.SortStableFunc(s.Events, func(a, b Moment) int { return a.At.Compare(b.At) })
	slices.SortStableFunc(s.Times, func(a, b Moment) int { return a.At.Compare(b.At) })
	return s
}

// name takes the first of the words that is more than the code itself.
func name(a, b, code string) string {
	if a != code && a != "" {
		return a
	}
	if b != code && b != "" {
		return b
	}
	return cmp.Or(code, "Not named")
}

func dose(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// short takes the letters out of a unit such as Milligrams (mg).
func short(unit string) string {
	_, in, ok := strings.Cut(unit, "(")
	if !ok {
		return unit
	}
	in, _, _ = strings.Cut(strings.TrimRight(in, ")"), " [")
	return in
}
