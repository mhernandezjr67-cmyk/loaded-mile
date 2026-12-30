// Package nemsis writes a finished chart as a NEMSIS 3.5.1 EMSDataSet file.
package nemsis

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/charting/setup"
)

const (
	// Version is the NEMSIS release this was built and checked against.
	Version         = "3.5.1.251001CP2"
	softwareCreator = "Loaded Mile"
	softwareName    = "Loaded Mile Charting"
	SoftwareVersion = "0.1.0"

	notApplicable = "7701001"
	notRecorded   = "7701003"
)

type writer struct {
	bytes.Buffer
	s     *chart.State
	depth int
}

func (w *writer) line(s string) {
	w.WriteString(strings.Repeat("  ", w.depth))
	w.WriteString(s)
	w.WriteByte('\n')
}

func (w *writer) in(tag string, body func()) {
	w.line("<" + tag + ">")
	w.depth++
	body()
	w.depth--
	name, _, _ := strings.Cut(tag, " ")
	w.line("</" + name + ">")
}

func (w *writer) el(tag, value string, attrs ...string) {
	var b strings.Builder
	xml.EscapeText(&b, []byte(value))
	w.line("<" + strings.Join(append([]string{tag}, attrs...), " ") + ">" + b.String() + "</" + tag + ">")
}

// nv says that a required fact is not there, and why.
func (w *writer) nv(tag, why string) { w.line(`<` + tag + ` xsi:nil="true" NV="` + why + `"/>`) }

// value turns the chart's value for a path into NEMSIS text.
func (w *writer) value(path string) string {
	_, _, f := chart.Split(path)
	switch v := w.s.Values[path].(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		if f.Type == "time" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return ""
			}
			return stamp(t)
		}
		return strings.TrimSpace(v)
	}
	return ""
}

func stamp(t time.Time) string { return t.Format("2006-01-02T15:04:05-07:00") }

// must writes a required element; why explains a blank.
func (w *writer) must(tag, path, why string) {
	if v := w.value(path); v != "" {
		w.el(tag, v)
	} else {
		w.nv(tag, why)
	}
}

// may writes an optional element only when there is something to say.
func (w *writer) may(tag, path string, min int) {
	if v := w.value(path); len([]rune(v)) >= max(1, min) {
		w.el(tag, v)
	}
}

func (w *writer) each(tag, path, why string) {
	list := w.s.Codes(path)
	for _, c := range list {
		w.el(tag, c)
	}
	if len(list) == 0 && why != "" {
		w.nv(tag, why)
	}
}

// Export writes the file. It refuses a chart that is not finished or that
// still has disagreements, because the file has no way to say so.
func Export(s *chart.State, a *setup.Agency) ([]byte, error) {
	if s.Status != "finished" {
		return nil, fmt.Errorf("the chart is not finished")
	}
	if len(s.Needed) > 0 || len(s.Missing) > 0 {
		var why []string
		for _, q := range s.Needed {
			why = append(why, q.Text)
		}
		if len(s.Missing) > 0 {
			why = append(why, fmt.Sprintf("%d entries named when the chart was finished have not arrived from the tablet.", len(s.Missing)))
		}
		return nil, fmt.Errorf("the chart cannot be exported yet: %s", strings.Join(why, " "))
	}
	var unit *setup.Unit
	for i := range a.Units {
		if a.Units[i].UnitID == s.Str("trip/unit") {
			unit = &a.Units[i]
		}
	}
	if unit == nil {
		return nil, fmt.Errorf("unit %q is not in the agencies file", s.Str("trip/unit"))
	}
	if ansi[a.State] == "" {
		return nil, fmt.Errorf("agency state %q is not a state code", a.State)
	}
	w := &writer{s: s}
	w.WriteString(xml.Header)
	w.in(`EMSDataSet xmlns="http://www.nemsis.org" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:schemaLocation="http://www.nemsis.org https://nemsis.org/media/nemsis_v3/`+Version+`/XSDs/NEMSIS_XSDs/EMSDataSet_v3.xsd"`, func() {
		w.in("Header", func() {
			w.in("DemographicGroup", func() {
				w.el("dAgency.01", a.StateID)
				w.el("dAgency.02", a.NEMSISNumber)
				w.el("dAgency.04", ansi[a.State])
			})
			w.in(`PatientCareReport UUID="`+reportUUID(s)+`"`, func() { w.report(a, unit) })
		})
	})
	return w.Bytes(), nil
}

