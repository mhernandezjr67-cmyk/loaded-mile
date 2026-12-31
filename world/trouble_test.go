package world

import "testing"

func TestTrouble(t *testing.T) {
	w := Make(5, 20000)
	seen := map[string]int{}
	for _, x := range w.Trips {
		b := w.TroubleOf(x)
		if b == nil {
			continue
		}
		seen[b.Kind]++
		switch {
		case x.Key.PatientOwes == 0 || x.CopyOf != nil:
			t.Fatalf("%s: a %s about a bill that nobody gets", x.TripID, b.Kind)
		case w.NeedOf(x) != nil:
			t.Fatalf("%s: a %s of somebody who asks for help too", x.TripID, b.Kind)
		case (b.Reason != "") != (b.Kind == "dispute"), b.Days < 0:
			t.Fatalf("%s: %+v", x.TripID, b)
		case *b != *w.TroubleOf(x):
			t.Fatalf("%s: another answer the second time", x.TripID)
		}
	}
	if seen["dispute"] < 50 || seen["bankruptcy"] < 20 || seen["death"] < 25 || seen["dispute"] < seen["death"] {
		t.Error(seen)
	}
	t.Log(seen)
}
