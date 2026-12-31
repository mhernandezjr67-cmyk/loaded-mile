// Package sample makes a made-up city ambulance service and its year. Mistakes are planted,
// and the answer key says what they were, so tests can check that each one is caught.
package sample

import (
	"fmt"
	"math/rand/v2"

	s "loadedmile/supplement"
)

// Key is what the program should find. It never sees this.
type Key struct {
	Planted map[string]string // item ID: the check that should name it
	Charity int64             // charity charges that truly count
	Paid    int64             // payments for them
	Billed  int64             // every charge of the year's trips, and older trips written off this year
	Free    int               // trips that truly count
}

func ptr(v int64) *int64 { return &v }

// Make builds a year of about `trips` trips for fiscal year 2026.
func Make(seed uint64, trips int) (*s.Book, *Key) {
	r := rand.New(rand.NewPCG(seed, 31))
	k := &Key{Planted: map[string]string{}}
	hit := func(p float64) bool { return r.Float64() < p }
	day := func(from string, n int) string { return add(from, r.IntN(n)) }
	b := &s.Book{MadeUp: true, AsOf: "2026-12-30", Agency: s.Agency{AgencyID: "PIN", Name: "City of Pinewater EMS (made up)", Governmental: true, OwnEmployees: true, EligibleFrom: "2019-11-01"},
		Period:   s.Period{From: "2025-10-01", To: "2026-09-30"},
		Policies: []s.Policy{{PolicyID: "CC-2024", From: "2024-01-01", Document: "charity-policy-2024.pdf"}},
		Direct:   &s.Direct{Method: "cad", DirectMinutes: 412300, TotalMinutes: 655000, Definition: "Arrival at the patient to transfer of care, for every unit on a medical call", EnteredBy: "Dana Example", Document: "cad-2026.csv"},
		Indirect: s.Indirect{Method: "actual"}, Rates: s.Rates{FMAPBps: ptr(6000), FMAPSource: "Made-up rate for testing"},
		Preparer: s.Person{Name: "Dana Example", Trained: []int{2025}, Employee: true}, Certifier: s.Person{Name: "Lee Sample", Trained: []int{2025}, Employee: true}, Reported: []string{}, Answers: []s.Answer{}}
	groups := []string{s.MedicaidFFS, s.MedicaidMCO, s.MedicaidMCO, s.Medicare, s.Medicare, s.Medicare, s.Medicare, s.OtherPayer, s.OtherPayer, s.SelfPay, s.SelfPay, s.SelfPay, s.Indigent}
	flaws := []string{"not_written_off", "coverage_not_checked", "insurance_found", "coverage_unclear", "coverage_checked_early", "insurer_paid", "no_policy", "policy_not_in_force", "not_approved", "approved_after_write_off", "no_application", "bad_debt", "more_than_charge", "reported_before", "looks_double", "not_uninsured"}
	nf := 0
	for i := 0; i < trips; i++ {
		t := s.Trip{TripID: fmt.Sprintf("PIN-%05d", i+1), RunNumber: fmt.Sprintf("R%05d", i+1), PatientRef: fmt.Sprintf("P%05d", i+1), ServiceDate: day("2025-10-01", 365), Payer: groups[r.IntN(len(groups))]}
		old := hit(0.03) // a trip from the year before, written off in this one
		if old {
			t.ServiceDate, t.Payer = day("2025-07-01", 90), s.SelfPay
		}
		code, base := "A0429", int64(95000)
		if hit(0.45) {
			code, base = "A0427", 135000
		}
		t.Lines = []s.Line{{Code: code, Description: "Ambulance base rate", ChargeCents: base}, {Code: "A0425", Description: "Ground mileage", ChargeCents: int64(1+r.IntN(30)) * 2200}}
		charge := t.Lines[0].ChargeCents + t.Lines[1].ChargeCents
		if t.Payer != s.SelfPay {
			t.PrimaryPlan = t.Payer
			if hit(0.85) {
				t.Payments = append(t.Payments, s.Payment{PaidOn: add(t.ServiceDate, 30), Cents: charge * int64(25+r.IntN(40)) / 100, From: "insurer"})
			}
		} else {
			if hit(0.9) {
				t.Coverage = &s.Coverage{CheckedOn: add(t.ServiceDate, 1+r.IntN(5)), Result: "none"}
			}
			if old || t.Coverage != nil && hit(0.55) {
				if t.Coverage == nil {
					t.Coverage = &s.Coverage{CheckedOn: add(t.ServiceDate, 2), Result: "none"}
				}
				free := charge
				if hit(0.3) {
					free = charge * int64(40+r.IntN(5)*10) / 100
					if hit(0.5) {
						t.Payments = append(t.Payments, s.Payment{PaidOn: add(t.ServiceDate, 60), Cents: (charge - free) / 2, From: "patient"})
					}
				}
				off := add(t.ServiceDate, 40+r.IntN(40))
				if old {
					off = add("2025-10-01", r.IntN(30))
				}
				t.Charity = &s.Charity{PolicyID: "CC-2024", ApprovedOn: add(off, -5), ApprovedBy: "Dana Example", Cents: free, WrittenOffOn: off, Document: "application-" + t.TripID + ".pdf"}
				counts := off <= b.Period.To
				if counts && !old && hit(0.2) {
					counts = plant(b, &t, k, flaws[nf%len(flaws)], charge)
					nf++
				}
				if counts {
					k.Free++
					k.Charity += t.Charity.Cents
					for _, p := range t.Payments {
						k.Paid += p.Cents
					}
					if old {
						k.Billed += t.Charity.Cents
					}
				}
			} else if t.Coverage != nil && hit(0.3) {
				t.BadDebtCents, t.BadDebtOn = charge, add(t.ServiceDate, 150)
			}
		}
		if !old {
			k.Billed += charge
		}
		b.Trips = append(b.Trips, t)
		if k.Planted[t.TripID] == "looks_double" { // the same ride entered twice
			c := t
			c.TripID += "-B"
			cp := *t.Charity
			c.Charity = &cp
			delete(k.Planted, t.TripID)
			k.Planted[c.TripID] = "looks_double"
			k.Billed += charge
			b.Trips = append(b.Trips, c)
		}
	}
	expenses(b, k)
	return b, k
}

