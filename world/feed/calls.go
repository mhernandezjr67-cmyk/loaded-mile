package main

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/dispatch/core"
	"loadedmile/world"
)

// callScore is how the dispatch part ran two weeks of one agency's calls.
type callScore struct {
	Agency      string            `json:"agency_id"`
	From        string            `json:"from"`
	Days        int               `json:"days"`
	Calls       int               `json:"calls"`
	Done        int               `json:"calls_completed"`
	Cancelled   int               `json:"calls_cancelled_by_the_caller"`
	Lost        int               `json:"calls_missing_from_the_billing_list"`
	TurnedAway  int               `json:"calls_no_unit_could_take"`
	Emergencies int               `json:"emergencies"`
	Response    int               `json:"emergency_response_median_minutes"`
	Late        int               `json:"booked_rides_more_than_15_minutes_late"`
	Booked      int               `json:"booked_rides"`
	WrongMiles  int               `json:"rides_with_wrong_miles"`
	Missing     int               `json:"papers_really_missing"`
	Caught      int               `json:"missing_papers_it_listed"`
	Needless    int               `json:"papers_it_listed_that_were_not_missing"`
	Asked       int               `json:"times_a_person_was_needed"`
	Refused     map[string]int    `json:"requests_refused"`
	Examples    map[string]string `json:"examples"`
}

var where = map[string][2]float64{"77002": {29.757, -95.363}, "77030": {29.707, -95.401}, "77520": {29.746, -94.965}, "77598": {29.543, -95.144}, "77511": {29.419, -95.244}, "77577": {29.295, -95.292}, "75201": {32.788, -96.799}, "75230": {32.901, -96.789}, "75060": {32.802, -96.955}, "75801": {31.762, -95.631}, "75751": {32.205, -95.855}, "78624": {30.275, -98.872}, "78631": {30.300, -99.247}, "78643": {30.750, -98.675}}

type spot struct{ lat, lon float64 }

func (o *office) spot(p *world.Place) spot {
	d, c := world.Roll(o.w.Seed, "spot", p.Name, p.Street), where[p.Town.Zip()]
	return spot{c[0] + float64(d.Between(-450, 450))/10000, c[1] + float64(d.Between(-450, 450))/10000}
}

