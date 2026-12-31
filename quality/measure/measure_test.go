package measure

import (
	"strings"
	"testing"
	"time"
)

func p(v float64) *float64 { return &v }

var t0 = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func result(f *Facts, id string) (counted, met bool, why string) {
	for _, r := range Look(f) {
		if r.ID == id {
			return true, r.Met, r.Why
		}
	}
	return false, false, ""
}

// One plain example for each measure, by hand: the chart that meets it, and the one
// thing whose absence makes it fail. The comparison with another program is in
// tools/compare; this is for a person to read.
func TestByHand(t *testing.T) {
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	base := func() *Facts {
		return &Facts{Service: "2205001", Eval: careGiven, Transport: "4230001", Injured: "no", AgeYears: p(50), Arrest: "3001001", Contact: "4227001"}
	}
	full := Vital{At: at(10), SBP: p(120), DBP: p(70), HR: p(80), RR: p(16), SpO2: p(97), GCS: p(15), AVPU: alert}
	tube := Proc{At: at(20), Code: "112798008", Attempts: p(1), Success: "yes"}
	around := []Vital{{At: at(18), SpO2: p(98), SBP: p(120)}, {At: at(23), SpO2: p(97), SBP: p(118), ETCO2: p(38)}}
	for _, c := range []struct {
		id         string
		make, lose func(*Facts)
		says       string
	}{
		{"Stroke-01", func(f *Facts) {
			f.Impressions, f.Vitals = []string{"I63.9"}, []Vital{{StrokeScale: "3330001", GCS: p(14)}}
		}, func(f *Facts) { f.Vitals[0].StrokeScale = "" }, "No stroke scale"},
		{"Hypoglycemia-01", func(f *Facts) {
			f.Impressions, f.Vitals, f.Meds = []string{"E16.2"}, []Vital{{GCS: p(9)}}, []Med{{Code: "4850"}}
		}, func(f *Facts) { f.Meds = nil }, "No glucose"},
		{"Seizure-02", func(f *Facts) { f.Impressions, f.Meds = []string{"G40.901"}, []Med{{Code: "6960"}} }, func(f *Facts) { f.Meds = nil }, "No diazepam"},
		{"Asthma-01", func(f *Facts) { f.Impressions, f.Meds = []string{"J45"}, []Med{{Code: "435"}} }, func(f *Facts) { f.Meds[0].Code = "7806" }, "No albuterol"},
		{"Respiratory-01", func(f *Facts) { f.Impressions, f.Vitals = []string{"R06.02"}, []Vital{full} }, func(f *Facts) { f.Vitals[0].RR = nil }, "breathing rate"},
		{"Respiratory-02", func(f *Facts) { f.Vitals, f.Meds = []Vital{{SpO2: p(89)}}, []Med{{Code: oxygen}} }, func(f *Facts) { f.Meds = nil }, "no oxygen"},
		{"Syncope-01", func(f *Facts) { f.Symptoms, f.Vitals = []string{"R55"}, []Vital{{ECG: []string{"3304007"}}} }, func(f *Facts) { f.Vitals[0].ECG = []string{"3304001"} }, "No 12-lead"},
		{"TBI-01", func(f *Facts) {
			f.Impressions, f.Vitals = []string{"S09.90"}, []Vital{{GCS: p(13), SBP: p(120), SpO2: p(96), ETCO2: p(38)}}
		}, func(f *Facts) { f.Vitals[0].ETCO2 = nil }, "end-tidal CO2"},
		{"Trauma-01", func(f *Facts) { f.Injured, f.Vitals = "yes", []Vital{{GCS: p(15), Pain: p(0)}} }, func(f *Facts) { f.Vitals[0].Pain = nil }, "No pain score"},
		{"Trauma-03", func(f *Facts) {
			f.Injured, f.Vitals = "yes", []Vital{{At: at(5), Pain: p(8)}, {At: at(20), Pain: p(5)}}
		}, func(f *Facts) { f.Vitals[1].Pain = p(8) }, "from 8 to 8"},
		{"Trauma-04", func(f *Facts) { f.Injured, f.High, f.Designation = "yes", []string{"2903013"}, []string{"9908021"} }, func(f *Facts) { f.Designation = []string{"9908007"} }, "does not show a trauma center"},
		{"Trauma-08", func(f *Facts) { f.Injured, f.Vitals = "yes", []Vital{full} }, func(f *Facts) { f.Vitals[0].GCS = nil }, "coma score"},
		{"Trauma-14", func(f *Facts) { f.Injured, f.High, f.Alert = "yes", []string{"2903013"}, []string{"4224003"} }, func(f *Facts) { f.Alert = []string{"4224015"} }, "No trauma alert"},
		{"Pediatrics-03b", func(f *Facts) { f.AgeYears, f.WeightKG, f.Meds = p(6), p(20), []Med{{Code: "4337", Route: "9927031"}} }, func(f *Facts) { f.WeightKG = nil }, "no weight"},
		{"Airway-01", func(f *Facts) { f.Procs, f.Vitals = []Proc{tube}, append([]Vital{}, around...) }, func(f *Facts) { f.Vitals[1].SpO2 = p(85) }, "5 minutes after"},
		{"Airway-05", func(f *Facts) { f.Procs, f.Vitals = []Proc{tube}, append([]Vital{}, around...) }, func(f *Facts) { f.Vitals[0].SpO2 = p(93) }, "94 or more"},
		{"Airway-18", func(f *Facts) { f.Procs, f.Vitals = []Proc{tube}, append([]Vital{}, around...) }, func(f *Facts) { f.Vitals[1].ETCO2 = p(4) }, "No end-tidal CO2"},
		{"Safety-01", func(f *Facts) { f.ToScene = []string{noLightsScene} }, func(f *Facts) { f.ToScene = []string{"2224015"} }, "were used"},
		{"Safety-02", func(f *Facts) { f.TransportMode = []string{noLightsTrip} }, func(f *Facts) { f.TransportMode = nil }, "does not say"},
		{"Safety-04", func(f *Facts) { f.AgeYears, f.Position = p(3), []string{"4214021"} }, func(f *Facts) { f.Position = []string{"4214015"} }, "No car seat"},
		{"TTR-01", func(f *Facts) { f.Transport, f.Vitals = "4230009", []Vital{full} }, func(f *Facts) { f.Vitals[0].HR, f.Vitals[0].DBP = nil, nil }, "diastolic pressure and pulse"},
	} {
		f := base()
		c.make(f)
		if counted, met, why := result(f, c.id); !counted || !met {
			t.Errorf("%s: counted %v, met %v: %s", c.id, counted, met, why)
		}
		c.lose(f)
		if counted, met, why := result(f, c.id); !counted || met || !strings.Contains(why, c.says) {
			t.Errorf("%s without it: counted %v, met %v: %s", c.id, counted, met, why)
		}
		f.Service = "2205005" // a transfer between hospitals
		if counted, _, _ := result(f, c.id); counted && c.id != "Safety-04" {
			t.Errorf("%s counts a transfer", c.id)
		}
	}
	if len(All) != 21 {
		t.Errorf("%d measures", len(All))
	}
}

