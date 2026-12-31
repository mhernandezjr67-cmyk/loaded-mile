// Package core holds the dispatch rules: planning, booking, paperwork and the autopilot.
package core

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"time"
)

// Planning constants. Times on scene and at drop-off are averages the plan assumes.
const (
	roadFactor   = 1.3  // straight-line to road distance
	avgMPH       = 32.0 // town driving, no lights
	emergencyMPH = 42.0
	latePenalty  = 4.0  // one late minute costs as much as four driving minutes
	levelPenalty = 12.0 // minutes, per level above what the trip needs
	maxLateMin   = 45.0 // autopilot will not plan a trip later than this
	moveGainMin  = 20.0 // a planned trip only moves for at least this much gain
	promiseMin   = 12.0 // a new trip may not make another one later than this
	slackMin     = 8.0  // arriving with less than this to spare costs a little, so small delays do no harm
	heldPenalty  = 30.0 // minutes, for taking an ambulance away from an event it stands by at
	farMin       = 30.0 // an emergency crew further away than this means asking for outside help
)

var levelRank = map[string]int{"WC": 1, "BLS": 2, "ALS": 3, "CCT": 4}

type Point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Miles is the estimated road distance. It plans trips and quotes prices; it is never billed.
func Miles(a, b Point) float64 {
	const r = 3958.8
	rad := math.Pi / 180
	dLat, dLon := (b.Lat-a.Lat)*rad, (b.Lon-a.Lon)*rad
	h := math.Pow(math.Sin(dLat/2), 2) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Pow(math.Sin(dLon/2), 2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(h))) * roadFactor
}

func Travel(a, b Point, mph float64) time.Duration {
	return time.Duration(Miles(a, b)/mph*60*float64(time.Minute)) + 2*time.Minute
}

func SceneTime(level string) time.Duration {
	return map[string]time.Duration{"WC": 8, "BLS": 14, "ALS": 16, "CCT": 25}[level] * time.Minute
}

func OffloadTime(level string) time.Duration {
	return map[string]time.Duration{"WC": 6, "BLS": 14, "ALS": 16, "CCT": 20}[level] * time.Minute
}

type Crew struct {
	StaffID     string  `json:"staff_id"`
	Name        string  `json:"name"`
	Cert        string  `json:"cert"`
	CertExpires *string `json:"cert_expires"`
}

// Unit is one shift: a crew in a vehicle for a span of time.
type Unit struct {
	ShiftID     string     `json:"shift_id"`
	VehicleID   string     `json:"vehicle_id"`
	VehicleName string     `json:"vehicle_name"`
	Vehicle     string     `json:"vehicle_level"`
	Level       string     `json:"level"` // what vehicle and crew can do together; "" when nothing
	MaxWeight   int        `json:"max_weight_lb"`
	Crew        []Crew     `json:"crew"`
	Base        Point      `json:"-"`
	Pos         Point      `json:"-"` // last known stop
	Start       time.Time  `json:"start_at"`
	End         time.Time  `json:"end_at"`
	Date        string     `json:"service_date"`
	Status      string     `json:"status"`
	HeldFor     string     `json:"held_for"` // the event it stands by at
	VehicleOut  bool       `json:"vehicle_out"`
	BackAt      *time.Time `json:"vehicle_back_at"`
	Note        string     `json:"note"`
	Jobs        []*Job     `json:"-"`
}

// Job is a trip as the planner sees it.
type Job struct {
	TripID                                          string
	Priority                                        string
	Level                                           string
	Weight                                          int
	Pickup                                          time.Time
	WillCall                                        bool
	Appt                                            *time.Time
	From, To                                        Point
	Status                                          string
	ShiftID                                         string
	Pinned                                          bool // placed by a person; autopilot leaves it alone
	Relief                                          bool // patient waiting for a second crew
	EnrouteAt, OnSceneAt, TransportingAt, ArrivedAt *time.Time
}

