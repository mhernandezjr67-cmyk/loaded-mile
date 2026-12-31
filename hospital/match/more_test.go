package match

import (
	"testing"

	"loadedmile/hospital/visit"
)

func TestNobodyKnew(t *testing.T) {
	who := func(t *Trip) { t.Patient = Patient{Last: "Unknown", First: "Male", Sex: "F"} }
	later := func(v *visit.Visit) { v.Nameless = true }
	if f := Look(trip(who), stay(later), texas); f.Level != Maybe {
		t.Fatal(f.Level)
	}
	if f := Look(trip(who), stay(nil), texas); f.Level != No {
		t.Fatal("somebody with a name is nobody's business", f.Level)
	}
	if f := Look(trip(func(t *Trip) { who(t); t.Patient.Sex = "M" }), stay(later), texas); f.Level != No {
		t.Fatal(f.Level)
	}
}
