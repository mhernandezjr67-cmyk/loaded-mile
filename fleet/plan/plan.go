// Package plan has the arithmetic of looking after vehicles and supplies: what is due
// and when, whether an odometer reading can be true, and how much to order.
package plan

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Reading is one odometer reading, in tenths of a mile.
type Reading struct {
	At     time.Time
	Tenths int64
}

// A vehicle does not cover more than this in a day, or in an hour.
const (
	mostADay   = 12000 // 1,200 miles
	mostAnHour = 900   // 90 miles
)

// Doubt says why a reading cannot be right beside the one before it, or nothing.
func Doubt(before *Reading, r Reading) string {
	switch {
	case r.Tenths < 0 || r.Tenths > 99_999_999:
		return "it is not a number an odometer shows"
	case before == nil:
		return ""
	case r.At.Before(before.At):
		return "a newer reading is already known"
	case r.Tenths < before.Tenths:
		return "it is lower than the one before"
	}
	hours := r.At.Sub(before.At).Hours()
	most := min(float64(mostAnHour)*(hours+1), float64(mostADay)*(hours/24+1))
	if float64(r.Tenths-before.Tenths) > most {
		return "it is more miles than the vehicle can have driven since the one before"
	}
	return ""
}

// PerDay is how many tenths of a mile a vehicle drives a day, from its readings of the
// last 90 days. It needs two weeks between the first and the last, or it says 0.
func PerDay(list []Reading, now time.Time) float64 {
	var in []Reading
	for _, r := range list {
		if now.Sub(r.At) <= 90*24*time.Hour && !r.At.After(now) {
			in = append(in, r)
		}
	}
	if len(in) < 2 {
		return 0
	}
	slices.SortFunc(in, func(a, b Reading) int { return a.At.Compare(b.At) })
	a, z := in[0], in[len(in)-1]
	days := z.At.Sub(a.At).Hours() / 24
	if days < 14 || z.Tenths <= a.Tenths {
		return 0
	}
	return float64(z.Tenths-a.Tenths) / days
}

// Service is something done every so many miles, every so many days, or whichever comes
// first. A zero means that it does not count.
type Service struct {
	EveryMiles, EveryDays int64
	WarnMiles, WarnDays   int64
}

// Due is when a service is next due on one vehicle.
type Due struct {
	AtTenths *int64     // the odometer, when miles count
	On       *time.Time // the date, when days count
	Left     *int64     // tenths of a mile left; below zero is late
	Days     *int64     // days left by the calendar; below zero is late
	Expected *time.Time // when it will be due at the miles it drives now, or by the calendar, whichever is first
	State    string     // late, soon, or ok
}

// day is midnight of a date, so that days are counted and not hours.
func day(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// DaysTo counts whole days from today to a date.
func DaysTo(today, date time.Time) int64 {
	return int64(math.Round(day(date).Sub(day(today)).Hours() / 24))
}

// Next works out when a service is due after it was last done.
func Next(s Service, doneAt time.Time, doneTenths int64, nowTenths int64, perDay float64, today time.Time) Due {
	d := Due{State: "ok"}
	worst := 0
	mark := func(n int) { worst = max(worst, n) }
	if s.EveryMiles > 0 {
		at := doneTenths + s.EveryMiles*10
		left := at - nowTenths
		d.AtTenths, d.Left = &at, &left
		if left <= 0 {
			mark(2)
		} else if left <= s.WarnMiles*10 {
			mark(1)
		}
		if perDay > 0 {
			on := day(today).AddDate(0, 0, int(math.Max(0, math.Floor(float64(left)/perDay))))
			d.Expected = &on
		}
	}
	if s.EveryDays > 0 {
		on := day(doneAt).AddDate(0, 0, int(s.EveryDays))
		left := DaysTo(today, on)
		d.On, d.Days = &on, &left
		if left < 0 {
			mark(2)
		} else if left <= s.WarnDays {
			mark(1)
		}
		if d.Expected == nil || on.Before(*d.Expected) {
			d.Expected = &on
		}
	}
	d.State = []string{"ok", "soon", "late"}[worst]
	return d
}

// Ends says how a date stands: late when it has passed, soon within warn days.
func Ends(date, today time.Time, warn int64) (state string, days int64) {
	days = DaysTo(today, date)
	switch {
	case days < 0:
		return "late", days
	case days <= warn:
		return "soon", days
	}
	return "ok", days
}

// Lot is some of an item in one place.
type Lot struct {
	ID      string
	Expires *time.Time // nil when it does not expire
	N       int64
}

// Good says whether a lot may still be used on a day. It may on its last day.
func (l Lot) Good(today time.Time) bool {
	return l.Expires == nil || DaysTo(today, *l.Expires) >= 0
}

// Take picks n from the lots of one place, the ones that expire first before the
// others, and never an expired one unless old is true. short is what could not be found.
func Take(lots []Lot, n int64, today time.Time, old bool) (from []Lot, short int64) {
	lots = slices.Clone(lots)
	slices.SortStableFunc(lots, func(a, b Lot) int {
		if g := cmp.Compare(rank(b.Good(today)), rank(a.Good(today))); g != 0 {
			return g // good ones first
		}
		switch {
		case a.Expires == nil && b.Expires == nil:
			return cmp.Compare(a.ID, b.ID)
		case a.Expires == nil:
			return 1
		case b.Expires == nil:
			return -1
		}
		return cmp.Or(a.Expires.Compare(*b.Expires), cmp.Compare(a.ID, b.ID))
	})
	for _, l := range lots {
		if n == 0 {
			break
		}
		if l.N <= 0 || !old && !l.Good(today) {
			continue
		}
		t := min(n, l.N)
		from = append(from, Lot{l.ID, l.Expires, t})
		n -= t
	}
	return from, n
}

func rank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Count gives how many are good and how many are expired.
func Count(lots []Lot, today time.Time) (good, old int64) {
	for _, l := range lots {
		if l.Good(today) {
			good += l.N
		} else {
			old += l.N
		}
	}
	return good, old
}

// Order says how many of an item to order for a shelf. used is what all vehicles used
// in the last days; lead is how many days an order takes to come. It orders when what is
// there will not last until an order comes with half as much again to spare, or is under
// the least the agency wants, and then up to what the agency wants or 30 days of use.
func Order(have, least, want, used, days, lead int64) int64 {
	per := 0.0
	if days > 0 {
		per = float64(used) / float64(days)
	}
	point := max(least, int64(math.Ceil(per*float64(lead)*1.5)))
	if have > point {
		return 0
	}
	if have == point && point == 0 {
		return max(want, 0)
	}
	target := max(want, point+int64(math.Ceil(per*30)))
	return max(target-have, 0)
}

// PerMile divides cents by miles in tenths, and rounds to a hundredth of a cent. It gives
// hundredths of a cent, and false when there are no miles.
func PerMile(cents, tenths int64) (int64, bool) {
	if tenths <= 0 {
		return 0, false
	}
	return int64(math.Round(float64(cents) * 1000 / float64(tenths))), true
}
