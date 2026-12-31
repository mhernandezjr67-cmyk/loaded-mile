package vial

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 6, 1, 7, 0, 0, 0, time.UTC)

func at(h float64) time.Time { return t0.Add(time.Duration(h * float64(time.Hour))) }

func story(now float64, list ...Event) State {
	for i := range list {
		if list[i].ID == "" {
			list[i].ID = string(rune('a' + i))
		}
		list[i].Seq = int64(i)
	}
	return Tell(Facts{Holds: 100_000, Unit: "mcg", Expires: "2026-06-30"}, list, at(now))
}

func codes(s State) string {
	var out []string
	for _, p := range s.Problems {
		out = append(out, p.Code)
	}
	return strings.Join(out, " ")
}

var (
	in    = Event{Type: "receive", At: at(0), By: "P1", Place: "SAFE"}
	out   = Event{Type: "move", At: at(1), By: "P1", Place: "SAFE", To: "M1"}
	seen  = Event{Type: "count", At: at(2), By: "P2", Place: "M1", Listed: true}
	give  = Event{Type: "give", At: at(3), By: "P2", Place: "M1", Trip: "T1", Amount: 75_000, Order: "Dr"}
	waste = Event{Type: "waste", At: at(4), By: "P2", Witness: "RN", Place: "M1", Amount: 25_000}
	gap   = Event{Type: "count", At: at(5), By: "P3", Place: "M1"}
	late  = Event{Type: "count", At: at(29), By: "P3", Place: "M1"}
)

func with(e Event, f func(*Event)) Event { f(&e); return e }

func TestStories(t *testing.T) {
	for _, x := range []struct {
		name   string
		list   []Event
		status string
		place  string
		left   int64
		codes  string
	}{
		{"a good life", []Event{in, out, seen, give, waste, gap}, Used, "M1", 0, ""},
		{"nothing is known", nil, Unknown, "", 0, ""},
		{"sent back", []Event{in, {Type: "send", At: at(9), Place: "SAFE", By: "P1"}, with(late, func(e *Event) { e.Place = "SAFE" })}, Gone, "SAFE", 100_000, ""},
		{"gone from the ambulance", []Event{in, out, seen, gap, late}, Missing, "M1", 100_000, "missing"},
		{"found the next day", []Event{in, out, gap, with(late, func(e *Event) { e.Listed = true })}, Stock, "M1", 100_000, ""},
		{"found in another place", []Event{in, out, gap, {Type: "count", At: at(9), Place: "M2", Listed: true}}, Stock, "M2", 100_000, "moved"},
		{"written off, then found", []Event{in, out, gap, {Type: "finding", At: at(9), Finding: "loss"}, with(late, func(e *Event) { e.Listed = true })}, Stock, "M1", 100_000, "found_again"},
		{"written off", []Event{in, out, gap, {Type: "finding", At: at(9), Finding: "theft"}, late}, Lost, "M1", 100_000, ""},
		{"the rest was not wasted", []Event{in, out, give}, Open, "M1", 25_000, "left_over"},
		{"the opened one is gone", []Event{in, out, give, gap}, Missing, "M1", 25_000, "missing"},
		{"the opened one is found again", []Event{in, out, give, gap, with(late, func(e *Event) { e.Listed = true })}, Open, "M1", 25_000, "left_over"},
		{"nobody watched", []Event{in, out, give, with(waste, func(e *Event) { e.Witness = " " })}, Used, "M1", 0, "no_witness"},
		{"watched by the same person", []Event{in, out, give, with(waste, func(e *Event) { e.Witness = "p2 " })}, Used, "M1", 0, "own_witness"},
		{"no order", []Event{in, out, with(give, func(e *Event) { e.Order = "" }), waste}, Used, "M1", 0, "no_order"},
		{"no patient", []Event{in, out, with(give, func(e *Event) { e.Trip = "" }), waste}, Used, "M1", 0, "no_patient"},
		{"more than it holds", []Event{in, out, give, with(waste, func(e *Event) { e.Amount = 26_000 })}, Used, "M1", 0, "too_much"},
		{"two patients", []Event{in, out, with(give, func(e *Event) { e.Amount = 50_000 }), with(give, func(e *Event) { e.Amount, e.Trip, e.At = 50_000, "T2", at(4) })}, Used, "M1", 0, "two_patients"},
		{"two doses for one patient", []Event{in, out, with(give, func(e *Event) { e.Amount = 50_000 }), with(give, func(e *Event) { e.Amount, e.At = 50_000, at(4) })}, Used, "M1", 0, ""},
		{"used twice", []Event{in, out, give, waste, with(give, func(e *Event) { e.At = at(8) })}, Used, "M1", 0, "after_end"},
		{"counted after it was used", []Event{in, out, give, waste, with(gap, func(e *Event) { e.Listed = true })}, Used, "M1", 0, "after_end"},
		{"nobody wrote down the move", []Event{in, with(seen, func(e *Event) {})}, Stock, "M1", 100_000, "moved"},
		{"nobody received it", []Event{seen}, Stock, "M1", 100_000, "never_received"},
		{"one number on two containers", []Event{in, with(in, func(e *Event) { e.At = at(1) })}, Stock, "SAFE", 100_000, "received_twice"},
		{"counted somewhere else", []Event{in, out, with(gap, func(e *Event) { e.Place = "M2" })}, Stock, "M1", 100_000, ""},
		{"expired yesterday", []Event{in, out, with(give, func(e *Event) { e.At = at(24 * 30) }), with(waste, func(e *Event) { e.At = at(24*30 + 1) })}, Used, "M1", 0, "expired_given"},
		{"on its last day", []Event{in, out, with(give, func(e *Event) { e.At = at(24 * 29) }), with(waste, func(e *Event) { e.At = at(24*29 + 1) })}, Used, "M1", 0, ""},
	} {
		s := story(24*40, x.list...)
		if s.Status != x.status || s.Place != x.place || s.Left != x.left || codes(s) != x.codes {
			t.Errorf("%s: %s at %s, %d left, %q", x.name, s.Status, s.Place, s.Left, codes(s))
		}
	}
}

