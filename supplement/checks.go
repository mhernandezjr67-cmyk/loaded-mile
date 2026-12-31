package supplement

import (
	"fmt"
	"strings"
)

// How a finding affects the report.
const (
	Out   = "left_out"     // cannot count until the record changes
	Ask   = "needs_person" // does not count until a person answers for it
	Paper = "needs_paper"  // counts, but the report is not ready without the paper
	Note  = "note"
)

// Finding is one thing the checks saw.
type Finding struct {
	About  string  `json:"about"`
	Check  string  `json:"check"`
	Level  string  `json:"level"`
	Cents  int64   `json:"amount_cents"` // the charge or cost it is about
	Effect int64   `json:"effect_cents"` // roughly what it changes in the final cost, before the federal share
	What   string  `json:"what"`
	Do     string  `json:"do"`
	Source string  `json:"source"`
	Answer *Answer `json:"answer,omitempty"`
}

type checker struct {
	b        *Book
	found    []Finding
	answered map[string]*Answer
}

func newChecker(b *Book) *checker {
	c := &checker{b: b, answered: map[string]*Answer{}}
	for i := range b.Answers {
		a := &b.Answers[i]
		c.answered[a.About+" "+a.Check] = a // the last answer counts
	}
	return c
}

// add records a finding and says whether the item may still count.
func (c *checker) add(about, check, level string, cents int64, source, what, do string) bool {
	f := Finding{About: about, Check: check, Level: level, Cents: cents, What: what, Do: do, Source: source}
	a := c.answered[about+" "+check]
	if level == Ask || level == Paper {
		f.Answer = a
	}
	c.found = append(c.found, f)
	switch level {
	case Out:
		return false
	case Ask:
		return a != nil && a.Accept
	}
	return true
}

func (b *Book) policy(id string) *Policy {
	for i := range b.Policies {
		if b.Policies[i].PolicyID == id {
			return &b.Policies[i]
		}
	}
	return nil
}

func (t *Trip) charge() int64 {
	s := int64(0)
	for _, l := range t.Lines {
		s += l.ChargeCents
	}
	return s
}

func (t *Trip) paid(from string) int64 {
	s := int64(0)
	for _, p := range t.Payments {
		if from == "" || p.From == from {
			s += p.Cents
		}
	}
	return s
}

func (b *Book) inYear(d string) bool { return d >= b.Period.From && d <= b.Period.To }

// soft words that show software, not a person, gave the approval.
func machine(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "" || in(n, "system", "auto", "automatic", "autopilot", "software", "ai", "bot", "robot")
}

