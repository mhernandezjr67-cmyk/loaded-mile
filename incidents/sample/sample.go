// Package sample makes a made-up agency with a made-up year of complaints and incidents.
package sample

import (
	"context"
	"math/rand/v2"
	"strings"
	"time"

	"loadedmile/incidents/law"
	"loadedmile/incidents/server"
)

// Agency is the made-up agency's ID.
const Agency = "AGY-CEDAR"

var people = []server.Member{
	{StaffID: "CRW-CEDAR-01", Name: "Emery Testwood", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-02", Name: "Casey Placeholder", Kind: "EMT"}, {StaffID: "CRW-CEDAR-03", Name: "Jules Exampleton", Kind: "PARAMEDIC"},
	{StaffID: "CRW-CEDAR-04", Name: "Finley Draft", Kind: "EMT"}, {StaffID: "CRW-CEDAR-05", Name: "Harper Trial", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-06", Name: "Kai Pattern", Kind: "AEMT"},
	{StaffID: "CRW-CEDAR-07", Name: "Devon Mockup", Kind: "PARAMEDIC"}, {StaffID: "CRW-CEDAR-08", Name: "Gray Demo", Kind: "EMT"}, {StaffID: "DSP-CEDAR-1", Name: "Noel Deskwell", Kind: "dispatcher"},
}
var vehicles = map[string]string{"VEH-201": "Cedar 1", "VEH-202": "Cedar 2", "VEH-203": "Cedar 3", "VEH-204": "Cedar 4"}

type story struct {
	kind, harm, role, words, found, outcome string
	causes                                  []string
	action                                  string
	device, damaged                         bool
}

var stories = []story{
	{"complaint", "none", "family", "The crew was short with my mother and did not say where they were taking her.", "Both remember a loud street and a hurried transfer. The daughter was not told the hospital's name.", "partly", []string{"manner", "rush"}, "Say the hospital's name to the family before the doors close. Added to the yearly class.", false, false},
	{"complaint", "none", "facility", "The ambulance for a planned dialysis ride came 50 minutes late, for the second time this month.", "The unit was sent to an emergency. Nobody called the unit at the center.", "yes", []string{"dispatch"}, "Dispatch calls the center when a planned ride will be more than 15 minutes late.", false, false},
	{"patient", "minor", "staff", "The stretcher tipped at the curb with the patient on it. Two bruises on the arm.", "One person stood at the head while the other looked for the key. The wheels were turned.", "yes", []string{"rush", "place"}, "Two pairs of hands on the stretcher until the wheels are locked.", false, false},
	{"device", "none", "staff", "The monitor went dark for about a minute on the way to the hospital, and came back by itself.", "The battery was worn out. It had passed the check in the morning.", "yes", []string{"equipment"}, "Batteries older than two years are replaced.", true, false},
	{"vehicle", "none", "staff", "Backed into a post at the hospital's entrance. The rear step is bent.", "There was no spotter.", "yes", []string{"vehicle", "rush"}, "Nobody backs up without a spotter.", false, true},
	{"property", "none", "family", "A hearing aid was not with the patient's things at the hospital.", "It was found under the bench seat and brought back the next day.", "yes", []string{"other"}, "", false, false},
	{"praise", "", "patient", "The two who came on Tuesday were so kind to my husband. Please tell them thank you.", "", "", nil, "", false, false},
	{"patient", "none", "responder", "The crew went to the wrong side of the highway and lost six minutes.", "The map had the old address of the clinic.", "yes", []string{"dispatch"}, "The clinic's place is corrected in dispatch.", false, false},
	{"praise", "", "facility", "Thank you for waiting with our resident until the bed was ready.", "", "", nil, "", false, false},
	{"complaint", "none", "patient", "I got a bill although I had asked for no transport.", "The refusal was signed after the patient was aboard. Billing was told.", "yes", []string{"talk"}, "", false, false},
}

// Count says what was made.
type Count struct{ Cases, Open int }

// Fill makes it. The same seed makes the same one.
func Fill(ctx context.Context, s *server.Server, seed uint64) (c Count, err error) {
	r := rand.New(rand.NewPCG(seed, 7))
	clock := s.Now
	defer func() { s.Now = clock }()
	now := clock().In(s.Zone).Truncate(time.Minute)
	set := func(t time.Time) { s.Now = func() time.Time { return t } }
	const who = "HR-1"
	if err := s.AddAgency(ctx, Agency, "Cedar Fork EMS (sample)", s.Zone.String()); err != nil {
		return c, err
	}
	if err := s.SaveSettings(ctx, Agency, who, 0, server.Settings{Goals: law.Goals{Thank: 3, Answer: 30, Review: 14}, Reviewers: []server.Reviewer{{UserID: "MD-1", Name: "Dr. Robin Fakewell"}}, Signs: "Robin Sample, Director", Address: "100 Station Road, Cedar Sample, TX", Statement: "Paste here the statement that the state's EMS office gives out, with its address and phone.", Committee: true}); err != nil {
		return c, err
	}
	if err := s.TakeStaff(ctx, Agency, people, vehicles); err != nil {
		return c, err
	}
	ids := []string{"VEH-201", "VEH-202", "VEH-203", "VEH-204"}
	add := func(at time.Time, x story) (server.Case, error) {
		set(at.Add(time.Duration(10+r.IntN(300)) * time.Minute))
		f := law.Facts{Kind: x.kind, At: at, Harm: x.harm, Device: x.device, Damaged: x.damaged, Answer: x.kind == "complaint"}
		m := server.Form{Happened: x.words, Vehicle: ids[r.IntN(4)], From: server.Person{Role: x.role}, Staff: []string{people[r.IntN(8)].StaffID}}
		if x.kind == "complaint" {
			m.From.Name, m.From.Contact = "Jordan Sampleson", "555-01"+string(rune('0'+r.IntN(10)))+string(rune('0'+r.IntN(10)))
		}
		if x.device {
			m.Device = server.Device{Name: "Monitor", Maker: "Sample Medical", Model: "M-2", Serial: "SMP-0042"}
		}
		c.Cases++
		return s.Report(ctx, Agency, who, "", false, f, m)
	}
	for d := now.AddDate(0, 0, -360); d.Before(now.AddDate(0, 0, -50)); d = d.AddDate(0, 0, 6+r.IntN(16)) {
		x := stories[r.IntN(len(stories))]
		k, err := add(d.Add(time.Duration(r.IntN(600))*time.Minute), x)
		if err != nil {
			return c, err
		}
		if x.kind != "praise" {
			set(k.Facts.Known.AddDate(0, 0, 9))
			v := server.Review{Findings: x.found, Outcome: x.outcome, Causes: x.causes}
			if x.action != "" {
				v.Actions = []server.Action{{What: x.action, Who: "Robin Sample", By: k.Facts.Known.AddDate(0, 0, 40).Format(time.DateOnly)}}
			}
			if x.kind == "complaint" {
				v.Answer = "Dear Jordan Sampleson,\n\nThank you for telling us. We asked everybody who was there. " + x.found + "\n\n" + x.action
			}
			if err := s.Save(ctx, Agency, who, k.CaseID, k.Version, k.Facts, k.Form, v); err != nil {
				return c, err
			}
		}
		set(k.Facts.Known.AddDate(0, 0, 45))
		g, err := s.One(ctx, Agency, who, k.CaseID)
		if err != nil {
			return c, err
		}
		for _, t := range g["case"].(server.Case).Steps {
			at := t.Due.Add(-time.Duration(30+r.IntN(4000)) * time.Minute)
			if t.ID == "answer" && r.IntN(4) == 0 {
				at = t.Due.AddDate(0, 0, 3)
			}
			if t.ID == "keep_device" || at.Before(k.Facts.Known) {
				at = k.Facts.Known.Add(20 * time.Minute)
			}
			if err := s.Did(ctx, Agency, who, k.CaseID, t.ID, at, true, ""); err != nil {
				return c, err
			}
		}
		if err := s.Close(ctx, Agency, who, k.CaseID, true); err != nil {
			return c, err
		}
	}
	// Open now: a device that may have harmed somebody, a crash of yesterday, a complaint, a worry about a child.
	open := func(hours int, x story, more func(*law.Facts, *server.Form)) error {
		k, err := add(now.Add(-time.Duration(hours)*time.Hour), x)
		if err != nil {
			return err
		}
		c.Open++
		set(now)
		f, m := k.Facts, k.Form
		f.Known = f.At.Add(40 * time.Minute)
		more(&f, &m)
		return s.Save(ctx, Agency, who, k.CaseID, k.Version, f, m, k.Review)
	}
	if err := open(76, stories[1], func(f *law.Facts, m *server.Form) { f.Statement = true }); err != nil {
		return c, err
	}
	if err := open(28, stories[4], func(f *law.Facts, m *server.Form) {}); err != nil {
		return c, err
	}
	if err := open(9, story{kind: "device", harm: "serious", role: "staff", device: true, words: "The suction stopped while a patient was vomiting. The patient went to intensive care."}, func(f *law.Facts, m *server.Form) {
		m.Device = server.Device{Name: "Portable suction", Maker: "Sample Medical", Model: "S-1", Serial: "SMP-0107"}
	}); err != nil {
		return c, err
	}
	return c, open(6, story{kind: "patient", harm: "", role: "staff", words: "A child of about four had bruises of different ages. The father told two different stories."}, func(f *law.Facts, m *server.Form) {
		f.Kind, f.Victim, m.Vehicle = "abuse", "child", "VEH-201"
		m.Where = strings.TrimSpace("A home on the east side")
	})
}
