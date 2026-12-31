package main

import (
	"testing"
	"time"
)

func TestJudge(t *testing.T) {
	line := func(mem, files func(i int) int, restarts int) (l []Mark) {
		for i := range 40 {
			l = append(l, Mark{At: time.Unix(int64(i*60), 0), Memory: map[string]int{"x": mem(i)}, Files: map[string]int{"x": files(i)}, Restart: map[string]int{"x": restarts * i / 39}})
		}
		return
	}
	flat := func(n int) func(int) int { return func(int) int { return n } }
	for _, c := range []struct {
		name string
		l    []Mark
		bad  bool
	}{
		{"steady", line(flat(50), flat(20), 0), false},
		{"a cache that fills at first", line(func(i int) int { return min(50+i*20, 200) }, flat(20), 0), false},
		{"memory never given back", line(func(i int) int { return 50 + i*5 }, flat(20), 0), true},
		{"files left open", line(flat(50), func(i int) int { return 20 + i*3 }, 0), true},
		{"a restart", line(flat(50), flat(20), 1), true},
		{"too short to say", line(flat(50), flat(20), 0)[:5], true},
	} {
		if err := judge(c.l); (err != nil) != c.bad {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
