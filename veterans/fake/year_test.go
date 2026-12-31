package fake

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"loadedmile/veterans/way"
)

// An office works made-up trips day by day and does only what the program asks, when it
// asks. A made-up VA with rules of its own decides. It counts what was lost that a claim
// on the right day would have brought, and looks for a veteran billed too early.
func TestYear(t *testing.T) {
	zone, _ := time.LoadLocation("America/Chicago")
	from := time.Date(2026, 1, 5, 0, 0, 0, 0, zone)
	var trips, could, got, never, early, unasked, weekend int
	var couldCents, gotCents, unaskedCents int64
	lost := map[string]int{}
	for seed := range uint64(4) {
		r := rand.New(rand.NewPCG(seed, 9))
		for _, ride := range Make(seed, "BAY", 1500, 180, from) {
			trips++
			best, bestHow := bestOf(&ride)
			cents, how, tooEarly := office(&ride, r)
			if how == "nobody asked" { // insured, and the program leaves it to the agency to ask
				if best > 0 {
					unasked++
					unaskedCents += best
				}
				continue
			}
			if best > 0 {
				could++
				couldCents += best
			}
			gotCents += cents
			if cents > 0 {
				got++
			}
			if tooEarly {
				early++
			}
			if cents < best && !told72(&ride) && bestHow == "travel" {
				weekend++
				continue
			}
			if cents < best {
				lost[bestHow+" as "+how]++
				if len(lost) < 12 && lost[bestHow+" as "+how] == 1 {
					t.Logf("lost %d of %d (%s, came as %q): %+v %+v %+v rating %d", best-cents, best, bestHow, how, ride.Trip, ride.Veteran, ride.Stay, *ride.Veteran.Rating)
				}
			}
			if cents > best {
				never++
			}
		}
	}
	t.Logf("%d trips. VA could pay %d of them, %s; it paid %d, %s. Lost: %v. Billed while VA would still have paid: %d. Insured and never asked: %d, %s. The 72 hours ran out on a weekend: %d", trips, could, way.Dollars(couldCents), got, way.Dollars(gotCents), lost, early, unasked, way.Dollars(unaskedCents), weekend)
	if early > 0 || never > 0 {
		t.Error("a veteran was billed although VA would have paid")
	}
	if gotCents*1000 < couldCents*985 {
		t.Error("too much was lost")
	}
}

// told72 is whether the office was open at least once between the first morning and the
// end of the 72 hours, or the hospital told VA itself.
func told72(r *Ride) bool {
	at, _ := time.Parse(time.RFC3339, r.Trip.PickedUpAt)
	if h, err := time.Parse(time.RFC3339, r.Stay.ToldAt); err == nil && !h.After(at.Add(way.Hours)) {
		return true
	}
	for n := 1; ; n++ {
		m := time.Date(at.Year(), at.Month(), at.Day()+n, 9, 0, 0, 0, at.Location())
		if m.After(at.Add(way.Hours)) {
			return false
		}
		if m.Weekday() != time.Saturday && m.Weekday() != time.Sunday {
			return true
		}
	}
}

// bestOf is the most VA pays for a claim on any day, told in time.
func bestOf(r *Ride) (best int64, how string) {
	told := r.Trip.Emergency && r.Trip.To.Kind != "va"
	for _, n := range []int{5, 20, 30, 60, 90, 100, 150, 180, 220, 280, 340} {
		if c, h := r.Decide(way.Add(r.Trip.PickedUpAt[:10], n), told); c > best {
			best, how = c, h
		}
	}
	return best, how
}

