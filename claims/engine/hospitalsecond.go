package engine

import (
	"fmt"
	"slices"
	"strings"
)

// Medicare after another insurer, on a hospital's claim. The professional claim says
// why Medicare is second with one code. The hospital's claim says it with value,
// occurrence and condition codes, which Medicare prints in its own manual (Medicare
// Secondary Payer Manual, chapter 3, section 50).

// CodeDate is an occurrence code: something that happened, and when.
type CodeDate struct {
	Code string `json:"code"`
	Date Date   `json:"date"`
}

// CodeAmount is a value code: an amount of money and what it is.
type CodeAmount struct {
	Code        string `json:"code"`
	AmountCents int64  `json:"amount_cents"`
}

// reasonsWhy are the reasons an insurer gives for paying nothing for which Medicare
// may still be asked, with the two letters Medicare's contractors want in the remarks.
// Where the agency or the patient did not follow the insurer's rules Medicare may
// refuse as well, so those are not here and a person decides.
var reasonsWhy = map[string][2]string{
	"1": {"CD", "deductible"}, "2": {"CD", "coinsurance"}, "3": {"CD", "copay"},
	"96": {"NB", "not covered"}, "204": {"NB", "not covered"},
	"35": {"BE", "benefits used up"}, "119": {"BE", "benefits used up"}, "149": {"BE", "benefits used up"},
	"51": {"PC", "a condition from before"},
}

