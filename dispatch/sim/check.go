package sim

import (
	"fmt"
	"math"
	"sort"
	"time"

	"loadedmile/dispatch/core"
)

// These checks read the tables directly and do not call the planner, so a planner mistake cannot hide itself.

// rules that must hold at every step. Each query lists offenders and must return nothing.
var always = map[string]string{
	"emergency or relief trip on a unit without a dispatcher's confirmation": `SELECT t.trip_id FROM trips t LEFT JOIN staff s ON s.staff_id = t.confirmed_by
		WHERE t.agency_id=$1 AND t.shift_id IS NOT NULL AND (t.priority='emergency' OR t.needs_relief) AND s.role IS DISTINCT FROM 'dispatcher'`,
	"one crew on two trips at once": `SELECT shift_id FROM trips WHERE agency_id=$1 AND status IN ('enroute','on_scene','transporting','arrived') GROUP BY shift_id HAVING count(*) > 1`,
	"waiting trip left on a dropped shift or a broken vehicle": `SELECT t.trip_id FROM trips t JOIN shifts h USING (shift_id) JOIN vehicles v USING (vehicle_id)
		WHERE t.agency_id=$1 AND t.status='assigned' AND (h.status='dropped' OR (v.status='out_of_service' AND (v.back_at IS NULL OR v.back_at >= h.end_at)))`,
	"trip on a vehicle below its level or weight": `SELECT t.trip_id FROM trips t JOIN shifts h USING (shift_id) JOIN vehicles v USING (vehicle_id) LEFT JOIN patients p USING (patient_id)
		WHERE t.agency_id=$1 AND t.status IN ('assigned','enroute') AND (array_position(ARRAY['WC','BLS','ALS','CCT'], v.level) < array_position(ARRAY['WC','BLS','ALS','CCT'], t.level) OR p.weight_lb > v.max_weight_lb)`,
	"trip with a crew that is not certified for it": `SELECT t.trip_id FROM trips t JOIN shifts h USING (shift_id) LEFT JOIN shift_crew c ON c.shift_id=h.shift_id AND c.active
		LEFT JOIN staff s ON s.staff_id=c.staff_id AND s.cert_expires >= h.service_date
		WHERE t.agency_id=$1 AND t.status IN ('assigned','enroute') GROUP BY t.trip_id, t.level HAVING NOT CASE t.level
			WHEN 'WC' THEN count(s.staff_id) >= 1
			WHEN 'BLS' THEN count(*) FILTER (WHERE s.cert IN ('EMT','PARAMEDIC','CCP')) >= 2
			WHEN 'ALS' THEN count(*) FILTER (WHERE s.cert IN ('EMT','PARAMEDIC','CCP')) >= 2 AND count(*) FILTER (WHERE s.cert IN ('PARAMEDIC','CCP')) >= 1
			ELSE count(*) FILTER (WHERE s.cert IN ('EMT','PARAMEDIC','CCP')) >= 2 AND count(*) FILTER (WHERE s.cert = 'CCP') >= 1 END`,
	"trip due within two hours with no crew and no alert": `SELECT t.trip_id FROM trips t WHERE t.agency_id=$1 AND t.shift_id IS NULL AND t.status='booked' AND t.pickup_at < $2::timestamptz + interval '2 hours'
		AND NOT EXISTS (SELECT 1 FROM alerts a WHERE a.subject_id=t.trip_id AND a.closed_at IS NULL AND a.kind IN ('no_crew','confirm_emergency','relief_needed') AND a.severity='critical')`,
	"confirmed emergency not driving after ten minutes and no alert": `SELECT t.trip_id FROM trips t WHERE t.agency_id=$1 AND (t.priority='emergency' OR t.needs_relief) AND t.status='assigned' AND t.confirmed_at < $2::timestamptz - interval '10 minutes'
		AND NOT EXISTS (SELECT 1 FROM alerts a WHERE a.subject_id=t.trip_id AND a.closed_at IS NULL AND a.kind='not_moving' AND a.severity='critical')`,
	"trip waiting on a shift that has ended": `SELECT t.trip_id FROM trips t JOIN shifts h USING (shift_id) WHERE t.agency_id=$1 AND t.status='assigned' AND h.end_at <= $2::timestamptz`,
	"pickup 20 minutes overdue with no late warning": `SELECT t.trip_id FROM trips t WHERE t.agency_id=$1 AND t.shift_id IS NOT NULL AND t.status='assigned' AND NOT t.will_call AND t.priority<>'emergency' AND NOT t.needs_relief
		AND t.pickup_at < $2::timestamptz - interval '20 minutes' AND NOT EXISTS (SELECT 1 FROM alerts a WHERE a.subject_id=t.trip_id AND a.closed_at IS NULL AND a.kind='late')`,
}

