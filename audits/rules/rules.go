// Package rules is the table of days, amounts and rates that audits run on, each
// with where it was read.
package rules

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"time"
)

//go:embed rules.json
var file []byte

// Rule is one line of the table.
type Rule struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Text        string `json:"text,omitempty"`
	Days        int    `json:"days,omitempty"`
	ToDays      int    `json:"to_days,omitempty"`
	ReceiptDays int    `json:"receipt_days,omitempty"`
	DecideDays  int    `json:"decide_days,omitempty"`
	Count       int    `json:"count,omitempty"`
	Years       int    `json:"years,omitempty"`
	Level       int    `json:"level,omitempty"`
	Source      string `json:"source"`
	URL         string `json:"url,omitempty"`
}

// Lowest is the least that must be in dispute, by the day of the request.
type Lowest struct {
	From       string `json:"from"`
	To         string `json:"to"`
	ALJCents   int64  `json:"alj_cents"`
	CourtCents int64  `json:"court_cents"`
	Source     string `json:"source"`
}

// Rate is Medicare's interest for one quarter, in percent a year.
type Rate struct {
	From   string  `json:"from"`
	To     string  `json:"to,omitempty"`
	Rate   float64 `json:"rate"`
	Source string  `json:"source"`
}

// Table is the whole file.
type Table struct {
	CheckedOn string   `json:"checked_on"`
	Rules     []Rule   `json:"rules"`
	Lowest    []Lowest `json:"lowest"`
	Interest  []Rate   `json:"interest"`
}

// All is the table as it was built in.
var All = func() Table {
	var t Table
	if err := json.Unmarshal(file, &t); err != nil {
		panic("rules.json: " + err.Error())
	}
	for _, r := range t.Rules {
		if byID[r.ID] != nil {
			panic("rules.json: " + r.ID + " is there twice")
		}
		byID[r.ID] = &r
	}
	return t
}()

var byID = map[string]*Rule{}

// Get gives a rule that has to exist.
func Get(id string) *Rule {
	r := byID[id]
	if r == nil {
		panic("there is no rule " + id)
	}
	return r
}

// Reviewer gives the rule for whoever is looking, or nil.
func Reviewer(kind string) *Rule { return byID["reviewer."+kind] }

// Least is what must be in dispute for a request made on a day. known is false for a
// year whose amounts are not in the table; the latest ones are given then.
func Least(level, day string) (cents int64, source string, known bool) {
	pick := func(l Lowest) int64 {
		if level == "court" {
			return l.CourtCents
		}
		return l.ALJCents
	}
	for _, l := range All.Lowest {
		if day >= l.From && day <= l.To {
			return pick(l), l.Source, true
		}
	}
	l := All.Lowest[len(All.Lowest)-1]
	return pick(l), l.Source, false
}

// InterestOn is the rate for a demand of that day. known is false after the last
// quarter in the table, or before the first; the nearest one is given then.
func InterestOn(day string) (r Rate, known bool) {
	r = All.Interest[0]
	for _, x := range All.Interest {
		if x.From <= day {
			r, known = x, x.To == "" || day <= x.To
		}
	}
	return r, known
}

// Day is how dates are written.
const Day = "2006-01-02"

// Parse reads a date, and refuses anything else.
func Parse(s string) (time.Time, error) {
	t, err := time.Parse(Day, s)
	if err != nil || t.Year() < 1950 || t.Year() > 2100 {
		return t, fmt.Errorf("%q is not a date like 2027-01-04", s)
	}
	return t, nil
}

// Add counts days on from a date that is known to be one.
func Add(day string, n int) string {
	t, err := time.Parse(Day, day)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(Day)
}

// Between is how many days b is after a.
func Between(a, b string) int {
	x, _ := time.Parse(Day, a)
	y, _ := time.Parse(Day, b)
	return int(y.Sub(x).Hours() / 24)
}
