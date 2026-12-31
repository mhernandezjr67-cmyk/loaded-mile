package engine

import (
	"slices"
	"strings"
)

// jointResponse settles whose care counts when another agency's paramedic rode
// along. With a written agreement between the two, this agency bills that care.
// Without one it bills only what its own crew did.
func (x *run) jointResponse(rule string) {
	t := x.t
	for _, c := range t.Crew {
		if blank(c.FromAgency) {
			continue
		}
		if slices.ContainsFunc(x.a.ALSAgreements, func(a string) bool {
			return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(c.FromAgency))
		}) {
			x.note(rule, c.Name+" came from "+c.FromAgency+". A written agreement with them is on file, so the care counts. Medicare may ask to see the agreement.", "joint-response")
			continue
		}
		theirs := func(who string) bool {
			return strings.EqualFold(strings.TrimSpace(who), strings.TrimSpace(c.Name))
		}
		left := t.Care
		left.Procedures = slices.DeleteFunc(slices.Clone(left.Procedures), func(p Procedure) bool { return theirs(p.DoneBy) })
		left.Medications = slices.DeleteFunc(slices.Clone(left.Medications), func(m Medication) bool { return theirs(m.DoneBy) })
		if theirs(left.ALSAssessmentBy) {
			left.ALSAssessmentBy = ""
		}
		t.Care = left
		x.note(rule, c.Name+" came from "+c.FromAgency+", and no written agreement with them is on file. What "+c.Name+" did is not billed here. With an agreement signed before the claim goes out, it could be. Add the agency to als_agreements then.", "joint-response")
	}
}
