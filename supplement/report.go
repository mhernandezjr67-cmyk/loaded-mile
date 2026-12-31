package supplement

import (
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
)

// Amount is one line of the calculation.
type Amount struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Cents int64  `json:"cents"`
}

// Report is the whole result.
type Report struct {
	AgencyID   string    `json:"agency_id"`
	Name       string    `json:"name"`
	Period     Period    `json:"period"`
	Made       string    `json:"made_on"`
	Status     string    `json:"status"` // not_eligible, not_ready or ready_for_review
	StatusText string    `json:"status_words"`
	Note       string    `json:"note"`
	Charges    []Amount  `json:"charges"`
	Costs      []Amount  `json:"costs"`
	Results    []Amount  `json:"results"`
	Ratio      string    `json:"cost_to_charge_ratio"`
	Direct     string    `json:"direct_medical_percent"`
	Charity    []Charge  `json:"charity_trips"`
	Missing    []Missing `json:"still_missing"`
	Findings   []Finding `json:"findings"`
	Screen     Screen    `json:"worth_a_charity_check"`
	Deadlines  []Due     `json:"deadlines"`
	Unsure     []string  `json:"ask_the_state"`
}

// Charge is one trip in the charity care detail the state wants attached.
type Charge struct {
	TripID       string `json:"trip_id"`
	ServiceDate  string `json:"date_of_service"`
	WrittenOffOn string `json:"written_off_on"`
	ChargeCents  int64  `json:"total_charge_cents"`
	CharityCents int64  `json:"charity_cents"`
	PaidCents    int64  `json:"payments_cents"`
}

// Missing is something the whole report needs before it can go.
type Missing struct {
	What   string `json:"what"`
	Do     string `json:"do"`
	Source string `json:"source"`
}

// Screen lists uninsured trips that nobody has looked at for charity care yet.
type Screen struct {
	Trips        int      `json:"trips"`
	ChargeCents  int64    `json:"charge_cents"`
	WorthCents   int64    `json:"could_add_cents"`
	WorthWords   string   `json:"words"`
	TripIDs      []string `json:"trip_ids"`
	NoCheckTrips int      `json:"trips_without_a_coverage_check"`
}

// Due is a date to keep.
type Due struct {
	Date   string `json:"date"`
	What   string `json:"what"`
	Source string `json:"source"`
}

func dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

func rat(a, b int64) *big.Rat { return big.NewRat(a, b) }

// cents rounds half up.
func cents(r *big.Rat) int64 {
	x := new(big.Rat).Add(r, rat(1, 2))
	q, m := new(big.Int).DivMod(x.Num(), x.Denom(), new(big.Int))
	_ = m
	return q.Int64()
}

// Sums are the exact numbers the result is worked out from.
type sums struct {
	allowable, billed, charity, paid int64
	direct                           *big.Rat // share of time on direct medical care
	fmap, pool                       *int64
}

func (s sums) ratio() *big.Rat {
	if s.billed <= 0 {
		return new(big.Rat)
	}
	r := rat(s.allowable, s.billed)
	return r.Mul(r, s.direct)
}

// cost is what the free care cost, less what was paid for it. It never goes below zero.
func (s sums) cost() (full, net *big.Rat) {
	full = new(big.Rat).Mul(s.ratio(), rat(s.charity, 1))
	net = new(big.Rat).Sub(full, rat(s.paid, 1))
	if net.Sign() < 0 {
		net = new(big.Rat)
	}
	return
}

