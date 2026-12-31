package parts

import "loadedmile/claims/engine"

// Rode says whether a trip is one an insurer may owe for: somebody was carried, or
// died after the crew was sent and before anybody could carry them.
func Rode(outcome string) bool {
	return outcome == engine.Transported || outcome == engine.DiedBeforeLoading || outcome == engine.DiedAfterLoading
}
