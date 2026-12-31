package measure

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Reason is something about a chart that the medical director may want a person to look
// at. It never says that anything was done wrong.
type Reason struct {
	Code  string              `json:"code"`
	Title string              `json:"title"`
	Hint  string              `json:"hint"`  // what makes a chart count, in words
	First bool                `json:"first"` // looked at before the others
	Share int                 `json:"share"` // the percent of such charts to look at, unless the director says otherwise
	look  func(*Facts) string // what was found, or nothing
}

// Found is a reason with what was found on one chart.
type Found struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

var (
	opioids     = map[string]string{"4337": "fentanyl", "7052": "morphine", "3423": "hydromorphone"}
	sedatives   = map[string]string{"6130": "ketamine", "6960": "midazolam", "6470": "lorazepam", "3322": "diazepam", "4177": "etomidate"}
	paralytics  = map[string]string{"68139": "rocuronium", "10154": "succinylcholine"}
	compression = []string{"89666000", "429283006"}
	shocks      = map[string]string{"250980009": "cardioversion", "450661000124102": "AED shock", "426220008": "manual defibrillation", "18590009": "pacing"}
	rare        = map[string]string{"182705007": "needle decompression", "116859006": "blood given", "20655006": "tourniquet", "232692002": "surgical airway", "765173000": "surgical airway", "430824005": "bone needle"}
	stemi       = []string{"9901051", "9901053", "9901055", "9901057", "9901058"}
)

