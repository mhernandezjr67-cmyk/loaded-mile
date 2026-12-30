package sim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"time"

	"loadedmile/dispatch/core"
)

const stepMin = 5

// Report is what a simulated month did and whether any rule was broken.
type Report struct {
	AgencyID     string         `json:"agency_id"`
	From         string         `json:"from"`
	To           string         `json:"to"`
	Days         int            `json:"days"`
	Counts       map[string]int `json:"counts"`
	SameDayPct   float64        `json:"same_day_on_time_pct"` // booked with 30 to 120 minutes' notice, within 15 minutes
	OnTimePct    float64        `json:"on_time_pct"`          // booked ahead, reached within 15 minutes of it
	OnTimeUpset  float64        `json:"on_time_pct_bad_days"` // same, on days with a breakdown or a crew dropout
	OnTimeQuiet  float64        `json:"on_time_pct_other_days"`
	ReadyMedian  float64        `json:"ready_call_to_pickup_median_minutes"`
	ReadyIn45    float64        `json:"ready_call_picked_up_within_45_pct"`
	EmergencyMin float64        `json:"emergency_response_median_minutes"`
	Checks       map[string]int `json:"checks_run"`
	Broken       []string       `json:"rules_broken"`
	Leftover     []string       `json:"open_after_end"`
}

type bot struct {
	ctx    context.Context
	s      *core.Service
	a      spec
	tag    string
	r      *rand.Rand
	now    time.Time
	loc    *time.Location
	disp   string
	rep    *Report
	next   map[string]time.Time // when each moving trip reaches its next step
	ready  map[string]time.Time // when each will-call patient calls
	first  map[string]time.Time // when each emergency was first seen waiting
	odo    map[string]int64     // vehicle odometers, tenths
	back   map[string]time.Time // broken vehicles and when they are fixed
	upset  map[string]bool
	papers []paper
	calm   bool // no breakdowns, sick calls or cancellations
	asked  map[string]bool
	skips  map[string]bool
	ended  map[string]string
}

type paper struct {
	at   time.Time
	file func() error
}

// Run plays one agency through the given days. Everything goes through the same service the screen uses.
func Run(ctx context.Context, s *core.Service, agencyID string, start time.Time, days int, seed uint64, calm bool, progress func(string)) (*Report, error) {
	i := slices.IndexFunc(specs, func(a spec) bool { return a.id == agencyID })
	a := specs[i]
	loc, err := time.LoadLocation(a.zone)
	if err != nil {
		return nil, err
	}
	b := &bot{calm: calm, ctx: ctx, a: a, tag: a.id[4:], r: rand.New(rand.NewPCG(seed, uint64(i))), loc: loc, disp: "DSP-" + a.id[4:] + "-1",
		next: map[string]time.Time{}, ready: map[string]time.Time{}, first: map[string]time.Time{}, odo: map[string]int64{}, back: map[string]time.Time{},
		upset: map[string]bool{}, asked: map[string]bool{}, skips: map[string]bool{}, ended: map[string]string{},
		rep: &Report{AgencyID: a.id, Days: days, Counts: map[string]int{}, Checks: map[string]int{}, Broken: []string{}, Leftover: []string{}}}
	b.now = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	end := time.Date(start.Year(), start.Month(), start.Day()+days, 0, 0, 0, 0, loc)
	b.rep.From, b.rep.To = b.now.Format(time.DateOnly), end.AddDate(0, 0, -1).Format(time.DateOnly)
	serial := 0
	b.s = &core.Service{DB: s.DB, Now: func() time.Time { return b.now }, NewID: func(p string) string {
		serial++
		return fmt.Sprintf("%s-%s-%06d", p, b.tag, serial)
	}}
	if _, err := b.s.Tick(ctx, a.id); err != nil {
		return nil, err
	}
	// After the last day nothing new is booked, and crews get eight hours to finish what they started.
	for n := 0; b.now.Before(end.Add(8 * time.Hour)); n++ {
		live := b.now.Before(end)
		if err := b.step(n, live); err != nil {
			return b.rep, fmt.Errorf("%s %s: %w", a.id, b.now.Format(time.RFC3339), err)
		}
		if live && b.now.Hour() == 23 && b.now.Minute() == 60-stepMin {
			if err := b.daily(); err != nil {
				return b.rep, err
			}
			progress(fmt.Sprintf("%s %s: %d trips done, %d rules broken", a.id, b.now.Format(time.DateOnly), b.rep.Counts["completed"], len(b.rep.Broken)))
		}
		b.now = b.now.Add(stepMin * time.Minute).In(loc)
	}
	return b.rep, b.finish()
}

