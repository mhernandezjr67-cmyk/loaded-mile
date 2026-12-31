package visit

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// The count and the clocks can go in a circle. The order must not depend on how the
// messages arrived, and a count a few seconds off must still win over the clock
// (stress/FINDINGS.md 20).
func TestOrderInACircle(t *testing.T) {
	at := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	ev := func(c string, seq int, sec int) *Event {
		return &Event{Control: c, Type: "A08", Seq: int64(seq), Sent: at.Add(time.Duration(sec) * time.Second)}
	}
	names := func(es []*Event) string {
		var s []string
		for _, e := range es {
			s = append(s, e.Control)
		}
		return strings.Join(s, " ")
	}
	if got := names(Order([]*Event{ev("two", 2, 0), ev("one", 1, 20)})); got != "one two" {
		t.Errorf("the hospital's count was not used: %s", got)
	}
	es := []*Event{ev("A", 3, 0), ev("B", 2, 40), ev("C", 1, 80), ev("D", 9, 81), ev("E", 5, 100), ev("E", 5, 100)}
	want := names(Order(es))
	if strings.Count(want, "E") != 1 {
		t.Errorf("a message sent twice counts twice: %s", want)
	}
	r := rand.New(rand.NewPCG(1, 1))
	for range 200 {
		r.Shuffle(len(es), func(i, j int) { es[i], es[j] = es[j], es[i] })
		if got := names(Order(es)); got != want {
			t.Fatalf("%s, and in another order of arrival %s", want, got)
		}
	}
}
