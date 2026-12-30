package rules

import (
	"slices"
	"testing"
	"time"
)

func day(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }
func b(v bool) *bool         { return &v }

func base() Facts {
	return Facts{Today: day("2026-12-30"), DateOfService: day("2026-11-10"), DateOfBirth: day("1970-01-01"),
		ServiceState: "TX", Coverage: CovCommercial, ClaimStatus: ClaimPaid,
		ChargeCents: 150000, InsurancePaidCents: 60000, AdjustmentCents: 0,
		DeductibleCents: 10000, CoinsuranceCents: 5000, PatientResponsibilityCents: 90000}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Facts)
		action string
		cents  int64
		law    string
	}{
		{"self pay owes the charge", func(f *Facts) { f.Coverage, f.ClaimStatus, f.InsurancePaidCents = CovNone, ClaimNone, 0 }, Bill, 150000, ""},
		{"payer pending holds", func(f *Facts) { f.ClaimStatus = ClaimPending }, Hold, 0, ""},
		{"coverage without an answer holds", func(f *Facts) { f.ClaimStatus = ClaimNone }, Hold, 0, ""},
		{"medicaid never billed", func(f *Facts) { f.Coverage = CovMedicaid }, DoNotBill, 0, "medicaid_full"},
		{"medicaid denied for our error never billed", func(f *Facts) { f.Coverage, f.ClaimStatus, f.DenialReason = CovMedicaid, ClaimDenied, DenyProvider }, DoNotBill, 0, "medicaid_full"},
		{"medicaid pending holds", func(f *Facts) { f.Coverage, f.ClaimStatus = CovMedicaid, ClaimPending }, Hold, 0, "medicaid_full"},
		{"medicaid not covered with form goes to a person", func(f *Facts) {
			f.Coverage, f.ClaimStatus, f.DenialReason, f.NoticeSigned = CovMedicaid, ClaimDenied, DenyNotCovered, true
		}, Review, 0, "medicaid_full"},
		{"medicaid inactive that day is self pay", func(f *Facts) {
			f.Coverage, f.ClaimStatus, f.DenialReason, f.InsurancePaidCents = CovMedicaid, ClaimDenied, DenyInactive, 0
		}, Bill, 150000, ""},
		{"medicaid behind medicare", func(f *Facts) { f.Coverage, f.AlsoMedicaid = CovMedicare, true }, DoNotBill, 0, "medicaid_full"},
		{"qmb never billed", func(f *Facts) { f.Coverage, f.QMB = CovMedicare, true }, DoNotBill, 0, "qmb"},
		{"qmb in an advantage plan never billed", func(f *Facts) { f.Coverage, f.QMB = CovAdvantage, true }, DoNotBill, 0, "qmb"},
		{"medicare capped to cost share", func(f *Facts) { f.Coverage = CovMedicare }, Bill, 15000, "medicare_assignment"},
		{"advantage capped to cost share", func(f *Facts) { f.Coverage = CovAdvantage }, Bill, 15000, "medicare_advantage"},
		{"medicare not necessary, no notice", func(f *Facts) { f.Coverage, f.ClaimStatus, f.DenialReason = CovMedicare, ClaimDenied, DenyNotNecessary }, DoNotBill, 0, "medicare_notice"},
		{"medicare not necessary, notice", func(f *Facts) {
			f.Coverage, f.ClaimStatus, f.DenialReason, f.NoticeSigned = CovMedicare, ClaimDenied, DenyNotNecessary, true
		}, Review, 0, "medicare_notice"},
		{"medicare provider error", func(f *Facts) { f.Coverage, f.ClaimStatus, f.DenialReason = CovMedicare, ClaimDenied, DenyProvider }, Review, 0, "medicare_assignment"},
		{"medicare not covered", func(f *Facts) {
			f.Coverage, f.ClaimStatus, f.DenialReason, f.InsurancePaidCents = CovMedicare, ClaimDenied, DenyNotCovered, 0
		}, Bill, 150000, ""},
		{"workers comp never billed", func(f *Facts) { f.Coverage = CovWorkers }, DoNotBill, 0, "workers_comp"},
		{"workers comp denied but not final", func(f *Facts) { f.Coverage, f.ClaimStatus = CovWorkers, ClaimDenied }, DoNotBill, 0, "workers_comp"},
		{"workers comp finally denied", func(f *Facts) {
			f.Coverage, f.ClaimStatus, f.CompFinalDenial, f.InsurancePaidCents = CovWorkers, ClaimDenied, true, 0
		}, Bill, 150000, "workers_comp"},
		{"va paid settles it", func(f *Facts) { f.Coverage = CovVA }, DoNotBill, 0, "va_full"},
		{"va denied goes to a person", func(f *Facts) { f.Coverage, f.ClaimStatus = CovVA, ClaimDenied }, Review, 0, "va_full"},
		{"air out of network capped", func(f *Facts) { f.Air, f.InNetwork, f.StateRegulated = true, b(false), b(false) }, Bill, 15000, "nsa_air"},
		{"texas ground capped", func(f *Facts) { f.InNetwork, f.StateRegulated = b(false), b(true) }, Bill, 15000, "tx_ground"},
		{"unknown plan type is capped", func(f *Facts) {}, Bill, 15000, "tx_ground"},
		{"self-funded plan ground not capped", func(f *Facts) { f.InNetwork, f.StateRegulated = b(false), b(false) }, Bill, 90000, ""},
		{"in network capped", func(f *Facts) { f.InNetwork = b(true) }, Bill, 15000, ""},
		{"texas cap end date goes to a person", func(f *Facts) { f.DateOfService, f.Today = day("2027-09-01"), day("2027-10-01") }, Review, 0, "tx_ground"},
		{"day before the end is capped", func(f *Facts) { f.DateOfService, f.Today = day("2027-08-31"), day("2027-10-01") }, Bill, 15000, "tx_ground"},
		{"other state goes to a person", func(f *Facts) { f.ServiceState = "OK" }, Review, 0, ""},
		{"commercial denied for our error", func(f *Facts) { f.ClaimStatus, f.DenialReason = ClaimDenied, DenyProvider }, Review, 0, ""},
		{"too late to bill", func(f *Facts) { f.DateOfService = day("2026-01-15"); f.Today = day("2026-12-02") }, Review, 0, "tx_timely"},
		{"last day to bill", func(f *Facts) { f.DateOfService = day("2026-01-15"); f.Today = day("2026-12-01") }, Bill, 15000, "tx_ground"},
		{"billed in time earlier", func(f *Facts) { f.DateOfService, f.FirstBilledOn = day("2025-10-15"), day("2025-12-01") }, Bill, 15000, "tx_ground"},
		{"child with no guardian", func(f *Facts) { f.DateOfBirth = day("2012-05-01") }, Review, 0, "child"},
		{"child with guardian", func(f *Facts) { f.DateOfBirth, f.HasGuardian = day("2012-05-01"), true }, Bill, 15000, "child"},
		{"never more than what is open", func(f *Facts) { f.InNetwork, f.StateRegulated, f.InsurancePaidCents = b(false), b(false), 145000 }, Bill, 5000, ""},
		{"nothing left", func(f *Facts) { f.PatientResponsibilityCents = 0 }, DoNotBill, 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := base()
			c.change(&f)
			d := Decide(f)
			if d.Action != c.action || d.BillableCents != c.cents {
				t.Fatalf("got %s %d, want %s %d (%v)", d.Action, d.BillableCents, c.action, c.cents, d.Notes)
			}
			if c.law != "" && !slices.Contains(d.Why, c.law) {
				t.Fatalf("missing law %s in %v", c.law, d.Why)
			}
			if d.Action != Bill && d.BillableCents != 0 {
				t.Fatal("only a bill may carry money")
			}
			for _, k := range d.Why {
				if Laws[k].URL == "" {
					t.Fatalf("no source for %s", k)
				}
			}
		})
	}
	g := base()
	g.DateOfBirth, g.HasGuardian = day("2012-05-01"), true
	if Decide(g).BillTo != "guardian" {
		t.Fatal("a child's bill goes to the guardian")
	}
}

func TestHelpSuggestion(t *testing.T) {
	for _, c := range []struct {
		n      int
		income int64
		want   int
	}{{1, 31_920_00, 100}, {1, 32_100_00, 50}, {4, 66_000_00, 100}, {4, 99_000_00, 50}, {4, 100_000_00, 0}, {0, 0, 100}} {
		if got := SuggestDiscount(c.n, c.income); got != c.want {
			t.Errorf("%d people, %d: got %d want %d", c.n, c.income, got, c.want)
		}
	}
}
