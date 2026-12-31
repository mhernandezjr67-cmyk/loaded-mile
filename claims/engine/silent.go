package engine

import (
	"fmt"
	"strings"
)

// silentDays is how long Texas Medicaid wants an agency to wait for another
// insurer that does not answer.
const silentDays = 110

// silent gives the day a payer was billed, when it has kept silent long enough.
func (x *run) silent(p *Payer) Date {
	if p.Adjudication != nil || p.BilledOn == "" || p.Kind == Medicare || p.Kind == MedicareAdvantage || Days(p.BilledOn, x.b.AsOf) < silentDays {
		return ""
	}
	return p.BilledOn
}

// deniedByPhone gives a phone denial that says who said it, when and why.
func (x *run) deniedByPhone(p *Payer) *PhoneDenial {
	d := p.PhoneDenial
	if d == nil || p.Adjudication != nil || p.Kind == Medicare || p.Kind == MedicareAdvantage || blank(d.SpokeWith) || blank(d.Reason) || d.On == "" || d.On.After(x.b.AsOf) || d.On.Before(x.t.DateOfService) {
		return nil
	}
	return d
}

// goesOnWithout says whether the next payer can be billed though payer i has sent
// no statement. Texas Medicaid allows it, and Medicare after an accident.
func (x *run) goesOnWithout(i int) bool {
	p := &x.ordered[i]
	if i == 0 && len(x.ordered) > 1 && x.ordered[1].Kind == Medicare {
		return x.late(p) != ""
	}
	if i+1 >= len(x.ordered) || x.ordered[i+1].Kind != TexasMedicaid {
		return false
	}
	return x.silent(p) != "" || x.deniedByPhone(p) != nil
}

// answer is the latest line-by-line answer of a payer before this one, and who gave
// it. A payer that kept silent, or said no by phone, answered no lines, so this claim
// owes its lines nothing.
func (x *run) answer() (*Adjudication, string) {
	for i := x.at - 1; i >= 0; i-- {
		if a := x.ordered[i].Adjudication; a != nil {
			return a, x.ordered[i].Name
		}
	}
	return nil, ""
}

// firstMiles is how many miles the first payer to answer was billed for, when that
// was not Medicare. The charge for the miles stays the same for every payer after it,
// however each one wants them counted. After Medicare, the miles are Medicare's own.
func (x *run) firstMiles() (Quantity, bool) {
	for i := 0; i < x.at && i < len(x.ordered); i++ {
		switch p := &x.ordered[i]; {
		case p.Kind == Medicare:
			return 0, false
		case p.Adjudication != nil && p.Kind == Tricare:
			return MedicareMiles(x.whole), true
		case p.Adjudication != nil:
			return x.whole, true
		}
	}
	return 0, false
}

// answeredOn is the day the next payer's clock starts, and what happened that day.
func (x *run) answeredOn(p *Payer) (Date, string) {
	switch d := x.deniedByPhone(p); {
	case p.Adjudication != nil:
		return p.Adjudication.Date, p.Name + "'s answer"
	case d != nil:
		return d.On, p.Name + "'s denial by phone"
	}
	return x.t.DateOfService.Add(365), p.Name + "'s silence" // only the outer limit is left
}

// afterSilence says what a claim without the first insurer's statement needs.
func (x *run) afterSilence() {
	const rule = "claim_data"
	if !x.texas() {
		return
	}
	for i := range x.ordered[:x.at] {
		p := &x.ordered[i]
		if day := x.silent(p); day != "" && x.deniedByPhone(p) == nil {
			x.paper = fmt.Sprintf("%s was billed on %s and has not answered in %d days. Texas Medicaid then takes the claim, and the electronic file has no place to say so. Attach a statement of the day you billed.", p.Name, day, silentDays)
			x.note(rule, "If "+p.Name+" pays later, Texas Medicaid has to get its money back.", "tx-110-days")
		}
		if d := x.deniedByPhone(p); d != nil {
			x.note(rule, p.Name+" denied the trip by phone on "+string(d.On)+" ("+strings.TrimSpace(d.SpokeWith)+": "+strings.TrimSpace(d.Reason)+"). Texas Medicaid takes that in place of a letter.", "tx-file")
		}
	}
}
