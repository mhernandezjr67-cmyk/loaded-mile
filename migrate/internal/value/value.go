// Package value reads dates, money and the like the way old systems write them.
// It never guesses: what it can not read for certain comes back as an error.
package value

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ErrRead is a value that is there but can not be read.
var ErrRead = errors.New("cannot be read")

// Blank words mean "nothing here".
func Blank(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "null", "(null)", "n/a", "na", "none", "nil", "-", "--", "#n/a", "unknown", "not recorded":
		return true
	}
	return false
}

// Order says how a column writes 3/4/2026.
type Order string

const (
	MonthFirst Order = "month_first"
	DayFirst   Order = "day_first"
)

var numeric = regexp.MustCompile(`^(\d{1,4})[/.\-](\d{1,2})[/.\-](\d{1,4})$`)

// Date returns YYYY-MM-DD, and the time of day when there is one. A year with two
// digits is read as the latest one that is not after today.
func Date(s string, o Order, today string) (date, clock string, err error) {
	s = strings.TrimSpace(s)
	if Blank(s) {
		return "", "", nil
	}
	d, rest := s, ""
	if len(s) > 10 && s[10] == 'T' {
		d, rest = s[:10], s[11:]
	} else if i := strings.IndexByte(s, ' '); i > 0 && (strings.ContainsAny(s[:i], "/-.") || i == 8) && s[0] >= '0' && s[0] <= '9' {
		d, rest = s[:i], strings.TrimSpace(s[i+1:])
	}
	if rest != "" {
		if clock, err = Clock(rest); err != nil {
			return "", "", ErrRead
		}
	}
	var y, m, day int
	if g := numeric.FindStringSubmatch(d); g != nil {
		a, _ := strconv.Atoi(g[1])
		b, _ := strconv.Atoi(g[2])
		c, _ := strconv.Atoi(g[3])
		switch {
		case len(g[1]) == 4:
			y, m, day = a, b, c
		case len(g[1]) == 3 || len(g[3]) == 3 || len(g[3]) == 1:
			return "", "", ErrRead
		default:
			y, m, day = c, a, b
			if o == DayFirst {
				m, day = b, a
			}
			if len(g[3]) == 2 {
				y = century(c, m, day, today)
			}
		}
	} else if len(d) == 8 && digits(d) {
		y, _ = strconv.Atoi(d[:4])
		m, _ = strconv.Atoi(d[4:6])
		day, _ = strconv.Atoi(d[6:])
		if y < 1880 || y > 2100 { // MMDDYYYY
			m, _ = strconv.Atoi(d[:2])
			day, _ = strconv.Atoi(d[2:4])
			y, _ = strconv.Atoi(d[4:])
		}
	} else {
		x := strings.Join(strings.Fields(strings.ReplaceAll(s, ",", " ")), " ")
		x = strings.ReplaceAll(x, ".", "")
		for _, f := range []string{"Jan 2 2006", "January 2 2006", "2 Jan 2006", "2 January 2006", "02-Jan-2006", "2-Jan-2006", "2-Jan-06", "Jan-02-2006", "Mon Jan 2 2006", "Monday January 2 2006"} {
			if t, e := time.Parse(f, x); e == nil {
				if strings.HasSuffix(f, "-06") {
					t = time.Date(century(t.Year()%100, int(t.Month()), t.Day(), today), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
				}
				return t.Format("2006-01-02"), "", nil
			}
		}
		return "", "", ErrRead
	}
	t := time.Date(y, time.Month(m), day, 0, 0, 0, 0, time.UTC)
	if y == 1 || y == 1899 || y == 1900 && m == 1 && day == 1 || y == 9999 {
		return "", "", nil // the usual stand-ins for "no date"
	}
	if y < 1880 || y > 2100 || int(t.Month()) != m || t.Day() != day {
		return "", "", ErrRead
	}
	return t.Format("2006-01-02"), clock, nil
}

func century(yy, m, d int, today string) int {
	n, _ := strconv.Atoi(today[:4])
	y := n/100*100 + yy
	if time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Format("2006-01-02") > today {
		y -= 100
	}
	return y
}

// Order2 looks at a whole column. sure is false when nothing in it settles
// whether the month or the day comes first. mixed is true when it holds both.
func Order2(vals []string) (o Order, sure, mixed bool) {
	first, second := false, false
	numbers := false
	for _, s := range vals {
		s = strings.TrimSpace(s)
		if i := strings.IndexByte(s, ' '); i > 0 {
			s = s[:i]
		}
		g := numeric.FindStringSubmatch(s)
		if g == nil || len(g[1]) > 2 {
			continue
		}
		numbers = true
		a, _ := strconv.Atoi(g[1])
		b, _ := strconv.Atoi(g[2])
		first = first || a > 12 && b <= 12
		second = second || b > 12 && a <= 12
	}
	switch {
	case first && second:
		return MonthFirst, false, true
	case first:
		return DayFirst, true, false
	}
	return MonthFirst, second || !numbers, false
}

// Clock returns HH:MM.
func Clock(s string) (string, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if Blank(s) {
		return "", nil
	}
	if i := strings.IndexAny(s, "+Z"); i > 0 {
		s = s[:i]
	}
	if len(s) > 6 && s[len(s)-6] == '-' {
		s = s[:len(s)-6]
	}
	if i := strings.IndexByte(s, '.'); i > 0 {
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		s = s[:i] + s[j:]
	}
	s = strings.ReplaceAll(s, " ", "")
	if len(s) == 4 && digits(s) {
		s = s[:2] + ":" + s[2:]
	}
	for _, f := range []string{"15:04", "15:04:05", "3:04PM", "3:04:05PM"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.Format("15:04"), nil
		}
	}
	return "", ErrRead
}

