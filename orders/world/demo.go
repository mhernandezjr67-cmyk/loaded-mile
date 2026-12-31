package world

import (
	"context"
	"fmt"
	"time"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
)

var setup = &desk.Office{ID: "setup", Name: "Setup", Look: []string{"*"}, Work: []string{"*"}, Manage: []string{"*"}}

func addPlaces(ctx context.Context, s *desk.Service, agency string) error {
	var l []desk.Place
	for _, p := range Places {
		l = append(l, desk.Place(p))
	}
	return s.SetPlaces(ctx, agency, l, []desk.Payer{{ID: "PAY-MCR", Name: "Medicare", Kind: "medicare"}, {ID: "PAY-MCD", Name: "Texas Medicaid", Kind: "medicaid"}})
}

// Demo makes one agency with three facilities, their people and some orders, and says how to sign in.
func Demo(ctx context.Context, s *desk.Service, say func(string, ...any)) error {
	if err := s.PutAgency(ctx, desk.Agency{ID: "AG01", Name: "Bluebonnet Sample EMS", Phone: "555-0100", Dispatcher: Dispatcher}); err != nil {
		return err
	}
	if err := addPlaces(ctx, s, "AG01"); err != nil {
		return err
	}
	say("%-28s %-26s %-18s %s", "Email", "Who", "Password", "Key for the authenticator app")
	people := map[string]*desk.Person{}
	for _, f := range []struct {
		place, phone string
		people       []desk.Person
	}{
		{"PLC-CEDAR", "555-0110", []desk.Person{{Name: "Nora Sample", Email: "nora@cedar.example", Credential: "RN", Leads: true}, {Name: "Carl Sample", Email: "carl@cedar.example"}, {Name: "Dana Sample", Email: "dana@cedar.example", Credential: "MD"}}},
		{"PLC-MERCY", "555-0120", []desk.Person{{Name: "Casey Sample", Email: "casey@mercy.example", Credential: "CM", Leads: true}}},
		{"PLC-RIVER", "555-0130", []desk.Person{{Name: "Remy Sample", Email: "remy@river.example", Credential: "RN", Leads: true}}},
	} {
		id, err := s.AddFacility(ctx, setup, "AG01", f.place, f.phone)
		if err != nil {
			return err
		}
		for _, p := range f.people {
			p.Agency, p.Facility = "AG01", id
			l, err := s.AddPerson(ctx, setup, nil, p)
			if err != nil {
				return err
			}
			say("%-28s %-26s %-18s %s", p.Email, p.Name+", "+f.place[4:], l.Password, l.Secret)
			all, err := s.People(ctx, "AG01", id)
			if err != nil {
				return err
			}
			for _, x := range all {
				if x.Email == p.Email {
					people[p.Email] = &x
				}
			}
		}
	}
	a, err := s.Agency(ctx, "AG01")
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(a.Timezone)
	if err != nil {
		return err
	}
	now := s.Clock().In(loc)
	at := func(day, h, m int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+day, h, m, 0, 0, loc)
	}
	bed := need.Answers{Sit: "no", Up: "no", Walk: "no", Needs: []string{"wound"}, Why: "Stroke with weakness on the right side. Deep pressure wound at the tailbone, cannot sit upright.", Lives: "here"}
	walks := need.Answers{Sit: "yes", Up: "yes", Walk: "yes", Needs: []string{}, Why: "Walks with a cane, gets tired after a few steps.", Lives: "here"}
	air := need.Answers{Sit: "no", Up: "no", Walk: "no", Needs: []string{"oxygen", "monitor"}, Why: "Heart failure, short of breath when lying flat, oxygen adjusted by the nurse.", Lives: "here", Weight: 212}
	for _, x := range []struct {
		who, name, born, to string
		day, h, m, back     int // hours until the way back, 0 for none
		weekly              bool
		reason              string
		a                   need.Answers
		order, sign         bool
	}{
		{"nora@cedar.example", "Ada Sample", "1941-05-17", "PLC-RIVER", 1, 6, 30, 5, true, "Dialysis", bed, true, false},
		{"nora@cedar.example", "Ben Sample", "1938-11-02", "PLC-MERCY", 1, 11, 0, 0, false, "Admission for wound surgery", bed, true, true},
		{"carl@cedar.example", "Cora Sample", "1950-01-20", "PLC-EYE", 3, 9, 15, 3, false, "Eye exam", walks, true, false},
		{"carl@cedar.example", "Drew Sample", "1945-07-09", "PLC-MERCY", 2, 13, 0, 4, false, "CT of the chest", air, true, false},
		{"casey@mercy.example", "Eli Sample", "1952-03-30", "PLC-MAPLE", 1, 15, 0, 0, false, "Discharge to the nursing home", bed, true, true},
		{"nora@cedar.example", "Fay Sample", "1936-09-12", "PLC-WOUND", 4, 10, 0, 2, false, "Wound care", bed, false, false},
	} {
		p := people[x.who]
		pick := at(x.day, x.h, x.m)
		seen := pick.Add(45 * time.Minute)
		in := desk.Input{Name: x.name, Born: x.born, Payer: "PAY-MCR", Destination: x.to, Pickup: pick, Appointment: &seen, Reason: x.reason, Answers: x.a}
		if x.back > 0 {
			t := pick.Add(time.Duration(x.back) * time.Hour)
			in.Return = &t
		}
		if x.weekly {
			d := int(pick.Weekday())
			in.Weekdays, in.Until = []int{d, (d + 2) % 7, (d + 4) % 7}, pick.AddDate(0, 0, 42).Format(time.DateOnly)
		}
		id, err := s.Save(ctx, p, "", 0, in)
		if err != nil {
			return fmt.Errorf("%s: %w", x.name, err)
		}
		if !x.order {
			continue
		}
		if err := s.Order(ctx, p, id, 1); err != nil {
			return err
		}
		if x.sign {
			f, err := s.One(ctx, p, id)
			if err != nil {
				return err
			}
			if err := s.Sign(ctx, p, f.Cert.ID, desk.Signing{Typed: p.Name, Hash: f.Cert.Hash, Agree: true, Signer: need.Signer{Employer: "facility", FirstHand: true, WhyNot: "In surgery all day", Physician: "Dana Sample"}}); err != nil {
				return err
			}
		}
	}
	return nil
}