func (j *Job) underway() bool {
	return j.Status == "enroute" || j.Status == "on_scene" || j.Status == "transporting" || j.Status == "arrived"
}
func (j *Job) hasPatient() bool { return j.underway() && j.Status != "enroute" }

// NeedsPerson is the rule that a dispatcher confirms emergencies and relief crews.
func (j *Job) NeedsPerson() bool { return j.Priority == "emergency" || j.Relief }
func (j *Job) movable() bool {
	return !j.NeedsPerson() && !j.Pinned && !j.underway()
}

// CrewLevel is the highest level these people can staff on the given date. Expired certificates do not count.
func CrewLevel(crew []Crew, date string) string {
	var any, emt, medic, ccp int
	for _, c := range crew {
		if c.Cert == "NONE" || (c.CertExpires != nil && *c.CertExpires < date) {
			continue
		}
		any++
		if c.Cert != "DRIVER" {
			emt++
		}
		if c.Cert == "PARAMEDIC" || c.Cert == "CCP" {
			medic++
		}
		if c.Cert == "CCP" {
			ccp++
		}
	}
	switch {
	case emt >= 2 && ccp >= 1:
		return "CCT"
	case emt >= 2 && medic >= 1:
		return "ALS"
	case emt >= 2:
		return "BLS"
	case any >= 1:
		return "WC"
	}
	return ""
}

func (u *Unit) setLevel() {
	u.Level = CrewLevel(u.Crew, u.Date)
	if levelRank[u.Vehicle] < levelRank[u.Level] {
		u.Level = u.Vehicle
	}
}

func (u *Unit) usable() bool {
	return u.Status == "ready" && (!u.VehicleOut || (u.BackAt != nil && u.BackAt.Before(u.End)))
}

func (u *Unit) from() time.Time {
	if u.VehicleOut && u.BackAt != nil && u.BackAt.After(u.Start) {
		return *u.BackAt
	}
	return u.Start
}

// cannot explains why this unit can never take the trip, or returns "".
func (u *Unit) cannot(j *Job) string {
	switch {
	case u.Status != "ready":
		return "shift dropped out"
	case !u.usable():
		return "vehicle out of service"
	case levelRank[u.Level] < levelRank[j.Level]:
		if u.Level == "" {
			return "no certified crew"
		}
		return fmt.Sprintf("can do %s, trip needs %s", u.Level, j.Level)
	case u.HeldFor != "" && !j.NeedsPerson():
		return "stands by at " + u.HeldFor
	case j.Weight > u.MaxWeight:
		return fmt.Sprintf("patient is %d lb, limit is %d lb", j.Weight, u.MaxWeight)
	}
	return ""
}