func (b *bot) count(k string)         { b.rep.Counts[k]++ }
func (b *bot) chance(p float64) bool  { return b.r.Float64() < p }
func (b *bot) pick(l []string) string { return l[b.r.IntN(len(l))] }
func (b *bot) broken(format string, a ...any) {
	if len(b.rep.Broken) < 40 {
		b.rep.Broken = append(b.rep.Broken, b.now.Format("2006-01-02 15:04 ")+fmt.Sprintf(format, a...))
	}
}

// expected accepts refusals the service is right to give and passes on real failures.
func expected(err error, codes ...string) error {
	var p *core.Problem
	if errors.As(err, &p) && slices.Contains(codes, p.Code) {
		return nil
	}
	return err
}

func (b *bot) step(n int, live bool) error {
	if live {
		if err := b.calls(); err != nil {
			return fmt.Errorf("calls: %w", err)
		}
		if !b.calm {
			if err := b.trouble(); err != nil {
				return fmt.Errorf("trouble: %w", err)
			}
		}
	}
	if err := b.repairs(); err != nil {
		return fmt.Errorf("repairs: %w", err)
	}
	b.papers = slices.DeleteFunc(b.papers, func(p paper) bool {
		if p.at.After(b.now) {
			return false
		}
		if err := p.file(); err != nil {
			b.broken("paper: %v", err)
		}
		return true
	})
	if _, err := b.s.Tick(b.ctx, b.a.id); err != nil {
		return fmt.Errorf("tick: %w", err)
	}
	board, err := b.s.Board(b.ctx, b.a.id, "")
	if err != nil {
		return err
	}
	if err := b.check(board, n); err != nil {
		return err
	}
	if live {
		if err := b.dispatcher(board); err != nil {
			return fmt.Errorf("dispatcher: %w", err)
		}
	} else if err := b.confirm(board); err != nil {
		return err
	}
	if board, err = b.s.Board(b.ctx, b.a.id, ""); err != nil {
		return err
	}
	return b.crews(board, live)
}