// rules checked at the end of each day.
var nightly = map[string]string{
	"authorization used more times than it allows": `SELECT a.auth_id FROM authorizations a JOIN trips t USING (auth_id) WHERE a.agency_id=$1 AND t.status<>'cancelled' GROUP BY a.auth_id, a.trips_allowed HAVING count(*) > a.trips_allowed`,
	"PCS attached to a trip it does not cover": `SELECT t.trip_id FROM trips t JOIN pcs p USING (pcs_id) WHERE t.agency_id=$1 AND (p.patient_id<>t.patient_id OR p.expires_date < t.service_date
		OR (t.repeat_id IS NOT NULL AND (NOT p.repeat_use OR p.signed_date > t.service_date)) OR p.signed_date > t.service_date + 2)`,
	"PCS nobody signed or recorded":          `SELECT pcs_id FROM pcs p LEFT JOIN staff s ON s.staff_id=p.recorded_by WHERE p.agency_id=$1 AND (s.role IS DISTINCT FROM 'dispatcher' OR trim(p.signer_name)='')`,
	"completed trip with steps out of order": `SELECT trip_id FROM trips WHERE agency_id=$1 AND status='completed' AND NOT COALESCE(enroute_at <= on_scene_at AND on_scene_at <= transporting_at AND transporting_at <= arrived_at AND arrived_at <= completed_at, false)`,
	"cancelled trip with no reason":          `SELECT trip_id FROM trips WHERE agency_id=$1 AND status='cancelled' AND cancel_reason=''`,
	"service date is not the local pickup date": `SELECT t.trip_id FROM trips t JOIN agencies a USING (agency_id) WHERE t.agency_id=$1 AND t.created_at > $2::timestamptz - interval '1 day' AND NOT t.will_call
		AND t.leg='out' AND (t.pickup_at AT TIME ZONE a.timezone)::date <> t.service_date`,
	"claim on a trip that was not completed": `SELECT trip_id FROM trips WHERE agency_id=$1 AND claim_id IS NOT NULL AND status<>'completed'`,
	"record that points into another agency": `SELECT t.trip_id FROM trips t JOIN shifts h USING (shift_id) JOIN places p ON p.place_id=t.origin_id WHERE t.agency_id=$1 AND (h.agency_id<>$1 OR p.agency_id<>$1)`,
}

func (b *bot) rules(set map[string]string) error {
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		var bad []string
		sql := `SELECT COALESCE(array_agg(q.id), '{}') FROM (` + set[name] + `) q(id) WHERE $2::timestamptz IS NOT NULL`
		if err := b.s.DB.QueryRow(b.ctx, sql, b.a.id, b.now).Scan(&bad); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		b.rep.Checks[name]++
		if len(bad) > 0 {
			b.broken("%s: %v", name, bad)
		}
	}
	return nil
}

func (b *bot) check(board *core.Board, n int) error {
	if err := b.rules(always); err != nil {
		return err
	}
	if n%6 == 0 { // running the autopilot twice must change nothing the second time
		r, err := b.s.Tick(b.ctx, b.a.id)
		if err != nil {
			return err
		}
		b.rep.Checks["second autopilot pass changes nothing"]++
		if r.RepeatTrips+r.Shifts+r.Assigned+r.Moved+r.Released > 0 {
			b.broken("second autopilot pass changed something: %+v", *r)
		}
	}
	return nil
}

func (b *bot) daily() error {
	if err := b.rules(nightly); err != nil {
		return err
	}
	// Bill everything that is ready, the way the billing module would.
	from, today := b.now.AddDate(0, 0, -7).Format(time.DateOnly), b.now.Format(time.DateOnly)
	feed, err := b.s.Billing(b.ctx, b.a.id, from, today)
	if err != nil {
		return err
	}
	for _, t := range feed.Trips {
		if t.Status == "completed" && t.ClaimID == nil && len(t.BillingGaps) == 0 {
			if err := b.s.SetClaim(b.ctx, b.a.id, t.TripID, "CLM-"+t.TripID[4:]); err != nil {
				return err
			}
			b.count("claims_opened")
		}
	}
	return b.standing()
}

