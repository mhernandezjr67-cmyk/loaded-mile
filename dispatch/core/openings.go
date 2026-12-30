package core

import (
	"context"
	"math"
	"sort"
	"time"
)

type OpeningQuery struct {
	Level         string    `json:"level"`
	OriginID      string    `json:"origin_id"`
	DestinationID string    `json:"destination_id"`
	PickupAt      time.Time `json:"pickup_at"`
	Weight        int       `json:"weight_lb"`
}

type Openings struct {
	RequestedOK bool        `json:"requested_ok"`
	Others      []time.Time `json:"other_times"` // nearest first
}

// Openings answers "can we do that time, and if not, when?" while the caller is still on the line.
// It plans that whole day on paper first, so trips booked but not yet given a crew count as taken.
func (s *Service) Openings(ctx context.Context, agencyID string, q OpeningQuery) (*Openings, error) {
	out := &Openings{Others: []time.Time{}}
	err := s.run(ctx, agencyID, false, func(o *op) error {
		if levelRank[q.Level] == 0 {
			return bad("bad_level", "Level is WC, BLS, ALS or CCT.")
		}
		at := q.PickupAt.In(o.loc)
		if at.Before(o.now.Add(-time.Hour)) || at.After(o.now.AddDate(0, 0, o.BookAhead)) {
			return bad("bad_pickup", "Open times are known from now to %d days ahead.", o.BookAhead)
		}
		from, err := o.point(q.OriginID)
		if err != nil {
			return err
		}
		to, err := o.point(q.DestinationID)
		if err != nil {
			return err
		}
		st, err := o.load(at.Add(5 * time.Hour))
		if err != nil {
			return err
		}
		var open []*Job
		for _, t := range st.trips {
			if t.ShiftID == nil {
				open = append(open, t.job())
			}
		}
		Plan(st.units, open, o.now)
		fits := func(t time.Time) bool {
			j := &Job{TripID: "new", Priority: "scheduled", Level: q.Level, Weight: q.Weight, Pickup: t, From: from, To: to, Status: "booked"}
			for _, u := range st.units {
				if _, ok := u.place(o.now, j); !ok {
					continue
				}
				stops, _ := u.timeline(o.now, append(u.Jobs[:len(u.Jobs):len(u.Jobs)], j))
				if stopFor(stops, "new").Late <= 5 {
					return true
				}
			}
			return false
		}
		out.RequestedOK = fits(at)
		for d := -180; d <= 180; d += 15 {
			if t := at.Add(time.Duration(d) * time.Minute); d != 0 && t.After(o.now) && o.date(t) == o.date(at) && fits(t) {
				out.Others = append(out.Others, t)
			}
		}
		sort.SliceStable(out.Others, func(a, b int) bool {
			return math.Abs(out.Others[a].Sub(at).Minutes()) < math.Abs(out.Others[b].Sub(at).Minutes())
		})
		if len(out.Others) > 4 {
			out.Others = out.Others[:4]
		}
		return nil
	})
	return out, err
}
