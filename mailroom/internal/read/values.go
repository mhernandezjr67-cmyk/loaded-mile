package read

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const Day = "2006-01-02"

var (
	months  = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}
	numDate = regexp.MustCompile(`^(\d{1,2})[-/.](\d{1,2})[-/.](\d{4}|\d{2})$`)
	isoDate = regexp.MustCompile(`^(\d{4})[-/](\d{1,2})[-/](\d{1,2})$`)
	// DateText finds a date inside running text.
	DateText = `(?:\d{1,2}[-/]\d{1,2}[-/]\d{2,4}|\d{4}-\d{1,2}-\d{1,2}|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\.?\s+\d{1,2}(?:st|nd|rd|th)?\s*[,.]?\s*(?:[-–—.]\s*)?\d{4}|\d{1,2}\s+(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\.?,?\s+\d{4})`
	anyDate  = regexp.MustCompile(`(?i)` + DateText)
)

func month(s string) int {
	s = strings.ToLower(strings.TrimRight(s, ".,"))
	if len(s) < 3 {
		return 0
	}
	for i, m := range months {
		if strings.HasPrefix(m, s) || len(s) > 4 && edits(s, m, 1) <= 1 {
			return i + 1
		}
	}
	return 0
}

func ymd(y, m, d int) (string, bool) {
	if y < 0 {
		return "", false
	}
	if y < 100 {
		if y += 2000; y > 2040 {
			y -= 100
		}
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d || y < 1900 || y > 2060 {
		return "", false
	}
	return t.Format(Day), true
}

var digitFix = strings.NewReplacer("O", "0", "o", "0", "l", "1", "I", "1", "|", "1", "S", "5", "B", "8")

// ParseDate reads one date written any usual way.
func ParseDate(s string) (string, bool) {
	s = strings.Trim(strings.TrimSpace(s), ".,;:")
	f := strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' })
	kept := f[:0]
	for _, w := range f {
		if norm(w) != "" { // a stray dash between
			kept = append(kept, w)
		}
	}
	f = kept
	num := func(s string) int {
		n, err := strconv.Atoi(strings.TrimRight(strings.ToLower(s), "sthndr."))
		if err != nil {
			return -1 // not a number, so no date comes of it
		}
		return n
	}
	if len(f) == 1 {
		c := digitFix.Replace(f[0])
		if m := numDate.FindStringSubmatch(c); m != nil {
			return ymd(num(m[3]), num(m[1]), num(m[2]))
		}
		if m := isoDate.FindStringSubmatch(c); m != nil {
			return ymd(num(m[1]), num(m[2]), num(m[3]))
		}
		return "", false
	}
	if len(f) == 2 { // "January 2,2026" or "January2, 2026"
		for i, r := range f[0] {
			if unicode.IsDigit(r) {
				f = []string{f[0][:i], f[0][i:], f[1]}
				break
			}
		}
	}
	if len(f) != 3 {
		return "", false
	}
	if m := month(f[0]); m > 0 {
		return ymd(num(digitFix.Replace(f[2])), m, num(digitFix.Replace(f[1])))
	}
	if m := month(f[1]); m > 0 {
		return ymd(num(digitFix.Replace(f[2])), m, num(digitFix.Replace(f[0])))
	}
	return "", false
}

var moneyShape = regexp.MustCompile(`^[*]*\(?\$?[*]*(\d{1,3}(?:,\d{3})+|\d{1,7})\.(\d{2})\)?[*%#"']*$`)

// ParseMoney reads dollars into whole cents. The cents must be printed: a lost
// decimal point would otherwise turn 804.56 into 80,456 dollars.
func ParseMoney(s string) (int64, bool) {
	s = strings.ReplaceAll(strings.Trim(strings.TrimSpace(s), ":;"), " ", "")
	if len(s) > 2 && (s[0] == 'S' || s[0] == 's') {
		s = "$" + s[1:]
	}
	s = strings.TrimRight(s, ".,")
	m := moneyShape.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	if m[1][0] == '0' && len(m[1]) > 1 {
		return 0, false // "051.03" has lost its front
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", "")+m[2], 10, 64)
	return n, err == nil
}

var notNames = map[string]bool{}

func init() {
	for _, w := range strings.Fields("report signature form care request number date service care claim id member patient name insurance plan health medical records record hospital center transport ambulance ems the of for and or to from birth dob mrn sex self group policy address phone trip db pcs owes share responsibility statement account services information advantage mutual trust community certification sheet summary code amount status provider confined authorization reference rxpcn rxbin adv claim auth payer decision approved denied effective expiration units listed above below days appeal notice") {
		notNames[w] = true
	}
}

// ParseName reads "Last, First M" or "First M Last" and gives "Last, First M".
func ParseName(s string) (string, bool) {
	s = strings.Trim(strings.TrimSpace(s), ".,;:-_|")
	last, firsts, comma := strings.Cut(s, ",")
	clean := func(s string) []string {
		var out []string
		for _, w := range strings.Fields(s) {
			w = strings.Trim(w, ".,;:-_|'\"")
			if w != "" {
				out = append(out, w)
			}
		}
		return out
	}
	var a, b []string
	if comma {
		a, b = clean(last), clean(firsts)
	} else {
		all := clean(s)
		if len(all) < 2 {
			return "", false
		}
		n := len(all) - 1
		if n > 1 && suffix[strings.ToLower(all[n])] {
			n--
		}
		a, b = all[n:], all[:n]
	}
	if len(a) == 0 || len(b) == 0 || len(a)+len(b) > 5 {
		return "", false
	}
	for i, w := range append(append([]string{}, a...), b...) {
		letters := 0
		for _, r := range w {
			if unicode.IsLetter(r) {
				letters++
			} else if r != '-' && r != '\'' && r != '’' {
				return "", false
			}
		}
		if notNames[strings.ToLower(w)] || !unicode.IsUpper([]rune(w)[0]) || i == 0 && letters < 2 {
			return "", false
		}
	}
	if len([]rune(b[0])) < 2 {
		return "", false
	}
	fix := func(ws []string) string {
		for i, w := range ws {
			if len(w) > 1 && strings.ToUpper(w) == w {
				ws[i] = w[:1] + strings.ToLower(w[1:])
			}
		}
		return strings.Join(ws, " ")
	}
	return fix(a) + ", " + fix(b), true
}

var suffix = map[string]bool{"jr": true, "sr": true, "ii": true, "iii": true, "iv": true}

var (
	idShape   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9\-/]{2,24}$`)
	codeShape = regexp.MustCompile(`(?i)^A[0OQØ®D][0-9OQØ®]{3}$`)
	denyShape = regexp.MustCompile(`(?i)\b(C{1,2}[O0]|PR|[O0]A|P[I1l])\s*[-–—]?\s*([0-9OlI]{1,3})\b`)
)

// zeros undoes the slashed zero some type faces print.
var zeros = strings.NewReplacer("O", "0", "o", "0", "Q", "0", "Ø", "0", "®", "0", "D", "0")

// ParseID accepts a number with at least two digits in it.
func ParseID(s string) (string, bool) {
	s = strings.Trim(strings.TrimSpace(s), ".,;:()[]|_—*'\"")
	s = strings.NewReplacer("—", "-", "–", "-", "§", "5").Replace(s)
	if !idShape.MatchString(s) || anyDate.MatchString(s) && len(s) <= 10 && strings.Count(s, "-")+strings.Count(s, "/") == 2 {
		return "", false
	}
	if hasDate.MatchString(s) { // a label run into a date
		return "", false
	}
	n := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			n++
		}
	}
	return strings.ToUpper(s), n >= 2
}

var hasDate = regexp.MustCompile(`\d{4}-\d\d-\d\d$|\d\d[-/]\d\d[-/](?:19|20)\d\d$`)

var wordNum = map[string]int64{"zero": 0, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19,
	"twenty": 20, "thirty": 30, "forty": 40, "fourty": 40, "fifty": 50, "sixty": 60, "seventy": 70, "eighty": 80, "ninety": 90, "hundred": 100, "thousand": 1000, "million": 1000000}

func numberWord(s string) (int64, bool) {
	s = strings.ToLower(s)
	if v, ok := wordNum[s]; ok {
		return v, true
	}
	if len(s) < 4 {
		return 0, false
	}
	var hit int64
	n := 0
	for w, v := range wordNum {
		if len(w) > 3 && edits(s, w, 1) <= 1 {
			hit = v
			n++
		}
	}
	return hit, n == 1
}

// WordsToNumber reads "one thousand two hundred".
func WordsToNumber(ws []string) (int64, bool) {
	var total, part int64
	n := 0
	for _, w := range ws {
		for _, x := range strings.FieldsFunc(w, func(r rune) bool { return !unicode.IsLetter(r) }) {
			if strings.EqualFold(x, "and") || strings.EqualFold(x, "dollars") {
				continue
			}
			v, ok := numberWord(x)
			if !ok {
				return 0, false
			}
			n++
			switch {
			case v == 100:
				part = max(part, 1) * 100
			case v >= 1000:
				total += max(part, 1) * v
				part = 0
			default:
				part += v
			}
		}
	}
	return total + part, n > 0
}

// AmountInWords finds the written amount on a check, in cents.
func (p *Page) AmountInWords() (int64, []int, bool) {
	m := amountWords.FindStringIndex(p.Text)
	if m == nil {
		return 0, nil, false
	}
	at := p.span(m[0], m[1])
	if len(at) == 0 {
		return 0, nil, false
	}
	line := p.line[at[0]]
	var before []int
	for i := at[0] - 1; i >= 0 && p.line[i] == line; i-- {
		ok := true
		for _, x := range strings.FieldsFunc(p.W[i].Text, func(r rune) bool { return !unicode.IsLetter(r) }) {
			if _, num := numberWord(x); !num && !strings.EqualFold(x, "and") && !strings.EqualFold(x, "dollars") {
				ok = false
			}
		}
		if !ok || p.low[i] == "" {
			break
		}
		before = append([]int{i}, before...)
	}
	var ws []string
	for _, i := range before {
		ws = append(ws, p.W[i].Text)
	}
	d, ok := WordsToNumber(ws)
	if !ok {
		return 0, nil, false
	}
	frac := regexp.MustCompile(`(no|\d\d)\s*/`).FindStringSubmatch(strings.ToLower(p.Text[m[0]:m[1]]))
	c := 0
	if frac != nil && frac[1] != "no" {
		c, _ = strconv.Atoi(frac[1])
	}
	return d*100 + int64(c), append(before, at...), true
}

// Dollars writes cents for a person to read.
func Dollars(c int64) string {
	s := fmt.Sprintf("%d", c/100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, c%100)
}
