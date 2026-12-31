package engine

import (
	"fmt"
	"strings"
)

// ruleWords names each rule for people.
var ruleWords = map[string]string{
	"record": "The record", "payer_order": "Who pays first", "patient_identity": "Name and number", "level_of_service": "Level of care", "origin_destination": "From where to where",
	"modifiers": "Modifiers", "mileage": "Miles", "medical_necessity": "Why an ambulance", "pcs": "Physician's certification", "signature": "Signature", "authorization": "Authorization",
	"duplicate": "Billed before", "filing_deadline": "Last day to file", "claim_data": "The claim file",
}

func ruleWord(rule string) string {
	if w := ruleWords[rule]; w != "" {
		return w
	}
	w := strings.ReplaceAll(rule, "_", " ")
	if w == "" {
		return w
	}
	return strings.ToUpper(w[:1]) + w[1:]
}

func fieldWord(field string) string {
	if field == "hcpcs" {
		return "service code"
	}
	return strings.ReplaceAll(field, "_", " ")
}

// Explain says in plain text what became of a trip, and why. day is its date of
// service. It can hold a patient's name, when the name was what had to be put right.
func (r *Result) Explain(day Date) string {
	var b strings.Builder
	line := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	line("Trip %s of %s, %s", r.TripID, r.AgencyID, day)
	switch {
	case r.Status == Ready && r.Claim == nil:
		line("READY, on the claim of trip %s (%s).", r.BilledWith, r.ClaimID)
	case r.Status == Ready:
		line("READY. Claim %s for %s goes to %s. Last day to file: %s.", r.ClaimID, dollars(r.Claim.TotalCents), r.Claim.Payer.Name, r.FilingDeadline)
	case r.PaperOnly:
		line("ON PAPER. Claim %s is ready to print. This payer does not take it as a file.", r.ClaimID)
	case r.Status == Held:
		line("HELD. A person has to settle %s.", map[bool]string{true: "one thing", false: fmt.Sprint(len(r.Holds), " things")}[len(r.Holds) == 1])
	default:
		line("NOT BILLED.")
	}
	sources, seen := []Source{}, map[string]bool{}
	cite := func(list []Source) string {
		out := []string{}
		for _, s := range list {
			if !seen[s.ID] {
				seen[s.ID] = true
				sources = append(sources, s)
			}
			out = append(out, s.ID)
		}
		if len(out) == 0 {
			return ""
		}
		return " [" + strings.Join(out, ", ") + "]"
	}
	if len(r.Holds) > 0 {
		line("\nWhat has to be settled")
		for _, h := range r.Holds {
			line("  - %s: %s%s", ruleWord(h.Rule), h.Reason, cite(h.Sources))
		}
	}
	if c := r.Claim; c != nil {
		line("\nWhat is billed")
		for _, l := range c.Lines {
			line("  %-6s %-12s %8s  %12s", l.HCPCS, strings.Join(l.Modifiers, " "), l.Units, dollars(l.ChargeCents))
		}
		if len(c.OtherPayers) > 0 {
			line("\nOther payers")
			for _, p := range c.OtherPayers {
				said := "comes after"
				if a := p.Adjudication; a != nil {
					paid := int64(0)
					for _, l := range a.Lines {
						paid += l.PaidCents
					}
					said = fmt.Sprintf("answered on %s and paid %s", a.Date, dollars(paid))
				} else if p.BilledOn != "" {
					said = "was billed on " + string(p.BilledOn) + " and kept silent"
				}
				line("  - %s %s", p.Name, said)
			}
		}
	}
	if len(r.Fixes) > 0 {
		line("\nWhat was put right")
		for _, f := range r.Fixes {
			line("  - %s: %s became %s. %s%s", fieldWord(f.Field), or(f.Before, "nothing"), or(f.After, "nothing"), f.Reason, cite(f.Sources))
		}
	}
	if len(r.Checks) > 0 {
		line("\nWhat was checked")
		for _, c := range r.Checks {
			if c.Status != "held" {
				line("  - %s: %s", ruleWord(c.Rule), c.Reason)
			}
		}
	}
	if len(r.Notes) > 0 {
		line("\nWorth knowing")
		for _, n := range r.Notes {
			line("  - %s%s", n.Text, cite(n.Sources))
		}
	}
	if len(sources) > 0 {
		line("\nWhere the rules come from")
		for _, s := range sources {
			where := s.Title
			if s.Section != "" {
				where += ", " + s.Section
			}
			line("  %s", strings.TrimSpace("["+s.ID+"] "+where+" "+s.URL))
		}
	}
	return b.String()
}

// dollars writes an amount the way people read it: $1,356.80.
func dollars(cents int64) string {
	s := money(cents)
	for i := len(s) - 6; i > 1; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func or(s, other string) string {
	if s == "" {
		return other
	}
	return s
}
