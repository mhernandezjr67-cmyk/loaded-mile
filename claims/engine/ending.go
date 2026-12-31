package engine

import (
	"fmt"

	"loadedmile/claims/codes"
)

// soon is how many days before a list ends somebody hears of it.
const soon = 45

// Ending says which built-in lists end soon or have ended. After its last day a list
// says nothing about a new code, and the check gets weaker without anybody seeing it.
func Ending(asOf Date) []string {
	out := []string{}
	diagnoses, zips := codes.UpTo()
	for _, x := range []struct {
		what string
		last Date
	}{{"diagnosis codes", Date(diagnoses)}, {"ZIP codes", Date(zips)}} {
		switch left := Days(asOf, x.last); {
		case left < 0:
			out = append(out, fmt.Sprintf("The list of %s ended on %s. For trips since then, only the way a code is written is checked. This program needs a newer list.", x.what, x.last))
		case left <= soon:
			out = append(out, fmt.Sprintf("The list of %s ends on %s. Update this program before then.", x.what, x.last))
		}
	}
	return out
}
