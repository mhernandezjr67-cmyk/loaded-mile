// Package world plays the whole outside world of ambulance billing: agencies,
// crews, hospitals, patients, payers, a clearinghouse and a bank. Everything in
// it is made up and it connects to nothing.
//
// The same seed gives the same year, byte for byte. Every choice comes from
// dice named after the thing it is about, so the order in which software sends
// its claims never changes what the world does.
package world

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"
)

// Dice is a small random number source. It uses whole numbers only, so every
// computer gives the same answers.
type Dice struct{ s uint64 }

// Roll makes the dice for one named choice.
func Roll(seed uint64, name ...string) *Dice {
	h := fnv.New64a()
	fmt.Fprint(h, seed, "|", strings.Join(name, "|"))
	return &Dice{h.Sum64()}
}

func (d *Dice) next() uint64 { // splitmix64
	d.s += 0x9e3779b97f4a7c15
	z := d.s
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return z ^ z>>31
}

// N gives 0 to n-1.
func (d *Dice) N(n int) int { return int((d.next() >> 1) % uint64(n)) }

// Between gives lo to hi, both included.
func (d *Dice) Between(lo, hi int) int { return lo + d.N(hi-lo+1) }

// Chance is true n times in 10,000.
func (d *Dice) Chance(n int) bool { return d.N(10000) < n }

func pick[T any](d *Dice, list []T) T { return list[d.N(len(list))] }

// weigh picks an index in proportion to its weight.
func (d *Dice) weigh(w ...int) int {
	sum := 0
	for _, x := range w {
		sum += x
	}
	n := d.N(sum)
	for i, x := range w {
		if n < x {
			return i
		}
		n -= x
	}
	return len(w) - 1
}

func (d *Dice) digits(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('0' + d.N(10))
	}
	return string(b)
}

const dayLayout = "2006-01-02"

func asTime(day string) time.Time {
	t, err := time.Parse(dayLayout, day)
	if err != nil {
		panic("world: bad date " + day)
	}
	return t
}

// AddDays moves a YYYY-MM-DD date.
func AddDays(day string, n int) string { return asTime(day).AddDate(0, 0, n).Format(dayLayout) }

// DaysBetween counts from a to b.
func DaysBetween(a, b string) int { return int(asTime(b).Sub(asTime(a)).Hours() / 24) }

func compact(day string) string { return strings.ReplaceAll(day, "-", "") }

// pct takes hundredths of a percent, half a cent rounding up.
func pct(n, bps int64) int64 { return (n*bps + 5000) / 10000 }

// perMile prices miles counted in tenths, half a cent rounding up.
func perMile(rate, tenths int64) int64 { return (rate*tenths + 5) / 10 }