type Stop struct {
	TripID               string
	Arrive, Drop, Finish time.Time
	Late, ApptLate       float64 // minutes
	overEnd              bool
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
func after(t *time.Time, d time.Duration, floor time.Time) time.Time {
	if t == nil {
		return floor.Add(d)
	}
	return maxTime(t.Add(d), floor)
}

func order(jobs []*Job) []*Job {
	out := slices.Clone(jobs)
	rank := func(j *Job) int {
		switch {
		case j.underway():
			return 0
		case j.NeedsPerson():
			return 1
		}
		return 2
	}
	sort.SliceStable(out, func(a, b int) bool {
		if x, y := rank(out[a]), rank(out[b]); x != y {
			return x < y
		}
		if !out[a].Pickup.Equal(out[b].Pickup) {
			return out[a].Pickup.Before(out[b].Pickup)
		}
		return out[a].TripID < out[b].TripID
	})
	return out
}

// timeline walks a unit through its jobs and says when each will happen and what the day costs in minutes.
func (u *Unit) timeline(now time.Time, jobs []*Job) ([]Stop, float64) {
	pos, t, cost := u.Pos, maxTime(now, u.from()), 0.0
	stops := make([]Stop, 0, len(jobs))
	for _, j := range order(jobs) {
		mph := avgMPH
		if j.Priority == "emergency" {
			mph = emergencyMPH
		}
		dead, ride := Travel(pos, j.From, mph), Travel(j.From, j.To, avgMPH)
		due := j.Pickup
		if j.WillCall { // patient not ready yet, so never sooner than a short while from now
			due = maxTime(due, now.Add(15*time.Minute))
		}
		if j.NeedsPerson() {
			due = now
		}
		s := Stop{TripID: j.TripID}
		switch j.Status {
		case "enroute":
			s.Arrive = after(j.EnrouteAt, dead, now)
			s.Drop = s.Arrive.Add(SceneTime(j.Level) + ride)
			s.Finish = s.Drop.Add(OffloadTime(j.Level))
		case "on_scene":
			s.Arrive = *j.OnSceneAt
			s.Drop = after(j.OnSceneAt, SceneTime(j.Level), now).Add(ride)
			s.Finish = s.Drop.Add(OffloadTime(j.Level))
		case "transporting":
			s.Arrive = *j.OnSceneAt
			s.Drop = after(j.TransportingAt, ride, now)
			s.Finish = s.Drop.Add(OffloadTime(j.Level))
		case "arrived":
			s.Arrive, s.Drop = *j.OnSceneAt, *j.ArrivedAt
			s.Finish = after(j.ArrivedAt, OffloadTime(j.Level), now)
		default:
			s.Arrive = t.Add(dead)
			if !j.NeedsPerson() {
				cost += min(slackMin, math.Max(0, slackMin-due.Sub(s.Arrive).Minutes()))
				s.Arrive = maxTime(s.Arrive, due)
			}
			s.Drop = s.Arrive.Add(SceneTime(j.Level) + ride)
			s.Finish = s.Drop.Add(OffloadTime(j.Level))
			cost += dead.Minutes()
		}
		if !j.NeedsPerson() {
			s.Late = math.Max(0, s.Arrive.Sub(due).Minutes())
			if j.Appt != nil {
				s.ApptLate = math.Max(0, s.Drop.Sub(*j.Appt).Minutes())
			}
		}
		s.overEnd = s.Finish.After(u.End)
		cost += latePenalty * math.Max(s.Late, s.ApptLate)
		cost += levelPenalty * float64(max(0, levelRank[u.Level]-levelRank[j.Level]))
		if s.overEnd {
			cost += 2 * s.Finish.Sub(maxTime(u.End, t)).Minutes()
		}
		stops = append(stops, s)
		pos, t = j.To, maxTime(s.Finish, t)
	}
	return stops, cost
}

func stopFor(stops []Stop, id string) *Stop {
	for i := range stops {
		if stops[i].TripID == id {
			return &stops[i]
		}
	}
	return nil
}

func lateLimit(j *Job, now time.Time) float64 {
	return maxLateMin + math.Max(0, now.Sub(j.Pickup).Minutes())
}

// place returns the extra cost of giving j to u, and whether that is acceptable.
func (u *Unit) place(now time.Time, j *Job) (float64, bool) {
	if u.cannot(j) != "" || !j.Pickup.Before(u.End) {
		return 0, false
	}
	before, c0 := u.timeline(now, u.Jobs)
	stops, c1 := u.timeline(now, append(slices.Clone(u.Jobs), j))
	s := stopFor(stops, j.TripID)
	if s.overEnd || math.Max(s.Late, s.ApptLate) > lateLimit(j, now) {
		return 0, false
	}
	for _, b := range before { // a new trip may not break a promise already made to somebody else
		a := stopFor(stops, b.TripID)
		was, is := math.Max(b.Late, b.ApptLate), math.Max(a.Late, a.ApptLate)
		if (a.overEnd && !b.overEnd) || (is > promiseMin && is > was+1) {
			return 0, false
		}
	}
	return c1 - c0, true
}

func (u *Unit) remove(id string) {
	u.Jobs = slices.DeleteFunc(slices.Clone(u.Jobs), func(j *Job) bool { return j.TripID == id })
}
func (u *Unit) add(j *Job) { u.Jobs = append(slices.Clone(u.Jobs), j) }

func best(units []*Unit, j *Job, now time.Time, skip *Unit) (*Unit, float64) {
	var pick *Unit
	low := math.Inf(1)
	for _, u := range units {
		if u == skip {
			continue
		}
		if c, ok := u.place(now, j); ok && c < low-1e-9 {
			pick, low = u, c
		}
	}
	return pick, low
}

// Plan decides who takes every trip that autopilot may place. units carry their current jobs; open has none.
// It returns only the changes: trip_id to shift_id, "" when a trip has to come off its unit.
// Emergencies and relief crews are never placed here.
// It repeats until nothing more is worth changing, so a second run straight after finds nothing to do.
func Plan(units []*Unit, open []*Job, now time.Time) map[string]string {
	changes := map[string]string{}
	original := map[string]string{}
	all := slices.Clone(open)
	for _, u := range units {
		for _, j := range u.Jobs {
			original[j.TripID] = u.ShiftID
			all = append(all, j)
		}
	}
	for range 8 {
		step := planOnce(units, open, now)
		if len(step) == 0 {
			break
		}
		for id, to := range step {
			if changes[id] = to; to == original[id] {
				delete(changes, id)
			}
		}
		placed := map[string]bool{}
		for _, u := range units {
			for _, j := range u.Jobs {
				placed[j.TripID] = true
			}
		}
		open = slices.DeleteFunc(slices.Clone(all), func(j *Job) bool { return placed[j.TripID] })
	}
	return changes
}

func planOnce(units []*Unit, open []*Job, now time.Time) map[string]string {
	was := map[string]string{}
	jobs := map[string]*Job{}
	where := map[string]*Unit{}
	var waiting []*Job
	for _, u := range units {
		for _, j := range u.Jobs {
			was[j.TripID], jobs[j.TripID], where[j.TripID] = u.ShiftID, j, u
		}
	}
	for _, j := range open {
		jobs[j.TripID] = j
		if j.movable() {
			waiting = append(waiting, j)
		}
	}
	// Take trips off units that can no longer do them, or would be badly late.
	for _, u := range units {
		for _, j := range u.Jobs {
			if j.movable() && u.cannot(j) != "" {
				u.remove(j.TripID)
				delete(where, j.TripID)
				waiting = append(waiting, j)
			}
		}
		stops, _ := u.timeline(now, u.Jobs)
		for _, s := range stops {
			j := jobs[s.TripID]
			if j.movable() && (s.overEnd || math.Max(s.Late, s.ApptLate) > 5) {
				keep, _ := u.timeline(now, u.Jobs)
				if k := stopFor(keep, j.TripID); k == nil || (!k.overEnd && math.Max(k.Late, k.ApptLate) <= 5) {
					continue // an earlier removal already fixed this one
				}
				_, c0 := u.timeline(now, u.Jobs)
				u.remove(j.TripID)
				_, c1 := u.timeline(now, u.Jobs)
				if alt, c := best(units, j, now, u); alt != nil && c < c0-c1-5 {
					alt.add(j)
					where[j.TripID] = alt
				} else if s.overEnd {
					delete(where, j.TripID)
					waiting = append(waiting, j)
				} else {
					u.add(j)
				}
			}
		}
	}
	sort.SliceStable(waiting, func(a, b int) bool {
		if waiting[a].Priority != waiting[b].Priority {
			return waiting[a].Priority == "urgent"
		}
		// The hardest trips to staff choose first, then the earliest.
		if x, y := levelRank[waiting[a].Level], levelRank[waiting[b].Level]; x != y {
			return x > y
		}
		if !waiting[a].Pickup.Equal(waiting[b].Pickup) {
			return waiting[a].Pickup.Before(waiting[b].Pickup)
		}
		return waiting[a].TripID < waiting[b].TripID
	})
	for _, j := range waiting {
		if u, _ := best(units, j, now, nil); u != nil {
			u.add(j)
			where[j.TripID] = u
			continue
		}
		makeRoom(units, j, now, where)
	}
	// One pass to tidy up: move a trip only for a clear gain, so crews do not see the plan jump around.
	ids := make([]string, 0, len(where))
	for id := range where {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		j, u := jobs[id], where[id]
		if !j.movable() {
			continue
		}
		_, c0 := u.timeline(now, u.Jobs)
		u.remove(id)
		_, c1 := u.timeline(now, u.Jobs)
		need := moveGainMin
		if was[id] == "" { // new in this plan, free to settle anywhere
			need = 1
		}
		if alt, c := best(units, j, now, u); alt != nil && c < c0-c1-need {
			alt.add(j)
			where[id] = alt
		} else {
			u.add(j)
		}
	}
	changes := map[string]string{}
	for id := range jobs {
		to := ""
		if u := where[id]; u != nil {
			to = u.ShiftID
		}
		if to != was[id] {
			changes[id] = to
		}
	}
	return changes
}

// makeRoom tries to fit j by handing one of a unit's trips to another unit.
func makeRoom(units []*Unit, j *Job, now time.Time, where map[string]*Unit) {
	for _, u := range units {
		if u.cannot(j) != "" {
			continue
		}
		for _, k := range u.Jobs {
			if !k.movable() {
				continue
			}
			saved := u.Jobs
			u.remove(k.TripID)
			if _, ok := u.place(now, j); ok {
				u.add(j)
				if alt, _ := best(units, k, now, u); alt != nil {
					alt.add(k)
					where[j.TripID], where[k.TripID] = u, alt
					return
				}
			}
			u.Jobs = saved
		}
	}
}

// Suggestion is one unit rated for one trip, in words a dispatcher can check.
type Suggestion struct {
	ShiftID     string     `json:"shift_id"`
	VehicleName string     `json:"vehicle_name"`
	Crew        []Crew     `json:"crew"`
	Level       string     `json:"level"`
	OK          bool       `json:"ok"`
	ArriveAt    *time.Time `json:"arrive_at"`
	LateMinutes int        `json:"late_minutes"`
	Displaces   []string   `json:"displaces_trip_ids"`
	Reasons     []string   `json:"reasons"`
	cost        float64
	away        float64 // minutes, for an emergency
}

// Suggest rates every unit for a trip, best first. For an emergency, a unit without a patient aboard may be pulled off its work.
func Suggest(units []*Unit, j *Job, now time.Time) []Suggestion {
	out := []Suggestion{}
	for _, u := range units {
		s := Suggestion{ShiftID: u.ShiftID, VehicleName: u.VehicleName, Crew: u.Crew, Level: u.Level, Displaces: []string{}}
		jobs := slices.DeleteFunc(slices.Clone(u.Jobs), func(k *Job) bool { return k.TripID == j.TripID })
		if why := u.cannot(j); why != "" {
			s.Reasons = []string{why}
			s.cost, s.away = math.Inf(1), math.Inf(1)
			if j.NeedsPerson() && u.usable() && u.Level != "" && u.Level != "WC" && !slices.ContainsFunc(jobs, (*Job).underway) && !u.from().After(now) {
				s.away = Travel(u.Pos, j.From, emergencyMPH).Minutes()
			}
			out = append(out, s)
			continue
		}
		if j.NeedsPerson() {
			busy := []*Job{}
			for _, k := range jobs {
				if k.hasPatient() || (k.NeedsPerson()) {
					busy = append(busy, k)
				} else if k.Status == "enroute" {
					s.Displaces = append(s.Displaces, k.TripID)
				}
			}
			jobs = busy
		}
		before, c0 := u.timeline(now, jobs)
		stops, c1 := u.timeline(now, append(slices.Clone(jobs), j))
		st := stopFor(stops, j.TripID)
		arrive := st.Arrive
		s.ArriveAt, s.LateMinutes = &arrive, int(math.Ceil(math.Max(st.Late, st.ApptLate)-0.01))
		s.OK = true
		if j.NeedsPerson() {
			mins := int(math.Ceil(st.Arrive.Sub(now).Minutes()))
			s.Reasons = append(s.Reasons, "about "+minutes(mins)+" away")
			s.away = float64(mins)
			s.cost = float64(mins) + 4*float64(levelRank[u.Level]-levelRank[j.Level]) + 3*float64(len(s.Displaces))
			if u.HeldFor != "" { // last choice: the event would be left without an ambulance
				s.cost += heldPenalty
				s.Reasons = append(s.Reasons, "stands by at "+u.HeldFor+", which would be left without it")
			}
			if len(s.Displaces) > 0 {
				s.Reasons = append(s.Reasons, "would be pulled off a trip it is driving to")
			}
			if len(jobs) > 0 {
				s.Reasons = append(s.Reasons, "finishes its current patient first")
			}
			if u.from().After(now) {
				s.OK, s.Reasons = false, append(s.Reasons, "not on shift yet")
			} else if !now.Before(u.End) {
				s.OK, s.Reasons = false, append(s.Reasons, "shift is over")
			} else if !st.Arrive.Before(u.End) || (len(jobs) > 0 && !st.Arrive.Add(-Travel(jobs[len(jobs)-1].To, j.From, emergencyMPH)).Before(u.End)) {
				s.OK, s.Reasons = false, append(s.Reasons, "shift ends before it could get there")
			}
		} else {
			s.cost = c1 - c0
			if s.LateMinutes == 0 {
				s.Reasons = append(s.Reasons, "on time")
			} else {
				s.Reasons = append(s.Reasons, minutes(s.LateMinutes)+" late")
			}
			for _, b := range before {
				if a := stopFor(stops, b.TripID); a.Late > b.Late+5 {
					s.Reasons = append(s.Reasons, fmt.Sprintf("makes %s %d minutes late", b.TripID, int(a.Late)))
				}
			}
			if st.overEnd {
				s.OK, s.Reasons = false, append(s.Reasons, "would run past the end of the shift")
			} else if _, ok := (&Unit{ShiftID: u.ShiftID, Vehicle: u.Vehicle, Level: u.Level, MaxWeight: u.MaxWeight, Pos: u.Pos, Start: u.Start, End: u.End, Status: u.Status, VehicleOut: u.VehicleOut, BackAt: u.BackAt, Jobs: jobs}).place(now, j); !ok {
				s.OK, s.Reasons = false, append(s.Reasons, "too late or upsets other trips")
			}
		}
		if levelRank[u.Level] > levelRank[j.Level] {
			s.Reasons = append(s.Reasons, "uses a higher-level crew than needed")
		}
		if st.overEnd && j.NeedsPerson() {
			s.Reasons = append(s.Reasons, "runs past the end of the shift")
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].OK != out[b].OK {
			return out[a].OK
		}
		if out[a].cost != out[b].cost {
			return out[a].cost < out[b].cost
		}
		return out[a].ShiftID < out[b].ShiftID
	})
	return out
}

// advice sums up the choices for an emergency in one or two sentences, including when no choice is good enough.
func advice(list []Suggestion) string {
	msg := "No unit on duty can take it."
	if len(list) > 0 && list[0].OK {
		msg = fmt.Sprintf("Closest: %s, %s.", list[0].VehicleName, list[0].Reasons[0])
		if list[0].away <= farMin {
			return msg
		}
	}
	var near *Suggestion
	for i := range list {
		if s := &list[i]; !s.OK && s.away <= farMin && (near == nil || s.away < near.away) {
			near = s
		}
	}
	if near != nil {
		msg += fmt.Sprintf(" %s (%s crew) is free %s away for first help.", near.VehicleName, near.Level, minutes(int(math.Ceil(near.away))))
	}
	return msg + " Call for outside help now."
}

func minutes(n int) string {
	if n == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", n)
}
