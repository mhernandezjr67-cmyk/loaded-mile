// Package rule holds what a city's contract says about response times, and judges calls by it.
// It reads no clock, no file and no database.
package rule

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Contract is the part about response times, as data. Every contract differs, so nothing about it is in the code.
type Contract struct {
	ContractID string `json:"contract_id"`
	Name       string `json:"name"`
	TimeZone   string `json:"time_zone"`
	From       string `json:"from"`
	Until      string `json:"until,omitempty"`

	Period  string `json:"period"`     // month or quarter
	Percent int    `json:"percent"`    // how many of 100 calls must be on time
	Clock   string `json:"clock_from"` // received, complete (address and complaint are known) or dispatched
	Round   string `json:"count_in"`   // seconds, or minutes: 10:01 counts as 11
	Cancel  string `json:"cancelled"`  // judge: late only when the limit had passed by then. leave_out
	Down    string `json:"downgraded"` // lower_unless_late: the lower limit, but not when the higher one had passed. lower
	Few     *Few   `json:"few_calls,omitempty"`

	Categories []Category `json:"categories"` // the most urgent one first
	Zones      []Zone     `json:"zones"`
	Limits     []Limit    `json:"limits"` // each line is judged by itself

	Exempt  Exempt   `json:"exemptions"`
	Damages Damages  `json:"damages"`
	Breach  []Breach `json:"breach,omitempty"`
	Due     Due      `json:"report_due"`

	Columns map[string]string `json:"columns,omitempty"` // what the city's spreadsheet calls each of our columns

	zone *time.Location
}

type Category struct {
	Code     string   `json:"code"`
	Name     string   `json:"name"`
	Dispatch []string `json:"dispatch_priorities,omitempty"` // emergency, urgent, scheduled: the same in our own dispatch
}

type Zone struct {
	ZoneID string       `json:"zone_id"`
	Name   string       `json:"name"`
	Shape  [][2]float64 `json:"shape,omitempty"` // corners as latitude and longitude, for calls that come without a zone
}

type Limit struct {
	Category string   `json:"category"`
	Zones    []string `json:"zones,omitempty"` // empty: all
	Within   string   `json:"within"`          // such as 8:59
	Never    string   `json:"never_over,omitempty"`

	within, never int
}

// Few: a line with too few calls in a period is judged by its last calls, however old.
type Few struct {
	Under   int `json:"under"`
	UseLast int `json:"use_last"`
}

type Exempt struct {
	Days     int      `json:"ask_within_days"` // of the call. 0: with the report
	Causes   []string `json:"causes"`
	NoCauses []string `json:"never_a_cause,omitempty"`
	Busy     *Busy    `json:"overload,omitempty"`
}

// Busy: so many calls at once within so many minutes are more than the contract asks for.
type Busy struct {
	Calls   int `json:"calls"`
	Minutes int `json:"minutes"`
}

// Damages is what the city may ask. Everything is whole cents.
type Damages struct {
	Steps      []Step `json:"steps,omitempty"`                  // for a line below a percentage. Only the lowest one that fits counts
	Point      int64  `json:"each_point_below_cents,omitempty"` // for each percentage point below
	PartPoint  bool   `json:"part_of_a_point_counts,omitempty"` //
	Late       int64  `json:"each_late_call_cents,omitempty"`   //
	LateMinute int64  `json:"each_minute_late_cents,omitempty"` // a part of a minute counts as one
	Over       int64  `json:"each_never_over_cents,omitempty"`  //
	OnlyMissed bool   `json:"calls_only_when_missed,omitempty"` // single calls cost only when their line missed the percentage
	Most       int64  `json:"most_in_a_period_cents,omitempty"` // 0: no end
}

type Step struct {
	Under int   `json:"under_percent"`
	Cents int64 `json:"cents"`
}

// Breach: so many missed periods of the last so many, for one line.
type Breach struct {
	Missed int `json:"missed"`
	Of     int `json:"of"`
}

// Due is when the report must be there, in the month after the period.
type Due struct {
	Day         int      `json:"day,omitempty"`
	BusinessDay int      `json:"business_day,omitempty"`
	Holidays    []string `json:"holidays,omitempty"`
}

var idText = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

// ReadLength reads 8:59 or 1:08:59 as seconds.
func ReadLength(s string) (int, error) {
	p := strings.Split(s, ":")
	if len(p) < 2 || len(p) > 3 {
		return 0, fmt.Errorf("%q is not a length such as 8:59", s)
	}
	n := 0
	for i, x := range p {
		v, err := strconv.Atoi(x)
		if err != nil || v < 0 || i > 0 && (v > 59 || len(x) != 2) {
			return 0, fmt.Errorf("%q is not a length such as 8:59", s)
		}
		n = n*60 + v
	}
	return n, nil
}

// Length writes seconds as 8:59 or 1:08:59.
func Length(n int) string {
	if n < 0 {
		return "-" + Length(-n)
	}
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, n/60%60, n%60)
	}
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

