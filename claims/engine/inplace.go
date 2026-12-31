package engine

// InPlace is care given at the scene under a clinician's direction, in place of a ride.
type InPlace struct {
	SupervisedBy   string `json:"supervised_by"`
	SupervisorRole string `json:"supervisor_role"`
	ByTelehealth   *bool  `json:"by_telehealth"`
}

var supervisors = map[string]string{"physician": "a physician", "physician_assistant": "a physician assistant", "nurse_practitioner": "a nurse practitioner"}

// treatedInPlace bills Texas Medicaid's treatment in place: the emergency code with
// W as the destination. It says false when some other rule has to look at the call.
func (x *run) treatedInPlace() bool {
	const rule = "level_of_service"
	t := x.t
	x.payerOrder()
	if before, _ := x.answer(); x.payer != nil && before == nil && (x.texas() || x.texasPlan()) {
		x.level()
	}
	if !x.emerg {
		if len(x.r.Holds) == 0 || !x.heldOn(rule) { // not theirs, or no 911 call: nobody pays for it here
			x.r.Holds, x.r.Fixes, x.r.Checks, x.r.Notes = []Hold{}, []Fix{}, []Check{}, []Note{}
			x.payer, x.ordered, x.at, x.code = nil, nil, 0, ""
			return false
		}
	}
	x.r.ClaimID = ClaimID(t.AgencyID, t.TripID, x.payerKey())
	x.basics()
	x.identity()
	who, known := supervisors[t.InPlace.SupervisorRole]
	letter := placeLetter[t.Origin.Kind]
	switch {
	case !t.Care.given():
		x.hold(rule, "The record says the patient was treated in place, and the chart shows no care.", "tx-in-place")
	case blank(t.InPlace.SupervisedBy) || !known:
		x.hold(rule, "Texas Medicaid pays for treatment in place only under a physician, a physician assistant or a nurse practitioner who works with the agency. The record does not name one.", "tx-in-place")
	case unknown(t.InPlace.ByTelehealth):
		x.hold(rule, "The record does not say whether the clinician took part by telehealth.", "tx-in-place")
	case !has([]string{"D", "E", "J", "P", "R", "S"}, letter):
		x.hold("origin_destination", "Texas Medicaid lists no treatment in place at a place like \""+t.Origin.Name+"\".", "tx-in-place")
	case yes(x.a.InstitutionBased):
		x.hold("record", "How a hospital's own ambulance bills treatment in place was not confirmed.", "U33")
	default:
		x.route, x.tip = letter+"W", true
		x.pass("origin_destination", x.route+": the patient was at "+letterWord[letter]+" and was treated there (W).")
		x.pass("medical_necessity", "The crew treated the patient under "+t.InPlace.SupervisedBy+", "+who+".")
	}
	x.modifiers()
	x.signature()
	x.authorization()
	x.duplicates()
	x.deadline()
	claim := x.claim()
	x.finishChecks()
	if x.r.Status = Held; len(x.r.Holds) == 0 && claim != nil {
		x.r.Status, x.r.Claim = Ready, claim
		x.note(rule, "Bill no ride for the same patient and call. If the crew had to go back and take the patient in, only the ride is billed.", "tx-in-place")
	}
	return true
}
