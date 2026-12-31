package fake

import (
	"context"
	"time"

	"loadedmile/veterans/store"
	"loadedmile/veterans/way"
)

// Demo fills an empty database with two months of made-up trips, worked on as an office
// would have done it.
func Demo(ctx context.Context, s *store.Store) error {
	real := s.Now
	defer func() { s.Now = real }()
	today := real().In(store.Zone)
	const by = "Pat Example"
	for i, a := range []string{"BAY", "LNC"} {
		const days = 75
		first := time.Date(today.Year(), today.Month(), today.Day()-days, 0, 0, 0, 0, store.Zone)
		for n, r := range Make(uint64(11+i), a, 90-50*i, days, first) {
			at, _ := time.Parse(time.RFC3339, r.Sent.PickedUpAt)
			if at.After(today) {
				continue
			}
			on := func(d int) time.Time {
				x := at.AddDate(0, 0, d).Add(3 * time.Hour)
				if x.After(today) {
					x = today
				}
				s.Now = func() time.Time { return x }
				return x
			}
			event := func(x time.Time, e way.Event) error {
				if e.Kind == "told" {
					e.On = x.Format(time.RFC3339)
				} else {
					e.On = x.Format(way.Day)
				}
				_, err := s.Event(ctx, a, r.Trip.TripID, &e, by)
				return err
			}
			on(0)
			if _, err := s.Put(ctx, a, []store.Sent{{Trip: r.Sent}}, "billing"); err != nil {
				return err
			}
			age := int(today.Sub(at).Hours() / 24)
			if n%9 == 4 || age < 1 { // nobody has worked on it yet
				continue
			}
			if r.Sent.Veteran == "" && (age < 3 || len(r.Trip.Payers) > 0 && r.Trip.Payers[0].State == "open") {
				continue
			}
			on(1)
			if r.Veteran.Veteran == "no" {
				if _, err := s.Person(ctx, a, r.Trip.PatientID, &way.Veteran{Veteran: "no"}, by); err != nil {
					return err
				}
				continue
			}
			told := false
			if r.Trip.Emergency && r.Trip.To.Kind == "hospital" && r.Trip.Approval == nil {
				y := &way.Stay{HospitalTold: r.Stay.HospitalTold}
				if h, err := time.Parse(time.RFC3339, r.Stay.ToldAt); err == nil && h.Before(today) {
					y.ToldAt, told = r.Stay.ToldAt, h.Before(at.Add(way.Hours))
				} else {
					y.HospitalTold = "no"
				}
				if _, err := s.Stay(ctx, a, r.Trip.TripID, y, by); err != nil {
					return err
				}
				if y.HospitalTold == "no" && n%7 != 3 {
					if err := event(on(2), way.Event{Kind: "told", Number: "NOTE-" + r.Trip.TripID[len(r.Trip.TripID)-4:]}); err != nil {
						return err
					}
					told = true
				}
			}
			if age < 6 {
				continue
			}
			on(5)
			v := r.Veteran
			if n%5 == 2 {
				v.SeenOn, v.LowIncome = "", ""
			}
			if _, err := s.Person(ctx, a, r.Trip.PatientID, &v, by); err != nil {
				return err
			}
			if age < 12 || n%5 == 2 {
				continue
			}
			on(11)
			c, err := s.Trip(ctx, a, r.Trip.TripID)
			if err != nil {
				return err
			}
			y := c.Stay
			y.ServiceConnected, y.LeftOn, y.Crisis = r.Stay.ServiceConnected, r.Stay.LeftOn, r.Stay.Crisis
			if age > 25 && y.HospitalTold != "" {
				y.VADecision, y.OthersPaid = r.Hospital(told), r.Stay.OthersPaid
			}
			if c, err = s.Stay(ctx, a, r.Trip.TripID, &y, by); err != nil {
				return err
			}
			if c.Answer.Stage != "open" || c.Answer.Order.First == "others" || age < 14 {
				continue
			}
			if err := event(on(13), way.Event{Kind: "claim", Cents: r.Trip.ChargeCents, Number: "VA-" + r.Trip.TripID}); err != nil {
				return err
			}
			if age < 40 || n%6 == 5 {
				if age > 30 && n%6 == 5 {
					if err := event(on(24), way.Event{Kind: "asked", Text: "The trip report and the itemized bill"}); err != nil {
						return err
					}
				}
				continue
			}
			x := on(38)
			paid, how := r.Decide(at.AddDate(0, 0, 13).Format(way.Day), told)
			e := way.Event{Kind: "paid", Cents: paid, Way: how}
			if paid == 0 {
				e = way.Event{Kind: "refused", Why: []string{"no_hospital", "not_enrolled", "travel", "papers"}[n%4]}
			} else if n%8 == 1 {
				e.Cents = paid * 6 / 10
			}
			if err := event(x, e); err != nil {
				return err
			}
			if paid == 0 && n%3 == 0 && age > 50 {
				if err := event(on(48), way.Event{Kind: "review", Review: "supplemental", Text: "With the hospital's claim number"}); err != nil {
					return err
				}
			}
		}
	}
	s.Now = real
	return s.Tick(ctx)
}