// Check fills in the usual values and refuses what contradicts itself. A call that no line covers would never be judged,
// so every category needs a limit in every zone, and only one.
func (c *Contract) Check() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("contract %s: %s", c.ContractID, fmt.Sprintf(format, a...))
	}
	set := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	set(&c.TimeZone, "America/Chicago")
	set(&c.Period, "month")
	set(&c.Clock, "received")
	set(&c.Round, "seconds")
	set(&c.Cancel, "judge")
	set(&c.Down, "lower_unless_late")
	var err error
	if c.zone, err = time.LoadLocation(c.TimeZone); err != nil {
		return bad("%s", err)
	}
	for what, x := range map[string][]string{"period": {c.Period, "month", "quarter"}, "clock_from": {c.Clock, "received", "complete", "dispatched"}, "count_in": {c.Round, "seconds", "minutes"},
		"cancelled": {c.Cancel, "judge", "leave_out"}, "downgraded": {c.Down, "lower_unless_late", "lower"}} {
		if !slices.Contains(x[1:], x[0]) {
			return bad("%s is one of: %s", what, strings.Join(x[1:], ", "))
		}
	}
	switch {
	case !idText.MatchString(c.ContractID):
		return bad("contract_id is empty or has odd letters")
	case c.Name == "":
		return bad("name the city or county")
	case c.Percent < 1 || c.Percent > 100:
		return bad("percent is 1 to 100")
	case c.Few != nil && (c.Few.Under < 1 || c.Few.UseLast < c.Few.Under):
		return bad("few_calls: use_last must be at least as many as under")
	case c.Exempt.Days < 0 || c.Exempt.Busy != nil && (c.Exempt.Busy.Calls < 2 || c.Exempt.Busy.Minutes < 1):
		return bad("exemptions: a number is too small")
	case (c.Due.Day > 0) == (c.Due.BusinessDay > 0) || c.Due.Day > 28 || c.Due.BusinessDay > 20 || c.Due.Day < 0 || c.Due.BusinessDay < 0:
		return bad("report_due needs either day (1 to 28) or business_day (1 to 20)")
	case len(c.Categories) == 0 || len(c.Zones) == 0:
		return bad("it needs categories and zones. A contract without zones has one, the whole city")
	}
	for _, d := range append([]string{c.From, c.Until}, c.Due.Holidays...) {
		if _, err := time.Parse(time.DateOnly, d); err != nil && (d != "" || d == c.From) {
			return bad("%q is not a date", d)
		}
	}
	if c.Until != "" && c.Until < c.From {
		return bad("it ends before it starts")
	}
	seen := map[string]bool{}
	for _, x := range c.Categories {
		if !idText.MatchString(x.Code) || seen["c"+x.Code] {
			return bad("category %q is empty, has odd letters or is there twice", x.Code)
		}
		seen["c"+x.Code] = true
		for _, p := range x.Dispatch {
			if !slices.Contains([]string{"emergency", "urgent", "scheduled"}, p) || seen["p"+p] {
				return bad("dispatch priority %q is not known or belongs to two categories", p)
			}
			seen["p"+p] = true
		}
	}
	for _, x := range c.Zones {
		if !idText.MatchString(x.ZoneID) || seen["z"+x.ZoneID] {
			return bad("zone %q is empty, has odd letters or is there twice", x.ZoneID)
		}
		seen["z"+x.ZoneID] = true
		if len(x.Shape) == 1 || len(x.Shape) == 2 {
			return bad("the shape of zone %s needs three corners or more", x.ZoneID)
		}
	}
	for i := range c.Limits {
		x := &c.Limits[i]
		if !seen["c"+x.Category] {
			return bad("a limit names category %q, which is not in the list", x.Category)
		}
		for _, z := range x.Zones {
			if !seen["z"+z] {
				return bad("a limit names zone %q, which is not in the list", z)
			}
		}
		if x.within, err = ReadLength(x.Within); err != nil {
			return bad("%s", err)
		}
		if x.never = 0; x.Never != "" {
			if x.never, err = ReadLength(x.Never); err != nil {
				return bad("%s", err)
			}
			if x.never < x.within {
				return bad("never_over is shorter than within for category %s", x.Category)
			}
		}
	}
	for _, k := range c.Categories {
		for _, z := range c.Zones {
			n := 0
			for i := range c.Limits {
				if c.Limits[i].covers(k.Code, z.ZoneID) {
					n++
				}
			}
			if n != 1 {
				return bad("category %s in zone %s has %d limits. It needs one", k.Code, z.ZoneID, n)
			}
		}
	}
	d := c.Damages
	for _, n := range []int64{d.Point, d.Late, d.LateMinute, d.Over, d.Most} {
		if n < 0 {
			return bad("damages are not below zero")
		}
	}
	for _, s := range d.Steps {
		if s.Under < 1 || s.Under > c.Percent || s.Cents < 0 {
			return bad("a step of the damages is for %d percent, and the contract asks for %d", s.Under, c.Percent)
		}
	}
	for _, b := range c.Breach {
		if b.Missed < 1 || b.Of < b.Missed || b.Of > 24 {
			return bad("breach: missed is at most of, and of at most 24")
		}
	}
	for k := range c.Columns {
		if !slices.Contains(Columns, k) {
			return bad("columns: %q is not one of %s", k, strings.Join(Columns, ", "))
		}
	}
	return nil
}

