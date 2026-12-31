// Package fake makes up patients who died or went bankrupt. No person, court or number
// here is real.
package fake

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/estates/law"
	"loadedmile/estates/store"
)

var (
	last    = []string{"Garrity", "Oakley", "Quintero", "Thibodeaux", "Ravenel", "Núñez", "O'Hara", "Pruett", "Lindqvist", "Tran", "Castellanos", "Boone"}
	given   = []string{"Inez", "Otis", "Ruby", "Dale", "Pearl", "Hollis", "Ada", "Vernon", "Mercy", "Clyde", "Luis", "Nell"}
	county  = []string{"Harris", "Galveston", "Brazoria", "Chambers"}
	example = "Pat Example"
)

// Demo fills an empty database with matters of two agencies, worked on as an office would.
func Demo(ctx context.Context, s *store.Store) error {
	real := s.Now
	defer func() { s.Now = real }()
	today := real().In(store.Zone)
	on := func(d string) { // work done on a day in the past
		x, _ := time.ParseInLocation(law.Day, d, store.Zone)
		x = x.Add(15 * time.Hour)
		if x.After(today) {
			x = today
		}
		s.Now = func() time.Time { return x }
	}
	now := today.Format(law.Day)
	for i, a := range []string{"BAY", "LNC"} {
		s.Now = real
		r := rand.New(rand.NewPCG(uint64(31+i), 5))
		set := law.Settings{Name: []string{"Bayline EMS", "Lone Creek Ambulance District"}[i], Address: "1 Dock St, Elmer, TX 77001", Phone: "281-555-0100", Government: i == 1, SmallCents: 15_000}
		if err := s.Save(ctx, a, &set, example); err != nil {
			return err
		}
		for n := range 34 - 14*i {
			ago := 20 + r.IntN(500)
			began := law.Add(now, -ago)
			m := &law.Matter{PatientID: fmt.Sprintf("P-%05d", 5000+n), LastName: last[r.IntN(len(last))], FirstName: given[r.IntN(len(given))]}
			var ds []law.Debt
			for k := range 1 + r.IntN(3) {
				c := int64(6_000 + r.IntN(110_000))
				ds = append(ds, law.Debt{TripID: fmt.Sprintf("%s-26-%05d", a, 100+n*10+k), Day: law.Add(began, -(k*90 + r.IntN(25))), ChargeCents: c + 40_000, BalanceCents: c, Insurance: "done"})
			}
			if n%11 == 3 {
				ds[0].Insurance = "open"
			}
			heard := law.Add(began, 3+r.IntN(20))
			on(heard)
			if n%3 == 1 {
				chapter := []int{7, 13, 7, 7}[r.IntN(4)]
				m.Kind, m.Bankruptcy = "bankruptcy", &law.Bankruptcy{Chapter: chapter, FiledOn: began, LearnedOn: heard, CaseNumber: fmt.Sprintf("26-3%04d", r.IntN(10000)), Court: "U.S. Bankruptcy Court, Southern District of Texas"}
				c, _, err := s.Open(ctx, a, m, ds, example)
				if err != nil {
					return err
				}
				if ago < 40 || n%5 == 0 {
					continue
				}
				b := *c.Bankruptcy
				b.Listed = "yes"
				if chapter == 7 {
					b.Assets = []string{"none", "none", "yes"}[r.IntN(3)]
					if b.Assets == "yes" {
						b.BarOn = law.Add(began, 130)
					}
				}
				if ago > 160 && chapter == 7 && b.Assets == "none" {
					b.DischargedOn = law.Add(began, 120)
					on(law.Add(began, 125))
				}
				if c, err = s.Facts(ctx, a, c.MatterID, c.Version, nil, &b, example); err != nil {
					return err
				}
				if b.DischargedOn != "" && n%2 == 0 {
					if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "close", On: law.Add(began, 125), Why: "discharged"}, example); err != nil {
						return err
					}
				} else if c.Answer.Stage == "claim" && n%4 != 1 && ago > 60 {
					on(law.Add(began, 55))
					if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "claim", On: law.Add(began, 55), Cents: max(1, c.Answer.Owed), How: "court"}, example); err != nil {
						return err
					}
				}
				continue
			}
			m.Kind, m.Estate = "estate", &law.Estate{DiedOn: began, Proof: []string{"hospital", "family", "certificate"}[r.IntN(3)], County: county[r.IntN(len(county))], State: "TX"}
			if n == 9 {
				m.Estate.State, m.Estate.County = "LA", "Calcasieu"
			}
			c, _, err := s.Open(ctx, a, m, ds, example)
			if err != nil {
				return err
			}
			if ago < 45 || n == 9 {
				continue
			}
			look := law.Add(began, 32)
			on(look)
			if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "looked", On: look}, example); err != nil {
				return err
			}
			e := *c.Estate
			if e.Found = "none"; n%4 == 0 { // the office looks on when the program asks
				for _, k := range []int{88, 178, 362} {
					if day := law.Add(began, k); day < now {
						on(day)
						if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "looked", On: day}, example); err != nil {
							return err
						}
					}
				}
				continue
			}
			switch e.Found = []string{"open", "open", "open", "small"}[r.IntN(4)]; e.Found {
			case "open":
				e.Administration = []string{"independent", "independent", "dependent"}[r.IntN(3)]
				e.CaseNumber, e.Court = fmt.Sprint("PR-", 1000+r.IntN(9000)), "Probate Court of "+e.County+" County"
				e.Representative, e.RepAddress = given[r.IntN(len(given))]+" "+m.LastName, "10 Quail Ave, Elmer, TX 77001"
				e.LettersOn = law.Add(began, 28)
				if r.IntN(2) == 0 {
					e.NoticeOn = look
				}
			}
			if c, err = s.Facts(ctx, a, c.MatterID, c.Version, &e, nil, example); err != nil {
				return err
			}
			if e.Found == "small" && ago > 75 {
				on(law.Add(began, 70))
				if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "close", On: law.Add(began, 70), Why: "lawyer"}, example); err != nil {
					return err
				}
			}
			if e.Found != "open" || ago < 70 || n%5 == 0 {
				continue
			}
			filed := law.Add(began, 60)
			on(filed)
			if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "claim", On: filed, Cents: c.Answer.Owed, How: "representative", Text: "Certified mail"}, example); err != nil {
				return err
			}
			if ago < 150 || n%4 == 2 {
				continue
			}
			yes := law.Add(began, 85)
			on(yes)
			if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "allowed", On: yes, Cents: c.Answer.Owed}, example); err != nil {
				return err
			}
			if n%2 == 0 || ago > 260 {
				on(law.Add(began, 140))
				if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "paid", On: law.Add(began, 140), Cents: c.Answer.Owed * int64(6+r.IntN(5)) / 10}, example); err != nil {
					return err
				}
				if ago > 220 {
					on(law.Add(began, 200))
					if _, err := s.Event(ctx, a, c.MatterID, &law.Event{Kind: "close", On: law.Add(began, 200), Why: "paid"}, example); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