func add(d string, n int) string { return s.AddDays(d, n) }

// plant spoils one charity decision and says whether it still counts.
func plant(b *s.Book, t *s.Trip, k *Key, flaw string, charge int64) bool {
	k.Planted[t.TripID] = flaw
	switch flaw {
	case "not_written_off":
		t.Charity.WrittenOffOn = ""
	case "coverage_not_checked":
		t.Coverage = nil
	case "insurance_found":
		t.Coverage.Result = "active"
	case "coverage_unclear":
		t.Coverage.Result = "unclear"
	case "coverage_checked_early":
		t.Coverage.CheckedOn = add(t.ServiceDate, -20)
	case "insurer_paid":
		t.Payments = append(t.Payments, s.Payment{PaidOn: add(t.ServiceDate, 30), Cents: 21000, From: "insurer"})
	case "no_policy":
		t.Charity.PolicyID = ""
	case "policy_not_in_force":
		if len(b.Policies) == 1 {
			b.Policies = append(b.Policies, s.Policy{PolicyID: "CC-2027", From: "2026-10-01", Document: "charity-policy-2027.pdf"})
		}
		t.Charity.PolicyID = "CC-2027"
	case "not_approved":
		t.Charity.ApprovedBy = "autopilot"
	case "approved_after_write_off":
		t.Charity.ApprovedOn = add(t.Charity.WrittenOffOn, 12)
	case "no_application":
		t.Charity.Document = ""
		return true
	case "bad_debt":
		t.BadDebtCents, t.BadDebtOn = charge, add(t.ServiceDate, 120)
	case "more_than_charge":
		t.Charity.Cents = charge + 10000
	case "reported_before":
		b.Reported = append(b.Reported, t.TripID)
	case "looks_double":
		return true
	case "not_uninsured":
		t.Payer = s.OtherPayer
	}
	return false
}

