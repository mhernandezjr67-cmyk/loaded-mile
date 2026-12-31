package desk

import (
	"fmt"
	"os"
	"sync"
	"time"

	"loadedmile/claims/engine"
)

// Follow gives a function that reads the batch file when it changed since the
// last time. It looks at most once every two seconds.
func Follow(d *Desk, file string) func() error {
	var mu sync.Mutex
	var looked, stamp time.Time
	var size int64
	var last error
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(looked) < 2*time.Second {
			return last
		}
		looked = time.Now()
		info, err := os.Stat(file)
		if err != nil {
			last = err
			return err
		}
		if info.ModTime().Equal(stamp) && info.Size() == size {
			return last
		}
		stamp, size = info.ModTime(), info.Size()
		last = func() error {
			f, err := os.Open(file)
			if err != nil {
				return err
			}
			defer f.Close()
			b, err := engine.ReadBatch(f)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			d.Load(b)
			return nil
		}()
		return last
	}
}
