package fake

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

type doc struct {
	strings.Builder
	style  string
	prefix string
}

func (w *doc) open(n string, attr ...string) {
	w.WriteString("<" + w.prefix + n)
	for i := 0; i+1 < len(attr); i += 2 {
		fmt.Fprintf(w, " %s=%q", attr[i], attr[i+1])
	}
	w.WriteString(">")
	w.nl()
}
func (w *doc) close(n string) { w.WriteString("</" + w.prefix + n + ">"); w.nl() }
func (w *doc) nl() {
	if w.style != "batch" { // this product writes everything on few lines
		w.WriteString("\n")
	}
}

// put writes one value, or a reason why there is none.
func (w *doc) put(n, v string, attr ...string) {
	if v == "" {
		if w.style != "older" {
			w.WriteString("<" + w.prefix + n + ` xsi:nil="true" NV="7701003"/>`)
			w.nl()
		}
		return
	}
	w.WriteString("<" + w.prefix + n)
	for i := 0; i+1 < len(attr); i += 2 {
		fmt.Fprintf(w, " %s=%q", attr[i], attr[i+1])
	}
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	w.WriteString(">" + r.Replace(v) + "</" + w.prefix + n + ">")
	w.nl()
}

func (w *doc) time(n string, t time.Time) {
	if t.IsZero() {
		w.put(n, "")
		return
	}
	if w.style == "older" {
		w.put(n, t.UTC().Format("2006-01-02T15:04:05Z"))
		return
	}
	w.put(n, t.Format("2006-01-02T15:04:05-07:00"))
}

func pick(b bool, x, y string) string {
	if b {
		return x
	}
	return y
}

// Write gives the file an agency's product would export for these calls.
func Write(a *Agency, trips []*Trip, r *rand.Rand) []byte {
	w := &doc{style: a.Style}
	version := "3.5.1"
	if a.Style == "older" {
		version = "3.4.0"
	}
	if a.Style == "batch" {
		w.prefix = "nem:"
	}
	enc := "UTF-8"
	if a.Style == "blanks" {
		enc = "windows-1252"
	}
	fmt.Fprintf(w, `<?xml version="1.0" encoding="%s"?>`+"\n", enc)
	ns := `xmlns="http://www.nemsis.org"`
	if w.prefix != "" {
		ns = `xmlns:nem="http://www.nemsis.org"`
	}
	fmt.Fprintf(w, `<%sEMSDataSet %s xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:schemaLocation="http://www.nemsis.org https://nemsis.org/media/nemsis_v3/%s.251001CP2/XSDs/NEMSIS_XSDs/EMSDataSet_v3.xsd">`, w.prefix, ns, version)
	w.nl()
	w.open("Header")
	w.open("DemographicGroup")
	w.put("dAgency.01", "S"+a.Number)
	w.put("dAgency.02", a.Number)
	w.put("dAgency.04", "48")
	w.close("DemographicGroup")
	for _, t := range trips {
		w.report(t, r)
	}
	w.close("Header")
	w.close("EMSDataSet")
	if a.Style == "blanks" {
		return []byte(strings.ReplaceAll(w.String(), "Crew arrived", "Crew arrived \x96 no delay \x96")) // a dash as old Windows writes it
	}
	return []byte(w.String())
}

func (w *doc) address(street, zip, e1, e2, e3, e4 string) {
	w.put(e1, street)
	switch w.style {
	case "older":
		w.put(e2, "Typed City")
	default:
		w.put(e2, pick(zip == "", "", "1341393"))
	}
	w.put(e3, pick(zip == "", "", "48"))
	w.put(e4, zip)
}

