package engine

import (
	"crypto/sha256"
	"encoding/base32"
	"regexp"
	"strings"
	"time"
)

func cut(s, sep string) (string, string, bool) { return strings.Cut(s, sep) }

func yes(b *bool) bool     { return b != nil && *b }
func no(b *bool) bool      { return b != nil && !*b }
func unknown(b *bool) bool { return b == nil }

func has(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(s)) {
			return true
		}
	}
	return false
}

func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

// MemberKey is a member ID without the dashes people type.
func MemberKey(id string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(id), "-", ""))
}

// ClaimID is the same for the same trip and payer every time, so a second run
// can never create a second claim. A corrected member ID does not change it. It
// is 14 characters because Office Ally's EDI Status report shows only 14.
func ClaimID(agencyID, tripID, payer string) string {
	h := sha256.Sum256([]byte(strings.Join([]string{agencyID, tripID, payer}, "\x00")))
	return "LM" + base32.StdEncoding.EncodeToString(h[:])[:12]
}

var (
	digits5   = regexp.MustCompile(`^\d{5}$`)
	digits59  = regexp.MustCompile(`^\d{5}(-?\d{4})?$`)
	digits9   = regexp.MustCompile(`^\d{9}$`)
	icd10     = regexp.MustCompile(`^[A-Z][0-9A][0-9A-Z][0-9A-Z]{0,4}$`)
	mbiFormat = regexp.MustCompile(`^[0-9][AC-HJKMNP-RT-Y][0-9AC-HJKMNP-RT-Y]\d[AC-HJKMNP-RT-Y][0-9AC-HJKMNP-RT-Y]\d[AC-HJKMNP-RT-Y]{2}\d{2}$`)
	clock     = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	taxID     = regexp.MustCompile(`^\d{2}-?\d{7}$`)
	stateCode = regexp.MustCompile(`^[A-Z]{2}$`)
)

// NPIValid checks the length and the check digit.
func NPIValid(npi string) bool {
	if len(npi) != 10 {
		return false
	}
	sum := 24 // the fixed 80840 prefix
	for i := 0; i < 10; i++ {
		c := npi[i]
		if c < '0' || c > '9' {
			return false
		}
		d := int(c - '0')
		if i%2 == 0 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

// moment joins a day and a clock time. ok is false when the time is missing.
func moment(d Date, hhmm string) (time.Time, bool) {
	if d == "" || !clock.MatchString(hhmm) {
		return time.Time{}, false
	}
	t, err := time.Parse(dayFormat+" 15:04", string(d)+" "+hhmm)
	return t, err == nil
}

// federalHoliday follows 5 U.S.C. 6103, with the usual weekend shift. Days off
// ordered by a President are not known in advance, so a real deadline can only
// be later than the one shown, never earlier.
func federalHoliday(t time.Time) bool {
	fixed := func(y int, m time.Month, day int) bool {
		h := time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
		switch h.Weekday() {
		case time.Saturday:
			h = h.AddDate(0, 0, -1)
		case time.Sunday:
			h = h.AddDate(0, 0, 1)
		}
		return h.Equal(t)
	}
	y := t.Year()
	if fixed(y, 1, 1) || fixed(y+1, 1, 1) || fixed(y, 6, 19) || fixed(y, 7, 4) || fixed(y, 11, 11) || fixed(y, 12, 25) {
		return true
	}
	nth := (t.Day()-1)/7 + 1
	switch wd := t.Weekday(); t.Month() {
	case time.January, time.February:
		return wd == time.Monday && nth == 3
	case time.May:
		return wd == time.Monday && t.Day() > 24
	case time.September:
		return wd == time.Monday && nth == 1
	case time.October:
		return wd == time.Monday && nth == 2
	case time.November:
		return wd == time.Thursday && nth == 4
	}
	return false
}

// texasHoliday says whether a day moves Texas Medicaid's deadlines. Its manual lists
// the days of 2026: the holidays on which the state's offices close, and Columbus Day
// for the mail. A holiday on a weekend is not moved to a weekday, but for July 4 on a
// Sunday, as its calendar for 2027 shows.
func texasHoliday(t time.Time) bool {
	switch t.Format("01-02") {
	case "01-01", "06-19", "07-04", "11-11", "12-24", "12-25", "12-26":
		return true
	}
	nth, wd := (t.Day()-1)/7+1, t.Weekday()
	switch t.Month() {
	case time.January, time.February:
		return wd == time.Monday && nth == 3
	case time.May:
		return wd == time.Monday && t.Day() > 24
	case time.July:
		return wd == time.Monday && t.Day() == 5
	case time.September:
		return wd == time.Monday && nth == 1
	case time.October:
		return wd == time.Monday && nth == 2
	case time.November:
		if wd == time.Friday { // the day after Thanksgiving
			return (t.Day()-2)/7+1 == 4 && t.Day() > 22
		}
		return wd == time.Thursday && nth == 4
	}
	return false
}

func nextWorkday(d Date, holiday func(time.Time) bool) Date {
	t := d.Time()
	for t.Weekday() == time.Saturday || t.Weekday() == time.Sunday || holiday(t) {
		t = t.AddDate(0, 0, 1)
	}
	return Date(t.Format(dayFormat))
}
