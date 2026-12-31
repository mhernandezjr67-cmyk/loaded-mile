package attack

import (
	"sync"
	"testing"
	"time"
)

// The gate must not make a biller wait, with the log on disk before every answer.
func TestSpeed(t *testing.T) {
	o := open(t)
	b := o.into("biller", "workspace")
	at := time.Now()
	for i := range 300 {
		b.data("GET", say("%s/api/trips/BAY/A%d", o.sites["workspace"], i), "")
	}
	one := time.Since(at) / 300
	var wg sync.WaitGroup
	at = time.Now()
	for w := range 32 {
		wg.Go(func() {
			for i := range 50 {
				b.data("GET", say("%s/api/trips/BAY/B%d-%d", o.sites["workspace"], w, i), "")
			}
		})
	}
	wg.Wait()
	many := float64(32*50) / time.Since(at).Seconds()
	t.Logf("one record: %v. With 32 people at once: %.0f records a second", one.Round(10*time.Microsecond), many)
	if one > 100*time.Millisecond {
		t.Errorf("%v for one record is too slow", one)
	}
}
