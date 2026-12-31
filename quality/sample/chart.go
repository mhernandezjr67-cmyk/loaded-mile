// Package sample makes up care reports in NEMSIS form: realistic ones to try the
// program with, and wild ones to test the measures with. Nobody in them is real.
package sample

import (
	"bytes"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"loadedmile/quality/measure"
	"loadedmile/state/nemsis"
)

const stamp = "2006-01-02T15:04:05-07:00"

func at(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Format(stamp)
}

func num(p *float64) any {
	if p == nil {
		return nil
	}
	if *p == math.Trunc(*p) {
		return fmt.Sprintf("%.0f", *p)
	}
	return fmt.Sprintf("%.1f", *p)
}

func co2(p *float64) any {
	if p == nil {
		return nil
	}
	return m{"value": num(p), "@ETCO2Type": "3340001"}
}

func all(s []string) any {
	out := []any{}
	for _, x := range s {
		out = append(out, x)
	}
	return out
}

func some(s string) any {
	if s == "" {
		return nil
	}
	return s
}

type m = map[string]any

func yn(b bool) string {
	if b {
		return "9923003"
	}
	return "9923001"
}

// Extra is what a chart needs besides the facts the measures look at.
type Extra struct {
	Narrative string
	CrewLevel []string
	AgeUnit   string // Years unless said
	Age       string
	First     string // the patient's name; the program has to take it out
	Last      string
	Place     string // the kind of place, as an ICD-10 code
}