func (f *Facts) names(from map[string]string) string {
	var out []string
	add := func(code string) {
		if n := from[code]; n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	for _, m := range f.Meds {
		if !m.Before {
			add(m.Code)
		}
	}
	for _, p := range f.Procs {
		if !p.Before {
			add(p.Code)
		}
	}
	return and(out)
}

func (f *Facts) child(under float64) bool { return f.AgeYears != nil && *f.AgeYears < under }

// worrying names the readings of a grown patient that are far from normal. For a
// child, whose normal readings change with age, it names only what is low at any age.
func (f *Facts) worrying() string {
	low := map[string]float64{}
	var out []string
	say := func(name, form string, v *float64, bad bool) {
		if v == nil || !bad {
			return
		}
		if _, again := low[name]; !again {
			low[name] = *v
			out = append(out, fmt.Sprintf(form, *v))
		}
	}
	grown := !f.child(16)
	for _, v := range f.Vitals {
		say("sbp", "systolic pressure %g", v.SBP, less(v.SBP, f.lowest()) || grown && more(v.SBP, 210))
		say("hr", "pulse %g", v.HR, grown && (less(v.HR, 45) || more(v.HR, 125)))
		say("spo2", "oxygen level %g", v.SpO2, less(v.SpO2, 90))
		say("rr", "breathing rate %g", v.RR, grown && (less(v.RR, 9) || more(v.RR, 28)))
		say("glucose", "blood sugar %g", v.Glucose, less(v.Glucose, 60) || more(v.Glucose, 400))
		say("gcs", "coma score %g", v.GCS, less(v.GCS, 14))
	}
	return and(out)
}

func (f *Facts) minutes(from, to string) (int, bool) {
	a, ok1 := f.Times[from]
	b, ok2 := f.Times[to]
	if !ok1 || !ok2 || b.Before(a) {
		return 0, false
	}
	return int(b.Sub(a) / time.Minute), true
}

func (f *Facts) isStroke() bool { return starts(f.Impressions, "I60", "I61", "I63", "G45", "G46") }
func (f *Facts) isSTEMI() bool {
	return starts(f.Impressions, "I21.0", "I21.1", "I21.2", "I21.3") || f.vital(func(v Vital) bool { return anyOf(v.Rhythm, stemi...) })
}

func (f *Facts) arrest() bool {
	return f.Arrest == arrestBefore || f.Arrest == arrestAfter || f.did(compression...)
}

// Reasons lists every reason this program knows, in the order they are shown.
var Reasons = []Reason{
	{Code: "asked", Title: "The crew asked for a review", Hint: "The chart says that a review is requested.", First: true, Share: 100, look: func(f *Facts) string {
		if f.Asked {
			return "Asked for on the chart"
		}
		return ""
	}},
	{Code: "arrest", Title: "Cardiac arrest", Hint: "Cardiac arrest on the chart, or chest compressions.", First: true, Share: 100, look: func(f *Facts) string {
		switch {
		case f.Arrest == arrestAfter:
			return "After EMS arrived"
		case f.Arrest == arrestBefore:
			return "Before EMS arrived"
		case f.arrest():
			return "Chest compressions"
		}
		return ""
	}},
	{Code: "airway", Title: "Breathing tube or other advanced airway", Hint: "Any try, whether it worked or not.", First: true, Share: 100, look: func(f *Facts) string {
		n, worked := 0, false
		for _, p := range f.triedTube(slices.Concat(intubation, supraglottic, []string{"232692002", "765173000"})) {
			worked = worked || p.Success == "yes"
			if p.Attempts != nil {
				n += int(min(max(*p.Attempts, 1), 20))
			} else {
				n++
			}
		}
		if n == 0 {
			return ""
		}
		t := "1 try"
		if n > 1 {
			t = fmt.Sprintf("%d tries", n)
		}
		if worked {
			return t + ", placed"
		}
		return t + ", not marked as placed"
	}},
	{Code: "paralytic", Title: "Paralyzing medication", Hint: "Rocuronium or succinylcholine.", First: true, Share: 100, look: func(f *Facts) string { return capital(f.names(paralytics)) }},
	{Code: "shock", Title: "Electrical treatment", Hint: "Defibrillation, cardioversion or pacing.", First: true, Share: 100, look: func(f *Facts) string { return capital(f.names(shocks)) }},
	{Code: "rare", Title: "Rarely done procedure", Hint: "Needle decompression, tourniquet, surgical airway or blood.", First: true, Share: 100, look: func(f *Facts) string { return capital(f.names(rare)) }},
	{Code: "refusal", Title: "Not transported, with a sign of risk", Hint: "The patient stayed, and had a reading far from normal, got a medication, is under 3, or had chest pain, stroke signs, fainting, a seizure or trouble breathing.", First: true, Share: 100, look: func(f *Facts) string {
		if f.Transport != "4230009" && f.Transport != "4230013" || f.Arrest == arrestBefore || f.Contact != "" && f.Contact != "4227001" {
			return ""
		}
		var why []string
		if w := f.worrying(); w != "" {
			why = append(why, w)
		}
		if f.child(3) {
			why = append(why, "under 3 years old")
		}
		if slices.ContainsFunc(f.Meds, func(m Med) bool { return !m.Before && m.Code != oxygen }) {
			why = append(why, "a medication was given")
		}
		both := append(slices.Clone(f.Impressions), f.Symptoms...)
		for _, x := range []struct {
			say   string
			codes []string
		}{{"chest pain", []string{"R07", "I20", "I21"}}, {"stroke signs", []string{"I6", "G45", "G46"}}, {"fainting", []string{"R55"}}, {"a seizure", []string{"G40", "R56"}}, {"trouble breathing", []string{"R06.0", "J45", "J96", "J44", "I50"}}} {
			if starts(both, x.codes...) {
				why = append(why, x.say)
			}
		}
		return capital(strings.Join(why, "; "))
	}},
	{Code: "worse", Title: "Got worse while with the crew", Hint: "The coma score fell by 2 or more, or the pressure or oxygen level fell from safe to low.", First: true, Share: 100, look: func(f *Facts) string {
		var gcs, sbp, spo2 []float64
		for _, v := range f.Vitals {
			for _, x := range []struct {
				p  *float64
				to *[]float64
			}{{v.GCS, &gcs}, {v.SBP, &sbp}, {v.SpO2, &spo2}} {
				if x.p != nil && !v.Before {
					*x.to = append(*x.to, *x.p)
				}
			}
		}
		var why []string
		ends := func(l []float64) (float64, float64) { return l[0], l[len(l)-1] }
		if len(gcs) > 1 {
			if a, b := ends(gcs); b <= a-2 {
				why = append(why, fmt.Sprintf("coma score %g to %g", a, b))
			}
		}
		if len(sbp) > 1 {
			if a, b := ends(sbp); a >= f.lowest() && b < f.lowest() {
				why = append(why, fmt.Sprintf("systolic pressure %g to %g", a, b))
			}
		}
		if len(spo2) > 1 {
			if a, b := ends(spo2); a >= 94 && b < 90 {
				why = append(why, fmt.Sprintf("oxygen level %g to %g", a, b))
			}
		}
		return capital(and(why))
	}},
	{Code: "stroke", Title: "Stroke", Hint: "A stroke or TIA impression, or a stroke alert.", Share: 100, look: func(f *Facts) string {
		return timed(f, f.isStroke(), slices.Contains(f.Alert, "4224015"), "Stroke")
	}},
	{Code: "stemi", Title: "Heart attack on the ECG", Hint: "A STEMI impression or rhythm, or a STEMI alert.", Share: 100, look: func(f *Facts) string {
		return timed(f, f.isSTEMI(), slices.Contains(f.Alert, "4224013"), "STEMI")
	}},
	{Code: "trauma", Title: "Badly hurt", Hint: "Meets the national field triage guide, or a trauma alert.", Share: 100, look: func(f *Facts) string {
		why := f.triage()
		alerted := anyOf(f.Alert, "4224003", "4224017", "4224011")
		if why == "" && !alerted {
			return ""
		}
		t := capital(why)
		if t == "" {
			t = "Trauma alert"
		}
		if m, ok := f.minutes("eTimes.06", "eTimes.09"); ok {
			t += fmt.Sprintf(", %d minutes on the scene", m)
		}
		return t
	}},
	{Code: "child", Title: "Small child", Hint: "Under 5 and cared for or transported.", Share: 100, look: func(f *Facts) string {
		if !f.child(5) || !f.went() && !f.cared() {
			return ""
		}
		return "Age " + f.Age()
	}},
	{Code: "childmed", Title: "Medication for a child", Hint: "Any medication but oxygen for a patient under 14.", Share: 100, look: func(f *Facts) string {
		if !f.child(14) {
			return ""
		}
		for _, m := range f.Meds {
			if !m.Before && m.Code != oxygen {
				t := "Age " + f.Age()
				if f.WeightKG != nil {
					return t + fmt.Sprintf(", %g kg", *f.WeightKG)
				}
				if f.LengthColor == "" {
					return t + ", no weight on the chart"
				}
				return t
			}
		}
		return ""
	}},
	{Code: "birth", Title: "Birth", Hint: "A delivery by the crew, or a newborn.", First: true, Share: 100, look: func(f *Facts) string {
		if f.did("22633006", "236973005") || starts(f.Impressions, "O80", "Z38", "O60", "O63") {
			return "Delivery or newborn"
		}
		return ""
	}},
	{Code: "restraint", Title: "Patient restrained", Hint: "Physical restraint, or a sedative for agitation.", First: true, Share: 100, look: func(f *Facts) string {
		if f.did("386423001") {
			return "Physical restraint"
		}
		if starts(f.Impressions, "R45.1", "F10.23", "R41.0") && f.names(sedatives) != "" {
			return "Sedative for agitation: " + f.names(sedatives)
		}
		return ""
	}},
	{Code: "opioid", Title: "Opioid given", Hint: "Fentanyl, morphine or hydromorphone.", Share: 10, look: func(f *Facts) string { return capital(f.names(opioids)) }},
	{Code: "sedative", Title: "Sedative given", Hint: "Ketamine, midazolam, lorazepam, diazepam or etomidate.", Share: 50, look: func(f *Facts) string { return capital(f.names(sedatives)) }},
	{Code: "vitals", Title: "Few vital signs", Hint: "Transported and cared for, 10 minutes or more with the patient, and fewer than 2 sets with a pressure and a pulse.", Share: 25, look: func(f *Facts) string {
		if !f.is911() || !f.went() || !f.cared() {
			return ""
		}
		if m, ok := f.minutes("eTimes.07", "eTimes.11"); !ok || m < 10 {
			return ""
		}
		n := 0
		for _, v := range f.Vitals {
			if v.SBP != nil && v.HR != nil && !v.Before {
				n++
			}
		}
		switch n {
		case 0:
			return "No set with a pressure and a pulse"
		case 1:
			return "1 set"
		}
		return ""
	}},
}

func timed(f *Facts, is, alerted bool, name string) string {
	if !is && !alerted {
		return ""
	}
	t := name + " impression"
	switch {
	case is && alerted:
		t = name + " alert called in"
	case alerted:
		t = name + " alert, no such impression"
	case f.went():
		t += ", no alert on the chart"
	}
	if m, ok := f.minutes("eTimes.06", "eTimes.09"); ok {
		t += fmt.Sprintf(", %d minutes on the scene", m)
	}
	return t
}

// Age gives the age in words.
func (f *Facts) Age() string {
	if f.AgeYears == nil {
		return "not on the chart"
	}
	y := *f.AgeYears
	say := func(n float64, unit string) string {
		n = float64(int(n + 1e-6))
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%g %ss", n, unit)
	}
	switch {
	case y >= 2:
		return say(y, "year")
	case y*12 >= 1:
		return say(y*12, "month")
	case y*365.25 >= 1:
		return say(y*365.25, "day")
	}
	return "under 1 day"
}

// Why gives every reason that fits a chart.
func Why(f *Facts) []Found {
	out := []Found{}
	for _, r := range Reasons {
		if d := r.look(f); strings.TrimSpace(d) != "" {
			out = append(out, Found{r.Code, d})
		}
	}
	return out
}