var signs = strings.NewReplacer("$", "", " ", "", "\u00a0", "", "USD", "", "\u2212", "-")

// Cents reads money exactly. It never goes through a floating point number.
func Cents(s string) (int64, error) {
	x := strings.TrimSpace(s)
	if Blank(x) {
		return 0, nil
	}
	neg := false
	flip := func() bool {
		if neg {
			return false
		}
		neg = true
		return true
	}
	if strings.HasPrefix(x, "(") && strings.HasSuffix(x, ")") {
		x = x[1 : len(x)-1]
		neg = true
	}
	u := strings.ToUpper(x)
	switch {
	case strings.HasSuffix(u, "CR"):
		if !flip() {
			return 0, ErrRead
		}
		x = x[:len(x)-2]
	case strings.HasSuffix(u, "DR"):
		x = x[:len(x)-2]
	}
	if strings.ContainsFunc(x, func(r rune) bool { return r == '$' || r == ' ' || r == 'U' || r > 127 }) {
		x = signs.Replace(x)
	}
	if strings.HasPrefix(x, "-") {
		if !flip() {
			return 0, ErrRead
		}
		x = x[1:]
	} else if strings.HasSuffix(x, "-") {
		if !flip() {
			return 0, ErrRead
		}
		x = x[:len(x)-1]
	} else {
		x = strings.TrimPrefix(x, "+")
	}
	if strings.HasPrefix(x, "(") && strings.HasSuffix(x, ")") && !neg { // $(12.00)
		neg, x = true, x[1:len(x)-1]
	}
	whole, frac, _ := strings.Cut(x, ".")
	if strings.Contains(whole, ",") {
		g := strings.Split(whole, ",")
		for i, p := range g {
			if i > 0 && len(p) != 3 || i == 0 && (len(p) == 0 || len(p) > 3) {
				return 0, ErrRead
			}
		}
		whole = strings.Join(g, "")
	}
	if whole == "" && frac == "" {
		return 0, ErrRead
	}
	if whole != "" && !digits(whole) || frac != "" && !digits(frac) || len(whole) > 12 {
		return 0, ErrRead
	}
	f := strings.TrimRight(frac, "0")
	if len(f) > 2 {
		return 0, ErrRead // part of a cent: somebody has to say what it means
	}
	n, err := strconv.ParseInt("0"+whole+(f + "00")[:2], 10, 64)
	if err != nil {
		return 0, ErrRead
	}
	if neg {
		n = -n
	}
	return n, nil
}

