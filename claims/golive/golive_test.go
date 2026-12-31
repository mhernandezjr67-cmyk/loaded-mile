package golive

import (
	"encoding/json"
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/oa"
	"loadedmile/claims/paper"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

func has(l []Need, stops, part string) bool {
	for _, n := range l {
		if n.Stops == stops && strings.Contains(n.What, part) {
			return true
		}
	}
	return false
}

// real is an agency with nothing missing. The number is CMS's own example of an NPI.
func real() *engine.Batch {
	b := sample.Batch()
	b.TestData = false
	b.Agencies[0].NPI = "1234567893"
	return b
}

func TestAnAgencyThatIsReady(t *testing.T) {
	b := real()
	before, _ := json.Marshal(b)
	for _, n := range Records(b) {
		if n.Stops != WorthHaving {
			t.Errorf("%+v", n)
		}
	}
	if after, _ := json.Marshal(b); string(after) != string(before) {
		t.Error("the batch was changed")
	}
	if l := Records(sample.Batch()); !has(l, Everything, "marked as test data") || !has(l, Everything, "made-up test number") {
		t.Errorf("%+v", l)
	}
	if l := Records(&engine.Batch{AsOf: "2026-12-30"}); !has(l, Everything, "has no agency") {
		t.Errorf("%+v", l)
	}
}

func TestWhatAnAgencyLacks(t *testing.T) {
	for want, change := range map[string]func(*engine.Agency){
		"tax ID":                func(a *engine.Agency) { a.TaxID = "" },
		"all nine digits":       func(a *engine.Agency) { a.Address.Zip = "77089" },
		"PO box":                func(a *engine.Agency) { a.Address.Street = "PO Box 9" },
		"fails its check digit": func(a *engine.Agency) { a.NPI = "1234567890" },
		"owns the ambulance":    func(a *engine.Agency) { a.InstitutionBased = nil },
		"no price for A0427":    func(a *engine.Agency) { delete(a.PricesCents, "A0427") },
		"als_procedures":        func(a *engine.Agency) { a.ALSProcedures = nil },
		"bls_procedures":        func(a *engine.Agency) { a.BLSProcedures = nil },
	} {
		b := real()
		change(&b.Agencies[0])
		if l := Records(b); !has(l, Everything, want) {
			t.Errorf("%s: %+v", want, l)
		}
	}
}

func TestWhatPayersLack(t *testing.T) {
	b := real()
	b.Trips = b.Trips[:2]
	b.Trips[0].Payers = []engine.Payer{{Kind: engine.Commercial, Name: "Pretend Health", OfficeAllyID: "T0003"}}
	b.Trips[1].Payers = []engine.Payer{{Kind: engine.MedicareAdvantage, Name: "Mesquite Advantage"}, {Kind: engine.TexasMedicaid, Name: "Texas Medicaid", OfficeAllyID: "T0002"}}
	l := Records(b)
	Sort(l)
	for _, c := range [][2]string{{Emergencies, "The filing limit for Pretend Health"}, {Emergencies, "claim filing code"}, {Planned, "Whether Pretend Health wants a physician certification"}, {Planned, "Whether Pretend Health needs authorization"},
		{Shared, "Pretend Health"}, {NoRide, "Whether Pretend Health pays for that"}, {Emergencies, "Office Ally payer ID for Mesquite Advantage is missing"}, {WorthHaving, "taxonomy"}} {
		if !has(l, c[0], c[1]) {
			t.Errorf("no %q under %s", c[1], c[0])
		}
	}
	if len(l) == 0 || l[len(l)-1].Stops != WorthHaving {
		t.Error("the list is not in order")
	}
	for _, n := range l {
		if n.PayerName == "Texas Medicaid" {
			t.Errorf("the state's terms are public: %+v", n)
		}
	}
	// With the terms written down nothing is asked.
	yes, no, days := true, false, 200
	b.Trips[0].Payers[0].FilingCode = "CI"
	b.Trips[0].Payers[0].Contract = &engine.Contract{Source: "page 4", FilingLimitDays: &days, AuthForNonEmergency: &no, PCSForNonEmergency: &no, PaysNoTransport: &yes, LettersNoTransport: engine.NoLetters, SharedRide: engine.SharedGM}
	for _, n := range Records(b) {
		if n.PayerName == "Pretend Health" {
			t.Errorf("%+v", n)
		}
	}
}

func TestEveryKindOfPayerCanBeTried(t *testing.T) {
	b := real()
	for _, k := range []string{engine.Medicare, engine.MedicareAdvantage, engine.MedicareSupp, engine.TexasMedicaid, engine.OtherMedicaid, engine.Commercial, engine.AutoNoFault, engine.Liability, engine.WorkersComp, engine.VA, engine.Tricare, "mystery"} {
		b.Trips = b.Trips[:1]
		b.Trips[0].Payers = []engine.Payer{{Kind: k, Name: "Payer " + k, OfficeAllyID: "T0009"}}
		for _, n := range Records(b) {
			if n.What == "" || n.Stops == "" {
				t.Errorf("%s: %+v", k, n)
			}
		}
	}
}

func TestSettings(t *testing.T) {
	good := x12.Sender{ID: "PRETENDBILL", Name: "Pretend Billing", ContactName: "Pat Example", ContactPhone: "555-555-0100"}
	t.Setenv("GOLIVE_PASSWORD", "made-up")
	live := oa.Config{Host: oa.OfficeAllyHost, Port: 22, Username: "x", PasswordEnv: "GOLIVE_PASSWORD", HostKey: "ssh-ed25519 AAAA", Inbound: "inbound", Outbound: "outbound", AllowLive: true}
	if l := Connection(good, live, "state.json", 0); len(l) != 1 || l[0].Stops != AllAtOnce {
		t.Errorf("%+v", l)
	}
	if l := Connection(good, live, "state.json", 5); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	for want, l := range map[string][]Need{
		"submitter ID": Connection(x12.Sender{}, live, "s", 5), "ten digits": Connection(x12.Sender{ID: "AB", Name: "x", ContactName: "y"}, live, "s", 5), "state_file": Connection(good, live, " ", 5),
		"test is on": Connection(good, func(c oa.Config) oa.Config { c.Test = true; return c }(live), "s", 5), "the host is 127.0.0.1": Connection(good, func(c oa.Config) oa.Config { c.Host = "127.0.0.1"; return c }(live), "s", 5),
		"is empty here": Connection(good, func(c oa.Config) oa.Config { c.PasswordEnv = "GOLIVE_NOT_SET"; return c }(live), "s", 5), "allow_live": Connection(good, func(c oa.Config) oa.Config { c.AllowLive = false; return c }(live), "s", 5),
		"cannot be read": Connection(good, func(c oa.Config) oa.Config { c.PasswordEnv, c.KeyFile = "", "/no/such/key"; return c }(live), "s", 5),
	} {
		if !has(l, Everything, want) {
			t.Errorf("%s: %+v", want, l)
		}
	}
	b := real()
	if l := Paper(b, &paper.Office{}); !has(l, OnPaper, "no mailing address for paper claims to Medicare") || !has(l, OnPaper, "sign box 31") || !has(l, OnPaper, "no phone number") {
		t.Errorf("%+v", l)
	}
}