// Make works out the report.
func Make(b *Book) (*Report, error) {
	if err := b.Check(); err != nil {
		return nil, err
	}
	c := newChecker(b)
	r := &Report{AgencyID: b.Agency.AgencyID, Name: b.Agency.Name, Period: b.Period, Made: b.AsOf, Missing: []Missing{}, Charity: []Charge{}, Screen: Screen{TripIDs: []string{}},
		Note: "An estimate for people to review. Only the state decides what it pays, and this program files nothing."}
	need := func(what, do, source string) { r.Missing = append(r.Missing, Missing{what, do, source}) }

	// Charges. Every trip of the year counts once in the total, so the ratio is fair.
	free := map[string]bool{}
	byGroup := map[string]int64{}
	var s sums
	for _, t := range c.charityTrips() {
		free[t.TripID] = true
		pay := max(t.paid(""), 0)
		s.charity += t.Charity.Cents
		s.paid += pay
		r.Charity = append(r.Charity, Charge{t.TripID, t.ServiceDate, t.Charity.WrittenOffOn, t.charge(), t.Charity.Cents, pay})
	}
	for i := range b.Trips {
		t := &b.Trips[i]
		if !b.inYear(t.ServiceDate) {
			continue
		}
		v := t.charge()
		if v == 0 {
			c.add(t.TripID, "no_charge", Note, 0, "ours", "The trip has no charge. Missing charges make the ratio, and so the claim, too high.", "Enter the charge, even when nobody will pay it.")
		}
		if free[t.TripID] {
			v -= t.Charity.Cents // the rest of a partly free trip
		}
		byGroup[t.Payer] += v
	}
	labels := map[string]string{MedicaidFFS: "Medicaid, fee for service", MedicaidMCO: "Medicaid, managed care plans", Medicare: "Medicare", OtherPayer: "Other insurance", SelfPay: "Uninsured, not charity care", Indigent: "County and city indigent programs", OtherClaims: "All other trips"}
	r.Charges = append(r.Charges, Amount{"uninsured_charity", "Uninsured charity care", s.charity})
	s.billed = s.charity
	for _, g := range groups {
		r.Charges = append(r.Charges, Amount{g, labels[g], byGroup[g]})
		s.billed += byGroup[g]
	}
	r.Charges = append(r.Charges, Amount{"total_billed", "Total billed", s.billed}, Amount{"charity_payments", "Payments received for the charity care trips", s.paid})

	// Costs.
	var staff, wear, base, dropped int64
	other := map[string]int64{}
	rate := b.Indirect.Method != "actual"
	for _, x := range append(append(c.staff(), c.assets()...), c.costs()...) {
		if x.indirect && rate {
			dropped += x.cents // the rate stands for these; counting both would count them twice
			continue
		}
		switch x.kind {
		case "staff":
			staff += x.cents
		case "depreciation":
			wear += x.cents
		default:
			other[x.kind] += x.cents
		}
		if !x.wear {
			base += x.cents
		}
	}
	r.Costs = append(r.Costs, Amount{"staff", "Staff: wages, benefits, retirement and payroll tax", staff})
	names := map[string]string{"medical_supplies": "Medical supplies", "non_medical_supplies": "Other supplies", "medical_equipment": "Medical equipment under $5,000", "non_medical_equipment": "Other equipment under $5,000", "support_services": "Support services", "other": "Other costs"}
	s.allowable = staff + wear
	for _, k := range costKinds {
		r.Costs = append(r.Costs, Amount{k, names[k], other[k]})
		s.allowable += other[k]
	}
	r.Costs = append(r.Costs, Amount{"depreciation", "Depreciation", wear})
	if rate {
		v := part(base, b.Indirect.RateBps)
		r.Costs = append(r.Costs, Amount{"indirect_rate", fmt.Sprintf("Indirect costs at %s%%", percent(rat(b.Indirect.RateBps, 10000), 2)), v})
		s.allowable += v
		if b.Indirect.Document == "" {
			need("The approval letter for the indirect cost rate", "Attach it. The state wants support even when the answer is yes.", "instructions")
		}
		if b.Indirect.Method == "de_minimis" && b.Indirect.RateBps > 1000 {
			need("Permission to use a flat rate above 10%", "The state's slides name 10%. Ask before using more.", "training")
		}
	}
	reduce := int64(0)
	for _, x := range b.Reductions {
		reduce += x.Cents
		if x.Document == "" {
			c.add(x.ReductionID, "no_document", Paper, x.Cents, "instructions", "No support is attached for this reduction.", "Attach the grant or award.")
		}
	}
	r.Costs = append(r.Costs, Amount{"reductions", "Less federal money and other reductions", -reduce})
	s.allowable = max(s.allowable-reduce, 0)
	r.Costs = append(r.Costs, Amount{"total_allowable", "Total allowable costs", s.allowable})

	// Direct medical care.
	s.direct = new(big.Rat)
	if d := b.Direct; d == nil {
		need("The share of ambulance time spent on direct medical care", "Work it out from dispatch records or a time study. Without it the claim is zero.", "instructions")
	} else {
		s.direct = rat(d.DirectMinutes, d.TotalMinutes)
		r.Direct = percent(s.direct, 2) + "%"
		if machine(d.EnteredBy) || d.Definition == "" || d.Document == "" {
			need("Proof of the direct medical care share", "Record who entered it, which minutes were counted, and the dispatch or time study file.", "training")
		}
	}
	s.fmap, s.pool = b.Rates.FMAPBps, b.Rates.PoolBps
	full, net := s.cost()
	r.Ratio = s.ratio().FloatString(6)
	r.Results = append(r.Results, Amount{"charity_cost", "What the free care cost: charges times the ratio", cents(full)},
		Amount{"payments", "Less payments received for it", -s.paid}, Amount{"net_cost", "Unpaid cost of free care", cents(net)})
	if s.fmap == nil {
		need("The federal share for this year", "Enter it with its source. The program does not guess it.", "ours")
	} else {
		if b.Rates.FMAPSource == "" {
			need("The source of the federal share", "Say where the number came from.", "ours")
		}
		fed := new(big.Rat).Mul(net, rat(*s.fmap, 10000))
		r.Results = append(r.Results, Amount{"federal", fmt.Sprintf("Federal share at %s%%, before the pool is divided", percent(rat(*s.fmap, 10000), 2)), cents(fed)})
		if s.pool != nil {
			r.Results = append(r.Results, Amount{"after_pool", fmt.Sprintf("If the pool pays %s%% of each dollar", percent(rat(*s.pool, 10000), 2)), cents(new(big.Rat).Mul(fed, rat(*s.pool, 10000)))})
		}
	}
	if s.ratio().Cmp(rat(1, 1)) > 0 {
		need("An explanation of a ratio above 1", "The costs are more than every charge of the year. Check for missing charges or costs that belong elsewhere.", "ours")
	}
	b.people(need)

	// Roughly what each finding is worth, so the biggest come first.
	r.Findings = c.found
	perCharge := s.ratio()
	perCost := new(big.Rat)
	if s.billed > 0 {
		perCost.Mul(s.direct, rat(s.charity, s.billed))
	}
	trips := map[string]*Trip{}
	for i := range b.Trips {
		trips[b.Trips[i].TripID] = &b.Trips[i]
	}
	open := 0
	for i := range r.Findings {
		f := &r.Findings[i]
		if t := trips[f.About]; t != nil {
			v := new(big.Rat).Mul(perCharge, rat(f.Cents, 1))
			f.Effect = max(cents(v.Sub(v, rat(max(t.paid(""), 0), 1))), 0)
		} else {
			f.Effect = cents(new(big.Rat).Mul(perCost, rat(f.Cents, 1)))
		}
		if (f.Level == Ask || f.Level == Paper) && f.Answer == nil {
			open++
		}
	}
	order := map[string]int{Ask: 0, Paper: 1, Out: 2, Note: 3}
	sort.SliceStable(r.Findings, func(i, j int) bool {
		x, y := r.Findings[i], r.Findings[j]
		if order[x.Level] != order[y.Level] {
			return order[x.Level] < order[y.Level]
		}
		return x.Effect > y.Effect
	})

	b.screen(r, perCharge)
	r.Deadlines = Deadlines(b.Period.To)
	r.Unsure = []string{
		"Which minutes count as direct medical care. The public instructions name dispatch records but give no formula.",
		"Whether a partly discounted trip reports its full charge or only the free part. This report uses the free part and takes off every payment, which claims less.",
		"The due date. The rule says March 31, and the instructions say 180 days after September 30. Both are shown, and the earlier one is safer.",
		"Whether the 2025 instructions changed any of this. They could not be read when this was built, and the state has moved to a new filing system.",
	}
	switch {
	case !b.Agency.Governmental || !b.Agency.OwnEmployees:
		r.Status, r.StatusText = "not_eligible", "Only ambulance services run by a government with its own employees can file. A private company under contract cannot."
	case b.Agency.EligibleFrom == "":
		r.Status, r.StatusText = "not_eligible", "The state has not approved this agency yet. Costs count from the first day of the month after approval, so ask soon."
	case b.Period.From < b.Agency.EligibleFrom:
		r.Status, r.StatusText = "not_ready", "The period starts before the state's approval on "+b.Agency.EligibleFrom+". Report from that day."
	case len(r.Missing) > 0 || open > 0:
		var l []string
		if n := len(r.Missing); n > 0 {
			l = append(l, count(n, "item")+" missing for the whole report")
		}
		if open > 0 {
			l = append(l, count(open, "finding")+" waiting for a person")
		}
		r.Status, r.StatusText = "not_ready", strings.Join(l, ", ")+"."
	default:
		r.Status, r.StatusText = "ready_for_review", "Nothing is open. The preparer and the person who swears to it should read it line by line before anyone files."
	}
	return r, nil
}

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

