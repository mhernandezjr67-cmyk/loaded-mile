// Package chart holds the rules of a patient care report: its fields, how
// entries from several tablets combine, when a chart is locked, and which
// facts are missing or disagree. The server and the tablet run this same code.
package chart

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// Field is one fact on the chart. NEMSIS names the element it exports to; an
// empty NEMSIS means the fact stays in the JSON output only.
type Field struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Type     string  `json:"type"` // text, long, date, time, number, code, codes, unit, crew, strokes
	List     string  `json:"list,omitempty"`
	Unit     string  `json:"unit,omitempty"`
	Min      float64 `json:"min,omitempty"`
	Max      float64 `json:"max,omitempty"`
	Decimals int     `json:"decimals,omitempty"`
	MaxLen   int     `json:"max_length,omitempty"`
	Format   string  `json:"format,omitempty"` // zip, state, county, phone
	More     bool    `json:"more,omitempty"`   // shown under "More details"
	NEMSIS   string  `json:"nemsis,omitempty"`
}

// Section is a group of fields. In a repeating section each item has its own
// ID and its path is section/item_id/key; otherwise the path is section/key.
type Section struct {
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	Repeats bool    `json:"repeats"`
	Item    string  `json:"item,omitempty"` // what one item is called
	Fields  []Field `json:"fields"`
}

func code(key, label, list string) Field {
	return Field{Key: key, Label: label, Type: "code", List: list, NEMSIS: nem(list)}
}
func codes(key, label, list string) Field {
	return Field{Key: key, Label: label, Type: "codes", List: list, NEMSIS: nem(list)}
}
func text(key, label string, max int, el string) Field {
	return Field{Key: key, Label: label, Type: "text", MaxLen: max, NEMSIS: el}
}
func at(key, label, el string) Field { return Field{Key: key, Label: label, Type: "time", NEMSIS: el} }
func num(key, label, unit string, min, max float64, dec int, el string) Field {
	return Field{Key: key, Label: label, Type: "number", Unit: unit, Min: min, Max: max, Decimals: dec, NEMSIS: el}
}
func nem(list string) string {
	if strings.HasPrefix(list, "e") {
		return list
	}
	return ""
}
func (f Field) more() Field          { f.More = true; return f }
func (f Field) as(el string) Field   { f.NEMSIS = el; return f }
func (f Field) like(fm string) Field { f.Format = fm; return f }
func removed() Field                 { return Field{Key: "removed", Label: "Removed", Type: "text", MaxLen: 500} }
func place(p, zip, state, county string) []Field {
	return []Field{
		text(p+"_zip", "ZIP code", 10, zip).like("zip"),
		text(p+"_city", "City", 60, ""),
		text(p+"_state", "State", 2, state).like("state"),
		text(p+"_county", "County FIPS code", 5, county).like("county"),
	}
}

// Sections is every section in the order the tablet shows them.
var Sections = build()