// charityTrips returns the trips whose charity care may be reported.
func (c *checker) charityTrips() []*Trip {
	b := c.b
	before, twice := map[string]bool{}, map[string]string{}
	for _, id := range b.Reported {
		before[id] = true
	}
	var out []*Trip
	for i := range b.Trips {
		t := &b.Trips[i]
		k := t.Charity
		if k == nil || k.Cents == 0 {
			continue
		}
		if k.WrittenOffOn != "" && !b.inYear(k.WrittenOffOn) {
			continue // another year's report, not a fault
		}
		ok, amt := true, k.Cents
		no := func(check, level, source, what, do string) {
			if !c.add(t.TripID, check, level, amt, source, what, do) {
				ok = false
			}
		}
		if k.WrittenOffOn == "" {
			no("not_written_off", Out, "instructions", "Charity care was approved, but the charge was never written off.", "Write it off. It then counts in the year of the write-off.")
		}
		if t.Payer != SelfPay && t.Payer != Indigent {
			no("not_uninsured", Out, "rule", "The trip is billed to "+strings.ReplaceAll(t.Payer, "_", " ")+", so the patient was not uninsured.", "Leave it out. A discount to an insured patient is not uninsured charity care.")
		}
		switch v := t.Coverage; {
		case v == nil:
			no("coverage_not_checked", Out, "rule", "Nobody looked for insurance, so nothing shows the patient was uninsured.", "Search for coverage on the trip date and keep the answer.")
		case v.Result == "active":
			no("insurance_found", Out, "rule", "The search found insurance for the trip date.", "Bill the insurance.")
		case v.Result == "unclear":
			no("coverage_unclear", Out, "rule", "The search for insurance gave no clear answer.", "Search again, or ask the patient.")
		case v.CheckedOn < t.ServiceDate:
			no("coverage_checked_early", Ask, "ours", "Insurance was looked for on "+v.CheckedOn+", before the trip.", "Search again for the trip date, or say why the old answer still holds.")
		}
		if t.paid("insurer") != 0 {
			no("insurer_paid", Out, "rule", "An insurer paid "+dollars(t.paid("insurer"))+", so the patient had other coverage.", "Leave it out, or correct the payment if it was posted to the wrong trip.")
		}
		switch p := b.policy(k.PolicyID); {
		case p == nil:
			no("no_policy", Out, "rule", "It does not name a charity care policy we have.", "Record which policy the patient met.")
		case t.ServiceDate < p.From || p.To != "" && t.ServiceDate > p.To:
			no("policy_not_in_force", Out, "training", "Policy "+p.PolicyID+" was not in force on the trip date.", "Use the policy in force that day. A policy cannot reach back.")
		}
		switch {
		case k.ApprovedOn == "" || machine(k.ApprovedBy):
			no("not_approved", Out, "rule", "No person approved the charity care.", "Have someone who may approve it look at the patient's application.")
		case k.WrittenOffOn != "" && k.ApprovedOn > k.WrittenOffOn:
			no("approved_after_write_off", Ask, "ours", "It was written off on "+k.WrittenOffOn+" and approved only on "+k.ApprovedOn+".", "Check that this was charity care from the start and not bad debt with a new name.")
		}
		if k.ApprovedOn != "" && k.Document == "" {
			no("no_application", Paper, "instructions", "The patient's application or proof of need is not on file.", "Add it. The state asks for support for every total.")
		}
		if t.BadDebtCents > 0 && k.Cents+t.BadDebtCents > t.charge() {
			no("bad_debt", Out, "rule", "The same charge is also in bad debt.", "Decide which it is. Bad debt is not charity care.")
		} else if t.BadDebtCents > 0 {
			no("part_bad_debt", Note, "rule", dollars(t.BadDebtCents)+" of this trip is bad debt and is not in the charity amount.", "Nothing to do.")
		}
		if k.Cents > t.charge() {
			no("more_than_charge", Out, "ours", fmt.Sprintf("The charity amount of %s is more than the charge of %s.", dollars(k.Cents), dollars(t.charge())), "Correct the amount.")
		}
		if e := b.Agency.EligibleFrom; e != "" && t.ServiceDate < e {
			no("before_eligible", Out, "rule", "The trip was before "+e+", the first day the state approved.", "Leave it out.")
		}
		if before[t.TripID] {
			no("reported_before", Out, "ours", "An earlier year's report already has this trip.", "Leave it out.")
		}
		key := t.PatientRef + " " + t.ServiceDate + " " + t.RunNumber
		if other := twice[key]; other != "" && t.PatientRef != "" {
			no("looks_double", Ask, "ours", "Trip "+other+" has the same patient, day and run number.", "Check whether this is one ride entered twice.")
		}
		twice[key] = t.TripID
		if ok {
			out = append(out, t)
		}
	}
	return out
}

// Words for work or property that the auditors found in ambulance reports and took out.
var notCare = []struct{ word, what string }{
	{"hazmat", "hazardous materials work"}, {"hazardous material", "hazardous materials work"}, {"inspect", "fire inspection"}, {"investigat", "fire investigation"}, {"arson", "arson investigation"},
	{"extricat", "rescue tools"}, {"suppression", "fire fighting"}, {"police", "police work"}, {"fire marshal", "fire inspection"}, {"prevention", "fire prevention"},
}
var doubtful = []string{"fenc", "sod", "parking", "sidewalk", "landscap", "paving"}

func otherWork(l ...string) string {
	s := strings.ToLower(strings.Join(l, " "))
	for _, x := range notCare {
		if strings.Contains(s, x.word) {
			return x.what
		}
	}
	return ""
}

var directRoles = []string{"paramedic", "emt"}
var indirectRoles = []string{"call_taker", "training", "quality", "safety", "billing", "cpr", "medical_director", "director", "public_information"}

