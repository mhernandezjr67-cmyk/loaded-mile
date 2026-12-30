// Package sample makes up agencies, crews and charts. Nothing here is real.
package sample

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/charting/chart"
)

// Setup is the made-up agencies file, the same format the server reads.
//
//go:embed agencies.json
var Setup []byte

// Script writes a chart one entry at a time, as a tablet would.
type Script struct {
	Agency, Trip, User, Device string
	Start                      time.Time
	Events                     []chart.Event
	heads                      map[string][]string
	n                          int
}

func New(agency, trip, user string, start time.Time) *Script {
	return &Script{Agency: agency, Trip: trip, User: user, Device: "sample-tablet", Start: start, heads: map[string][]string{}}
}

func (s *Script) event(kind string) chart.Event {
	s.n++
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%s|%d", s.Agency, s.Trip, s.Device, s.n))
	h[6], h[8] = h[6]&0x0f|0x50, h[8]&0x3f|0x80
	return chart.Event{
		EventID:  fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16]),
		AgencyID: s.Agency, TripID: s.Trip, DeviceID: s.Device, UserID: s.User, Kind: kind,
		MadeAt: s.Start.Add(90*time.Minute + time.Duration(s.n)*20*time.Second).Format(time.RFC3339),
	}
}

func (s *Script) changes(pairs []any) (out []chart.Change, paths []string) {
	for i := 0; i < len(pairs); i += 2 {
		p, v := pairs[i].(string), pairs[i+1]
		switch x := v.(type) {
		case int:
			v = float64(x)
		case []string:
			list := []any{}
			for _, c := range x {
				list = append(list, c)
			}
			v = list
		}
		seen := s.heads[p]
		if base, ok := strings.CutSuffix(p, "removed"); ok { // a removal names everything it saw on the item
			for q, ids := range s.heads {
				if strings.HasPrefix(q, base) && q != p {
					seen = append(seen[:len(seen):len(seen)], ids...)
				}
			}
			slices.Sort(seen)
			seen = slices.Compact(seen)
		}
		out = append(out, chart.Change{Path: p, Value: v, Replaces: seen})
		paths = append(paths, p)
	}
	return
}

// Set enters path, value, path, value and so on.
func (s *Script) Set(pairs ...any) *Script {
	e := s.event("edit")
	return s.add(e, pairs)
}

// Amend changes a finished chart.
func (s *Script) Amend(reason string, pairs ...any) *Script {
	e := s.event("amend")
	e.Reason = reason
	return s.add(e, pairs)
}

func (s *Script) add(e chart.Event, pairs []any) *Script {
	var paths []string
	e.Changes, paths = s.changes(pairs)
	s.Events = append(s.Events, e)
	for _, p := range paths {
		s.heads[p] = []string{e.EventID}
	}
	return s
}

// Close finishes the chart, giving the same words for every open question.
func (s *Script) Close(answer string) *Script {
	st := chart.Fold(Records(s.Events), s.Start.Add(240*time.Hour))
	e := s.event("close")
	for _, x := range s.Events {
		e.Includes = append(e.Includes, x.EventID)
	}
	for _, q := range st.Questions {
		e.Answers = append(e.Answers, chart.Answer{QuestionID: q.ID, Question: q.Text, Text: answer})
	}
	s.Events = append(s.Events, e)
	return s
}

// Records wraps events the way the server returns them.
func Records(events []chart.Event) []chart.Record {
	out := make([]chart.Record, len(events))
	for i, e := range events {
		out[i] = chart.Record{Event: e, UserName: e.UserID, Seq: int64(i + 1), ReceivedAt: e.MadeAt}
	}
	return out
}

const scrawl = "80,600 140,320 200,640 260,300 330,620 380,420 450,610 520,380 600,600;640,560 720,540 820,570 930,520"

