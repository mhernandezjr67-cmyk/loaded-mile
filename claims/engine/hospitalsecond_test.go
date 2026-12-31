package engine

import (
	"fmt"
	"strings"
	"testing"
)

// atWork is a hospital's trip for a patient whose job's plan went first and paid.
func atWork(paid, cut, patient int64) Trip {
	x := commercial(emergency())
	x.Payers = append(x.Payers, emergency().Payers...)
	x.Payers[0].GroupPlan = &GroupPlan{CurrentEmployment: T(), EmployerSize: n(500), MultiEmployer: F()}
	x.Payers[0].Contract.ClaimForm = Institutional
	x.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10", Lines: []AdjudicatedLine{{HCPCS: "", PaidCents: paid}, {}}}
	l := &x.Payers[0].Adjudication.Lines[0]
	if cut > 0 {
		l.Adjustments = append(l.Adjustments, Adjustment{"CO", "45", cut})
	}
	if patient > 0 {
		l.Adjustments = append(l.Adjustments, Adjustment{"PR", "1", patient})
	}
	return x
}

// answered puts the codes and the mileage line into the plan's answer.
func answered(t *testing.T, x Trip) Trip {
	t.Helper()
	first := x
	first.Payers = append([]Payer(nil), x.Payers...)
	first.Payers[0].Adjudication = nil
	c := ready(t, check(t, first, ownedByHospital))
	a := x.Payers[0].Adjudication
	for i, l := range c.Lines {
		a.Lines[i].HCPCS = l.HCPCS
		sum := a.Lines[i].PaidCents
		for _, k := range a.Lines[i].Adjustments {
			sum += k.AmountCents
		}
		if sum < l.ChargeCents { // the rest is a contract discount
			a.Lines[i].Adjustments = append(a.Lines[i].Adjustments, Adjustment{"CO", "45", l.ChargeCents - sum})
		}
	}
	return x
}

func hospitalCodes(h *Hospital) string {
	out := []string{}
	for _, v := range h.Values {
		out = append(out, fmt.Sprintf("v%s=%d", v.Code, v.AmountCents))
	}
	for _, o := range h.Occurrences {
		out = append(out, "o"+o.Code+"="+string(o.Date))
	}
	for _, c := range h.Conditions {
		out = append(out, "c"+c)
	}
	return strings.TrimSpace(strings.Join(out, " ") + " " + h.Remarks)
}

func TestHospitalAfterTheJobsPlan(t *testing.T) {
	basis := func(b, start string) func(*Trip) {
		return func(x *Trip) { x.Patient.MedicareBasis, x.Patient.ESRDMedicareStart = b, Date(start) }
	}
	for _, c := range []struct {
		name               string
		paid, cut, patient int64
		change             func(*Trip)
		want               string
	}{
		// The example of First Coast, a Medicare contractor: paid 300, deductible 50, the contract allows 350.
		{"deductible", 30000, 0, 5000, nil, "v12=30000 v44=35000"},
		{"paid in full under the contract", 30000, 0, 0, nil, "v12=30000 c77"},
		{"all to the deductible", 0, 0, 25000, nil, "v12=0 o24=2026-12-10 CD 250.00 to deductible or coinsurance"},
		{"disabled", 30000, 0, 5000, basis("disability", ""), "v43=30000 v44=35000"},
		{"kidney failure", 30000, 0, 5000, basis("esrd", "2026-05-14"), "v13=30000 v44=35000 o33=2026-05-01 c06"},
		{"not covered", 0, 0, 0, func(x *Trip) {
			for i := range x.Payers[0].Adjudication.Lines {
				x.Payers[0].Adjudication.Lines[i].Adjustments = nil
			}
		}, "v12=0 o24=2026-12-10 NB not a covered benefit"},
	} {
		x := atWork(c.paid, c.cut, c.patient)
		if c.change != nil {
			c.change(&x)
		}
		x = answered(t, x)
		if c.name == "not covered" {
			for i := range x.Payers[0].Adjudication.Lines {
				a := x.Payers[0].Adjudication.Lines[i].Adjustments
				a[0].Group, a[0].Reason = "PR", "96"
			}
		}
		r := check(t, x, ownedByHospital)
		got := ready(t, r)
		if s := hospitalCodes(got.Institutional); s != c.want || got.Payer.Kind != Medicare || got.Payer.FilingCode != "MA" || !noted(r, "Medicare comes after") {
			t.Errorf("%s: %s, want %s", c.name, s, c.want)
		}
	}
}

func TestHospitalAfterAnAccidentInsurer(t *testing.T) {
	for kind, want := range map[string]string{AutoNoFault: "v14=30000 v44=35000 o02=2026-12-01", Liability: "v44=35000 v47=30000 o03=2026-12-01", WorkersComp: "v15=30000 v44=35000 o04=2026-12-01 c02"} {
		x := answered(t, atWork(30000, 0, 5000))
		p := &x.Payers[0]
		p.Kind, p.CoversThisInjury, p.ClaimNumber, p.GroupPlan, p.FilingCode = kind, T(), "ACC-1", nil, map[string]string{AutoNoFault: "AM", Liability: "LM", WorkersComp: "WC"}[kind]
		p.Employer = &Employer{"Example Mill", emergency().Patient.Address}
		x.Accident = &Accident{Kind: map[bool]string{true: "work", false: "auto"}[kind == WorkersComp], Date: "2026-12-01", State: "TX"}
		if s := hospitalCodes(ready(t, check(t, x, ownedByHospital)).Institutional); s != want {
			t.Errorf("%s: %s, want %s", kind, s, want)
		}
	}
}

func TestHospitalAnswersThatNeedAPerson(t *testing.T) {
	for want, change := range map[string]func(*Payer){
		"gave the reason CO-197": func(p *Payer) { p.Adjudication.Lines[0].Adjustments[1].Reason = "197" },
		"gave the reason PR-242": func(p *Payer) { p.Adjudication.Lines[0].Adjustments[0].Reason = "242" },
		"adds money back": func(p *Payer) {
			p.Adjudication.Lines[0].PaidCents += 9000
			p.Adjudication.Lines[0].Adjustments[0].AmountCents -= 9000
		},
		"takes money back": func(p *Payer) {
			p.Adjudication.Lines[0].Adjustments[0].AmountCents += 40000
			p.Adjudication.Lines[0].PaidCents -= 40000
		},
		"does not come down to one reason": func(p *Payer) {
			p.Adjudication.Lines[0].Adjustments[0].AmountCents += 30000
			p.Adjudication.Lines[0].PaidCents = 0
			p.Adjudication.Lines[1].Adjustments[0] = Adjustment{"PR", "96", p.Adjudication.Lines[1].Adjustments[0].AmountCents}
		},
	} {
		x := answered(t, atWork(30000, 0, 5000))
		change(&x.Payers[0])
		stops(t, check(t, x, ownedByHospital), "claim_data", want)
	}
}