// File writes one chart as a NEMSIS file and says what is wrong with its structure.
func File(f *measure.Facts, x Extra) ([]byte, []nemsis.Problem, error) {
	d := nemsis.D()
	injured := map[string]any{"yes": "9922005", "no": "9922001", "": nil}[f.Injured]
	sex := map[string]any{"female": "9919001", "male": "9919003", "": nil}[f.Sex]
	vitals := []any{}
	for _, v := range f.Vitals {
		g := m{"eVitals.01": at(v.At), "eVitals.02": yn(v.Before),
			"eVitals.BloodPressureGroup": m{"eVitals.06": num(v.SBP), "eVitals.07": num(v.DBP)}, "eVitals.HeartRateGroup": m{"eVitals.10": num(v.HR)}, "eVitals.12": num(v.SpO2), "eVitals.14": num(v.RR), "eVitals.15": some(v.Effort), "eVitals.16": co2(v.ETCO2), "eVitals.18": num(v.Glucose),
			"eVitals.GlasgowScoreGroup": m{"eVitals.21": some(v.Motor), "eVitals.23": num(v.GCS)}, "eVitals.26": some(v.AVPU), "eVitals.PainScaleGroup": m{"eVitals.27": num(v.Pain)}, "eVitals.StrokeScaleGroup": m{"eVitals.29": some(v.StrokeResult), "eVitals.30": some(v.StrokeScale)}, "eVitals.CardiacRhythmGroup": m{"eVitals.03": all(v.Rhythm), "eVitals.04": all(v.ECG)}}
		if v.SBP == nil && v.DBP == nil { // a reading that was tried and could not be had
			g["eVitals.BloodPressureGroup"] = nil
		}
		vitals = append(vitals, g)
	}
	meds, procs, airs, crew := []any{}, []any{}, []any{}, []any{}
	for _, x := range f.Meds {
		kind := "9924003"
		if len(x.Code) > 7 {
			kind = "9924005"
		}
		meds = append(meds, m{"eMedications.01": at(x.At), "eMedications.02": yn(x.Before), "eMedications.03": m{"value": x.Code, "@CodeType": kind}, "eMedications.04": some(x.Route), "eMedications.DosageGroup": m{"eMedications.05": num(x.Dose), "eMedications.06": some(x.Units)}, "eMedications.09": some(x.By)})
	}
	for _, x := range f.Procs {
		procs = append(procs, m{"eProcedures.01": at(x.At), "eProcedures.02": yn(x.Before), "eProcedures.03": x.Code, "eProcedures.05": num(x.Attempts), "eProcedures.06": map[string]any{"yes": "9923003", "no": "9923001", "": nil}[x.Success], "eProcedures.09": some(x.By)})
	}
	for _, x := range f.Airways {
		airs = append(airs, m{"eAirway.02": at(x.At), "eAirway.04": all(x.How)})
	}
	for i, id := range f.Crew {
		g := m{"eCrew.01": id}
		if i < len(x.CrewLevel) {
			g["eCrew.02"] = x.CrewLevel[i]
		}
		crew = append(crew, g)
	}
	times := m{}
	for k, t := range f.Times {
		times[k] = at(t)
	}
	if times["eTimes.03"] == nil {
		times["eTimes.03"] = at(f.Start)
	}
	if times["eTimes.13"] == nil {
		times["eTimes.13"] = at(f.Start.Add(90 * time.Minute))
	}
	age, unit := num(f.AgeYears), any("2516009")
	if x.AgeUnit != "" {
		age, unit = x.Age, x.AgeUnit
	}
	if f.AgeYears == nil {
		age, unit = nil, nil
	}
	assess := m{"eExam.LungGroup": groups("eExam.23", f.Lungs), "eExam.ChestGroup": groups("eExam.25", f.Chest), "eExam.ExtremityGroup": groups("eExam.16", f.Limbs), "eExam.20": all(f.Neuro), "eExam.19": all(f.Mental)}
	primary := any(nil)
	second := any(nil)
	if len(f.Impressions) > 0 {
		primary, second = f.Impressions[0], all(f.Impressions[1:])
	}
	symptom, others := any(nil), any(nil)
	if len(f.Symptoms) > 0 {
		symptom, others = f.Symptoms[0], all(f.Symptoms[1:])
	}
	name := any(nil)
	if x.Last != "" {
		name = m{"ePatient.02": x.Last, "ePatient.03": x.First}
	}
	pcr := m{"@UUID": f.UUID,
		"eRecord":   m{"eRecord.01": f.Number, "eRecord.SoftwareApplicationGroup": m{"eRecord.02": "Made up", "eRecord.03": "Sample charts", "eRecord.04": "1"}},
		"eResponse": m{"eResponse.AgencyGroup": m{"eResponse.01": f.Agency, "eResponse.02": "Bayline EMS"}, "eResponse.03": f.Number, "eResponse.ServiceGroup": m{"eResponse.05": f.Service}, "eResponse.07": "2207015", "eResponse.10": all(f.SceneDelay), "eResponse.13": f.Unit, "eResponse.14": f.Unit, "eResponse.23": orElse(f.Mode, "2223005"), "eResponse.24": all(f.ToScene)},
		"eDispatch": m{"eDispatch.01": "2301061"}, "eTimes": times, "eCrew": m{"eCrew.CrewGroup": crew},
		"ePatient":     m{"ePatient.PatientNameGroup": name, "ePatient.AgeGroup": m{"ePatient.15": age, "ePatient.16": unit}, "ePatient.25": sex},
		"eSituation":   m{"eSituation.02": injured, "eSituation.PatientComplaintGroup": []any{m{"eSituation.03": "2803001", "eSituation.04": some(f.Complaint)}}, "eSituation.09": symptom, "eSituation.10": others, "eSituation.11": primary, "eSituation.12": second, "eSituation.13": some(f.Acuity)},
		"eInjury":      m{"eInjury.01": all(f.Causes), "eInjury.03": all(f.High), "eInjury.04": all(f.Moderate), "eInjury.09": num(f.FallFeet)},
		"eArrest":      m{"eArrest.01": some(f.Arrest)},
		"eNarrative":   m{"eNarrative.01": some(x.Narrative)},
		"eVitals":      m{"eVitals.VitalGroup": vitals},
		"eExam":        m{"eExam.01": num(f.WeightKG), "eExam.02": some(f.LengthColor), "eExam.AssessmentGroup": []any{assess}},
		"eMedications": m{"eMedications.MedicationGroup": meds}, "eProcedures": m{"eProcedures.ProcedureGroup": procs},
		"eDisposition": m{"eDisposition.DestinationGroup": m{"eDisposition.01": some(f.Destination)}, "eDisposition.14": all(f.Position),
			"eDisposition.IncidentDispositionGroup": m{"eDisposition.27": orBlank(f.Contact, "4227001"), "eDisposition.28": some(f.Eval), "eDisposition.29": "4229001", "eDisposition.30": some(f.Transport), "eDisposition.31": all(f.Reason)},
			"eDisposition.18":                       all(f.TransportMode), "eDisposition.23": all(f.Designation), "eDisposition.HospitalTeamActivationGroup": groups("eDisposition.24", f.Alert)},
	}
	if f.Asked {
		pcr["eOther"] = m{"eOther.01": yn(true)}
	}
	if len(airs) > 0 {
		pcr["eAirway"] = m{"eAirway.AirwayGroup": m{"eAirway.ConfirmationGroup": airs}}
	}
	care := d.Care
	rep, p1 := nemsis.Compose(care.Kid("Header"), m{"DemographicGroup": m{"dAgency.01": "TX-" + f.Agency, "dAgency.02": f.Agency, "dAgency.04": "48"}, "PatientCareReport": []any{pcr}})
	top := &nemsis.Node{Name: care.Name, Space: nemsis.Space, Kids: []*nemsis.Node{rep}}
	var b bytes.Buffer
	err := nemsis.Write(&b, top, true)
	return b.Bytes(), append(p1, nemsis.Structure(top)...), err
}