func percent(r *big.Rat, places int) string {
	return new(big.Rat).Mul(r, rat(100, 1)).FloatString(places)
}

func (b *Book) people(need func(what, do, source string)) {
	year := toTime(b.Period.To).Year()
	trained := func(l []int) bool {
		for _, y := range l {
			if y == year || year%2 == 0 && y == year-1 {
				return true
			}
		}
		return false
	}
	switch p := b.Preparer; {
	case p.Name == "":
		need("Who fills in the report", "Name the preparer.", "rule")
	case !trained(p.Trained):
		need(fmt.Sprintf("Training for %s on the %d report", p.Name, year), "Take the state's cost report training. Odd-year training covers that year and the next. No exemptions are given.", "rule")
	}
	switch p := b.Certifier; {
	case p.Name == "":
		need("Who swears to the report", "Name an officer or another person legally responsible for the agency.", "instructions")
	case !p.Employee:
		need("An agency employee to swear to the report", p.Name+" does not work for the agency. A billing company cannot certify.", "audit")
	case year >= 2025 && !trained(p.Trained):
		need(fmt.Sprintf("Training for %s on the %d report", p.Name, year), "Starting with the 2025 report, people who certify need the training too.", "program")
	}
	if len(b.Policies) == 0 {
		need("The charity care policy", "Attach the policy that was in force.", "instructions")
	}
	for _, p := range b.Policies {
		if p.Document == "" {
			need("A copy of charity care policy "+p.PolicyID, "Attach it.", "instructions")
		}
	}
}

