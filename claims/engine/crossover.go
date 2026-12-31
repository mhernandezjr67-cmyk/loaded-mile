package engine

import "strings"

// Texas Medicaid after Medicare. Original Medicare passes the claims it paid on to
// Texas Medicaid by itself. When it did not, Texas Medicaid takes the claim only on
// paper, with Medicare's notice. A Medicare Advantage plan passes nothing on, and
// those claims go by wire.

// notCovered are the reasons that say Medicare has no benefit for this trip or this
// patient. Any other denial has to be fought with Medicare first.
var notCovered = []string{"26", "27", "96", "119", "149", "204"}

// lastDay reminds of the outer limit, which an appeal does not stop.
func (x *run) lastDay() string {
	if x.t.DateOfService == "" {
		return ""
	}
	return " Texas Medicaid takes no claim after " + string(x.t.DateOfService.Add(365)) + ", 365 days after the trip."
}

func (x *run) afterMedicare() {
	const rule = "claim_data"
	if !x.texas() || x.at == 0 {
		return
	}
	var first *Payer
	for i := range x.ordered[:x.at] {
		if p := &x.ordered[i]; p.Kind == Medicare || p.Kind == MedicareAdvantage {
			first = p
		}
	}
	if first == nil || first.Adjudication == nil {
		return
	}
	if first.Kind == Medicare {
		x.paper = "Medicare sends the claims it paid to Texas Medicaid by itself, within about 45 days. When it did not, or when it denied the trip, Texas Medicaid takes the claim only on paper, with Medicare's notice attached."
	}
	if x.medicarePaid() != "" {
		return
	}
	reasons := []string{}
	for _, l := range first.Adjudication.Lines {
		if l.PaidCents > 0 {
			return // Medicare took part of the trip, and its share is still open
		}
		for _, a := range l.Adjustments {
			if a.Group == "PR" && has([]string{"1", "2", "3"}, a.Reason) {
				return
			}
			if !has(notCovered, a.Reason) && !has(reasons, a.Reason) && !(a.Group == "CO" && a.Reason == "45") {
				reasons = append(reasons, a.Reason)
			}
		}
	}
	if len(reasons) == 0 {
		x.note(rule, first.Name+" has no benefit for this trip. Texas Medicaid looks at it as if it were the only payer.", "tx-crossover")
		return
	}
	if a := x.t.answered(DenialIsFinal, "", x.b.AsOf); a != nil {
		x.note(rule, a.AnsweredBy+" recorded on "+string(a.AnsweredOn)+" that Medicare's denial is final ("+a.Basis+"). Attach Medicare's notice, and the judge's letter if there was an appeal.", "tx-dual")
		return
	}
	x.askTrip(DenialIsFinal, rule, first.Name+" denied the trip for reason "+strings.Join(reasons, " and ")+". Texas Medicaid takes such a claim only after a judge has decided the appeal to Medicare, unless Medicare denied it because the patient has no Part B or because of the destination. Appeal to Medicare first, or answer medicare_denial_is_final."+x.lastDay(), "tx-dual", "tx-crossover")
}
