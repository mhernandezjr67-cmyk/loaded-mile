package web

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/costs/calc"
)

// The README's examples work, and its table of costs is the one in the code.
func TestReadme(t *testing.T) {
	x := open(t)
	b, err := os.ReadFile("../README.md")
	x.ok(err)
	for _, name := range []string{"trips", "duties", "costs", "offer"} {
		m := regexp.MustCompile("(?s)<!-- " + name + " -->\n```json\n(.*?)```").FindSubmatch(b)
		if m == nil {
			t.Fatalf("no example for %s", name)
		}
		out := x.want("POST", "/v1/agencies/AAA/"+name, string(m[1]), 200)
		if name != "offer" && !strings.Contains(out, `"taken":1`) || name == "offer" && !strings.Contains(out, `"verdict"`) {
			t.Errorf("%s: %s", name, out)
		}
	}
	by := map[string]string{calc.ByHours: "Hours on duty", calc.ByMiles: "Miles", calc.ByRides: "Rides", calc.ByCalls: "Calls", calc.ByCharge: "What was charged", calc.Spread: "Everything else"}
	goes := map[string]string{calc.WithRide: "With the ride", calc.WithShift: "With hours on duty", calc.Stays: "Never"}
	for _, k := range calc.Kinds {
		if row := fmt.Sprintf("| `%s` %s | %s | %s |\n", k.Key, k.Words, by[k.By], goes[k.Goes]); !strings.Contains(string(b), row) {
			t.Errorf("the README does not say %s", row)
		}
	}
	if n := strings.Count(string(b), " | Never |") + strings.Count(string(b), " | With the ride |") + strings.Count(string(b), " | With hours on duty |"); n != len(calc.Kinds) {
		t.Errorf("%d rows for %d kinds", n, len(calc.Kinds))
	}
}