// Money writes cents as $1,234.56.
func Money(c int64) string {
	s := ""
	if c < 0 {
		s, c = "-", -c
	}
	w := strconv.FormatInt(c/100, 10)
	for i := len(w) - 3; i > 0; i -= 3 {
		w = w[:i] + "," + w[i:]
	}
	return s + "$" + w + "." + string('0'+byte(c%100/10)) + string('0'+byte(c%10))
}

// Tenths reads miles and units as whole tenths. More digits are rounded, the
// original text is kept beside it.
func Tenths(s string) (int64, error) {
	x := strings.TrimSpace(strings.ToLower(s))
	if Blank(x) {
		return 0, nil
	}
	x = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(x, "miles"), "mi"), "mi."))
	f, err := strconv.ParseFloat(strings.ReplaceAll(x, ",", ""), 64)
	if err != nil || f < 0 || f > 100000 {
		return 0, ErrRead
	}
	return int64(f*10 + 0.5 + 1e-9), nil
}

var science = regexp.MustCompile(`^\d(\.\d+)?[eE]\+?\d+$`)

// ID keeps an old number exactly, apart from the ways spreadsheets spoil it.
func ID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if Blank(s) {
		return "", nil
	}
	if strings.HasPrefix(s, `="`) && strings.HasSuffix(s, `"`) && len(s) > 3 {
		s = s[2 : len(s)-1]
	}
	s = strings.TrimPrefix(s, "'")
	if science.MatchString(s) {
		return s, ErrRead // Excel threw digits away
	}
	if a, ok := strings.CutSuffix(s, ".0"); ok && digits(a) {
		s = a
	}
	return s, nil
}

// Name tidies spaces only. Capitals and accents stay as the old system had them.
func Name(s string) string {
	if Blank(s) && !strings.EqualFold(strings.TrimSpace(s), "none") && !strings.EqualFold(strings.TrimSpace(s), "na") {
		return ""
	}
	return strings.Join(strings.Fields(s), " ")
}

var suffixes = map[string]string{"jr": "JR", "sr": "SR", "ii": "II", "iii": "III", "iv": "IV", "v": "V"}

// Split takes "Last, First Middle" or "First Middle Last" apart. ok is false when
// it can not tell.
func Split(full string) (last, first, middle, suffix string, ok bool) {
	full = Name(full)
	if full == "" {
		return "", "", "", "", true
	}
	cut := func(w []string) []string {
		if n := len(w); n > 1 {
			if x, y := suffixes[strings.ToLower(strings.Trim(w[n-1], "."))]; y {
				suffix = x
				return w[:n-1]
			}
		}
		return w
	}
	if a, b, c := strings.Cut(full, ","); c {
		la := cut(strings.Fields(a))
		fi := strings.Fields(strings.ReplaceAll(b, ",", " "))
		fi = cut(fi)
		if len(la) == 0 || len(fi) == 0 {
			return "", "", "", "", false
		}
		return strings.Join(la, " "), fi[0], strings.Join(fi[1:], " "), suffix, true
	}
	w := cut(strings.Fields(full))
	switch len(w) {
	case 2:
		return w[1], w[0], "", suffix, true
	case 3:
		if len(strings.Trim(w[1], ".")) == 1 {
			return w[2], w[0], strings.Trim(w[1], "."), suffix, true
		}
	}
	return "", "", "", "", false
}

// Suffix reads Jr, Sr, III.
func Suffix(s string) string {
	s = strings.ToLower(strings.Trim(strings.TrimSpace(s), "."))
	if x, ok := suffixes[s]; ok {
		return x
	}
	return strings.ToUpper(s)
}

// Sex returns F, M, U or nothing.
func Sex(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "f", "female", "fem", "woman", "w":
		return "F", nil
	case "m", "male", "man":
		return "M", nil
	case "u", "unk", "x", "o", "other", "nonbinary", "non-binary", "not known", "unspecified", "undetermined":
		return "U", nil
	}
	if Blank(s) {
		return "", nil
	}
	return "", ErrRead
}