// Charts are five made-up calls: an emergency, a scheduled transfer, a
// refusal, a cancelled call and a cardiac arrest.
func Charts() []*Script {
	zone := time.FixedZone("", -6*3600)
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, zone) }
	at := func(base time.Time, min int) string {
		return base.Add(time.Duration(min) * time.Minute).Format(time.RFC3339)
	}

	crew := func(s *Script, a, aLevel, b, bLevel string) {
		s.Set("crew/aaaa01/user_id", a, "crew/aaaa01/level", aLevel, "crew/aaaa01/roles", []string{"2403011", "2403013"})
		s.Set("crew/aaaa02/user_id", b, "crew/aaaa02/level", bLevel, "crew/aaaa02/roles", []string{"2403001", "2403003"})
	}
	sign := func(s *Script, id, signer, status, last, first, when string, reasons []string, more ...any) {
		p := "signatures/" + id + "/"
		v := []any{p + "signer", signer, p + "status", status, p + "last_name", last, p + "first_name", first, p + "time", when, p + "reasons", reasons}
		if status == "4515031" || status == "4515033" {
			v = append(v, p+"strokes", scrawl)
		}
		s.Set(append(v, more...)...)
	}

	// 1. Chest pain, emergency.
	t0 := day(28, 14, 2)
	a := New("BAY", "261228-SMPLA1", "BAY-101", t0)
	a.Set("trip/service_date", "2026-12-28", "trip/run_number", "26-104417", "trip/unit", "BAY-M4")
	a.Set("trip/service_type", "2205001", "trip/dispatch_reason", "2301021", "trip/response_mode", "2223001", "trip/response_details", []string{"2224015"})
	crew(a, "BAY-101", "9925007", "BAY-102", "9925005")
	a.Set("times/call_received", at(t0, 0), "times/dispatched", at(t0, 1), "times/en_route", at(t0, 2), "times/at_scene", at(t0, 9), "times/at_patient", at(t0, 11))
	a.Set("patient/last_name", "Hargrove", "patient/first_name", "Denise", "patient/birth_date", "1958-03-14", "patient/sex", "9919001", "patient/race", []string{"2514011"}, "patient/weight_kg", 74.5)
	a.Set("patient/address", "118 Fenner St", "patient/home_zip", "77062", "patient/home_city", "Houston", "patient/home_state", "TX", "patient/home_county", "48201", "patient/phone", "281-555-0142")
	a.Set("coverage/payment_method", "2601005", "coverage/payer_name", "Medicare", "coverage/member_id", "0T25-AB3-CD45", "coverage/relationship", "2622001")
	a.Set("situation/complaint", "Pressure in my chest since lunch", "situation/onset", at(t0, -45), "situation/symptom", "R07.9", "situation/other_symptoms", []string{"R11.0"},
		"situation/impression", "I20.9", "situation/acuity", "2813003", "situation/body_area", "2807005", "situation/organ_system", "2808003", "situation/possible_injury", "9922001",
		"situation/cardiac_arrest", "3001001", "situation/barriers", []string{"3101009"}, "situation/history", "High blood pressure", "situation/allergies", "Penicillin", "situation/patients_at_scene", "2707005", "situation/mass_casualty", "9923001")
	a.Set("vitals/bbbb01/time", at(t0, 13), "vitals/bbbb01/sbp", 158, "vitals/bbbb01/dbp", 92, "vitals/bbbb01/hr", 96, "vitals/bbbb01/rr", 20, "vitals/bbbb01/spo2", 95, "vitals/bbbb01/pain", 7,
		"vitals/bbbb01/avpu", "3326001", "vitals/bbbb01/gcs_eye", "4", "vitals/bbbb01/gcs_verbal", "5", "vitals/bbbb01/gcs_motor", "6", "vitals/bbbb01/gcs_qualifier", []string{"3322003"},
		"vitals/bbbb01/rhythm", []string{"9901047"}, "vitals/bbbb01/ecg_type", "3304007", "vitals/bbbb01/ecg_method", []string{"3305003"}, "vitals/bbbb01/temp_f", 98.4, "vitals/bbbb01/glucose", 118)
	a.Set("vitals/bbbb02/time", at(t0, 28), "vitals/bbbb02/sbp", 142, "vitals/bbbb02/dbp", 86, "vitals/bbbb02/hr", 88, "vitals/bbbb02/rr", 18, "vitals/bbbb02/spo2", 97, "vitals/bbbb02/pain", 3, "vitals/bbbb02/avpu", "3326001")
	a.Set("exams/cccc01/time", at(t0, 12), "exams/cccc01/mental", []string{"3519007"}, "exams/cccc01/skin", []string{"3504007"}, "exams/cccc01/lung_side", "3522005", "exams/cccc01/lungs", []string{"3523007"},
		"exams/cccc01/could_sit", "yes_alone", "exams/cccc01/could_stand", "yes_helped", "exams/cccc01/could_walk", "not_observed", "exams/cccc01/notes", "Rubbing center of chest. No swelling in legs.")
	a.Set("treatments/dddd01/time", at(t0, 13), "treatments/dddd01/procedure", "268400002", "treatments/dddd01/attempts", 1, "treatments/dddd01/successful", "9923003", "treatments/dddd01/response", "9916003", "treatments/dddd01/complications", []string{"3907033"}, "treatments/dddd01/by", "BAY-101")
	a.Set("medications/eeee01/time", at(t0, 15), "medications/eeee01/medication", "1191", "medications/eeee01/dose", 324, "medications/eeee01/dose_unit", "3706021", "medications/eeee01/route", "9927035", "medications/eeee01/response", "9916003", "medications/eeee01/complications", []string{"3708031"}, "medications/eeee01/by", "BAY-101")
	a.Set("medications/eeee02/time", at(t0, 17), "medications/eeee02/medication", "4917", "medications/eeee02/dose", 0.4, "medications/eeee02/dose_unit", "3706021", "medications/eeee02/route", "9927047", "medications/eeee02/response", "9916001", "medications/eeee02/complications", []string{"3708031"}, "medications/eeee02/by", "BAY-101")
	a.Set("transport/contact", "4227001", "transport/evaluation", "4228001", "transport/crew_outcome", "4229001", "transport/outcome", "4230001", "transport/pickup_type", "Y92.09", "transport/pickup_address", "118 Fenner St",
		"transport/pickup_zip", "77062", "transport/pickup_city", "Houston", "transport/pickup_state", "TX", "transport/pickup_county", "48201")
	a.Set("transport/destination_type", "4221003", "transport/destination_name", "Lakeshore General Hospital", "transport/destination_address", "900 Cutwater Dr", "transport/destination_zip", "77058", "transport/destination_city", "Houston",
		"transport/destination_state", "TX", "transport/destination_county", "48201", "transport/destination_reason", []string{"4220001"})
	a.Set("transport/moved_to_ambulance", "9909013", "transport/position", []string{"4214003"}, "transport/moved_from_ambulance", "9909013", "transport/method", "4216005", "transport/mode", "4217001", "transport/patients_in_unit", 1,
		"transport/final_acuity", "4219005", "transport/care_level", "4232005", "transport/prealert", "4224009", "transport/prealert_time", at(t0, 22))
	a.Set("times/left_scene", at(t0, 21), "times/at_destination", at(t0, 33), "times/transfer_of_care", at(t0, 38), "times/available", at(t0, 55))
	a.Set("mileage/odo_start", 48210.0, "mileage/odo_scene", 48213.4, "mileage/odo_destination", 48219.8, "mileage/odo_end", 48220.1)
	a.Set("narrative/text", "Dispatched for chest pain. Found a 68-year-old woman sitting on the couch, alert, rubbing her chest. She said the pressure began about 45 minutes before the call. A 12-lead ECG was done. Aspirin and nitroglycerin were given and she said the pressure eased from 7 to 3. She stood with help and was moved to the stretcher. No changes on the way. Care was handed to the emergency department nurse.")
	sign(a, "ffff01", "4512015", "4515031", "Hargrove", "Denise", at(t0, 36), []string{"4513003", "4513005", "4513019"})
	sign(a, "ffff02", "4512005", "4515033", "Pickering", "Nadine", at(t0, 38), []string{"4513007"})
	sign(a, "ffff03", "4512003", "4515033", "Okafor", "Jude", at(t0, 57), []string{"4513023"}, "signatures/ffff03/user_id", "BAY-101")
	a.Close("Not known")
	a.Amend("Read the wrong line of the odometer log", "mileage/odo_end", 48220.6)

	// 2. Scheduled dialysis trip from a nursing home.
	t1 := day(29, 6, 40)
	b := New("NLM", "261229-SMPLB2", "NLM-301", t1)
	b.Set("trip/service_date", "2026-12-29", "trip/run_number", "NL-88213", "trip/unit", "NLM-205", "trip/service_type", "2205017", "trip/dispatch_reason", "2301071", "trip/response_mode", "2223005", "trip/response_details", []string{"2224007", "2224019"})
	crew(b, "NLM-301", "9925005", "NLM-302", "9925005")
	b.Set("times/dispatched", at(t1, 0), "times/en_route", at(t1, 4), "times/at_scene", at(t1, 22), "times/at_patient", at(t1, 27), "times/left_scene", at(t1, 41), "times/at_destination", at(t1, 58), "times/transfer_of_care", at(t1, 66), "times/available", at(t1, 70))
	b.Set("patient/last_name", "Kowalczyk", "patient/first_name", "Otis", "patient/birth_date", "1949-11-02", "patient/sex", "9919003", "patient/address", "720 Juniper Pass", "patient/home_zip", "77060", "patient/home_state", "TX", "patient/home_county", "48201", "patient/home_city", "Houston")
	b.Set("coverage/payment_method", "2601005", "coverage/payer_name", "Medicare", "coverage/member_id", "0K71-RT2-WX90")
	b.Set("situation/complaint", "Going to dialysis", "situation/impression", "N18.6", "situation/possible_injury", "9922001", "situation/cardiac_arrest", "3001001", "situation/acuity", "2813009", "situation/patients_at_scene", "2707005", "situation/mass_casualty", "9923001")
	b.Set("vitals/bbbb01/time", at(t1, 30), "vitals/bbbb01/sbp", 134, "vitals/bbbb01/dbp", 78, "vitals/bbbb01/hr", 72, "vitals/bbbb01/rr", 16, "vitals/bbbb01/spo2", 96, "vitals/bbbb01/avpu", "3326001")
	b.Set("exams/cccc01/time", at(t1, 29), "exams/cccc01/mental", []string{"3519007"}, "exams/cccc01/could_sit", "yes_helped", "exams/cccc01/could_stand", "no", "exams/cccc01/could_walk", "no", "exams/cccc01/notes", "Left leg amputated below the knee. Right leg contracted.")
	b.Set("transport/contact", "4227001", "transport/evaluation", "4228001", "transport/crew_outcome", "4229001", "transport/outcome", "4230001", "transport/pickup_type", "Y92.12", "transport/pickup_name", "Ridgeline Skilled Nursing", "transport/pickup_address", "720 Juniper Pass", "transport/pickup_zip", "77060", "transport/pickup_state", "TX", "transport/pickup_county", "48201", "transport/pickup_city", "Houston")
	b.Set("transport/destination_type", "4221025", "transport/destination_name", "Clearwater Dialysis Center", "transport/destination_address", "88 Kestrel Way", "transport/destination_zip", "77037", "transport/destination_state", "TX", "transport/destination_county", "48201", "transport/destination_city", "Houston", "transport/destination_reason", []string{"4220017"}, "transport/transfer_reason", "2820007")
	b.Set("transport/moved_to_ambulance", "9909013", "transport/position", []string{"4214013"}, "transport/moved_from_ambulance", "9909013", "transport/method", "4216005", "transport/mode", "4217005", "transport/patients_in_unit", 1, "transport/final_acuity", "4219011", "transport/care_level", "4232001")
	b.Set("transport/pcs", "9922005", "transport/pcs_date", "2026-12-08", "transport/pcs_signer_type", "2605005", "transport/pcs_signer_last", "Oyelaran", "transport/pcs_signer_first", "Lola")
	b.Set("mileage/odo_scene", 91002.3, "mileage/odo_destination", 91010.9)
	b.Set("narrative/text", "Scheduled trip to dialysis. Patient was in bed. Two crew members moved him to the stretcher with a sheet. He was alert and talked during the trip. Moved to the dialysis chair with a sheet and handed over to the charge nurse.")
	sign(b, "ffff01", "4512015", "4515031", "Kowalczyk", "Otis", at(t1, 28), []string{"4513005"})
	sign(b, "ffff02", "4512005", "4515033", "Landry", "Corinne", at(t1, 66), []string{"4513007"})
	sign(b, "ffff03", "4512003", "4515033", "Castellan", "Dario", at(t1, 72), []string{"4513023"}, "signatures/ffff03/user_id", "NLM-301")
	b.Close("Not known")

	// 3. Fall, patient refuses transport.
	t2 := day(29, 19, 15)
	c := New("CFA", "261229-SMPLC3", "CFA-201", t2)
	c.Set("trip/service_date", "2026-12-29", "trip/run_number", "CF-7719", "trip/unit", "CFA-M31", "trip/service_type", "2205001", "trip/dispatch_reason", "2301033", "trip/response_mode", "2223001")
	crew(c, "CFA-201", "9925007", "CFA-202", "9925005")
	c.Set("times/dispatched", at(t2, 0), "times/en_route", at(t2, 1), "times/at_scene", at(t2, 7), "times/at_patient", at(t2, 8), "times/left_scene", at(t2, 31), "times/available", at(t2, 31))
	c.Set("patient/last_name", "Villarreal", "patient/first_name", "Ramon", "patient/birth_date", "1987-06-30", "patient/sex", "9919003", "patient/address", "45 Post Oak Run", "patient/home_zip", "77511", "patient/home_state", "TX", "patient/home_county", "48039", "coverage/payment_method", "2601001", "coverage/payer_name", "Gulf Prairie Health", "coverage/member_id", "0GP5512087")
	c.Set("situation/complaint", "Twisted my ankle on the stairs", "situation/onset", at(t2, -10), "situation/symptom", "S89.90", "situation/impression", "S99.91", "situation/acuity", "2813005", "situation/possible_injury", "9922005", "situation/injury_cause", []string{"W10.9"}, "situation/cardiac_arrest", "3001001", "situation/patients_at_scene", "2707005", "situation/mass_casualty", "9923001")
	c.Set("vitals/bbbb01/time", at(t2, 12), "vitals/bbbb01/sbp", 128, "vitals/bbbb01/dbp", 80, "vitals/bbbb01/hr", 84, "vitals/bbbb01/rr", 16, "vitals/bbbb01/spo2", 99, "vitals/bbbb01/avpu", "3326001")
	c.Set("exams/cccc01/time", at(t2, 10), "exams/cccc01/mental", []string{"3519007"}, "exams/cccc01/notes", "Swelling outside of right ankle. Pulse and feeling present in the foot.")
	c.Set("transport/contact", "4227001", "transport/evaluation", "4228003", "transport/crew_outcome", "4229013", "transport/outcome", "4230009", "transport/pickup_type", "Y92.09", "transport/pickup_address", "45 Post Oak Run", "transport/pickup_zip", "77511", "transport/pickup_state", "TX", "transport/pickup_county", "48039")
	c.Set("narrative/text", "Patient slipped on the last stair and turned his right ankle. He was offered transport and refused. He said a family member would drive him to a clinic. Risks of refusing were explained and he signed.")
	sign(c, "ffff01", "4512015", "4515031", "Villarreal", "Ramon", at(t2, 27), []string{"4513009", "4513021"})
	sign(c, "ffff02", "4512003", "4515033", "Dawes", "Kendra", at(t2, 33), []string{"4513023"}, "signatures/ffff02/user_id", "CFA-201")
	c.Close("Not known")

	// 4. Cancelled on the way.
	t3 := day(30, 2, 10)
	d := New("BAY", "261230-SMPLD4", "BAY-103", t3)
	d.Set("trip/service_date", "2026-12-30", "trip/run_number", "26-104502", "trip/unit", "BAY-M7", "trip/service_type", "2205001", "trip/dispatch_reason", "2301079", "trip/response_mode", "2223001")
	crew(d, "BAY-103", "9925007", "BAY-104", "9925005")
	d.Set("times/dispatched", at(t3, 0), "times/en_route", at(t3, 2), "times/available", at(t3, 6), "transport/contact", "4227005", "situation/patients_at_scene", "2707003")
	d.Set("narrative/text", "Cancelled by dispatch while driving to the call.")
	sign(d, "ffff01", "4512003", "4515033", "Amador", "Rosa", at(t3, 8), []string{"4513023"}, "signatures/ffff01/user_id", "BAY-103")
	d.Close("Not known")

	// 5. Cardiac arrest.
	t4 := day(27, 9, 30)
	e := New("CFA", "261227-SMPLE5", "CFA-201", t4)
	e.Set("trip/service_date", "2026-12-27", "trip/run_number", "CF-7702", "trip/unit", "CFA-M32", "trip/service_type", "2205001", "trip/dispatch_reason", "2301019", "trip/response_mode", "2223001")
	crew(e, "CFA-201", "9925007", "CFA-203", "9925001")
	e.Set("times/call_received", at(t4, 0), "times/dispatched", at(t4, 1), "times/en_route", at(t4, 2), "times/at_scene", at(t4, 7), "times/at_patient", at(t4, 8), "times/left_scene", at(t4, 32), "times/at_destination", at(t4, 44), "times/transfer_of_care", at(t4, 47), "times/available", at(t4, 80))
	e.Set("patient/last_name", "Thibodeaux", "patient/first_name", "Emmett", "patient/age", 71, "patient/age_units", "2516009", "patient/sex", "9919003", "transport/contact", "4227001", "transport/evaluation", "4228001", "transport/crew_outcome", "4229001", "transport/outcome", "4230001")
	e.Set("situation/complaint", "Collapsed at breakfast, reported by his wife", "situation/onset", at(t4, -2), "situation/last_known_well", at(t4, -3), "situation/symptom", "I46.9", "situation/impression", "I46.9", "situation/acuity", "2813001", "situation/possible_injury", "9922001", "situation/cardiac_arrest", "3001003", "situation/barriers", []string{"3101027"}, "situation/patients_at_scene", "2707005", "situation/mass_casualty", "9923001")
	e.Set("arrest/cause", "3002001", "arrest/attempted", []string{"3003001", "3003003", "3003005"}, "arrest/witnessed", []string{"3004003"}, "arrest/aed_before", "3007001", "arrest/cpr_type", []string{"3009001", "3009013"}, "arrest/first_rhythm", "3011011", "arrest/rosc", []string{"3012005"}, "arrest/time", at(t4, -2),
		"arrest/stopped_reason", "3016011", "arrest/rhythm_at_destination", []string{"9901047"}, "arrest/ended", "3018007", "arrest/first_cpr", "3020003", "arrest/first_shock", "3022013", "arrest/first_aed", "3021013")
	e.Set("vitals/bbbb01/time", at(t4, 9), "vitals/bbbb01/hr", 0, "vitals/bbbb01/rr", 0, "vitals/bbbb01/avpu", "3326007", "vitals/bbbb01/gcs_eye", "1", "vitals/bbbb01/gcs_verbal", "1", "vitals/bbbb01/gcs_motor", "1", "vitals/bbbb01/rhythm", []string{"9901067"}, "vitals/bbbb01/etco2", 18)
	e.Set("vitals/bbbb02/time", at(t4, 26), "vitals/bbbb02/sbp", 104, "vitals/bbbb02/dbp", 60, "vitals/bbbb02/hr", 92, "vitals/bbbb02/rr", 12, "vitals/bbbb02/spo2", 96, "vitals/bbbb02/etco2", 41, "vitals/bbbb02/avpu", "3326007", "vitals/bbbb02/rhythm", []string{"9901047"})
	e.Set("exams/cccc01/time", at(t4, 8), "exams/cccc01/mental", []string{"3519021"}, "exams/cccc01/could_sit", "no", "exams/cccc01/could_stand", "no", "exams/cccc01/could_walk", "no")
	e.Set("treatments/dddd01/time", at(t4, 9), "treatments/dddd01/procedure", "89666000", "treatments/dddd01/attempts", 1, "treatments/dddd01/successful", "9923003", "treatments/dddd01/response", "9916001", "treatments/dddd01/by", "CFA-203")
	e.Set("treatments/dddd02/time", at(t4, 11), "treatments/dddd02/procedure", "426220008", "treatments/dddd02/attempts", 2, "treatments/dddd02/successful", "9923003", "treatments/dddd02/response", "9916001", "treatments/dddd02/by", "CFA-201")
	e.Set("medications/eeee01/time", at(t4, 14), "medications/eeee01/medication", "317361", "medications/eeee01/dose", 1, "medications/eeee01/dose_unit", "3706021", "medications/eeee01/route", "9927021", "medications/eeee01/response", "9916003", "medications/eeee01/by", "CFA-201")
	e.Set("transport/pickup_type", "Y92.09", "transport/pickup_address", "9 Tidewater Blvd", "transport/pickup_zip", "77578", "transport/pickup_state", "TX", "transport/pickup_county", "48039", "transport/destination_type", "4221003", "transport/destination_name", "Harbor Point Heart Hospital", "transport/destination_address", "2200 Tidewater Blvd", "transport/destination_zip", "77504", "transport/destination_state", "TX", "transport/destination_county", "48201", "transport/destination_reason", []string{"4220021"}, "transport/hospital_capability", []string{"9908007"})
	e.Set("transport/moved_to_ambulance", "9909013", "transport/position", []string{"4214017"}, "transport/method", "4216005", "transport/mode", "4217001", "transport/patients_in_unit", 1, "transport/final_acuity", "4219001", "transport/care_level", "4232005", "mileage/trip_meter", 11.2)
	e.Set("narrative/text", "Found on the kitchen floor with his wife doing chest compressions. No pulse. Manual CPR was taken over by the crew and two shocks were given. Epinephrine was given through an intraosseous line. Pulse returned. Care was handed to the hospital team.")
	sign(e, "ffff01", "4512015", "4515023", "Thibodeaux", "Emmett", at(t4, 46), []string{"4513005"})
	sign(e, "ffff02", "4512017", "4515033", "Thibodeaux", "Geneva", at(t4, 46), []string{"4513005"}, "signatures/ffff02/relationship", "4514051")
	sign(e, "ffff03", "4512005", "4515033", "Whitmire", "Stuart", at(t4, 47), []string{"4513007"})
	sign(e, "ffff04", "4512003", "4515033", "Dawes", "Kendra", at(t4, 82), []string{"4513023"}, "signatures/ffff04/user_id", "CFA-201")
	e.Close("Wife was too upset to be asked")

	return []*Script{a, b, c, d, e}
}
