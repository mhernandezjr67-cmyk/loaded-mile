package engine

// Trips that Medicare never covers. A person decides once for the trip: bill
// Medicare for its refusal (modifier GY), so that the next payer can pay, or do
// not bill Medicare at all.

// notABenefit finds the person's word on the trip.
func (x *run) notABenefit() *Answer {
	if a := x.t.answered(BillForDenial, "", x.b.AsOf); a != nil {
		return a
	}
	return x.t.answered(NoMedicareClaim, "", x.b.AsOf)
}

// neverCovered asks what to do with the trip, or does what the person said.
func (x *run) neverCovered(rule, why string) {
	a := x.notABenefit()
	if a == nil {
		x.askTrip(AskNotCovered, rule, why+" Medicare can be billed for its refusal, so that the next payer can look at the trip. Or it is not billed.", "places", "gy")
		return
	}
	x.denial, x.noClaim = a.Question == BillForDenial, a.Question == NoMedicareClaim
	x.pass(rule, why+" "+a.AnsweredBy+" confirmed that on "+string(a.AnsweredOn)+" ("+a.Basis+").")
}

// refusedRoute says whether Medicare was billed for its refusal of a route it never
// covers, seen from the claim to a later payer. That claim had all the miles, because
// the nearer place matters only on a route that Medicare covers.
func (x *run) refusedRoute() bool {
	if x.t.answered(BillForDenial, "", x.b.AsOf) == nil || len(x.route) != 2 {
		return false
	}
	covered, need := x.listed(x.route[:1], x.route[1:])
	return need == "" && !covered
}

// refusal says what follows from the decision.
func (x *run) refusal() {
	const rule = "medical_necessity"
	if x.medicare() && x.code != "" && !x.neverLoaded() && !x.denial && !x.noClaim && blank(x.t.Necessity.Reason) && x.notABenefit() != nil {
		x.neverCovered(rule, "The chart gives no reason why another way of travelling was unsafe.")
	}
	switch {
	case x.noClaim:
		why := "Medicare never covers this trip, and a named person decided not to bill it. There is no claim to send."
		x.r.Holds, x.r.Fixes, x.r.Checks, x.r.Status = []Hold{}, []Fix{}, []Check{}, NotBillable
		x.add(rule, "not_needed", why)
		x.note(rule, why, "gy", "not-a-benefit")
		x.note(rule, "The agency may charge the patient for a trip that is no Medicare benefit, and needs no advance notice (ABN) for that. When Texas Medicaid or another payer is on file, ask for Medicare's refusal first.", "not-a-benefit")
	case x.denial && x.inst != nil:
		x.note(rule, "A hospital asks Medicare for a refusal with condition code 21 and with every charge as not covered. Medicare leaves the charge to the patient (PR 96). That refusal is what the next payer needs to see.", "no-payment-claim")
	case x.denial:
		x.note(rule, "Medicare will refuse this claim and leave the charge to the patient (PR 96). That refusal is what the next payer needs to see. No certification, authorization or advance notice (ABN) is needed for it.", "gy", "not-a-benefit")
	case x.medicare() && x.notABenefit() != nil:
		x.note(rule, x.notABenefit().AnsweredBy+" recorded that Medicare never covers this trip. The record now shows a covered trip, so Medicare is billed as usual.", "places")
	}
}