func build() []Section {
	join := func(parts ...[]Field) (out []Field) {
		for _, p := range parts {
			out = append(out, p...)
		}
		return
	}
	return []Section{
		{Key: "trip", Label: "Trip", Fields: []Field{
			{Key: "service_date", Label: "Trip date", Type: "date"},
			text("run_number", "Dispatch number", 50, "eResponse.03"),
			{Key: "unit", Label: "Unit", Type: "unit", NEMSIS: "eResponse.13"},
			code("service_type", "Type of service requested", "eResponse.05"),
			code("dispatch_reason", "Reason given by dispatch", "eDispatch.01"),
			code("response_mode", "How the unit responded", "eResponse.23"),
			code("standing_order", "Part of a standing order or repeat schedule", "yes_no"),
			codes("response_details", "Response details", "eResponse.24").more(),
			code("emd", "Emergency medical dispatch done", "eDispatch.02").more(),
			codes("delay_dispatch", "Dispatch delay", "eResponse.08").more(),
			codes("delay_response", "Response delay", "eResponse.09").more(),
			codes("delay_scene", "Scene delay", "eResponse.10").more(),
			codes("delay_transport", "Transport delay", "eResponse.11").more(),
			codes("delay_turnaround", "Turnaround delay", "eResponse.12").more(),
		}},
		{Key: "crew", Label: "Crew", Repeats: true, Item: "crew member", Fields: []Field{
			{Key: "user_id", Label: "Name", Type: "crew", NEMSIS: "eCrew.01"},
			code("level", "Certification", "eCrew.02"),
			codes("roles", "Role on this trip", "eCrew.03"),
			removed(),
		}},
		{Key: "times", Label: "Times", Fields: []Field{
			at("call_received", "Call received", "eTimes.01"),
			at("dispatched", "Unit dispatched", "eTimes.03"),
			at("en_route", "En route", "eTimes.05"),
			at("at_scene", "Arrived on scene", "eTimes.06"),
			at("at_patient", "Reached the patient", "eTimes.07"),
			at("left_scene", "Left the scene", "eTimes.09"),
			at("at_destination", "Arrived at destination", "eTimes.11"),
			at("transfer_of_care", "Handed over care", "eTimes.12"),
			at("available", "Back in service", "eTimes.13"),
		}},
		{Key: "patient", Label: "Patient", Fields: join([]Field{
			text("last_name", "Last name", 60, "ePatient.02"),
			text("first_name", "First name", 50, "ePatient.03"),
			text("middle_name", "Middle name", 50, "ePatient.04"),
			{Key: "birth_date", Label: "Date of birth", Type: "date", NEMSIS: "ePatient.17"},
			code("sex", "Sex", "ePatient.25"),
			num("age", "Age, if date of birth is not known", "", 1, 120, 0, "ePatient.15"),
			code("age_units", "Age counted in", "ePatient.16"),
			codes("race", "Race and ethnicity", "ePatient.14").more(),
			num("weight_kg", "Estimated weight", "kg", 0.1, 999.9, 1, "eExam.01"),
			text("address", "Home street address", 255, "ePatient.05"),
		}, place("home", "ePatient.09", "ePatient.08", "ePatient.07"), []Field{
			text("phone", "Phone", 20, "ePatient.18").like("phone"),
		})},
		{Key: "coverage", Label: "Coverage", Fields: []Field{
			code("payment_method", "Coverage the patient reported", "ePayment.01"),
			text("payer_name", "Name on the card", 60, "ePayment.10"),
			text("member_id", "Member number", 30, "ePayment.18"),
			text("group_id", "Group number", 30, "ePayment.17"),
			code("relationship", "Patient's relationship to the insured", "ePayment.22"),
		}},
		{Key: "situation", Label: "Situation", Fields: []Field{
			text("complaint", "Chief complaint, in the patient's words", 255, "eSituation.04"),
			at("onset", "Symptoms began", "eSituation.01"),
			at("last_known_well", "Last known well", "eSituation.18").more(),
			code("symptom", "Main symptom", "eSituation.09"),
			codes("other_symptoms", "Other symptoms", "eSituation.09").as("eSituation.10"),
			code("impression", "Primary impression", "eSituation.11"),
			codes("other_impressions", "Other impressions", "eSituation.11").as("eSituation.12"),
			code("acuity", "Condition when first seen", "eSituation.13"),
			code("body_area", "Body area of the complaint", "eSituation.07").more(),
			code("organ_system", "Organ system", "eSituation.08").more(),
			code("possible_injury", "Possible injury", "eSituation.02"),
			codes("injury_cause", "Cause of injury", "eInjury.01"),
			codes("triage_high", "Trauma criteria, high risk", "eInjury.03").more(),
			codes("triage_moderate", "Trauma criteria, moderate risk", "eInjury.04").more(),
			code("cardiac_arrest", "Cardiac arrest", "eArrest.01"),
			codes("barriers", "Barriers to care", "eHistory.01"),
			codes("substance_use", "Alcohol or drug use signs", "eHistory.17").more(),
			{Key: "history", Label: "Medical history", Type: "long", MaxLen: 2000},
			{Key: "allergies", Label: "Allergies", Type: "text", MaxLen: 500},
			{Key: "home_medications", Label: "Medicines taken at home", Type: "long", MaxLen: 2000},
			code("patients_at_scene", "Patients at the scene", "eScene.06"),
			code("mass_casualty", "Mass casualty incident", "yes_no").as("eScene.07").more(),
			code("triage_class", "Triage class", "eScene.08").more(),
			code("first_unit", "First EMS unit on scene", "eScene.01").more(),
			code("protocol", "Protocol used", "eProtocols.01").more(),
		}},
		{Key: "arrest", Label: "Cardiac arrest", Fields: []Field{
			code("cause", "Cause of the arrest", "eArrest.02"),
			codes("attempted", "Resuscitation by EMS", "eArrest.03"),
			codes("witnessed", "Witnessed by", "eArrest.04"),
			code("aed_before", "AED used before EMS arrived", "eArrest.07"),
			codes("cpr_type", "CPR given", "eArrest.09"),
			code("first_rhythm", "First monitored rhythm", "eArrest.11"),
			codes("rosc", "Return of circulation", "eArrest.12"),
			at("time", "Time of arrest", "eArrest.14"),
			code("stopped_reason", "Why CPR stopped", "eArrest.16"),
			codes("rhythm_at_destination", "Rhythm at destination", "eArrest.17"),
			code("ended", "How the arrest ended", "eArrest.18"),
			code("first_cpr", "Who started CPR", "eArrest.20"),
			code("first_aed", "Who applied the AED", "eArrest.21"),
			code("first_shock", "Who gave the first shock", "eArrest.22"),
		}},
		{Key: "vitals", Label: "Vital signs", Repeats: true, Item: "set of vital signs", Fields: []Field{
			at("time", "Time taken", "eVitals.01"),
			num("sbp", "Systolic", "mmHg", 0, 500, 0, "eVitals.06"),
			num("dbp", "Diastolic", "mmHg", 0, 500, 0, "eVitals.07"),
			num("hr", "Heart rate", "/min", 0, 500, 0, "eVitals.10"),
			num("rr", "Breathing rate", "/min", 0, 300, 0, "eVitals.14"),
			num("spo2", "SpO2", "%", 0, 100, 0, "eVitals.12"),
			num("etco2", "ETCO2", "mmHg", 0, 760, 0, "eVitals.16"),
			num("glucose", "Glucose", "mg/dL", 0, 2000, 0, "eVitals.18"),
			num("temp_f", "Temperature", "°F", 32, 122, 1, "eVitals.24"),
			num("pain", "Pain, 0 to 10", "", 0, 10, 0, "eVitals.27"),
			code("avpu", "Responsiveness", "eVitals.26"),
			code("gcs_eye", "GCS eye", "eVitals.19"),
			code("gcs_verbal", "GCS verbal", "eVitals.20"),
			code("gcs_motor", "GCS motor", "eVitals.21"),
			codes("rhythm", "Heart rhythm", "cardiac_rhythm").as("eVitals.03"),
			code("ecg_type", "ECG type", "eVitals.04"),
			codes("ecg_method", "ECG read by", "eVitals.05").more(),
			codes("gcs_qualifier", "GCS notes", "eVitals.22").more(),
			code("stroke_result", "Stroke screen result", "eVitals.29").more(),
			code("stroke_scale", "Stroke screen used", "eVitals.30").more(),
			code("reperfusion", "Reperfusion checklist", "eVitals.31").more(),
			code("before_arrival", "Taken before this crew arrived", "yes_no").as("eVitals.02").more(),
			removed(),
		}},
		{Key: "exams", Label: "Assessments", Repeats: true, Item: "assessment", Fields: []Field{
			at("time", "Time", "eExam.03"),
			codes("mental", "Mental status", "eExam.19"),
			codes("skin", "Skin", "eExam.04"),
			code("lung_side", "Lung finding side", "eExam.22"),
			codes("lungs", "Lungs", "eExam.23"),
			codes("neuro", "Neurological", "eExam.20"),
			code("could_sit", "Could sit up", "ability"),
			code("could_stand", "Could stand", "ability"),
			code("could_walk", "Could walk", "ability"),
			{Key: "notes", Label: "Other findings", Type: "long", MaxLen: 4000},
			removed(),
		}},
		{Key: "treatments", Label: "Treatments", Repeats: true, Item: "treatment", Fields: []Field{
			at("time", "Time done", "eProcedures.01"),
			code("procedure", "Treatment", "eProcedures.03"),
			num("attempts", "Attempts", "", 1, 10, 0, "eProcedures.05"),
			code("successful", "Successful", "yes_no").as("eProcedures.06"),
			code("response", "Patient's response", "eMedications.07").as("eProcedures.08"),
			codes("complications", "Complications", "eProcedures.07"),
			{Key: "by", Label: "Done by", Type: "crew", NEMSIS: "eProcedures.09"},
			code("by_role", "Role, if not this crew", "eMedications.10").as("eProcedures.10").more(),
			code("before_arrival", "Done before this crew arrived", "yes_no").as("eProcedures.02").more(),
			removed(),
		}},
		{Key: "medications", Label: "Medications", Repeats: true, Item: "medication", Fields: []Field{
			at("time", "Time given", "eMedications.01"),
			code("medication", "Medication", "eMedications.03"),
			num("dose", "Dose", "", 0.001, 999999, 3, "eMedications.05"),
			code("dose_unit", "Dose unit", "eMedications.06"),
			code("route", "Route", "eMedications.04"),
			code("full_dose", "Full dose under the protocol", "yes_no"),
			code("response", "Patient's response", "eMedications.07"),
			codes("complications", "Complications", "eMedications.08"),
			{Key: "by", Label: "Given by", Type: "crew", NEMSIS: "eMedications.09"},
			code("by_role", "Role, if not this crew", "eMedications.10").more(),
			code("before_arrival", "Given before this crew arrived", "yes_no").as("eMedications.02").more(),
			removed(),
		}},
		{Key: "transport", Label: "Transport", Fields: join([]Field{
			code("contact", "Patient contact", "eDisposition.27"),
			code("evaluation", "Evaluation and care", "eDisposition.28"),
			code("crew_outcome", "What the crew did", "eDisposition.29"),
			code("outcome", "Transport outcome", "eDisposition.30"),
			code("pickup_type", "Pickup place type", "eScene.09"),
			text("pickup_name", "Pickup place name", 100, "eScene.13"),
			text("pickup_address", "Pickup street address", 255, "eScene.15"),
		}, place("pickup", "eScene.19", "eScene.18", "eScene.21"), []Field{
			code("destination_type", "Destination type", "eDisposition.21"),
			text("destination_name", "Destination name", 100, "eDisposition.01"),
			text("destination_address", "Destination street address", 255, "eDisposition.03"),
		}, place("destination", "eDisposition.07", "eDisposition.05", "eDisposition.06"), []Field{
			codes("destination_reason", "Why this destination", "eDisposition.20"),
			code("transfer_reason", "Reason for the transfer", "eSituation.20"),
			text("transfer_notes", "Transfer reason, as given", 255, "eSituation.19"),
			code("moved_to_ambulance", "How the patient got to the ambulance", "eDisposition.13"),
			codes("position", "Position during transport", "eDisposition.14"),
			code("moved_from_ambulance", "How the patient left the ambulance", "eDisposition.15"),
			code("method", "Vehicle used", "eDisposition.16").more(),
			code("mode", "Driving mode from the scene", "eDisposition.17"),
			codes("mode_details", "Driving details", "eDisposition.18").more(),
			num("patients_in_unit", "Patients in this unit", "", 1, 100, 0, "eDisposition.11"),
			code("final_acuity", "Condition at handover", "eDisposition.19"),
			code("care_level", "Highest care given under protocol", "eDisposition.32").more(),
			code("inpatient_unit", "Hospital unit receiving the patient", "eDisposition.22").more(),
			codes("hospital_capability", "Hospital capability", "eDisposition.23").more(),
			code("prealert", "Hospital team alerted", "eDisposition.24").more(),
			at("prealert_time", "Time of the alert", "eDisposition.25").more(),
			code("pcs", "Physician certification statement on hand", "ePayment.02"),
			{Key: "pcs_date", Label: "Date on the statement", Type: "date", NEMSIS: "ePayment.03"},
			code("pcs_signer_type", "Who signed the statement", "ePayment.05"),
			text("pcs_signer_last", "Signer's last name", 60, "ePayment.06"),
			text("pcs_signer_first", "Signer's first name", 50, "ePayment.07"),
			{Key: "pcs_received_date", Label: "Date the statement was received", Type: "date"},
			code("pcs_signer_employer", "Who the signer works for", "signer_employer"),
			code("pcs_signer_knows_patient", "Signer knows the patient's condition", "yes_no"),
			code("pcs_physician_could_sign", "The physician was able to sign", "yes_no"),
		})},
		{Key: "mileage", Label: "Mileage", Fields: []Field{
			num("odo_start", "Odometer, start", "mi", 0, 999999.9, 1, "eResponse.19"),
			num("odo_scene", "Odometer, at pickup", "mi", 0, 999999.9, 1, "eResponse.20"),
			num("odo_destination", "Odometer, at destination", "mi", 0, 999999.9, 1, "eResponse.21"),
			num("odo_end", "Odometer, end", "mi", 0, 999999.9, 1, "eResponse.22"),
			num("trip_meter", "Trip meter, pickup to destination", "mi", 0, 9999.9, 1, ""),
		}},
		{Key: "narrative", Label: "Narrative", Fields: []Field{
			{Key: "text", Label: "Narrative", Type: "long", MaxLen: 10000, NEMSIS: "eNarrative.01"},
		}},
		{Key: "signatures", Label: "Signatures", Repeats: true, Item: "signature", Fields: []Field{
			code("signer", "Who is signing", "eOther.12"),
			codes("reasons", "What the signature is for", "eOther.13"),
			code("status", "Signed or not", "eOther.15"),
			code("relationship", "Relationship to the patient", "eOther.14"),
			text("last_name", "Signer's last name", 60, "eOther.20"),
			text("first_name", "Signer's first name", 50, "eOther.21"),
			{Key: "user_id", Label: "Crew member", Type: "crew"},
			at("time", "Time", "eOther.19"),
			{Key: "strokes", Label: "Signature", Type: "strokes", MaxLen: 60000, NEMSIS: "eOther.18"},
			code("others_able", "Someone else there could have signed for the patient", "yes_no"),
			{Key: "notes", Label: "Notes", Type: "text", MaxLen: 500},
			removed(),
		}},
	}
}

