package engine

import (
	"fmt"
	"slices"
	"strings"

	"loadedmile/demo/payments/x12"
)

// findClaim matches a payment's claim number to one of ours. A claim number is
// believed only while the patient, member ID, date and charge do not argue
// with it.
func (e *engine) findClaim(rs *remit, rc *x12.Claim) (c *claim, reason, why string, options []string) {
	if c = e.byID[strings.TrimSpace(rc.ClaimNo)]; c == nil {
		if l := e.byLoose[loose(rc.ClaimNo)]; len(l) == 1 && loose(rc.ClaimNo) != "" {
			c = l[0]
		}
	}
	if c != nil {
		yes, no := e.agree(c, rc)
		if len(no) == 0 || len(yes) >= len(no) && !(slices.Contains(no, "patient name") && slices.Contains(no, "member ID")) {
			return c, "", "", nil
		}
		return nil, "claim_does_not_agree", fmt.Sprintf("the claim number is ours, but the %s on the payment do not match the claim", strings.Join(no, " and ")), []string{c.ClaimID}
	}
	// The payer sent a claim number we do not know. Look for the patient instead.
	var found []*claim
	for _, o := range e.claims {
		if rs.agency != nil && o.AgencyID != rs.agency.AgencyID || rs.payer != nil && o.coverage(rs.payer.PayerID) == nil {
			continue
		}
		yes, no := e.agree(o, rc)
		has := func(s string) bool { return slices.Contains(yes, s) }
		if len(no) == 0 && has("service date") && has("charge") && (has("member ID") || has("patient name")) {
			found = append(found, o)
		}
	}
	if len(found) > 1 {
		// Both legs of a round trip can share everything but the direction.
		exact := slices.DeleteFunc(slices.Clone(found), func(o *claim) bool { return !sameMods(o, rc) })
		if len(exact) == 1 {
			found = exact
		}
	}
	switch len(found) {
	case 1:
		found[0].note("Payment for claim number %q was matched by patient, date and charge", rc.ClaimNo)
		return found[0], "", "", nil
	case 0:
		return nil, "claim_not_found", fmt.Sprintf("no claim fits claim number %q, %s %s, %s", rc.ClaimNo, rc.First, rc.Last, rc.Charge), nil
	}
	for _, o := range found {
		options = append(options, o.ClaimID)
	}
	return nil, "more_than_one_claim_fits", "several claims fit this payment equally well", options
}

func sameMods(c *claim, rc *x12.Claim) bool {
	for _, l := range rc.Lines {
		if p := place(l.Mods); p == "" || !slices.ContainsFunc(c.lines, func(o *line) bool { return place(o.Modifiers) == p }) {
			return false
		}
	}
	return len(rc.Lines) > 0
}

// agree compares what the payer sent with the claim. Things the payer left out
// count neither way.
func (e *engine) agree(c *claim, rc *x12.Claim) (yes, no []string) {
	mark := func(what string, ok bool) {
		if ok {
			yes = append(yes, what)
		} else {
			no = append(no, what)
		}
	}
	if rc.Last != "" {
		mark("patient name", loose(rc.Last) == loose(c.Patient.LastName) && (rc.First == "" || strings.HasPrefix(loose(c.Patient.FirstName), loose(rc.First)[:min(3, len(loose(rc.First)))])))
	}
	if rc.MemberID != "" {
		mark("member ID", slices.ContainsFunc(c.Coverages, func(v Coverage) bool {
			return loose(v.MemberID) == loose(rc.MemberID) || rc.CorrectedMember != "" && loose(v.MemberID) == loose(rc.CorrectedMember)
		}))
	}
	date := rc.Date
	for _, l := range rc.Lines {
		if date == "" {
			date = l.Date
		}
	}
	if date != "" {
		mark("service date", slices.Contains(c.days(), date))
	}
	abs := max(rc.Charge, -rc.Charge)
	sum := c.charge()
	ok := abs == sum
	for _, s := range c.siblings {
		sum += s.charge()
		ok = ok || abs == sum
	}
	mark("charge", ok)
	return yes, no
}

// target is where one payment line belongs. It holds more than one claim line
// when the payer rolled a round trip into one.
type target struct {
	lines []*line
	split string
}

// findLines matches one paid line to claim lines.
func findLines(c *claim, l *x12.Line, used map[*line]bool) (target, string) {
	code, mods := l.Code, l.Mods
	if l.OrigCode != "" {
		code, mods = l.OrigCode, l.OrigMods
	}
	charge := max(l.Charge, -l.Charge)
	var own, all []*line
	for _, o := range c.lines {
		if !used[o] {
			own = append(own, o)
		}
	}
	all = slices.Clone(own)
	for _, s := range c.siblings {
		for _, o := range s.lines {
			if !used[o] {
				all = append(all, o)
			}
		}
	}
	with := func(from []*line, yes func(*line) bool) (out []*line) {
		for _, o := range from {
			if o.Code == code && yes(o) {
				out = append(out, o)
			}
		}
		return out
	}
	if l.LineID != "" {
		if m := with(own, func(o *line) bool { return o.LineID == l.LineID && o.Charge == charge }); len(m) == 1 {
			return target{lines: m}, ""
		}
	}
	exact := func(o *line) bool {
		return o.Charge == charge && place(mods) != "" && place(o.Modifiers) == place(mods)
	}
	for _, from := range [][]*line{own, all} {
		if m := with(from, exact); len(m) > 0 {
			return target{lines: m[:1]}, ""
		}
	}
	if m := with(own, func(o *line) bool { return o.Charge == charge }); len(m) > 0 {
		// When the payer sends no direction, the two legs of a round trip are worth
		// the same, so taking them in trip order keeps every total right.
		return target{lines: m[:1]}, ""
	}
	for _, from := range [][]*line{own, all} {
		m := with(from, func(*line) bool { return true })
		var sum Cents
		for _, o := range m {
			sum += o.Charge
		}
		if len(m) > 1 && sum == charge {
			return target{m, "the payer combined the trips into one line; it was divided by what each trip charged"}, ""
		}
	}
	if len(with(all, func(*line) bool { return true })) > 0 {
		return target{}, fmt.Sprintf("%s is on the claim, but not for %s", code, charge)
	}
	if code == "" {
		return target{}, "the payment line has no procedure code"
	}
	return target{}, code + " is not on the claim"
}