// calls books new trips the way a phone would ring: more by day, a few at night.
func (b *bot) calls() error {
	h := b.now.Hour()
	busy := 0.25
	if h >= 8 && h < 18 {
		busy = 1
	}
	size := float64(b.a.bls+b.a.als) / 5
	pat := func() string { return fmt.Sprintf("PAT-%s-%03d", b.tag, b.a.repeats+1+b.r.IntN(60-b.a.repeats)) }
	home := func() string {
		if b.chance(0.6) {
			return fmt.Sprintf("PLC-%s-HOME%d", b.tag, 1+b.r.IntN(4))
		}
		return fmt.Sprintf("PLC-%s-RES%d", b.tag, 1+b.r.IntN(8))
	}
	hosp := func() string { return fmt.Sprintf("PLC-%s-HOSP%d", b.tag, 1+b.r.IntN(2)) }
	book := func(k core.Booking) error {
		k.CallerName, k.CallerPhone = "Sample Caller", "555-0100"
		got, err := b.s.Book(b.ctx, b.a.id, b.disp, k)
		if err != nil {
			return expected(err, "possible_duplicate")
		}
		b.count("booked_" + k.Priority)
		// Papers for one-off trips usually turn up later; some never do.
		t := got.Trips[0]
		if t.PatientID != nil && t.NeedsPCS() && b.chance(0.8) {
			b.askPCS(*t.PatientID, t.ServiceDate, false)
		}
		if t.PatientID != nil && t.PayerID != nil && t.NeedsAuth() && b.chance(0.8) {
			b.askAuth(*t.PatientID, *t.PayerID)
		}
		return nil
	}
	if b.chance(0.030 * busy * size) { // emergency
		k := core.Booking{Priority: "emergency", Level: b.pick([]string{"ALS", "ALS", "BLS"}), Reason: b.pick([]string{"Chest pain and short of breath", "Fall with hip pain", "Unresponsive, breathing"}), DestinationID: hosp()}
		if b.chance(0.35) { // scene call, patient not known yet
			k.NewOrigin = &core.NewPlace{Name: "Roadside", Address: "Sample Highway mile 12", Lat: b.a.lat + (b.r.Float64()-0.5)*0.25, Lon: b.a.lon + (b.r.Float64()-0.5)*0.3}
		} else {
			k.PatientID, k.OriginID = pat(), home()
		}
		if err := book(k); err != nil {
			return err
		}
	}
	if b.chance(0.055 * busy * size) { // hospital discharge, wants to go soon
		at := b.now.Add(time.Duration(30+b.r.IntN(90)) * time.Minute)
		if err := book(core.Booking{Priority: "urgent", Level: b.pick([]string{"BLS", "BLS", "WC", "ALS"}), PatientID: pat(), OriginID: hosp(), DestinationID: home(), PickupAt: &at,
			Reason: b.pick([]string{"Discharged after hip surgery, returning to care home", "Discharge"}), WhyAmbulance: b.pick([]string{"Cannot sit upright after hip surgery", ""})}); err != nil {
			return err
		}
	}
	if h >= 8 && h < 17 && b.chance(0.05*size) { // appointment in the next few days
		at := time.Date(b.now.Year(), b.now.Month(), b.now.Day()+1+b.r.IntN(4), 8+b.r.IntN(6), 15*b.r.IntN(4), 0, 0, b.loc)
		appt := at.Add(75 * time.Minute)
		k := core.Booking{Priority: "scheduled", Level: b.pick([]string{"BLS", "BLS", "WC", "ALS"}), PatientID: pat(), OriginID: home(), DestinationID: b.pick([]string{hosp(), "PLC-" + b.tag + "-CLIN1"}),
			PickupAt: &at, AppointmentAt: &appt, Reason: "Wound care visit that cannot be done at the home", WhyAmbulance: "Stage 4 pressure wound, cannot sit"}
		if b.chance(0.7) {
			k.Return = &core.ReturnRide{PickupAt: appt.Add(90 * time.Minute), WillCall: true}
		}
		if b.a.cct && b.chance(0.05) {
			k.Level, k.OriginID, k.DestinationID, k.Return = "CCT", "PLC-"+b.tag+"-HOSP1", "PLC-"+b.tag+"-HOSP2", nil
			k.Reason, k.WhyAmbulance = "Transfer for heart surgery not offered here", "On a ventilator and drips"
		}
		// The call taker checks the time while the caller is on the line and offers the nearest open one.
		if k.OriginID != k.DestinationID {
			o, err := b.s.Openings(b.ctx, b.a.id, core.OpeningQuery{Level: k.Level, OriginID: k.OriginID, DestinationID: k.DestinationID, PickupAt: at})
			if err != nil {
				return err
			}
			if !o.RequestedOK && len(o.Others) > 0 {
				move := o.Others[0].Sub(at)
				at, appt = at.Add(move), appt.Add(move)
				if k.Return != nil {
					k.Return.PickupAt = k.Return.PickupAt.Add(move)
				}
				b.count("other_time_offered")
			} else if !o.RequestedOK {
				b.count("no_open_time_that_day")
			}
		}
		if err := book(k); err != nil {
			return err
		}
	}
	return nil
}

func (b *bot) askPCS(patient, service string, repeat bool) {
	b.papers = append(b.papers, paper{b.now.Add(time.Duration(2+b.r.IntN(30)) * time.Hour), func() error {
		today := b.now.Format(time.DateOnly)
		good := b.now.AddDate(0, 0, 60).Format(time.DateOnly)
		b.count("pcs_received")
		_, err := b.s.RecordPCS(b.ctx, b.a.id, b.disp, core.PCS{PatientID: patient, SignerName: "Dr. Morgan Testwood", SignerRole: "MD", SignedDate: today, ExpiresDate: good, RepeatUse: repeat})
		return err
	}})
}

