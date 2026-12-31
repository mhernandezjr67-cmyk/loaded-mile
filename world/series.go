package world

import "fmt"

// SeriesRide is one ride of a course of treatment, and what a person who knows
// Medicare's rules would say about billing it.
type SeriesRide struct {
	Trip   *Trip
	Answer string // free, approved, wait or no_certification
	Number string // Medicare's number, when approved
	Edge   bool   // the statement was signed on the day of the ride itself
}

// Course is everything on file about one patient's standing rides on a day.
type Course struct {
	Agency  *Agency
	Patient *Patient
	Rides   []SeriesRide
	Case    M // as the series part asks for it
}

// Courses lists the dialysis patients whose first payer is Medicare. as_of is
// the day of the question: later rides are planned, and later papers unknown.
func (w *World) Courses(asOf string) (out []Course) {
	by := map[*Patient]*Course{}
	var order []*Patient
	for _, t := range w.Trips {
		k := t.Patient.dialysis
		if t.Kind != Dialysis || t.CopyOf != nil || len(t.Covers) == 0 || t.Covers[0].Payer.Kind != "medicare" {
			continue
		}
		c := by[t.Patient]
		if c == nil {
			p, a := t.Patient, t.Agency
			c = &Course{Agency: a, Patient: p}
			by[p], order = c, append(order, p)
			birth := p.Birth
			c.Case = M{"agency": M{"agency_id": a.AgencyID, "name": a.Name, "npi": a.NPI, "address": a.Street + ", " + a.Town.city + ", TX " + a.Town.zip, "contact_name": "Sample Biller", "contact_phone": "555-0100", "garaged_state": "TX", "institution_based": false, "under_fraud_review": false},
				"patient": M{"patient_id": p.PatientID, "last_name": p.Last, "first_name": p.First, "birth_date": birth, "medicare_number": t.Covers[0].Member, "railroad_medicare": false, "medicare_advantage": false, "chronic": true}, "rides": []M{}, "certifications": []M{}, "records": []M{}, "requests": []M{}}
			certs, asks := []M{}, []M{}
			for i, day := range k.pcs {
				if day <= asOf {
					certs = append(certs, M{"document_id": fmt.Sprintf("PCS-%s-%d", p.PatientID, i+1), "signed_date": day, "signer_name": p.Doctor, "signer_role": "attending_physician", "credentials": "MD", "signer_npi": npi(Roll(1, "doctor", p.Doctor)), "signer_address": "2 Clinic Street, " + a.Town.city + ", TX " + a.Town.zip})
				}
			}
			for i, x := range k.auths {
				if sent := AddDays(x[1], -12); sent <= asOf {
					r := M{"request_id": fmt.Sprintf("REQ-%s-%d", p.PatientID, i+1), "hcpcs": "A0428", "start_date": x[1], "rides_requested": 60, "sent_date": sent, "decision": "", "decided_date": "", "unique_tracking_number": "", "approved_from": "", "approved_to": "", "rides_approved": 0, "reason": ""}
					if came := AddDays(x[1], -5); came <= asOf {
						r["decision"], r["decided_date"], r["unique_tracking_number"], r["approved_from"], r["approved_to"], r["rides_approved"] = "affirmed", came, x[0]+"000", x[1], x[2], 60
					}
					asks = append(asks, r)
				}
			}
			c.Case["certifications"], c.Case["requests"] = certs, asks
		}
		r := SeriesRide{Trip: t, Answer: "wait"}
		signed := ""
		for _, day := range k.pcs {
			if day <= t.Date {
				signed = day
			}
		}
		for _, x := range k.auths {
			if t.Date >= x[1] && t.Date <= x[2] {
				r.Answer, r.Number = "approved", x[0]+"000" // Medicare's numbers have 14 characters
			}
		}
		if t.RidesBefore < 6 {
			r.Answer, r.Number = "free", ""
		}
		if signed == "" || DaysBetween(signed, t.Date) > 60 {
			r.Answer, r.Number = "no_certification", ""
		}
		r.Edge = signed == t.Date
		c.Rides = append(c.Rides, r)
		state := "done"
		if t.Date > asOf {
			state = "planned"
		}
		c.Case["rides"] = append(c.Case["rides"].([]M), M{"trip_id": t.TripID, "service_date": t.Date, "pickup_time": clock(t.Minute), "from": t.Origin.Name + " " + t.Origin.Street, "to": t.Dest.Name + " " + t.Dest.Street, "hcpcs": t.Code, "scheduled": true, "status": state, "other_supplier": false})
	}
	for _, p := range order {
		out = append(out, *by[p])
	}
	return
}
