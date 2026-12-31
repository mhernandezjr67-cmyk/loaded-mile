package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"loadedmile/world"
)

// crashScore is how the accidents part sorted out who pays after somebody was hurt.
type crashScore struct {
	Trips     int     `json:"trips"`
	Hurt      int     `json:"trips_of_people_who_were_hurt"`
	Held      int     `json:"of_those_held_until_the_facts_are_known"`
	Missed    int     `json:"accidents_it_let_through"`
	Needless  int     `json:"trips_held_and_nobody_was_hurt"`
	Right     int     `json:"accidents_with_the_right_payers_in_the_right_order"`
	Ended     int     `json:"accidents_settled_in_the_end"`
	Forbidden int     `json:"patients_to_be_billed_who_may_not_be"`
	Wrong     []Count `json:"wrong"`
}

type paysNow struct {
	State string `json:"state"`
	Say   string `json:"say"`
	Next  []struct {
		Kind string `json:"kind"`
	} `json:"next"`
	Hold []struct {
		Kind string `json:"kind"`
	} `json:"hold"`
}

// accidents plays two months of one agency's trips against the accidents part's
// own program: first only what the chart says, three days later the facts, then
// what each payer did.
func accidents(ctx context.Context, repo, work string, db *database, w *world.World, agency, from string, days int) (*crashScore, error) {
	dir := filepath.Join(work, "accidents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "accidents")
	if out, err := command(filepath.Join(repo, "accidents"), nil, "go", "build", "-o", bin, "./cmd/accidents"); err != nil {
		return nil, fmt.Errorf("the accidents part does not build: %s", lastLines(out, 3))
	}
	dsn, err := db.create(ctx, "accidents")
	if err != nil {
		return nil, err
	}
	clock := filepath.Join(dir, "clock")
	env := []string{"DATABASE_URL=" + dsn + "?sslmode=disable", "LM_TEST=1"}
	set := func(day string) error { return os.WriteFile(clock, []byte(day+"T21:00:00Z"), 0o600) }
	if err := set(from); err != nil {
		return nil, err
	}
	a := w.Agency(agency)
	key := ""
	for _, args := range [][]string{{"migrate"}, {"add-agency", "-id", agency, "-name", a.Name, "-address", a.Street + ", Houston, TX 77002"}, {"add-key", agency, "world"}} {
		out, err := commandContext(ctx, dir, env, bin, args...)
		if err != nil {
			return nil, fmt.Errorf("accidents %s: %s", args[0], lastLines(out, 2))
		}
		key = lastLines(out, 1)
	}
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	end, err := launch(ctx, "accidents", dir, addr, env, bin, "serve", "-addr", addr, "-clock-file", clock, "-every", "200ms")
	if err != nil {
		return nil, err
	}
	defer end(false)

	r, wrong := &crashScore{}, newList()
	now, order := map[string]*paysNow{}, map[string][]string{}
	call := func(method, path string, in, out any) error {
		var body io.Reader
		if in != nil {
			b, err := json.Marshal(in)
			if err != nil {
				return err
			}
			body = bytes.NewReader(b)
		}
		q, err := http.NewRequestWithContext(ctx, method, "http://"+addr+path, body)
		if err != nil {
			return err
		}
		q.Header.Set("Authorization", "Bearer "+key)
		q.Header.Set("Content-Type", "application/json")
		p, err := http.DefaultClient.Do(q)
		if err != nil {
			return err
		}
		defer p.Body.Close()
		b, err := io.ReadAll(p.Body)
		if err != nil {
			return err
		}
		if p.StatusCode/100 != 2 {
			return fmt.Errorf("accidents %s %s answered %d: %s", method, path, p.StatusCode, lastLines(string(b), 2))
		}
		if out != nil {
			return json.Unmarshal(b, out)
		}
		return nil
	}
	events := func() error {
		for {
			var in struct {
				Events []struct {
					ID   string          `json:"event_id"`
					Type string          `json:"type"`
					Body json.RawMessage `json:"body"`
				} `json:"events"`
			}
			if err := call("GET", "/v1/events?limit=100", nil, &in); err != nil {
				return err
			}
			if len(in.Events) == 0 {
				return nil
			}
			for _, e := range in.Events {
				if e.Type == "who_pays" {
					var x struct {
						paysNow
						Trip string `json:"trip_id"`
					}
					if err := json.Unmarshal(e.Body, &x); err != nil {
						return err
					}
					now[x.Trip] = &x.paysNow
				}
				if err := call("POST", "/v1/events/"+e.ID+"/ack", world.M{}, nil); err != nil {
					return err
				}
			}
		}
	}
	version, sent := map[string]int{}, 0
	send := func(trips []*world.Trip, facts bool, bills map[string][]world.M) error {
		for len(trips) > 0 {
			n := min(100, len(trips))
			list := []world.M{}
			for _, t := range trips[:n] {
				version[t.TripID]++
				list = append(list, accidentTrip(t, version[t.TripID], facts, bills[t.TripID]))
			}
			sent++
			if err := call("POST", "/v1/feed", world.M{"message_id": fmt.Sprintf("m-%06d", sent), "agency_id": agency, "trips": list, "mailed": []world.M{}}, nil); err != nil {
				return err
			}
			trips = trips[n:]
		}
		return events()
	}

	byDay := map[string][]*world.Trip{}
	hurt := []*world.Trip{}
	last := world.AddDays(from, days-1)
	for _, t := range w.Of(agency) {
		if t.Date >= from && t.Date <= last && t.Transported() && t.CopyOf == nil && !t.DiedBeforeLoading {
			byDay[t.Date] = append(byDay[t.Date], t)
			if t.Problem.Hurt() && t.Kind == world.Emergency {
				hurt = append(hurt, t)
			}
			r.Trips++
		}
	}
	bills, open := map[string][]world.M{}, map[string]bool{}
	for d := 0; d < days+330; d++ {
		day := world.AddDays(from, d)
		if err := set(day); err != nil {
			return nil, err
		}
		if list := byDay[day]; len(list) > 0 {
			if err := send(list, false, nil); err != nil {
				return nil, err
			}
			for _, t := range list {
				p := now[t.TripID]
				state := "none"
				if p != nil {
					state = p.State
				}
				held := state != "none" && state != "health"
				is := t.Problem.Hurt() && t.Kind == world.Emergency
				switch {
				case is && held:
					r.Held++
				case is:
					r.Missed++
					wrong.add("an accident went on like any other trip", t.TripID+": "+t.Problem.Words())
				case held:
					r.Needless++
					wrong.add("held, and nobody was hurt: "+state, t.TripID+": "+t.Problem.Words()+": "+p.Say)
				}
			}
		}
		// The facts come three days later, and each payer answers three weeks after its bill.
		var again []*world.Trip
		for _, t := range hurt {
			id := t.TripID
			if t.Date > day {
				continue
			}
			if t.Date == world.AddDays(day, -3) {
				again = append(again, t)
				open[id] = true
				continue
			}
			if !open[id] {
				continue
			}
			changed := false
			for i, b := range bills[id] {
				if b["status"] == "sent" && b["on"].(string) <= world.AddDays(day, -21) {
					bills[id][i] = answered(w, t, i, b, day)
					changed = true
				}
			}
			if p := now[id]; p != nil && !changed {
				for _, n := range p.Next {
					had := false
					for _, b := range bills[id] {
						had = had || b["kind"] == n.Kind
					}
					if !had && n.Kind != "patient" {
						bills[id], order[id], changed = append(bills[id], world.M{"kind": n.Kind, "status": "sent", "on": day}), append(order[id], n.Kind), true
					}
				}
			}
			if changed {
				again = append(again, t)
			}
		}
		if len(again) > 0 {
			if err := send(again, true, bills); err != nil {
				return nil, err
			}
		}
	}
	for _, t := range hurt {
		r.Hurt++
		want := []string{}
		for i, c := range t.Covers {
			if i > 0 && owedAfter(w, t, i) == 0 {
				break
			}
			switch c.Payer.Kind {
			case "auto_no_fault":
				want = append(want, "auto_no_fault")
			case "workers_comp":
				want = append(want, "workers_comp")
			default:
				if len(want) == 0 || want[len(want)-1] != "health" {
					want = append(want, "health")
				}
			}
		}
		got, p := order[t.TripID], now[t.TripID]
		where := fmt.Sprintf("%s, %s: billed %s, should be %s", t.TripID, t.Problem.Words(), strings.Join(got, ", "), strings.Join(want, ", "))
		if p != nil {
			where += "; now " + p.State + ": " + p.Say
			if p.State == "done" || p.State == "none" || p.State == "patient" || p.State == "health" {
				r.Ended++
			}
			for _, n := range p.Next {
				if n.Kind == "patient" && t.Key.Protected {
					r.Forbidden++
					wrong.add("a patient is to be billed who may not be", where)
				}
			}
		}
		if p != nil && p.State == "none" { // from here on it is billed like any other trip
			got = append(got, "health")
		}
		if strings.Join(got, ",") == strings.Join(want, ",") || len(want) == 0 && len(got) <= 1 {
			r.Right++
		} else {
			wrong.add("another order", where)
		}
	}
	r.Wrong = wrong.list()
	return r, nil
}

func owedAfter(w *world.World, t *world.Trip, place int) int64 {
	list := w.Answers(t)
	if place-1 >= len(list) {
		return 0
	}
	x := list[place-1]
	return x.Deductible + x.Coinsurance + x.Copay
}

// answered is a payer's true answer to one bill.
func answered(w *world.World, t *world.Trip, i int, b world.M, day string) world.M {
	out := world.M{"kind": b["kind"], "status": "paid", "on": b["on"], "answered_on": day, "paid_cents": int64(0)}
	kinds := map[string]string{"auto_no_fault": "auto_no_fault", "workers_comp": "workers_comp"}
	list := w.Answers(t)
	for n, c := range t.Covers {
		k := kinds[c.Payer.Kind]
		if k == "" {
			k = "health"
		}
		if k == b["kind"] && n < len(list) {
			out["paid_cents"] = out["paid_cents"].(int64) + list[n].Paid
		}
	}
	if out["paid_cents"].(int64) == 0 {
		out["status"], out["reason"] = "denied", "no_coverage"
		delete(out, "paid_cents")
	}
	return out
}

func accidentTrip(t *world.Trip, version int, facts bool, bills []world.M) world.M {
	p := t.Patient
	health := world.M{"kind": "none"}
	auto, comp := "no", "no"
	for _, c := range t.Covers {
		switch k := c.Payer.Kind; k {
		case "auto_no_fault":
			auto = "yes"
		case "workers_comp":
			comp = "yes"
		case "medicare", "medicare_advantage", "commercial", "texas_medicaid", "medicaid_plan":
			if health["kind"] != "none" {
				if health["kind"] == "medicare" && t.Patient.Medicaid {
					health["kind"] = "medicare_and_medicaid"
				}
				continue
			}
			if k == "texas_medicaid" || k == "medicaid_plan" {
				k = "medicaid"
			}
			health = world.M{"kind": k, "name": c.Payer.Name}
			if k == "commercial" {
				health["assigned"], health["filing_days"] = true, c.Payer.FilingDays
			}
		}
	}
	codes := append([]string{t.Diagnosis()}, t.Problem.Cause()...)
	call := map[string]string{"a fall": "fall", "a car crash": "traffic_accident", "an injury at work": "industrial_accident"}[t.Problem.Words()]
	if call == "" {
		call = "sick_person"
		if t.Kind != world.Emergency {
			call = "transfer"
		}
	}
	charge, paid := int64(0), int64(0)
	for _, l := range t.Billed() {
		charge += l.Charge
	}
	for _, b := range bills {
		if v, ok := b["paid_cents"].(int64); ok {
			paid += v
		}
	}
	open := max(0, t.Key.PatientOwes)
	if len(bills) == 0 || bills[len(bills)-1]["status"] == "sent" {
		open = charge - paid
	}
	accident := world.M{}
	if facts {
		happened := map[bool]string{true: "yes", false: "no"}[t.Problem.Hurt()]
		kind := map[string]string{"fall": "fall", "traffic_accident": "vehicle", "industrial_accident": "other"}[call]
		place := map[string]string{"fall": "own_home", "traffic_accident": "street", "industrial_accident": "work"}[call]
		accident = world.M{"happened": happened, "kind": kind, "place": place, "date": t.Date, "at_work": map[bool]string{true: "yes", false: "no"}[call == "industrial_accident"], "fault": "nobody", "auto": world.M{"has": auto}, "comp": world.M{"has": comp}, "liable": world.M{"has": "no"}}
		if auto == "yes" {
			accident["auto"] = world.M{"has": auto, "name": "Roadrunner Auto Sample", "claim_number": "RR-1", "pip": "yes", "medpay": "no"}
		} else if kind == "vehicle" {
			accident["auto"] = world.M{"has": "no", "pip": "no", "medpay": "no"}
		}
		if comp == "yes" {
			accident["comp"] = world.M{"has": comp, "name": "Brushland Work Injury Sample", "claim_number": "BR-1"}
		}
	}
	if bills == nil {
		bills = []world.M{}
	}
	return world.M{"trip_id": t.TripID, "version": version, "patient_id": p.PatientID, "patient": p.First + " " + p.Last, "address": p.Street + ", " + p.Town.City() + ", TX " + p.Town.Zip()[:5], "birth_date": p.Birth, "signed_lien_form": false,
		"clues": world.M{"codes": codes, "call": call}, "accident": accident,
		"bill": world.M{"service_date": t.Date, "service_time": fmt.Sprintf("%02d:%02d", t.Minute/60%24, t.Minute%60), "state": "TX", "county": "Harris", "charge_cents": charge, "open_cents": open, "health": health, "bills": bills}}
}
