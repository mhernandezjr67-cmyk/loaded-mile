package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/world"
)

// bookedScore is how the recheck part found out, before the ride, whose
// insurance on a booking is no longer good.
type bookedScore struct {
	Riders    int            `json:"patients_with_booked_rides"`
	Questions int            `json:"questions_sent_to_payers"`
	Changed   int            `json:"bookings_that_are_no_longer_right"`
	Named     int            `json:"of_those_named_right"`
	Sent      int            `json:"of_those_left_to_a_person_because_no_payer_could_know"`
	Unknown   int            `json:"of_those_booked_without_insurance_that_only_the_patient_knows_of"`
	Missed    int            `json:"of_those_it_said_nothing_about"`
	Over65    int            `json:"asked_for_the_medicare_number_of_somebody_over_65"`
	Needless  int            `json:"right_bookings_it_complained_about"`
	Silent    int            `json:"patients_whose_payer_gave_no_usable_answer"`
	Numbers   int            `json:"findings_that_must_name_the_insurance_in_force"`
	NumbersOK int            `json:"of_those_with_the_right_number"`
	Corrected int            `json:"bookings_corrected_as_it_said"`
	Gone      int            `json:"of_those_findings_that_went_away"`
	Wrong     []Count        `json:"wrong"`
	Said      []Count        `json:"what_was_true_and_what_it_said"`
	Faults    map[string]int `json:"answers_that_went_wrong_on_the_way"`
}

type found struct {
	PatientID string `json:"patient_id"`
	Verdict   struct{ Kind, Say, Do, Now string }
	Rides     []string `json:"trip_ids"`
}