func (w *doc) report(t *Trip, r *rand.Rand) {
	a := t.Agency
	id := t.UUID
	if w.style == "restless" {
		id = uuid(r) // a new one for every export
	}
	if w.style == "older" {
		w.open("PatientCareReport")
	} else {
		w.open("PatientCareReport", "UUID", id)
	}
	w.open("eRecord")
	w.put("eRecord.01", t.Number)
	w.open("eRecord.SoftwareApplicationGroup")
	w.put("eRecord.02", "Pretend Charting Co")
	w.put("eRecord.03", "Pretend "+w.style)
	w.put("eRecord.04", "1.0")
	w.close("eRecord.SoftwareApplicationGroup")
	w.close("eRecord")
	w.open("eResponse")
	w.open("eResponse.AgencyGroup")
	w.put("eResponse.01", a.Number)
	w.put("eResponse.02", a.Name)
	w.close("eResponse.AgencyGroup")
	w.put("eResponse.03", "I"+t.Run)
	w.put("eResponse.04", t.Run)
	w.open("eResponse.ServiceGroup")
	w.put("eResponse.05", t.Service)
	w.close("eResponse.ServiceGroup")
	w.put("eResponse.07", pick(w.style == "older", "2207003", "2207015"))
	w.put("eResponse.13", pick(w.style == "restless", t.Unit, "VIN"+t.Unit))
	if w.style != "restless" {
		w.put("eResponse.14", t.Unit)
	}
	carried := t.Outcome == "carried"
	odo := func(n int) string { return fmt.Sprintf("%d.%d", n/10, n%10) }
	if carried && w.style != "batch" {
		w.put("eResponse.20", odo(t.Odo))
		w.put("eResponse.21", odo(t.Odo+t.Miles))
	}
	w.put("eResponse.23", pick(t.Service == "2205001", "2223001", "2223005"))
	w.close("eResponse")
	w.open("eDispatch")
	w.put("eDispatch.01", "2301021")
	w.close("eDispatch")
	w.open("eCrew")
	for i, p := range t.Crew {
		w.open("eCrew.CrewGroup")
		w.put("eCrew.01", p.Number)
		w.put("eCrew.02", pick(w.style == "restless" && p.Number != "777777", "", p.Level))
		w.put("eCrew.03", pick(i == 0, "2403013", "2403003"))
		w.close("eCrew.CrewGroup")
	}
	w.close("eCrew")
	w.open("eTimes")
	w.time("eTimes.03", t.Sent)
	w.time("eTimes.05", t.Moving)
	if t.Outcome != "no_patient" {
		w.time("eTimes.06", t.Scene)
	}
	if carried {
		w.time("eTimes.09", t.Left)
		w.time("eTimes.11", t.There)
	}
	w.close("eTimes")
	if t.Outcome != "no_patient" {
		w.open("ePatient")
		w.open("ePatient.PatientNameGroup")
		w.put("ePatient.02", t.Last)
		w.put("ePatient.03", t.First)
		w.close("ePatient.PatientNameGroup")
		w.address(t.Street, t.Zip, "ePatient.05", "ePatient.06", "ePatient.08", "ePatient.09")
		w.put("ePatient.12", "000112222")
		if w.style == "older" {
			w.put("ePatient.13", pick(t.Sex == "F", "9906001", "9906003"))
		}
		w.put("ePatient.17", t.Birth)
		w.put("ePatient.18", t.Phone)
		if w.style != "older" {
			w.put("ePatient.25", pick(t.Sex == "F", "9919001", "9919003"))
		}
		w.close("ePatient")
		w.payment(t)
	}
	w.open("eScene")
	from, ask := t.From, ""
	switch {
	case t.Home:
		w.put("eScene.09", "Y92.009")
		w.address(t.Street, t.Zip, "eScene.15", "eScene.17", "eScene.18", "eScene.19")
	case from != nil:
		ask = map[string]string{"skilled_nursing": "Y92.129", "custodial_facility": "Y92.199", "dialysis_center": "Y92.538", "hospital": "Y92.239"}[from.Kind]
		w.put("eScene.09", ask)
		w.put("eScene.10", from.Code)
		w.put("eScene.13", from.Name)
		w.address(from.Street, from.Zip, "eScene.15", "eScene.17", "eScene.18", "eScene.19")
	default:
		w.put("eScene.09", "Y92.410")
		w.address("I-20 at mile marker 138", "79701", "eScene.15", "eScene.17", "eScene.18", "eScene.19")
	}
	w.close("eScene")
	w.open("eSituation")
	w.put("eSituation.02", "9922001")
	if len(t.Dx) > 0 && t.Outcome != "no_patient" {
		w.put("eSituation.11", t.Dx[0])
		for _, x := range t.Dx[1:] {
			w.put("eSituation.12", x)
		}
	}
	w.close("eSituation")
	if t.Outcome == "dead" || t.Outcome == "tried" {
		w.open("eArrest")
		w.put("eArrest.01", "3001003")
		w.put("eArrest.03", pick(t.Outcome == "tried", "3003005", "3003007"))
		w.put("eArrest.18", "3018003")
		w.close("eArrest")
	}
	w.open("eNarrative")
	w.put("eNarrative.01", t.Words)
	w.close("eNarrative")
	if carried {
		w.open("eVitals")
		w.open("eVitals.VitalGroup")
		w.time("eVitals.01", t.Scene)
		w.put("eVitals.26", "3326001")
		w.close("eVitals.VitalGroup")
		w.close("eVitals")
		w.open("eMedications")
		for _, m := range t.Meds {
			w.open("eMedications.MedicationGroup")
			w.time("eMedications.01", t.Scene)
			w.put("eMedications.02", "9923001")
			w.put("eMedications.03", m, "CodeType", "9924003")
			w.put("eMedications.04", "9927023")
			w.put("eMedications.09", t.Crew[0].Number)
			w.close("eMedications.MedicationGroup")
		}
		// Not this crew's care, and care that was refused. Neither may reach a claim.
		w.open("eMedications.MedicationGroup")
		w.put("eMedications.02", "9923003")
		w.put("eMedications.03", "1191")
		w.close("eMedications.MedicationGroup")
		w.open("eMedications.MedicationGroup")
		w.put("eMedications.02", "9923001")
		w.put("eMedications.03", "161", "PN", "8801019")
		w.close("eMedications.MedicationGroup")
		w.close("eMedications")
		w.open("eProcedures")
		for _, p := range t.Procs {
			w.open("eProcedures.ProcedureGroup")
			w.time("eProcedures.01", t.Scene)
			w.put("eProcedures.02", "9923001")
			w.put("eProcedures.03", p)
			w.put("eProcedures.06", "9923003")
			w.put("eProcedures.09", t.Crew[0].Number)
			w.close("eProcedures.ProcedureGroup")
		}
		w.close("eProcedures")
	}
	w.disposition(t, carried)
	w.other(t)
	if w.style == "batch" && carried { // this product keeps the miles in an element of its own
		w.open("eCustomResults")
		w.open("eCustomResults.ResultsGroup")
		w.put("eCustomResults.01", odo(max(t.Miles, -t.Miles)))
		w.put("eCustomResults.02", "pretendTrip.07")
		w.close("eCustomResults.ResultsGroup")
		w.close("eCustomResults")
	}
	w.close("PatientCareReport")
}