// counted is one cost after its checks.
type counted struct {
	id, kind string
	cents    int64
	indirect bool
	wear     bool // depreciation or equipment: outside the base an indirect rate is applied to
}

func part(cents int64, bps int64) int64 { return (cents*bps + 5000) / 10000 }

// shareOf checks the share of something that belongs to the ambulance service.
func (c *checker) shareOf(id string, cents int64, s *int64, from, want string) (int64, bool) {
	if s == nil {
		return 0, c.add(id, "share_missing", Out, cents, "instructions", "Nothing says how much of this belongs to the ambulance service.", "Enter the share. For something used only for ambulance care it is 10000.")
	}
	if *s < 10000 && *s > 0 && from != want && want != "" || *s < 10000 && *s > 0 && from == "" {
		how := "how the share was worked out"
		if want == "time_sheets" {
			how = "daily time sheets that show the split"
		}
		return part(cents, *s), c.add(id, "share_without_proof", Ask, part(cents, *s), "training", "Only part of this is counted, and there is no record of "+how+".", "Keep "+how+", in steps of 30 minutes or less for staff.")
	}
	return part(cents, *s), true
}

func (c *checker) staff() []counted {
	var out []counted
	for _, s := range c.b.Staff {
		tax := s.TaxCents
		// An employer pays 7.65% of wages at most. Half a cent of rounding is allowed for.
		if most := (s.WagesCents*765 + 9999) / 10000; tax > most {
			c.add(s.StaffID, "payroll_tax_high", Note, tax-most, "instructions", fmt.Sprintf("Payroll tax of %s is more than 7.65%% of the wages. Only %s is counted.", dollars(tax), dollars(most)), "Check that the employee's own share is not in it.")
			tax = most
		}
		full := s.WagesCents + s.BenefitsCents + s.RetireCents + tax
		cents, ok := c.shareOf(s.StaffID, full, s.AmbulanceShare, s.ShareFrom, "time_sheets")
		if w := otherWork(s.Title, s.CostCenter); w != "" {
			ok = c.add(s.StaffID, "not_patient_care", Ask, cents, "audit", fmt.Sprintf("%q in %q looks like %s, which auditors took out of other reports.", s.Title, s.CostCenter, w), "Leave it out, or show the time spent on patient care.") && ok
		} else if strings.Contains(strings.ToLower(s.Title+" "+s.CostCenter), "fire") && s.AmbulanceShare != nil && *s.AmbulanceShare == 10000 {
			ok = c.add(s.StaffID, "also_a_firefighter", Ask, cents, "training", "The title or cost center is fire service, and all of the time is counted as ambulance work.", "Count only the ambulance time, from daily time sheets.") && ok
		}
		indirect := in(s.Role, indirectRoles...)
		if !indirect && !in(s.Role, directRoles...) {
			ok = c.add(s.StaffID, "role_unknown", Ask, cents, "instructions", fmt.Sprintf("The role %q is not one the report lists.", s.Role), "Pick a role from the list, or explain what the person does for ambulance care.") && ok
		}
		if s.FederalCents > 0 {
			take := min(s.FederalCents, cents)
			c.add(s.StaffID, "federal_money", Note, take, "instructions", dollars(take)+" was paid with federal money and is taken off.", "Nothing to do.")
			cents -= take
		}
		if s.Document == "" {
			c.add(s.StaffID, "no_document", Paper, cents, "audit", "No payroll record is attached.", "Attach the payroll line with cost center, code and job title.")
		}
		if ok {
			out = append(out, counted{s.StaffID, "staff", cents, indirect, false})
		}
	}
	return out
}

