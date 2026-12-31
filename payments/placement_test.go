package payments_test

import (
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

// lost is a payment on which the payer wrote neither our claim number nor the
// right member number, so nothing in the file settles whose it is.
func lost() *payments.Input {
	in := pair(plan, supplement)
	in.Claims[0].Coverages = in.Claims[0].Coverages[:1]
	x := paidFirst
	x.number = "LOST"
	answer(in, x)
	f := &in.PaymentFiles[0].Content
	*f = strings.ReplaceAll(*f, "MI*M1", "MI*GONE")
	return in
}

func TestAPersonPlacesALostPayment(t *testing.T) {
	in := lost()
	o := run(t, in)
	if len(o.Payments[0].Held) != 1 || o.Payments[0].HeldCents != 64000 {
		t.Fatalf("it should be held: %+v", o.Payments[0])
	}
	h := o.Payments[0].Held[0]
	if h.Code != "no_claim" || h.ClaimRef != "LOST" || h.PayerClaimNo != "ONE0000001" || h.PatientName != "SAMPLE, PAT" || h.ServiceDate != "2026-01-10" {
		t.Errorf("a person needs these to find the trip: %+v", h)
	}
	put := payments.Placement{AgencyID: "BAY", PayerID: "ONE", Trace: o.Payments[0].Trace, ClaimRef: h.ClaimRef, PayerClaimNo: h.PayerClaimNo, ClaimID: "C1", Person: "A. Manager", Date: "2026-06-30"}
	in.State, in.Placements = o.State, []payments.Placement{put}
	o = posted(t, in)
	if o.Claims[0].PayerPaidCents != 64000 || len(o.State.Postings) != 2 {
		t.Fatalf("%+v", o.Claims[0])
	}

	// The payer takes it back later under its own number, and nobody has to place that.
	in.State, in.Placements, in.PaymentFiles = o.State, nil, nil
	back := paidFirst
	back.number = "LOST"
	answer(in, undo(back, "2026-04-10"))
	in.PaymentFiles[0].Content = strings.ReplaceAll(in.PaymentFiles[0].Content, "MI*M1", "MI*GONE")
	o = run(t, in)
	if o.Claims[0].PayerPaidCents != 0 {
		t.Errorf("the takeback was not matched: %+v", o.Payments[1])
	}
}

func TestAPlacementMovesNothingAndFixesNoNumbers(t *testing.T) {
	// Money that has posted stays where it is.
	in := pair(plan, supplement)
	answer(in, paidFirst)
	o := posted(t, in)
	other := in.Claims[0]
	other.ClaimID, other.Lines = "C2", append([]payments.ClaimLine{}, other.Lines...)
	in.Claims = append(in.Claims, other)
	in.State = o.State
	in.Placements = []payments.Placement{{AgencyID: "BAY", PayerID: "ONE", Trace: o.Payments[0].Trace, ClaimRef: "C1", PayerClaimNo: "ONE0000001", ClaimID: "C2", Person: "A. Manager", Date: "2026-06-30"}}
	if o = run(t, in); o.Claims[0].PayerPaidCents != 64000 || o.Claims[1].PayerPaidCents != 0 {
		t.Errorf("a placement moved money: %+v", o.Claims)
	}

	// A claim whose lines do not fit the answer keeps it held.
	in = lost()
	in.Claims[0].Lines[0].ChargeCents, in.Claims[0].Lines[0].UnitChargeCents = 90000, 90000
	in.Placements = []payments.Placement{{AgencyID: "BAY", PayerID: "ONE", Trace: "TR000001", ClaimRef: "LOST", PayerClaimNo: "ONE0000001", ClaimID: "C1", Person: "A. Manager", Date: "2026-06-30"}}
	o = run(t, in)
	if o.Claims[0].PayerPaidCents != 8000 || o.Payments[0].HeldCents != 56000 || o.Payments[0].Held[0].Code != "no_line" {
		t.Errorf("only the line that fits may post: %+v", o.Payments[0])
	}
}

func TestPlacementsAreChecked(t *testing.T) {
	good := payments.Placement{AgencyID: "BAY", PayerID: "ONE", Trace: "TR000001", ClaimRef: "LOST", PayerClaimNo: "ONE0000001", ClaimID: "C1", Person: "A. Manager", Date: "2026-06-30"}
	for name, spoil := range map[string]func(*payments.Placement){
		"unknown claim":  func(p *payments.Placement) { p.ClaimID = "C9" },
		"another agency": func(p *payments.Placement) { p.AgencyID = "ELM" },
		"unknown payer":  func(p *payments.Placement) { p.PayerID = "NINE" },
		"a stranger":     func(p *payments.Placement) { p.Person = "Nobody" },
		"no date":        func(p *payments.Placement) { p.Date = "" },
		"no trace":       func(p *payments.Placement) { p.Trace = "" },
		"no number":      func(p *payments.Placement) { p.ClaimRef, p.PayerClaimNo = "", "" },
	} {
		in, p := lost(), good
		spoil(&p)
		in.Placements = []payments.Placement{p}
		if in.Validate() == nil {
			t.Errorf("%s was taken", name)
		}
	}
	in := lost()
	in.Placements = []payments.Placement{good}
	if err := in.Validate(); err != nil {
		t.Error(err)
	}
	wrong := good
	wrong.PayerID = "TWO" // not this payment, so it does nothing
	in.Placements = []payments.Placement{wrong}
	if o := run(t, in); o.Payments[0].HeldCents != 64000 {
		t.Error("a placement for another payer posted this money")
	}
}