func (w *doc) payment(t *Trip) {
	w.open("ePayment")
	w.put("ePayment.01", map[string]string{"MB": "2601005", "MC": "2601003", "CI": "2601001"}[t.PayerType])
	if t.PCS {
		w.open("ePayment.CertificateGroup")
		w.put("ePayment.02", "9922005")
		w.put("ePayment.03", t.Sent.Format("2006-01-02")+"T00:00:00-06:00")
		w.put("ePayment.04", "2604001")
		w.put("ePayment.05", "2605009")
		w.put("ePayment.06", "Signer")
		w.put("ePayment.07", "Nurse")
		w.close("ePayment.CertificateGroup")
	}
	insure := func(name, kind, member, rank string) {
		w.open("ePayment.InsuranceGroup")
		w.put("ePayment.10", name)
		w.put("ePayment.11", rank)
		w.put("ePayment.18", member)
		w.put("ePayment.22", "2622001")
		w.put("ePayment.57", kind)
		w.close("ePayment.InsuranceGroup")
	}
	if t.Second != "" { // the second one first, as some products list them
		insure(t.Second, "MC", t.Second2, "2611005")
	}
	insure(t.Payer, t.PayerType, t.Member, "2611003")
	if t.PCS {
		w.put("ePayment.41", "2641003")
		w.put("ePayment.41", "2641005")
	}
	w.close("ePayment")
}