func TestReasons(t *testing.T) {
	min := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	has := func(f *Facts, code string) string {
		for _, w := range Why(f) {
			if w.Code == code {
				return w.Detail
			}
		}
		return ""
	}
	plain := func() *Facts {
		return &Facts{Service: "2205001", Eval: careGiven, Transport: "4230001", Contact: "4227001", AgeYears: p(50), Impressions: []string{"R10.84"}, Times: map[string]time.Time{"eTimes.06": min(0), "eTimes.07": min(1), "eTimes.09": min(14), "eTimes.11": min(30)},
			Vitals: []Vital{{At: min(2), SBP: p(130), HR: p(80), GCS: p(15), SpO2: p(97)}, {At: min(20), SBP: p(128), HR: p(80), GCS: p(15), SpO2: p(97)}}}
	}
	if w := Why(plain()); len(w) != 0 {
		t.Errorf("a plain call: %v", w)
	}
	for _, c := range []struct {
		code string
		do   func(*Facts)
		says string
	}{
		{"asked", func(f *Facts) { f.Asked = true }, "Asked"}, {"arrest", func(f *Facts) { f.Arrest = arrestAfter }, "After EMS"}, {"arrest", func(f *Facts) { f.Procs = []Proc{{Code: "89666000"}} }, "compressions"},
		{"airway", func(f *Facts) {
			f.Procs = []Proc{{Code: "112798008", Attempts: p(2), Success: "no"}, {Code: "424979004", Success: "yes"}}
		}, "3 tries, placed"},
		{"paralytic", func(f *Facts) { f.Meds = []Med{{Code: "68139"}} }, "Rocuronium"}, {"shock", func(f *Facts) { f.Procs = []Proc{{Code: "18590009"}} }, "Pacing"}, {"rare", func(f *Facts) { f.Procs = []Proc{{Code: "182705007"}} }, "Needle"},
		{"refusal", func(f *Facts) { f.Transport, f.Vitals[0].SBP = "4230009", p(82) }, "Systolic pressure 82"}, {"refusal", func(f *Facts) { f.Transport, f.Impressions = "4230009", []string{"R07.9"} }, "Chest pain"}, {"refusal", func(f *Facts) { f.Transport, f.AgeYears = "4230013", p(1) }, "Under 3"},
		{"worse", func(f *Facts) { f.Vitals[1].GCS = p(11) }, "Coma score 15 to 11"}, {"worse", func(f *Facts) { f.Vitals[1].SpO2 = p(84) }, "Oxygen level 97 to 84"},
		{"stroke", func(f *Facts) { f.Impressions = []string{"I63.9"} }, "no alert on the chart, 14 minutes"}, {"stemi", func(f *Facts) { f.Vitals[0].Rhythm, f.Alert = []string{"9901053"}, []string{"4224013"} }, "STEMI alert called in"},
		{"trauma", func(f *Facts) { f.Injured, f.High = "yes", []string{"2903013"} }, "High-risk"}, {"child", func(f *Facts) { f.AgeYears = p(0.25) }, "Age 3 months"}, {"childmed", func(f *Facts) { f.AgeYears, f.Meds = p(7), []Med{{Code: "161"}} }, "no weight"},
		{"birth", func(f *Facts) { f.Procs = []Proc{{Code: "22633006"}} }, "Delivery"}, {"restraint", func(f *Facts) { f.Procs = []Proc{{Code: "386423001"}} }, "Physical"}, {"opioid", func(f *Facts) { f.Meds = []Med{{Code: "4337"}, {Code: "7052"}} }, "Fentanyl and morphine"},
		{"sedative", func(f *Facts) { f.Meds = []Med{{Code: "6130"}} }, "Ketamine"}, {"vitals", func(f *Facts) { f.Vitals = f.Vitals[:1] }, "1 set"},
	} {
		f := plain()
		c.do(f)
		if got := has(f, c.code); !strings.Contains(got, c.says) {
			t.Errorf("%s: %q, wanted %q in it; all: %v", c.code, got, c.says, Why(f))
		}
	}
	f := plain()
	f.Meds = []Med{{Code: "4337", Before: true}}
	if has(f, "opioid") != "" {
		t.Error("what another crew gave counts for this one")
	}
}