// Columns are the columns of a file with calls.
var Columns = []string{"call_id", "received", "complete", "dispatched", "arrived", "cancelled", "category", "changes", "zone", "unit", "carries"}

func (l *Limit) covers(category, zone string) bool {
	return l.Category == category && (len(l.Zones) == 0 || slices.Contains(l.Zones, zone))
}

func (c *Contract) Zone() *time.Location { return c.zone }

func (c *Contract) limit(category, zone string) int {
	for i := range c.Limits {
		if c.Limits[i].covers(category, zone) {
			return i
		}
	}
	return -1
}

func (c *Contract) rank(category string) int {
	return slices.IndexFunc(c.Categories, func(x Category) bool { return x.Code == category })
}

// Line names a limit for people: Life-threatening, City center: 8:59.
func (c *Contract) Line(i int) string {
	l := c.Limits[i]
	s := c.Categories[c.rank(l.Category)].Name
	if s == "" {
		s = l.Category
	}
	var zones []string
	for _, z := range c.Zones {
		if slices.Contains(l.Zones, z.ZoneID) {
			zones = append(zones, z.Name)
		}
	}
	if len(zones) > 0 {
		s += ", " + strings.Join(zones, " and ")
	}
	return s
}

// ZoneOf finds the zone a place lies in, or "".
func (c *Contract) ZoneOf(lat, lon float64) string {
	for _, z := range c.Zones {
		in := false
		for i, j := 0, len(z.Shape)-1; i < len(z.Shape); j, i = i, i+1 {
			a, b := z.Shape[i], z.Shape[j]
			if (a[0] > lat) != (b[0] > lat) && lon < (b[1]-a[1])*(lat-a[0])/(b[0]-a[0])+a[1] {
				in = !in
			}
		}
		if in {
			return z.ZoneID
		}
	}
	return ""
}

// PeriodOf is the period a moment belongs to: 2026-12, or 2026-Q4.
func (c *Contract) PeriodOf(t time.Time) string {
	t = t.In(c.zone)
	if c.Period == "quarter" {
		return fmt.Sprintf("%d-Q%d", t.Year(), (int(t.Month())+2)/3)
	}
	return t.Format("2006-01")
}

var errPeriod = errors.New("a period is a month such as 2026-12, or a quarter such as 2026-Q4, as the contract has it")

// Span gives the first moment of a period and the first one after it.
func (c *Contract) Span(period string) (from, to time.Time, err error) {
	y, q := 0, 0
	if c.Period == "quarter" {
		if n, _ := fmt.Sscanf(period, "%d-Q%d", &y, &q); n != 2 || q < 1 || q > 4 || fmt.Sprintf("%04d-Q%d", y, q) != period {
			return from, to, errPeriod
		}
		from = time.Date(y, time.Month(3*q-2), 1, 0, 0, 0, 0, c.zone)
		return from, from.AddDate(0, 3, 0), nil
	}
	from, err = time.ParseInLocation("2006-01", period, c.zone)
	if err != nil {
		return from, to, errPeriod
	}
	return from, from.AddDate(0, 1, 0), nil
}

// Before is the period n before another one.
func (c *Contract) Before(period string, n int) string {
	from, _, err := c.Span(period)
	if err != nil {
		return ""
	}
	if c.Period == "quarter" {
		n *= 3
	}
	return c.PeriodOf(from.AddDate(0, -n, 0))
}

// ReportDay is the day the report about a period must be there.
func (c *Contract) ReportDay(period string) string {
	_, to, err := c.Span(period)
	if err != nil {
		return ""
	}
	if c.Due.Day > 0 {
		return to.AddDate(0, 0, c.Due.Day-1).Format(time.DateOnly)
	}
	for n, d := 0, to; ; d = d.AddDate(0, 0, 1) {
		if w := d.Weekday(); w == time.Saturday || w == time.Sunday || slices.Contains(c.Due.Holidays, d.Format(time.DateOnly)) {
			continue
		}
		if n++; n == c.Due.BusinessDay {
			return d.Format(time.DateOnly)
		}
	}
}

// AskBy is the last day to ask for an exemption for a call.
func (c *Contract) AskBy(start time.Time) string {
	if c.Exempt.Days > 0 {
		return start.In(c.zone).AddDate(0, 0, c.Exempt.Days).Format(time.DateOnly)
	}
	return c.ReportDay(c.PeriodOf(start))
}
