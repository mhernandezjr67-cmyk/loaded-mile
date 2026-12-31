package engine

import (
	"fmt"
	"regexp"
	"strings"
)

// Slips of the keyboard. What cannot be true holds the trip, because a payer sends it
// back and some of it would be a false claim. What is only odd is left alone or noted.

// oldest is a little more than any age anybody has proved in this century.
const oldest = 120

// fillers are what people type when they do not know a name, or try the program out.
var fillers = map[string]bool{"TEST": true, "TESTPATIENT": true, "PATIENT": true, "UNKNOWN": true, "UNK": true, "UNIDENTIFIED": true, "NONAME": true, "XXX": true, "XX": true, "ANONYMOUS": true}

// ordinal is a digit that belongs in a name, as in Pickering 3rd.
var ordinal = regexp.MustCompile(`(?i)\b[1-9](st|nd|rd|th)\b`)

func filler(last, first string) bool {
	plain := func(s string) string {
		return strings.ToUpper(strings.NewReplacer(" ", "", ".", "", "-", "").Replace(s))
	}
	l, f := plain(last), plain(first)
	return fillers[l] || fillers[f] || l == "DOE" && (f == "JOHN" || f == "JANE")
}

func (x *run) slips() {
	const rule = "patient_identity"
	t, pt := x.t, x.t.Patient
	type person struct {
		who, last, first string
		born             Date
	}
	people := []person{{"patient", pt.LastName, pt.FirstName, pt.BirthDate}}
	if s := x.payer.Subscriber; s != nil {
		people = append(people, person{"person who holds the policy", s.LastName, s.FirstName, s.BirthDate})
	}
	for _, p := range people {
		name := strings.TrimSpace(p.first + " " + p.last)
		e := x.payer.Eligibility
		known := e != nil && strings.EqualFold(e.LastName, p.last) && strings.EqualFold(e.FirstName, p.first) // the payer knows somebody of that name
		switch {
		case known:
		case filler(p.last, p.first):
			x.hold(rule, "The "+p.who+" is called \""+name+"\" on the record. That looks like a stand-in for a name nobody knew. Enter the name on the insurance card.", "edits")
		case strings.ContainsAny(ordinal.ReplaceAllString(p.last+" "+p.first, ""), "0123456789"):
			x.hold(rule, "The name of the "+p.who+", \""+name+"\", has a number in it. Enter it as on the insurance card.", "edits")
		}
		if p.born != "" && t.DateOfService != "" {
			if age := Days(p.born, t.DateOfService) / 365; age > oldest {
				x.hold(rule, fmt.Sprintf("The %s would have been %d years old. Check the birth date, %s.", p.who, age, p.born), "edits")
			}
		}
	}
	if d := pt.DeathDate; d != "" && t.DateOfService != "" && d.Before(t.DateOfService) {
		x.hold(rule, "The patient's date of death, "+string(d)+", is before the trip. One of the two dates is wrong.", "death")
	}
	if s := t.Signature; s != nil && !x.medicare() && s.SignedDate.After(x.b.AsOf) { // Medicare's rule says it for Medicare
		x.hold(rule, "The patient's signature is dated in the future.", "edits")
	}
	seen := map[string]bool{}
	for _, c := range t.Crew {
		k := strings.ToUpper(strings.Join(strings.Fields(c.Name), " ")) + "|" + c.Level
		if seen[k] {
			x.note("record", c.Name+" is on the crew twice. If that is one person, the second crew member is missing.", "level-definitions")
		}
		seen[k] = true
	}
}

// weight is the patient's weight when it can be right. A claim may go without it, so
// a slip does not hold the trip.
func (x *run) weight() int {
	w, pt := x.t.Patient.WeightLb, x.t.Patient
	grown := pt.BirthDate != "" && Days(pt.BirthDate, x.t.DateOfService) > 14*365
	if w == 0 || w > 0 && w <= 1200 && !(grown && w < 40) {
		return w
	}
	x.note("claim_data", fmt.Sprintf("A weight of %d pounds cannot be right for this patient, so the claim goes without it.", w), "edits")
	return 0
}

// samePlace says whether the trip begins and ends at one address.
func (t *Trip) samePlace() bool {
	a, b := t.Origin.Address, t.Destination.Address
	key := func(a Address) string {
		return strings.ToUpper(strings.Join(strings.Fields(strings.NewReplacer(".", "", ",", "").Replace(a.Street)), " "))
	}
	return !blank(a.Street) && key(a) == key(b) && len(a.Zip) >= 5 && len(b.Zip) >= 5 && a.Zip[:5] == b.Zip[:5]
}
