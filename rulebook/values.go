package rulebook

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// Date is a calendar day written YYYY-MM-DD. The empty string means "not given".
type Date string

func ParseDate(s string) (Date, error) {
	if t, err := time.Parse(time.DateOnly, s); err != nil || t.Year() < 1900 {
		return "", fmt.Errorf("%q is not a date written YYYY-MM-DD", s)
	}
	return Date(s), nil
}

func (d *Date) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New("a date must be text written YYYY-MM-DD")
	}
	if s == "" {
		*d = ""
		return nil
	}
	v, err := ParseDate(s)
	*d = v
	return err
}

func (d Date) time() time.Time {
	t, _ := time.Parse(time.DateOnly, string(d))
	return t
}

// AddDays returns the day n days later.
func (d Date) AddDays(n int) Date { return Date(d.time().AddDate(0, 0, n).Format(time.DateOnly)) }

func (d Date) daysUntil(e Date) int { return int(e.time().Sub(d.time()).Hours() / 24) }

// addMonths moves by calendar months and stops at the end of a short month.
func (d Date) addMonths(n int) Date {
	t := d.time()
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return Date(first.AddDate(0, 0, min(t.Day(), last)-1).Format(time.DateOnly))
}

func (d Date) weekend() bool {
	w := d.time().Weekday()
	return w == time.Saturday || w == time.Sunday
}

// Miles is a distance in thousandths of a mile, read exactly as written.
type Miles int64

func ParseMiles(s string) (Miles, error) {
	bad := fmt.Errorf("%q is not a number of miles such as 12.4 (three decimals at most)", s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(whole) > 5 || len(frac) > 3 || strings.HasSuffix(s, ".") {
		return 0, bad
	}
	var n int64
	for _, c := range whole + frac + strings.Repeat("0", 3-len(frac)) {
		if c < '0' || c > '9' {
			return 0, bad
		}
		n = n*10 + int64(c-'0')
	}
	return Miles(n), nil
}

func (m *Miles) UnmarshalJSON(b []byte) error {
	s := string(b)
	if strings.HasPrefix(s, `"`) {
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
	}
	v, err := ParseMiles(s)
	*m = v
	return err
}

func (m Miles) String() string {
	s := fmt.Sprintf("%d.%03d", m/1000, m%1000)
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

func (m Miles) MarshalJSON() ([]byte, error) { return json.Marshal(m.String()) }

// amount is exact money arithmetic. It is rounded once, at the end.
type amount struct{ r *big.Rat }

func cents(c int64) amount { return amount{big.NewRat(c, 1)} }

func (a amount) times(num, den int64) amount {
	return amount{new(big.Rat).Mul(a.r, big.NewRat(num, den))}
}
func (a amount) by(b amount) amount   { return amount{new(big.Rat).Mul(a.r, b.r)} }
func (a amount) plus(b amount) amount { return amount{new(big.Rat).Add(a.r, b.r)} }

// whole rounds to the nearest cent, half a cent up.
func (a amount) whole() int64 {
	n := new(big.Int).Mul(a.r.Num(), big.NewInt(2))
	n.Add(n, a.r.Denom())
	return new(big.Int).Div(n, new(big.Int).Mul(a.r.Denom(), big.NewInt(2))).Int64()
}

// dollars reads "$1,234.56" into cents. "n/a" gives ok=false and no error.
func dollars(s string) (c int64, ok bool, err error) {
	s = strings.NewReplacer("$", "", ",", "", " ", "", `"`, "").Replace(s)
	if s == "" || strings.EqualFold(s, "n/a") {
		return 0, false, nil
	}
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) != 2 || whole == "" {
		return 0, false, fmt.Errorf("%q is not an amount in dollars and cents", s)
	}
	for _, ch := range whole + frac {
		if ch < '0' || ch > '9' {
			return 0, false, fmt.Errorf("%q is not an amount in dollars and cents", s)
		}
		c = c*10 + int64(ch-'0')
	}
	return c, true, nil
}

func show(c int64) string { return fmt.Sprintf("$%d.%02d", c/100, c%100) }

func yes(b *bool) bool { return b != nil && *b }
func no(b *bool) bool  { return b != nil && !*b }
