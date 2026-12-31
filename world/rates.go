package world

// fees are one year of Medicare's prices, in whole cents.
type fees struct {
	base         map[string]map[string]int64 // by locality and area
	urbanMile    int64                       // a mile from an urban ZIP code
	ruralMile    int64                       // a mile from a rural one
	ruralFirst17 int64                       // the first 17 miles from a rural one
	deductible   int64                       // Part B, for the whole year
}

// Official Medicare ground ambulance fees, copied from the CMS ambulance fee
// schedule public use files for 2026 and 2027, for the Texas localities the
// made-up agencies work in. The Part B deductibles are CMS's own: $283 and $292.
var medicareFees = map[int]*fees{
	2026: {map[string]map[string]int64{
		"0441209 urban":       {"A0426": 34611, "A0427": 54800, "A0428": 28842, "A0429": 46148, "A0433": 79316, "A0434": 93737},
		"0441211 urban":       {"A0426": 34733, "A0427": 54993, "A0428": 28944, "A0429": 46310, "A0433": 79595, "A0434": 94067},
		"0441218 urban":       {"A0426": 34659, "A0427": 54877, "A0428": 28883, "A0429": 46213, "A0433": 79428, "A0434": 93869},
		"0441299 rural":       {"A0426": 33916, "A0427": 53700, "A0428": 28263, "A0429": 45221, "A0433": 77724, "A0434": 91856},
		"0441299 super_rural": {"A0426": 41581, "A0427": 65836, "A0428": 34650, "A0429": 55441, "A0433": 95290, "A0434": 112615},
	}, 933, 942, 1413, 28300},
	2027: {map[string]map[string]int64{
		"0441209 urban":       {"A0426": 35101, "A0427": 55577, "A0428": 29251, "A0429": 46802, "A0433": 80440, "A0434": 95066},
		"0441211 urban":       {"A0426": 35301, "A0427": 55893, "A0428": 29418, "A0429": 47068, "A0433": 80898, "A0434": 95607},
		"0441218 urban":       {"A0426": 35276, "A0427": 55854, "A0428": 29397, "A0429": 47035, "A0433": 80841, "A0434": 95539},
		"0441299 rural":       {"A0426": 34840, "A0427": 55163, "A0428": 29033, "A0429": 46453, "A0433": 79841, "A0434": 94357},
		"0441299 super_rural": {"A0426": 42714, "A0427": 67630, "A0428": 35594, "A0429": 56951, "A0433": 97885, "A0434": 115682},
	}, 957, 966, 1449, 29200},
}

// feesOn are Medicare's prices on a day.
func feesOn(day string) *fees {
	if f := medicareFees[number(day[:4])]; f != nil {
		return f
	}
	return medicareFees[2026]
}

const (
	dialysisCut    = 2300 // 23% off non-emergency BLS trips to and from dialysis
	sequestration  = 200  // 2% off what Medicare pays
	partBCoinsured = 2000 // the patient's 20%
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
func medicareAllowed(code, key, day string, miles int64, dialysis bool) (base, mileage int64) {
	f := feesOn(day)
	base = f.base[key][code]
	if len(key) > 6 && key[len(key)-5:] == "urban" {
		mileage = perMile(f.urbanMile, miles)
	} else {
		first := min(miles, 170)
		mileage = perMile(f.ruralFirst17, first) + perMile(f.ruralMile, miles-first)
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
	Areas                                            []AreaRates
}

// AreaRates are the prices for trips that start in one ZIP code.
type AreaRates struct {
	Zip                    string
	Rates                  map[string]int64
	FirstTenths, FirstMile int64 // Medicare pays more for the first 17 miles from a rural place
}

// areas gives Medicare's prices for each place the agency works in.
func (a *Agency) areas(f *fees) (out []AreaRates) {
	for _, t := range a.Towns {
		x := AreaRates{Zip: t.zip, Rates: map[string]int64{"A0425": f.urbanMile}}
		if t.area != "urban" {
			x.Rates["A0425"], x.FirstTenths, x.FirstMile = f.ruralMile, 170, f.ruralFirst17
		}
		for code, fee := range f.base[t.key()] {
			x.Rates[code] = fee
		}
		out = append(out, x)
	}
	return
}

// Contracts lists them.
func (w *World) Contracts(p *Payer, a *Agency) []Contract {
	c := Contract{ID: p.PayerID + "-" + a.AgencyID, From: "2025-01-01", Method: p.Method, Percent: p.PercentBps, Coinsurance: p.Coinsurance}
	switch {
	case p.Texas():
		old, now := c, c
		old.To, old.Rates = AddDays(TexasChange, -1), texasFees[0]
		now.ID, now.From, now.Rates = c.ID+"-NEW", TexasChange, texasFees[1]
		return []Contract{old, now}
	case p.Method == "fee_schedule":
		price := func(c *Contract, f *fees) {
			c.Rates = map[string]int64{"A0425": pct(f.urbanMile, p.RateBps)}
			if a.Town.area != "urban" && p.RateBps == 10000 {
				c.Rates["A0425"] = f.ruralMile
			}
			for code, fee := range f.base[a.Town.key()] {
				c.Rates[code] = pct(fee, p.RateBps)
			}
			if p.RateBps == 10000 {
				c.DialysisCut, c.Areas = dialysisCut, a.areas(f)
			}
			if p.Kind == "medicare" {
				c.Sequestration = sequestration
			}
		}
		price(&c, medicareFees[2026])
		// What follows Medicare's price list changes on New Year's Day. A
		// contract with prices of its own keeps them.
		if p.RateBps == 10000 && w.Last >= "2027-01-01" {
			next := c
			price(&next, medicareFees[2027])
			c.To, next.ID, next.From = "2026-12-31", c.ID+"-2027", "2027-01-01"
			return []Contract{c, next}
		}
	}
	return []Contract{c}
}

// City is the town's name.
func (t town) City() string { return t.city }
