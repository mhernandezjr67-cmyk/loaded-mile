// Package sample makes a made-up agency with two years of made-up injuries and exposures.
package sample

import (
	"context"
	"math/rand/v2"
	"strconv"
	"time"

	"loadedmile/safety/law"
	"loadedmile/safety/server"
)

// Agency is the made-up agency's ID.
const Agency = "AGY-CEDAR"

var people = []server.Member{
	{StaffID: "CRW-CEDAR-01", Name: "Emery Testwood", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-02", Name: "Casey Placeholder", Kind: "EMT"}, {StaffID: "CRW-CEDAR-03", Name: "Jules Exampleton", Kind: "PARAMEDIC"},
	{StaffID: "CRW-CEDAR-04", Name: "Finley Draft", Kind: "EMT"}, {StaffID: "CRW-CEDAR-05", Name: "Harper Trial", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-06", Name: "Kai Pattern", Kind: "AEMT"},
	{StaffID: "CRW-CEDAR-07", Name: "Devon Mockup", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-08", Name: "Gray Demo", Kind: "EMT"}, {StaffID: "CRW-CEDAR-09", Name: "Indigo Specimen", Kind: "PARAMEDIC"},
	{StaffID: "CRW-CEDAR-10", Name: "Lane Model", Kind: "EMT"}, {StaffID: "CRW-CEDAR-11", Name: "Blair Example", Kind: "EMT"}, {StaffID: "CRW-CEDAR-12", Name: "Avery Sample", Kind: "PARAMEDIC"},
}

type story struct {
	kind, care, doing, happened, harm, object, cause, body string
	away, limited                                          int
	serious                                                bool
}

var stories = []story{
	{"injury", "medical", "Lifting a patient from the bathroom floor", "Felt a sharp pain while standing up with the patient", "Strained lower back", "", "lift", "back", 6, 12, false},
	{"injury", "first_aid", "Loading the stretcher", "The wheel caught and the handle hit a finger", "Bruised finger", "Stretcher", "stretcher", "hand", 0, 0, false},
	{"injury", "medical", "Walking to a house on wet steps", "Slipped and fell on one knee", "Sprained knee", "Wet steps", "fall", "knee", 3, 9, false},
	{"near", "none", "Backing out of a driveway", "The spotter stopped the driver before a car passed", "", "", "crash", "", 0, 0, false},
	{"injury", "first_aid", "Calming a confused patient", "The patient grabbed an arm and scratched it", "Scratches on the forearm", "", "attack", "arm", 0, 0, false},
	{"sharps", "none", "Starting an IV in the moving ambulance", "The needle slipped after it was taken out", "Needle stick in the left index finger", "IV needle", "sharp", "hand", 0, 0, false},
	{"splash", "none", "Suctioning the airway", "Saliva and blood got into one eye", "Splash into the right eye", "", "blood", "eye", 0, 0, false},
	{"injury", "medical", "Moving a patient by stair chair", "Turned with the weight on one arm", "Torn muscle in the shoulder", "Stair chair", "lift", "shoulder", 14, 30, false},
	{"near", "none", "Cleaning the ambulance", "An open needle lay under the bench seat. Nobody was stuck", "", "Needle", "sharp", "", 0, 0, false},
	{"injury", "medical", "Closing the rear doors", "The wind threw the door against a hand", "Broken finger", "Rear door", "stretcher", "hand", 0, 21, true},
	{"illness", "first_aid", "Standing by at a wildfire", "Dizzy after four hours in the heat", "Heat exhaustion", "", "heat", "whole", 0, 0, false},
	{"injury", "first_aid", "Lifting the monitor from the shelf", "Pulled a muscle", "Sore shoulder", "Monitor", "lift", "shoulder", 0, 0, false},
}

// Count says what was made.
type Count struct{ Cases, Open int }

// Fill makes it. The same seed makes the same one.
func Fill(ctx context.Context, s *server.Server, seed uint64) (c Count, err error) {
	r := rand.New(rand.NewPCG(seed, 5))
	real := s.Now
	defer func() { s.Now = real }()
	now := real().In(s.Zone).Truncate(time.Minute)
	const who = "HR-1"
	if err := s.AddAgency(ctx, Agency, "Cedar Fork EMS (sample)", s.Zone.String()); err != nil {
		return c, err
	}
	set := server.Settings{Employer: law.Employer{Insured: true}, Officer: "Morgan Fakewell", Phone: "555-0142", Clinic: "Cedar Sample Hospital, emergency room, 1 Example Road", Insurer: "Sample Mutual, claims by phone 555-0177", Address: "100 Station Road, Cedar Sample, TX"}
	if err := s.SaveSettings(ctx, Agency, who, 0, set); err != nil {
		return c, err
	}
	if err := s.TakeStaff(ctx, Agency, people); err != nil {
		return c, err
	}
	yes := func(b bool) string { return map[bool]string{true: "yes", false: "no"}[b] }
	add := func(at time.Time, staff int, x story, blood bool) (server.Case, error) {
		then := at.Add(time.Duration(20+r.IntN(70)) * time.Minute)
		s.Now = func() time.Time { return then }
		f := law.Facts{Kind: x.kind, At: at, Care: x.care, Work: "yes", New: "yes", Serious: x.serious, Blood: blood}
		if x.kind == "illness" {
			f.Type = "other"
		}
		m := server.Form{Where: []string{"In the ambulance", "At a patient's home", "At the hospital's entrance", "Station 1"}[r.IntN(4)], Doing: x.doing, Happened: x.happened, Harm: x.harm, Object: x.object, Cause: x.cause, Body: x.body, Began: "07:00"}
		if x.kind == "sharps" {
			m.Sharp = server.Sharp{Device: "IV catheter, 18 gauge, Sample Brand", For: "Starting an IV", When: "after", Guard: "not_used", Gloves: "yes", Container: yes(r.IntN(2) == 0), Vaccine: "yes", Trained: "yes"}
		}
		c.Cases++
		return s.Report(ctx, Agency, who, "", people[staff].StaffID, f, m)
	}
	// Two years back until six weeks ago, everything done.
	first := time.Date(now.Year()-1, 1, 9, 10, 30, 0, 0, s.Zone)
	for n, d := 0, first; d.Before(now.AddDate(0, 0, -75)); n, d = n+1, d.AddDate(0, 0, 17+r.IntN(22)) {
		x := stories[r.IntN(len(stories))]
		k, err := add(d.Add(time.Duration(r.IntN(600))*time.Minute), r.IntN(len(people)), x, x.kind == "sharps")
		if err != nil {
			return c, err
		}
		f := k.Facts
		day := func(n int) string { return f.At.In(s.Zone).AddDate(0, 0, n).Format(time.DateOnly) }
		if x.away > 0 {
			f.Absences = append(f.Absences, law.Absence{Kind: "away", From: day(1), To: day(x.away)})
		}
		if x.limited > 0 {
			f.Absences = append(f.Absences, law.Absence{Kind: "limited", From: day(x.away + 1), To: day(x.away + x.limited)})
		}
		if f.Exposed() {
			f.Seen = day(1)
		}
		s.Now = func() time.Time { return d.AddDate(0, 0, 60) }
		if err := s.Save(ctx, Agency, who, k.CaseID, k.StaffID, k.Version, f, k.Form); err != nil {
			return c, err
		}
		g, err := s.One(ctx, Agency, k.CaseID)
		if err != nil {
			return c, err
		}
		for _, t := range g["case"].(server.Case).Steps {
			at := t.Due.Add(-time.Duration(1+r.IntN(90)) * time.Minute)
			if err := s.Did(ctx, Agency, who, k.CaseID, t.ID, at, true, ""); err != nil {
				return c, err
			}
		}
		if err := s.Close(ctx, Agency, who, k.CaseID, true); err != nil {
			return c, err
		}
	}
	// And three that are open now: a needle this morning, a back from last week, and one that
	// nobody has decided yet.
	if _, err := add(now.Add(-100*time.Minute), 6, stories[5], true); err != nil {
		return c, err
	}
	k, err := add(now.AddDate(0, 0, -8), 1, stories[0], false)
	if err != nil {
		return c, err
	}
	s.Now = real
	f := k.Facts
	f.Absences = []law.Absence{{Kind: "away", From: f.At.In(s.Zone).AddDate(0, 0, 1).Format(time.DateOnly)}}
	if err := s.Save(ctx, Agency, who, k.CaseID, k.StaffID, k.Version, f, k.Form); err != nil {
		return c, err
	}
	if err := s.Did(ctx, Agency, who, k.CaseID, "log", now.AddDate(0, 0, -5), true, ""); err != nil {
		return c, err
	}
	u, err := add(now.AddDate(0, 0, -3), 9, stories[2], false)
	if err != nil {
		return c, err
	}
	s.Now = real
	u.Facts.Work = ""
	if err := s.Save(ctx, Agency, who, u.CaseID, u.StaffID, u.Version, u.Facts, u.Form); err != nil {
		return c, err
	}
	c.Open = 3
	for y := now.Year() - 1; y <= now.Year(); y++ {
		if err := s.SaveYear(ctx, Agency, who, server.Log{Year: y, People: 27, Hours: 48200 + int64(y%2)*1400, Executive: "Robin Sample", Title: "Director", Phone: "555-0100"}); err != nil {
			return c, err
		}
	}
	for _, t := range []string{"certify", "post", "send"} {
		if err := s.Did(ctx, Agency, who, strconv.Itoa(now.Year()-1), t, time.Date(now.Year(), 1, 28, 9, 0, 0, 0, s.Zone), true, ""); err != nil && now.YearDay() > 28 {
			return c, err
		}
	}
	return c, nil
}
