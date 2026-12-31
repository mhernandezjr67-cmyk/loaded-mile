package flow_test

import (
	"testing"
	"time"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

// A worker freezes when part of a claim has left, and wakes too late to finish.
// The clearinghouse may have all it needs, so this is "we do not know" and never
// "it was not sent". It billed one trip in 10,000 twice.
func TestFreezeInTheMiddleOfASend(t *testing.T) {
	for pieces := int64(1); pieces <= 4; pieces++ {
		w := setup(t, pretend.Faults{})
		w.take("A", "TEST-PAID", nil)
		for try := 0; w.count("SELECT count(*) FROM sends WHERE agency_id=$1") == 0; try++ {
			if try > 50 {
				t.Fatal("it never got to a send")
			}
			undo := FreezeAfterWrite(pieces, 200*time.Millisecond) // the limit is 100
			w.Step(w.ctx, w.agency)
			undo()
			w.now = w.now.Add(time.Minute)
		}
		time.Sleep(300 * time.Millisecond)
		w.days(3)
		if n := w.billed("claim"); n != 1 {
			t.Errorf("frozen after %d pieces, the payer got %d claims", pieces, n)
		}
	}
}
