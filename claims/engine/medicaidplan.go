package engine

import "strings"

// authorizationPlan is for a health plan that runs Texas Medicaid or CHIP. The
// state forbids it to ask for an authorization in an emergency, and counts a
// transfer as one when the first hospital lacked the care.
func (x *run) authorizationPlan(rule string) {
	c, name := x.contract(), x.payer.Name
	a, bad := x.findAuth("plan")
	switch {
	case a != nil && a.RequestedBy == "ambulance_company":
		x.hold(rule, "The record says that the ambulance company asked for authorization "+a.Number+". The physician or the facility has to ask.", "plan-authorization", "U34")
	case a != nil:
		x.auth = a.Number
		x.pass(rule, name+" approved the trip. Number "+a.Number+" goes on the claim.")
	case x.emerg:
		x.notNeeded(rule, "This was an emergency. The state does not let a Medicaid plan ask for authorization.")
	case x.route == "HH" && !blank(x.t.ServiceLacked):
		x.notNeeded(rule, "The first hospital did not have "+x.t.ServiceLacked+". The state counts such a transfer as an emergency, so the plan may not ask for authorization.")
		if note := transferNote + strings.Join(strings.Fields(x.t.ServiceLacked), " "); x.extra == "" && len(note) <= x.noteRoom() {
			x.extra = note
		}
		x.note(rule, "If "+name+" denies this transfer for want of an authorization, appeal with 1 TAC 353.4(c)(2)(C) and the first hospital's record.", "plan-emergency", "plan-authorization")
	case c != nil && no(c.AuthForNonEmergency):
		x.notNeeded(rule, "The plan does not ask for authorization, per "+c.Per(AskAuth)+".")
	default:
		if bad == "" {
			bad = name + " needs an authorization for a planned trip, and none is on file. The physician or the facility has to ask for it."
		}
		if x.route == "HH" {
			x.askTrip(AskLacked, rule, bad+" None is needed when the first hospital lacked a service that the patient had to have. If so, say which.", "plan-emergency", "plan-authorization")
			return
		}
		if x.t.Origin.Kind == "skilled_nursing" {
			x.hold(rule, bad+nursingOwes, "plan-authorization", "tx-nursing", "U34")
			return
		}
		x.hold(rule, bad, "plan-authorization", "U34")
	}
}
