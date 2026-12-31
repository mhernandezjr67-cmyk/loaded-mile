package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/members/fake"
	"loadedmile/members/plan"
)

// The examples in the README are what the program takes and gives.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var ride plan.Trip
	var a plan.Answer
	var m plan.Membership
	into := map[string]any{"trip": &ride, "answer": &a, "membership": &m}
	for _, x := range regexp.MustCompile("(?s)```json (\\w+)\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		d := json.NewDecoder(strings.NewReader(x[2]))
		d.DisallowUnknownFields()
		if err := d.Decode(into[x[1]]); err != nil {
			t.Errorf("%s: %v", x[1], err)
		}
		delete(into, x[1])
	}
	if len(into) > 0 {
		t.Fatalf("no example for %v", into)
	}
	// The example ride by the example household gets the example answer.
	p := fake.Program("BAY", "2027-03-02", 60, 365)
	p.Periods[0].PeriodID, p.Areas[0].AreaID = "2027", "RIDGE"
	m.AgencyID, m.MembershipID = "BAY", "M-1001"
	if err := p.Enroll(&m, "2027-03-02", 0); err != nil {
		t.Fatal(err)
	}
	h := plan.Held{Membership: m, Paid: []plan.Paid{{On: "2027-01-10", Cents: m.FeeCents}}}
	if got := p.Decide(&ride, []plan.Held{h}, func(string) int { return 0 }); got != a {
		t.Errorf("the program answers %+v", got)
	}
}
