package engine

import (
	"fmt"
	"slices"
	"strings"
)

// Medicare after other insurers, on the ambulance's own claim: an insurer that keeps
// silent, two insurers before Medicare, and answers that Medicare refuses unread.

// promptDays is how long Medicare gives an insurer to pay for an accident. After that
// Medicare pays, on the condition that it gets the money back.
const promptDays = 120

// late gives the day an accident's insurer was billed, when it has had its 120 days.
// A claim against somebody's liability insurance has to be withdrawn first, because
// the agency may not hold it open and bill Medicare as well.
func (x *run) late(p *Payer) Date {
	if p.Adjudication != nil || p.BilledOn == "" || p.BilledOn.Before(x.t.DateOfService) || Days(p.BilledOn, x.b.AsOf) < promptDays {
		return ""
	}
	if p.Kind == AutoNoFault || p.Kind == WorkersComp || p.Kind == Liability && x.t.answered(LiabilityWithdrawn, "", x.b.AsOf) != nil {
		return p.BilledOn
	}
	return ""
}

// onCondition is the insurer whose silence lets Medicare pay, seen from the claim to Medicare.
func (x *run) onCondition() *Payer {
	if !x.medicare() || x.at != 1 || x.late(&x.ordered[0]) == "" {
		return nil
	}
	return &x.ordered[0]
}

// Reasons of an earlier insurer that Medicare's Part B system refuses by itself, or
// stops for a person, since July 6, 2026.
var (
	refusedReasons = strings.Fields("5 6 7 8 9 12 18 53 97 107 116 148 171 183 185 193 224 250 251 252 285 286 300 301 304 305 B12 B13 P30 P7")
	stoppedReasons = strings.Fields("26 31 32 166 200 242 256 P1")
)

// beforeMedicare checks what came before a claim to Medicare that is not a hospital's.
func (x *run) beforeMedicare() {
	const rule = "claim_data"
	if !x.medicare() || x.at < 1 {
		if x.kind() == Liability && x.payer.BilledOn != "" && Days(x.payer.BilledOn, x.b.AsOf) >= promptDays && x.at+1 < len(x.ordered) && x.ordered[x.at+1].Kind == Medicare {
			why := fmt.Sprintf("%s has not answered in %d days. Medicare may be billed now, but only if the agency withdraws its claim against %s, and any lien. Answer liability_claim_withdrawn when that is done.", x.payer.Name, promptDays, x.payer.Name)
			if slices.ContainsFunc(x.earlier(), func(h *PriorClaim) bool { return h.ClaimID == x.r.ClaimID && h.Status != "rejected" }) {
				x.askTrip(LiabilityWithdrawn, rule, why+" Medicare's last day for this trip is "+string(MedicareDeadline(x.t.DateOfService))+".", "msp-prompt")
			} else { // its own claim has yet to go
				x.note(rule, why, "msp-prompt")
			}
		}
		return
	}
	if p := x.onCondition(); p != nil {
		if a := x.t.Accident; a == nil || a.Date == "" {
			x.hold(rule, "Medicare pays in "+p.Name+"'s place only when the claim gives the day of the accident. Add accident to the trip.", "msp-prompt")
		}
		if x.extra == "" && x.pcs == "" && x.inst == nil {
			x.extra = "NO ANSWER FROM ACCIDENT INSURER IN 120 DAYS, BILLED " + string(p.BilledOn)
		}
		x.note(rule, fmt.Sprintf("%s was billed on %s and has not answered in %d days. Medicare is asked to pay on the condition that it gets the money back. If %s pays later, Medicare has to be repaid within 60 days.", p.Name, p.BilledOn, promptDays, p.Name), "msp-prompt", "U41")
	}
	if x.inst != nil {
		return
	}
	if x.at > 1 {
		x.paper = x.ordered[0].Name + " and " + x.ordered[1].Name + " come before Medicare. Medicare takes a claim after two insurers only on paper, with both answers attached."
	}
	for i := range x.ordered[:x.at] {
		p := &x.ordered[i]
		if p.Adjudication == nil {
			continue
		}
		for _, l := range p.Adjudication.Lines {
			for _, a := range l.Adjustments {
				r := strings.ToUpper(strings.TrimSpace(a.Reason))
				switch {
				case has(refusedReasons, r):
					x.hold(rule, p.Name+" gave the reason "+a.Group+"-"+r+". Medicare refuses a claim after an insurer's answer with that reason. Settle it with "+p.Name+" first, and enter the new answer.", "msp-reasons")
					return
				case has(stoppedReasons, r):
					x.note(rule, p.Name+" gave the reason "+a.Group+"-"+r+". Medicare stops such a claim for a person to look at, so it takes longer.", "msp-reasons")
				}
			}
		}
	}
	if first := &x.ordered[0]; !first.Address.Whole() {
		x.note(rule, "Medicare wants the address of the insurer that went first ("+first.Name+"). Add payer_address to the trip's coverage.", "msp-chart")
	}
}