func groups(field string, codes []string) any {
	out := []any{}
	for _, c := range codes {
		out = append(out, m{field: []any{c}})
	}
	return out
}

func orElse(s []string, x string) string {
	if len(s) > 0 {
		return s[0]
	}
	return x
}

func orBlank(s, x string) string {
	if s != "" {
		return s
	}
	return x
}

func pick[T any](r *rand.Rand, of ...T) T { return of[r.IntN(len(of))] }

func maybe(r *rand.Rand, chance float64, low, high int) *float64 {
	if r.Float64() >= chance {
		return nil
	}
	v := float64(low + r.IntN(high-low+1))
	return &v
}

func few(r *rand.Rand, chance float64, of ...string) []string {
	out := []string{}
	for r.Float64() < chance && len(out) < 2 {
		if c := pick(r, of...); len(out) == 0 || out[0] != c {
			out = append(out, c)
		}
	}
	return out
}

func one(r *rand.Rand, chance float64, of ...string) []string {
	if r.Float64() >= chance {
		return nil
	}
	return []string{pick(r, of...)}
}

// Wild makes a chart from codes thrown together, so that every branch of every measure
// is reached often.
func Wild(r *rand.Rand, n int) (*measure.Facts, Extra) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("", -6*3600)).Add(time.Duration(r.IntN(364*24*60)) * time.Minute)
	f := &measure.Facts{UUID: nemsis.NewUUID(), Number: fmt.Sprintf("W%06d", n), Agency: "000101", Unit: "Medic 4", Start: start, Crew: []string{"BAY-101", "BAY-102"}, Times: map[string]time.Time{"eTimes.03": start},
		Service: pick(r, "2205001", "2205001", "2205001", "2205003", "2205009", "2205005", "2205007", "2205013"),
		ToScene: few(r, .7, "2224019", "2224015", "2224021"), SceneDelay: few(r, .3, "2210011", "2210017", "2210029"),
		Injured: pick(r, "yes", "yes", "no", ""), Sex: pick(r, "male", "female", ""),
		Impressions: append([]string{pick(r, "I63.9", "G45.9", "E16.2", "E13.64", "R41.82", "G40.901", "G40.909", "G40.89", "J45.901", "J45", "J98.01", "J44.1", "R06.02", "R55", "R40.4", "S06.0", "S06.9", "S09.90", "T07", "I21.9", "R07.9")}, few(r, .4, "I63.9", "J98.01", "S06.9", "R41.82", "I50.9", "E16.2", "R10.9")...),
		Symptoms:    few(r, .5, "R55", "R40.4", "R07.9", "R06.02", "M54.9"),
		Arrest:      pick(r, "3001001", "3001001", "3001001", "3001003", "3001005", ""),
		High:        few(r, .2, "2903001", "2903005", "2903009", "2903011", "2903015"), Moderate: few(r, .2, "2904001", "2904007", "2904009", "2904011", "2904013", "2904019", "2904021"),
		Causes: few(r, .3, "V43.52", "V29.9", "W19", "V80.0", "V86.5", "X58", "V03.1"), FallFeet: maybe(r, .3, 1, 25),
		Lungs: few(r, .3, "3523001", "3523003", "3523007", "3523011", "3523029"), Chest: few(r, .15, "3525005", "3525023", "3525029", "3525039", "3525041"),
		Limbs: few(r, .15, "3516043", "3516067", "3516029"), Neuro: few(r, .2, "3520017", "3520045", "3520033", "3520053"),
		TransportMode: few(r, .7, "4218015", "4218011", "4218017"), Position: few(r, .5, "4214001", "4214017", "4214013"), Alert: few(r, .5, "4224001", "4224003", "4224011", "4224015", "4224017"),
		Eval: pick(r, "4228001", "4228001", "4228001", "4228003", ""), Transport: pick(r, "4230001", "4230001", "4230003", "4230007", "4230009", "4230013", "4230005"),
		Designation: few(r, .6, "9908007", "9908021", "9908025", "9908039")}
	f.Impressions = f.Impressions[:max(1, len(f.Impressions))]
	if f.Impressions[0] == "" {
		f.Impressions = nil
	}
	x := Extra{Narrative: "Made-up chart."}
	switch r.IntN(12) {
	case 0: // no age
	case 1:
		mo := 1 + r.IntN(30)
		y := float64(mo) / 12
		f.AgeYears, x.AgeUnit, x.Age = &y, "2516007", fmt.Sprint(mo)
	case 2:
		dy := 1 + r.IntN(100)
		y := float64(dy) / 365.25
		f.AgeYears, x.AgeUnit, x.Age = &y, "2516001", fmt.Sprint(dy)
	case 3:
		h := 1 + r.IntN(23)
		y := float64(h) / 365.25 / 24
		f.AgeYears, x.AgeUnit, x.Age = &y, "2516003", fmt.Sprint(h)
	case 4, 5, 6:
		y := float64(1 + r.IntN(17))
		f.AgeYears = &y
	default:
		y := float64(18 + r.IntN(80))
		f.AgeYears = &y
	}
	arrive := start.Add(8 * time.Minute)
	for i := range r.IntN(5) {
		v := measure.Vital{At: arrive.Add(time.Duration(i*4+r.IntN(4)) * time.Minute), SBP: maybe(r, .8, 60, 190), HR: maybe(r, .8, 40, 160), SpO2: maybe(r, .8, 80, 100), RR: maybe(r, .7, 6, 36), ETCO2: maybe(r, .4, 1, 60), Glucose: maybe(r, .5, 30, 300), GCS: maybe(r, .6, 3, 15), Pain: maybe(r, .5, 0, 10),
			AVPU: pick(r, "", "3326001", "3326001", "3326003", "3326005", "3326007"), Effort: pick(r, "", "", "3315007", "3315007", "3315003", "3315009"), StrokeResult: pick(r, "", "", "3329001", "3329003", "3329005"), StrokeScale: pick(r, "", "", "3330001", "3330009"), ECG: one(r, .4, "3304007", "3304001", "3304011", "3304003")}
		if v.GCS != nil && r.IntN(2) == 0 {
			v.GCS = ptr(15)
		}
		if v.SBP != nil {
			v.DBP = maybe(r, .9, 40, 110)
		}
		v.Motor = pick(r, "", "6", "6", "6", "4", "2")
		f.Vitals = append(f.Vitals, v)
	}
	for range r.IntN(4) {
		f.Meds = append(f.Meds, measure.Med{At: arrive.Add(time.Duration(r.IntN(20)) * time.Minute), Code: pick(r, "435", "214199", "237159", "4850", "237653", "4832", "6960", "3322", "6470", "7806", "1191", "7242", "4337"), Route: pick(r, "9927023", "9927023", "9927017", "9927009", "9927049", "9927071", "")})
	}
	for range r.IntN(4) {
		p := measure.Proc{At: arrive.Add(time.Duration(r.IntN(16)) * time.Minute), Before: r.IntN(8) == 0, Code: pick(r, "112798008", "78121007", "424979004", "57485005", "710925007", "47545007", "20655006", "268400002", "392230005", "450591000124106", "429161001", "427753009"), Attempts: maybe(r, .8, 1, 3), Success: pick(r, "yes", "yes", "yes", "no", "")}
		f.Procs = append(f.Procs, p)
	}
	if r.IntN(2) == 0 { // a calm one, where at most one thing speaks for a bad injury
		keep := *f
		f.Lungs, f.Chest, f.Limbs, f.Neuro, f.High, f.Moderate, f.Causes, f.SceneDelay, f.FallFeet = nil, nil, nil, nil, nil, nil, nil, nil, nil
		for i := range f.Vitals {
			f.Vitals[i].Motor, f.Vitals[i].Effort = "6", "3315007"
		}
		f.Injured, f.Service, f.Transport = "yes", "2205001", "4230001"
		switch r.IntN(12) {
		case 0:
			f.Lungs = keep.Lungs
		case 1:
			f.Chest = keep.Chest
		case 2:
			f.Limbs = keep.Limbs
		case 3:
			f.Neuro = keep.Neuro
		case 4:
			f.High = one(r, 1, "2903001", "2903005", "2903009", "2903011", "2903015", "2903017", "2903019", "2903025", "2903027", "2903029", "2903031", "2903033")
		case 5:
			f.Moderate = keep.Moderate
		case 6:
			f.Causes = keep.Causes
		case 7:
			f.SceneDelay = keep.SceneDelay
		case 8:
			f.FallFeet = keep.FallFeet
		}
	}
	for _, p := range f.Procs {
		if r.IntN(3) == 0 {
			f.Airways = append(f.Airways, measure.Airway{At: p.At.Add(time.Duration(r.IntN(4)-1) * time.Minute), How: few(r, .9, "4004019", "4004005")})
		}
	}
	if r.IntN(4) == 0 {
		f.WeightKG = ptr(float64(4 + r.IntN(90)))
	} else if r.IntN(8) == 0 {
		f.LengthColor = "3502005"
	}
	return f, x
}

func ptr(v float64) *float64 { return &v }