var states = map[string]string{"alabama": "AL", "alaska": "AK", "arizona": "AZ", "arkansas": "AR", "california": "CA", "colorado": "CO", "connecticut": "CT", "delaware": "DE", "district of columbia": "DC", "florida": "FL", "georgia": "GA", "hawaii": "HI", "idaho": "ID", "illinois": "IL", "indiana": "IN", "iowa": "IA", "kansas": "KS", "kentucky": "KY", "louisiana": "LA", "maine": "ME", "maryland": "MD", "massachusetts": "MA", "michigan": "MI", "minnesota": "MN", "mississippi": "MS", "missouri": "MO", "montana": "MT", "nebraska": "NE", "nevada": "NV", "new hampshire": "NH", "new jersey": "NJ", "new mexico": "NM", "new york": "NY", "north carolina": "NC", "north dakota": "ND", "ohio": "OH", "oklahoma": "OK", "oregon": "OR", "pennsylvania": "PA", "rhode island": "RI", "south carolina": "SC", "south dakota": "SD", "tennessee": "TN", "texas": "TX", "utah": "UT", "vermont": "VT", "virginia": "VA", "washington": "WA", "west virginia": "WV", "wisconsin": "WI", "wyoming": "WY", "puerto rico": "PR", "guam": "GU", "virgin islands": "VI"}
var codes = func() map[string]bool {
	m := map[string]bool{}
	for _, c := range states {
		m[c] = true
	}
	return m
}()

// State returns two letters.
func State(s string) (string, error) {
	if Blank(s) {
		return "", nil
	}
	x := strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "."))
	if u := strings.ToUpper(x); codes[u] {
		return u, nil
	}
	if c := states[strings.ToLower(x)]; c != "" {
		return c, nil
	}
	return "", ErrRead
}

var dashes = strings.NewReplacer("-", "", " ", "")

// Zip returns 5 or 9 digits. Excel drops leading zeros, so 1201 is 01201.
func Zip(s string) (string, error) {
	if Blank(s) {
		return "", nil
	}
	x := dashes.Replace(strings.TrimSuffix(strings.TrimSpace(s), ".0"))
	if !digits(x) {
		return "", ErrRead
	}
	switch len(x) {
	case 5, 9:
		return x, nil
	case 3, 4:
		return ("00000" + x)[len(x):], nil
	case 8:
		return "0" + x, nil
	}
	return "", ErrRead
}

// Digits keeps only digits, for phones and tax numbers.
func Digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// Key folds case, accents and punctuation away, for comparing only.
func Key(s string) string {
	var b strings.Builder
	for _, r := range s {
		if x, ok := plain[r]; ok {
			b.WriteString(x)
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToUpper(r))
		}
	}
	return b.String()
}

var plain = map[rune]string{'á': "A", 'à': "A", 'â': "A", 'ä': "A", 'ã': "A", 'å': "A", 'Á': "A", 'À': "A", 'Â': "A", 'Ä': "A", 'Ã': "A", 'Å': "A",
	'é': "E", 'è': "E", 'ê': "E", 'ë': "E", 'É': "E", 'È': "E", 'Ê': "E", 'Ë': "E", 'í': "I", 'ì': "I", 'î': "I", 'ï': "I", 'Í': "I", 'Ì': "I", 'Î': "I", 'Ï': "I",
	'ó': "O", 'ò': "O", 'ô': "O", 'ö': "O", 'õ': "O", 'Ó': "O", 'Ò': "O", 'Ô': "O", 'Ö': "O", 'Õ': "O", 'ú': "U", 'ù': "U", 'û': "U", 'ü': "U", 'Ú': "U", 'Ù': "U", 'Û': "U", 'Ü': "U",
	'ñ': "N", 'Ñ': "N", 'ç': "C", 'Ç': "C"}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// IsDigits says whether s is only digits.
func IsDigits(s string) bool { return digits(s) }
