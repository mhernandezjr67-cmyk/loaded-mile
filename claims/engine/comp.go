package engine

// compFile checks what Texas workers' compensation wants on every bill. Without the
// employer the bill counts as incomplete, and the 95 days run on.
func (x *run) compFile(c *Claim) {
	const rule = "claim_data"
	e := x.payer.Employer
	switch {
	case e == nil || blank(e.Name):
		x.hold(rule, "Texas workers' compensation wants the employer's name and address on the bill, and the record has none. A bill without them counts as not sent.", "comp-form")
	case blank(e.Address.Street) || blank(e.Address.City) || !stateCode.MatchString(e.Address.State) || !digits59.MatchString(e.Address.Zip):
		x.hold(rule, "The employer's address needs a street, city, state and ZIP code.", "comp-form")
	}
	if ac := x.t.Accident; ac == nil || ac.Kind != "work" {
		x.hold(rule, "Texas workers' compensation wants the date of the injury, and the record has no work accident.", "comp-form")
	}
	if blank(x.payer.ClaimNumber) {
		x.note(rule, "The insurer's claim number is not on file. The bill may go without it, but it is paid faster with it. The employer or the insurer can give it.", "comp-form", "comp-electronic")
	}
	if blank(c.Payer.MemberID) {
		x.note(rule, "The bill wants the patient's Social Security number as member ID. Leave it out only when the patient has none.", "comp-form")
		x.paper = "Texas takes a work accident bill without the patient's Social Security number, and the electronic file has no safe way to leave the number out."
	}
	x.note(rule, "Texas has no fixed price for a ground ambulance: the insurer owes a fair and reasonable amount, and in a dispute the agency has to show why its price is one.", "comp-fee")
}