// booked plays dispatch's billing list and the payers, and lets recheck look.
func booked(ctx context.Context, repo, work string, w *world.World, most int) (*bookedScore, error) {
	today := time.Now().Format(time.DateOnly) // the part only looks at days ahead, by the computer's clock
	at, line, stop, err := startCoverage(ctx, repo, work, w)
	if err != nil {
		return nil, err
	}
	defer stop()
	desk, riders := w.Riders(today, most)
	line.mu.Lock()
	line.desk = desk
	line.mu.Unlock()

	// dispatch, as far as recheck reads it
	var mu sync.Mutex
	byID := map[string]*world.Rider{}
	for _, r := range riders {
		byID[r.Patient.PatientID] = r
	}
	kinds := map[string]string{"medicare": "medicare", "medicare_advantage": "medicare", "texas_medicaid": "medicaid", "medicaid_plan": "medicaid"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/agencies/{agency}/billing", func(rw http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		from, to, trips := q.FormValue("from"), q.FormValue("to"), []world.M{}
		for _, r := range riders {
			if r.Agency.AgencyID != q.PathValue("agency") {
				continue
			}
			for i, day := range r.Days {
				if day < from || day > to {
					continue
				}
				x := world.M{"trip_id": fmt.Sprintf("%s-R%d", r.Patient.PatientID, i), "service_date": day, "priority": "scheduled", "patient_id": r.Patient.PatientID, "patient_name": r.Name, "status": "requested", "member_id": "", "payer_id": nil, "payer_name": nil, "payer_kind": nil, "auth_number": nil}
				if b := r.Booked; b != nil {
					kind := kinds[b.Payer.Kind]
					if kind == "" {
						kind = "commercial"
					}
					x["payer_id"], x["payer_name"], x["payer_kind"], x["member_id"], x["auth_number"] = b.Payer.PayerID, b.Payer.Name, kind, b.Member, "OLD-"+r.Patient.PatientID
				}
				trips = append(trips, x)
			}
		}
		json.NewEncoder(rw).Encode(world.M{"trips": trips})
	})
	mux.HandleFunc("GET /api/agencies/{agency}/patients", func(rw http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		list := []world.M{}
		for _, r := range riders {
			if r.Agency.AgencyID == q.PathValue("agency") && r.Name == q.FormValue("q") {
				list = append(list, world.M{"id": r.Patient.PatientID, "name": r.Name, "kind": r.Patient.Birth})
			}
		}
		json.NewEncoder(rw).Encode(world.M{"patients": list})
	})
	front, err := serveLocal(mux)
	if err != nil {
		return nil, err
	}
	defer front.close()

	dir := filepath.Join(work, "recheck")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "recheck")
	if out, err := command(filepath.Join(repo, "recheck"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the recheck part does not build: %s", lastLines(out, 3))
	}
	agencies := []world.M{}
	for _, a := range w.Agencies {
		payers := []world.M{}
		for _, p := range w.Payers {
			payers = append(payers, world.M{"payer_id": p.PayerID, "name": p.Name})
		}
		agencies = append(agencies, world.M{"agency_id": a.AgencyID, "timezone": "America/Chicago", "payers": payers})
	}
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	addr, config, set := fmt.Sprintf("127.0.0.1:%d", port), filepath.Join(dir, "recheck.json"), filepath.Join(dir, "setup.json")
	if err := put(set, world.M{"agencies": agencies}); err != nil {
		return nil, err
	}
	if err := put(config, world.M{"test": true, "dispatch_url": front.url, "dispatch_user": "billing", "coverage_url": at, "app_setup": set, "days_ahead": 10, "every": "1s"}); err != nil {
		return nil, err
	}
	end, err := launch(ctx, "recheck", dir, addr, nil, bin, "serve", "-config", config, "-data", filepath.Join(dir, "data"), "-addr", addr)
	if err != nil {
		return nil, err
	}
	defer end(false)

	type answer struct {
		Findings []found        `json:"findings"`
		NoAnswer int            `json:"still_without_an_answer"`
		Checked  int            `json:"patients_checked"`
		Trouble  map[string]any `json:"trouble"`
	}
	// wait until it has nothing left to ask
	rest := func(want func(*answer) bool) (*answer, error) {
		for limit, same, last := time.Now().Add(5*time.Minute), 0, ""; time.Now().Before(limit); time.Sleep(700 * time.Millisecond) {
			var a answer
			if err := getJSON("http://"+addr+"/v1/work", &a); err != nil {
				return nil, err
			}
			line.mu.Lock()
			now := fmt.Sprint(len(a.Findings), a.NoAnswer, a.Checked, line.desk.Log["questions"])
			line.mu.Unlock()
			if same++; now != last {
				same, last = 0, now
			}
			if same >= 5 && want(&a) {
				return &a, nil
			}
			if same > 60 {
				return &a, nil
			}
		}
		return nil, fmt.Errorf("recheck was still asking after five minutes")
	}
	s, wrong, said := &bookedScore{Riders: len(riders), Faults: line.faults}, newList(), newList()
	a, err := rest(func(a *answer) bool { return a.Checked >= len(riders) })
	if err != nil {
		return nil, err
	}
	for k, v := range a.Trouble {
		wrong.add("trouble", fmt.Sprintf("%s: %v", k, v))
	}
	got := map[string]found{}
	for _, f := range a.Findings {
		got[f.PatientID] = f
	}
	s.Silent = a.NoAnswer
	silent := map[string]bool{}
	if raw, err := os.ReadFile(filepath.Join(dir, "data", "checks.jsonl")); err == nil {
		for _, l := range strings.Split(string(raw), "\n") {
			var c found
			if json.Unmarshal([]byte(l), &c) == nil && c.PatientID != "" {
				silent[c.PatientID] = c.Verdict.Kind == "no_answer"
			}
		}
	}
	for _, r := range riders {
		id := r.Patient.PatientID
		f, ok := got[id]
		kind := f.Verdict.Kind
		if !ok {
			kind = "nothing"
		}
		lead := "no insurance"
		if r.Booked != nil {
			lead = r.Booked.Payer.Kind
		}
		what := r.Kind + ", booked with " + lead + ": " + kind
		said.add(what, id)
		if silent[id] {
			continue
		}
		if kind == "person" && r.Over65 && strings.Contains(f.Verdict.Say, "Medicare number") {
			if s.Over65++; r.Kind != "fine" {
				s.Changed++
				s.Sent++
			}
			continue
		}
		if r.Kind == "fine" {
			if ok {
				s.Needless++
				wrong.add("a right booking: "+what, id+": "+f.Verdict.Say)
			}
			continue
		}
		s.Changed++
		switch {
		case !ok && r.Kind == "found" && r.Ask:
			s.Unknown++
		case !ok:
			s.Missed++
			wrong.add("nothing said: "+what, id)
		case kind == r.Kind:
			s.Named++
			if slices.Contains([]string{"changed", "found", "new_number", "pays_first"}, kind) {
				s.Numbers++
				hit := false
				for _, h := range r.Now {
					hit = hit || strings.Contains(f.Verdict.Now, h.Member)
				}
				if hit {
					s.NumbersOK++
				} else {
					wrong.add("the insurance in force is not named: "+what, id+": "+f.Verdict.Now)
				}
			}
		case (kind == "person" || kind == "ended" && r.Kind == "changed") && r.Ask: // "ask the patient for the new card"
			s.Sent++
		default:
			wrong.add("another reason: "+what, id+": "+f.Verdict.Say)
		}
	}
	// A person puts right in dispatch what can be put right. The rest stays.
	mu.Lock()
	fixed := map[string]bool{}
	for _, r := range riders {
		id := r.Patient.PatientID
		if _, ok := got[id]; ok && r.Kind != "died" && r.Kind != "pays_first" && r.Kind != "ended" && r.Kind != "fine" && len(r.Patient.Covers) > 0 {
			c := r.Patient.Covers[0]
			r.Booked, fixed[id] = &c, true
		}
	}
	mu.Unlock()
	s.Corrected = len(fixed)
	left := 0
	for id := range got {
		if !fixed[id] {
			left++
		}
	}
	if a, err = rest(func(a *answer) bool { return len(a.Findings) <= left }); err != nil {
		return nil, err
	}
	still := map[string]found{}
	for _, f := range a.Findings {
		still[f.PatientID] = f
	}
	for id := range fixed {
		if f, ok := still[id]; ok && !(byID[id].Over65 && f.Verdict.Kind == "person") {
			wrong.add("still there after the booking was put right: "+byID[id].Kind+" "+byID[id].Booked.Payer.Kind+", "+f.Verdict.Kind, id+": "+f.Verdict.Say)
		} else {
			s.Gone++
		}
	}
	line.mu.Lock()
	s.Questions = line.desk.Log["questions"]
	line.mu.Unlock()
	s.Wrong, s.Said = wrong.list(), said.list()
	return s, line.broken
}

type local struct {
	url   string
	close func() error
}

// serveLocal answers requests on a free port of this computer.
func serveLocal(h http.Handler) (*local, error) {
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	s := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: h}
	go s.ListenAndServe()
	u := url.URL{Scheme: "http", Host: s.Addr}
	return &local{u.String(), s.Close}, nil
}