// reportUUID stays the same every time a chart is exported, so a receiver can
// tell a corrected report from a new one.
func reportUUID(s *chart.State) string {
	h := sha256.Sum256([]byte("loadedmile/charting|" + s.AgencyID + "|" + s.TripID))
	h[6], h[8] = h[6]&0x0f|0x50, h[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

func (w *writer) report(a *setup.Agency, unit *setup.Unit) {
	s := w.s
	contact := s.Str("transport/contact") == "4227001"
	ride := s.Transported()
	// Why a blank is blank: the fact could not exist on this call, or nobody recorded it.
	ifSo := func(applies bool) string {
		if applies {
			return notRecorded
		}
		return notApplicable
	}
	patient, moved := ifSo(contact), ifSo(ride)

	w.in("eRecord", func() {
		w.el("eRecord.01", s.TripID)
		w.in("eRecord.SoftwareApplicationGroup", func() {
			w.el("eRecord.02", softwareCreator)
			w.el("eRecord.03", softwareName)
			w.el("eRecord.04", SoftwareVersion)
		})
	})
	w.in("eResponse", func() {
		w.in("eResponse.AgencyGroup", func() {
			w.el("eResponse.01", a.NEMSISNumber)
			w.el("eResponse.02", a.Name)
		})
		if v := w.value("trip/run_number"); len([]rune(v)) >= 3 {
			w.el("eResponse.03", v)
		} else {
			w.nv("eResponse.03", notRecorded)
		}
		w.el("eResponse.04", s.TripID)
		w.in("eResponse.ServiceGroup", func() { w.el("eResponse.05", s.Str("trip/service_type")) })
		w.el("eResponse.07", unit.Capability)
		w.each("eResponse.08", "trip/delay_dispatch", notRecorded)
		w.each("eResponse.09", "trip/delay_response", notRecorded)
		w.each("eResponse.10", "trip/delay_scene", notRecorded)
		w.each("eResponse.11", "trip/delay_transport", moved)
		w.each("eResponse.12", "trip/delay_turnaround", notRecorded)
		w.el("eResponse.13", unit.VehicleNumber)
		w.el("eResponse.14", unit.CallSign)
		w.may("eResponse.19", "mileage/odo_start", 1)
		w.may("eResponse.20", "mileage/odo_scene", 1)
		w.may("eResponse.21", "mileage/odo_destination", 1)
		w.may("eResponse.22", "mileage/odo_end", 1)
		w.el("eResponse.23", s.Str("trip/response_mode"))
		w.each("eResponse.24", "trip/response_details", notRecorded)
	})
	w.in("eDispatch", func() {
		w.el("eDispatch.01", s.Str("trip/dispatch_reason"))
		w.must("eDispatch.02", "trip/emd", notRecorded)
	})
	if crew := s.Items["crew"]; len(crew) > 0 {
		w.in("eCrew", func() {
			for _, id := range crew {
				p := "crew/" + id + "/"
				w.in("eCrew.CrewGroup", func() {
					if n := crewNumber(a, s.Str(p+"user_id")); n != "" {
						w.el("eCrew.01", n)
					} else {
						w.nv("eCrew.01", notRecorded)
					}
					w.must("eCrew.02", p+"level", notRecorded)
					w.each("eCrew.03", p+"roles", notRecorded)
				})
			}
		})
	}
	w.in("eTimes", func() {
		reached := ifSo(s.Str("transport/contact") != "4227005")
		w.must("eTimes.01", "times/call_received", notRecorded)
		w.must("eTimes.03", "times/dispatched", "")
		w.must("eTimes.05", "times/en_route", notRecorded)
		w.must("eTimes.06", "times/at_scene", reached)
		w.must("eTimes.07", "times/at_patient", patient)
		w.must("eTimes.09", "times/left_scene", reached)
		w.must("eTimes.11", "times/at_destination", moved)
		w.must("eTimes.12", "times/transfer_of_care", moved)
		w.must("eTimes.13", "times/available", "")
	})
	w.in("ePatient", func() {
		if contact {
			w.in("ePatient.PatientNameGroup", func() {
				w.must("ePatient.02", "patient/last_name", notRecorded)
				w.must("ePatient.03", "patient/first_name", notRecorded)
				w.may("ePatient.04", "patient/middle_name", 1)
			})
		}
		w.may("ePatient.05", "patient/address", 1)
		w.must("ePatient.07", "patient/home_county", patient)
		w.state("ePatient.08", "patient/home_state", patient)
		w.must("ePatient.09", "patient/home_zip", patient)
		w.each("ePatient.14", "patient/race", patient)
		w.in("ePatient.AgeGroup", func() {
			if n, units := s.Age(); units != "" {
				w.el("ePatient.15", strconv.Itoa(n))
				w.el("ePatient.16", units)
			} else {
				w.nv("ePatient.15", patient)
				w.nv("ePatient.16", patient)
			}
		})
		w.may("ePatient.17", "patient/birth_date", 1)
		w.may("ePatient.18", "patient/phone", 1)
		w.must("ePatient.25", "patient/sex", patient)
	})
	w.in("ePayment", func() {
		w.must("ePayment.01", "coverage/payment_method", patient)
		if s.Has("transport/pcs") {
			w.in("ePayment.CertificateGroup", func() {
				w.may("ePayment.02", "transport/pcs", 1)
				// The element wants a time. The statement carries only a date, so this is midnight local time.
				if d := s.Str("transport/pcs_date"); d != "" {
					w.el("ePayment.03", d+"T00:00:00"+stampZone(s.Str("times/dispatched")))
				}
				w.may("ePayment.05", "transport/pcs_signer_type", 1)
				w.may("ePayment.06", "transport/pcs_signer_last", 1)
				w.may("ePayment.07", "transport/pcs_signer_first", 1)
			})
		}
		if s.Has("coverage/payer_name") || s.Has("coverage/member_id") || s.Has("coverage/group_id") || s.Has("coverage/relationship") {
			w.in("ePayment.InsuranceGroup", func() {
				w.may("ePayment.10", "coverage/payer_name", 2)
				w.may("ePayment.17", "coverage/group_id", 2)
				w.may("ePayment.18", "coverage/member_id", 2)
				w.may("ePayment.22", "coverage/relationship", 1)
			})
		}
		// The level of service is a billing decision. The crew is never asked for it.
		w.nv("ePayment.50", notRecorded)
	})
	w.in("eScene", func() {
		w.must("eScene.01", "situation/first_unit", notRecorded)
		w.must("eScene.06", "situation/patients_at_scene", notRecorded)
		w.must("eScene.07", "situation/mass_casualty", notRecorded)
		w.must("eScene.08", "situation/triage_class", ifSo(s.Str("situation/mass_casualty") == "9923003"))
		w.must("eScene.09", "transport/pickup_type", notRecorded)
		w.may("eScene.13", "transport/pickup_name", 2)
		w.may("eScene.15", "transport/pickup_address", 1)
		w.state("eScene.18", "transport/pickup_state", notRecorded)
		w.must("eScene.19", "transport/pickup_zip", notRecorded)
		w.must("eScene.21", "transport/pickup_county", notRecorded)
	})
	arrest := s.Str("situation/cardiac_arrest")
	arrested := arrest == "3001003" || arrest == "3001005"
	injured := s.Str("situation/possible_injury") == "9922005"
	service := s.Str("trip/service_type")
	transfer := slices.Contains([]string{"2205005", "2205007", "2205015", "2205017", "2205019"}, service)
	w.in("eSituation", func() {
		w.must("eSituation.01", "situation/onset", patient)
		w.must("eSituation.02", "situation/possible_injury", patient)
		if s.Has("situation/complaint") {
			w.in("eSituation.PatientComplaintGroup", func() {
				w.el("eSituation.03", "2803001")
				w.may("eSituation.04", "situation/complaint", 1)
			})
		}
		w.must("eSituation.07", "situation/body_area", patient)
		w.must("eSituation.08", "situation/organ_system", patient)
		w.must("eSituation.09", "situation/symptom", patient)
		w.each("eSituation.10", "situation/other_symptoms", patient)
		w.must("eSituation.11", "situation/impression", patient)
		w.each("eSituation.12", "situation/other_impressions", patient)
		w.must("eSituation.13", "situation/acuity", patient)
		w.must("eSituation.18", "situation/last_known_well", patient)
		w.may("eSituation.19", "transport/transfer_notes", 1)
		if transfer {
			w.must("eSituation.20", "transport/transfer_reason", notRecorded)
		} else {
			w.nv("eSituation.20", notApplicable)
		}
	})
	w.in("eInjury", func() {
		for _, x := range [][2]string{{"eInjury.01", "injury_cause"}, {"eInjury.03", "triage_high"}, {"eInjury.04", "triage_moderate"}} {
			if injured {
				w.each(x[0], "situation/"+x[1], notRecorded)
			} else {
				w.nv(x[0], notApplicable)
			}
		}
	})
	w.in("eArrest", func() {
		w.must("eArrest.01", "situation/cardiac_arrest", patient)
		for _, x := range [][2]string{{"02", "cause"}, {"03", "attempted"}, {"04", "witnessed"}, {"07", "aed_before"}, {"09", "cpr_type"}, {"11", "first_rhythm"}, {"12", "rosc"},
			{"14", "time"}, {"16", "stopped_reason"}, {"17", "rhythm_at_destination"}, {"18", "ended"}, {"20", "first_cpr"}, {"21", "first_aed"}, {"22", "first_shock"}} {
			tag, path := "eArrest."+x[0], "arrest/"+x[1]
			_, _, f := chart.Split(path)
			switch {
			case !arrested:
				w.nv(tag, notApplicable)
			case f.Type == "codes":
				w.each(tag, path, notRecorded)
			default:
				w.must(tag, path, notRecorded)
			}
		}
	})
	w.in("eHistory", func() {
		w.each("eHistory.01", "situation/barriers", patient)
		w.each("eHistory.17", "situation/substance_use", patient)
	})
	if s.Has("narrative/text") {
		w.in("eNarrative", func() { w.may("eNarrative.01", "narrative/text", 1) })
	}
	w.in("eVitals", func() {
		for _, id := range s.Items["vitals"] {
			w.vitals("vitals/"+id+"/", id, notRecorded)
		}
		if len(s.Items["vitals"]) == 0 {
			w.vitals("vitals/none/", "none", patient)
		}
	})
	w.exams()
	w.in("eProtocols", func() {
		w.in("eProtocols.ProtocolGroup", func() { w.must("eProtocols.01", "situation/protocol", patient) })
	})
	w.in("eMedications", func() {
		for _, id := range s.Items["medications"] {
			w.medication(a, "medications/"+id+"/", notRecorded)
		}
		if len(s.Items["medications"]) == 0 {
			w.medication(a, "medications/none/", notApplicable)
		}
	})
	w.in("eProcedures", func() {
		for _, id := range s.Items["treatments"] {
			w.treatment(a, "treatments/"+id+"/", notRecorded)
		}
		if len(s.Items["treatments"]) == 0 {
			w.treatment(a, "treatments/none/", notApplicable)
		}
	})
	w.in("eDisposition", func() {
		w.in("eDisposition.DestinationGroup", func() {
			w.may("eDisposition.01", "transport/destination_name", 2)
			w.may("eDisposition.03", "transport/destination_address", 1)
			w.state("eDisposition.05", "transport/destination_state", moved)
			w.must("eDisposition.06", "transport/destination_county", moved)
			w.must("eDisposition.07", "transport/destination_zip", moved)
		})
		w.may("eDisposition.11", "transport/patients_in_unit", 1)
		w.in("eDisposition.IncidentDispositionGroup", func() {
			w.el("eDisposition.27", s.Str("transport/contact"))
			w.must("eDisposition.28", "transport/evaluation", patient)
			w.must("eDisposition.29", "transport/crew_outcome", patient)
			w.must("eDisposition.30", "transport/outcome", patient)
		})
		w.may("eDisposition.13", "transport/moved_to_ambulance", 1)
		w.each("eDisposition.14", "transport/position", "")
		w.may("eDisposition.15", "transport/moved_from_ambulance", 1)
		w.must("eDisposition.16", "transport/method", moved)
		w.must("eDisposition.17", "transport/mode", moved)
		w.each("eDisposition.18", "transport/mode_details", moved)
		w.must("eDisposition.19", "transport/final_acuity", patient)
		w.each("eDisposition.20", "transport/destination_reason", moved)
		w.must("eDisposition.21", "transport/destination_type", moved)
		hospital := ifSo(ride && slices.Contains([]string{"4221003", "4221005", "4221023"}, s.Str("transport/destination_type")))
		w.must("eDisposition.22", "transport/inpatient_unit", hospital)
		w.each("eDisposition.23", "transport/hospital_capability", hospital)
		w.in("eDisposition.HospitalTeamActivationGroup", func() {
			w.must("eDisposition.24", "transport/prealert", hospital)
			if s.Has("transport/prealert") && s.Str("transport/prealert") != "4224001" {
				w.must("eDisposition.25", "transport/prealert_time", notRecorded)
			} else {
				w.nv("eDisposition.25", notApplicable)
			}
		})
		w.must("eDisposition.32", "transport/care_level", patient)
	})
	// Hospital results arrive after the call and are not collected here.
	w.in("eOutcome", func() {
		none := func(tags ...string) {
			for _, t := range tags {
				w.nv("eOutcome."+t, moved)
			}
		}
		none("01", "02")
		w.in("eOutcome.EmergencyDepartmentProceduresGroup", func() { none("09", "19") })
		none("10", "11")
		w.in("eOutcome.HospitalProceduresGroup", func() { none("12", "20") })
		none("13", "16", "18")
	})
	if len(s.Items["signatures"]) > 0 {
		w.in("eOther", func() {
			for _, id := range s.Items["signatures"] {
				w.signature("signatures/"+id+"/", id)
			}
		})
	}
}

func (w *writer) state(tag, path, why string) {
	if v := ansi[w.s.Str(path)]; v != "" {
		w.el(tag, v)
	} else {
		w.nv(tag, why)
	}
}

func crewNumber(a *setup.Agency, user string) string {
	for _, c := range a.Crew {
		if c.UserID == user {
			if len(c.StateID) >= 2 {
				return c.StateID
			}
			return c.UserID
		}
	}
	return user
}

func (w *writer) vitals(p, id, why string) {
	s := w.s
	ecg := why
	if why == notRecorded && !s.Has(p+"rhythm") {
		ecg = notRecorded
	}
	w.in("eVitals.VitalGroup", func() {
		w.must("eVitals.01", p+"time", why)
		if v := s.Str(p + "before_arrival"); v != "" {
			w.el("eVitals.02", v)
		} else {
			w.nv("eVitals.02", why)
		}
		w.in("eVitals.CardiacRhythmGroup", func() {
			w.each("eVitals.03", p+"rhythm", ecg)
			w.must("eVitals.04", p+"ecg_type", ecg)
			w.each("eVitals.05", p+"ecg_method", ecg)
		})
		w.in("eVitals.BloodPressureGroup", func() {
			w.must("eVitals.06", p+"sbp", why)
			w.may("eVitals.07", p+"dbp", 1)
		})
		w.in("eVitals.HeartRateGroup", func() { w.must("eVitals.10", p+"hr", why) })
		w.must("eVitals.12", p+"spo2", why)
		w.must("eVitals.14", p+"rr", why)
		if v := w.value(p + "etco2"); v != "" {
			w.el("eVitals.16", v, `ETCO2Type="3340001"`)
		} else {
			w.nv("eVitals.16", why)
		}
		w.must("eVitals.18", p+"glucose", why)
		w.in("eVitals.GlasgowScoreGroup", func() {
			w.must("eVitals.19", p+"gcs_eye", why)
			w.must("eVitals.20", p+"gcs_verbal", why)
			w.must("eVitals.21", p+"gcs_motor", why)
			w.each("eVitals.22", p+"gcs_qualifier", why)
			if g, ok := s.GCS(id); ok {
				w.el("eVitals.23", strconv.Itoa(g))
			}
		})
		if f, ok := s.Number(p + "temp_f"); ok {
			w.in("eVitals.TemperatureGroup", func() {
				w.el("eVitals.24", strconv.FormatFloat((f-32)*5/9, 'f', 1, 64))
			})
		}
		w.must("eVitals.26", p+"avpu", why)
		w.in("eVitals.PainScaleGroup", func() { w.must("eVitals.27", p+"pain", why) })
		w.in("eVitals.StrokeScaleGroup", func() {
			w.must("eVitals.29", p+"stroke_result", why)
			w.must("eVitals.30", p+"stroke_scale", why)
		})
		w.must("eVitals.31", p+"reperfusion", why)
	})
}

func (w *writer) exams() {
	s := w.s
	if len(s.Items["exams"]) == 0 && !s.Has("patient/weight_kg") {
		return
	}
	w.in("eExam", func() {
		w.may("eExam.01", "patient/weight_kg", 1)
		for _, id := range s.Items["exams"] {
			p := "exams/" + id + "/"
			w.in("eExam.AssessmentGroup", func() {
				w.may("eExam.03", p+"time", 1)
				w.each("eExam.04", p+"skin", "")
				if s.Has(p+"lungs") || s.Has(p+"lung_side") {
					w.in("eExam.LungGroup", func() {
						w.may("eExam.22", p+"lung_side", 1)
						w.each("eExam.23", p+"lungs", "")
					})
				}
				w.each("eExam.19", p+"mental", "")
				w.each("eExam.20", p+"neuro", "")
			})
		}
	})
}

// Seven blood products use SNOMED codes; every other medication uses RxNorm.
var bloodProducts = []string{"116762002", "116795008", "116861002", "116865006", "180208003", "33389009", "71493000"}

func (w *writer) medication(a *setup.Agency, p, why string) {
	s := w.s
	w.in("eMedications.MedicationGroup", func() {
		w.must("eMedications.01", p+"time", why)
		w.must("eMedications.02", p+"before_arrival", why)
		if v := s.Str(p + "medication"); v != "" {
			kind := "9924003"
			if slices.Contains(bloodProducts, v) {
				kind = "9924005"
			}
			w.el("eMedications.03", v, `CodeType="`+kind+`"`)
		} else {
			w.nv("eMedications.03", why)
		}
		w.must("eMedications.04", p+"route", why)
		w.in("eMedications.DosageGroup", func() {
			w.must("eMedications.05", p+"dose", why)
			w.must("eMedications.06", p+"dose_unit", why)
		})
		w.must("eMedications.07", p+"response", why)
		w.each("eMedications.08", p+"complications", why)
		w.by(a, "eMedications.09", "eMedications.10", p, why)
	})
}

func (w *writer) treatment(a *setup.Agency, p, why string) {
	w.in("eProcedures.ProcedureGroup", func() {
		w.must("eProcedures.01", p+"time", why)
		w.must("eProcedures.02", p+"before_arrival", why)
		w.must("eProcedures.03", p+"procedure", why)
		w.must("eProcedures.05", p+"attempts", why)
		w.must("eProcedures.06", p+"successful", why)
		w.each("eProcedures.07", p+"complications", why)
		w.must("eProcedures.08", p+"response", why)
		w.by(a, "eProcedures.09", "eProcedures.10", p, why)
	})
}

// by writes who did something and their role. The role comes from the crew
// list on this chart when the person is on it.
func (w *writer) by(a *setup.Agency, who, role, p, why string) {
	s := w.s
	user := s.Str(p + "by")
	if user != "" {
		w.el(who, crewNumber(a, user))
	}
	if s.Has(p + "by_role") {
		w.el(role, s.Str(p+"by_role"))
		return
	}
	for _, id := range s.Items["crew"] {
		if user != "" && s.Str("crew/"+id+"/user_id") == user {
			// The crew list and the role list use the same endings: 9925007 and 9905007 are both Paramedic.
			lv := s.Str("crew/" + id + "/level")
			if r := roleFor[lv]; r != "" {
				w.el(role, r)
				return
			}
		}
	}
	w.nv(role, why)
}

// roleFor matches a crew certification to the same wording on the role list.
var roleFor = func() map[string]string {
	byLabel := map[string]string{}
	for _, r := range chart.Lists["eMedications.10"] {
		byLabel[r[1]] = r[0]
	}
	m := map[string]string{}
	for _, r := range chart.Lists["eCrew.02"] {
		m[r[0]] = byLabel[r[1]]
	}
	return m
}()

func (w *writer) signature(p, id string) {
	s := w.s
	w.in("eOther.SignatureGroup", func() {
		w.may("eOther.12", p+"signer", 1)
		w.each("eOther.13", p+"reasons", "")
		w.may("eOther.14", p+"relationship", 1)
		w.may("eOther.15", p+"status", 1)
		if img := Picture(s.Str(p + "strokes")); img != nil {
			w.el("eOther.16", "signature-"+id+".png")
			w.el("eOther.17", "png")
			w.el("eOther.18", base64.StdEncoding.EncodeToString(img))
		}
		w.may("eOther.19", p+"time", 1)
		w.may("eOther.20", p+"last_name", 1)
		w.may("eOther.21", p+"first_name", 1)
	})
}

func stampZone(times string) string {
	if t, err := time.Parse(time.RFC3339, times); err == nil {
		return t.Format("-07:00")
	}
	return "+00:00"
}

var ansi = map[string]string{
	"AL": "01", "AK": "02", "AZ": "04", "AR": "05", "CA": "06", "CO": "08", "CT": "09", "DE": "10", "DC": "11", "FL": "12", "GA": "13", "HI": "15",
	"ID": "16", "IL": "17", "IN": "18", "IA": "19", "KS": "20", "KY": "21", "LA": "22", "ME": "23", "MD": "24", "MA": "25", "MI": "26", "MN": "27",
	"MS": "28", "MO": "29", "MT": "30", "NE": "31", "NV": "32", "NH": "33", "NJ": "34", "NM": "35", "NY": "36", "NC": "37", "ND": "38", "OH": "39",
	"OK": "40", "OR": "41", "PA": "42", "RI": "44", "SC": "45", "SD": "46", "TN": "47", "TX": "48", "UT": "49", "VT": "50", "VA": "51", "WA": "53",
	"WV": "54", "WI": "55", "WY": "56", "AS": "60", "GU": "66", "MP": "69", "PR": "72", "VI": "78",
}
