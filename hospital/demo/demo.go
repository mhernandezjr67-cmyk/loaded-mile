// Package demo fills an empty database with made-up hospitals.
package demo

import (
	"context"
	"fmt"
	"slices"
	"time"

	"loadedmile/hospital/fake"
	"loadedmile/hospital/hl7"
	"loadedmile/hospital/match"
	"loadedmile/hospital/store"
)

// Demo fills a database with two weeks of made-up hospitals, up to now.
func Demo(ctx context.Context, s *store.Store) error {
	now := time.Now()
	from := now.Add(-14 * 24 * time.Hour)
	t := fake.Make(20, 90, 260, from, 14)
	for i := range t.Hospitals {
		if err := s.SaveHospital(ctx, &t.Hospitals[i], 0, "the demo"); err != nil {
			return err
		}
	}
	type step struct {
		at time.Time
		do func() error
	}
	var steps []step
	n := 0
	for _, l := range t.Lines {
		steps = append(steps, step{l.At, func() error {
			m, err := hl7.Parse([]byte(l.Text))
			if err != nil {
				return err
			}
			h, _, err := s.Whose(ctx, m)
			if err == nil {
				n++
				_, err = s.Message(ctx, h, m)
			}
			return err
		}})
	}
	for i := range t.Trips {
		steps = append(steps, step{t.Ready[i], func() error {
			_, err := s.Trips(ctx, []match.Trip{t.Trips[i]}, "the demo")
			return err
		}})
	}
	slices.SortStableFunc(steps, func(a, b step) int { return a.at.Compare(b.at) })
	trips := 0
	for _, x := range steps {
		if x.at.After(now) {
			break
		}
		s.Now = func() time.Time { return x.at }
		if err := x.do(); err != nil {
			return err
		}
		trips++
	}
	s.Now = time.Now
	if _, err := s.Clean(ctx); err != nil {
		return err
	}
	fmt.Printf("%d messages from %d made-up hospitals, and %d trips.\n", n, len(t.Hospitals), trips-n)
	return nil
}