func (c *checker) assets() []counted {
	b := c.b
	var out []counted
	for _, a := range b.Assets {
		switch {
		case a.Kind == "land":
			c.add(a.AssetID, "land", Out, a.CostCents, "instructions", "Land does not wear out, so it has no depreciation.", "Leave it out.")
			continue
		case a.CostCents < 500000:
			c.add(a.AssetID, "too_small", Out, a.CostCents, "instructions", "It cost less than $5,000, so it is not depreciated.", "Enter it as a cost in the year it was bought.")
			continue
		case a.LifeYears == 0:
			c.add(a.AssetID, "no_life", Out, a.CostCents, "instructions", "It has no useful life.", "Look it up in the American Hospital Association's list of useful lives.")
			continue
		}
		life, salvage := a.LifeYears, a.SalvageCents
		if least := map[string]int{"building": 30, "automobile": 3, "light_truck": 5}[a.Kind]; life < least {
			c.add(a.AssetID, "life_too_short", Note, 0, "training", fmt.Sprintf("A life of %d years is under the least allowed. %d years is used.", life, least), "Correct the life in your records too.")
			life = least
		}
		if least := (a.CostCents + 9) / 10; a.Kind == "building" && salvage < least {
			c.add(a.AssetID, "salvage_too_low", Note, 0, "instructions", "A building keeps at least 10% of its cost as salvage value. "+dollars(least)+" is used.", "Correct it in your records too.")
			salvage = least
		}
		basis := max(a.CostCents-a.FederalCents-salvage, 0)
		end := toTime(a.InService).AddDate(life, 0, 0).Format("2006-01-02") // first day after its life
		from, to := max(a.InService, b.Period.From), min(end, addDays(b.Period.To, 1))
		if a.Removed != "" {
			to = min(to, addDays(a.Removed, 1))
		}
		if from >= to {
			continue // worn out, gone, or not bought yet
		}
		span := days(a.InService, end)
		year := (basis*days(from, to) + span/2) / span
		cents, ok := c.shareOf(a.AssetID, year, a.AmbulanceShare, a.ShareFrom, "")
		if w := otherWork(a.What, a.UsedFor); w != "" {
			ok = c.add(a.AssetID, "not_patient_care", Ask, cents, "audit", fmt.Sprintf("%q looks like %s, which auditors took out of other reports.", a.What, w), "Leave it out, or show how it serves patient care.") && ok
		} else {
			s := strings.ToLower(a.What)
			for _, w := range doubtful {
				if strings.Contains(s, w) {
					ok = c.add(a.AssetID, "doubtful_asset", Ask, cents, "audit", fmt.Sprintf("Auditors could not tell whether things like %q were needed for patient care.", a.What), "Say how the ambulance service uses it, or leave it out.") && ok
					break
				}
			}
			if strings.Contains(s, "radio") && a.AmbulanceShare != nil && *a.AmbulanceShare == 10000 {
				ok = c.add(a.AssetID, "shared_radio", Ask, cents, "audit", "A radio system is counted in full. One agency did this with a system its police and fire departments also used.", "Count only the ambulance share, or confirm nobody else uses it.") && ok
			}
		}
		if a.Document == "" {
			c.add(a.AssetID, "no_document", Paper, cents, "audit", "No purchase record or note of use is attached.", "Attach the cost, the date and what it is used for.")
		}
		if ok && cents > 0 {
			out = append(out, counted{a.AssetID, "depreciation", cents, a.Indirect, true})
		}
	}
	return out
}

func (c *checker) costs() []counted {
	var out []counted
	for _, x := range c.b.Costs {
		cents, ok := c.shareOf(x.CostID, x.Cents, x.AmbulanceShare, x.ShareFrom, "")
		if w := otherWork(x.What, x.CostCenter); w != "" {
			ok = c.add(x.CostID, "not_patient_care", Ask, cents, "audit", fmt.Sprintf("%q in %q looks like %s, which auditors took out of other reports.", x.What, x.CostCenter, w), "Leave it out, or show how it serves patient care.") && ok
		}
		if s := strings.ToLower(x.What); strings.Contains(s, "bad debt") || strings.Contains(s, "fine") && strings.Contains(s, "penalt") {
			ok = c.add(x.CostID, "not_a_care_cost", Out, cents, "ours", fmt.Sprintf("%q is not a cost of giving care.", x.What), "Leave it out.") && ok
		}
		if x.Document == "" {
			c.add(x.CostID, "no_document", Paper, cents, "instructions", "No support is attached.", "Attach the invoice or ledger page.")
		}
		if ok {
			out = append(out, counted{x.CostID, x.Kind, cents, x.Indirect, strings.HasSuffix(x.Kind, "medical_equipment")})
		}
	}
	return out
}
