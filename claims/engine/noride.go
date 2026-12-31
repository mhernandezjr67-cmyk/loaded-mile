package engine

// Care without a transport. The code is A0998, one line, no miles. Medicare,
// Texas Medicaid and VA pay for a ride only. TRICARE and some plans pay for this.

const noRideCode = "A0998"

// How a payer wants the origin and destination letters when nobody rode.
const (
	NoLetters   = "none"
	PickupTwice = "pickup_twice"
)

var noRideReasons = map[string]string{
	"refused_after_care": "The patient was treated and then refused the ride.",
	"stable_after_care":  "The patient was treated, was stable and needed no hospital.",
}

// nobodyRode bills a call without a transport to the first payer that pays for
// one, or holds it for the payers' terms. The checks about a ride do not count.
func (x *run) nobodyRode() {
	const rule = "record"
	x.payerOrder()
	if x.payer != nil {
		x.r.ClaimID = ClaimID(x.t.AgencyID, x.t.TripID, x.payerKey())
	}
	order := x.r.Holds // only counts once somebody is known to pay
	x.r.Holds, x.r.Fixes, x.r.Checks = []Hold{}, []Fix{}, []Check{}
	x.r.Status = Held
	open := x.mayPayNoTransport()
	pays, asked := map[string]bool{}, []*Payer{}
	for _, p := range open {
		if c := p.Contract.sourced(); p.Kind == Tricare || (c != nil && yes(c.PaysNoTransport)) {
			pays[p.Kind+"|"+p.OfficeAllyID] = true
			continue
		}
		x.ask(Ask{What: AskNoTransport, PayerID: p.OfficeAllyID, PayerName: p.Name}, rule, "Nobody was transported. Whether "+p.Name+" pays for that is not on file. One answer from the plan's contract settles the later trips too.", x.planSourceOf(p.Kind))
		asked = append(asked, p)
	}
	switch {
	case len(x.r.Holds) > 0:
		x.whileAsking(asked)
	case len(open) == 0:
		x.hold(rule, "Nobody was transported, and no payer is on file.", "U03")
	case x.payer == nil:
		x.r.Holds = order
	default:
		if claim := x.treated(pays); claim != nil && len(x.r.Holds) == 0 {
			x.r.Status, x.r.Claim = Ready, claim
		}
	}
	x.finishChecks()
}

// whileAsking gives the first filing deadline of the plans that are asked whether they
// pay, so that nobody sits on the question until it is too late. A day that has passed
// holds the trip, because an answer no longer helps.
func (x *run) whileAsking(plans []*Payer) {
	if x.at > 0 {
		return // an earlier payer's answer started the clock, and a person bills the next one
	}
	payer, checks, notes := x.payer, x.r.Checks, x.r.Notes
	first := Date("")
	for _, p := range plans {
		n := len(x.r.Holds)
		x.payer, x.r.FilingDeadline = p, ""
		x.deadline()
		if last := x.r.FilingDeadline; last != "" && (first == "" || last.Before(first)) {
			first = last
		}
		if len(x.r.Holds) > n && x.r.Holds[n].Ask != nil {
			x.r.Holds = x.r.Holds[:n] // how long the plan gives is a question for when it pays
		}
	}
	x.payer, x.r.Checks, x.r.Notes, x.r.FilingDeadline = payer, checks, notes, first
}

