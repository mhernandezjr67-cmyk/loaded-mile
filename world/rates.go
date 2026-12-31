package world

// Official 2026 Medicare ground ambulance fees in whole cents, copied from the
// CMS ambulance fee schedule public use file for calendar year 2026, for the
// Texas localities the made-up agencies work in. The key is locality and area.
var medicareBase = map[string]map[string]int64{
	"0441209 urban":       {"A0426": 34611, "A0427": 54800, "A0428": 28842, "A0429": 46148, "A0433": 79316, "A0434": 93737},
	"0441211 urban":       {"A0426": 34733, "A0427": 54993, "A0428": 28944, "A0429": 46310, "A0433": 79595, "A0434": 94067},
	"0441218 urban":       {"A0426": 34659, "A0427": 54877, "A0428": 28883, "A0429": 46213, "A0433": 79428, "A0434": 93869},
	"0441299 rural":       {"A0426": 33916, "A0427": 53700, "A0428": 28263, "A0429": 45221, "A0433": 77724, "A0434": 91856},
	"0441299 super_rural": {"A0426": 41581, "A0427": 65836, "A0428": 34650, "A0429": 55441, "A0433": 95290, "A0434": 112615},
}

const (
	urbanMile      = 933  // a mile from an urban ZIP code
	ruralMile      = 942  // a mile from a rural one
	ruralFirst17   = 1413 // the first 17 miles from a rural one
	dialysisCut    = 2300 // 23% off non-emergency BLS trips to and from dialysis
	sequestration  = 200  // 2% off what Medicare pays
	partBCoinsured = 2000 // the patient's 20%
	partBYearly    = 28300
)

// Texas Medicaid fees in whole cents: until 2026-08-31, and from 2026-09-01.
// The older fees are used from January; HHSC listed them as current in February.
var texasFees = [2]map[string]int64{
	{"A0425": 589, "A0426": 18600, "A0427": 28528, "A0428": 18600, "A0429": 24023, "A0433": 41290, "A0434": 48797},
	{"A0425": 778, "A0426": 27364, "A0427": 43326, "A0428": 22803, "A0429": 36485, "A0433": 62708, "A0434": 74110},
}

// TexasChange is the first day of the newer Texas Medicaid fees.
const TexasChange = "2026-09-01"

func texasFee(code, day string) int64 {
	if day >= TexasChange {
		return texasFees[1][code]
	}
	return texasFees[0][code]
}

// town is a real ZIP code with its CMS locality and area. Streets are made up.
type town struct{ city, zip, locality, area string }

func (t town) key() string { return t.locality + " " + t.area }

// medicareAllowed gives the fee for the base code and for the miles, before the
// patient's part. miles are tenths.
func medicareAllowed(code, key string, miles int64, dialysis bool) (base, mileage int64) {
	base = medicareBase[key][code]
	if len(key) > 6 && key[len(key)-5:] == "urban" {
		mileage = perMile(urbanMile, miles)
	} else {
		first := min(miles, 170)
		mileage = perMile(ruralFirst17, first) + perMile(ruralMile, miles-first)
	}
	if dialysis && code == "A0428" {
		base, mileage = pct(base, 10000-dialysisCut), pct(mileage, 10000-dialysisCut)
	}
	return
}

// Zip is the town's ZIP code.
func (t town) Zip() string { return t.zip }

// Contract is what an agency has on file about how a payer pays.
type Contract struct {
	ID, From, To, Method                             string
	Rates                                            map[string]int64
	Percent, Coinsurance, Sequestration, DialysisCut int64
	Rural []RuralPrice
}

// RuralPrice is what a fee schedule pays from some pickup ZIP codes.
type RuralPrice struct {
	Zips                  []string
	Rates                 map[string]int64
	FirstTenths, FirstMile int64
}

// Contracts lists them. A contract holds one price for a mile, so the higher
// rural price of the first 17 miles does not fit in one.
func (w *World) Contracts(p *Payer, a *Agency) []Contract {
	c := Contract{ID: p.PayerID + "-" + a.AgencyID, From: "2025-01-01", Method: p.Method, Percent: p.PercentBps, Coinsurance: p.Coinsurance}
	switch {
	case p.Kind == "texas_medicaid":
		old, now := c, c
		old.To, old.Rates = AddDays(TexasChange, -1), texasFees[0]
		now.ID, now.From, now.Rates = c.ID+"-NEW", TexasChange, texasFees[1]
		return []Contract{old, now}
	case p.Method == "fee_schedule":
		c.Rates = map[string]int64{"A0425": pct(urbanMile, p.RateBps)}
		if a.Town.area != "urban" && p.RateBps == 10000 {
			c.Rates["A0425"] = ruralMile
		}
		for code, fee := range medicareBase[a.Town.key()] {
			c.Rates[code] = pct(fee, p.RateBps)
		}
		if p.RateBps == 10000 {
			c.DialysisCut = dialysisCut
			c.Rates["A0425"] = urbanMile
			for _, t := range towns() {
				r := RuralPrice{Zips: []string{t.zip}, Rates: map[string]int64{"A0425": urbanMile}}
				if t.area != "urban" {
					r.Rates["A0425"], r.FirstTenths, r.FirstMile = ruralMile, 170, ruralFirst17
				}
				for code, fee := range medicareBase[t.key()] {
					r.Rates[code] = fee
				}
				c.Rural = append(c.Rural, r)
			}
		}
		if p.Kind == "medicare" {
			c.Sequestration = sequestration
		}
	}
	return []Contract{c}
}

// City is the town's name.
func (t town) City() string { return t.city }

// towns lists every pickup town once.
func towns() (out []town) {
	seen := map[string]bool{}
	for _, a := range agencySpecs {
		for _, t := range a.towns {
			if !seen[t.zip] {
				seen[t.zip] = true
				out = append(out, t)
			}
		}
	}
	return
}
