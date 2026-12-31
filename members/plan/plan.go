// Package plan holds the rules of an ambulance membership program: what has to be in
// order before a membership may be sold, what one costs partway through a year, who is
// a member on a day, what the membership takes off a trip, and whether the fees stand
// up to the federal test. It keeps nothing.
package plan

import (
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Program is one agency's membership program.
type Program struct {
	AgencyID   string   `json:"agency_id"`
	Name       string   `json:"name"`
	Government bool     `json:"government"` // part of a city, a county or a district, which may insure itself
	Terms      Terms    `json:"terms"`
	ApprovedOn string   `json:"approved_on"`      // the state's approval
	Contract   string   `json:"contract_sent_on"` // the enrollment contract went to the state
	Areas      []Area   `json:"areas"`
	Adverts    []Advert `json:"adverts"`
	Bonds      []Bond   `json:"bonds"`
	Periods    []Period `json:"periods"`
	ReviewedOn string   `json:"reviewed_on"` // the yearly look at the program
	TotalsSent []Total  `json:"totals_sent"`
}

// Terms are what the contract promises.
type Terms struct {
	Emergency    bool `json:"covers_emergency"`
	NonEmergency bool `json:"covers_non_emergency"`
	UninsuredOff int  `json:"uninsured_off_pct"` // taken off the charge when nobody insures the member
	TripsPerYear int  `json:"trips_per_year"`    // for each person; 0 is no limit
	WaitDays     int  `json:"wait_days"`         // days after joining before it counts
	MostPeople   int  `json:"most_people"`       // in one household; 0 is no limit
}

// Area is a place where memberships are sold.
type Area struct {
	AreaID       string `json:"area_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`           // county or town
	PermittedBy  string `json:"permitted_by"`   // the county judge or the mayor
	PermittedOn  string `json:"permitted_on"`   //
	Primary      bool   `json:"primary"`        // the agency is the one 911 sends there
	NoticeSentOn string `json:"notice_sent_on"` // when it is not: the paper to the primary agency and the state
}

// Advert is one piece of advertising, which the state gets a copy of.
type Advert struct {
	Name   string `json:"name"`
	SentOn string `json:"sent_on"`
}

// Bond covers the money taken in, or says that a government insures itself.
type Bond struct {
	Number      string `json:"number"`
	Cents       int64  `json:"cents"`
	From        string `json:"from"`
	To          string `json:"to"`
	SelfInsured bool   `json:"self_insured"`
}

// Period is one enrollment period and the year it covers.
type Period struct {
	PeriodID    string           `json:"period_id"`
	EnrollFrom  string           `json:"enroll_from"`
	EnrollTo    string           `json:"enroll_to"`
	CoverFrom   string           `json:"cover_from"`
	CoverTo     string           `json:"cover_to"`
	Prices      map[string]int64 `json:"prices_cents"`  // by kind, such as household or person, for the whole period
	DatesSentOn string           `json:"dates_sent_on"` // the state knows the dates
	ListSentOn  string           `json:"list_sent_on"`  // the list of members went to the state
}

// Total is a year whose sum went to the state.
type Total struct {
	Year   int    `json:"year"`
	SentOn string `json:"sent_on"`
}

// Person is one member.
type Person struct {
	PersonID string `json:"person_id"`
	Name     string `json:"name"` // Last, First
	DOB      string `json:"dob"`
	Medicare bool   `json:"medicare"`
	Medicaid bool   `json:"medicaid"` // may not be a member; kept so that a later change is seen
	LeftOn   string `json:"left_on,omitempty"`
}

// Membership is one household's.
type Membership struct {
	AgencyID     string   `json:"agency_id"`
	MembershipID string   `json:"membership_id"`
	PeriodID     string   `json:"period_id"`
	AreaID       string   `json:"area_id"`
	Kind         string   `json:"kind"`
	Address      string   `json:"address"`
	Phone        string   `json:"phone,omitempty"`
	People       []Person `json:"people"`
	NoMedicaid   bool     `json:"no_medicaid"` // the household says that nobody in it has Medicaid
	EnrolledOn   string   `json:"enrolled_on"`
	FeeCents     int64    `json:"fee_cents"`
	CoverFrom    string   `json:"cover_from"`
	CoverTo      string   `json:"cover_to"`
	EndedOn      string   `json:"ended_on,omitempty"`
	EndedWhy     string   `json:"ended_why,omitempty"`
}

// Paid is money for a membership; below zero when it was given back.
type Paid struct {
	On    string `json:"on"`
	Cents int64  `json:"cents"`
}

// Issue is something about the program that is not in order, or soon will not be.
type Issue struct {
	Code   string `json:"code"`
	Weight string `json:"weight"` // stop: nothing may be sold; act: somebody has to do it; know
	Text   string `json:"text"`
	By     string `json:"by,omitempty"`
	AreaID string `json:"area_id,omitempty"`
	Source string `json:"source"`
}

const (
	texas   = "25 Tex. Admin. Code 157.11(m)"
	federal = "OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245; OIG Advisory Opinion 03-11"
)

// Day is how dates are written.
const Day = "2006-01-02"

// OKDay says whether a text is a date.
func OKDay(s string) bool {
	t, err := time.Parse(Day, s)
	return err == nil && t.Year() >= 1900 && t.Year() <= 2100
}

// Add counts days on from a date.
func Add(day string, n int) string {
	t, err := time.Parse(Day, day)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(Day)
}

// Days is how many days there are from a to b, both counted.
func Days(a, b string) int {
	x, _ := time.Parse(Day, a)
	y, _ := time.Parse(Day, b)
	return int(y.Sub(x).Hours()/24) + 1
}

// Refused is something that can not be taken as it is, with a reason for a person.
type Refused string

func (r Refused) Error() string { return string(r) }

func refuse(f string, a ...any) error { return Refused(fmt.Sprintf(f, a...)) }

func text(what, s string, most int, must bool) error {
	switch {
	case must && strings.TrimSpace(s) == "":
		return refuse("%s is missing", what)
	case len(s) > most || strings.ToValidUTF8(s, "") != s || strings.ContainsRune(s, 0):
		return refuse("%s can not be used as it is", what)
	}
	return nil
}

func day(what, s string, must bool) error {
	if s == "" && !must {
		return nil
	}
	if !OKDay(s) {
		return refuse("%s must be a date such as 2027-01-04", what)
	}
	return nil
}

func first(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

const most = 100_000_000_000

// Check holds a program's own fields to what the rest relies on. It does not say that
// the program is in order; Issues does.
func (p *Program) Check() error {
	if err := first(text("agency_id", p.AgencyID, 100, true), text("name", p.Name, 200, true), day("approved_on", p.ApprovedOn, false), day("contract_sent_on", p.Contract, false), day("reviewed_on", p.ReviewedOn, false)); err != nil {
		return err
	}
	t := p.Terms
	if t.UninsuredOff < 0 || t.UninsuredOff > 100 || t.TripsPerYear < 0 || t.WaitDays < 0 || t.WaitDays > 90 || t.MostPeople < 0 {
		return refuse("the terms hold a number that can not be")
	}
	ids := map[string]bool{}
	for _, a := range p.Areas {
		if err := first(text("area_id", a.AreaID, 100, true), text("the name of an area", a.Name, 200, true), text("permitted_by", a.PermittedBy, 200, false), day("permitted_on", a.PermittedOn, false), day("notice_sent_on", a.NoticeSentOn, false)); err != nil {
			return err
		}
		if a.Kind != "county" && a.Kind != "town" {
			return refuse("area %s must be a county or a town", a.AreaID)
		}
		if ids[a.AreaID] {
			return refuse("area %s is there twice", a.AreaID)
		}
		ids[a.AreaID] = true
	}
	for _, a := range p.Adverts {
		if err := first(text("the name of an advert", a.Name, 200, true), day("sent_on", a.SentOn, false)); err != nil {
			return err
		}
	}
	for _, b := range p.Bonds {
		if err := first(text("the bond's number", b.Number, 100, !b.SelfInsured), day("the bond's first day", b.From, true), day("the bond's last day", b.To, true)); err != nil {
			return err
		}
		if b.Cents <= 0 || b.Cents > most || b.To < b.From {
			return refuse("bond %s needs an amount, and a last day after its first", b.Number)
		}
	}
	ids = map[string]bool{}
	for _, x := range p.Periods {
		if err := first(text("period_id", x.PeriodID, 100, true), day("enroll_from", x.EnrollFrom, true), day("enroll_to", x.EnrollTo, true), day("cover_from", x.CoverFrom, true), day("cover_to", x.CoverTo, true), day("dates_sent_on", x.DatesSentOn, false), day("list_sent_on", x.ListSentOn, false)); err != nil {
			return err
		}
		if ids[x.PeriodID] {
			return refuse("period %s is there twice", x.PeriodID)
		}
		ids[x.PeriodID] = true
		if x.EnrollTo < x.EnrollFrom || x.CoverTo < x.CoverFrom || x.EnrollFrom > x.CoverTo {
			return refuse("period %s ends before it begins", x.PeriodID)
		}
		if x.CoverTo > year(x.CoverFrom) {
			return refuse("period %s covers more than one year, and the state does not allow that (%s)", x.PeriodID, texas)
		}
		if len(x.Prices) == 0 {
			return refuse("period %s has no price", x.PeriodID)
		}
		for k, c := range x.Prices {
			if err := text("the kind of a price", k, 50, true); err != nil {
				return err
			}
			if c <= 0 || c > most {
				return refuse("period %s: the price for a %s must be more than nothing", x.PeriodID, k)
			}
		}
	}
	for _, t := range p.TotalsSent {
		if err := day("sent_on", t.SentOn, true); err != nil || t.Year < 2000 || t.Year > 2100 {
			return refuse("totals_sent needs a year and a date")
		}
	}
	return nil
}

// year is the last day of the year that begins on a day.
func year(from string) string {
	t, _ := time.Parse(Day, from)
	return t.AddDate(1, 0, -1).Format(Day)
}

// Period gives a period by its id, or nil.
func (p *Program) Period(id string) *Period {
	for i := range p.Periods {
		if p.Periods[i].PeriodID == id {
			return &p.Periods[i]
		}
	}
	return nil
}

// Area gives an area by its id, or nil.
func (p *Program) Area(id string) *Area {
	for i := range p.Areas {
		if p.Areas[i].AreaID == id {
			return &p.Areas[i]
		}
	}
	return nil
}

// Bonded is what the bonds of a day cover.
func (p *Program) Bonded(on string) (cents int64) {
	for _, b := range p.Bonds {
		if on >= b.From && on <= b.To && (!b.SelfInsured || p.Government) {
			cents += b.Cents
		}
	}
	return cents
}

// Issues says what stands in the way of a period, on a day. held is the money taken in
// for memberships that still run.
func (p *Program) Issues(x *Period, today string, held int64) []Issue {
	out := []Issue{}
	say := func(weight, code, by, area, f string, a ...any) {
		out = append(out, Issue{Code: code, Weight: weight, Text: fmt.Sprintf(f, a...), By: by, AreaID: area, Source: texas})
	}
	over := today > x.EnrollTo
	stop := "stop"
	if over {
		stop = "act" // nothing is sold any more, and it was not in order all the same
	}
	if p.ApprovedOn == "" || p.ApprovedOn > today {
		say(stop, "not_approved", "", "", "The state has not approved the program. Until it does, nothing may be advertised, offered or paid for.")
	} else if p.ApprovedOn > x.EnrollFrom {
		say("act", "approved_late", "", "", "The state approved the program on %s, after enrollment began on %s.", p.ApprovedOn, x.EnrollFrom)
	}
	if p.Contract == "" {
		say(stop, "contract_not_sent", "", "", "The contract that members sign has not gone to the state.")
	}
	if len(p.Areas) == 0 {
		say(stop, "no_area", "", "", "No county or town has permitted the sale.")
	}
	before := Add(x.EnrollFrom, -30)
	for _, a := range p.Areas {
		office := "the county judge"
		if a.Kind == "town" {
			office = "the mayor"
		}
		if a.PermittedOn == "" || a.PermittedBy == "" {
			say(stop, "no_permission", "", a.AreaID, "%s: %s has not permitted the sale in writing.", a.Name, office)
		} else if a.PermittedOn > today {
			say(stop, "no_permission", a.PermittedOn, a.AreaID, "%s: %s permits the sale only from %s.", a.Name, office, a.PermittedOn)
		} else if a.PermittedOn > x.EnrollFrom {
			say("act", "permitted_late", "", a.AreaID, "%s: %s permitted the sale on %s, after enrollment began on %s. Look at what was sold there before.", a.Name, office, a.PermittedOn, x.EnrollFrom)
		}
		if a.Primary {
			continue
		}
		switch {
		case a.NoticeSentOn == "" && today > before:
			say(stop, "primary_not_told", before, a.AreaID, "%s: another agency answers 911 there. It and the state should have had written notice by %s. Move the enrollment period, or leave this area out.", a.Name, before)
		case a.NoticeSentOn == "":
			say("act", "primary_not_told", before, a.AreaID, "%s: another agency answers 911 there. Send it and the state written notice by %s, and tell every member in writing.", a.Name, before)
		case a.NoticeSentOn > before:
			say(stop, "primary_told_late", before, a.AreaID, "%s: the agency that answers 911 there was told on %s, less than 30 days before enrollment.", a.Name, a.NoticeSentOn)
		}
	}
	for _, a := range p.Adverts {
		switch {
		case a.SentOn == "" && today > before:
			say(stop, "advert_not_sent", before, "", "The state should have had a copy of \"%s\" by %s. Do not use it in this period.", a.Name, before)
		case a.SentOn == "":
			say("act", "advert_not_sent", before, "", "Send the state a copy of \"%s\" by %s.", a.Name, before)
		case a.SentOn > before && a.SentOn > x.EnrollFrom:
			say("know", "advert_new", "", "", "\"%s\" went to the state on %s, during enrollment. It counts for the next period.", a.Name, a.SentOn)
		case a.SentOn > before:
			say(stop, "advert_sent_late", before, "", "\"%s\" went to the state on %s, less than 30 days before enrollment. Do not use it in this period.", a.Name, a.SentOn)
		}
	}
	bonded := p.Bonded(today)
	word := "The bond"
	if p.Government {
		word = "The bond, or the proof that the government insures itself,"
	}
	switch {
	case bonded == 0:
		say(stop, "no_bond", "", "", "%s for the money taken in is missing or does not run today.", word)
	case held > bonded:
		say(stop, "bond_too_small", "", "", "%s was taken in for memberships that still run, and the bond covers %s.", Dollars(held), Dollars(bonded))
	case held*10 > bonded*9:
		say("act", "bond_nearly_used", "", "", "%s was taken in, and the bond covers %s. Raise it before more is sold.", Dollars(held), Dollars(bonded))
	}
	for _, b := range p.Bonds {
		if today >= b.From && today <= b.To && b.To < x.CoverTo {
			say("act", "bond_ends", b.To, "", "The bond %s ends on %s, before the memberships do.", b.Number, b.To)
		}
		if b.SelfInsured && !p.Government {
			say("act", "not_a_government", "", "", "Only a government may insure itself. %s does not count.", or(b.Number, "The self-insurance"))
		}
	}
	if x.DatesSentOn == "" {
		say("act", "dates_not_sent", x.EnrollFrom, "", "Tell the state when enrollment begins and ends.")
	}
	if over && x.ListSentOn == "" {
		say("act", "list_not_sent", "", "", "Enrollment ended on %s. Send the state the list of members: name, address, day of enrollment and fee.", x.EnrollTo)
	}
	t, _ := time.Parse(Day, today)
	last := t.Year() - 1
	if began := p.began(); began > 0 && began <= last && !slices.ContainsFunc(p.TotalsSent, func(s Total) bool { return s.Year == last }) {
		say("act", "total_not_sent", "", "", "Tell the state how much was collected in %d.", last)
	}
	if began := p.began(); began > 0 && (p.ReviewedOn == "" && began < t.Year() || p.ReviewedOn != "" && year(p.ReviewedOn) < today) {
		say("act", "review", "", "", "The program has to be looked over at least once a year.")
	}
	return out
}

func (p *Program) began() (y int) {
	for _, x := range p.Periods {
		t, _ := time.Parse(Day, x.EnrollFrom)
		if y == 0 || t.Year() < y {
			y = t.Year()
		}
	}
	return y
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// Fee is the price for the days that are left, rounded down: no more than the fair
// share may be asked.
func Fee(price int64, x *Period, from string) int64 {
	if from <= x.CoverFrom {
		return price
	}
	n := new(big.Int).Mul(big.NewInt(price), big.NewInt(int64(Days(from, x.CoverTo))))
	return n.Div(n, big.NewInt(int64(Days(x.CoverFrom, x.CoverTo)))).Int64()
}

// Enroll fills in and checks a new membership. held is the money already taken in for
// memberships that still run.
func (p *Program) Enroll(m *Membership, today string, held int64) error {
	if err := first(text("membership_id", m.MembershipID, 100, true), text("address", m.Address, 300, true), text("phone", m.Phone, 40, false)); err != nil {
		return err
	}
	x := p.Period(m.PeriodID)
	if x == nil {
		return refuse("there is no enrollment period %q", m.PeriodID)
	}
	price := x.Prices[m.Kind]
	if price == 0 {
		return refuse("there is no price for a %q membership", m.Kind)
	}
	if p.Area(m.AreaID) == nil {
		return refuse("memberships are not sold in the area %q", m.AreaID)
	}
	m.EnrolledOn = or(m.EnrolledOn, today)
	if err := day("enrolled_on", m.EnrolledOn, true); err != nil {
		return err
	}
	if m.EnrolledOn > today {
		return refuse("%s has not come yet", m.EnrolledOn)
	}
	if m.EnrolledOn < x.EnrollFrom || m.EnrolledOn > x.EnrollTo {
		return refuse("enrollment runs from %s to %s", x.EnrollFrom, x.EnrollTo)
	}
	for _, i := range p.Issues(x, today, held) {
		if i.Weight == "stop" && (i.AreaID == "" || i.AreaID == m.AreaID) {
			return refuse("no membership may be sold: %s", i.Text)
		}
	}
	if len(m.People) == 0 {
		return refuse("name at least one member")
	}
	if n := p.Terms.MostPeople; m.Kind == "person" && len(m.People) > 1 || n > 0 && len(m.People) > n {
		return refuse("that is too many people for one %s membership", m.Kind)
	}
	seen := map[string]bool{}
	for i := range m.People {
		q := &m.People[i]
		if err := first(text("a member's name", q.Name, 200, true), day("a member's date of birth", q.DOB, true)); err != nil {
			return err
		}
		if q.DOB > today {
			return refuse("%s is not born yet", q.Name)
		}
		if q.Medicaid {
			return refuse("%s has Medicaid, and a membership may not be offered to people with Medicaid (%s)", q.Name, texas)
		}
		k := Key(q.Name, q.DOB)
		if seen[k] {
			return refuse("%s is named twice", q.Name)
		}
		seen[k] = true
		q.PersonID, q.LeftOn = fmt.Sprintf("%s-%d", m.MembershipID, i+1), ""
	}
	if !m.NoMedicaid {
		return refuse("ask whether anybody in the household has Medicaid, and write down that nobody does")
	}
	m.CoverFrom = max(x.CoverFrom, Add(m.EnrolledOn, p.Terms.WaitDays))
	if m.CoverFrom > x.CoverTo {
		return refuse("the year would be over before the membership counts")
	}
	m.CoverTo, m.EndedOn, m.EndedWhy = x.CoverTo, "", ""
	if m.FeeCents = Fee(price, x, m.CoverFrom); m.FeeCents == 0 {
		return refuse("no fee is left for so few days")
	}
	if b := p.Bonded(today); held+m.FeeCents > b {
		return refuse("with this fee %s would be taken in, and the bond covers %s", Dollars(held+m.FeeCents), Dollars(b))
	}
	return nil
}

// Key is a person's name and birth date as they are compared: letters only, without
// accents, middle names or suffixes.
func Key(name, dob string) string {
	last, firsts, ok := strings.Cut(name, ",")
	if !ok { // "First Middle Last"
		f := strings.Fields(name)
		if len(f) > 1 {
			for len(f) > 2 && suffix[strings.ToLower(strings.Trim(f[len(f)-1], "."))] {
				f = f[:len(f)-1]
			}
			last, firsts = f[len(f)-1], f[0]
		}
	}
	lf := strings.Fields(last)
	for len(lf) > 1 && suffix[strings.ToLower(strings.Trim(lf[len(lf)-1], "."))] {
		lf = lf[:len(lf)-1]
	}
	ff := strings.Fields(firsts)
	if len(ff) == 0 {
		ff = []string{""}
	}
	return letters(strings.Join(lf, "")) + "|" + letters(ff[0]) + "|" + dob
}

var suffix = map[string]bool{"jr": true, "sr": true, "ii": true, "iii": true, "iv": true}

var plain = strings.NewReplacer("á", "a", "à", "a", "ä", "a", "â", "a", "ã", "a", "é", "e", "è", "e", "ë", "e", "ê", "e", "í", "i", "ì", "i", "ï", "i", "î", "i", "ó", "o", "ò", "o", "ö", "o", "ô", "o", "õ", "o", "ú", "u", "ù", "u", "ü", "u", "û", "u", "ñ", "n", "ç", "c")

func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return r
		}
		return -1
	}, plain.Replace(strings.ToLower(s)))
}

// Dollars writes cents for people.
func Dollars(c int64) string {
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
