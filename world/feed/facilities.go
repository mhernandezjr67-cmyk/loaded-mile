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

// payScore is how the facilities part decided who owes for a trip.
type payScore struct {
	Asked    int     `json:"trips_asked_about"`
	Owed     int     `json:"trips_a_nursing_home_owes_for"`
	Found    int     `json:"of_those_found"`
	False    int     `json:"facility_named_and_it_does_not_owe"`
	Patient  int     `json:"said_bill_the_patient"`
	Person   int     `json:"left_to_a_person"`
	Why      []Count `json:"left_to_a_person_by_rule"`
	Mistakes []Count `json:"mistakes"`
}

// stayFacts tells the facilities part what the agency knows about one trip.
func stayFacts(t *world.Trip) world.M {
	kind := t.Covers[0].Payer.Kind
	payer := map[string]string{"medicare": "medicare", "medicare_advantage": "medicare_advantage", "texas_medicaid": "medicaid", "medicaid_plan": "medicaid", "commercial": "commercial"}[kind]
	if payer == "" {
		payer = "other"
	}
	if payer == "medicare" && t.Patient.Medicaid {
		payer = "medicare_and_medicaid"
	}
	place := func(p *world.Place) world.M {
		k := map[string]string{"hospital": "hospital", "skilled_nursing": "nursing_home", "dialysis_center": "dialysis_center", "residence": "home", "scene": "scene", "physician_office": "doctor_office"}[p.Kind]
		id := ""
		if k == "hospital" || k == "nursing_home" {
			id = "F-" + strings.ReplaceAll(p.Name, " ", "-")
		}
		return world.M{"kind": k, "facility_id": id}
	}
	from, to := place(t.Origin), place(t.Dest)
	stays, purpose, back := []world.M{}, "emergency_care", false
	stay := func(kind string, at world.M, from, to string) {
		stays = append(stays, world.M{"kind": kind, "facility_id": at["facility_id"], "from": from, "to": to})
	}
	switch {
	case t.FacilityOwes: // a visit to the hospital's outpatient clinic, in the middle of a stay Medicare Part A pays
		purpose, back = "hospital_outpatient", t.Dest.Kind == "skilled_nursing"
		home := from
		if back {
			home = to
		}
		stay("snf_part_a", home, world.AddDays(t.Date, -9), "")
	case t.Kind == world.Dialysis:
		purpose, back = "dialysis", t.Leg == 2
	case t.Kind == world.Transfer:
		purpose = "transfer"
		stay("hospital_inpatient", from, world.AddDays(t.Date, -2), t.Date)
		stay("hospital_inpatient", to, t.Date, world.AddDays(t.Date, 5))
	case t.Kind == world.Discharge:
		purpose = "going_home"
		stay("hospital_inpatient", from, world.AddDays(t.Date, -4), t.Date)
		if t.Dest.Kind == "skilled_nursing" { // the first day of the nursing home stay
			purpose = "admission"
			if payer == "medicare" || payer == "medicare_and_medicaid" {
				stay("snf_part_a", to, t.Date, "")
			}
		}
	}
	return world.M{"service_date": t.Date, "emergency": t.Kind == world.Emergency, "payer_kind": payer, "purpose": purpose, "return_leg": back, "from": from, "to": to, "stays": stays,
		"medically_necessary": !t.Has("not_needed"), "severely_disabled": true, "requested_by": from["facility_id"], "payer": world.M{"status": "not_billed", "paid_cents": 0, "denial": "", "bill_cents": 0}}
}

// whoPays asks the facilities part's own program about every ride with an insurance.
func whoPays(ctx context.Context, repo, work string, db *database, w *world.World, most int) (*payScore, error) {
	dir := filepath.Join(work, "facilities")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "facilities")
	if out, err := command(filepath.Join(repo, "facilities"), nil, "go", "build", "-o", bin, "./cmd/facilities"); err != nil {
		return nil, fmt.Errorf("the facilities part does not build: %s", lastLines(out, 3))
	}
	base, err := db.create(ctx, "facilities")
	if err != nil {
		return nil, err
	}
	env := []string{"DATABASE_URL=" + base, "DATA_DIR=" + dir}
	if out, err := command(dir, env, bin, "migrate"); err != nil {
		return nil, fmt.Errorf("facilities migrate: %s", lastLines(out, 3))
	}
	if out, err := command(dir, env, bin, "add-agency", "-id", "HBR", "-name", "Harbor Sample", "-remit-to", "1 Sample Street, Houston, TX 77001", "-phone", "555-010-0100", "-billed-through", "2025-12-31"); err != nil {
		return nil, fmt.Errorf("facilities add-agency: %s", lastLines(out, 3))
	}
	out, err := command(dir, env, bin, "add-key", "HBR", "world")
	if err != nil {
		return nil, fmt.Errorf("facilities add-key: %s", lastLines(out, 3))
	}
	words := strings.Fields(out)
	key := words[len(words)-1]
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	end, err := launch(ctx, "facilities", dir, addr, append(env, "ADDR="+addr), bin, "serve")
	if err != nil {
		return nil, err
	}
	defer end(false)
	r := &payScore{}
	why, first, wrong, firstWrong := map[string]int{}, map[string]string{}, map[string]int{}, map[string]string{}
	note := func(m map[string]int, f map[string]string, k string, t *world.Trip) {
		m[k]++
		if f[k] == "" {
			f[k] = t.TripID
		}
	}
	for i, t := range w.Trips {
		if !t.Transported() || t.CopyOf != nil || len(t.Covers) == 0 || !t.FacilityOwes && i%max(1, len(w.Trips)/most) != 0 {
			continue
		}
		body, err := json.Marshal(stayFacts(t))
		if err != nil {
			return nil, err
		}
		q, err := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/v1/decide", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		q.Header.Set("Authorization", "Bearer "+key)
		q.Header.Set("Content-Type", "application/json")
		p, err := http.DefaultClient.Do(q)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(p.Body)
		p.Body.Close()
		if err != nil {
			return nil, err
		}
		if p.StatusCode != 200 {
			return nil, fmt.Errorf("trip %s: facilities answered %d: %.300s", t.TripID, p.StatusCode, raw)
		}
		var v struct {
			Who      string
			Facility string `json:"facility_id"`
			Rule     string
			Patient  bool `json:"bill_patient"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		r.Asked++
		home := t.Origin
		if t.Dest.Kind == "skilled_nursing" {
			home = t.Dest
		}
		owes := t.FacilityOwes && !t.Has("not_needed")
		if owes {
			r.Owed++
		}
		switch {
		case v.Who == "person":
			r.Person++
			note(why, first, v.Rule, t)
		case owes && v.Who == "facility" && v.Facility == "F-"+strings.ReplaceAll(home.Name, " ", "-"):
			r.Found++
		case owes:
			note(wrong, firstWrong, "said "+v.Who+" ("+v.Rule+"), and the nursing home owes", t)
		case v.Who == "facility":
			r.False++
			note(wrong, firstWrong, "said a facility owes ("+v.Rule+"), and it does not", t)
		}
		if v.Patient {
			r.Patient++
		}
	}
	r.Why, r.Mistakes = counts(why, first), counts(wrong, firstWrong)
	return r, nil
}
