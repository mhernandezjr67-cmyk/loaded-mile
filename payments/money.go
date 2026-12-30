package payments

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/bits"
	"strings"
	"time"
)

// mulDiv returns a*b/c and the remainder for non-negative a and b, without overflow. b must not exceed c.
func mulDiv(a, b, c int64) (q, r int64) {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	x, y := bits.Div64(hi, lo, uint64(c))
	return int64(x), int64(y)
}

// share splits n over weights so the parts add back to n exactly. Odd cents go
// to the largest remainders, first line first on a tie. No part exceeds its
// weight when n does not exceed the total weight.
func share(n int64, weights []int64) []int64 {
	out := make([]int64, len(weights))
	if n < 0 {
		for i, v := range share(-n, weights) {
			out[i] = -v
		}
		return out
	}
	var total int64
	for _, w := range weights {
		total += w
	}
	if total <= 0 {
		if len(out) > 0 {
			out[0] = n
		}
		return out
	}
	whole := n / total // n may exceed the total weight
	rem := make([]int64, len(weights))
	left := n
	for i, w := range weights {
		q, r := mulDiv(w, n%total, total)
		out[i], rem[i] = whole*w+q, r
		left -= out[i]
	}
	for ; left > 0; left-- {
		best := 0
		for i := range rem {
			if rem[i] > rem[best] {
				best = i
			}
		}
		out[best]++
		rem[best] = -1
	}
	return out
}

// spread shares one payer line (its adjustments, then what is left as payment)
// over several claim lines. Every claim line still satisfies
// charge - adjustments = paid, and every column adds back to the payer's number.
func spread(charges []int64, adjs []Adjustment) (perLine [][]Adjustment, paid []int64) {
	left := append([]int64(nil), charges...)
	parts := make([][]int64, len(adjs))
	for _, negative := range []bool{true, false} { // increases first, so room is never negative
		for k, a := range adjs {
			if a.AmountCents < 0 != negative {
				continue
			}
			parts[k] = share(a.AmountCents, left)
			for i, v := range parts[k] {
				left[i] -= v
			}
		}
	}
	perLine = make([][]Adjustment, len(charges))
	for i := range charges {
		for k, a := range adjs {
			if parts[k][i] != 0 {
				perLine[i] = append(perLine[i], Adjustment{a.Group, a.Reason, parts[k][i]})
			}
		}
	}
	return perLine, left
}

// percent takes basis points of n, half a cent rounding up.
func percent(n, bps int64) int64 { return (n*bps + 5000) / 10000 }

// tenths prices a quantity in tenths, half a cent rounding up.
func tenths(rate, qty int64) int64 { return (rate*qty + 5) / 10 }

func dollars(n int64) string {
	s := ""
	if n < 0 {
		s, n = "-", -n
	}
	return fmt.Sprintf("%s$%d.%02d", s, n/100, n%100)
}

const layout = "2006-01-02"

func validDate(s string) bool { _, err := time.Parse(layout, s); return err == nil }

func addDays(s string, n int) string {
	d, err := time.Parse(layout, s)
	if err != nil {
		return ""
	}
	return d.AddDate(0, 0, n).Format(layout)
}

// firstOfMonth is the first day of the nth month after a date.
func firstOfMonth(s string, n int) string {
	d, err := time.Parse(layout, s)
	if err != nil {
		return ""
	}
	return time.Date(d.Year(), d.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC).Format(layout)
}

func daysBetween(a, b string) int {
	x, e1 := time.Parse(layout, a)
	y, e2 := time.Parse(layout, b)
	if e1 != nil || e2 != nil {
		return 0
	}
	return int(y.Sub(x).Hours()+0.5) / 24
}

// within reports whether day falls in from..to; an empty end is open.
func within(day, from, to string) bool { return day >= from && (to == "" || day <= to) }

// id is stable: the same facts always give the same name.
func id(prefix string, parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return prefix + "-" + hex.EncodeToString(h[:8])
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func addOnce(list []string, v string) []string {
	if v == "" || has(list, v) {
		return list
	}
	return append(list, v)
}
