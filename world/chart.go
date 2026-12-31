package world

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // so summer time is known on every computer
)

var texasTime = func() *time.Location {
	at, err := time.LoadLocation("America/Chicago")
	if err != nil {
		panic(err) // the zone is built in
	}
	return at
}()

// at writes a time of the trip the way a tablet does.
func (t *Trip) at(minute int) string {
	day := asTime(t.Date)
	call := time.Date(day.Year(), day.Month(), day.Day(), 0, t.Minute, 0, 0, texasTime)
	return call.Add(time.Duration(minute-t.Minute) * time.Minute).Format(time.RFC3339) // the clock jumps twice a year, and the ambulance does not
}

func tenth(n int64) float64 { return float64(n) / 10 }

const scrawl = "80,600 140,320 200,640 260,300 330,620 380,420 450,610 520,380 600,600"

var placeCode = map[string][2]string{ // pickup type, destination type
	"hospital": {"Y92.23", "4221003"}, "skilled_nursing": {"Y92.12", "4221041"}, "dialysis_center": {"Y92.538", "4221025"},
	"residence": {"Y92.09", "4221001"}, "scene": {"Y92.480", "4221013"}, "physician_office": {"Y92.531", "4221007"},
}

// ChartGaps names the parts of the chart that a planted flaw leaves blank or
// wrong, so a chart checker can be scored on whether it asks about them.
var ChartGaps = map[string]string{
	"no_signature": "signatures", "miles_disagree": "mileage", "no_miles": "mileage", "no_reason": "exams", "no_pickup_zip": "transport/pickup_zip", "crew_level_missing": "crew",
}

// ChartAgencies is the agencies file the charting app reads.
func (w *World) ChartAgencies() M {
	level := map[string]string{"paramedic": "9925007", "emt": "9925005", "aemt": "9925001"}
	list, areas, seen := []M{}, []M{}, map[string]bool{}
	for i, a := range w.Agencies {
		units, crew := []M{}, []M{}
		for j, u := range a.Units {
			units = append(units, M{"unit_id": u, "call_sign": fmt.Sprintf("Medic %d", j+1), "vehicle_number": fmt.Sprint(100*(i+1) + j), "capability": "2207015"})
		}
		for j, c := range a.Crew {
			crew = append(crew, M{"user_id": c.UserID, "first_name": c.First, "last_name": c.Last, "level": level[c.Level], "state_id": fmt.Sprintf("9%d%04d", i, j), "pin": "246810"})
		}
		list = append(list, M{"agency_id": a.AgencyID, "name": a.Name, "state": "TX", "nemsis_state_id": fmt.Sprintf("TX-%06d", 900000+i), "nemsis_agency_number": fmt.Sprintf("%06d", 900000+i), "units": units, "crew": crew})
		for _, t := range a.Towns {
			if !seen[t.zip] {
				seen[t.zip] = true
				areas = append(areas, M{"zip": t.zip, "city": t.city, "state": "TX", "county": "48201"})
			}
		}
	}
	return M{"sample": true, "agencies": list, "billing_users": []M{}, "areas": areas}
}

