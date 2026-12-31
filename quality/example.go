package main

import (
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"time"

	"loadedmile/quality/sample"
	"loadedmile/quality/server"
)

// samplePIN opens the made-up people's accounts. They hold nothing real.
const samplePIN = "246810"

// addSample makes a year and a bit of made-up work, once: charts day by day, with the
// reviews that a small team would have done on them.
func addSample(ctx context.Context, s *server.Server) error {
	const agency = "BAY"
	var there bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM quality.people WHERE agency_id=$1)`, agency).Scan(&there); err != nil || there {
		return err
	}
	log.Print("making a year of made-up charts; this takes a minute")
	if err := s.AddAgency(ctx, agency, "Bayline EMS"); err != nil {
		return err
	}
	for _, c := range sample.Crew {
		if err := s.NameCrew(ctx, agency, c.ID, c.Name); err != nil {
			return err
		}
	}
	people := map[string]*server.Person{}
	for _, p := range []server.Person{{UserID: "MD-1", Name: "Dr. Robin Sample", Role: "director"}, {UserID: "QA-1", Name: "Sam Placeholder", Role: "reviewer"}, {UserID: "BAY-105", Name: "Emery Testwood", Role: "reviewer", CrewID: "BAY-105"},
		{UserID: "BAY-101", Name: "Avery Sample", Role: "crew", CrewID: "BAY-101"}, {UserID: "BAY-109", Name: "Indigo Specimen", Role: "crew", CrewID: "BAY-109"}} {
		p.AgencyID = agency
		got, err := s.SavePerson(ctx, nil, p, samplePIN)
		if err != nil {
			return err
		}
		people[p.UserID] = got
	}
	set := server.Usual()
	set.Goals = map[string]int{"Stroke-01": 95, "Pediatrics-03b": 95, "Trauma-01": 90, "Respiratory-02": 95}
	if err := s.SaveSettings(ctx, people["MD-1"], 0, set); err != nil {
		return err
	}
	real := s.Now
	defer func() { s.Now = real }()
	now := real().In(s.Zone)
	day := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, s.Zone).AddDate(-1, -1, 0)
	first := day
	r := rand.New(rand.NewPCG(26, 7))
	n := 0
	for ; day.Before(now); day = day.AddDate(0, 0, 1) {
		clock := day.Add(20 * time.Hour)
		if clock.After(now) {
			clock = now
		}
		s.Now = func() time.Time { return clock }
		for range 4 + r.IntN(5) {
			start := day.Add(time.Duration(r.IntN(24*60)) * time.Minute)
			if start.After(now.Add(-3 * time.Hour)) {
				continue
			}
			n++
			month := (day.Year()-first.Year())*12 + int(day.Month()-first.Month())
			b, wrong, err := sample.File(sample.Likely(r, n, month, start))
			if err != nil || len(wrong) > 0 {
				return fmt.Errorf("a made-up chart is wrong: %v %v", err, wrong)
			}
			if _, err := s.Take(ctx, agency, "", b); err != nil {
				return err
			}
		}
		if err := s.Work(ctx); err != nil {
			return err
		}
		if now.Sub(day) > 6*24*time.Hour && day.Weekday() != time.Sunday {
			if err := review(ctx, s, r, people, 2+r.IntN(4)); err != nil {
				return err
			}
		}
	}
	return nil
}

var (
	praise = []string{"Good, clear chart. Thank you.", "Quick 12-lead and a calm handover. Well done.", "You checked the patient again after the medication and wrote it down. That helps everyone after you."}
	saw    = []string{"One set of vital signs after the medication would have shown how the patient did.", "The narrative says oxygen was given and the medication list does not have it.", "The first set of vital signs came late in the call."}
)

// lesson is a message that fits the call.
func lesson(w *server.Whole) string {
	for _, m := range w.Measures {
		switch {
		case m.ID == "Pediatrics-03b" && !m.Met:
			return "The weight is not on the chart. For children it is what the dose rests on, so please write it down before the medication."
		case m.ID == "Trauma-03" && !m.Met:
			return "The pain did not get lower on the chart, or was not asked again. A second number shows whether the treatment helped."
		case m.ID == "Stroke-01" && !m.Met:
			return "No stroke scale is on the chart. The hospital uses it to compare with what they see."
		}
	}
	return "Some time passed between the first and second set of vital signs. After any treatment, a new set in 5 to 10 minutes shows how the patient did."
}

// review does what a reviewer would do with a few charts.
func review(ctx context.Context, s *server.Server, r *rand.Rand, people map[string]*server.Person, most int) error {
	set := server.Usual()
	for range most {
		p := people[[]string{"QA-1", "QA-1", "BAY-105", "MD-1"}[r.IntN(4)]]
		trip, err := s.Next(ctx, p)
		if err != nil { // nothing is waiting
			return nil //nolint:nilerr // that is what a quiet day looks like
		}
		w, err := s.Look(ctx, p, trip)
		if err != nil {
			return err
		}
		outcome := "good"
		if x := r.Float64(); x < 0.16 {
			outcome = "learn"
		} else if x < 0.18 && p.Role == "director" {
			outcome = "concern"
		}
		answers := []server.Answer{}
		wrong := r.IntN(len(set.Questions))
		for i, q := range set.Questions {
			a := server.Answer{ID: q.ID, Text: q.Text, Answer: "yes"}
			if outcome != "good" && i == wrong {
				a.Answer, a.Note = "no", saw[r.IntN(len(saw))]
			} else if r.Float64() < 0.08 {
				a.Answer = "na"
			}
			answers = append(answers, a)
		}
		if _, err := s.Save(ctx, p, trip, w.Edits, answers); err != nil {
			return err
		}
		if outcome != "good" || r.Float64() < 0.12 {
			words := praise[r.IntN(len(praise))]
			if outcome != "good" {
				words = lesson(w)
			}
			if err := s.Write(ctx, p, trip, "crew", words); err != nil {
				return err
			}
			for _, u := range []string{"BAY-101", "BAY-109"} {
				for _, c := range w.Crew {
					if c == people[u].CrewID && r.Float64() < 0.3 {
						if err := s.Reply(ctx, people[u], trip, "Thank you. I will do that."); err != nil {
							return err
						}
						if r.Float64() < 0.8 {
							if _, err := s.Look(ctx, p, trip); err != nil {
								return err
							}
						}
					}
				}
			}
		}
		if outcome == "concern" {
			id, err := s.NewTask(ctx, p, server.Task{TripID: trip, CrewID: w.Crew[0], What: "Go through this call together at the station", Due: s.Now().AddDate(0, 0, 10).Format(time.DateOnly)})
			if err != nil {
				return err
			}
			if r.Float64() < 0.7 {
				if err := s.DoneTask(ctx, p, id, "Talked it through. Both agreed on what to do next time."); err != nil {
					return err
				}
			}
		}
		if p.Role == "reviewer" && r.Float64() < 0.04 {
			if err := s.SendUp(ctx, p, trip, "Please look at the choice of hospital."); err != nil {
				return err
			}
			continue
		}
		if err := s.Finish(ctx, p, trip, outcome, ""); err != nil {
			return err
		}
	}
	return nil
}