// afterAnother fills in what a hospital's claim to Medicare says about the insurer
// that went first.
func (x *run) afterAnother(c *Claim) {
	const rule = "claim_data"
	h := c.Institutional
	if h == nil || x.at == 0 || len(c.OtherPayers) == 0 {
		return
	}
	first, why, silent := c.OtherPayers[0], c.Payer.InsuranceType, Date("")
	if first.Adjudication == nil {
		if silent = c.OnCondition(&first); silent == "" {
			x.hold(rule, "A hospital's claim to Medicare after "+first.Name+" needs "+first.Name+"'s answer.", "msp-hospital")
			return
		}
		first.Adjudication = &Adjudication{Date: silent, Lines: make([]AdjudicatedLine, len(c.Lines))}
	}
	if len(first.Adjudication.Lines) != len(c.Lines) {
		return // held already
	}
	paid, billed := int64(0), int64(0)
	sums, order := map[Adjustment]int64{}, []Adjustment{}
	for _, l := range first.Adjudication.Lines {
		paid += l.PaidCents
		for _, a := range l.Adjustments {
			k := Adjustment{Group: a.Group, Reason: strings.ToUpper(strings.TrimSpace(a.Reason))}
			if _, seen := sums[k]; !seen {
				order = append(order, k)
			}
			sums[k] += a.AmountCents
		}
	}
	for _, l := range c.Lines {
		billed += l.ChargeCents
	}
	cut, owed, reasons, perGroup := int64(0), int64(0), map[string]bool{}, map[string]int{}
	for _, k := range order {
		if sums[k] == 0 {
			continue
		}
		perGroup[k.Group]++
		switch {
		case sums[k] < 0:
			x.hold(rule, first.Name+"'s answer adds money back ("+k.Group+"-"+k.Reason+"). A person must work out what a hospital's claim to Medicare says about that.", "msp-hospital", "U40")
			return
		case reasonsWhy[k.Reason][0] == "" && !(k.Group == "CO" && has([]string{"45", "131", "253"}, k.Reason)):
			x.hold(rule, first.Name+" gave the reason "+k.Group+"-"+k.Reason+". Medicare sends a hospital's claim back, or refuses it, for many reasons of that kind. A person must read "+first.Name+"'s answer and decide.", "msp-hospital-reasons", "U40")
			return
		case perGroup[k.Group] > 6:
			x.hold(rule, first.Name+" gave more reasons than a claim has room for.", "edits")
			return
		}
		if k.Group == "CO" {
			cut += sums[k]
		} else {
			owed += sums[k]
		}
		if r := reasonsWhy[k.Reason]; r[0] != "" {
			reasons[r[0]] = true
		}
	}
	if paid < 0 {
		x.hold(rule, first.Name+"'s answer takes money back. A person must decide what Medicare is told.", "msp-hospital", "U40")
		return
	}

	// What happened, and when.
	accident := func(code string) bool {
		if x.t.Accident == nil || x.t.Accident.Date == "" {
			x.hold(rule, "Medicare wants the day of the accident on a hospital's claim after "+first.Name+". Add accident to the trip.", "msp-hospital")
			return false
		}
		h.Occurrences = append(h.Occurrences, CodeDate{code, x.t.Accident.Date})
		return true
	}
	ok := true
	switch why {
	case "12", "43":
	case "13":
		s := x.t.Patient.ESRDMedicareStart.Time()
		h.Occurrences = append(h.Occurrences, CodeDate{"33", Date(fmt.Sprintf("%04d-%02d-01", s.Year(), s.Month()))})
		h.Conditions = append(h.Conditions, "06")
	case "14":
		ok = accident("02")
	case "15":
		ok = accident("04")
		h.Conditions = append(h.Conditions, "02")
	case "47":
		ok = accident("03")
	default:
		x.hold(rule, "Why Medicare comes after "+first.Name+" is not one of the reasons a hospital's claim has a code for.", "msp-hospital", "U40")
		return
	}
	if !ok {
		return
	}

	h.Values = append(h.Values, CodeAmount{why, paid})
	switch agreed := billed - cut; {
	case paid > 0 && agreed > paid && cut > 0:
		h.Values = append(h.Values, CodeAmount{"44", agreed})
	case paid > 0 && agreed <= paid:
		h.Conditions = append(h.Conditions, "77")
		x.note(rule, first.Name+" paid all that the hospital may collect. Medicare pays nothing more, but the claim counts toward the patient's deductible. It need not go out if the deductible is known to be met.", "msp-hospital")
	case paid == 0:
		// Nothing paid: the day of the answer, and the reason in the remarks.
		if silent != "" {
			reasons["DA"] = true
		}
		if len(reasons) != 1 {
			x.hold(rule, first.Name+" paid nothing, and its answer does not come down to one reason. The claim has to name one, so a person must write it.", "msp-hospital-reasons", "U40")
			return
		}
		h.Occurrences = append(h.Occurrences, CodeDate{"24", first.Adjudication.Date})
		for r := range reasons {
			switch {
			case r == "DA":
				h.Remarks = "DA 120 days since the insurer was billed"
			case r == "CD":
				h.Remarks = fmt.Sprintf("CD %d.%02d to deductible or coinsurance", owed/100, owed%100)
			case r == "BE" && why == "14":
				h.Remarks = "PE no-fault benefits used up"
			default:
				h.Remarks = r + " " + map[string]string{"NB": "not a covered benefit", "BE": "benefits used up", "PC": "pre-existing condition"}[r]
			}
		}
		if cut == billed && reasons["CD"] {
			x.hold(rule, first.Name+"'s answer puts the whole charge on the agency and nothing on the patient, which does not fit its reason.", "msp-hospital-reasons", "U40")
		}
	}
	if notes := strings.TrimSpace(c.PCSNote + " " + c.Note); h.Remarks != "" && len(h.Remarks)+1+len(notes) > 80 {
		h.Remarks = strings.Join(strings.Fields(h.Remarks)[:map[bool]int{true: 2, false: 1}[reasons["CD"]]], " ") // the code, and the amount
		if len(h.Remarks)+1+len(notes) > 80 {
			x.hold(rule, "The claim's note has 80 characters, and Medicare wants part of it for why "+first.Name+" paid nothing. Make the trip's own note shorter.", "msp-hospital")
		}
	}
	slices.SortFunc(h.Occurrences, func(a, b CodeDate) int { return strings.Compare(a.Code, b.Code) })
	slices.SortFunc(h.Values, func(a, b CodeAmount) int { return strings.Compare(a.Code, b.Code) })
	slices.Sort(h.Conditions)
	x.note(rule, "Medicare comes after "+first.Name+" on a hospital's claim. The codes for that are worked out from "+first.Name+"'s answer (value code "+why+").", "msp-hospital", "U40")
	if !first.Address.Whole() {
		x.note(rule, "Medicare compares the insurer's name and address with its own file. Add payer_address for "+first.Name+" to the trip, so that the claim can carry it.", "msp-hospital")
	}
}