// standing compares standing rides with an independent calendar: each leg exactly once, at the right wall-clock time.
func (b *bot) standing() error {
	reps, err := b.s.Repeats(b.ctx, b.a.id)
	if err != nil {
		return err
	}
	rows, err := b.s.DB.Query(b.ctx, `SELECT repeat_id, service_date::text, leg, will_call, to_char(min(t.pickup_at) AT TIME ZONE a.timezone,'HH24:MI'), count(*), bool_or(status<>'cancelled')
		FROM trips t JOIN agencies a USING (agency_id) WHERE agency_id=$1 AND repeat_id IS NOT NULL GROUP BY repeat_id, service_date, leg, will_call, a.timezone`, b.a.id)
	if err != nil {
		return err
	}
	type key struct{ repeat, date, leg string }
	type got struct {
		clock   string
		n       int
		waiting bool
		live    bool
	}
	have := map[key]got{}
	for rows.Next() {
		var k key
		var g got
		if err := rows.Scan(&k.repeat, &k.date, &k.leg, &g.waiting, &g.clock, &g.n, &g.live); err != nil {
			return err
		}
		have[k] = g
	}
	if err := rows.Err(); err != nil {
		return err
	}
	b.rep.Checks["standing rides match the calendar"]++
	first, _ := time.Parse(time.DateOnly, b.rep.From)
	last, _ := time.Parse(time.DateOnly, b.now.AddDate(0, 0, 14).Format(time.DateOnly))
	want := map[key]bool{}
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		for _, r := range reps {
			due := false
			for _, w := range r.Weekdays {
				due = due || w == int(d.Weekday())
			}
			if stop, ok := b.ended[r.RepeatID]; !due || (ok && date > stop) {
				if ok && due && date > stop && have[key{r.RepeatID, date, "out"}].live {
					b.broken("%s still has a live trip on %s after it ended", r.RepeatID, date)
				}
				want[key{r.RepeatID, date, "out"}], want[key{r.RepeatID, date, "return"}] = due, due
				continue
			}
			for leg, clock := range map[string]string{"out": r.PickupLocal, "return": *r.ReturnLocal} {
				k := key{r.RepeatID, date, leg}
				want[k] = true
				g := have[k]
				if b.skips[r.RepeatID+date] {
					if g.live && g.n > 0 && date > b.now.Format(time.DateOnly) {
						b.broken("%s has a live trip on a skipped day %s", r.RepeatID, date)
					}
					continue
				}
				if g.n != 1 {
					b.broken("%s %s %s: %d trips, want 1", r.RepeatID, date, leg, g.n)
				} else if (leg == "out" || g.waiting) && g.clock != clock {
					b.broken("%s %s %s at %s, want %s", r.RepeatID, date, leg, g.clock, clock)
				}
			}
		}
	}
	for k := range have {
		if !want[k] {
			b.broken("%s has an extra trip on %s", k.repeat, k.date)
		}
	}
	return nil
}

func (b *bot) finish() error {
	if err := b.rules(always); err != nil {
		return err
	}
	if err := b.rules(nightly); err != nil {
		return err
	}
	feed, err := b.s.Billing(b.ctx, b.a.id, b.rep.From, b.rep.To)
	if err != nil {
		return err
	}
	bad := map[string]bool{}
	var good, all, upGood, upAll, soon, fast, sameDay int
	var waits, calls []float64
	for day := range b.upset {
		bad[day] = true
	}
	total := 0
	for _, t := range feed.Trips {
		total++
		switch t.Status {
		case "completed":
			late := t.OnSceneAt.Sub(t.PickupAt).Minutes()
			if t.Priority == "emergency" {
				if t.RepeatID == nil && t.PickupAt.Sub(t.CreatedAt).Minutes() < 1 {
					waits = append(waits, late)
				}
				continue
			}
			if t.Leg == "return" { // timed from the moment the patient called ready
				if calls = append(calls, late); late <= 45 {
					soon++
				}
				continue
			}
			ok := late <= 15
			if t.Priority == "urgent" {
				if sameDay++; ok {
					fast++
				}
				continue
			}
			all++
			if ok {
				good++
			}
			if bad[t.ServiceDate] {
				upAll++
				if ok {
					upGood++
				}
			}
			if late > 60 {
				b.count("over_an_hour_late")
			}
		case "cancelled":
			b.count("cancelled")
		default:
			b.rep.Leftover = append(b.rep.Leftover, fmt.Sprintf("%s %s %s %s", t.TripID, t.ServiceDate, t.Priority, t.Status))
		}
	}
	b.rep.Counts["trips_total"] = total
	for k, v := range feed.Counts {
		b.rep.Counts["billing_"+k] = v
	}
	sum := 0
	for _, v := range feed.Counts {
		sum += v
	}
	b.rep.Checks["every trip is in the billing feed exactly once"]++
	var inTable int
	if err := b.s.DB.QueryRow(b.ctx, `SELECT count(*) FROM trips WHERE agency_id=$1 AND service_date BETWEEN $2::date AND $3::date`, b.a.id, b.rep.From, b.rep.To).Scan(&inTable); err != nil {
		return err
	}
	if inTable != total || sum != total {
		b.broken("billing feed has %d trips in %d buckets, table has %d", total, sum, inTable)
	}
	pct := func(a, n int) float64 {
		if n == 0 {
			return 0
		}
		return math.Round(1000*float64(a)/float64(n)) / 10
	}
	b.rep.OnTimePct, b.rep.OnTimeUpset, b.rep.OnTimeQuiet = pct(good, all), pct(upGood, upAll), pct(good-upGood, all-upAll)
	b.rep.SameDayPct = pct(fast, sameDay)
	b.rep.ReadyIn45 = pct(soon, len(calls))
	if sort.Float64s(calls); len(calls) > 0 {
		b.rep.ReadyMedian = math.Round(calls[len(calls)/2])
	}
	b.rep.Counts["days_with_trouble"] = len(b.upset)
	if sort.Float64s(waits); len(waits) > 0 {
		b.rep.EmergencyMin = math.Round(waits[len(waits)/2]*10) / 10
	}
	return nil
}
