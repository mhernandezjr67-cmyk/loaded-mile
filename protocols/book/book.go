// Package book holds the rules of a book of protocols: which version counts on a day, who has
// to read it by when, and which subjects the state wants written down. It knows no database.
//
// The rules: 25 Texas Administrative Code 157.11 (license of an EMS provider) and 22 Texas
// Administrative Code 169.13 (medical director).
package book

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"
)

const iso = time.DateOnly

// Kinds of document. A medical director signs the first two, somebody who manages people the rest.
var Kinds = [][2]string{{"protocol", "Treatment protocol"}, {"list", "Equipment, supplies and drugs"}, {"policy", "Policy"}, {"notice", "Notice"}}

// Medical says whether only a medical director may sign it (25 TAC 157.11(i) and (j)).
func Medical(kind string) bool { return kind == "protocol" || kind == "list" }

// Levels from the lowest.
var Levels = []string{"office", "driver", "eca", "emt", "aemt", "paramedic"}

// Version is one state of a document.
type Version struct {
	Number int
	Signed bool
	From   string // the first day it counts
}

// InForce gives the place in the list of the version that counts on a day, or -1. Where two begin on one
// day the later one counts. to is the last day of a document that was taken out, or empty.
func InForce(l []Version, to, day string) int {
	best := -1
	if to != "" && day > to {
		return best
	}
	for i, v := range l {
		if v.Signed && v.From <= day && (best < 0 || v.From > l[best].From || v.From == l[best].From && v.Number > l[best].Number) {
			best = i
		}
	}
	return best
}

// Due is the last day to have read something: some days after it was signed, after it began to
// count, or after somebody came, whichever is last.
func Due(signed, from, came string, days int) string {
	last := max(signed, from, came)
	t, err := time.Parse(iso, last)
	if err != nil {
		return last
	}
	return t.AddDate(0, 0, days).Format(iso)
}

// For says whether a document is for a level. One without levels is for everybody.
func For(levels []string, level string) bool {
	return len(levels) == 0 || slices.Contains(levels, level)
}

// Review is the day by which somebody looks at a version again.
func Review(from string, months int) string {
	t, err := time.Parse(iso, from)
	if err != nil || months == 0 {
		return ""
	}
	y, m, d := t.Date()
	last := time.Date(y, m+time.Month(months)+1, 0, 0, 0, 0, 0, time.UTC)
	return time.Date(last.Year(), last.Month(), min(d, last.Day()), 0, 0, 0, 0, time.UTC).Format(iso)
}

// Print is the fingerprint of what somebody signs or reads: the words, and the file if there is one.
func Print(text string, file []byte) string {
	h := sha256.New()
	h.Write([]byte(text))
	h.Write([]byte{0})
	h.Write(file)
	return hex.EncodeToString(h.Sum(nil))
}

// Subject is something that the state wants written down.
type Subject struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Rule string `json:"rule"`
	Kind string `json:"kind"`
}

// Subjects of 25 TAC 157.11.
var Subjects = []Subject{
	{"adult", "Treatment of adults", "157.11(c)(7)(Q)", "protocol"},
	{"child", "Treatment of children", "157.11(c)(7)(Q)", "protocol"},
	{"newborn", "Treatment of newborns", "157.11(c)(7)(Q)", "protocol"},
	{"transport", "Where to take patients", "157.11(i)", "protocol"},
	{"levels", "What each level may do", "157.11(i)", "protocol"},
	{"helpers", "Help by people who are not EMS", "157.11(i)", "protocol"},
	{"equipment", "Equipment, supplies and drugs on each vehicle", "157.11(j)(1)", "list"},
	{"mass", "Disasters and many patients", "157.11(c)(7)(W)", "policy"},
	{"ppe", "Protective equipment", "157.11(n)(27)(A)", "policy"},
	{"shots", "Vaccines for the staff", "157.11(n)(27)(B)", "policy"},
	{"infection", "Infection control", "157.11(n)(27)(C)", "policy"},
	{"exposure", "Exposure to a disease", "157.11(n)(27)(D)", "policy"},
	{"driving", "Driving", "157.11(n)(27)(E)", "policy"},
	{"officer", "How to reach the infection control officer", "157.11(n)(27)(F)", "policy"},
	{"new", "New staff: credentials, orientation, internship", "157.11(n)(27)(G)", "policy"},
	{"charts", "Charting", "157.11(n)(27)(H)", "policy"},
	{"checks", "Vehicle checks", "157.11(n)(27)(I)", "policy"},
	{"drugs", "Security and storage of drugs", "157.11(n)(27)(J), (n)(11)", "policy"},
	{"refusal", "Patients who refuse", "157.11(n)(8)", "policy"},
	{"quality", "Quality and complaints", "157.11(n)(2)", "policy"},
	{"repair", "Upkeep of vehicles and equipment", "157.11(n)(13)", "policy"},
	{"waste", "Medical waste", "157.11(n)(19)", "policy"},
	{"closing", "Going out of business", "157.11(n)(15)(G)", "policy"},
}

// Part is one document cut out of a pasted book.
type Part struct {
	Section string `json:"section"`
	Title   string `json:"title"`
	Text    string `json:"text"`
}

// Cut takes a whole book apart. Every line that begins with one # and a space starts a document. A
// number in front of the title becomes its section: "# 4.2 Chest pain".
func Cut(text string) []Part {
	out := []Part{}
	for line := range strings.Lines(strings.ReplaceAll(text, "\r\n", "\n")) {
		if t, ok := strings.CutPrefix(line, "# "); ok {
			p := Part{Title: strings.TrimSpace(t)}
			if n, rest, ok := strings.Cut(p.Title, " "); ok && strings.Trim(n, "0123456789.") == "" && strings.Trim(n, ".") != "" {
				p.Section, p.Title = strings.Trim(n, "."), strings.TrimSpace(rest)
			}
			out = append(out, p)
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].Text += line
		}
	}
	for i := range out {
		out[i].Text = strings.Trim(out[i].Text, "\n ")
	}
	return out
}

// Before sorts by section as people count: 2 before 10, and 4.2 before 4.10. What has no section comes last.
func Before(a, b, titleA, titleB string) int {
	if (a == "") != (b == "") {
		if a == "" {
			return 1
		}
		return -1
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		if c := cmp.Or(cmp.Compare(len(x[i]), len(y[i])), cmp.Compare(x[i], y[i])); c != 0 {
			return c
		}
	}
	return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(strings.ToLower(titleA), strings.ToLower(titleB)))
}