func (b *bot) askAuth(patient, payer string) {
	b.papers = append(b.papers, paper{b.now.Add(time.Duration(4+b.r.IntN(48)) * time.Hour), func() error {
		b.count("authorizations_received")
		_, err := b.s.RecordAuth(b.ctx, b.a.id, b.disp, core.Authorization{PatientID: patient, PayerID: payer, AuthNumber: fmt.Sprintf("PA-TEST-%05d", b.r.IntN(99999)),
			StartDate: b.now.AddDate(0, 0, -5).Format(time.DateOnly), EndDate: b.now.AddDate(0, 0, 55).Format(time.DateOnly), TripsAllowed: 40})
		return err
	}})
}

// trouble breaks things: vehicles, crews, patients and plans.
func (b *bot) trouble() error {
	perDay := func(n float64) bool { return b.chance(n * stepMin / 1440) }
	today := b.now.Format(time.DateOnly)
	if perDay(0.6) {
		var vehicle, trip string
		var odo *int64
		// Half the time it happens to a vehicle with a patient or a crew on the road.
		busy := `EXISTS (SELECT 1 FROM trips t JOIN shifts h USING (shift_id) WHERE h.vehicle_id = v.vehicle_id AND t.status IN ('enroute','on_scene','transporting'))`
		err := b.s.DB.QueryRow(b.ctx, `SELECT v.vehicle_id, COALESCE((SELECT t.trip_id FROM trips t JOIN shifts h USING (shift_id) WHERE h.vehicle_id=v.vehicle_id AND t.status='transporting' LIMIT 1),'')
			FROM vehicles v WHERE v.agency_id=$1 AND v.status='in_service' AND ($2 = false OR `+busy+`) ORDER BY md5(v.vehicle_id || $3) LIMIT 1`, b.a.id, b.chance(0.5), b.now.String()).Scan(&vehicle, &trip)
		if err == nil {
			hours := 2 + b.r.IntN(28)
			fixed := b.now.Add(time.Duration(hours) * time.Hour)
			v := core.VehicleStatus{Status: "out_of_service", Note: b.pick([]string{"Engine warning light", "Flat tire", "Stretcher lock failed", "Minor crash, no injuries"})}
			if b.chance(0.6) {
				v.BackAt = &fixed
			}
			if trip != "" && b.chance(0.7) {
				b.odo[vehicle] += int64(10 + b.r.IntN(30))
				x := b.odo[vehicle]
				odo = &x
			}
			v.Odometer = odo
			if _, err := b.s.SetVehicle(b.ctx, b.a.id, b.disp, vehicle, v); err != nil {
				return err
			}
			b.back[vehicle] = fixed
			b.upset[today] = true
			b.count("breakdowns")
			if trip != "" {
				b.count("breakdowns_with_patient_aboard")
			}
		}
	}
	if perDay(0.25) { // a whole crew drops out, now or before it starts
		var shift string
		if b.s.DB.QueryRow(b.ctx, `SELECT shift_id FROM shifts WHERE agency_id=$1 AND status='ready' AND end_at > $2 AND start_at < $2::timestamptz + interval '14 hours' ORDER BY md5(shift_id || $3) LIMIT 1`,
			b.a.id, b.now, b.now.String()).Scan(&shift) == nil {
			if _, err := b.s.DropShift(b.ctx, b.a.id, b.disp, shift, "Crew called in sick"); err != nil {
				return err
			}
			b.upset[today] = true
			b.count("crews_dropped")
		}
	}
	if perDay(0.45) { // one person calls in sick; sometimes there is a stand-in
		var shift, person, cert string
		var start, end time.Time
		if b.s.DB.QueryRow(b.ctx, `SELECT h.shift_id, c.staff_id, s.cert, h.start_at, h.end_at FROM shifts h JOIN shift_crew c USING (shift_id) JOIN staff s USING (staff_id)
			WHERE h.agency_id=$1 AND h.status='ready' AND c.active AND h.end_at > $2 AND h.start_at < $2::timestamptz + interval '20 hours' ORDER BY md5(shift_id || staff_id || $3) LIMIT 1`,
			b.a.id, b.now, b.now.String()).Scan(&shift, &person, &cert, &start, &end) == nil {
			in := ""
			if b.chance(0.6) {
				b.s.DB.QueryRow(b.ctx, `SELECT staff_id FROM staff s WHERE agency_id=$1 AND role='crew' AND cert=$2 AND staff_id<>$3 AND NOT EXISTS
					(SELECT 1 FROM shift_crew c WHERE c.staff_id=s.staff_id AND c.active AND tstzrange(c.start_at,c.end_at) && tstzrange($4,$5)) ORDER BY staff_id LIMIT 1`,
					b.a.id, cert, person, start, end).Scan(&in)
			}
			_, err := b.s.ChangeCrew(b.ctx, b.a.id, b.disp, shift, person, in, "sick")
			if err := expected(err, "patient_aboard"); err != nil {
				return err
			}
			if err == nil {
				b.upset[today] = true
				b.count("people_sick")
				if in != "" {
					b.count("stand_ins")
				}
			}
		}
	}
	if perDay(2.5) { // a caller cancels
		var trip string
		if b.s.DB.QueryRow(b.ctx, `SELECT trip_id FROM trips WHERE agency_id=$1 AND status IN ('booked','assigned','enroute','on_scene') AND NOT needs_relief AND pickup_at < $2::timestamptz + interval '30 hours'
			ORDER BY md5(trip_id || $3) LIMIT 1`, b.a.id, b.now, b.now.String()).Scan(&trip) == nil {
			if err := b.s.Cancel(b.ctx, b.a.id, b.disp, trip, b.pick([]string{"Patient refused", "Facility cancelled", "Appointment moved", "Family will drive"}), ""); err != nil {
				return err
			}
			b.count("cancel_calls")
		}
	}
	if perDay(0.3) { // a dialysis patient goes into hospital for a visit or two
		repeat := fmt.Sprintf("RPT-%s-%02d", b.tag, 1+b.r.IntN(b.a.repeats))
		for d := 1; d <= 3; d++ {
			date := b.now.AddDate(0, 0, d).Format(time.DateOnly)
			if err := b.s.SkipRepeat(b.ctx, b.a.id, b.disp, repeat, date, "Patient is in hospital"); err != nil {
				return err
			}
			b.skips[repeat+date] = true
		}
		b.count("standing_rides_paused")
	}
	if b.now.Day() == 20 && b.now.Hour() == 9 && b.now.Minute() == 0 { // one standing ride ends for good
		repeat := fmt.Sprintf("RPT-%s-02", b.tag)
		if err := b.s.EndRepeat(b.ctx, b.a.id, b.disp, repeat, today, "Moved to home dialysis"); err != nil {
			return err
		}
		b.ended[repeat] = today
	}
	if perDay(0.35) { // a routine patient gets worse and becomes an emergency
		var trip string
		if b.s.DB.QueryRow(b.ctx, `SELECT trip_id FROM trips WHERE agency_id=$1 AND status IN ('assigned','on_scene','transporting') AND priority='scheduled' AND level<>'WC' AND pickup_at < $2::timestamptz + interval '2 hours'
			ORDER BY md5(trip_id || $3) LIMIT 1`, b.a.id, b.now, b.now.String()).Scan(&trip) == nil {
			up, hosp := "emergency", "PLC-"+b.tag+"-HOSP1"
			why := "Low blood pressure and confusion, going to the emergency room"
			err := b.s.EditTrip(b.ctx, b.a.id, b.disp, trip, core.Edit{Priority: &up, DestinationID: &hosp, Reason: &why})
			if err := expected(err, "same_place"); err != nil {
				return err
			}
			if err == nil {
				b.count("raised_to_emergency")
			}
		}
	}
	return nil
}

