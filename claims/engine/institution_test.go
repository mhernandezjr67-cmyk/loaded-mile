package engine

import (
	"strings"
	"testing"
)

func theHospital() *Institution {
	return &Institution{Name: "Gulf Example Hospital District", NPI: "9000000023", TaxID: "00-7654321", Taxonomy: "282NR1301X", Address: Address{"1 Pretend Hospital Dr", "Exampleton", "TX", "77001-0001"},
		BillType: "85", Arrangement: "own", VisitUrgent: "1", VisitPlanned: "3", PointOfOrigin: "1", PatientStatus: "01"}
}

func ownedByHospital(b *Batch) {
	b.Agencies[0].InstitutionBased, b.Agencies[0].Institution = T(), theHospital()
}

func TestHospitalAmbulance(t *testing.T) {
	r := check(t, emergency(), ownedByHospital)
	c := ready(t, r)
	h := c.Institutional
	if h == nil || h.BillType != "85" || h.VisitType != "1" || h.PatientStatus != "01" || h.Attending != nil || c.Agency.NPI != "9000000023" || c.Agency.TaxID != "007654321" || c.Payer.FilingCode != "MA" {
		t.Errorf("%+v %+v %+v", h, c.Agency, c.Payer)
	}
	for _, l := range c.Lines {
		if strings.Join(l.Modifiers, " ") != "RH QN" {
			t.Error(l)
		}
	}
	if !noted(r, "the same hospital also treated") {
		t.Error("no word about the claim for the visit")
	}
	shared := emergency()
	shared.PatientsOnBoard = 2
	c = ready(t, check(t, shared, ownedByHospital, func(b *Batch) { b.Agencies[0].Institution.Arrangement = "arranged" }))
	if strings.Join(c.Lines[0].Modifiers, " ") != "RH QM" || c.Ambulance.PatientsOnBoard != 2 { // value code 32 takes the place of GM
		t.Error(c.Lines[0].Modifiers)
	}
	died := emergency()
	died.Outcome, died.Patient.DeathDate, died.Signature = DiedBeforeLoading, "2026-12-01", nil
	c = ready(t, check(t, died, ownedByHospital))
	if strings.Join(c.Lines[0].Modifiers, " ") != "QL QN" || len(c.Lines) != 1 || c.Institutional.PatientStatus != "20" {
		t.Errorf("%+v %+v", c.Lines, c.Institutional)
	}
}

func TestHospitalPlannedTripNamesThePhysician(t *testing.T) {
	x := discharge()
	stops(t, check(t, x, ownedByHospital), "claim_data", "attending physician")
	x.Attending = &Attending{"Moreau", "Elise", "9000000024"}
	stops(t, check(t, x, ownedByHospital), "claim_data", "attending physician") // the check digit is wrong
	x.Attending.NPI = "9000000031"
	c := ready(t, check(t, x, ownedByHospital))
	if c.Institutional.Attending == nil || c.Institutional.VisitType != "3" {
		t.Errorf("%+v", c.Institutional)
	}
}

func TestHospitalHolds(t *testing.T) {
	for want, change := range map[string]func(*Batch){
		"Add its own name":                func(b *Batch) { b.Agencies[0].Institution = nil },
		"usable NPI":                      func(b *Batch) { b.Agencies[0].Institution.NPI = "1" },
		"bill_type":                       func(b *Batch) { b.Agencies[0].Institution.BillType = "21" },
		"arrangement":                     func(b *Batch) { b.Agencies[0].Institution.Arrangement = "" },
		"visit types":                     func(b *Batch) { b.Agencies[0].Institution.VisitPlanned = "" },
		"nine-digit ZIP":                  func(b *Batch) { b.Agencies[0].Institution.Address.Zip = "77001" },
		"does not say whether a hospital": func(b *Batch) { b.Agencies[0].InstitutionBased = nil },
	} {
		stops(t, check(t, emergency(), ownedByHospital, change), "record", want)
	}
	x := emergency()
	x.Accident = &Accident{Kind: "work", Date: "2026-12-01"}
	stops(t, check(t, x, ownedByHospital), "claim_data", "work accident")
	x = treatedOnly(commercial(emergency()), NoLetters)
	stops(t, check(t, x, ownedByHospital, billsAll), "record", "without a transport was not confirmed")
}

func TestWhichClaimOtherPayersWant(t *testing.T) {
	x := medicaid(emergency())
	x.Mileage.Charted = q("9.3")
	if c := ready(t, check(t, x, ownedByHospital)); c.Institutional != nil || c.Agency.NPI != sampleAgency().NPI {
		t.Error("Texas Medicaid wants the ambulance's own claim")
	}
	x = commercial(emergency())
	r := check(t, x, ownedByHospital)
	stops(t, r, "record", "is not on file")
	if r.Holds[0].Ask == nil || r.Holds[0].Ask.What != AskForm {
		t.Errorf("%+v", r.Holds)
	}
	x.Payers[0].Contract.ClaimForm = Professional
	if c := ready(t, check(t, x, ownedByHospital)); c.Institutional != nil || c.Lines[0].Modifiers[0] != "RH" || len(c.Lines[0].Modifiers) != 1 {
		t.Errorf("%+v", c.Lines)
	}
	x.Payers[0].Contract.ClaimForm = Institutional
	if c := ready(t, check(t, x, ownedByHospital)); c.Institutional == nil || c.Payer.FilingCode != "CI" {
		t.Errorf("%+v", c.Payer)
	}
	x.Payers = append(x.Payers, emergency().Payers...)
	x.Payers[0].GroupPlan = &GroupPlan{CurrentEmployment: T(), EmployerSize: n(500), MultiEmployer: F()}
	x.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10"}
	stops(t, check(t, x, ownedByHospital), "claim_data", "does not cover the same lines")
	x.Payers = append([]Payer{x.Payers[0]}, x.Payers...) // two plans before Medicare
	x.Payers[1].Name, x.Payers[1].GroupPlan = "Second Plan", nil
	if r := check(t, x, ownedByHospital); r.Status != Held {
		t.Errorf("%s", r.Status)
	}
}