func (w *doc) disposition(t *Trip, carried bool) {
	w.open("eDisposition")
	if carried && t.To != nil {
		w.open("eDisposition.DestinationGroup")
		w.put("eDisposition.01", t.To.Name)
		if w.style != "older" {
			w.put("eDisposition.02", t.To.Code)
		}
		w.address(t.To.Street, t.To.Zip, "eDisposition.03", "eDisposition.04", "eDisposition.05", "eDisposition.07")
		w.close("eDisposition.DestinationGroup")
		w.put("eDisposition.11", fmt.Sprint(t.Riders))
	}
	if w.style == "older" {
		w.put("eDisposition.12", map[string]string{"carried": "4212033", "refused": "4212025", "no_patient": "4212011", "tried": "4212019", "dead": "4212015"}[t.Outcome])
	} else {
		w.open("eDisposition.IncidentDispositionGroup")
		w.put("eDisposition.27", pick(t.Outcome == "no_patient", "4227009", "4227001"))
		w.put("eDisposition.30", map[string]string{"carried": "4230001", "refused": "4230009", "no_patient": "", "tried": "4230013", "dead": "4230013"}[t.Outcome])
		w.close("eDisposition.IncidentDispositionGroup")
	}
	if carried {
		w.put("eDisposition.13", pick(t.Stretcher, "9909013", "9909001"))
		w.put("eDisposition.20", "4220001")
		if t.To != nil {
			w.put("eDisposition.21", map[string]string{"hospital": "4221003", "skilled_nursing": "4221041", "custodial_facility": "4221029", "dialysis_center": "4221025", "": "4221033"}[t.To.Kind])
		}
	}
	w.close("eDisposition")
}

func (w *doc) other(t *Trip) {
	if t.Sign == "" {
		return
	}
	sign := func(who, reason, status, last, first string) {
		w.open("eOther.SignatureGroup")
		w.put("eOther.12", who)
		w.put("eOther.13", reason)
		if who == "4512017" {
			w.put("eOther.14", "4514005")
		}
		w.put("eOther.15", status)
		if status == "4515031" {
			w.time("eOther.19", t.There)
		}
		w.put("eOther.20", last)
		w.put("eOther.21", first)
		w.close("eOther.SignatureGroup")
	}
	w.open("eOther")
	switch t.Sign {
	case "patient":
		sign("4512015", "4513005", "4515031", t.Last, t.First)
	case "representative":
		sign("4512015", "4513005", "4515023", "", "")
		sign("4512017", "4513005", "4515031", t.Last, "Daughter")
	case "crew":
		sign("4512015", "4513005", "4515023", "", "")
		sign("4512003", "4513005", "4515031", t.Crew[0].Last, t.Crew[0].First)
		sign("4512005", "4513007", "4515031", "Nurse", "Receiving")
	}
	w.close("eOther")
}

// Lists gives the agency's own file of people and places (DEMDataSet).
func (a *Agency) Lists() []byte {
	w := &doc{style: a.Style}
	w.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<DEMDataSet xmlns="http://www.nemsis.org" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` + "\n")
	w.open("DemographicReport")
	w.open("dAgency")
	w.put("dAgency.01", "S"+a.Number)
	w.put("dAgency.02", a.Number)
	w.put("dAgency.03", a.Name)
	w.close("dAgency")
	w.open("dPersonnel")
	for _, p := range a.Staff {
		w.open("dPersonnel.PersonnelGroup")
		w.open("dPersonnel.NameGroup")
		w.put("dPersonnel.01", p.Last)
		w.put("dPersonnel.02", p.First)
		w.close("dPersonnel.NameGroup")
		w.put("dPersonnel.21", "E"+p.Number)
		w.open("dPersonnel.LicensureGroup")
		w.put("dPersonnel.22", "48")
		w.put("dPersonnel.23", p.Number)
		w.put("dPersonnel.24", p.Level)
		w.close("dPersonnel.LicensureGroup")
		w.close("dPersonnel.PersonnelGroup")
	}
	w.close("dPersonnel")
	w.open("dFacility")
	for _, p := range a.Places {
		w.open("dFacilityGroup")
		w.put("dFacility.01", p.Facility)
		w.open("dFacility.FacilityGroup")
		w.put("dFacility.02", p.Name)
		w.put("dFacility.03", p.Code)
		w.put("dFacility.07", p.Street)
		w.put("dFacility.09", "48")
		w.put("dFacility.10", p.Zip)
		w.close("dFacility.FacilityGroup")
		w.close("dFacilityGroup")
	}
	w.close("dFacility")
	w.close("DemographicReport")
	w.close("DEMDataSet")
	return []byte(w.String())
}
