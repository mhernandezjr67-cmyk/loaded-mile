package engine

import (
	"fmt"
	"regexp"
	"strings"
)

// Rules for Veterans Affairs and TRICARE.

const vaTrip = "va" // the kind of authorization VA gives for a planned trip

var vaNumber = regexp.MustCompile(`^(\d{10}V\d{6}|\d{9})$`)

// orderVA settles who is billed when VA is one of the payers. VA is not one more
// payer in a row: what VA pays, Medicare does not. ok is false when it held the trip.
func (x *run) orderVA(live []Payer) (left []Payer, first, ok bool) {
	const rule = "payer_order"
	at := -1
	for i, p := range live {
		if p.Kind == VA {
			at = i
		}
	}
	if at < 0 || len(live) == 1 {
		return live, false, true
	}
	if a, _ := x.findAuth(vaTrip); a != nil {
		for i, p := range live {
			if i != at {
				x.fix(rule, "payers", p.Name, "removed", "VA approved this trip under "+a.Number+", so VA alone is billed. Medicare does not pay for what another part of the government pays.", "va-medicare")
			}
		}
		return []Payer{live[at]}, true, true
	}
	if blank(x.t.PayerOrderProof) {
		others := []string{}
		for i, p := range live {
			if i != at {
				others = append(others, p.Name)
			}
		}
		x.hold(rule, "The patient has VA and also "+strings.Join(others, " and ")+", and VA did not approve the trip in advance. If VA already treats the condition as service-connected, VA pays and the others do not. If not, the others come first, and VA pays no copayments they leave. Find out which, put that payer first, and write in payer_order_proof how you know.", "va-emergency", "va-limits", "va-medicare", "U27")
		return nil, false, false
	}
	return live, at == 0, true
}

// findAuth finds an approved authorization of one kind that covers the trip's
// day, or says what is wrong with the one on file.
func (x *run) findAuth(kind string) (*Authorization, string) {
	bad := ""
	for i := range x.t.Authorizations {
		a := &x.t.Authorizations[i]
		if a.Kind != kind {
			continue
		}
		switch {
		case blank(a.Number):
			bad = "The authorization has no number."
		case a.Decision != "approved":
			bad = "Authorization " + a.Number + " is marked " + a.Decision + ", not approved."
		case a.ValidFrom == "" || a.ValidTo == "":
			bad = "Authorization " + a.Number + " has no start or end date."
		case x.t.DateOfService.Before(a.ValidFrom) || x.t.DateOfService.After(a.ValidTo):
			bad = "Authorization " + a.Number + " runs from " + string(a.ValidFrom) + " to " + string(a.ValidTo) + ". The trip is outside that."
		default:
			return a, ""
		}
	}
	return nil, bad
}

func (x *run) authorizationVA(rule string) {
	a, bad := x.findAuth(vaTrip)
	switch {
	case a != nil:
		x.auth = a.Number
		x.pass(rule, "VA approved the trip. Number "+a.Number+" goes on the claim.")
	case x.emerg:
		x.notNeeded(rule, "This was an emergency, so VA can decide afterwards.")
		x.note(rule, "VA pays for an unplanned ambulance trip only when it also covers the emergency care. Someone must tell VA about the emergency within 72 hours.", "va-ambulance", "va-notice")
	default:
		if bad == "" {
			bad = "VA must approve a trip that is not an emergency before it happens, and no approval is on file."
		}
		x.hold(rule, bad+" Ask the VA Beneficiary Travel Office.", "va-travel", "va-ambulance")
	}
}

// deadlineVA gives VA's last day. A trip nobody approved has three limits, and
// which one counts depends on facts about the veteran that the record lacks. The
// day given is the earliest that is still ahead.
func (x *run) deadlineVA() (last Date, limit, src string) {
	day := x.t.DateOfService
	if a, _ := x.findAuth(vaTrip); a != nil {
		x.note("filing_deadline", "The law gives 180 days for care that VA approved. That it covers ambulance trips too was not confirmed, so send it soon.", "va-180-days", "U28")
		return day.Add(180), "180 days after the trip, for care that VA approved", "va-180-days"
	}
	if x.at > 0 {
		prev := x.ordered[x.at-1]
		return prev.Adjudication.Date.Add(90), "90 days after " + prev.Name + "'s answer", "va-90-days"
	}
	if soon := day.Add(30); !x.b.AsOf.After(soon) {
		return soon, "30 days after an emergency trip that VA had not approved", "va-travel"
	}
	x.note("filing_deadline", "VA's 30 days for a trip under its travel rules have passed. A claim for the emergency itself can still be filed.", "va-travel", "va-90-days")
	return day.Add(90), "90 days, counted from the trip because the day the patient left the hospital is not in the record", "va-90-days"
}

// noTricareAtWork takes TRICARE off a trip that workers' compensation covers.
func (x *run) noTricareAtWork(live []Payer) []Payer {
	work := ""
	for _, p := range live {
		if p.Kind == WorkersComp {
			work = p.Name
		}
	}
	left := []Payer{}
	for _, p := range live {
		if p.Kind == Tricare && work != "" {
			x.fix("payer_order", "payers", p.Name, "removed", "TRICARE pays nothing for a work injury that "+work+" covers.", "tricare-last")
			continue
		}
		left = append(left, p)
	}
	return left
}

func (x *run) memberVA(p *Payer, now bool) {
	if now {
		x.note("claim_data", "VA wants the trip report with this claim, and pickup and drop-off addresses that the post office knows.", "va-ambulance")
	}
	if n := MemberKey(p.MemberID); n != "" && !vaNumber.MatchString(n) {
		x.hold("claim_data", "VA wants its own number for the veteran, 10 digits, a V and 6 digits, or the nine-digit Social Security number. This one is neither.", "va-claims")
	}
}

// nearestTricare holds a trip that went past the closest hospital.
func (x *run) nearestTricare(rule string) {
	t := x.t
	switch {
	case yes(t.Destination.MilitaryHospital):
		x.note(rule, "The trip went to a military hospital. TRICARE does not refuse those because a civilian hospital was nearer.", "tricare-policy", "U29")
	case unknown(t.NearestAppropriate):
		x.hold(rule, "The record does not say whether this was the nearest facility able to give the care. TRICARE pays only for the closest one, unless it is a military hospital.", "tricare-ambulance")
	case no(t.NearestAppropriate):
		x.hold(rule, "A nearer facility could have given the care. TRICARE pays only for the closest one, unless it is a military hospital. A person must decide whether to bill it.", "tricare-ambulance")
	}
}

// yearAfter is the same day a year later, which is TRICARE's last day.
func yearAfter(d Date) Date {
	s := string(d)
	if strings.HasSuffix(s, "-02-29") {
		s = s[:8] + "28"
	}
	y := 0
	fmt.Sscanf(s[:4], "%d", &y)
	return Date(fmt.Sprintf("%04d%s", y+1, s[4:]))
}

func (c Care) given() bool {
	return !blank(c.ALSAssessmentBy) || len(c.Procedures) > 0 || len(c.Medications) > 0 || c.SpecialtyCare != nil
}

const treatAndRelease = "Nobody was transported, but the crew gave care. TRICARE pays for that when the care was needed and the patient was stable or refused the ride: one line, A0998, at the rate of a basic non-emergency trip and without miles. It pays only an agency that bills every patient for such calls. This engine does not write that kind of claim, so a person must."
