package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"loadedmile/world"
)

// approveScore is how the coverage part got planned rides approved, asking this
// world's plans in real 278 files.
type approveScore struct {
	Asked     int            `json:"requests"`
	Rides     int            `json:"rides_asked_for"`
	Approved  int            `json:"approved"`
	Denied    int            `json:"denied"`
	NotNeeded int            `json:"plan_wants_no_approval"`
	AtOnce    int            `json:"decided_without_a_person"`
	Person    int            `json:"read_from_a_letter_or_heard_on_the_phone"`
	Open      int            `json:"still_open"`
	Unknown   int            `json:"the_plan_showed_the_request_and_it_was_not_recognized"`
	Wrong     []Count        `json:"wrong"`
	Why       []Count        `json:"why_a_person_was_needed"`
	Twice     int            `json:"rides_a_plan_was_asked_about_twice"`
	Faults    map[string]int `json:"answers_that_went_wrong_on_the_way"`
	World     map[string]int `json:"what_the_plans_did"`
}

type approval struct {
	ID     string   `json:"request_id"`
	Status string   `json:"status"`
	Why    string   `json:"why"`
	Number string   `json:"number"`
	From   string   `json:"valid_from"`
	To     string   `json:"valid_to"`
	Codes  []string `json:"codes"`
	Looked string   `json:"looked"`
}