func (b *bot) repairs() error {
	ids := make([]string, 0, len(b.back))
	for v := range b.back {
		ids = append(ids, v)
	}
	sort.Strings(ids)
	for _, v := range ids {
		if b.now.Before(b.back[v]) {
			continue
		}
		delete(b.back, v)
		if _, err := b.s.SetVehicle(b.ctx, b.a.id, b.disp, v, core.VehicleStatus{Status: "in_service"}); err != nil {
			return err
		}
	}
	return nil
}

// confirm plays the dispatcher answering a critical alert, one to two steps after it appears.
func (b *bot) confirm(board *core.Board) error {
	for _, t := range board.Trips {
		if t.ShiftID != nil || (t.Priority != "emergency" && !t.NeedsRelief) || t.Status != "booked" {
			continue
		}
		if _, seen := b.first[t.TripID]; !seen {
			b.first[t.TripID] = b.now
			if b.chance(0.3) {
				continue
			}
		}
		list, err := b.s.Suggest(b.ctx, b.a.id, t.TripID)
		if err != nil {
			return err
		}
		if len(list) == 0 || !list[0].OK || list[0].ArriveAt.Sub(b.now) > 40*time.Minute {
			// Nobody close enough. After ten minutes of trying, outside help takes the patient.
			if b.now.Sub(b.first[t.TripID]) >= 10*time.Minute {
				if err := b.s.Cancel(b.ctx, b.a.id, b.disp, t.TripID, "no unit close enough", "Sample County Rescue"); err != nil {
					return err
				}
				b.count("handed_to_outside_help")
			}
			continue
		}
		if err := b.s.Assign(b.ctx, b.a.id, b.disp, t.TripID, list[0].ShiftID); err != nil {
			return err
		}
		if t.NeedsRelief {
			b.count("relief_crews_confirmed")
		} else {
			b.count("emergencies_confirmed")
		}
	}
	return nil
}