// calls plays the agency's callers, dispatcher and crews against the dispatch
// part's own service, on a clock of its own.
func calls(ctx context.Context, o *office, db *database, from string, days int) (*callScore, error) {
	url, err := db.create(ctx, "dispatch")
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	zone, _ := time.LoadLocation("America/Chicago")
	first, _ := time.ParseInLocation(time.DateOnly, from, zone)
	now := first.Add(-12 * time.Hour)
	serial := 0
	s := &core.Service{DB: pool, Now: func() time.Time { return now }, NewID: func(p string) string { serial++; return fmt.Sprintf("%s-%06d", p, serial) }}
	if err := s.Migrate(ctx); err != nil {
		return nil, err
	}
	r := &callScore{Agency: o.id, From: from, Days: days, Refused: map[string]int{}, Examples: map[string]string{}}
	var bad error
	put := func(sql string, args ...any) {
		if bad == nil {
			_, bad = pool.Exec(ctx, sql, args...)
		}
	}
	// The agency: vehicles, crews and shifts, enough for its busiest days.
	put(`INSERT INTO agencies (agency_id, name, timezone) VALUES ($1,$2,'America/Chicago')`, o.id, o.a.Name)
	for level, code := range map[string]string{"BLS": "A0428", "ALS": "A0427", "CCT": "A0434", "WC": "A0428"} {
		put(`INSERT INTO rates VALUES ($1,$2,$3,$4)`, o.id, level, o.a.Prices[code], o.a.Prices["A0425"])
	}
	put(`INSERT INTO staff (staff_id, agency_id, name, role) VALUES ('DSP-1',$1,'Sample Dispatcher','dispatcher')`, o.id)
	base := o.spot(o.a.Hospitals[0])
	put(`INSERT INTO places VALUES ('BASE',$1,'Station','base','1 Sample St',$2,$3)`, o.id, base.lat, base.lon)
	odometer, busy := map[string]int64{}, map[string]string{} // busy is the trip each vehicle is out on
	for i := 0; i < 11; i++ {
		v, level, cert := fmt.Sprintf("VEH-%02d", i+1), "ALS", "PARAMEDIC"
		if i == 10 {
			level, cert = "CCT", "CCP"
		}
		odometer[v] = int64(100000 * (i + 1))
		put(`INSERT INTO vehicles (vehicle_id, agency_id, name, level, max_weight_lb, base_id) VALUES ($1,$2,$3,$4,700,'BASE')`, v, o.id, v, level)
		for k, at := range []string{"07:00", "19:00"} {
			pair := []string{fmt.Sprintf("CRW-%02d%d1", i, k), fmt.Sprintf("CRW-%02d%d2", i, k)}
			for j, c := range []string{cert, "EMT"} {
				put(`INSERT INTO staff VALUES ($1,$2,$3,'crew',$4,'2030-01-01',true)`, pair[j], o.id, "Sample "+pair[j], c)
			}
			put(`INSERT INTO shift_patterns VALUES ($1,$2,$3,$4,$5,$6,12,$7,NULL)`, fmt.Sprintf("PTN-%02d%d", i, k), o.id, v, pair, []int{0, 1, 2, 3, 4, 5, 6}, at, world.AddDays(from, -2))
		}
	}
	for _, p := range o.w.Payers {
		kind, rule := "commercial", "never"
		switch p.Kind {
		case "medicare":
			kind = "medicare"
		case "texas_medicaid", "medicaid_plan":
			kind, rule = "medicaid", "non_emergency"
		default:
			if p.AuthNeeded {
				rule = "non_emergency"
			}
		}
		put(`INSERT INTO payers VALUES ($1,$2,$3,$4,$5)`, p.PayerID, o.id, p.Name, kind, rule)
	}
	put(`INSERT INTO payers VALUES ('SELF',$1,'Self pay','self_pay','never')`, o.id)

	places, people := map[string]bool{}, map[string]bool{}
	place := func(p *world.Place) string {
		id := "PLC-" + p.Street + p.Town.Zip()
		if !places[id] {
			places[id] = true
			kind := map[string]string{"hospital": "hospital", "skilled_nursing": "nursing_home", "dialysis_center": "dialysis", "physician_office": "clinic", "residence": "residence", "scene": "scene"}[p.Kind]
			x := o.spot(p)
			put(`INSERT INTO places VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, o.id, p.Name, kind, p.Street, x.lat, x.lon)
		}
		return id
	}
	person := func(p *world.Patient, covers []world.Cover) {
		if people[p.PatientID] {
			return
		}
		people[p.PatientID] = true
		payer, id := "SELF", ""
		if len(covers) > 0 {
			payer, id = covers[0].Payer.PayerID, covers[0].Member
		}
		put(`INSERT INTO patients VALUES ($1,$2,$3,$4,$5,$6,$7)`, p.PatientID, o.id, p.First+" "+p.Last, p.Birth, p.WeightLb, payer, id)
	}
	refuse := func(what string, err error) {
		k := what + ": " + plainReason(err.Error())
		r.Refused[k]++
		if r.Examples[k] == "" {
			r.Examples[k] = now.Format("2006-01-02 15:04")
		}
	}

	// What will happen, and when.
	type todo struct {
		at time.Time
		do func()
	}
	var plan []todo
	later := func(at time.Time, f func()) { plan = append(plan, todo{at, f}) }
	mine, theirs := map[string]*world.Trip{}, map[string]string{} // their trip number to our trip, and back
	at := func(day string, minute int) time.Time {
		d, _ := time.ParseInLocation(time.DateOnly, day, zone)
		return d.Add(time.Duration(minute) * time.Minute)
	}
	last := world.AddDays(from, days-1)
	pcs := map[string]bool{}
	for _, f := range o.trips {
		t := f.t
		if t.Date < from || t.Date > last || t.CopyOf != nil {
			continue
		}
		r.Calls++
		due := at(t.Date, t.Minute)
		b := core.Booking{Priority: "scheduled", Level: map[string]string{"A0428": "BLS", "A0429": "BLS", "A0434": "CCT"}[t.Code], PatientID: t.Patient.PatientID, CallerName: "Sample Caller", CallerPhone: "555-0100", Reason: "Called for " + t.Problem.Words(), WhyAmbulance: t.Problem.Why(), PickupAt: &due, AllowDuplicate: true}
		if b.Level == "" {
			b.Level = "ALS"
		}
		when := due.Add(-20 * time.Hour)
		if t.Kind == world.Emergency || t.Kind == world.Refusal || t.Kind == world.Cancelled {
			b.Priority, b.PickupAt, when = "emergency", nil, due
			r.Emergencies++
		} else {
			r.Booked++
			if t.Has("no_reason") {
				b.WhyAmbulance = ""
			}
		}
		if when.Before(first.Add(-11 * time.Hour)) {
			when = first.Add(-11 * time.Hour)
		}
		later(when, func() {
			person(t.Patient, t.Covers)
			b.OriginID, b.DestinationID = place(t.Origin), place(t.Dest)
			if len(t.Covers) > 0 {
				b.PayerID, b.MemberID = t.Covers[0].Payer.PayerID, t.Covers[0].Member
			}
			got, err := s.Book(ctx, o.id, "DSP-1", b)
			if err != nil {
				refuse("booking", err)
				return
			}
			mine[got.Trips[0].TripID], theirs[t.TripID] = t, got.Trips[0].TripID
			if t.Kind == world.Cancelled {
				later(now.Add(4*time.Minute), func() {
					if err := s.Cancel(ctx, o.id, "DSP-1", theirs[t.TripID], "Caller cancelled", ""); err != nil {
						refuse("cancelling", err)
					}
					r.Cancelled++
				})
			}
		})
		if t.PCS != nil && !t.Has("no_pcs") && !t.Has("wrong_pcs_signer") && !t.Has("pcs_lapsed") {
			x := *t.PCS
			if key := t.Patient.PatientID + x.Signed; !pcs[key] {
				pcs[key] = true
				day := at(x.Signed, 600)
				if day.Before(first) {
					day = first.Add(-9 * time.Hour)
				}
				later(day, func() {
					person(t.Patient, t.Covers)
					role := map[string]string{"attending_physician": "MD", "registered_nurse": "RN", "discharge_planner": "DP", "case_manager": "CM"}[x.Role]
					if _, err := s.RecordPCS(ctx, o.id, "DSP-1", core.PCS{PatientID: t.Patient.PatientID, SignerName: x.Signer, SignerRole: role, SignedDate: x.Signed, ExpiresDate: world.AddDays(x.Signed, 60)}); err != nil {
						refuse("recording a certification", err)
					}
				})
			}
		}
		if t.Auth != nil && !t.Has("no_authorization") && !pcs[t.Auth.Number] {
			pcs[t.Auth.Number] = true
			later(when.Add(time.Hour), func() {
				person(t.Patient, t.Covers)
				if _, err := s.RecordAuth(ctx, o.id, "DSP-1", core.Authorization{PatientID: t.Patient.PatientID, PayerID: t.Covers[0].Payer.PayerID, AuthNumber: t.Auth.Number, StartDate: t.Auth.From, EndDate: t.Auth.To, TripsAllowed: 60}); err != nil {
					refuse("recording an authorization", err)
				}
			})
		}
	}

	next, firstSeen := map[string]time.Time{}, map[string]time.Time{}
	end := first.AddDate(0, 0, days).Add(8 * time.Hour)
	const step = 5 * time.Minute
	for ; now.Before(end); now = now.Add(step) {
		sort.SliceStable(plan, func(i, j int) bool { return plan[i].at.Before(plan[j].at) })
		for len(plan) > 0 && !plan[0].at.After(now) {
			do := plan[0].do
			plan = plan[1:]
			do()
		}
		if bad != nil {
			return nil, bad
		}
		if _, err := s.Tick(ctx, o.id); err != nil {
			return nil, fmt.Errorf("tick at %s: %w", now, err)
		}
		board, err := s.Board(ctx, o.id, "")
		if err != nil {
			return nil, err
		}
		trips := map[string]*core.Trip{}
		for _, t := range board.Trips {
			trips[t.TripID] = t
			if t.Status != "booked" || t.ShiftID != nil {
				continue
			}
			if t.Priority != "emergency" && !t.NeedsRelief {
				if now.Sub(t.PickupAt) > 3*time.Hour {
					s.Cancel(ctx, o.id, "DSP-1", t.TripID, "No unit available", "")
					r.TurnedAway++
				}
				continue
			}
			if firstSeen[t.TripID].IsZero() {
				firstSeen[t.TripID] = now
			}
			list, err := s.Suggest(ctx, o.id, t.TripID)
			if err != nil {
				return nil, err
			}
			i := slices.IndexFunc(list, func(x core.Suggestion) bool { return x.OK })
			if i < 0 {
				if now.Sub(firstSeen[t.TripID]) > 25*time.Minute {
					s.Cancel(ctx, o.id, "DSP-1", t.TripID, "no unit close enough", "Sample County Rescue")
					r.TurnedAway++
				}
				continue
			}
			r.Asked++ // a person confirms every emergency, by design
			if err := s.Assign(ctx, o.id, "DSP-1", t.TripID, list[i].ShiftID); err != nil {
				refuse("sending a unit", err)
			}
		}
		for _, u := range board.Units {
			if err := drive(ctx, s, o, u, trips, mine, odometer, busy, next, now, r, refuse); err != nil {
				return nil, err
			}
		}
	}
	return r, o.tally(ctx, s, r, mine, theirs, from, last)
}

// drive moves one crew along: to the patient, to the hospital, and clear.
func drive(ctx context.Context, s *core.Service, o *office, u core.BoardUnit, trips map[string]*core.Trip, mine map[string]*world.Trip, odometer map[string]int64, busy map[string]string, next map[string]time.Time, now time.Time, r *callScore, refuse func(string, error)) error {
	actor := "DSP-1"
	if len(u.Crew) > 0 && u.Status == "ready" {
		actor = u.Crew[0].StaffID
	}
	var moving, waiting *core.Trip
	for _, id := range u.TripIDs {
		t := trips[id]
		switch {
		case t == nil:
		case t.Status == "assigned":
			if waiting == nil {
				waiting = t
			}
		case t.Status != "booked":
			moving = t
		}
	}
	if moving == nil {
		if waiting == nil || !u.OnDuty || u.VehicleOut || busy[u.VehicleID] != "" { // the last crew may still be out in it
			return nil
		}
		mph := 32.0
		if waiting.Priority == "emergency" {
			mph = 42
		}
		way := core.Travel(u.Pos, core.Point{Lat: waiting.OriginLat, Lon: waiting.OriginLon}, mph)
		if waiting.Priority != "emergency" && now.Before(waiting.PickupAt.Add(-way-6*time.Minute)) {
			return nil
		}
		if err := s.Advance(ctx, o.id, actor, waiting.TripID, core.Progress{Status: "enroute"}); err != nil {
			refuse("starting a trip", err)
			return nil
		}
		next[waiting.TripID], busy[u.VehicleID] = now.Add(way), waiting.TripID
		return nil
	}
	due := next[moving.TripID]
	if now.Before(due) {
		return nil
	}
	t := mine[moving.TripID]
	p := core.Progress{}
	switch moving.Status {
	case "enroute":
		p.Status = "on_scene"
		next[moving.TripID] = now.Add(core.SceneTime(moving.Level))
	case "on_scene":
		if t.Kind == world.Refusal || t.DiedBeforeLoading {
			r.Cancelled++
			delete(busy, u.VehicleID)
			if err := s.Cancel(ctx, o.id, "DSP-1", moving.TripID, "Patient was not transported", ""); err != nil {
				refuse("closing a refusal", err)
			}
			return nil
		}
		p.Status = "transporting"
		if x := odometer[u.VehicleID]; !t.Has("no_miles") {
			p.Odometer = &x
		}
		next[moving.TripID] = now.Add(time.Duration(t.Miles) * time.Minute / 6)
	case "transporting":
		p.Status = "arrived"
		odometer[u.VehicleID] += t.Miles
		if x := odometer[u.VehicleID]; !t.Has("no_miles") {
			p.Odometer = &x
		}
		next[moving.TripID] = now.Add(core.OffloadTime(moving.Level))
	case "arrived":
		p.Status = "completed"
		delete(busy, u.VehicleID)
	}
	if err := s.Advance(ctx, o.id, actor, moving.TripID, p); err != nil {
		refuse("moving a trip along", err)
	}
	return nil
}

// tally holds the billing list against what really happened.
func (o *office) tally(ctx context.Context, s *core.Service, r *callScore, mine map[string]*world.Trip, theirs map[string]string, from, to string) error {
	feed, err := s.Billing(ctx, o.id, from, to)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var waits []int
	note := func(k string, t *world.Trip) {
		if r.Examples[k] == "" {
			r.Examples[k] = t.TripID
		}
	}
	for _, x := range feed.Trips {
		t := mine[x.TripID]
		if t == nil {
			continue
		}
		seen[t.TripID] = true
		if x.OnSceneAt != nil {
			wait := int(x.OnSceneAt.Sub(x.PickupAt).Minutes())
			if x.Priority == "emergency" {
				waits = append(waits, wait)
			} else if wait > 15 {
				r.Late++
			}
		}
		if x.Status != "completed" {
			continue
		}
		r.Done++
		if !t.Has("no_miles") && (x.MilesLoaded == nil || *x.MilesLoaded != t.Miles) {
			r.WrongMiles++
			note("wrong miles", t)
		}
		want := map[string]bool{}
		planned := t.Kind != world.Emergency
		if len(t.Covers) > 0 && planned && (t.PCS == nil || t.Has("no_pcs") || t.Has("wrong_pcs_signer") || t.Has("pcs_lapsed")) {
			want["pcs_missing"] = true
		}
		if len(t.Covers) > 0 && planned && t.Covers[0].Payer.AuthNeeded && (t.Auth == nil || t.Has("no_authorization")) {
			want["auth_missing"] = true
		}
		if t.Has("no_miles") {
			want["mileage_missing"] = true
		}
		if t.Has("no_reason") && planned {
			want["why_ambulance_missing"] = true
		}
		r.Missing += len(want)
		for _, g := range x.BillingGaps {
			if want[g.Code] {
				r.Caught++
				delete(want, g.Code)
			} else {
				r.Needless++
				note("needless "+g.Code, t)
			}
		}
		for k := range want {
			note("missed "+k, t)
		}
	}
	for id := range theirs {
		if !seen[id] {
			r.Lost++
		}
	}
	sort.Ints(waits)
	if len(waits) > 0 {
		r.Response = waits[len(waits)/2]
	}
	return nil
}
