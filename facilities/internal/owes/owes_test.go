package owes

import (
	"encoding/json"
	"slices"
	"testing"
)

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

const day = "2026-05-10"

// base is a Medicare patient in a nursing home paid by Part A since May 1.
func base(purpose string, change func(*Facts)) *Facts {
	f := &Facts{ServiceDate: day, PayerKind: "medicare", Purpose: purpose, MedicallyNecessary: yes(),
		From: Place{"nursing_home", "N1"}, To: Place{"doctor_office", ""},
		Stays: []Stay{{Kind: "snf_part_a", FacilityID: "N1", From: "2026-05-01"}}}
	if change != nil {
		change(f)
	}
	return f
}

func TestDecide(t *testing.T) {
	hospital := func(from, to string) func(*Facts) {
		return func(f *Facts) {
			f.Stays = []Stay{{Kind: "hospital_inpatient", FacilityID: "H1", From: from, To: to}}
			f.From, f.To = Place{"hospital", "H1"}, Place{"outside_site", ""}
		}
	}
	medicaid := func(more func(*Facts)) func(*Facts) {
		return func(f *Facts) {
			f.PayerKind, f.Stays = "medicaid", []Stay{{Kind: "nursing_home", FacilityID: "N1", From: "2025-01-01"}}
			f.RequestedBy = "N1"
			if more != nil {
				more(f)
			}
		}
	}
	hospice := func(from string, related *bool) func(*Facts) {
		return func(f *Facts) {
			f.Stays = []Stay{{Kind: "hospice", FacilityID: "C1", From: from, Related: related}}
			f.From, f.To = Place{"home", ""}, Place{"hospital", "H1"}
		}
	}
	for _, c := range []struct {
		name    string
		f       *Facts
		who, by string
		rule    string
	}{
		// Medicare Part A in a nursing home.
		{"doctor visit", base("doctor_visit", nil), Facility, "N1", "part_a"},
		{"back from the doctor", base("doctor_visit", func(f *Facts) { f.ReturnLeg = true; f.From, f.To = f.To, f.From }), Facility, "N1", "part_a"},
		{"imaging center outside a hospital", base("outside_site", nil), Facility, "N1", "part_a"},
		{"ordinary hospital outpatient care", base("hospital_outpatient", nil), Facility, "N1", "part_a"},
		{"dialysis", base("dialysis", nil), Insurer, "", "part_a_excluded"},
		{"emergency care", base("emergency_care", nil), Insurer, "", "part_a_excluded"},
		{"an MRI at a hospital", base("excluded_hospital_service", nil), Insurer, "", "part_a_excluded"},
		{"to a hospital to be admitted", base("admission", func(f *Facts) { f.To = Place{"hospital", "H1"} }), Insurer, "", "part_a_excluded"},
		{"home for good", base("going_home", func(f *Facts) { f.To = Place{"home", ""}; f.BackByMidnight = no() }), Insurer, "", "part_a_excluded"},
		{"home, and back the same night", base("going_home", func(f *Facts) { f.To = Place{"home", ""}; f.BackByMidnight = yes() }), Facility, "N1", "part_a"},
		{"home, nobody knows if back", base("going_home", func(f *Facts) { f.To = Place{"home", ""} }), Person, "", "part_a_back"},
		{"first ride in", base("admission", func(f *Facts) {
			f.Stays[0].From = day
			f.From, f.To = Place{"hospital", "H1"}, Place{"nursing_home", "N1"}
		}), Insurer, "", "part_a_excluded"},
		{"one nursing home to another", base("transfer", func(f *Facts) {
			f.Stays[0].To = day
			f.Stays = append([]Stay{{Kind: "snf_part_a", FacilityID: "N2", From: day}}, f.Stays...)
			f.To = Place{"nursing_home", "N2"}
		}), Facility, "N1", "part_a"},
		{"nobody knows what for", base("", nil), Person, "", "part_a_purpose"},
		{"nobody knows if needed", base("doctor_visit", func(f *Facts) { f.MedicallyNecessary = nil }), Person, "", "part_a_necessary"},
		{"no ambulance needed", base("doctor_visit", func(f *Facts) { f.MedicallyNecessary = no() }), Person, "", "part_a_not_necessary"},
		{"no ambulance needed, and it agreed to pay", base("doctor_visit", func(f *Facts) {
			f.MedicallyNecessary, f.Agreement = no(), &Agreement{"N1", "A. Admin", "2026-01-02"}
		}), Facility, "N1", "agreement"},
		{"a day after the stay", base("doctor_visit", func(f *Facts) { f.Stays[0].To = "2026-05-09" }), Insurer, "", "ordinary"},
		{"a day before the stay", base("doctor_visit", func(f *Facts) { f.Stays[0].From = "2026-05-11" }), Insurer, "", "ordinary"},
		{"Medicare Advantage", base("doctor_visit", func(f *Facts) { f.PayerKind = "medicare_advantage" }), Person, "", "part_a_plan"},
		{"a stay without a name", base("doctor_visit", func(f *Facts) { f.Stays[0].FacilityID = "" }), Person, "", "part_a"},

		// Hospital inpatients.
		{"a test elsewhere during a hospital stay", base("test_during_stay", hospital("2026-05-08", "2026-05-14")), Facility, "H1", "inpatient"},
		{"the ride back from it", base("test_during_stay", func(f *Facts) {
			hospital("2026-05-08", "")(f)
			f.ReturnLeg = true
			f.From, f.To = f.To, f.From
		}), Facility, "H1", "inpatient"},
		{"brought in and admitted", base("admission", func(f *Facts) {
			hospital(day, "")(f)
			f.From, f.To = Place{"scene", ""}, Place{"hospital", "H1"}
		}), Insurer, "", "inpatient_arrival"},
		{"discharged home", base("going_home", func(f *Facts) { hospital("2026-05-01", day)(f); f.To = Place{"home", ""} }), Insurer, "", "ordinary"},
		{"one hospital to another", base("transfer", func(f *Facts) {
			hospital("2026-05-08", day)(f)
			f.Stays = append(f.Stays, Stay{Kind: "hospital_inpatient", FacilityID: "H2", From: day})
			f.To = Place{"hospital", "H2"}
		}), Insurer, "", "ordinary"},
		{"a test on the day of admission", base("test_during_stay", hospital(day, "")), Person, "", "inpatient_edge"},
		{"inpatient with a commercial plan", base("test_during_stay", func(f *Facts) { hospital("2026-05-08", "")(f); f.PayerKind = "commercial" }), Person, "", "inpatient_other_plan"},
		{"brought in with a commercial plan", base("admission", func(f *Facts) {
			hospital(day, "")(f)
			f.PayerKind, f.From, f.To = "commercial", Place{"scene", ""}, Place{"hospital", "H1"}
		}), Insurer, "", "ordinary"},

		// Hospice.
		{"for the terminal illness", base("hospital_outpatient", hospice("2026-04-01", yes())), Facility, "C1", "hospice"},
		{"for something else", base("hospital_outpatient", hospice("2026-04-01", no())), Insurer, "", "ordinary"},
		{"nobody asked the hospice", base("hospital_outpatient", hospice("2026-04-01", nil)), Person, "", "hospice_related"},
		{"home on the first day", base("going_home", func(f *Facts) { hospice(day, yes())(f); f.To = Place{"home", ""} }), Insurer, "", "hospice_first_day"},
		{"somewhere else on the first day", base("other", hospice(day, yes())), Person, "", "hospice_first_day"},
		{"with a Medicare Advantage plan", base("hospital_outpatient", func(f *Facts) { hospice("2026-04-01", yes())(f); f.PayerKind = "medicare_advantage" }), Facility, "C1", "hospice"},
		{"hospice and Part A, for something else", base("doctor_visit", func(f *Facts) {
			f.Stays = append(f.Stays, Stay{Kind: "hospice", FacilityID: "C1", From: "2026-04-01", Related: no()})
		}), Facility, "N1", "part_a"},

		// Texas Medicaid.
		{"no authorization", base("doctor_visit", medicaid(func(f *Facts) { f.Payer = Payer{Status: "denied", Denial: "no_authorization"} })), Facility, "N1", "no_authorization"},
		{"no authorization, and nobody knows who called", base("doctor_visit", medicaid(func(f *Facts) {
			f.Payer, f.RequestedBy = Payer{Status: "denied", Denial: "no_authorization"}, ""
		})), Person, "", "no_authorization_who"},
		{"no authorization on an emergency", base("emergency_care", medicaid(func(f *Facts) {
			f.Payer, f.Emergency = Payer{Status: "denied", Denial: "no_authorization"}, true
		})), Insurer, "", "ordinary"},
		{"ordinary ride of a resident", base("doctor_visit", medicaid(func(f *Facts) { f.SeverelyDisabled = no() })), Facility, "N1", "texas_ordinary_ride"},
		{"severely disabled resident", base("doctor_visit", medicaid(func(f *Facts) { f.SeverelyDisabled = yes() })), Insurer, "", "ordinary"},
		{"resident, not known how disabled", base("doctor_visit", medicaid(nil)), Person, "", "texas_ride"},
		{"resident to dialysis", base("dialysis", medicaid(func(f *Facts) { f.SeverelyDisabled = no() })), Insurer, "", "ordinary"},
		{"resident whose family called", base("doctor_visit", medicaid(func(f *Facts) { f.RequestedBy = ""; f.SeverelyDisabled = no() })), Insurer, "", "ordinary"},

		// Agreements and the payer's word.
		{"agreed, and insurance refused", base("other", func(f *Facts) {
			f.Stays, f.PayerKind = nil, "commercial"
			f.Payer.Status, f.Agreement = "denied", &Agreement{"H1", "A. Admin", day}
		}), Facility, "H1", "agreement"},
		{"agreed, and insurance has not answered", base("other", func(f *Facts) { f.Stays = nil; f.Agreement = &Agreement{"H1", "A. Admin", day} }), Insurer, "", "agreement_waits"},
		{"agreed only after the trip", base("other", func(f *Facts) {
			f.Stays, f.Payer.Status, f.Agreement = nil, "denied", &Agreement{"H1", "A. Admin", "2026-05-11"}
		}), Person, "", "agreement_unclear"},
		{"the payer says a facility owes", base("other", func(f *Facts) { f.Stays = nil; f.Payer = Payer{Status: "denied", Denial: "bundled"} }), Person, "", "payer_says_bundled"},
		{"nothing special", base("other", func(f *Facts) { f.Stays = nil }), Insurer, "", "ordinary"},
	} {
		before, _ := json.Marshal(c.f)
		v := Decide(c.f)
		if v.Who != c.who || v.FacilityID != c.by || v.Rule != c.rule {
			t.Errorf("%s: %s %q by rule %s, should be %s %q by rule %s", c.name, v.Who, v.FacilityID, v.Rule, c.who, c.by, c.rule)
		}
		if after, _ := json.Marshal(c.f); string(before) != string(after) {
			t.Errorf("%s: deciding changed the facts", c.name)
		}
		if v.BillPerson || v.Say == "" || v.Who == Person && len(v.Questions) == 0 || v.Who == Facility && (len(v.Proof) == 0 || v.Rule != "agreement" && len(v.Laws) == 0) {
			t.Errorf("%s: the answer is not complete: %+v", c.name, v)
		}
	}
}

