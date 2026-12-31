package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"loadedmile/world"
)

// seriesScore is how the series part judged the dialysis rides Medicare pays for.
type seriesScore struct {
	Patients  int               `json:"patients"`
	Rides     int               `json:"rides"`
	Right     int               `json:"rides_judged_right"`
	Wrong     []Count           `json:"rides_judged_wrong"`
	Edge      int               `json:"rides_on_the_day_the_statement_was_signed"`
	Before    int               `json:"wrong_count_of_rides_before"`
	NotJudged int               `json:"patients_not_judged"`
	Half      int               `json:"rides_done_by_july_that_changed_their_answer_later"`
	Uncovered int               `json:"patients_with_a_planned_ride_and_no_statement_for_it"`
	Reminded  int               `json:"of_those_reminded"`
	Examples  map[string]string `json:"examples"`
}

type seriesAnswer struct {
	Results []struct {
		PatientID string `json:"patient_id"`
		Rides     []struct {
			TripID  string `json:"trip_id"`
			Billing string `json:"billing"`
			Number  string `json:"unique_tracking_number"`
			Before  int    `json:"repetitive_one_way_trips_before"`
		} `json:"rides"`
		Work []struct {
			What string `json:"what"`
			Due  string `json:"due_date"`
		} `json:"work"`
	} `json:"results"`
	NotJudged []struct {
		PatientID string `json:"patient_id"`
		Error     string `json:"error"`
	} `json:"not_judged"`
}

// standing asks the series part's own program about every dialysis patient, once
// at the end of the year and once in the middle.
func standing(ctx context.Context, repo, work string, w *world.World) (*seriesScore, error) {
	dir := filepath.Join(work, "series")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "series")
	if out, err := command(filepath.Join(repo, "series"), nil, "go", "build", "-o", bin, "./cmd/series"); err != nil {
		return nil, fmt.Errorf("the series part does not build: %s", lastLines(out, 3))
	}
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	end, err := launch(ctx, "series", dir, addr, nil, bin, "serve", "-addr", addr, "-data", filepath.Join(dir, "data"))
	if err != nil {
		return nil, err
	}
	defer end(false)
	r := &seriesScore{Examples: map[string]string{}}
	example := func(what, words string) {
		if r.Examples[what] == "" {
			r.Examples[what] = words
		}
	}
	ask := func(asOf string, courses []world.Course) (map[string]string, map[string]bool, error) {
		said, told := map[string]string{}, map[string]bool{}
		for len(courses) > 0 {
			n := min(len(courses), 200)
			cases := []world.M{}
			for _, c := range courses[:n] {
				cases = append(cases, c.Case)
			}
			var out seriesAnswer
			if err := postJSON("http://"+addr+"/v1/series", world.M{"as_of": asOf, "cases": cases}, &out); err != nil {
				return nil, nil, err
			}
			for _, x := range out.NotJudged {
				r.NotJudged++
				example("not judged", x.PatientID+": "+x.Error)
			}
			for _, x := range out.Results {
				for _, t := range x.Rides {
					said[t.TripID] = fmt.Sprintf("%s|%s|%d", t.Billing, t.Number, t.Before)
				}
				for _, k := range x.Work {
					told[x.PatientID] = told[x.PatientID] || k.What == "certification"
				}
			}
			courses = courses[n:]
		}
		return said, told, nil
	}
	last, july := fmt.Sprintf("%d-12-31", w.Year), fmt.Sprintf("%d-07-01", w.Year)
	courses := w.Courses(last)
	said, _, err := ask(last, courses)
	if err != nil {
		return nil, err
	}
	wrong, first := map[string]int{}, map[string]string{}
	for _, c := range courses {
		r.Patients++
		for _, x := range c.Rides {
			r.Rides++
			var billing, number string
			before := -1

			if p := strings.Split(said[x.Trip.TripID], "|"); len(p) == 3 {
				billing, number = p[0], p[1]
				fmt.Sscan(p[2], &before)
			}
			if before != x.Trip.RidesBefore {
				r.Before++
				example("wrong count of rides before", fmt.Sprintf("%s: %d, and it was %d", x.Trip.TripID, before, x.Trip.RidesBefore))
			}
			switch {
			case billing == x.Answer && number == x.Number:
				r.Right++
			case x.Edge:
				r.Edge++
			default:
				k := fmt.Sprintf("said %s, should be %s", billing, x.Answer)
				if billing == x.Answer {
					k = "the wrong approval number"
				}
				wrong[k]++
				if first[k] == "" {
					first[k] = x.Trip.TripID
				}
			}
		}
	}
	r.Wrong = counts(wrong, first)
	half := w.Courses(july)
	early, told, err := ask(july, half)
	if err != nil {
		return nil, err
	}
	for _, c := range half {
		bare := false
		signed := ""
		for _, x := range c.Case["certifications"].([]world.M) {
			signed = max(signed, x["signed_date"].(string))
		}
		for _, x := range c.Rides {
			if x.Trip.Date <= july && strings.Split(early[x.Trip.TripID], "|")[0] != strings.Split(said[x.Trip.TripID], "|")[0] {
				r.Half++
				example("changed later", x.Trip.TripID+": "+early[x.Trip.TripID]+" then "+said[x.Trip.TripID])
			}
			bare = bare || x.Trip.Date > july && (signed == "" || world.DaysBetween(signed, x.Trip.Date) > 60)
		}
		if bare {
			r.Uncovered++
			if told[c.Patient.PatientID] {
				r.Reminded++
			} else {
				example("not reminded", c.Patient.PatientID)
			}
		}
	}
	return r, nil
}
