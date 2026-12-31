package profile

import (
	"slices"
	"strings"
	"testing"
)

const today = "2026-12-31"

func TestSample(t *testing.T) {
	for n := range 300 {
		if l := Sample("NEW", n).Check(today); len(l) > 0 {
			t.Fatalf("%d: %+v", n, l)
		}
	}
}

func TestNPI(t *testing.T) {
	for s, want := range map[string]bool{"1234567893": true, "9000000015": true, "9000000023": true, "1999999919": true, "1234567890": false, "123456789": false, "12345678930": false, "123456789x": false, "": false, "2134567893": false} {
		if GoodNPI(s) != want {
			t.Errorf("%s: %v", s, !want)
		}
	}
}

// Each change makes one mistake, and the check has to name the field and say how bad it is.
func TestCheck(t *testing.T) {
	for _, x := range []struct {
		name, field, level string
		f                  func(*Profile)
	}{
		{"small letters", "agency_id", "stop", func(p *Profile) { p.AgencyID = "new" }},
		{"a space at the end", "name", "stop", func(p *Profile) { p.Name += " " }},
		{"two digits swapped", "npi", "stop", func(p *Profile) { b := []byte(p.NPI); b[8], b[9] = b[9], b[8]; p.NPI = string(b) }},
		{"a real-looking NPI", "npi", "look", func(p *Profile) { p.NPI = "1234567893" }},
		{"tax ID without its line", "tax_id", "stop", func(p *Profile) { p.TaxID = "123456789" }},
		{"a real-looking tax ID", "tax_id", "look", func(p *Profile) { p.TaxID = "74-1234567" }},
		{"a PO box", "address", "stop", func(p *Profile) { p.Address.Street = "P.O. Box 12" }},
		{"a ZIP code of another state", "address", "stop", func(p *Profile) { p.Address.Zip = "10001" }},
		{"El Paso on Dallas time", "time_zone", "look", func(p *Profile) { p.Address.City, p.Address.Zip = "El Paso", "79901" }},
		{"Tyler on Denver time", "time_zone", "look", func(p *Profile) { p.TimeZone = "America/Denver" }},
		{"no such clock", "time_zone", "stop", func(p *Profile) { p.TimeZone = "CST" }},
		{"nobody to talk to", "contact", "stop", func(p *Profile) { p.Contact.Email = "pat at example" }},
		{"two years ago", "first_day", "look", func(p *Profile) { p.FirstDay = "2024-12-01" }},
		{"no ALS list", "als_procedures", "stop", func(p *Profile) { p.ALSProcedures = nil }},
		{"on both lists", "als_procedures", "stop", func(p *Profile) { p.BLSProcedures = append(p.BLSProcedures, p.ALSProcedures[0]) }},
		{"a made-up dispatch reason", "als_calls", "stop", func(p *Profile) { p.ALSCalls = []string{"chest pain"} }},
		{"no price for a mile", "prices_cents", "stop", func(p *Profile) { delete(p.PricesCents, "A0425") }},
		{"dollars typed as cents", "prices_cents", "look", func(p *Profile) { p.PricesCents["A0428"] = 875 }},
		{"cents typed as dollars", "prices_cents", "look", func(p *Profile) { p.PricesCents["A0427"] = 16_500_000 }},
		{"prices swapped", "prices_cents", "look", func(p *Profile) {
			p.PricesCents["A0428"], p.PricesCents["A0429"] = p.PricesCents["A0429"], p.PricesCents["A0428"]
		}},
		{"a price below zero", "prices_cents", "stop", func(p *Profile) { p.PricesCents["A0433"] = -1 }},
		{"an unknown code", "prices_cents", "stop", func(p *Profile) { p.PricesCents["A9999"] = 100 }},
		{"Medicare for 95 days", "payers[0]", "stop", func(p *Profile) { p.Payers[0].FilingDays = 95 }},
		{"Medicaid for a year", "payers[1]", "stop", func(p *Profile) { p.Payers[1].FilingDays = 365 }},
		{"Medicare by contract", "payers[0]", "stop", func(p *Profile) { p.Payers[0].PercentBps = 5000 }},
		{"a contract without terms", "payers[2]", "look", func(p *Profile) { p.Payers[2].PercentBps = 0 }},
		{"a contract with two terms", "payers[2]", "stop", func(p *Profile) { p.Payers[2].MedicareBps = 12000 }},
		{"a contract without a name", "payers[2]", "stop", func(p *Profile) { p.Payers[2].ContractID = "" }},
		{"pays more than we ask", "payers[2]", "look", func(p *Profile) { p.Payers[2].PercentBps, p.Payers[2].RatesCents = 0, map[string]int64{"A0428": 90000} }},
		{"the same payer ID twice", "payers[2]", "stop", func(p *Profile) { p.Payers[2].OfficeAllyID = "T0001" }},
		{"the same payment file ID twice", "payers[2]", "stop", func(p *Profile) { p.Payers[2].RemitIDs = []string{"R0001"} }},
		{"no payer ID", "payers[2]", "look", func(p *Profile) { p.Payers[2].OfficeAllyID = "" }},
		{"no Medicare", "payers", "look", func(p *Profile) { p.Payers = p.Payers[1:] }},
		{"Medicare twice", "payers", "stop", func(p *Profile) {
			m := p.Payers[0]
			m.PayerID, m.OfficeAllyID, m.RemitIDs = "MC2", "T9", []string{"R9"}
			p.Payers = append(p.Payers, m)
		}},
		{"a certificate that ended", "crew[0]", "look", func(p *Profile) { p.Crew[0].CertTo = "2026-12-30" }},
		{"two people, one number", "crew[1]", "stop", func(p *Profile) { p.Crew[1].UserID = p.Crew[0].UserID }},
		{"a place without a kind", "places[0]", "stop", func(p *Profile) { p.Places[0].Kind = "clinic" }},
		{"70 percent for us", "our_fee", "stop", func(p *Profile) { p.Fee.PercentBps = 7000 }},
		{"nothing for us", "our_fee", "look", func(p *Profile) { p.Fee = Fee{} }},
		{"no benefits on the form", "form_assigns_benefits", "look", func(p *Profile) { p.FormAssigns = false }},
	} {
		p := Sample("NEW", 7)
		x.f(p)
		l := p.Check(today)
		if !slices.ContainsFunc(l, func(f Finding) bool { return f.Field == x.field && f.Level == x.level }) {
			t.Errorf("%s: %+v", x.name, l)
		}
		if x.level == "look" && Stops(l) {
			t.Errorf("%s stops: %+v", x.name, l)
		}
		for _, f := range l {
			if strings.Contains(f.Text, "%!") || f.Text == "" {
				t.Errorf("%s: %q", x.name, f.Text)
			}
		}
	}
	if l := (&Profile{}).Check(today); !Stops(l) {
		t.Error("an empty profile is fine")
	}
}
