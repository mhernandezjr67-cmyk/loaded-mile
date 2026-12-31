// Package fake makes up a membership program with households and rides. Every name,
// address and number in it is invented.
package fake

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/members/plan"
	"loadedmile/members/store"
)

var (
	lasts   = []string{"Abernathy", "Bracken", "Castellane", "Dunmore", "Eastwick", "Fairburn", "Galloway", "Hollis", "Ivers", "Jessup", "Killebrew", "Lindqvist", "McAllister", "Norwood", "Oakes", "Pemberton", "Quintana", "Ravenel", "Stroud", "Tillman", "Underhill", "Vance", "Whitlock", "Yarborough", "Zamorano"}
	firsts  = []string{"Ada", "Bram", "Consuelo", "Delphine", "Edgar", "Flora", "Gideon", "Hester", "Ignacio", "Junie", "Kermit", "Lucinda", "Milo", "Nadia", "Ottilie", "Percy", "Rosalind", "Silas", "Tobias", "Verity"}
	streets = []string{"Alder", "Birch", "Cedar", "Dogwood", "Elm", "Foxglove", "Juniper", "Magnolia", "Pecan", "Sumac"}
)

// Program is a program in order for a period that began a while ago.
func Program(agency, today string, daysIn, days int) *plan.Program {
	from := plan.Add(today, -daysIn)
	to := plan.Add(from, days-1)
	return &plan.Program{AgencyID: agency, Name: "Bayou Ridge EMS Membership", Terms: plan.Terms{Emergency: true, NonEmergency: true, UninsuredOff: 40, MostPeople: 8},
		ApprovedOn: plan.Add(from, -120), Contract: plan.Add(from, -150), ReviewedOn: plan.Add(today, -40),
		Areas: []plan.Area{{AreaID: "RIDGE", Name: "Ridge County", Kind: "county", PermittedBy: "County Judge Hollis Vance", PermittedOn: plan.Add(from, -140), Primary: true},
			{AreaID: "ELMER", Name: "Town of Elmer", Kind: "town", PermittedBy: "Mayor Ada Stroud", PermittedOn: plan.Add(from, -130), NoticeSentOn: plan.Add(from, -75)}},
		Adverts: []plan.Advert{{Name: "Flyer in the water bill", SentOn: plan.Add(from, -80)}}, Bonds: []plan.Bond{{Number: "SB-0099417", Cents: 5_000_000, From: plan.Add(from, -60), To: plan.Add(to, 60)}},
		Periods:    []plan.Period{{PeriodID: "YEAR-1", EnrollFrom: plan.Add(from, -45), EnrollTo: plan.Add(to, -30), CoverFrom: from, CoverTo: to, Prices: map[string]int64{"household": 6500, "person": 4500}, DatesSentOn: plan.Add(from, -60)}},
		TotalsSent: []plan.Total{}}
}

// Demo fills a store with one program, about 260 households and their rides.
func Demo(ctx context.Context, s *store.Store) error {
	today := s.Today()
	t, err := time.Parse(plan.Day, today)
	if err != nil {
		return err
	}
	p := Program("BAY", today, 240, 365)
	p.TotalsSent = []plan.Total{{Year: t.Year() - 1, SentOn: plan.Add(today, -10)}}
	if err := s.Save(ctx, p, 0, "demo"); err != nil {
		return err
	}
	r := rand.New(rand.NewPCG(4, 4))
	x := p.Periods[0]
	for i := range 260 {
		last := lasts[r.IntN(len(lasts))]
		m := &plan.Membership{AgencyID: "BAY", MembershipID: fmt.Sprintf("M-%04d", 1001+i), PeriodID: x.PeriodID, AreaID: "RIDGE", Kind: "household", NoMedicaid: true, Address: fmt.Sprintf("%d %s St, Ridge, TX 77%03d", 100+r.IntN(9000), streets[r.IntN(len(streets))], r.IntN(1000)), Phone: fmt.Sprintf("555-01%02d", r.IntN(100))}
		if i%6 == 0 {
			m.AreaID = "ELMER"
		}
		for k := range 1 + r.IntN(3) {
			age := 25 + r.IntN(65)
			m.People = append(m.People, plan.Person{Name: last + ", " + firsts[(i*3+k*7)%len(firsts)], DOB: plan.Add(today, -age*365-r.IntN(365)), Medicare: age >= 65})
		}
		if len(m.People) == 1 {
			m.Kind = "person"
		}
		on := plan.Add(x.EnrollFrom, r.IntN(90))
		m.EnrolledOn = on
		h, err := s.Enroll(ctx, m, "demo")
		if err != nil {
			return fmt.Errorf("%s: %w", m.MembershipID, err)
		}
		if i%23 != 5 {
			if h, err = s.Pay(ctx, "BAY", m.MembershipID, "", on, fmt.Sprintf("Check %d", 1000+i), h.FeeCents, "demo"); err != nil {
				return err
			}
		}
		for range r.IntN(9) / 7 { // about one household in four rides
			q := h.People[r.IntN(len(h.People))]
			day := plan.Add(h.CoverFrom, 1+r.IntN(max(1, plan.Days(h.CoverFrom, today)-2)))
			trip := &plan.Trip{TripID: fmt.Sprintf("BAY-26-%05d", 20000+i), PatientName: q.Name, PatientDOB: q.DOB, TripDate: day, Emergency: r.IntN(3) > 0, Payer: "other", Decided: plan.Days(day, today) > 45, Need: "yes", ChargeCents: 95000 + r.Int64N(60000)}
			if q.Medicare {
				trip.Payer, trip.CoinsuranceCents = "medicare", 7800+r.Int64N(3500)
			} else if r.IntN(6) == 0 {
				trip.Payer = "none"
			} else {
				trip.DeductibleCents, trip.CopayCents = r.Int64N(30000), 5000
			}
			if _, err := s.Ask(ctx, "BAY", trip, true, "demo"); err != nil {
				return err
			}
		}
	}
	return nil
}
