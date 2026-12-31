package desk

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"loadedmile/calls/books"
)

// Fact is one answer of a caller, held against the books. The answer itself is never kept.
type Fact struct {
	What string `json:"what"`
	Good bool   `json:"good"`
}

// Facts a caller can give, in the order to ask for them.
var Facts = []struct {
	ID   string `json:"id"`
	Ask  string `json:"ask"`
	Hint string `json:"hint"`
}{
	{"name", "What is the patient's full name?", "First and last name"},
	{"born", "What is the birth date?", "Such as 7/4/1962"},
	{"street", "What is the address?", "House number and street"},
	{"zip", "What is the ZIP code?", "Five digits"},
	{"phone", "Which phone number do we have for you?", "All ten digits, or the last four"},
	{"day", "On which day was the ride?", "Such as 12/30/2026"},
	{"member", "What is the number on the insurance card?", "All of it, or the last four"},
	{"number", "Is there a number on the letter?", "The trip, the claim, or the code on the bill"},
}

// Words makes two ways to write a name the same: no accents, no marks, small letters.
func Words(s string) []string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Mn, r) || r == '\'' || r == '’' || r == '.':
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return unicode.ToLower(r)
		}
		return ' '
	}, norm.NFD.String(s))
	return strings.Fields(s)
}

// near says whether two words are the same, or one letter apart in a longer word. The desk types what it hears.
func near(a, b string) bool {
	if a == b {
		return true
	}
	x, y := []rune(a), []rune(b)
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(x) < 5 || len(y)-len(x) > 1 {
		return false
	}
	i := 0
	for i < len(x) && x[i] == y[i] {
		i++
	}
	if len(x) == len(y) {
		return string(x[i+1:]) == string(y[i+1:]) || i+2 <= len(x) && x[i] == y[i+1] && x[i+1] == y[i] && string(x[i+2:]) == string(y[i+2:])
	}
	return string(x[i:]) == string(y[i+1:])
}

// SameName takes a name in any order, with or without a middle name. Every word of the last name and the first name
// in the books has to be there. endings such as Jr do not count.
func SameName(said, last, first string) bool {
	ends := []string{"jr", "sr", "ii", "iii", "iv", "mr", "mrs", "ms", "dr"}
	drop := func(w []string) []string {
		return slices.DeleteFunc(w, func(x string) bool { return slices.Contains(ends, x) })
	}
	have := drop(Words(said))
	want := append(drop(Words(last)), drop(Words(first))[:min(1, len(drop(Words(first))))]...)
	if len(want) < 2 {
		return false
	}
	for _, w := range want {
		i := slices.IndexFunc(have, func(x string) bool { return near(x, w) })
		if i < 0 {
			return false
		}
		have = slices.Delete(have, i, i+1)
	}
	return true
}

// Kin says whether one word of a name is the last name. It finds Beatrice Galindo when the caller says Beatriz Galindo.
func Kin(said, last string) bool {
	have := Words(said)
	for _, w := range Words(last) {
		if len(w) > 2 && slices.ContainsFunc(have, func(x string) bool { return near(x, w) }) {
			return true
		}
	}
	return false
}

// Date reads a day as people say it: 4/9/1951, 4-9-51, 1951-04-09, 04091951, April 9 1951. Two digits of a year mean the last hundred years.
func Date(s, today string) string {
	s = strings.Join(strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool { return r == ' ' || r == ',' }), " ")
	now, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return ""
	}
	for _, f := range []string{time.DateOnly, "1/2/2006", "1-2-2006", "1.2.2006", "01022006", "January 2 2006", "Jan 2 2006", "1/2/06", "1-2-06", "010206"} {
		t, err := time.Parse(f, s)
		if err != nil {
			continue
		}
		if !strings.Contains(f, "2006") {
			for t.After(now) {
				t = t.AddDate(-100, 0, 0)
			}
			for now.Year()-t.Year() > 100 {
				t = t.AddDate(100, 0, 0)
			}
		}
		if t.Year() < 1900 || t.After(now.AddDate(1, 0, 0)) {
			return ""
		}
		return t.Format(time.DateOnly)
	}
	return ""
}

func plain(s string) string { return strings.ToUpper(strings.Join(Words(s), "")) }

// ends says whether an answer is the whole number or its last four signs.
func ends(said, have string) bool {
	return len(said) == 4 && strings.HasSuffix(have, said) && len(have) > 4 || said == have && len(said) > 4
}

var streets = map[string]string{"st": "street", "str": "street", "ave": "avenue", "av": "avenue", "rd": "road", "dr": "drive", "ln": "lane", "blvd": "boulevard", "ct": "court", "cir": "circle", "pl": "place", "hwy": "highway", "pkwy": "parkway", "trl": "trail", "n": "north", "s": "south", "e": "east", "w": "west"}

func street(s string) []string {
	w := Words(s)
	for i, x := range w {
		if y := streets[x]; y != "" {
			w[i] = y
		}
	}
	return w
}

// sameStreet wants the house number exactly and the first word of the street as heard.
func sameStreet(said, have string) bool {
	a, b := street(said), street(have)
	if len(a) < 2 || len(b) < 2 || a[0] != b[0] {
		return false
	}
	return near(a[1], b[1])
}

// Hold holds one answer against the books.
func Hold(p *books.Person, what, said, today string) bool {
	switch what {
	case "name":
		return SameName(said, p.Last, p.First)
	case "born":
		d := Date(said, today)
		return d != "" && d == p.Born
	case "street":
		return sameStreet(said, p.Street)
	case "zip":
		d := books.Digits(said)
		return len(d) >= 5 && len(p.Zip) >= 5 && d[:5] == p.Zip[:5]
	case "phone":
		d := books.Digits(said)
		return slices.ContainsFunc(p.Phones, func(x string) bool { return len(x) == 10 && ends(d, x) })
	case "member":
		return slices.ContainsFunc(p.Members, func(x string) bool { return ends(plain(said), plain(x)) })
	case "day":
		d := Date(said, today)
		return d != "" && slices.ContainsFunc(p.Trips, func(t books.Trip) bool { return t.Day == d })
	case "number":
		n := plain(said)
		return len(n) > 5 && slices.ContainsFunc(p.Trips, func(t books.Trip) bool {
			return n == plain(t.TripID) || n == plain(t.ClaimID) || t.Bill != nil && t.Bill.Code != "" && n == plain(t.Bill.Code) ||
				slices.ContainsFunc(t.Claims, func(c books.Sent) bool { return n == plain(c.FilingID) })
		})
	}
	return false
}

// Tries is how many wrong answers end the questions. More would be guessing.
const Tries = 3

// Passed says whether the answers are enough: the name, the birth date and one more, with fewer than three wrong ones.
// The number on the letter is no secret of the patient's own, but somebody has to hold the letter, so it counts.
func Passed(facts []Fact) bool {
	good, bad := map[string]bool{}, 0
	for _, f := range facts {
		if f.Good {
			good[f.What] = true
		} else {
			bad++
		}
	}
	return bad < Tries && good["name"] && good["born"] && len(good) >= 3
}