// expenses adds staff, property and other costs, with the kinds of mistakes auditors found.
func expenses(b *s.Book, k *Key) {
	all := ptr(10000)
	person := func(id, title, center, role string, wages int64, share *int64, from string) s.Staff {
		return s.Staff{StaffID: id, Title: title, CostCenter: center, Role: role, HoursTenths: 20800, AmbulanceShare: share, ShareFrom: from, WagesCents: wages, BenefitsCents: wages / 5, RetireCents: wages / 10, TaxCents: wages * 765 / 10000, Document: "payroll-" + id + ".pdf"}
	}
	for i := 1; i <= 34; i++ {
		role, wages := "paramedic", int64(6200000)
		if i%2 == 0 {
			role, wages = "emt", 4400000
		}
		b.Staff = append(b.Staff, person(fmt.Sprintf("E%03d", i), map[string]string{"paramedic": "Paramedic", "emt": "EMT"}[role], "EMS Operations", role, wages, all, ""))
	}
	flaw := func(id, check string) { k.Planted[id] = check }
	b.Staff = append(b.Staff,
		person("E101", "EMS Director", "EMS Administration", "director", 9800000, all, ""),
		person("E102", "Billing Clerk", "EMS Administration", "billing", 4100000, all, ""),
		person("E103", "Firefighter Paramedic", "Fire Operations", "paramedic", 6600000, ptr(4500), "time_sheets"),
		person("E104", "Firefighter Paramedic", "Fire Operations", "paramedic", 6600000, all, ""),
		person("E105", "Hazmat Technician", "Hazmat", "paramedic", 6400000, all, ""),
		person("E106", "Fire Inspector", "Prevention Bureau", "emt", 6900000, all, ""),
		person("E107", "Training Coordinator", "EMS Administration", "training", 5600000, ptr(5000), ""),
		person("E108", "Paramedic", "EMS Operations", "paramedic", 6200000, nil, ""),
		person("E109", "Grants Analyst", "City Hall", "analyst", 5200000, all, ""))
	flaw("E104", "also_a_firefighter")
	flaw("E105", "not_patient_care")
	flaw("E106", "not_patient_care")
	flaw("E107", "share_without_proof")
	flaw("E108", "share_missing")
	flaw("E109", "role_unknown")
	b.Staff[4].TaxCents = b.Staff[4].WagesCents * 1530 / 10000 // both halves of the tax
	flaw(b.Staff[4].StaffID, "payroll_tax_high")
	b.Staff[6].FederalCents = 2000000
	flaw(b.Staff[6].StaffID, "federal_money")
	b.Staff[8].Document = ""
	flaw(b.Staff[8].StaffID, "no_document")
	asset := func(id, what, kind, used string, cost, salvage int64, life int, from string, share *int64) s.Asset {
		return s.Asset{AssetID: id, What: what, Kind: kind, UsedFor: used, CostCents: cost, SalvageCents: salvage, LifeYears: life, InService: from, AmbulanceShare: share, Document: "purchase-" + id + ".pdf"}
	}
	half := asset("A07", "Station 2", "building", "Ambulance bays and crew quarters", 240000000, 24000000, 30, "2015-10-01", ptr(4000))
	half.ShareFrom = "floor plan"
	b.Assets = append(b.Assets,
		asset("A01", "Ambulance 11", "ambulance", "Patient transport", 28500000, 1500000, 7, "2023-10-01", all),
		asset("A02", "Ambulance 12", "ambulance", "Patient transport", 31000000, 1500000, 7, "2026-04-01", all),
		asset("A03", "Heart monitors", "equipment", "Patient care", 24000000, 0, 5, "2024-10-01", all),
		asset("A04", "Investigation SUV", "automobile", "Arson team", 6200000, 600000, 5, "2024-10-01", all),
		asset("A05", "Citywide radio system", "equipment", "Dispatch", 600000000, 0, 10, "2022-10-01", all),
		asset("A06", "Parking lot and fence at Station 1", "building", "Station grounds", 18000000, 1800000, 30, "2020-10-01", all),
		half,
		asset("A08", "Land under Station 2", "land", "Station", 50000000, 0, 0, "2015-10-01", all),
		asset("A09", "Stair chair", "equipment", "Patient care", 320000, 0, 5, "2025-12-01", all),
		asset("A10", "Extrication tools", "equipment", "Rescue", 4200000, 0, 10, "2023-10-01", all),
		asset("A11", "Station 3", "building", "Ambulance station", 150000000, 0, 20, "2020-10-01", all))
	flaw("A04", "not_patient_care")
	flaw("A05", "shared_radio")
	flaw("A06", "doubtful_asset")
	flaw("A08", "land")
	flaw("A09", "too_small")
	flaw("A10", "not_patient_care")
	flaw("A11", "life_too_short")
	cost := func(id, what, kind, center string, v int64) s.Cost {
		return s.Cost{CostID: id, What: what, Kind: kind, CostCenter: center, Cents: v, AmbulanceShare: all, Document: "ledger-" + id + ".pdf"}
	}
	b.Costs = append(b.Costs,
		cost("X01", "Bandages, oxygen and drugs", "medical_supplies", "EMS Operations", 31000000),
		cost("X02", "Fuel and tires", "non_medical_supplies", "EMS Operations", 18500000),
		cost("X03", "Stair chairs and suction units", "medical_equipment", "EMS Operations", 2400000),
		cost("X04", "Billing service", "support_services", "EMS Administration", 14200000),
		cost("X05", "Fire hose and suppression foam", "non_medical_supplies", "Fire Operations", 5200000),
		cost("X06", "Bad debt expense", "other", "Finance", 41000000))
	flaw("X05", "not_patient_care")
	flaw("X06", "not_a_care_cost")
	b.Reductions = append(b.Reductions, s.Reduction{ReductionID: "G01", What: "State preparedness grant", Cents: 3500000, Document: "grant.pdf"})
}