// treated writes the claim for care on the spot.
func (x *run) treated(pays map[string]bool) *Claim {
	const rule = "level_of_service"
	for x.at > 0 || !pays[x.payer.Kind+"|"+x.payer.OfficeAllyID] {
		if x.at > 0 && pays[x.payer.Kind+"|"+x.payer.OfficeAllyID] && x.onlyRefusals() {
			break // Medicare has refused, as it had to
		}
		if x.at == 0 && x.medicare() && x.payer.Adjudication == nil && len(x.ordered) > 1 {
			if c := x.ordered[1].Contract.sourced(); c != nil && yes(c.DenialFirst) && pays[x.ordered[1].Kind+"|"+x.ordered[1].OfficeAllyID] {
				x.denial = true
				x.note("payer_order", x.ordered[1].Name+" pays for this and wants Medicare's refusal first, per "+c.Per(AskDenialFirst)+". Medicare will refuse this claim (PR 96).", "gy")
				break
			}
		}
		if x.at > 0 || x.payer.Adjudication != nil {
			x.hold("payer_order", "An earlier payer has answered this call without a transport. A person must bill the next one.", "U30")
			return nil
		}
		// Medicare and the others that pay for rides alone are passed over.
		if !has([]string{Medicare, MedicareSupp, TexasMedicaid, VA}, x.payer.Kind) {
			x.hold("payer_order", x.payer.Name+" comes first and does not pay for care without a transport. The next payer may want its refusal first, so a person must bill this.", "U30")
			return nil
		}
		x.note("payer_order", x.payer.Name+" pays only for a transport, so it is not on this claim. If the next payer wants its refusal first, set medicare_denial_first in that plan's contract.", "transport-only", "gy", "U30")
		if len(x.ordered) == 1 {
			return nil // cannot happen: somebody pays
		}
		x.ordered = x.ordered[1:]
		x.payer = &x.ordered[0]
	}
	x.r.ClaimID = ClaimID(x.t.AgencyID, x.t.TripID, x.payerKey())
	src := x.planSource()
	if x.kind() == Tricare {
		src = "tricare-release"
	}
	why, ok := noRideReasons[x.t.NoTransportReason]
	switch {
	case !ok:
		x.hold(rule, "Nobody was transported. The record does not say whether the patient refused the ride after care, or was stable and needed none.", src)
	case x.denial:
		x.code = noRideCode
		x.pass(rule, why+" That is A0998.")
	case x.kind() == Tricare && !yes(x.a.BillsEveryoneForCare):
		x.hold(rule, "TRICARE pays for care without a transport only to an agency that bills every patient for it. The agency record does not say that it does.", src)
	default:
		x.code = noRideCode
		x.pass(rule, why+" That is A0998.")
	}
	x.basics()
	if yes(x.a.InstitutionBased) {
		x.hold("record", "How a hospital bills care without a transport was not confirmed.", "U33")
	}
	x.identity()
	x.noRideLetters()
	x.necessity()
	x.duplicates()
	x.deadline()
	return x.claim()
}

// onlyRefusals says whether every payer so far is Medicare, and paid nothing.
func (x *run) onlyRefusals() bool {
	for _, p := range x.ordered[:x.at] {
		if p.Kind != Medicare || p.Adjudication == nil {
			return false
		}
		for _, l := range p.Adjudication.Lines {
			if l.PaidCents != 0 {
				return false
			}
		}
	}
	return true
}

func (x *run) noRideLetters() {
	const rule = "modifiers"
	c := x.contract()
	how := ""
	if c != nil {
		how = c.LettersNoTransport
	}
	switch {
	case x.denial:
		x.mods = []string{"GY"}
		x.pass(rule, "GY says that Medicare never covers this, and asks for its refusal.")
	case how == NoLetters:
		x.pass(rule, x.payer.Name+" wants no origin and destination letters when nobody was transported, per "+c.Per(AskLetters)+".")
	case how == PickupTwice:
		l := placeLetter[x.t.Origin.Kind]
		if l == "" || l == "X" {
			x.hold(rule, "The kind of place for \""+x.t.Origin.Name+"\" is \""+x.t.Origin.Kind+"\". No confirmed letter fits it.", "modifiers", "U06")
			return
		}
		x.mods = []string{l + l}
		x.pass(rule, x.payer.Name+" wants the letter of the pickup place twice when nobody was transported, per "+c.Per(AskLetters)+".")
	default:
		x.askPlan(AskLetters, rule, "Nobody was transported. Some payers refuse A0998 with origin and destination letters, and others refuse it without. Which one "+x.payer.Name+" wants is not on file.", "U30")
	}
}

// Route is the letters on a claim's first line. A call without a transport may
// have none.
func (l ClaimLine) Route() string {
	if len(l.Modifiers) == 0 {
		return ""
	}
	return l.Modifiers[0]
}

func (x *run) nobodyRides() bool { return x.neverLoaded() || x.t.Outcome == NoTransport }

func validLetters(s string) bool { return s == "" || s == NoLetters || s == PickupTwice }
