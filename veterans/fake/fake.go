// Package fake makes up veterans, trips and a VA that decides claims. No person, hospital
// or number here is real.
package fake

import (
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/veterans/way"
)

// Ride is a trip with everything that is true about it, also what nobody has asked yet.
type Ride struct {
	Sent    way.Trip // what billing knows on the next morning
	Trip    way.Trip // the same with every fact right
	Veteran way.Veteran
	Stay    way.Stay
}

var (
	last  = []string{"Garrity", "Oakley", "Quintero", "Thibodeaux", "Ravenel", "Núñez", "O'Hara", "Pruett", "Lindqvist", "Tran", "Castellanos", "Boone"}
	given = []string{"Inez", "Otis", "Ruby", "Dale", "Pearl", "Hollis", "Ada", "Vernon", "Mercy", "Clyde", "Luis", "Nell"}
	towns = []string{"Elmer", "Quail Bend", "Marlow", "Sutter Creek"}
	whys  = []string{"Chest pain", "Short of breath since the morning", "Fell and can not stand", "Weak on one side", "Fever and confusion", "Strong belly pain"}
)

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// Make gives n rides, spread over days from the first day on.
func Make(seed uint64, agency string, n, days int, from time.Time) []Ride {
	r := rand.New(rand.NewPCG(seed, 38))
	one := func(s []string) string { return s[r.IntN(len(s))] }
	p := func(x float64) bool { return r.Float64() < x }
	zone := from.Location()
	out := make([]Ride, 0, n)
	for i := range n {
		at := time.Date(from.Year(), from.Month(), from.Day()+i*days/n, r.IntN(24), r.IntN(60), 0, 0, zone)
		d := at.Format(way.Day)
		town := one(towns)
		t := way.Trip{AgencyID: agency, TripID: fmt.Sprintf("%s-26-%05d", agency, 101+i*7), PatientID: fmt.Sprintf("P-%05d", 3000+i), LastName: one(last), FirstName: one(given),
			BirthDate: fmt.Sprintf("%d-%02d-%02d", 1938+r.IntN(55), 1+r.IntN(12), 1+r.IntN(28)), Sex: "M", PickedUpAt: at.Format(time.RFC3339),
			From: way.Place{Kind: "home", Street: fmt.Sprint(10+r.IntN(900), " Quail Ave"), City: town, State: "TX", ZIP: "77001"}, Emergency: true, Reason: one(whys), RequestedBy: "The patient's daughter, by 911", WhyNotVA: "The nearest VA hospital is 48 miles away; the closest emergency room was used",
			Report: true, ChargeCents: int64(90_000 + r.IntN(90_000)), MedicareCents: int64(45_000 + r.IntN(25_000)), Payers: []way.Payer{}}
		if p(0.12) {
			t.Sex = "F"
		}
		t.To = way.Place{Name: town + " Community Hospital", Kind: "hospital", NPI: "1234567893", Phone: "281-555-0140", Street: "1 Bay Rd", City: town, State: "TX", ZIP: "77002"}
		served := p(0.72)
		t.Veteran = yes(served)
		ride := Ride{Trip: t}
		v, s := &ride.Veteran, &ride.Stay
		v.Veteran = yes(served)
		stay := r.IntN(9)
		s.LeftOn = way.Add(d, stay)
		if served {
			enrolled := p(0.8)
			v.Enrolled = yes(enrolled)
			rating := 0
			if p(0.5) {
				rating = 10 * (1 + r.IntN(10))
			}
			v.Rating = &rating
			v.Permanent, v.Pension, v.LowIncome = yes(rating == 100 && p(0.7)), yes(rating == 0 && p(0.12)), yes(p(0.15))
			s.ServiceConnected = yes(rating > 0 && p(0.35))
			if enrolled && p(0.93) {
				v.SeenOn = way.Add(d, -(5 + r.IntN(900)))
			} else {
				v.SeenOn = way.Add(d, -(1000 + r.IntN(3000)))
			}
			if enrolled {
				v.VANumber = fmt.Sprintf("10%08dV%06d", r.IntN(100_000_000), r.IntN(1_000_000))
			}
			switch {
			case p(0.08):
				t.Emergency, t.Reason = false, "Ride to an appointment at VA, can not sit"
				t.To = way.Place{Name: "Harbor VA Medical Center", Kind: "va", Phone: "713-555-0177", Street: "2002 Harbor Blvd", City: "Houston", State: "TX", ZIP: "77030"}
				if p(0.8) {
					t.Approval = &way.Approval{Number: fmt.Sprintf("VA%07d", r.IntN(10_000_000)), From: way.Add(d, -20), To: way.Add(d, 40)}
				}
			case p(0.1):
				t.To = way.Place{Name: "Harbor VA Medical Center", Kind: "va", Phone: "713-555-0177", Street: "2002 Harbor Blvd", City: "Houston", State: "TX", ZIP: "77030"}
			}
		} else {
			zero := 0
			v.Enrolled, v.Rating, v.Permanent, v.Pension, v.LowIncome, s.ServiceConnected = "no", &zero, "no", "no", "no", "no"
		}
		s.HospitalTold = yes(served && t.To.Kind == "hospital" && p(0.55))
		if s.HospitalTold == "yes" {
			s.ToldAt = at.Add(time.Duration(2+r.IntN(90)) * time.Hour).Format(time.RFC3339)
		}
		s.Crisis = yes(served && t.To.Kind == "hospital" && p(0.02))
		t.Crisis = s.Crisis == "yes"
		s.OthersPaid = "no"
		if p(0.35) {
			t.Payers = append(t.Payers, way.Payer{Name: "Medicare", Kind: "medicare", State: "open"})
		} else if p(0.15) {
			t.Payers = append(t.Payers, way.Payer{Name: "Lone Prairie Health Plan", Kind: "plan", State: "refused", RefusedWhy: "not_covered"})
			s.OthersPaid = "yes"
		}
		if p(0.05) {
			t.Injury = "auto"
			s.OthersDone = way.Add(d, 60+r.IntN(200))
		}
		ride.Trip = t
		// What the crew and the hospital's face sheet did not say.
		c := t
		c.Payers = append([]way.Payer{}, t.Payers...)
		if p(0.45) && c.Approval == nil && c.To.Kind != "va" {
			c.Veteran = ""
		} else if served && enrolledNumber(v) != "" && p(0.4) {
			c.VANumber = v.VANumber
		}
		ride.Sent = c
		out = append(out, ride)
	}
	return out
}

