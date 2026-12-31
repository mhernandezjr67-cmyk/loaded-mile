package golive

import (
	"fmt"
	"strings"

	"loadedmile/claims/engine"
)

// texasRates are Medicare's lowest and highest prices in Texas for trips in 2027, in
// cents, from CMS's ambulance fee schedule: a city in the cheapest area, and a far rural
// pickup in the dearest one (for A0425, its first 17 miles). rulebook has them all.
var texasRates = map[string][2]int64{
	"A0425": {957, 1449}, "A0426": {33602, 46364}, "A0427": {53203, 73410}, "A0428": {28001, 38637}, "A0429": {44802, 61819}, "A0433": {77004, 106251}, "A0434": {91005, 125569},
}

// lowPrices lists prices below what Medicare would pay. It pays the lower of the two,
// so the difference is lost on every ride, and other payers often do the same.
func lowPrices(a *engine.Agency) []Need {
	if a.Address.State != "TX" {
		return nil
	}
	low := []string{}
	for _, c := range baseCodes {
		r := texasRates[c]
		switch p := a.PricesCents[c]; {
		case p <= 0 || p >= r[1]:
		case p < r[0]:
			low = append(low, fmt.Sprintf("%s at %s, where Medicare pays %s to %s", c, dollars(p), dollars(r[0]), dollars(r[1])))
		default:
			low = append(low, fmt.Sprintf("%s at %s, where Medicare pays up to %s", c, dollars(p), dollars(r[1])))
		}
	}
	if len(low) == 0 {
		return nil
	}
	return []Need{{AgencyID: a.AgencyID, Stops: WorthHaving, Sources: engine.Src("lower-of"),
		What: "Some prices are below Medicare's own for Texas in 2027: " + strings.Join(low, "; ") + ". Medicare pays the lower of the two, so the difference is lost on every such ride."}}
}

func dollars(cents int64) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) }
