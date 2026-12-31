package coding

import (
	"testing"

	"loadedmile/coding/codes"
)

// Every code the word list can give must be one a payer accepts, today and
// through the last day the official lists cover.
func TestEveryCodeInTheWordListIsReal(t *testing.T) {
	check := func(what, c string) {
		if c == "" {
			return
		}
		for _, day := range []string{"2026-12-30", "2027-09-30"} {
			if a := codes.Diagnosis(c, day); !a.Valid {
				t.Errorf("%s: %s", what, a.Why)
			} else if testing.Verbose() && day == "2026-12-30" {
				t.Logf("%-28s %-9s %s", what, c, a.Row.Title)
			}
		}
	}
	for _, x := range list {
		check(x.id, x.code)
		if x.code == "" && x.kind != necessity && x.hint == "" {
			t.Errorf("%s has neither a code nor a question", x.id)
		}
	}
	for _, p := range parts {
		for _, l := range [][]string{p.pain, p.injury, p.fracture, p.cut} {
			for _, c := range l {
				check(p.id, c)
			}
		}
	}
	for _, site := range []string{"sacrum", "buttock", "heel", "hip", "ankle", "elbow", "upper back"} {
		for _, side := range []string{"", "left", "right"} {
			for _, stage := range []string{"", "1", "ii", "3", "iv", "unstageable"} {
				check("ulcer "+site+side+stage, ulcerCode(site, side, stage))
			}
		}
	}
}
