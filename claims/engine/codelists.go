package engine

import (
	"fmt"
	"strings"

	"loadedmile/claims/codes"
)

// diagnosis checks a code against the official list on the day of the trip. A code
// that is not exact enough is made exact when only one choice is left.
func (x *run) diagnosis(code string) string {
	const rule = "claim_data"
	a := codes.Diagnosis(code, string(x.t.DateOfService))
	if !a.Known || a.Valid {
		return code
	}
	if len(a.Under) == 1 {
		x.fix(rule, "diagnoses", dotted(code), dotted(a.Under[0]), dotted(code)+" is a heading, and this is the only exact code under it.", "icd-list")
		return a.Under[0]
	}
	if first := firstCare(a.Under); first != "" {
		x.fix(rule, "diagnoses", dotted(code), dotted(first), "The code needs a last letter. A says that this was the first treatment, D that healing goes on, and S that it is a late effect. An ambulance ride is part of the first treatment.", "icd-list", "icd-guidelines")
		return first
	}
	why := "Diagnosis " + dotted(code) + " " + a.Why + "."
	if n := len(a.Under); n > 0 {
		why += fmt.Sprintf(" There are %d, such as %s.", n, dotted(a.Under[0]))
	}
	x.hold(rule, why+" Clearinghouses refuse such a claim. Look at the chart and correct the code.", "icd-list")
	return code
}

// firstCare picks the code for a first treatment, when all that is open is whether
// this was the first treatment, a later one, or a late effect.
func firstCare(under []string) string {
	if len(under) != 3 || len(under[0]) != 7 {
		return ""
	}
	stem := under[0][:6]
	for i, last := range []string{"A", "D", "S"} {
		if under[i] != stem+last {
			return ""
		}
	}
	return under[0]
}

func dotted(code string) string {
	if len(code) > 3 {
		return code[:3] + "." + code[3:]
	}
	return code
}

// pickupZIP checks where the trip began. Medicare sets the price by that ZIP code.
func (x *run) pickupZIP() {
	const rule = "claim_data"
	at := x.t.Origin.Address
	if !digits59.MatchString(at.Zip) {
		return // held already
	}
	switch a := codes.ZIP(at.Zip, string(x.t.DateOfService)); {
	case !a.Known:
	case !a.Valid && (x.medicare() || x.outside()):
		x.hold(rule, "The pickup ZIP code "+at.Zip[:5]+" is not on Medicare's list. Medicare sets the price by it and returns the claim. Check the pickup address.", "zip-list")
	case !a.Valid:
		x.note(rule, "The pickup ZIP code "+at.Zip[:5]+" is not on Medicare's list of ZIP codes. Check the pickup address.", "zip-list")
	case !strings.EqualFold(a.State, at.State):
		x.note(rule, "The pickup ZIP code "+at.Zip[:5]+" is in "+a.State+", and the address says "+at.State+". One of them may be wrong.", "zip-list")
	}
}
