package rules

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Refused is a reason for a person.
type Refused string

func (r Refused) Error() string { return string(r) }

var ids = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

func words(max int, l ...string) error {
	for _, s := range l {
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return Refused("a text has letters that can not be read")
		}
		if utf8.RuneCountInString(s) > max {
			return Refused(fmt.Sprintf("a text is longer than %d letters", max))
		}
	}
	return nil
}

// Check refuses settings that can not be right.
func (s *Settings) Check() error {
	if err := words(400, s.Name, s.Address, s.Contact, s.Zone, s.PolicyFile); err != nil {
		return err
	}
	if strings.TrimSpace(s.Name) == "" {
		return Refused("the agency's name is missing")
	}
	s.Zone = cmp.Or(s.Zone, "America/Chicago")
	if _, err := time.LoadLocation(s.Zone); err != nil {
		return Refused("there is no time zone " + s.Zone)
	}
	s.OverAfter, s.PeriodDays, s.PeriodFirst = cmp.Or(s.OverAfter, 40), cmp.Or(s.PeriodDays, 7), cmp.Or(s.PeriodFirst, "2026-01-04")
	if s.PeriodDays < 7 || s.PeriodDays > 28 {
		return Refused("a work period has 7 to 28 days")
	}
	if most := 53 * s.PeriodDays / 7; s.OverAfter < 1 || s.OverAfter > most { // 212 hours in 28 days: 29 CFR 553.230
		return Refused(fmt.Sprintf("overtime has to begin after 1 to %d hours in %d days", most, s.PeriodDays))
	}
	if !isDay(s.PeriodFirst) {
		return Refused("period_first has to be a day")
	}
	s.Backfill = cmp.Or(s.Backfill, "half")
	if s.Backfill != "half" && s.Backfill != "whole" {
		return Refused("backfill has to be half or whole")
	}
	return nil
}

func moments(l ...string) error {
	for _, s := range l {
		if s != "" && !isMoment(s) {
			return Refused(fmt.Sprintf("%q is no moment. Write it as 2026-08-24T06:30", s))
		}
	}
	return nil
}

// Check refuses a mission that can not be right.
func (m *Mission) Check() error {
	if err := words(1000, m.Name, m.SMA, m.Star, m.Place, m.Work, m.Office.Name, m.Office.Email, m.Told, m.Off, m.SMAFile, m.Tasking); err != nil {
		return err
	}
	if strings.TrimSpace(m.Name) == "" {
		return Refused("the mission needs a name, such as that of the storm")
	}
	if err := moments(m.From, m.Until); err != nil {
		return err
	}
	if m.From != "" && m.Until != "" && m.Until <= m.From {
		return Refused("the assignment ends before it begins")
	}
	if m.MealCents < 0 || m.MealCents > 50000 || m.LodgingCents < 0 || m.LodgingCents > 200000 {
		return Refused("the rate for meals or hotels is not right")
	}
	if m.Patients != "" && m.Patients != "bill" && m.Patients != "not" {
		return Refused("patients has to be bill, not, or empty")
	}
	if m.Patients != "" && strings.TrimSpace(m.Told) == "" {
		return Refused("write down who said whether patients may be billed, and when")
	}
	seen := map[string]bool{}
	for _, u := range m.Units {
		if err := words(100, u.Make, u.Model, u.Code); err != nil {
			return err
		}
		if !ids.MatchString(u.ID) || seen["u/"+u.ID] {
			return Refused(fmt.Sprintf("the vehicle %q needs a short name of its own, of letters and numbers", u.ID))
		}
		seen["u/"+u.ID] = true
		if UnitWords[u.Kind] == "" {
			return Refused("a vehicle is bls, als, micu, ambus, other or rental")
		}
		if u.RateCents < 0 || u.RateCents > 1_000_000 || u.Year < 0 || u.Year > 2100 {
			return Refused("the rate or the year of " + u.ID + " is not right")
		}
	}
	for _, p := range m.People {
		if err := words(200, p.Name); err != nil {
			return err
		}
		if !ids.MatchString(p.ID) || seen["p/"+p.ID] {
			return Refused(fmt.Sprintf("the person %q needs an ID of their own, of letters and numbers", p.ID))
		}
		seen["p/"+p.ID] = true
		if strings.TrimSpace(p.Name) == "" {
			return Refused("the name of " + p.ID + " is missing")
		}
		if RoleWords[p.Role] == "" {
			return Refused("say what " + p.Name + " does there")
		}
		if !slices.Contains([]string{"hourly", "salary", "volunteer", "clinician"}, p.Pay) {
			return Refused("the pay of " + p.Name + " has to be hourly, salary, volunteer or clinician")
		}
		if p.HourlyCents < 0 || p.HourlyCents > 100_000 || p.SalaryCents < 0 || p.SalaryCents > 100_000_000 || p.Fringe < 0 || p.Fringe > 20000 || p.FringeOver < 0 || p.FringeOver > 20000 {
			return Refused("the pay or the benefits of " + p.Name + " are not right")
		}
		if err := moments(p.From, p.Until); err != nil {
			return err
		}
		if p.From == "" {
			return Refused("write down when " + p.Name + " was called out")
		}
		if p.Until != "" && p.Until <= p.From {
			return Refused(p.Name + " can not be home before the call")
		}
	}
	return nil
}

// Check refuses a receipt that can not be read. What is only missing is told on its line.
func (r *Receipt) Check() error {
	if err := words(1000, r.Vendor, r.Place, r.Items, r.Why, r.Room, r.File, r.Agreement, r.Unit, r.Insurer, r.By); err != nil {
		return err
	}
	if KindWords[r.Kind] == "" {
		return Refused("say what the receipt is for")
	}
	if r.Cents < 0 || r.Cents > 100_000_000 || r.LessCents < 0 || r.NightCents < 0 || r.Deduct < 0 {
		return Refused("an amount can not be below zero or in the millions")
	}
	if r.Day != "" && !isDay(r.Day) || r.Until != "" && !isDay(r.Until) {
		return Refused("write days as 2026-08-24")
	}
	if len(r.People) > 200 {
		return Refused("too many people on one receipt")
	}
	return words(100, r.People...)
}

func (v *Drive) Check() error {
	if err := words(400, v.Person, v.From, v.To, v.Map); err != nil {
		return err
	}
	if !isDay(v.Day) || v.Miles <= 0 || v.Miles > 50000 {
		return Refused("a drive needs its day and its miles")
	}
	return nil
}

func (h *Home) Check() error {
	if !isDay(h.Day) || h.Minutes < 0 || h.Minutes > 24*60 {
		return Refused("hours at home need a day and 0 to 24 hours")
	}
	return words(100, h.Person)
}

func (f *Backfill) Check() error {
	if err := words(200, f.For, f.Name, f.File); err != nil {
		return err
	}
	if strings.TrimSpace(f.Name) == "" || !isDay(f.Day) {
		return Refused("a backfill needs who worked, and the day")
	}
	if f.Minutes <= 0 || f.Minutes > 24*60 || f.Over < 0 || f.Over > f.Minutes || f.HourlyCents < 0 || f.HourlyCents > 100_000 || f.Fringe < 0 || f.Fringe > 20000 {
		return Refused("the hours or the rate of the backfill are not right")
	}
	return nil
}

func (s *Stub) Check() error {
	if !isDay(s.From) || !isDay(s.Until) || s.Until < s.From || days(s.From, s.Until) > 62 {
		return Refused("a pay stub needs its first and its last day")
	}
	return words(200, s.Person, s.File)
}
