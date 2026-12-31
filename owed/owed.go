package owed

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	lawStarts = "2024-01-01" // S.B. 2476
	lawAnew   = "2025-09-01" // S.B. 916
	lawEnds   = "2027-09-01" // the first day without it
)

var (
	// Plans the out-of-network law covers, with their sections.
	sections = map[string]string{
		"texas_hmo": "1271.159", "texas_ppo": "1301.166", "texas_opted_in": "1275.054",
		"texas_state_employees": "1551.231", "texas_retired_teachers": "1575.174", "texas_active_teachers": "1579.112",
	}
	planKinds = []string{"texas_hmo", "texas_ppo", "texas_opted_in", "texas_state_employees", "texas_retired_teachers", "texas_active_teachers", "self_funded", "other_state", "unknown"}
	networks  = []string{"in", "out", "unknown"}
	zip       = regexp.MustCompile(`^\d{5}$`)
	hcpcs     = regexp.MustCompile(`^([A-Z]\d{4}|\d{5})$`)
	units     = regexp.MustCompile(`^\d{1,5}(\.\d{1,3})?$`)
)

func day(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil && t.Year() >= 2000 && t.Year() < 2100
}

func plus(s string, n int) string {
	t, _ := day(s)
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func between(a, b string) int {
	x, _ := day(a)
	y, _ := day(b)
	return int(y.Sub(x).Hours() / 24)
}

// Validate finds what makes a case impossible to judge.
func (c *Case) Validate(asOf string) error {
	var bad []error
	say := func(f string, a ...any) { bad = append(bad, fmt.Errorf(f, a...)) }
	date := func(name, s string, must bool) {
		if s == "" && !must {
			return
		}
		if _, ok := day(s); !ok {
			say("%s must be a date like 2026-12-30", name)
		} else if s > asOf {
			say("%s is in the future", name)
		}
	}
	if _, ok := day(asOf); !ok {
		return errors.New("as_of must be a date like 2026-12-30")
	}
	for name, s := range map[string]string{"agency_id": c.AgencyID, "trip_id": c.TripID, "claim_id": c.ClaimID, "payer_id": c.PayerID, "payer_name": c.PayerName} {
		if strings.TrimSpace(s) == "" {
			say("%s is empty", name)
		}
	}
	if !slices.Contains(planKinds, c.PlanKind) {
		say("plan_kind must be one of %s", strings.Join(planKinds, ", "))
	}
	if !slices.Contains(networks, c.Network) {
		say("network must be in, out or unknown")
	}
	if c.SentAs != "electronic" && c.SentAs != "paper" {
		say("sent_as must be electronic or paper")
	}
	if !zip.MatchString(c.PickupZIP) {
		say("pickup_zip must be five digits")
	}
	if len(c.PickupState) != 2 {
		say("pickup_state must be two letters")
	}
	date("service_date", c.ServiceDate, true)
	date("received_date", c.ReceivedDate, false)
	date("paid_date", c.PaidDate, false)
	date("balance_paid_date", c.BalancePaid, false)
	for _, p := range [][4]string{{"received_date", c.ReceivedDate, "service_date", c.ServiceDate}, {"paid_date", c.PaidDate, "received_date", c.ReceivedDate}, {"balance_paid_date", c.BalancePaid, "paid_date", c.PaidDate}} {
		if p[1] != "" && p[3] != "" && p[1] < p[3] {
			say("%s is before %s", p[0], p[2])
		}
	}
	if c.BalancePaid != "" && c.PaidDate == "" {
		say("balance_paid_date needs paid_date")
	}
	date("refused_date", c.Refused, false)
	if c.Refused != "" && (c.PaidDate == "" || c.Refused > c.PaidDate || c.Refused < c.ServiceDate) {
		say("refused_date must be between service_date and paid_date")
	}
	if len(c.Payments) > 0 && (c.Payments[0].Date != c.PaidDate || c.BalancePaid != "") {
		say("payments must begin on paid_date, and leave balance_paid_date out")
	}
	for i, p := range c.Payments {
		date("payments: date", p.Date, true)
		if p.Cents <= 0 || p.Cents > 100_000_000 || i > 0 && p.Date <= c.Payments[i-1].Date {
			say("payments must be above zero, in the order of their days, one for each day")
			break
		}
	}
	if c.Denied && c.PaidDate != "" {
		say("a claim is denied or paid, not both")
	}
	if len(c.Lines) == 0 || len(c.Lines) > 50 {
		say("a case needs 1 to 50 lines")
	}
	seen := map[string]bool{}
	for _, l := range c.Lines {
		if l.LineID == "" || seen[l.LineID] {
			say("line %q: the line_id is empty or used twice", l.LineID)
		}
		seen[l.LineID] = true
		if !hcpcs.MatchString(l.HCPCS) {
			say("line %s: hcpcs must be a code such as A0427", l.LineID)
		}
		if n, ok := thousandths(l.Units); !ok || n == 0 {
			say("line %s: units must be text such as \"12.4\", above zero", l.LineID)
		}
		for name, v := range map[string]int64{"billed_cents": l.BilledCents, "medicare_cents": l.MedicareCents, "contracted_cents": l.ContractedCents, "allowed_cents": l.AllowedCents, "paid_cents": l.PaidCents, "patient_cents": l.PatientCents} {
			if v < 0 || v > 100_000_000 {
				say("line %s: %s must be between 0 and 100000000", l.LineID, name)
			}
		}
		if l.LocalCents != nil && (*l.LocalCents < 0 || *l.LocalCents > 100_000_000) {
			say("line %s: local_cents must be between 0 and 100000000", l.LineID)
		}
		if l.BilledCents == 0 {
			say("line %s: billed_cents is empty", l.LineID)
		}
		if c.PaidDate != "" && l.PaidCents+l.PatientCents > l.AllowedCents {
			say("line %s: paid_cents and patient_cents come to more than allowed_cents", l.LineID)
		}
		if c.PaidDate == "" && l.AllowedCents+l.PaidCents+l.PatientCents != 0 {
			say("line %s: amounts from the plan need a paid_date", l.LineID)
		}
	}
	slices.SortFunc(bad, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return errors.Join(bad...)
}

func thousandths(s string) (int64, bool) {
	if !units.MatchString(s) {
		return 0, false
	}
	whole, part, _ := strings.Cut(s, ".")
	var n int64
	for _, r := range whole + (part + "000")[:3] {
		n = n*10 + int64(r-'0')
	}
	return n, true
}

// share is a*b/c, rounded half up, without overflow.
func share(a, b, c int64) int64 {
	x := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	x.Add(x.Mul(x, big.NewInt(2)), big.NewInt(c))
	return x.Div(x, big.NewInt(2*c)).Int64()
}

// Judge works out one case as things stand on the day asOf.
func (t *Table) Judge(c Case, asOf string) (*Result, error) {
	if err := c.Validate(asOf); err != nil {
		return nil, err
	}
	r := &Result{AgencyID: c.AgencyID, TripID: c.TripID, ClaimID: c.ClaimID, PayerID: c.PayerID, AsOf: asOf, Lines: []LineOut{}, Why: []string{}, Ask: []Ask{}}
	for _, l := range c.Lines {
		r.AllowedCents += l.AllowedCents
	}
	if !r.applies(&c) {
		return r, nil
	}
	if c.Network == "in" {
		r.contract(&c)
	} else {
		t.law(r, &c)
	}
	r.clock(&c, asOf)
	if len(r.Ask) > 0 {
		r.Result = "person"
		return r, nil
	}
	for _, l := range r.Lines {
		r.LawfulCents += l.LawfulCents
	}
	// The whole claim counts: a plan may put the money on another line.
	r.ShortCents = max(0, r.LawfulCents-r.AllowedCents)
	switch {
	case c.PaidDate == "" && !c.Denied && c.ReceivedDate == "":
		r.Result = "waiting"
		r.Why = append(r.Why, "The day the plan received the claim is not known, so its time to pay cannot be counted.")
	case c.PaidDate == "" && !c.Denied && asOf <= r.PayBy:
		r.Result = "waiting"
		r.Why = append(r.Why, "The plan has until "+r.PayBy+" to pay.")
	case c.Denied:
		// The law sets a price for covered trips. Whether this one is covered is an appeal.
		r.Result = "denied"
		r.ShortCents = 0
		r.Why = append(r.Why, "The plan says the trip is not covered. That is for an appeal; the price only counts once it is covered.")
	case r.ShortCents == 0 && c.Network == "in" && r.DaysLate > 0:
		r.penalty(&c, asOf)
	case r.ShortCents > 0 && c.BalancePaid != "":
		if c.Network == "in" {
			r.penalty(&c, asOf)
		}
		r.Why = append(r.Why, "The rest was paid on "+c.BalancePaid+".")
		r.ShortCents = 0
		for i := range r.Lines {
			r.Lines[i].ShortCents = 0
		}
	case r.ShortCents > 0 && c.Network == "in":
		r.penalty(&c, asOf)
	}
	if r.Result == "" {
		r.Result = "nothing_owed"
		if r.ShortCents > 0 || r.Penalty != nil && r.Penalty.Cents > 0 {
			r.Result = "owed"
			r.NeedsApproval = true
			r.Demand = r.letter(&c)
		}
	}
	if r.AllowedCents > r.LawfulCents && r.Result == "nothing_owed" {
		r.Why = append(r.Why, "The plan allowed more than the price worked out here. Check the facts before counting on the extra.")
	}
	return r, nil
}

func (r *Result) ask(code, say string) { r.Ask = append(r.Ask, Ask{code, say}) }

// applies says whether Texas law reaches this claim at all.
func (r *Result) applies(c *Case) bool {
	out := func(why string) bool {
		r.Result = "law_does_not_apply"
		r.Why = append(r.Why, why)
		return false
	}
	switch c.PlanKind {
	case "self_funded":
		return out("The employer pays the claims itself and has not joined the Texas rules, so federal law governs the plan.")
	case "other_state":
		return out("Another state regulates the plan.")
	case "unknown":
		r.ask("plan_kind", "Who regulates the plan? A Texas insurance card says TDI or DOI. Otherwise ask the plan whether it is fully insured in Texas.")
	}
	if c.Network == "unknown" {
		r.ask("network", "Does the agency have a contract with this plan?")
	}
	if len(r.Ask) > 0 {
		r.Result = "person"
		return false
	}
	if c.Network == "in" {
		return true
	}
	switch {
	case c.PickupState != "TX":
		return out("The patient was picked up outside Texas.")
	case c.ServiceDate < lawStarts:
		return out("The trip is from before January 1, 2024, when the law began.")
	case c.ServiceDate >= lawEnds:
		r.ask("law_expired", "The law runs out on September 1, 2027, unless it is extended. Has it been?")
	}
	if c.Emergency == nil || !*c.Emergency {
		r.ask("emergency", "The rule names every covered service of an ambulance provider, but the first law was limited to emergency services. For a trip that is not a clear emergency, a health care lawyer has to say whether it counts.")
	}
	if len(r.Ask) > 0 {
		r.Result = "person"
		return false
	}
	return true
}

// contract takes the agreed price for each line.
func (r *Result) contract(c *Case) {
	r.Basis = "contract"
	for _, l := range c.Lines {
		if l.ContractedCents == 0 {
			r.ask("contracted_cents", "What does the contract pay for "+l.HCPCS+" (line "+l.LineID+")?")
			continue
		}
		r.line(l, l.ContractedCents, "contract")
	}
}

func (r *Result) line(l Line, price int64, from string) {
	if price > l.BilledCents {
		price, from = l.BilledCents, "charge"
	}
	r.Lines = append(r.Lines, LineOut{l.LineID, l.HCPCS, price, max(0, price-l.AllowedCents), from})
}

// law takes the published rate of the place of pickup, or 325% of Medicare.
func (t *Table) law(r *Result, c *Case) {
	r.Basis = "Texas Insurance Code " + sections[c.PlanKind]
	places := t.at(c.PickupZIP, c.NPI, c.ServiceDate)
	if c.PickupPlace != "" {
		// A person says where it was. That settles a ZIP code with several places.
		places = slices.DeleteFunc(places, func(p found) bool { return p.name != c.PickupPlace })
		if len(places) == 0 {
			r.ask("pickup_place", c.PickupPlace+" has no published rate for ZIP "+c.PickupZIP+" on that day. Is the name spelled as in the state's list?")
			return
		}
	}
	if len(places) == 0 && c.ServiceDate > t.Complete && !settled(c) {
		r.ask("published_rate", "The list of published rates here only runs through "+t.Complete+". Look up ZIP "+c.PickupZIP+" at the Texas Department of Insurance.")
		return
	}
	if len(places) > 0 && c.ServiceDate > t.Complete {
		r.Why = append(r.Why, "The list of published rates here only runs through "+t.Complete+". A newer rate may be higher.")
	}
	var names []string
	for _, p := range places {
		names = append(names, p.name)
	}
	all := strings.Join(names, " and ")
	for _, l := range c.Lines {
		n, _ := thousandths(l.Units)
		switch {
		case l.LocalCents != nil:
			r.line(l, *l.LocalCents, "looked_up")
			continue
		case len(places) == 0 && l.MedicareCents == 0:
			r.ask("medicare_cents", "What does Medicare allow for "+l.HCPCS+" (line "+l.LineID+") on this trip? The rulebook part answers this.")
			continue
		case len(places) == 0:
			r.line(l, share(l.MedicareCents, 325, 100), "325_percent_of_medicare")
			continue
		}
		prices := map[int64]bool{}
		missing, home := false, false
		for _, p := range places {
			cents, ok := p.Cents[l.HCPCS]
			missing = missing || !ok
			if other, two := p.Other[l.HCPCS]; two && (c.Resident == nil || !*c.Resident) {
				home = home || c.Resident == nil
				cents = other
			}
			prices[share(cents, n, 1000)] = true
		}
		switch {
		case missing:
			r.ask("code_not_published", all+" published rates, but not for "+l.HCPCS+" (line "+l.LineID+"). What is the price? Enter it as local_cents.")
		case len(prices) > 1:
			r.ask("two_places", "ZIP "+c.PickupZIP+" belongs to "+all+", with different prices. In which one was the patient picked up? Enter it as pickup_place.")
			return
		case home:
			r.ask("resident", all+" has another price for people who live there. Does the patient?")
			return
		default:
			for price := range prices {
				r.line(l, price, "published_rate: "+names[0])
			}
		}
	}
	// In these months the plan also had to raise the rate each plan year.
	if len(places) > 0 && c.ServiceDate < lawAnew && c.ServiceDate >= "2024-09-01" {
		r.Why = append(r.Why, "If the patient's plan year began on or after September 1, 2024, the plan owed a little more than the published rate. That extra is not counted here.")
	}
}

// settled reports whether a person looked up every price.
func settled(c *Case) bool {
	return !slices.ContainsFunc(c.Lines, func(l Line) bool { return l.LocalCents == nil })
}

// found is a place and its list in force.
type found struct {
	name string
	*Rates
}

// at finds the places a ZIP code belongs to. When several share it and only some
// name this ambulance provider, those are meant.
func (t *Table) at(zip, npi, on string) (list []found) {
	for i := range t.Places {
		p := &t.Places[i]
		if r := p.on(on); r != nil && slices.Contains(r.ZIPs, zip) {
			list = append(list, found{p.Name, r})
		}
	}
	if len(list) > 1 && npi != "" {
		if own := slices.DeleteFunc(slices.Clone(list), func(p found) bool { return !slices.Contains(p.NPIs, npi) }); len(own) > 0 {
			return own
		}
	}
	return list
}

// on is the newest list that applies on a day. An older one stays in force until
// the place gives the state a new one.
func (p *Place) on(day string) (best *Rates) {
	for i := range p.Lists {
		if r := &p.Lists[i]; r.AppliesFrom <= day && (best == nil || r.AppliesFrom > best.AppliesFrom) {
			best = r
		}
	}
	return best
}

// clock counts the days the plan had, and how late it was.
func (r *Result) clock(c *Case, asOf string) {
	if c.ReceivedDate == "" {
		return
	}
	n := 30
	if c.SentAs == "paper" {
		n = 45
	}
	r.PayBy = plus(c.ReceivedDate, n)
	if c.Denied {
		return
	}
	end := asOf
	if c.PaidDate != "" {
		end = c.PaidDate
	}
	if n := len(c.Payments); n > 0 {
		end = c.Payments[n-1].Date
	}
	r.DaysLate = max(0, between(r.PayBy, end))
	if c.Network == "out" && c.Refused != "" && c.Refused <= r.PayBy {
		r.DaysLate = 0
	}
	if r.DaysLate > 0 && c.Network == "out" {
		r.Why = append(r.Why, "The plan was late. The law sets the day, but no penalty for providers outside the network.")
	}
}

// penalty is Insurance Code 843.342 and 1301.137, for plans under contract only.
func (r *Result) penalty(c *Case, asOf string) {
	if c.PlanKind != "texas_hmo" && c.PlanKind != "texas_ppo" {
		r.Why = append(r.Why, "The penalties for late payment are in the laws for Texas HMOs and insurers. This plan is neither, so none is counted.")
		return
	}
	if r.PayBy == "" {
		r.Why = append(r.Why, "Without the day the plan received the claim, no penalty can be counted.")
		return
	}
	var billed, paid int64
	for _, l := range c.Lines {
		billed += l.BilledCents
		paid += l.PaidCents
	}
	p := &Penalty{Parts: []Part{}}
	// A penalty is on the plan's own share. The base is the part of (charge minus
	// contract price) that goes with the late amount.
	add := func(what string, late int64, end string) {
		n := between(r.PayBy, end)
		if n <= 0 || late <= 0 {
			return
		}
		x := Part{What: what, Late: n, Percent: 50, BaseCents: share(max(0, billed-r.LawfulCents), min(late, r.LawfulCents), r.LawfulCents)}
		limit := int64(100_000_00)
		if n > 45 {
			x.Percent, limit = 100, 200_000_00
		}
		x.Cents = min(share(x.BaseCents, int64(x.Percent), 100), limit)
		if n > 90 {
			p.StateInterestCents += share(x.Cents, int64(18*n), 100*365)
		}
		p.Cents += x.Cents
		p.Parts = append(p.Parts, x)
	}
	rest := asOf
	if c.BalancePaid != "" {
		rest = c.BalancePaid
	}
	if c.PaidDate == "" {
		add("not_paid", r.LawfulCents, asOf)
		r.Why = append(r.Why, "We have no answer from the plan. First make sure that no payment file is missing.", "The patient's share is not known yet. The penalty is on the plan's share only, so it will come out lower.")
	} else {
		if left := r.LawfulCents; len(c.Payments) > 0 {
			for _, x := range c.Payments {
				x.Cents = min(x.Cents, left)
				left -= x.Cents
				add("paid_late", x.Cents, x.Date)
			}
		} else {
			add("paid_late", paid, c.PaidDate)
		}
		add("short", r.ShortCents, rest)
		if n := len(p.Parts); n > 0 && p.Parts[n-1].What == "short" {
			r.Why = append(r.Why, "How much of the missing part the patient would owe is not known. The penalty is on the plan's share only, so it can come out lower.")
		}
	}
	if len(p.Parts) == 0 {
		return
	}
	p.StillGrowing = c.PaidDate == "" || r.ShortCents > 0 && c.BalancePaid == ""
	if c.Refused != "" && c.Refused <= r.PayBy {
		r.Why = append(r.Why, fmt.Sprintf("The plan refused the claim on %s, in time, and paid later. That refusal is taken as its answer, so no penalty is asked for. If it was wrong, a health care lawyer has to say whether the penalty runs from the first day. It would be %s.", c.Refused, dollars(p.Cents)))
		r.DaysLate = 0
		return
	}
	if c.PaidDate != "" && c.PaidDate <= r.PayBy && r.ShortCents > 0 && c.BalancePaid == "" {
		p.NoticeBy = plus(c.PaidDate, 270)
		if asOf > p.NoticeBy {
			r.Why = append(r.Why, "The plan paid part of it in time, and more than 270 days have passed since. If it hears of the rest only now and pays within 30 days, it owes no penalty.")
		}
	}
	r.Penalty = p
}

func dollars(c int64) string {
	s := fmt.Sprintf("%d", c/100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, c%100)
}

// letter drafts the demand. A person reads it and decides.
func (r *Result) letter(c *Case) string {
	var b strings.Builder
	fmt.Fprintf(&b, "DRAFT - not to be sent without a person's approval\n\nTo: %s\nClaim: %s   Trip date: %s\n\n", c.PayerName, c.ClaimID, c.ServiceDate)
	if r.ShortCents > 0 {
		if c.PaidDate == "" {
			fmt.Fprintf(&b, "You received this claim on %s and had until %s to act on it. We have no payment and no decision.\n\n", c.ReceivedDate, r.PayBy)
		} else {
			on := c.PaidDate
			if n := len(c.Payments); n > 0 {
				on = c.Payments[n-1].Date
			}
			fmt.Fprintf(&b, "You allowed %s for this claim on %s. The correct amount is %s, so it is %s short.\n\n", dollars(r.AllowedCents), on, dollars(r.LawfulCents), dollars(r.ShortCents))
		}
		for i, l := range r.Lines {
			from := map[string]string{"contract": "our contract", "charge": "our charge, which is the lower amount", "325_percent_of_medicare": "325 percent of the Medicare rate; no published local rate applies", "looked_up": "the local rate"}[l.From]
			if from == "" {
				from = "the rate published by the Texas Department of Insurance for " + strings.TrimPrefix(l.From, "published_rate: ")
			}
			fmt.Fprintf(&b, "  %s: you allowed %s; %s is due (%s)\n", l.HCPCS, dollars(c.Lines[i].AllowedCents), dollars(l.LawfulCents), from)
		}
		b.WriteString("\n")
		if c.Network == "out" {
			fmt.Fprintf(&b, "%s sets this amount for emergency medical services providers outside your network, and pays them directly. The patient owes only the copayment, coinsurance and deductible.\n\n", r.Basis)
		}
		b.WriteString("Please process the claim again, pay your share of the difference, and send a corrected explanation of payment.\n")
	}
	if p := r.Penalty; p != nil && p.Cents > 0 {
		law := map[string]string{"texas_hmo": "843.342", "texas_ppo": "1301.137"}[c.PlanKind]
		if r.ShortCents > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "Payment was due by %s. Under Texas Insurance Code %s a penalty of %s is owed:\n", r.PayBy, law, dollars(p.Cents))
		for _, x := range p.Parts {
			what := map[string]string{"paid_late": "paid", "short": "the missing part,", "not_paid": "not paid,"}[x.What]
			fmt.Fprintf(&b, "  %s %d days late: %d percent of %s, the share of our charge above the contract rate that goes with it\n", what, x.Late, x.Percent, dollars(x.BaseCents))
		}
	}
	return b.String()
}
