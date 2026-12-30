package payments_test

import (
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

// Each case must stop the bill, and say why under the right rule. final means
// the patient does not owe it; otherwise a person looks first.
func TestThePatientDoesNotOweIt(t *testing.T) {
	protect := func(list ...payments.Protection) func(*payments.Input, *payments.Claim, *payments.Patient) {
		return func(_ *payments.Input, _ *payments.Claim, p *payments.Patient) { p.Protections = list }
	}
	cases := []struct {
		name, rule string
		final      bool
		change     func(*payments.Input, *payments.Claim, *payments.Patient)
	}{
		{"bankruptcy case closed after the trip", "bankruptcy", false, protect(payments.Protection{Kind: "bankruptcy", From: "2026-11-15", To: "2026-12-20"})},
		{"hardship approved, then the window ended", "hardship", false, protect(payments.Protection{Kind: "hardship", From: "2026-11-01", To: "2026-12-01"})},
		{"accident claim open", "accident_claim", false, protect(payments.Protection{Kind: "accident_claim", From: "2026-10-20"})},
		{"in custody that day", "in_custody", false, protect(payments.Protection{Kind: "in_custody", From: "2026-10-19", To: "2026-10-21"})},
		{"ambulance membership", "membership", true, protect(payments.Protection{Kind: "membership", From: "2026-01-01", To: "2026-12-31"})},
		{"QMB, and Medicare is not on the claim", "medicare_not_billed", false, protect(payments.Protection{Kind: "qmb", From: "2026-01-01"})},
		{"first bill sent in the 12th month", "billed_too_late", true, func(in *payments.Input, c *payments.Claim, p *payments.Patient) {
			moveTrip(in, c, "2025-10-20")
			c.Coverages[0].SubmittedOn = "2026-09-02"
		}},
	}
	for _, x := range cases {
		in, c := scene(t, "patient-share")
		x.change(in, claimOf(in, c[0]), patientOf(in, c[0]))
		o := run(t, in)
		if n := billed(o, c[0]); n != 0 {
			t.Errorf("%s: billed the patient %d", x.name, n)
		}
		found := false
		for _, n := range o.NotBilled {
			found = found || n.ClaimID == c[0] && n.Rule == x.rule && n.Final == x.final && n.AmountCents > 0
		}
		if !found {
			t.Errorf("%s: want rule %q, final %v; got %+v", x.name, x.rule, x.final, o.NotBilled)
		}
	}
}

// The same facts just outside each rule must still bill, or the rules would
// quietly stop money the patient does owe.
func TestThePatientStillOwesIt(t *testing.T) {
	cases := map[string]func(*payments.Input, *payments.Claim, *payments.Patient){
		"bankruptcy case closed before the trip": func(_ *payments.Input, _ *payments.Claim, p *payments.Patient) {
			p.Protections = []payments.Protection{{Kind: "bankruptcy", From: "2024-01-05", To: "2024-06-01"}}
		},
		"custody ended before the trip": func(_ *payments.Input, _ *payments.Claim, p *payments.Patient) {
			p.Protections = []payments.Protection{{Kind: "in_custody", From: "2026-01-05", To: "2026-02-01"}}
		},
		"first bill sent on the last day allowed": func(in *payments.Input, c *payments.Claim, _ *payments.Patient) {
			moveTrip(in, c, "2025-10-20")
			c.Coverages[0].SubmittedOn = "2026-09-01"
		},
		"late, but the trip was not in Texas": func(in *payments.Input, c *payments.Claim, _ *payments.Patient) {
			moveTrip(in, c, "2025-10-20")
			c.Coverages[0].SubmittedOn, c.PickupZip = "2026-09-02", "70112"
		},
	}
	for name, change := range cases {
		in, c := scene(t, "patient-share")
		change(in, claimOf(in, c[0]), patientOf(in, c[0]))
		if n := billed(run(t, in), c[0]); n == 0 {
			t.Errorf("%s: the patient owes this and was not billed", name)
		}
	}
}

// A commercial plan pays first, Medicare second. The Medicare share of a QMB
// patient is off limits wherever Medicare stands in line.
func TestQMBWhenMedicarePaysSecond(t *testing.T) {
	for _, qmb := range []bool{true, false} {
		in, c := scene(t, "first-of-two", "second-of-two")
		cl, p := claimOf(in, c[0]), patientOf(in, c[0])
		in.PaymentFiles = in.PaymentFiles[:2]
		// Turn the supplement's answer into one that leaves a share with the patient.
		for i := range in.Payers {
			if in.Payers[i].PayerID == cl.Coverages[0].PayerID {
				in.Payers[i].Kind = "commercial"
			} else if in.Payers[i].PayerID == cl.Coverages[1].PayerID {
				in.Payers[i].Kind = "medicare"
			}
		}
		if qmb {
			p.Protections = []payments.Protection{{Kind: "qmb", From: "2026-01-01"}}
		}
		in.PaymentFiles[1].Content = shareLeft(t, in.PaymentFiles[1].Content)
		in.Deposits = nil
		o := run(t, in)
		final := false
		for _, n := range o.NotBilled {
			final = final || n.ClaimID == c[0] && n.Rule == "qmb" && n.Final
		}
		if final != qmb {
			t.Errorf("qmb %v: rule found %v; %+v", qmb, final, o.NotBilled)
		}
	}
}

func TestSelfPayBilledTooLate(t *testing.T) {
	in, c := scene(t, "patient-share")
	in.PaymentFiles = nil
	cl, p := claimOf(in, c[0]), patientOf(in, c[0])
	cl.Coverages = nil
	moveTrip(in, cl, "2026-01-15")
	for i := range in.Trips {
		if in.Trips[i].TripID == cl.Lines[0].TripID {
			in.Trips[i].Documents = []payments.Document{{DocumentID: "NONE1", Kind: "eligibility", Date: "2026-11-01", NoCoverageFound: true}}
		}
	}
	p.CoverageCheckedOn = "2026-11-01"
	in.AsOf = "2026-12-01"
	o := run(t, in)
	if billed(o, c[0]) == 0 {
		t.Fatalf("on the last day the bill can still go: %+v", o.NotBilled)
	}
	// Once that first bill has gone out, later runs may keep billing.
	in.State, in.AsOf = o.State, "2026-12-30"
	if billed(run(t, in), c[0]) == 0 {
		t.Error("the first bill was on time, so the balance is still owed")
	}
	in.State = nil
	if o = run(t, in); billed(o, c[0]) != 0 {
		t.Error("nothing went out by December 1, so the patient cannot be charged")
	}
	if a := approval(o, c[0], "write_off"); a == nil || a.Status != "waiting" {
		t.Error("a person should be asked to write it off")
	}
}

// moveTrip changes a claim's service date everywhere: trips and payment files.
func moveTrip(in *payments.Input, c *payments.Claim, day string) {
	flat := func(s string) string { return strings.ReplaceAll(s, "-", "") }
	for i := range in.Trips {
		for _, l := range c.Lines {
			if t := &in.Trips[i]; t.TripID == l.TripID && t.ServiceDate != day {
				for k := range in.PaymentFiles {
					for _, q := range []string{"DTM*472*", "DTM*232*"} {
						in.PaymentFiles[k].Content = strings.ReplaceAll(in.PaymentFiles[k].Content, q+flat(t.ServiceDate), q+flat(day))
					}
				}
				t.ServiceDate = day
			}
		}
	}
}

// shareLeft makes the second payer pay nothing on the first line and leave that
// amount with the patient.
func shareLeft(t *testing.T, s string) string {
	for _, r := range [][2]string{
		{"BPR*I*143.15*", "BPR*I*33.4*"}, {"*2*2043.8*143.15*", "*2*2043.8*33.4*"}, {"*1650*109.75*", "*1650*0*"}, {"CAS*OA*23*1540.25", "CAS*OA*23*1540.25~CAS*PR*2*109.75"}, {"SE*21*", "SE*22*"},
	} {
		if strings.Count(s, r[0]) != 1 {
			t.Fatalf("the sample changed: %q", r[0])
		}
		s = strings.Replace(s, r[0], r[1], 1)
	}
	return s
}
