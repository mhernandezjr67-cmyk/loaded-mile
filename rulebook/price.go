package rulebook

import "fmt"

// Line is one priced claim line. Amounts are whole cents.
type Line struct {
	HCPCS            string `json:"hcpcs"`
	Units            string `json:"units"`
	FeeScheduleCents int64  `json:"fee_schedule_cents"`
	ChargeCents      *int64 `json:"charge_cents"`
	AllowedCents     *int64 `json:"allowed_cents"`
}

type pricer struct {
	x     *asker
	lines []Line
	total int64
	open  []string // charges nobody recorded, so there is no total
}

// add prices one line at the lesser of the charge and the fee.
func (pr *pricer) add(code, units string, fee amount) {
	l := Line{HCPCS: code, Units: units, FeeScheduleCents: fee.whole()}
	if c, ok := pr.x.t.ChargesCents[code]; ok {
		if c <= 0 {
			pr.x.refuse(fmt.Sprintf("The charge for %s is %d cents. It must be more than zero.", code, c))
		}
		allowed := min(c, l.FeeScheduleCents)
		l.ChargeCents, l.AllowedCents = &c, &allowed
		pr.total += allowed
	} else {
		pr.open = append(pr.open, "charges_cents."+code)
	}
	pr.lines = append(pr.lines, l)
}

func (pr *pricer) finish() {
	var fees int64
	for _, l := range pr.lines {
		fees += l.FeeScheduleCents
	}
	pr.x.a.Result["lines"], pr.x.a.Result["fee_schedule_cents"] = pr.lines, fees
	for _, field := range pr.open {
		pr.x.need(false, field)
	}
	pr.x.halt()
	pr.x.a.Result["allowed_cents"] = pr.total
}

func milesTimes(rate int64, m Miles) amount { return cents(rate).times(int64(m), 1000) }

// code gives the claim's own code when there is one, and works it out otherwise.
func (x *asker) code(level func() string) string {
	if x.t.HCPCS != "" {
		return x.t.HCPCS
	}
	c := level()
	if c == "" {
		panic(stop{}) // nothing to bill; level already said why
	}
	return c
}

// checkCode stops a mileage or supply code, or a code for another kind of
// vehicle, from being priced as the transport.
func (x *asker) checkCode(code string) {
	kinds := map[string][]string{"ground": {"A0426", "A0427", "A0428", "A0429", "A0432", "A0433", "A0434"}, "fixed_wing": {"A0430"}, "rotary_wing": {"A0431"}}
	if !has(kinds[x.t.Vehicle], code) {
		x.refuse(fmt.Sprintf("%s is not a transport code for vehicle %s.", code, x.t.Vehicle))
	}
}