// The order in which records arrive must not matter, nor that they arrive one by one.
func TestTheOrderOfArrivalDoesNotMatter(t *testing.T) {
	list := []Event{in, out, seen, give, waste, gap, late}
	for i := range list {
		list[i].ID = string(rune('a' + i))
	}
	want := Tell(Facts{Holds: 100_000}, list, at(100))
	r := rand.New(rand.NewPCG(1, 1))
	for range 200 {
		r.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		for i := range list {
			list[i].Seq = int64(i)
		}
		got := Tell(Facts{Holds: 100_000}, list, at(100))
		if got.Status != want.Status || got.Place != want.Place || got.Left != want.Left || !slices.Equal(got.Problems, want.Problems) {
			t.Fatalf("%+v", got)
		}
	}
	if s := story(5, in, out, seen, gap); codes(s) != "missing" { // before the crew's phone had signal
		t.Fatal(codes(s))
	}
}

func TestTheRestHasTwelveHours(t *testing.T) {
	if s := story(15, in, out, give); codes(s) != "" {
		t.Error(codes(s))
	}
	if s := story(15.1, in, out, give); codes(s) != "left_over" || !strings.Contains(s.Problems[0].Text, "75 mcg was given, 0 wasted, and nobody wrote down what became of the other 25 mcg") {
		t.Error(s.Problems)
	}
}

func TestAmounts(t *testing.T) {
	for s, want := range map[string]int64{"62.5": 62500, "0.004": 4, "100": 100000, "1.5000": 1500, " 2 ": 2000} {
		if got, err := ReadAmount(s); err != nil || got != want {
			t.Errorf("%q: %d %v", s, got, err)
		}
		if got, _ := ReadAmount(Amount(want)); got != want {
			t.Errorf("%d is written %s", want, Amount(want))
		}
	}
	for _, s := range []string{"", ".5", "-1", "1,5", "1.0001", "12345678", "1e3", "٣"} {
		if n, err := ReadAmount(s); err == nil {
			t.Errorf("%q was read as %d", s, n)
		}
	}
}