// approvals asks for every planned ride whose plan is private: one request for a
// dialysis patient's rides under one approval, and one for each other ride.
func approvals(ctx context.Context, repo, work string, w *world.World, most int) (*approveScore, error) {
	at, line, stop, err := startCoverage(ctx, repo, work, w)
	if err != nil {
		return nil, err
	}
	defer stop()
	line.rides = line.desk.Approvals(func(trip string) *world.Auth {
		if t := w.Trip(trip); t != nil {
			return t.Auth
		}
		return nil
	})
	r := &approveScore{Faults: line.faults, World: line.rides.Log}
	wrong, why := newList(), newList()

	type ask struct {
		first *world.Trip
		rides []*world.Trip
	}
	var asks []*ask
	series, routes := map[string]*ask{}, map[string]bool{}
	step := max(1, len(w.Trips)/40000)
	for i, t := range w.Trips {
		if len(t.Covers) == 0 || t.Kind == world.Emergency || !t.Transported() || t.CopyOf != nil || t.PCS == nil || world.DaysBetween(t.PCS.Signed, t.Date) > 60 {
			continue
		}
		if k := t.Covers[0].Payer.Kind; k != "commercial" && k != "medicare_advantage" {
			continue
		}
		if t.Kind == world.Dialysis {
			if t.Auth == nil {
				continue
			}
			key := t.Patient.PatientID + "|" + t.Auth.Number
			if series[key] == nil {
				series[key] = &ask{first: t}
				asks = append(asks, series[key])
			}
			series[key].rides = append(series[key].rides, t)
			continue
		}
		route := t.Patient.PatientID + t.Date + t.Origin.Street + t.Dest.Street
		if i%step == 0 && !routes[route] { // the same way twice in a day is this world's own slip
			routes[route] = true
			asks = append(asks, &ask{t, []*world.Trip{t}})
		}
	}
	sort.SliceStable(asks, func(i, j int) bool { return len(asks[i].rides) > 1 && len(asks[j].rides) == 1 }) // the series first
	if len(asks) > most {
		asks = asks[:most]
	}
	for i, a := range asks {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		t, last := a.first, a.rides[len(a.rides)-1]
		there, back := 0, 0
		for _, x := range a.rides {
			if x.Origin.Letter() == t.Origin.Letter() {
				there++
			} else {
				back++
			}
		}
		if there != back && back > 0 { // an odd ride at the end is asked for with the next series
			there, back = min(there, back), min(there, back)
		}
		r.Asked++
		r.Rides += there + back
		p, c := t.Patient, t.Covers[0]
		q := world.M{"agency_id": t.Agency.AgencyID, "trip_id": t.TripID, "payer_id": c.Payer.PayerID, "last_name": p.Last, "first_name": p.First, "birth_date": p.Birth, "sex": p.Sex, "member_id": c.Member,
			"code": t.Code, "from": t.Date, "to": last.Date, "rides": there + back, "round_trip": back > 0, "repetitive": there+back > 6, "loaded_miles_tenths": t.Miles, "diagnoses": []string{t.Diagnosis()}, "reason": t.Problem.Why(),
			"moved_by_stretcher": true, "origin": stopOf(t.Origin), "destination": stopOf(t.Dest),
			"certification": world.M{"document_id": "D-" + t.TripID, "signer_name": t.PCS.Signer, "signed_on": min(t.PCS.Signed, t.Date), "certifies_necessity": true}}
		if p.Guardian != "" { // the plan knows the parent; the crew asks for the child
			q["last_name"] = p.Last
		}
		var x approval
		for n := 1; n <= 4; n++ {
			q["request_id"] = fmt.Sprintf("R%05d-%d", i, n)
			for k := 0; k < 5; k++ { // it never left: the same again
				if err = postJSON(at+"/v1/authorizations", q, &x); err == nil || !strings.Contains(err.Error(), "answered 503") {
					break
				}
			}
			if err != nil {
				wrong.add("a request is refused: "+plainReason(strings.SplitN(err.Error(), ": ", 2)[1]), t.TripID+": "+err.Error())
				break
			}
			alone := true
			if x.Status == "pending" || x.Status == "unsure" || x.Status == "needs_person" {
				var y approval
				if err := postJSON(at+"/v1/authorizations/again", world.M{"request_id": x.ID}, &y); err == nil {
					x = y
				} else if !strings.Contains(err.Error(), "answered 422") && !strings.Contains(err.Error(), "answered 503") {
					wrong.add("asking again is refused", t.TripID+": "+err.Error())
				}
			}
			file := line.rides.File(t.TripID)
			if x.Status == "pending" || x.Status == "unsure" || x.Status == "needs_person" {
				alone = false
				if file != nil && strings.Contains(x.Looked, "shows nothing") {
					r.Unknown++
				}
				why.add(x.Status+": "+plainReason(x.Why), t.TripID+" "+strings.Join(x.Codes, " ")+" "+x.Looked)
				d := world.M{"request_id": x.ID, "person": "D. Sample", "date": "2026-12-30", "reason": "Letter from the plan"}
				switch {
				case file == nil:
					d["decision"] = "never_arrived"
				case file.Final == "A3":
					d["decision"] = "denied"
				case file.Final == "NA":
					d["decision"], d["reason"] = "denied", "The plan says it needs no approval" // the page has no word for it
				default:
					d["decision"], d["number"], d["valid_from"], d["valid_to"] = "approved", file.Number, file.GoodFrom, file.GoodTo
				}
				r.Person++
				if err := postJSON(at+"/v1/authorizations/decisions", d, &x); err != nil {
					wrong.add("a person's decision is refused", t.TripID+": "+err.Error())
				}
			}
			if x.Status == "never_arrived" {
				continue // now a new one may go
			}
			if alone {
				r.AtOnce++
				where := fmt.Sprintf("%s, %s: it says %s %s %s to %s", t.TripID, c.Payer.PayerID, x.Status, x.Number, x.From, x.To)
				switch {
				case file == nil:
					wrong.add("a decision, and the plan never had the request", where)
				case x.Status == "approved" && (file.Final != "A1" || x.Number != file.Number):
					wrong.add("approved, and the plan did not say that", where+"; the plan said "+file.Final+" "+file.Number)
				case x.Status == "denied" && file.Final != "A3", x.Status == "not_needed" && file.Final != "NA":
					wrong.add(x.Status+", and the plan did not say that", where+"; the plan said "+file.Final)
				case x.Status == "approved" && (x.From > t.Date || x.To < last.Date):
					wrong.add("approved for other days than the rides", where)
				}
			}
			break
		}
		switch x.Status {
		case "approved":
			r.Approved++
		case "denied":
			r.Denied++
		case "not_needed":
			r.NotNeeded++
		default:
			r.Open++
			if err == nil {
				wrong.add("never decided", t.TripID+": "+x.Status+" "+x.Why)
			}
		}
		if line.broken != nil {
			return nil, fmt.Errorf("a plan could not read the request: %w", line.broken)
		}
	}
	for _, f := range line.rides.Files {
		r.Twice += f.Again
	}
	r.Wrong, r.Why = wrong.list(), why.list()
	return r, nil
}

func stopOf(p *world.Place) world.M {
	return world.M{"letter": p.Letter(), "name": p.Name, "street": p.Street, "city": p.Town.City(), "state": "TX", "zip": p.Town.Zip()[:5]}
}