func enrolledNumber(v *way.Veteran) string { return v.VANumber }

// Hospital is what VA decides about the hospital's own bill, once it has it. told is
// whether VA heard within 72 hours.
func (r *Ride) Hospital(told bool) string {
	v, s := &r.Veteran, &r.Stay
	switch {
	case v.Veteran != "yes" || r.Trip.To.Kind == "va":
		return ""
	case told && v.Enrolled == "yes":
		return "approved"
	case s.ServiceConnected == "yes" || v.Permanent == "yes":
		return "service"
	case v.Enrolled == "yes" && r.recent() && s.OthersPaid != "yes" && !r.covered():
		return "other"
	}
	return "refused"
}

func (r *Ride) recent() bool {
	at, _ := time.Parse(time.RFC3339, r.Trip.PickedUpAt)
	seen, err := time.Parse(way.Day, r.Veteran.SeenOn)
	return err == nil && seen.AddDate(2, 0, 0).Format(way.Day) >= at.Format(way.Day)
}

func (r *Ride) covered() bool {
	for _, p := range r.Trip.Payers {
		if p.State != "refused" {
			return true
		}
	}
	return false
}

// Decide is VA's answer to a claim that comes on a day: the most it pays under any law, or
// nothing. It is written from the rules on its own and shares nothing with package way.
func (r *Ride) Decide(on string, told bool) (cents int64, how string) {
	t, v, s := &r.Trip, &r.Veteran, &r.Stay
	if v.Veteran != "yes" {
		return 0, ""
	}
	at, _ := time.Parse(time.RFC3339, t.PickedUpAt)
	trip, _ := time.Parse(way.Day, at.Format(way.Day))
	came, _ := time.Parse(way.Day, on)
	age := int(came.Sub(trip).Hours()) / 24
	if t.Approval != nil && age <= 180 {
		return t.ChargeCents, "approved"
	}
	if !t.Emergency {
		return 0, ""
	}
	h := r.Hospital(told)
	benefit := *v.Rating >= 30 || s.ServiceConnected == "yes" || v.Pension == "yes" || v.LowIncome == "yes"
	if age <= 30 && benefit && (t.To.Kind == "va" || h == "approved" || h == "service") {
		return t.ChargeCents, "travel"
	}
	if t.To.Kind == "va" {
		return 0, ""
	}
	if (s.ServiceConnected == "yes" || v.Permanent == "yes") && !came.After(trip.AddDate(2, 0, 0)) {
		return t.ChargeCents, "service"
	}
	if s.Crisis == "yes" && age <= 180 {
		return min(t.ChargeCents, (t.MedicareCents*7+5)/10), "crisis"
	}
	end, _ := time.Parse(way.Day, s.LeftOn)
	if t.Injury != "" {
		if on < s.OthersDone {
			return 0, "" // somebody else may still pay
		}
		if d, err := time.Parse(way.Day, s.OthersDone); err == nil && d.After(end) {
			end = d
		}
	}
	if v.Enrolled == "yes" && r.recent() && !r.covered() && s.ServiceConnected != "yes" && v.Permanent != "yes" && (h == "other" || h == "approved" || h == "refused" && s.OthersPaid == "yes") && int(came.Sub(end).Hours())/24 <= 90 {
		return min(t.ChargeCents, (t.MedicareCents*7+5)/10), "other"
	}
	return 0, ""
}