// Chart is the trip as the crew's tablet records it, entry by entry, with the
// crew's own gaps and mistakes. It is the charting app's event format.
func (w *World) Chart(t *Trip) []M {
	var out []M
	event := func(kind string) M {
		h := sha256.Sum256(fmt.Appendf(nil, "%d|%s|%d", w.Seed, t.TripID, len(out)))
		h[6], h[8] = h[6]&0x0f|0x50, h[8]&0x3f|0x80
		return M{"event_id": fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16]), "agency_id": t.Agency.AgencyID, "trip_id": t.TripID, "device_id": t.Unit + "-tablet", "user_id": t.Crew[0].UserID,
			"kind": kind, "made_at": t.at(t.Minute + 60 + len(out))}
	}
	enter := func(pairs ...any) {
		ch := []M{}
		for i := 0; i < len(pairs); i += 2 {
			if pairs[i+1] != nil {
				ch = append(ch, M{"path": pairs[i], "value": pairs[i+1]})
			}
		}
		e := event("edit")
		e["changes"] = ch
		out = append(out, e)
	}
	p, pr, d := t.Patient, t.Problem, Roll(w.Seed, "chart", t.TripID)
	service := "2205001"
	switch t.Kind {
	case Transfer:
		service = "2205005"
	case Discharge:
		service = "2205015"
	case Dialysis:
		service = "2205017"
		if t.Origin.Kind == "residence" || t.Dest.Kind == "residence" {
			service = "2205007"
		}
	}
	hurry := "2223005"
	if service == "2205001" {
		hurry = "2223001"
	}
	enter("trip/service_date", t.Date, "trip/run_number", "RUN-"+t.TripID, "trip/unit", t.Unit, "trip/service_type", service, "trip/dispatch_reason", pr.dispatch, "trip/response_mode", hurry)
	levels := map[string]string{"paramedic": "9925007", "emt": "9925005", "aemt": "9925001"}
	var first any = levels[t.Crew[0].Level]
	if t.Has("crew_level_missing") {
		first = nil
	}
	enter("crew/aaaa01/user_id", t.Crew[0].UserID, "crew/aaaa01/level", first, "crew/aaaa02/user_id", t.Crew[1].UserID, "crew/aaaa02/level", levels[t.Crew[1].Level])
	scene, leave, arrive := t.times()
	sign := func(id, signer, status, last, firstName string, minute int, reason string, more ...any) {
		x := "signatures/" + id + "/"
		enter(append([]any{x + "signer", signer, x + "status", status, x + "last_name", last, x + "first_name", firstName, x + "time", t.at(minute), x + "reasons", []string{reason}, x + "strokes", scrawl}, more...)...)
	}
	if t.Kind == Cancelled {
		enter("times/dispatched", t.at(t.Minute), "times/en_route", t.at(t.Minute+2), "times/available", t.at(t.Minute+5), "transport/contact", "4227005", "narrative/text", "Cancelled by dispatch on the way.")
		sign("ffff03", "4512003", "4515033", t.Crew[0].Last, t.Crew[0].First, t.Minute+6, "4513023", "signatures/ffff03/user_id", t.Crew[0].UserID)
		return append(out, finishChart(event("close"), out))
	}
	sex := map[string]string{"F": "9919001", "M": "9919003"}[p.Sex]
	home := p.home()
	enter("patient/last_name", p.Last, "patient/first_name", p.First, "patient/birth_date", p.Birth, "patient/sex", sex, "patient/weight_kg", tenth(int64(p.WeightLb)*10*4536/10000), "patient/address", home.Street, "patient/home_zip", home.Town.zip, "patient/home_city", home.Town.city, "patient/home_state", "TX", "patient/home_county", "48201")
	method := map[string]string{"medicare": "2601005", "medicare_advantage": "2601005", "texas_medicaid": "2601003", "medicaid_plan": "2601003", "commercial": "2601001", "auto_no_fault": "2601001", "workers_comp": "2601013"}
	if len(t.Covers) > 0 {
		c := t.Covers[0]
		id := c.Member
		if f := t.flawAt["member_id_typo"]; f != nil {
			id = f.Note
		}
		enter("coverage/payment_method", method[c.Payer.Kind], "coverage/payer_name", c.Payer.Name, "coverage/member_id", id)
	} else {
		enter("coverage/payment_method", "2601011")
	}
	injury := "9922001"
	if pr.injury {
		injury = "9922005"
	}
	arrest := "3001001"
	if pr.dx == "I46.9" {
		arrest = "3001003"
	}
	symptom := pr.symptom
	if symptom == "J96.9" || symptom == "I21" && pr.dx == "I21.4" {
		symptom = "I21"
	}
	enter("situation/complaint", "Called for "+pr.words, "situation/onset", t.at(t.Minute-20), "situation/symptom", symptom, "situation/impression", pr.dx, "situation/acuity", "2813005", "situation/possible_injury", injury, "situation/cardiac_arrest", arrest, "situation/patients_at_scene", "2707005")
	if pr.injury {
		enter("situation/injury_cause", []string{"W10.9"})
	}
	if arrest == "3001003" {
		enter("arrest/cause", "3002001", "arrest/attempted", []string{"3003003"}, "arrest/witnessed", []string{"3004003"}, "arrest/rosc", []string{"3012005"}, "arrest/ended", "3018007")
	}
	enter("vitals/bbbb01/time", t.at(scene+4), "vitals/bbbb01/sbp", float64(d.Between(94, 178)), "vitals/bbbb01/dbp", float64(d.Between(50, 92)), "vitals/bbbb01/hr", float64(d.Between(52, 128)), "vitals/bbbb01/rr", float64(d.Between(11, 28)), "vitals/bbbb01/spo2", float64(d.Between(88, 100)), "vitals/bbbb01/avpu", "3326001")
	exam := []any{"exams/cccc01/time", t.at(scene + 3), "exams/cccc01/mental", []string{"3519007"}, "exams/cccc01/notes", "Assessed by the crew."}
	if !t.Has("no_reason") {
		able := "no"
		if t.Has("not_needed") {
			able = "yes_helped"
		}
		exam = append(exam, "exams/cccc01/could_sit", able, "exams/cccc01/could_stand", able, "exams/cccc01/could_walk", able)
	}
	enter(exam...)
	if t.Kind == Refusal {
		enter("times/dispatched", t.at(t.Minute), "times/en_route", t.at(t.Minute+1), "times/at_scene", t.at(scene-1), "times/at_patient", t.at(scene), "times/left_scene", t.at(scene+22), "times/available", t.at(scene+23),
			"transport/contact", "4227001", "transport/evaluation", "4228003", "transport/crew_outcome", "4229013", "transport/outcome", "4230009", "narrative/text", "The patient refused to go. The risks were explained and the patient signed.")
		sign("ffff01", "4512015", "4515031", p.Last, p.First, scene+20, "4513009")
		sign("ffff03", "4512003", "4515033", t.Crew[0].Last, t.Crew[0].First, scene+24, "4513023", "signatures/ffff03/user_id", t.Crew[0].UserID)
		return append(out, finishChart(event("close"), out))
	}
	for i, k := range t.Procs {
		x := fmt.Sprintf("treatments/dddd%02d/", i+1)
		enter(x+"procedure", procedures[k].chart, x+"time", t.at(scene+5+i), x+"successful", "9923003", x+"response", "9916003", x+"by", t.Crew[0].UserID)
	}
	for i, k := range t.Meds {
		m, x := medicines[k], fmt.Sprintf("medications/eeee%02d/", i+1)
		enter(x+"medication", m.chart, x+"time", t.at(scene+8+i), x+"dose", m.dose, x+"dose_unit", m.unit, x+"route", m.chartRoute, x+"response", "9916001", x+"by", t.Crew[0].UserID)
	}
	transport := []any{"transport/contact", "4227001", "transport/evaluation", "4228001", "transport/crew_outcome", "4229001", "transport/outcome", "4230001", "transport/pickup_type", placeCode[t.Origin.Kind][0], "transport/pickup_name", t.Origin.Name, "transport/pickup_address", t.Origin.Street, "transport/pickup_city", t.Origin.Town.city, "transport/pickup_state", "TX", "transport/pickup_county", "48201"}
	if !t.Has("no_pickup_zip") {
		transport = append(transport, "transport/pickup_zip", t.Origin.Town.zip)
	}
	if t.DiedBeforeLoading {
		transport[7] = "4230013"
		transport = append(transport, "transport/final_acuity", "4219009") // dead with resuscitation efforts
	} else {
		transport = append(transport, "transport/destination_type", placeCode[t.Dest.Kind][1], "transport/destination_name", t.Dest.Name, "transport/destination_address", t.Dest.Street, "transport/destination_zip", t.Dest.Town.zip, "transport/destination_city", t.Dest.Town.city, "transport/destination_state", "TX", "transport/destination_county", "48201",
			"transport/destination_reason", []string{"4220001"}, "transport/moved_to_ambulance", "9909013", "transport/position", []string{"4214013"}, "transport/mode", map[bool]string{true: "4217001", false: "4217005"}[t.emergency()], "transport/patients_in_unit", float64(t.onBoard()), "transport/final_acuity", map[bool]string{true: "4219009", false: "4219005"}[t.DiedAfterLoading])
	}
	if !t.emergency() {
		transport = append(transport, "transport/transfer_reason", map[string]string{Dialysis: "2820007", Discharge: "2820027", Transfer: "2820015"}[t.Kind])
		if t.PCS != nil && t.PCS.Signed <= t.Date {
			transport = append(transport, "transport/pcs", "9922005", "transport/pcs_date", t.PCS.Signed, "transport/pcs_signer_type", "2605005")
		} else {
			transport = append(transport, "transport/pcs", "9922001")
		}
	}
	enter(transport...)
	times := []any{"times/dispatched", t.at(t.Minute), "times/en_route", t.at(t.Minute + 2), "times/at_scene", t.at(scene - 1), "times/at_patient", t.at(scene)}
	if t.DiedBeforeLoading {
		times = append(times, "times/left_scene", t.at(leave), "times/available", t.at(leave+5))
	} else {
		times = append(times, "times/left_scene", t.at(leave), "times/at_destination", t.at(arrive), "times/transfer_of_care", t.at(arrive+6), "times/available", t.at(arrive+12))
	}
	enter(times...)
	if !t.DiedBeforeLoading && !t.Has("no_miles") {
		enter("mileage/odo_scene", tenth(t.Odometer), "mileage/odo_destination", tenth(t.Odometer+t.Miles))
		if f := t.flawAt["miles_disagree"]; f != nil {
			var n int64
			fmt.Sscan(f.Note, &n)
			enter("mileage/trip_meter", tenth(n))
		}
	}
	end := ""
	if t.DiedBeforeLoading {
		end = " The patient was pronounced dead at " + clock(leave-2) + ", before we could load."
	} else if t.DiedAfterLoading {
		end = " The patient was pronounced dead on the way."
	}
	enter("narrative/text", "Sent for "+pr.words+". "+t.why()+"."+end)
	switch {
	case t.Has("no_signature") || t.DiedBeforeLoading || t.DiedAfterLoading:
	case t.Sign == "patient":
		sign("ffff01", "4512015", "4515031", p.Last, p.First, arrive+3, "4513005")
	case t.Sign == "representative":
		enter("signatures/ffff01/signer", "4512015", "signatures/ffff01/status", "4515013", "signatures/ffff01/last_name", p.Last)
		sign("ffff04", "4512017", "4515033", p.Last, "Sample", arrive+3, "4513005", "signatures/ffff04/relationship", "4514041")
	default:
		enter("signatures/ffff01/signer", "4512015", "signatures/ffff01/status", "4515023", "signatures/ffff01/last_name", p.Last)
		sign("ffff04", "4512001", "4515033", t.Crew[1].Last, t.Crew[1].First, arrive+3, "4513005", "signatures/ffff04/user_id", t.Crew[1].UserID, "signatures/ffff04/others_able", "9923001")
	}
	if t.DiedBeforeLoading || t.DiedAfterLoading {
		enter("signatures/ffff01/signer", "4512015", "signatures/ffff01/status", "4515003", "signatures/ffff01/last_name", p.Last)
	}
	if !t.DiedBeforeLoading {
		sign("ffff02", "4512005", "4515033", "Receiver", "Sample", arrive+6, "4513007")
	}
	sign("ffff03", "4512003", "4515033", t.Crew[0].Last, t.Crew[0].First, arrive+14, "4513023", "signatures/ffff03/user_id", t.Crew[0].UserID)
	return append(out, finishChart(event("close"), out))
}

