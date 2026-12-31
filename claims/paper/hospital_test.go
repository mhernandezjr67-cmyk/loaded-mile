package paper

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
)

// owned is a sample trip billed by the hospital that owns the ambulance.
func owned(t *testing.T) *engine.Claim {
	t.Helper()
	c, _ := ready(t)
	c.Agency = engine.ClaimAgency{Name: "Gulf Example Hospital District", NPI: "9000000023", TaxID: "00-7654321", Taxonomy: "282NR1301X", Address: engine.Address{Street: "1 Pretend Hospital Dr", City: "Exampleton", State: "TX", Zip: "77001-0001"}}
	c.Institutional = &engine.Hospital{BillType: "85", VisitType: "1", PointOfOrigin: "1", PatientStatus: "01"}
	return c
}

func onSheet(f *Form) map[string]string {
	m := map[string]string{}
	for _, b := range f.Boxes {
		m[b.Box] = b.Value
	}
	return m
}

func TestAHospitalsClaim(t *testing.T) {
	o := office(t)
	c := owned(t)
	f := Fill(c, o, today)
	if len(f.Errors) != 1 || !has(f.Errors, "box 1, line 1 has room for 25") || f.Boxes != nil {
		t.Fatal(f.Errors)
	}
	s := o.Agencies["BAY"]
	s.NameOnForm = "Gulf Example Hosp Dist"
	o.Agencies["BAY"] = s
	c.PCSNote, c.Diagnoses = "PCS on file for the trip, signed on the day before by the physician", []string{"R079", "I10", "E119"}
	c.Lines[1].Modifiers = append(c.Lines[1].Modifiers, "GY")
	f = Fill(c, o, today)
	if len(f.Errors) > 0 || len(f.Pages) > 0 {
		t.Fatal(f.Errors)
	}
	day := string(c.DateOfService[5:7] + c.DateOfService[8:10] + c.DateOfService[2:4])
	want(t, onSheet(f), "1, line 1", "GULF EXAMPLE HOSP DIST", "1, line 3", "EXAMPLETON TX 770010001", "1, line 4", "5555550100", "4", "0851", "6 from", day, "6 through", day,
		"14", "1", "17", "01", "39a code", "A0", "39a amount", c.Ambulance.Origin.Address.Zip[:5], "42, line 1", "0540", "44, line 1", c.Lines[0].HCPCS+strings.Join(c.Lines[0].Modifiers, ""), "47, line 1", cents(c.Lines[0].ChargeCents),
		"48, line 1", "", "48, line 2", cents(c.Lines[1].ChargeCents), "42, line 23", "0001", "47, line 23", cents(c.TotalCents), "48, line 23", cents(c.Lines[1].ChargeCents),
		"50A", "MEDICARE PART B", "53A", "Y", "56", "9000000023", "59A", "18", "66", "0", "67", "R079", "67A", "I10", "67B", "E119", "80, line 1", "PCS ON FILE FOR THE", "80, line 2", "TRIP SIGNED ON THE DAY", "81a", "B3", "81a, second part", "282NR1301X")
	if !has(f.ByHand, "Mail it to Medicare Part B, 100 Pretend Way, Exampleton, TX 75001.") || !has(f.ByHand, "fewer than 25") {
		t.Error(f.ByHand)
	}
	if x := f.Sheet(); !strings.Contains(x, "Boxes that are not listed stay empty") || !strings.Contains(x, "GULF EXAMPLE HOSP DIST") {
		t.Error(x)
	}

	// A replacement after another insurer, for a patient who died, two on board.
	c.Frequency, c.OriginalNumber = "7", "21234500012304TXA"
	c.Institutional.PatientStatus, c.Patient.DeathDate, c.Ambulance.PatientsOnBoard = "20", c.DateOfService, 2
	c.Institutional.Conditions = []string{"77", "D1"}
	c.Institutional.Values = []engine.CodeAmount{{Code: "14", AmountCents: 50000}}
	c.Institutional.Occurrences = []engine.CodeDate{{Code: "02", Date: "2026-12-20"}, {Code: "33", Date: "2026-12-21"}, {Code: "24", Date: "2026-12-22"}, {Code: "25", Date: "2026-12-23"}}
	c.Payer.Position = "S"
	c.OtherPayers = []engine.ClaimPayer{{Position: "P", Kind: engine.AutoNoFault, Name: "Pretend Auto", MemberID: "PA 1", Relationship: "18", Subscriber: c.Payer.Subscriber,
		Adjudication: &engine.Adjudication{Date: "2026-12-29", Lines: []engine.AdjudicatedLine{{HCPCS: "A0427", PaidCents: 50000}}}}}
	f = Fill(c, o, today)
	want(t, onSheet(f), "4", "0857", "18", "77", "19", "D1", "31a code", "02", "31a date", "122026", "32a code", "24", "34a code", "33", "31b code", "55", "31b date", day,
		"39a code", "14", "39a amount", "500.00", "40a code", "32", "40a amount", "2", "41a code", "A0", "50A", "PRETEND AUTO", "54A", "500.00", "60A", "PA1", "50B", "MEDICARE PART B", "54B", "", "64A", "", "64B", "21234500012304TXA")
	if len(f.Errors) > 0 || !has(f.ByHand, "Attach the payment statement or denial from Pretend Auto") {
		t.Error(f.Errors, f.ByHand)
	}

	c.PCSNote = strings.Repeat("too much to say ", 7)
	delete(o.Payers, c.Payer.OfficeAllyID)
	if f = Fill(c, o, today); !has(f.Errors, "do not fit in box 80") || !has(f.Errors, "no full mailing address") {
		t.Error(f.Errors)
	}
}