// screen finds uninsured trips nobody has looked at. It never calls them charity care: the patient has to meet the policy.
func (b *Book) screen(r *Report, per *big.Rat) {
	worth := new(big.Rat)
	type row struct {
		id string
		v  int64
	}
	var l []row
	for i := range b.Trips {
		t := &b.Trips[i]
		if t.Payer != SelfPay || t.Charity != nil || !b.inYear(t.ServiceDate) || t.charge() == 0 || t.paid("insurer") != 0 {
			continue
		}
		if t.Coverage == nil {
			r.Screen.NoCheckTrips++
			continue
		}
		if t.Coverage.Result != "none" || t.paid("") >= t.charge() {
			continue
		}
		v := new(big.Rat).Mul(per, rat(t.charge(), 1))
		if v.Sub(v, rat(max(t.paid(""), 0), 1)).Sign() > 0 {
			worth.Add(worth, v)
		}
		r.Screen.ChargeCents += t.charge()
		l = append(l, row{t.TripID, t.charge()})
	}
	sort.SliceStable(l, func(i, j int) bool { return l[i].v > l[j].v })
	for _, x := range l {
		r.Screen.TripIDs = append(r.Screen.TripIDs, x.id)
	}
	r.Screen.Trips, r.Screen.WorthCents = len(l), cents(worth)
	r.Screen.WorthWords = fmt.Sprintf("%s to uninsured patients were never looked at for charity care. If every one of them met the policy, the unpaid cost would grow by about %s. Offer each patient the application. Do not write anything off without one.", count(len(l), "trip"), dollars(r.Screen.WorthCents))
}

