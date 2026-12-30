package sample

import (
	"testing"
	"time"

	"loadedmile/charting/chart"
)

func TestSampleChartsAreValidAndFinish(t *testing.T) {
	for _, s := range Charts() {
		for _, e := range s.Events {
			if err := e.Validate(); err != nil {
				t.Errorf("%s: %v", s.Trip, err)
			}
		}
		st := chart.Fold(Records(s.Events), time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
		if st.Status != "finished" || len(st.Needed) > 0 || len(st.Review()) > 0 {
			t.Errorf("%s: %s needed=%v review=%v", s.Trip, st.Status, st.Needed, st.Review())
		}
		for _, q := range st.Questions {
			t.Logf("%s: %s", s.Trip, q.Text)
		}
	}
}