func office(r *Ride, dice *rand.Rand) (cents int64, how string, early bool) {
	trip, v, s, es := r.Sent, way.Veteran{}, way.Stay{}, []way.Event{}
	at, _ := time.Parse(time.RFC3339, trip.PickedUpAt)
	told := false
	if r.Stay.HospitalTold == "yes" {
		x, _ := time.Parse(time.RFC3339, r.Stay.ToldAt)
		told = !x.After(at.Add(way.Hours))
	}
	asked := map[string]time.Time{}
	for day := 1; day <= 800; day++ {
		now := time.Date(at.Year(), at.Month(), at.Day()+day, 9, 0, 0, 0, at.Location())
		today := now.Format(way.Day)
		if s.VADecision == "" && day >= 40 && v.Veteran == "yes" { // the hospital's claim comes back
			s.VADecision, s.LeftOn, s.OthersPaid = r.Hospital(told), r.Stay.LeftOn, r.Stay.OthersPaid
		}
		if len(trip.Payers) > 0 && trip.Payers[0].State == "open" && day >= 35 {
			trip.Payers = append([]way.Payer{}, trip.Payers...)
			trip.Payers[0].State, trip.Payers[0].PaidCents = "paid", 40_000
		}
		for range 6 { // one answer leads to the next task on the same day
			before := len(es)
			was := [2]any{v, s}
			a := way.Look(&trip, &v, &s, es, now)
			if a.Stage == "unasked" {
				return 0, "nobody asked", false
			}
			if a.Bill.May == "yes" {
				for _, n := range []int{0, 20, 60, 150, 300} { // would a claim now or later still bring something?
					if c, _ := r.Decide(way.Add(today, n), told); c > 0 {
						return 0, "billed", true
					}
				}
				return 0, "none", false
			}
			for _, x := range a.Tasks {
				// Someone works through the list every working day; an answer takes up to 8 days.
				if now.Weekday() == time.Saturday || now.Weekday() == time.Sunday {
					break
				}
				k := x.Code + x.Text
				if asked[k].IsZero() {
					asked[k] = now.AddDate(0, 0, dice.IntN(8))
				}
				if now.Before(asked[k]) && x.Code != "tell_va" && x.Code != "ask_hospital" && len(x.By) == 10 {
					continue
				}
				switch x.Code {
				case "ask_veteran":
					v.Veteran = r.Veteran.Veteran
				case "ask_hospital":
					s.HospitalTold = "no"
					if h, _ := time.Parse(time.RFC3339, r.Stay.ToldAt); r.Stay.HospitalTold == "yes" && h.Before(now) {
						s.HospitalTold, s.ToldAt = "yes", r.Stay.ToldAt
					}
				case "tell_va":
					es = append(es, way.Event{Kind: "told", On: now.Format(time.RFC3339)})
					told = true
				case "find_out":
					switch x.Text {
					case way.Questions["enrolled"]:
						v.Enrolled = r.Veteran.Enrolled
					case way.Questions["seen_on"]:
						v.SeenOn = r.Veteran.SeenOn
					case way.Questions["rating"]:
						v.Rating = r.Veteran.Rating
					case way.Questions["hospital_told"]:
						s.HospitalTold = "no"
						if h, _ := time.Parse(time.RFC3339, r.Stay.ToldAt); r.Stay.HospitalTold == "yes" && h.Before(now) {
							s.HospitalTold, s.ToldAt = "yes", r.Stay.ToldAt
						}
					case way.Questions["permanent"]:
						v.Permanent = r.Veteran.Permanent
					case way.Questions["pension"]:
						v.Pension = r.Veteran.Pension
					case way.Questions["low_income"]:
						v.LowIncome = r.Veteran.LowIncome
					case way.Questions["service_connected"]:
						s.ServiceConnected = r.Stay.ServiceConnected
					case way.Questions["crisis"]:
						s.Crisis = r.Stay.Crisis
					case way.Questions["others_done"]:
						if r.Stay.OthersDone > today {
							continue // nothing to say yet
						}
						s.OthersDone = r.Stay.OthersDone
					}
				case "paper":
					v.VANumber = r.Veteran.VANumber
					if v.VANumber == "" {
						v.VANumber = "0000000000V000000"
					}
				case "send_claim":
					// The office sends it once nothing is left to find out, or a week before the last day.
					if len(a.Tasks) > 1 && way.Add(today, 7) < x.By {
						continue
					}
					es = append(es, way.Event{Kind: "claim", On: today, Cents: trip.ChargeCents})
				case "review", "decide_late":
					// The refusal is worked once more when another way is still in time.
					if x.Code == "review" && slices.ContainsFunc(a.Tasks, func(t way.Task) bool { return t.Code == "find_out" }) {
						continue // something is still to be found out
					}
					if x.Code == "review" && len(a.Notes) > 0 && day < 700 {
						es = append(es, way.Event{Kind: "claim", On: today, Cents: trip.ChargeCents})
						continue
					}
					return 0, x.Code, false
				}
				break
			}
			if len(es) == before && was == [2]any{v, s} {
				break
			}
		}
		if n := len(es); n > 0 && es[n-1].Kind == "claim" && way.Add(es[n-1].On, 25) <= today {
			c, h := r.Decide(es[n-1].On, told)
			if c > 0 {
				return c, h, false
			}
			es = append(es, way.Event{Kind: "refused", On: today, Why: "other"})
		}
	}
	return 0, "never ended", false
}