func finishChart(e M, before []M) M {
	ids := []string{}
	for _, x := range before {
		ids = append(ids, x["event_id"].(string))
	}
	e["includes"] = ids
	return e
}

// LoadedMiles and the rest let a scorer compare a finished chart with the truth.
func (t *Trip) Transported() bool { return t.transported() && !t.DiedBeforeLoading }

// GapWords is for reports.
func GapWords(kind string) string { return strings.ReplaceAll(kind, "_", " ") }

// ChartSkills lists the chart's codes for care that this world's agencies keep
// for ALS staff, and for care that anyone may give.
func ChartSkills() (als, bls []string) {
	for _, k := range sorted(procedures) {
		if p := procedures[k]; p.als {
			als = append(als, p.chart)
		} else {
			bls = append(bls, p.chart)
		}
	}
	return
}

// AssessmentCalls lists the dispatch codes that send ALS staff to assess the patient.
func AssessmentCalls() []string {
	out, seen := []string{}, map[string]bool{}
	for _, p := range append(append([]problem{}, emergencies...), transferTrips...) {
		if p.als > 40 && !seen[p.dispatch] {
			seen[p.dispatch] = true
			out = append(out, p.dispatch)
		}
	}
	return out
}

// CallNeedsALS says whether what the caller said called for an ALS assessment.
func (t *Trip) CallNeedsALS() bool { return t.Problem.als > 40 }