func (b *bot) dispatcher(board *core.Board) error {
	if err := b.confirm(board); err != nil {
		return err
	}
	for _, t := range board.Trips {
		if t.WillCall && t.Status != "completed" && t.Status != "cancelled" {
			at, ok := b.ready[t.TripID]
			if !ok {
				at = t.PickupAt.Add(time.Duration(b.r.NormFloat64()*25) * time.Minute)
				b.ready[t.TripID] = at
			}
			if b.now.After(at) && b.outDone(board, t) {
				if err := b.s.Ready(b.ctx, b.a.id, b.disp, t.TripID); err != nil {
					return err
				}
				b.count("ready_calls")
			}
		}
		// Nobody came for hours: the facility gives up. Counted, never hidden.
		if t.Status == "booked" && t.Priority != "emergency" && !t.NeedsRelief && !t.WillCall && b.now.Sub(t.PickupAt) > 3*time.Hour {
			if err := b.s.Cancel(b.ctx, b.a.id, b.disp, t.TripID, "No unit available, caller used another service", ""); err != nil {
				return err
			}
			b.count("turned_away")
		}
	}
	for _, a := range board.Alerts {
		if a.Kind == "crew_problem" && b.chance(0.2) { // put a stranded crew in a spare vehicle
			var spare string
			if b.s.DB.QueryRow(b.ctx, `SELECT v.vehicle_id FROM shifts h JOIN vehicles o ON o.vehicle_id=h.vehicle_id JOIN vehicles v ON v.agency_id=h.agency_id AND v.level=o.level AND v.status='in_service'
				WHERE h.shift_id=$1 AND h.status='ready' AND o.status='out_of_service' AND NOT EXISTS (SELECT 1 FROM shifts x WHERE x.vehicle_id=v.vehicle_id AND x.status='ready'
				AND tstzrange(x.start_at,x.end_at) && tstzrange(h.start_at,h.end_at)) ORDER BY v.vehicle_id LIMIT 1`, a.SubjectID).Scan(&spare) == nil {
				_, err := b.s.SwapVehicle(b.ctx, b.a.id, b.disp, a.SubjectID, spare)
				if err := expected(err, "unit_busy"); err != nil {
					return err
				} else if err == nil {
					b.count("vehicle_swaps")
				}
			}
		}
		if a.Kind == "paperwork" && len(a.SubjectID) > 3 && a.SubjectID[:3] == "RPT" && !b.asked[a.SubjectID+a.Message] {
			b.asked[a.SubjectID+a.Message] = true
			if b.chance(0.8) {
				var patient string
				var payer *string
				if err := b.s.DB.QueryRow(b.ctx, `SELECT patient_id, payer_id FROM repeat_rides JOIN patients USING (patient_id) WHERE repeat_id=$1`, a.SubjectID).Scan(&patient, &payer); err != nil {
					return err
				}
				b.askPCS(patient, "", true)
				if payer != nil {
					b.askAuth(patient, *payer)
				}
			}
		}
	}
	return nil
}

