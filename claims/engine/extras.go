package engine

import (
	"fmt"
	"slices"
	"strings"
)

// Extras is what Texas Medicaid pays on lines of its own, beside the ride and the
// miles. Medicare counts all of it in the ride.
type Extras struct {
	SuppliesUsed    *bool  `json:"disposable_supplies_used,omitempty"`
	OxygenGiven     *bool  `json:"oxygen_given,omitempty"`
	AttendantReason string `json:"extra_attendant_reason,omitempty"` // what the extra attendant did, and why the crew could not
	WaitingMinutes  int    `json:"waiting_minutes,omitempty"`
	WaitingReason   string `json:"waiting_reason,omitempty"`
}

var extraCodes = []string{"A0382", "A0398", "A0422", "A0424", "A0420"}

// pastCode is a mile past the nearest facility able to give the care.
const pastCode = "A0888"

// billsPast says whether the miles past the nearer facility go on the claim. The
// agency asks for it with a price. A later payer gets what the first one answered.
func (x *run) billsPast() bool {
	if x.past <= 0 {
		return false
	}
	if x.at > 0 {
		a := x.ordered[0].Adjudication
		return a != nil && slices.ContainsFunc(a.Lines, func(l AdjudicatedLine) bool { return l.HCPCS == pastCode })
	}
	return x.medicare() && !x.denial && x.a.PricesCents[pastCode] > 0
}

// paysExtra says whether the payer pays this code by itself.
func (x *run) paysExtra(code string) bool {
	if x.at > 0 { // this claim carries the lines the payer before it answered
		a := x.ordered[0].Adjudication
		return a != nil && slices.ContainsFunc(a.Lines, func(l AdjudicatedLine) bool { return l.HCPCS == code })
	}
	if c := x.contract(); c != nil && c.SeparateLines != nil {
		return has(c.SeparateLines, code)
	}
	return x.texas() || x.texasPlan()
}

// oxygen says whether the patient got oxygen, from the crew's word or the drugs charted.
func (x *run) oxygen() bool {
	if e := x.t.Extras; e != nil && e.OxygenGiven != nil {
		return *e.OxygenGiven
	}
	return slices.ContainsFunc(x.t.Care.Medications, func(m Medication) bool { return strings.Contains(strings.ToLower(m.Name), "oxygen") })
}

// supplies says why disposable supplies were surely used.
func (x *run) supplies() string {
	if e := x.t.Extras; e != nil && e.SuppliesUsed != nil {
		if *e.SuppliesUsed {
			return "The crew charted disposable supplies."
		}
		return ""
	}
	for _, m := range x.t.Care.Medications {
		if m.Route == "iv_push" || m.Route == "iv_infusion" {
			return m.Name + " went into a vein, which takes disposable supplies."
		}
	}
	if x.oxygen() {
		return "The patient got oxygen, which takes a disposable mask or tube."
	}
	return ""
}

// extraLines adds the lines the chart supports and the payer pays by themselves.
// What is missing never holds the trip. A note says what was left out, and why.
func (x *run) extraLines(base int64) []ClaimLine {
	const rule = "claim_data"
	t := x.t
	if x.neverLoaded() || t.Outcome == NoTransport && !x.tip || x.inst != nil || !slices.ContainsFunc(extraCodes, x.paysExtra) {
		return nil
	}
	src := []string{"tx-extras"}
	if !x.texas() {
		src = append(src, x.planSource())
	}
	lines, left := []ClaimLine{}, func(code, what, why string) {
		x.note(rule, code+" ("+what+") is not billed. "+why, src...)
	}
	add := func(code, what, why string, units int64) bool {
		if !x.paysExtra(code) {
			return false
		}
		price := x.a.PricesCents[code]
		if price <= 0 || price > mostCents {
			left(code, what, x.payer.Name+" pays for it, and the agency has no usable price for it.")
			return false
		}
		if code == "A0420" && price*units > base {
			left(code, what, "The charge would be higher than the charge for the ride, which Texas Medicaid does not allow.")
			return false
		}
		lines = append(lines, ClaimLine{HCPCS: code, Modifiers: x.mods, Units: Quantity(units * 1000), ChargeCents: price * units})
		x.note(rule, code+" ("+what+") is billed. "+why, src...)
		return true
	}

	if why := x.supplies(); why != "" && x.code != "A0434" { // specialty care includes them
		code := "A0398"
		if x.code == "A0428" || x.code == "A0429" {
			code = "A0382"
		}
		add(code, "disposable supplies", why, 1)
	}
	if x.oxygen() {
		add("A0422", "oxygen", "The chart shows it.", 1)
	}
	if x.tip && yes(t.InPlace.ByTelehealth) {
		lines = append(lines, ClaimLine{HCPCS: "Q3014", Modifiers: x.mods, Units: 1000, ChargeCents: min(mostCents, max(0, x.a.PricesCents["Q3014"]))})
	}
	e := t.Extras
	if e == nil || x.tip {
		return lines
	}
	if why := strings.TrimSpace(e.AttendantReason); why != "" && x.paysExtra("A0424") {
		if !x.emerg && x.at == 0 && !slices.ContainsFunc(t.Authorizations, func(a Authorization) bool { return a.Number != "" && a.Number == x.auth && yes(a.ExtraAttendant) }) {
			left("A0424", "extra attendant", "On a planned trip the authorization must cover the extra attendant, and it does not say so.")
		} else {
			add("A0424", "extra attendant", "The record says why the crew could not do it alone: "+strings.TrimSuffix(why, ".")+".", 1)
		}
	}
	if e.WaitingMinutes > 30 && x.paysExtra("A0420") {
		said := fmt.Sprintf("WAIT %d MIN ", e.WaitingMinutes) + strings.Join(strings.Fields(e.WaitingReason), " ")
		if x.extra != "" {
			said = x.extra + ". " + said
		}
		switch {
		case !yes(x.a.BillsEveryoneForWaiting):
			left("A0420", "waiting time", "Texas Medicaid pays it only to an agency that charges every patient for long waits. The agency record does not say that it does.")
		case blank(e.WaitingReason):
			left("A0420", "waiting time", "The record does not say why the ambulance had to wait.")
		case len(said) > x.noteRoom():
			left("A0420", "waiting time", fmt.Sprintf("The time and the reason must fit in the %d characters of the claim note.", x.noteRoom()))
		case add("A0420", "waiting time", fmt.Sprintf("The ambulance waited %d minutes. Texas Medicaid pays half-hours, two at most.", e.WaitingMinutes), int64(min(2, e.WaitingMinutes/30))):
			x.extra = said
		}
	}
	return lines
}
