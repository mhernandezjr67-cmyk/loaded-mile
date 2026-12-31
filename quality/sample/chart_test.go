package sample

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"loadedmile/quality/measure"
	"loadedmile/state/nemsis"
)

// What goes into a NEMSIS file comes out of it again, so every field is looked for in
// the right place.
func TestThereAndBack(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 5))
	for i := range 2000 {
		f, x := Wild(r, i)
		b, wrong, err := File(f, x)
		if err != nil || len(wrong) > 0 {
			t.Fatal(err, wrong)
		}
		top, err := nemsis.Read(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		g := measure.Read(top)[0]
		if len(f.Vitals) == 0 { // the schema wants one blank set
			f.Vitals = []measure.Vital{{}}
		}
		clean(f)
		clean(g)
		a, _ := json.Marshal(f)
		c, _ := json.Marshal(g)
		a, c = bytes.ReplaceAll(a, []byte("null"), []byte("[]")), bytes.ReplaceAll(c, []byte("null"), []byte("[]"))
		if !bytes.Equal(a, c) {
			t.Fatalf("chart %d\n in  %s\n out %s", i, a, c)
		}
	}
}

// clean sets aside what is worked out while reading.
func clean(f *measure.Facts) {
	slices.SortStableFunc(f.Vitals, func(a, b measure.Vital) int { return a.At.Compare(b.At) })
	slices.SortStableFunc(f.Meds, func(a, b measure.Med) int { return a.At.Compare(b.At) })
	slices.SortStableFunc(f.Procs, func(a, b measure.Proc) int { return a.At.Compare(b.At) })
	if f.AgeYears != nil {
		f.AgeYears = ptr(math.Round(*f.AgeYears*1e9) / 1e9)
	}
	f.Date, f.AgeInYears, f.Primary, f.Contact, f.Mode, f.Times = "", false, "", "", nil, nil
}