func (b *bot) outDone(board *core.Board, t *core.Trip) bool {
	for _, x := range board.Trips {
		if x.RoundID != nil && t.RoundID != nil && *x.RoundID == *t.RoundID && x.Leg == "out" {
			return x.Status == "completed" || x.Status == "cancelled"
		}
	}
	return true
}

// crews drives: each crew leaves in time for its next trip, and every leg takes a bit more or less than planned.
func (b *bot) crews(board *core.Board, live bool) error {
	trips := map[string]*core.Trip{}
	for _, t := range board.Trips {
		trips[t.TripID] = t
	}
	noise := func(d time.Duration) time.Time {
		return b.now.Add(time.Duration(float64(d) * math.Exp(b.r.NormFloat64()*0.18)))
	}
	for _, u := range board.Units {
		actor := b.disp
		if len(u.Crew) > 0 && u.Status == "ready" {
			actor = u.Crew[0].StaffID
		}
		var moving, waiting *core.Trip
		for _, id := range u.TripIDs {
			t := trips[id]
			if t == nil { // tomorrow's trip
				continue
			}
			if t.Status == "assigned" {
				if waiting == nil && !t.WillCall {
					waiting = t
				}
			} else if t.Status != "booked" {
				moving = t
			}
		}
		if moving == nil {
			if waiting == nil || !u.OnDuty || (u.VehicleOut) {
				continue
			}
			mph := 32.0
			if waiting.Priority == "emergency" {
				mph = 42
			}
			drive := core.Travel(u.Pos, core.Point{Lat: waiting.OriginLat, Lon: waiting.OriginLon}, mph)
			if waiting.Priority != "emergency" && !waiting.NeedsRelief && b.now.Before(waiting.PickupAt.Add(-drive-6*time.Minute)) {
				continue
			}
			if err := b.s.Advance(b.ctx, b.a.id, actor, waiting.TripID, core.Progress{Status: "enroute"}); err != nil {
				return err
			}
			b.next[waiting.TripID] = noise(drive)
			continue
		}
		due := b.next[moving.TripID]
		if b.now.Before(due) {
			continue
		}
		// Time the next leg from when this one really ended, not from the five-minute step that noticed it.
		noise := func(d time.Duration) time.Time {
			return due.Add(time.Duration(float64(d) * math.Exp(b.r.NormFloat64()*0.18)))
		}
		from, to := core.Point{Lat: moving.OriginLat, Lon: moving.OriginLon}, core.Point{Lat: moving.DestLat, Lon: moving.DestLon}
		p := core.Progress{}
		switch moving.Status {
		case "enroute":
			p.Status = "on_scene"
			b.next[moving.TripID] = noise(core.SceneTime(moving.Level))
		case "on_scene":
			p.Status = "transporting"
			x := b.odo[u.VehicleID]
			p.Odometer = &x
			b.next[moving.TripID] = noise(core.Travel(from, to, 32))
		case "transporting":
			p.Status = "arrived"
			b.odo[u.VehicleID] += int64(core.Miles(from, to)*10*(1+b.r.Float64()*0.08)) + 1
			if x := b.odo[u.VehicleID]; !b.chance(0.02) { // now and then a crew forgets
				p.Odometer = &x
			}
			b.next[moving.TripID] = noise(core.OffloadTime(moving.Level))
		case "arrived":
			p.Status = "completed"
			b.count("completed")
		}
		if err := b.s.Advance(b.ctx, b.a.id, actor, moving.TripID, p); err != nil {
			return err
		}
	}
	return nil
}