// Deadlines gives the dates for a year that ends on a September 30.
func Deadlines(end string) []Due {
	y := toTime(end).Year() + 1
	march := workday(fmt.Sprintf("%d-03-31", y))
	d := []Due{
		{addDays(end, 180), "The report, by the state's instructions: 180 days after the year ends", "instructions"},
		{addDays(march, -1), "Last day to be sure a written request for up to 30 more days arrives before the due date", "rule"},
		{march, "The report, by the state's rule: March 31, or the next working day. State holidays are not checked here. A late report gets nothing for the year", "rule"},
	}
	sort.SliceStable(d, func(i, j int) bool { return d[i].Date < d[j].Date })
	return d
}

func workday(d string) string {
	for toTime(d).Weekday() == time.Saturday || toTime(d).Weekday() == time.Sunday {
		d = addDays(d, 1)
	}
	return d
}

// Markdown is the report as a page to read.
func (r *Report) Markdown() string {
	var s strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&s, f, a...) }
	long := func(d string) string { return toTime(d).Format("January 2, 2006") }
	p("# %s: cost report for %s to %s\n\n", r.Name, long(r.Period.From), long(r.Period.To))
	p("**%s** %s\n\n", map[string]string{"not_eligible": "This agency cannot file.", "not_ready": "Not ready.", "ready_for_review": "Ready for people to review."}[r.Status], r.StatusText)
	table := func(title string, l []Amount) {
		p("## %s\n\n| | Amount |\n|---|---:|\n", title)
		for _, a := range l {
			p("| %s | %s |\n", a.Label, dollars(a.Cents))
		}
		p("\n")
	}
	table("Result", r.Results)
	p("Cost to charge ratio: %s. Time spent on direct medical care: %s. %s\n\n", r.Ratio, orNone(r.Direct), r.Note)
	if len(r.Missing) > 0 {
		p("## Needed before it can go\n\n")
		for _, m := range r.Missing {
			p("- **%s.** %s\n", m.What, m.Do)
		}
		p("\n")
	}
	p("## Dates\n\n")
	for _, d := range r.Deadlines {
		p("- **%s:** %s.\n", long(d.Date), d.What)
	}
	p("\n")
	table("Charges", r.Charges)
	table("Costs", r.Costs)
	if r.Screen.Trips+r.Screen.NoCheckTrips > 0 {
		p("## Free care nobody asked about\n\n%s\n\n", r.Screen.WorthWords)
		if r.Screen.NoCheckTrips > 0 {
			p("Another %s to patients listed as uninsured never had a search for insurance. Do that first: some may be billable.\n\n", count(r.Screen.NoCheckTrips, "trip"))
		}
	}
	for _, lv := range []struct{ level, title string }{{Ask, "Waiting for a person's answer"}, {Paper, "Counted, but the paper is missing"}, {Out, "Left out"}, {Note, "Good to know"}} {
		n := 0
		for _, f := range r.Findings {
			if f.Level != lv.level || f.Answer != nil {
				continue
			}
			if n++; n == 1 {
				p("## %s\n\n", lv.title)
			}
			if n > 25 {
				continue
			}
			p("- **%s, %s.** %s %s\n", f.About, dollars(f.Cents), f.What, f.Do)
		}
		if n > 25 {
			p("\n%d more are in the JSON report.\n", n-25)
		}
		if n > 0 {
			p("\n")
		}
	}
	n := 0
	for _, f := range r.Findings {
		if f.Answer == nil {
			continue
		}
		if n++; n == 1 {
			p("## Answered by a person\n\n")
		}
		did := "left out"
		if f.Answer.Accept {
			did = "kept in"
		}
		p("- **%s, %s, %s** by %s on %s: %s\n", f.About, strings.ReplaceAll(f.Check, "_", " "), did, f.Answer.By, long(f.Answer.On), f.Answer.Why)
	}
	if n > 0 {
		p("\n")
	}
	p("## Ask the state\n\n")
	for _, u := range r.Unsure {
		p("- %s\n", u)
	}
	return s.String()
}

func orNone(s string) string {
	if s == "" {
		return "not given"
	}
	return s
}