func (x *asker) medicarePrice() {
	t := x.t
	x.checkWords()
	code := x.code(x.medicareLevel)
	x.need(t.Vehicle != "", "vehicle")
	x.need(t.PickupZip != "", "pickup_zip")
	x.need(t.PatientsOnBoard > 0, "patients_on_board")
	x.need(t.CMSDataPenalty != nil, "cms_data_penalty")
	cut := x.use("medicare.rates.dialysis_cut")
	dialysis := code == param[string](cut, "code") && (has([]string{"G", "J"}, t.Origin) || has([]string{"G", "J"}, t.Destination))
	if code == param[string](cut, "code") {
		x.need(t.Origin != "", "origin")
		x.need(t.Destination != "", "destination")
	}
	if dialysis {
		x.need(t.ESRD != nil, "esrd")
	}
	x.halt()
	x.checkCode(code)

	fees := x.b.tables[param[string](x.use("medicare.rates.fee_schedule"), "table")]
	zips := x.b.tables[param[string](x.use("medicare.rates.zip_areas"), "table")]
	x.use("medicare.rates.add_ons") // the published rates include these, so they must be in force
	x.use("medicare.rates.lesser_of")
	if code == "A0432" {
		x.use("medicare.level.paramedic_intercept")
	}
	five := t.PickupZip // Medicare ignores the last four of a nine-digit ZIP Code
	if len(five) == 10 && five[5] == '-' {
		five = five[:5]
	}
	zip, ok := zips.zips[five]
	if !ok {
		x.refuse("Pickup ZIP Code " + t.PickupZip + " is not in the Texas ZIP Codes recorded here.")
	}
	if zip.From > x.q.TripDate {
		x.refuse("CMS first listed ZIP Code " + t.PickupZip + " on " + string(zip.From) + ", after this trip.")
	}
	rate, ok := fees.rates[zip.Locality+code]
	if !ok {
		x.refuse("There is no Medicare rate for " + code + ".")
	}
	x.a.Result["area"], x.a.Result["locality"] = zip.Area, zip.Locality

	base := map[string]int64{"urban": rate.Urban, "rural": rate.Rural, "super_rural": rate.SuperRural}[zip.Area]
	if t.Vehicle != "ground" && zip.Area == "super_rural" {
		base = rate.Rural // the super rural bonus is for ground trips only
	}
	if base == 0 {
		x.refuse("CMS lists no super rural rate for " + code + ".")
	}
	keepBase, keepMiles := int64(100), cents(1)
	if t.PatientsOnBoard > 1 {
		r := x.use("medicare.rates.multiple")
		if t.PatientsOnBoard == 2 {
			keepBase, keepMiles = param[int64](r, "two_base_percent"), cents(1).times(param[int64](r, "two_miles_percent"), 100)
		} else {
			keepBase, keepMiles = param[int64](r, "more_base_percent"), cents(1).times(1, int64(t.PatientsOnBoard))
		}
	}
	cutAll := cents(1)
	if dialysis && yes(t.ESRD) {
		cutAll = cutAll.times(100-param[int64](cut, "percent"), 100)
		x.say(fmt.Sprintf("Dialysis trips are paid %d percent less.", param[int64](cut, "percent")))
	}
	if yes(t.CMSDataPenalty) {
		r := x.use("medicare.rates.data_reporting_cut")
		cutAll = cutAll.times(100-param[int64](r, "percent"), 100)
		x.say("The agency is under CMS's data reporting reduction.")
	}
	// The regulation cuts "the fee schedule amount" (42 CFR 414.610(c)(8)),
	// which for a claim line is whole cents. So each line is rounded to the
	// cent first and the percentage cuts are applied to that, as payments and
	// a payer's line pricing do (world/BUGS.md 26). Without a cut the result is
	// the same as rounding once.
	scaled := func(a, by amount) amount { return cents(a.by(by).whole()).by(cutAll) }

	pr := &pricer{x: x}
	if x.neverLoaded() {
		x.use("medicare.level.death")
		if zip.Area != "urban" {
			x.person("Medicare pays this without the rural increase, and CMS does not publish that rate for a rural pickup. A person must price it.")
			panic(stop{})
		}
		pr.add(code, "1", scaled(cents(base), cents(1)))
		pr.finish()
		return
	}
	pr.add(code, "1", scaled(cents(base).times(keepBase, 100), cents(1)))
	mileCode, units := x.medicareMileage()
	mileRate, ok := fees.rates[zip.Locality+mileCode]
	if !ok {
		x.refuse("There is no Medicare rate for " + mileCode + ".")
	}
	miles := milesTimes(mileRate.Urban, units)
	if zip.Area != "urban" {
		if t.Vehicle == "ground" {
			first := min(units, Miles(param[int64](x.use("medicare.rates.rural_miles"), "first_miles")*1000))
			miles = milesTimes(mileRate.RuralFirst17, first).plus(milesTimes(mileRate.Rural, units-first))
		} else {
			miles = milesTimes(mileRate.Rural, units)
		}
	}
	pr.add(mileCode, units.String(), scaled(miles, keepMiles))
	delete(x.a.Result, "hcpcs")
	x.a.Result["note"] = "Before the patient's deductible and coinsurance and before any across-the-board federal cut (sequestration)."
	pr.finish()
}

func (x *asker) texasPrice() {
	t := x.t
	x.checkWords()
	x.texasDied()
	code := x.code(x.texasLevel)
	x.need(t.Vehicle != "", "vehicle")
	x.need(t.PatientsOnBoard > 0, "patients_on_board")
	if t.PatientsOnBoard > 1 {
		x.need(t.AllTexasMedicaid != nil, "all_patients_texas_medicaid")
	}
	x.halt()
	x.checkCode(code)
	fees := param[map[string]int64](x.use("texas_medicaid.rates.transport"), "fees_cents")
	x.use("texas_medicaid.rates.lesser_of")
	base, ok := fees[code]
	if !ok {
		x.refuse("There is no Texas Medicaid transport fee recorded for " + code + ".")
	}
	percent, share := int64(100), int64(1)
	if t.PatientsOnBoard > 1 {
		if no(t.AllTexasMedicaid) {
			x.person("The handbook divides mileage among clients who share the ambulance. It does not say how to count patients with other coverage, so a person must price this.")
			panic(stop{})
		}
		percent, share = param[int64](x.use("texas_medicaid.rates.multiple"), "base_percent"), int64(t.PatientsOnBoard)
	}
	pr := &pricer{x: x}
	pr.add(code, "1", cents(base).times(percent, 100))
	if mileCode, units := x.texasMileage(); units > 0 {
		pr.add(mileCode, units.String(), milesTimes(fees[mileCode], units).times(1, share))
	}
	if len(t.Supplies) > 0 {
		r := x.use("texas_medicaid.rates.supplies")
		fee, most := param[map[string]int64](r, "fees_cents"), param[map[string]int64](r, "most_units")
		als := has([]string{"A0426", "A0427", "A0433"}, code)
		bls := has([]string{"A0428", "A0429"}, code)
		for _, s := range sortedKeys(t.Supplies) {
			n := int64(t.Supplies[s])
			switch {
			case fee[s] == 0:
				x.refuse("There is no Texas Medicaid supply fee recorded for " + s + ".")
			case n < 1 || n > most[s]:
				x.refuse(fmt.Sprintf("%s allows at most %d per trip.", s, most[s]))
			case s == "A0382" && !bls || s == "A0398" && !als:
				x.refuse(s + " does not match the level of service " + code + ".")
			case s == "A0424" && t.Vehicle != "ground":
				x.refuse("An extra attendant is not covered on an air trip.")
			}
			pr.add(s, fmt.Sprint(n), cents(fee[s]).times(n, 1))
		}
	}
	delete(x.a.Result, "hcpcs")
	pr.finish()
}