//go:embed codes.json
var codesJSON []byte

// Lists maps a list name to its [code, label, group] rows.
var Lists = func() map[string][][]string {
	m := map[string][][]string{}
	if err := json.Unmarshal(codesJSON, &m); err != nil {
		panic(err)
	}
	return m
}()

var (
	sectionByKey = map[string]*Section{}
	fieldByKey   = map[string]*Field{} // "section/key"
	labels       = map[string]map[string]string{}
)

func init() {
	for i := range Sections {
		s := &Sections[i]
		sectionByKey[s.Key] = s
		for j := range s.Fields {
			fieldByKey[s.Key+"/"+s.Fields[j].Key] = &s.Fields[j]
		}
	}
	for name, rows := range Lists {
		labels[name] = map[string]string{}
		for _, r := range rows {
			labels[name][r[0]] = r[1]
		}
	}
}

// Split takes a path apart. item is empty for sections that do not repeat.
func Split(path string) (s *Section, item string, f *Field) {
	p := strings.Split(path, "/")
	s = sectionByKey[p[0]]
	switch {
	case s == nil:
	case s.Repeats && len(p) == 3 && itemID(p[1]):
		return s, p[1], fieldByKey[p[0]+"/"+p[2]]
	case !s.Repeats && len(p) == 2:
		return s, "", fieldByKey[path]
	}
	return s, "", nil
}

func itemID(s string) bool {
	if len(s) < 4 || len(s) > 40 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// Label gives the wording for a code, or the code itself if it is unknown.
func Label(list, code string) string {
	if l, ok := labels[list][code]; ok {
		return l
	}
	return code
}
