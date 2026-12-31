package care

import (
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/intake/nemsis"
)

// AsCharting writes a chart in the shape the charting part gives its finished
// charts, so that a program that reads charting can read reports from any other
// product through the same door. What only a trip can hold (a second insurance,
// an authorization, the certified reasons) is not in that shape.
func AsCharting(c *Chart, root *nemsis.Node, tz string) map[string]any {
	type m = map[string]any
	t := &c.Trip
	code := func(element string) any { return coded(root.One(element)) }
	codes := func(element string) []any {
		out := []any{}
		for _, n := range root.All(element) {
			if x := coded(n); x != nil {
				out = append(out, x)
			}
		}
		return out
	}
	pick := func(list map[string]string, key, element string) any {
		if v := list[key]; v != "" {
			return m{"code": v, "label": nemsis.Label(element, v)}
		}
		return code(element)
	}
	blank := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	crew := []m{}
	for i, g := range t.Crew {
		lev := any(nil)
		if v := map[string]string{"paramedic": "9925007", "aemt": "9925001", "emt": "9925005"}[g.Level]; v != "" {
			lev = m{"code": v, "label": nemsis.Label("eCrew.02", v)}
		} else if l := root.All("eCrew.02"); i < len(l) {
			lev = coded(l[i])
		}
		crew = append(crew, m{"user_id": g.Name, "level": lev}) // whoever does not know the number shows this as the name
	}
	zone, err := time.LoadLocation(tz)
	if err != nil {
		zone = time.UTC
	}
	b := &builder{r: root, zone: zone}
	local := func(n *nemsis.Node) any { // in the agency's own time, as the trip has it
		if n == nil {
			return nil
		}
		if at := b.clock(n); !at.IsZero() {
			return at.Format(time.RFC3339)
		}
		return nil
	}
	arrived := root.One("eTimes.11")
	if arrived == nil {
		arrived = root.One("eTimes.10")
	}
	times := m{"left_scene": local(root.One("eTimes.09")), "at_destination": local(arrived)}
	vitals, exams, treatments, medicines, signatures := []m{}, []m{}, []m{}, []m{}, []m{}
	for _, g := range root.All("eVitals.VitalGroup") {
		if holds(g) {
			vitals = append(vitals, m{"avpu": coded(g.One("eVitals.26"))})
		}
	}
	unable := func(b *bool) any {
		if b == nil {
			return nil
		}
		return m{"code": map[bool]string{true: "no", false: "yes"}[*b], "label": ""}
	}
	n := &t.Necessity
	if t.Care.ALSAssessmentBy != "" || n.CannotSit != nil || n.CannotWalk != nil || n.CannotGetUpAlone != nil || n.Reason != "" {
		exams = append(exams, m{"could_sit": unable(n.CannotSit), "could_stand": unable(n.CannotGetUpAlone), "could_walk": unable(n.CannotWalk), "notes": blank(n.Reason)})
	}
	// Care by others and care that was not given are left out here already.
	procs := []*nemsis.Node{}
	for _, g := range root.All("eProcedures.ProcedureGroup") {
		if !theirs(g, "eProcedures.03", "eProcedures.02", "eProcedures.15") {
			procs = append(procs, g.One("eProcedures.03"))
		}
	}
	for i, p := range t.Care.Procedures {
		x := m{"by": p.DoneBy, "procedure": m{"code": "", "label": p.Name}}
		if i < len(procs) {
			l, _ := named(procs[i], "SNOMED")
			x["procedure"] = m{"code": procs[i].Text, "label": l}
		}
		treatments = append(treatments, x)
	}
	meds := []*nemsis.Node{}
	for _, g := range root.All("eMedications.MedicationGroup") {
		if !theirs(g, "eMedications.03", "eMedications.02", "eMedications.13") {
			meds = append(meds, g)
		}
	}
	for i, p := range t.Care.Medications {
		x := m{"by": p.DoneBy, "medication": m{"code": "", "label": p.Name}}
		if i < len(meds) {
			x["medication"].(m)["code"] = meds[i].Get("eMedications.03")
			x["route"] = coded(meds[i].One("eMedications.04"))
		}
		medicines = append(medicines, x)
	}
	for _, g := range root.All("eOther.SignatureGroup") {
		reasons := []any{}
		for _, r := range g.All("eOther.13") {
			reasons = append(reasons, coded(r))
		}
		signatures = append(signatures, m{"signer": coded(g.One("eOther.12")), "reasons": reasons, "status": coded(g.One("eOther.15")), "relationship": coded(g.One("eOther.14")),
			"last_name": g.Get("eOther.20"), "first_name": g.Get("eOther.21"), "time": local(g.One("eOther.19")), "notes": sigNotes(t)})
	}
	outcome := map[string]string{engine.Transported: "4230001", engine.NoTransport: "", engine.DiedBeforeLoading: "4230013"}[t.Outcome]
	how := pick(map[string]string{"x": outcome}, "x", "eDisposition.30")
	if o := root.One("eDisposition.30"); o != nil && t.Outcome == engine.Transported && (o.Text == "4230001" || o.Text == "4230003") {
		how = coded(o)
	} else if o == nil && t.Outcome == engine.NoTransport { // the older files say it in one element
		switch root.Get("eDisposition.12") {
		case "4212025", "4212027":
			how = m{"code": "4230009", "label": nemsis.Label("eDisposition.30", "4230009")}
		case "4212007", "4212009", "4212011":
			how = nil
		default:
			how = m{"code": "4230013", "label": nemsis.Label("eDisposition.30", "4230013")}
		}
	}
	contact := code("eDisposition.27")
	if contact == nil {
		contact = map[string]any{"4212007": coded1("eDisposition.27", "4227005"), "4212009": coded1("eDisposition.27", "4227007"), "4212011": coded1("eDisposition.27", "4227009")}[root.Get("eDisposition.12")]
	}
	fromKinds := map[string]string{"hospital": "Y92.23", "physician_office": "Y92.531", "custodial_facility": "Y92.1", "residence": "Y92.09", "skilled_nursing": "Y92.12"}
	toKinds := map[string]string{"residence": "4221001", "hospital": "4221005", "dialysis_center": "4221025", "diagnostic_site": "4221027", "custodial_facility": "4221029", "skilled_nursing": "4221041"}
	if root.Get("eDisposition.21") == "4221003" {
		toKinds["hospital"] = "4221003"
	}
	from := any(nil)
	if v := fromKinds[t.Origin.Kind]; v != "" {
		from = m{"code": v, "label": t.Origin.Kind}
	} else if x := root.One("eScene.09"); x != nil {
		from = m{"code": x.Text, "label": x.Text}
	}
	reasons := codes("eDisposition.20")
	pcs := m{}
	if t.PCS != nil {
		first, last := root.Get("ePayment.07"), root.Get("ePayment.06")
		pcs = m{"pcs": coded1("ePayment.02", "9922005"), "pcs_date": t.PCS.SignedDate, "pcs_signer_type": code("ePayment.05"), "pcs_signer_first": first, "pcs_signer_last": last}
	}
	payer, member := any(nil), any(nil)
	if len(t.Payers) > 0 {
		payer, member = blank(t.Payers[0].Name), blank(t.Payers[0].MemberID)
	}
	sex := map[string]string{"F": "9919001", "M": "9919003", "U": "9919005"}[t.Patient.Sex]
	loaded := any(nil)
	if q := t.Mileage.Charted; q != nil {
		loaded = q
	} else if a, b := t.Mileage.OdometerAtPickup, t.Mileage.OdometerAtDestination; a != nil && b != nil && *b >= *a {
		loaded = ptr(*b - *a)
	}
	var kg any
	if x := root.One("eExam.01"); x != nil {
		if q, ok := thousandths(x.Text); ok {
			kg = q
		}
	}
	var riders any
	if t.PatientsOnBoard > 0 {
		riders = t.PatientsOnBoard
	}
	var dx any
	others := []any{}
	for i, d := range t.Diagnoses {
		x := m{"code": d, "label": d}
		if i == 0 && d == strings.ToUpper(root.Get("eSituation.11")) {
			dx = x
		} else {
			others = append(others, x)
		}
	}
	doc := m{"agency_id": t.AgencyID, "trip_id": t.TripID, "status": "finished", "service_date": blank(string(t.DateOfService)), "loaded_miles": loaded, "needs_review": []string{},
		"trip":      m{"run_number": blank(c.Run), "unit": blank(c.Unit), "service_type": code("eResponse.05"), "dispatch_reason": code("eDispatch.01"), "response_mode": code("eResponse.23"), "response_details": codes("eResponse.24")},
		"crew":      crew,
		"times":     times,
		"patient":   m{"last_name": t.Patient.LastName, "first_name": t.Patient.FirstName, "middle_name": blank(t.Patient.MiddleName), "birth_date": blank(string(t.Patient.BirthDate)), "sex": coded1("ePatient.25", sex), "weight_kg": kg, "address": blank(t.Patient.Address.Street), "home_zip": blank(t.Patient.Address.Zip), "home_city": blank(t.Patient.Address.City), "home_state": blank(t.Patient.Address.State), "phone": blank(c.Phone)},
		"coverage":  m{"payment_method": code("ePayment.01"), "payer_name": payer, "member_id": member},
		"situation": m{"complaint": blank(root.Get("eSituation.04")), "impression": dx, "other_impressions": others, "symptom": nil},
		"vitals":    vitals, "exams": exams, "treatments": treatments, "medications": medicines,
		"transport": m{"contact": contact, "evaluation": code("eDisposition.28"), "outcome": how, "pickup_type": from, "pickup_name": blank(t.Origin.Name), "pickup_address": blank(t.Origin.Address.Street), "pickup_zip": blank(t.Origin.Address.Zip), "pickup_city": blank(t.Origin.Address.City), "pickup_state": blank(t.Origin.Address.State),
			"destination_type": pick(toKinds, t.Destination.Kind, "eDisposition.21"), "destination_name": blank(t.Destination.Name), "destination_address": blank(t.Destination.Address.Street), "destination_zip": blank(t.Destination.Address.Zip), "destination_city": blank(t.Destination.Address.City), "destination_state": blank(t.Destination.Address.State),
			"destination_reason": reasons, "moved_to_ambulance": code("eDisposition.13"), "patients_in_unit": riders},
		"mileage":   m{"odo_scene": t.Mileage.OdometerAtPickup, "odo_destination": t.Mileage.OdometerAtDestination},
		"narrative": m{"text": blank(c.Words)}, "signatures": signatures,
	}
	for k, v := range pcs {
		doc["transport"].(m)[k] = v
	}
	return doc
}

func sigNotes(t *engine.Trip) any {
	if t.Signature == nil || t.Signature.WhyPatientCouldNot == "" {
		return nil
	}
	return t.Signature.WhyPatientCouldNot
}

func coded(n *nemsis.Node) any {
	if n == nil || n.Text == "" {
		return nil
	}
	return map[string]any{"code": n.Text, "label": nemsis.Label(n.Name, n.Text)}
}

func coded1(element, code string) any {
	if code == "" {
		return nil
	}
	return map[string]any{"code": code, "label": nemsis.Label(element, code)}
}