// Whatever the facts, a facility named in an answer is one the facts name, and a paid claim is always flagged.
func TestEveryCombination(t *testing.T) {
	bools := []*bool{nil, yes(), no()}
	n := 0
	for _, payer := range PayerKinds {
		for _, purpose := range append([]string{""}, Purposes...) {
			for _, kind := range StayKinds {
				for _, from := range []string{"2026-05-01", day} {
					for _, to := range []string{"", day, "2026-05-20"} {
						for _, b := range bools {
							for _, leg := range []bool{false, true} {
								for _, denial := range []string{"", "no_authorization", "bundled", "other"} {
									f := &Facts{ServiceDate: day, PayerKind: payer, Purpose: purpose, ReturnLeg: leg, BackByMidnight: b, MedicallyNecessary: b, SeverelyDisabled: b,
										From: Place{"nursing_home", "X"}, To: Place{"hospital", "Y"}, Stays: []Stay{{kind, "X", from, to, b}}, RequestedBy: "X", Payer: Payer{Denial: denial, PaidCents: 5}}
									v := Decide(f)
									n++
									switch {
									case !slices.Contains([]string{Facility, Insurer, Person}, v.Who) || v.BillPerson:
										t.Fatalf("%+v gave %+v", f, v)
									case v.Who == Facility && (v.FacilityID != "X" || !v.PayBack), v.Who != Facility && v.FacilityID != "":
										t.Fatalf("%+v gave %+v", f, v)
									case v.Who == Facility && payer == "commercial":
										t.Fatalf("a commercial plan's trip was charged to a facility: %+v", f)
									}
								}
							}
						}
					}
				}
			}
		}
	}
	if n < 40000 {
		t.Fatalf("only %d were tried", n)
	}
}

func TestLastDayForInsurance(t *testing.T) {
	for payer, want := range map[string]string{"medicare": "2027-05-10", "medicaid": "2026-08-13", "commercial": ""} {
		if got := BillInsurerBy(&Facts{ServiceDate: day, PayerKind: payer}); got != want {
			t.Errorf("%s: %s", payer, got)
		}
	}
	for day, want := range map[string]string{"2028-02-28": "2029-02-28", "2028-02-29": "2029-02-28", "2028-03-01": "2029-03-01", "2027-02-28": "2028-02-28"} {
		if got := BillInsurerBy(&Facts{ServiceDate: day, PayerKind: "medicare"}); got != want {
			t.Errorf("a trip on %s: %s, should be %s", day, got, want)
		}
	}
}
