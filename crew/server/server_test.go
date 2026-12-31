package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// fake is a small stand-in for dispatch: two agencies, one shift with a crew
// of two, one with a single person, and it checks steps the way dispatch does.
type fake struct {
	mu      sync.Mutex
	away    bool // no answer at all
	mute    bool // does the work, but the answer is lost
	key     string
	status  map[string]string
	shift   map[string]string
	kind    map[string]string
	log     []string
	changes []string
	now     time.Time
	crewB   []Member
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.away {
		w.WriteHeader(502)
		return
	}
	if _, k, _ := r.BasicAuth(); f.key != k {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":{"code":"no_pass","message":"Sign in."}}`))
		return
	}
	no := func(status int, code string) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": "No: " + code + "."}})
	}
	give := func(v any) { json.NewEncoder(w).Encode(v) }
	name := "Residence 7"
	trip := func(id string) Trip {
		p := "Finley Samplin"
		t := Trip{TripID: id, Priority: f.kind[id], Level: "BLS", PatientName: &p, OriginID: "P1", OriginName: name, DestID: "P2", DestName: "Kidney Center", PickupAt: f.now.Add(time.Hour), Status: f.status[id]}
		if s := f.shift[id]; s != "" {
			t.ShiftID = &s
		}
		return t
	}
	a := []Agency{{"AGY-A", "Sample A", "America/Chicago"}, {"AGY-B", "Sample B", "America/Denver"}}
	path := strings.TrimPrefix(r.URL.Path, "/api/agencies")
	switch {
	case path == "":
		give(map[string]any{"agencies": a})
	case strings.HasSuffix(path, "/setup"):
		tag := path[5:6]
		give(json.RawMessage(fmt.Sprintf(`{"staff":[{"id":"D-%[1]s","name":"Dana Sample","kind":"dispatcher"},{"id":"C1-%[1]s","name":"Casey Sample","kind":"EMT"},{"id":"C2-%[1]s","name":"Devon Sample","kind":"EMT"},{"id":"C3-%[1]s","name":"Emery Sample","kind":"EMT"}],"places":[{"id":"P1","name":"Residence 7","lat":31.4,"lon":-98.2},{"id":"P2","name":"Kidney Center","lat":31.5,"lon":-98.3}]}`, tag)))
	case strings.HasSuffix(path, "/board"):
		b := Board{Date: r.URL.Query().Get("date")}
		loc, _ := time.LoadLocation("America/Chicago")
		if strings.HasPrefix(path, "/AGY-A") && b.Date == f.now.In(loc).Format(time.DateOnly) {
			ids := []string{}
			for _, id := range []string{"T1", "T2", "T3"} {
				if f.status[id] != "" {
					b.Trips = append(b.Trips, trip(id))
					if f.shift[id] == "S1" {
						ids = append(ids, id)
					}
				}
			}
			b.Units = []Unit{{ShiftID: "S1", VehicleID: "V1", VehicleName: "Basic-1", Level: "BLS", Crew: []Member{{"C1-A", "Casey Sample", "EMT"}, {"C2-A", "Devon Sample", "EMT"}}, StartAt: f.now.Add(-time.Hour), EndAt: f.now.Add(9 * time.Hour), ServiceDate: b.Date, Status: "ready", TripIDs: ids},
				{ShiftID: "S2", VehicleID: "V2", VehicleName: "Basic-2", Level: "WC", Crew: f.crewB, StartAt: f.now.Add(time.Hour), EndAt: f.now.Add(9 * time.Hour), ServiceDate: b.Date, Status: "ready", TripIDs: []string{}}}
		}
		give(b)
	case r.Method == "GET" && strings.Contains(path, "/trips/"):
		id := path[strings.LastIndex(path, "/")+1:]
		if f.status[id] == "" {
			no(404, "not_found")
			return
		}
		give(map[string]any{"trip": trip(id)})
	case strings.HasSuffix(path, "/status") && strings.Contains(path, "/trips/"):
		var in struct {
			Status   string
			Odometer *int64 `json:"odometer_tenths"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		id := strings.Split(path, "/")[3]
		at := func(s string) int {
			for i, x := range order {
				if x == s {
					return i
				}
			}
			return -1
		}
		if at(in.Status) != at(f.status[id])+1 {
			no(409, "wrong_step")
			return
		}
		for o, s := range f.status {
			if in.Status == "enroute" && o != id && f.shift[o] == f.shift[id] && at(s) > 1 && at(s) < 6 {
				no(409, "unit_busy")
				return
			}
		}
		f.status[id] = in.Status
		odo := ""
		if in.Odometer != nil {
			odo = fmt.Sprintf(" %d", *in.Odometer)
		}
		f.log = append(f.log, id+" "+in.Status+odo+" "+r.Header.Get("X-User-Id"))
		if f.mute {
			w.WriteHeader(504)
			return
		}
		give(map[string]bool{"ok": true})
	default:
		b := new(bytes.Buffer)
		b.ReadFrom(r.Body)
		f.changes = append(f.changes, path+" "+r.Header.Get("X-User-Id")+" "+b.String())
		give(map[string]bool{"ok": true})
	}
}

type rig struct {
	t  *testing.T
	f  *fake
	s  *Server
	h  http.Handler
	n  int64
	db *pgxpool.Pool
	d  *Dispatch
}

func start(t *testing.T) *rig {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	pinRounds = 10
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(ctx, `DROP SCHEMA IF EXISTS crew CASCADE`); err != nil {
		t.Fatal(err)
	}
	f := &fake{now: time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC), status: map[string]string{"T1": "assigned", "T2": "assigned"}, shift: map[string]string{"T1": "S1", "T2": "S1"}, kind: map[string]string{"T1": "scheduled", "T2": "scheduled"}, crewB: []Member{{"C3-A", "Emery Sample", "EMT"}}}
	web := httptest.NewServer(f)
	t.Cleanup(web.Close)
	r := &rig{t: t, f: f, db: db, d: &Dispatch{URL: web.URL}}
	r.restart()
	r.tick()
	return r
}

func (r *rig) restart() {
	s, err := New(context.Background(), r.db, r.d)
	if err != nil {
		r.t.Fatal(err)
	}
	s.Now = func() time.Time { r.f.mu.Lock(); defer r.f.mu.Unlock(); return r.f.now }
	s.Sample = true
	if err := s.Files(fstest.MapFS{"index.html": {Data: []byte("<p>")}, "sw.js": {Data: []byte("__VERSION__ __FILES__")}, "desk.js": {Data: []byte("1")}}); err != nil {
		r.t.Fatal(err)
	}
	r.s, r.h = s, s.Handler()
}

func (r *rig) tick() error { return r.s.Tick(context.Background()) }
func (r *rig) pass(d time.Duration) {
	r.f.mu.Lock()
	r.f.now = r.f.now.Add(d)
	r.f.mu.Unlock()
	r.tick()
}

func (r *rig) call(method, path, token string, in any) (int, map[string]any) {
	r.t.Helper()
	b, _ := json.Marshal(in)
	if raw, ok := in.([]byte); ok {
		b = raw
	}
	q := httptest.NewRequest(method, path, bytes.NewReader(b))
	q.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (r *rig) signIn(id string) string {
	r.t.Helper()
	code, v := r.call("POST", "/api/v1/sign-in", "", map[string]string{"staff_id": id, "pin": SamplePIN})
	if code != 200 {
		r.t.Fatalf("%s cannot sign in: %v", id, v)
	}
	return v["token"].(string)
}

func (r *rig) act(kind string, body any) Action {
	r.n++
	b, _ := json.Marshal(body)
	return Action{ActionID: newID(), N: r.n, Kind: kind, At: r.s.Now(), Body: b}
}

func (r *rig) press(trip, step string, odo ...int64) Action {
	b := map[string]any{"trip_id": trip, "shift_id": "S1", "step": step, "odometer_tenths": nil, "odometer_note": ""}
	if len(odo) > 0 {
		b["odometer_tenths"] = odo[0]
	}
	return r.act("step", b)
}

// sync sends actions as a phone does and returns each one's state.
func (r *rig) sync(token string, list ...Action) (string, map[string]any) {
	r.t.Helper()
	code, v := r.call("POST", "/api/v1/sync", token, map[string]any{"phone_id": "ph", "actions": list, "shift_id": "", "positions": []any{}})
	if code != 200 {
		r.t.Fatalf("sync: %d %v", code, v)
	}
	var out []string
	for _, x := range v["results"].([]any) {
		out = append(out, x.(map[string]any)["state"].(string))
	}
	return strings.Join(out, ","), v["day"].(map[string]any)
}

func (r *rig) count(sql string, args ...any) (n int) {
	r.t.Helper()
	if err := r.db.QueryRow(context.Background(), `SELECT count(*) FROM `+sql, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

func (r *rig) want(what string, got, want any) {
	r.t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		r.t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestStepsReachDispatchOnceAndInOrder(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	trip := []Action{r.press("T1", "enroute"), r.press("T1", "on_scene"), r.press("T1", "transporting", 1000), r.press("T1", "arrived", 1100), r.press("T1", "completed"), r.press("T2", "enroute")}
	got, _ := r.sync(a, trip...)
	r.want("all taken", got, "taken,taken,taken,taken,taken,taken")
	got, _ = r.sync(a, trip...) // the answer was lost, so the phone sends all of it again
	r.want("all known", got, "already,already,already,already,already,already")
	r.tick()
	r.tick()
	r.want("dispatch's log", strings.Join(r.f.log, "; "), "T1 enroute C1-A; T1 on_scene C1-A; T1 transporting 1000 C1-A; T1 arrived 1100 C1-A; T1 completed C1-A; T2 enroute C1-A")
}

func TestAnAnswerFromDispatchGetsLost(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	r.sync(a, r.press("T1", "enroute"), r.press("T1", "on_scene"))
	r.f.mute = true
	if r.tick() == nil {
		t.Error("a lost answer should be reported")
	}
	r.f.mute = false
	r.tick()
	r.want("once each", strings.Join(r.f.log, "; "), "T1 enroute C1-A; T1 on_scene C1-A")
	r.want("nothing open", r.count(`crew.steps WHERE state<>'sent'`), 0)
}

func TestDispatchIsAwayAndThisServerRestarts(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	r.f.away = true
	r.tick()
	r.restart()
	r.tick()
	got, day := r.sync(a, r.press("T1", "enroute"))
	r.want("still taken", got, "taken")
	r.want("the phone still has its trips", len(day["trips"].([]any)), 2)
	r.want("and is told dispatch is away", day["dispatch_ok"], false)
	r.f.away = false
	r.tick()
	r.want("sent later", len(r.f.log), 1)
}

func TestAWrongKeyForDispatchLosesNothing(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	r.f.key = "changed"
	r.sync(a, r.press("T1", "enroute"))
	r.tick()
	r.want("the step waits", r.count(`crew.steps WHERE state='taken'`), 1)
	r.d.Key = "changed"
	r.tick()
	r.want("and goes once the key is right", r.count(`crew.steps WHERE state='sent'`), 1)
}

func TestAStepOutOfPlaceWaitsAndADispatcherIsTold(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	r.sync(a, r.press("T1", "transporting", 500))
	r.tick()
	r.want("held", r.count(`crew.steps WHERE state='held'`), 1)
	r.pass(11 * time.Minute)
	r.want("a dispatcher is told", r.count(`crew.items WHERE kind='step' AND closed_at IS NULL`), 1)
	r.sync(a, r.press("T1", "enroute"), r.press("T1", "on_scene"))
	r.tick()
	r.tick()
	r.want("then it all goes", strings.Join(r.f.log, "; "), "T1 enroute C1-A; T1 on_scene C1-A; T1 transporting 500 C1-A")
	r.want("and nobody needs to look", r.count(`crew.items WHERE kind='step' AND closed_at IS NULL`), 0)
}

func TestATripTakenAway(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	r.f.shift["T1"] = "S2"
	r.sync(a, r.press("T1", "enroute"))
	r.tick()
	r.want("refused with a reason", r.count(`crew.steps WHERE state='refused' AND detail LIKE '%taken off this unit%'`), 1)
	r.want("a dispatcher is told", r.count(`crew.items WHERE kind='step' AND closed_at IS NULL`), 1)
	_, day := r.sync(a)
	r.want("the crew is told", len(day["notices"].([]any)), 1)
}

func TestTwoPhonesOnOneTrip(t *testing.T) {
	r := start(t)
	a, b := r.signIn("C1-A"), r.signIn("C2-A")
	r.sync(a, r.press("T1", "enroute"), r.press("T1", "on_scene"), r.press("T1", "transporting"))
	got, _ := r.sync(b, r.press("T1", "enroute"), r.press("T1", "transporting", 700))
	r.want("both kept", got, "taken,taken")
	r.want("one row each", r.count(`crew.steps`), 3)
	r.tick()
	r.want("the second phone's reading is used", strings.Contains(strings.Join(r.f.log, ";"), "transporting 700"), true)
	r.want("no quarrel", r.count(`crew.items`), 0)
	r.pass(9 * time.Minute)
	late := r.press("T1", "enroute")
	r.sync(b, late, r.press("T1", "transporting", 900))
	r.want("different times are shown", r.count(`crew.items WHERE kind='two_times'`), 2)
	r.want("different readings are shown", r.count(`crew.items WHERE kind='odometer'`), 1)
}

func TestOdometer(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	r.sync(a, r.press("T1", "enroute"), r.press("T1", "on_scene"), r.press("T1", "transporting", 451204), r.press("T1", "arrived", 45120))
	r.tick()
	r.want("the step still counts, the reading does not", r.f.log[3], "T1 arrived C1-A")
	r.want("a person looks", r.count(`crew.items WHERE kind='odometer' AND message LIKE '%4512.0%cannot be right%'`), 1)
	for _, x := range []struct {
		now      int64
		last     int64
		arriving bool
		bad      bool
	}{{100, 100, false, false}, {99, 100, false, true}, {5100, 100, false, false}, {5101, 100, false, true}, {3100, 100, true, false}, {3101, 100, true, true}, {-1, 0, false, true}, {10000000, 9999999, false, true}} {
		if got := OdometerProblem(x.now, &x.last, &x.last, x.arriving) != ""; got != x.bad {
			t.Errorf("%+v: %v", x, got)
		}
	}
}

func TestWrongClock(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	x := r.press("T1", "enroute")
	x.At = x.At.Add(48 * time.Hour)
	r.sync(a, x)
	r.want("the future becomes now", r.count(`crew.steps WHERE at=$1`, r.s.Now()), 1)
}

func TestEntriesAreKeptForGood(t *testing.T) {
	r := start(t)
	a, b := r.signIn("C1-A"), r.signIn("C2-A")
	x := r.press("T1", "enroute")
	r.sync(a, x)
	y := x
	y.Body = json.RawMessage(`{"trip_id":"T2","shift_id":"S1","step":"enroute","odometer_tenths":null,"odometer_note":""}`)
	got, _ := r.sync(a, y)
	r.want("the same number for something else", got, "refused")
	got, _ = r.sync(b, x)
	r.want("someone else's number", got, "refused")
	odd := r.act("teleport", map[string]string{"to": "moon"})
	got, _ = r.sync(a, odd, r.act("step", map[string]string{"nonsense": "1"}))
	r.want("unknown entries", got, "refused,refused")
	r.want("are kept and shown", r.count(`crew.items WHERE kind='not_accepted'`), 2)
	r.want("all three kept", r.count(`crew.actions`), 3)
	for _, q := range []string{`UPDATE crew.actions SET kind='x'`, `DELETE FROM crew.actions`, `TRUNCATE crew.actions`} {
		if _, err := r.db.Exec(context.Background(), q); err == nil {
			t.Errorf("%s worked", q)
		}
	}
}

func TestEmergency(t *testing.T) {
	r := start(t)
	a, b, d := r.signIn("C1-A"), r.signIn("C2-A"), r.signIn("D-A")
	e := r.act("emergency", map[string]any{"shift_id": "S1", "trip_id": "", "lat": 31.4, "lon": -98.2})
	_, day := r.sync(a, e)
	r.want("the phone knows it arrived", day["emergency"].(map[string]any)["emergency_id"], e.ActionID)
	_, day = r.sync(b)
	r.want("the partner is told", day["partner_emergency"].(map[string]any)["name"], "Casey Sample")
	r.tick()
	r.want("dispatchers told", r.count(`crew.outbox WHERE text LIKE 'CREW EMERGENCY%'`), 1)
	r.pass(61 * time.Second)
	r.want("told again after a minute", r.count(`crew.outbox WHERE text LIKE 'CREW EMERGENCY%'`), 2)
	_, day = r.sync(a)
	r.want("and the crew knows nobody answered", day["emergency"].(map[string]any)["unanswered"], true)
	other := r.signIn("D-B")
	code, _ := r.call("POST", "/api/v1/desk/emergencies/"+e.ActionID+"/answer", other, nil)
	r.want("another agency cannot answer", code, 409)
	code, _ = r.call("POST", "/api/v1/desk/emergencies/"+e.ActionID+"/answer", d, nil)
	r.want("answered", code, 200)
	r.pass(5 * time.Minute)
	r.want("told no more", r.count(`crew.outbox WHERE text LIKE 'CREW EMERGENCY%'`), 2)
	_, day = r.sync(a)
	r.want("who answered", day["emergency"].(map[string]any)["acked_by"], "Dana Sample")
	_, day = r.sync(a, r.act("emergency_over", map[string]string{"emergency_id": e.ActionID}))
	r.want("over", day["emergency"], nil)
}

func TestAnEmergencyEndedByMistakeStillRings(t *testing.T) {
	r := start(t)
	a, d := r.signIn("C1-A"), r.signIn("D-A")
	e := r.act("emergency", map[string]any{"shift_id": "S1", "trip_id": "", "lat": nil, "lon": nil})
	r.sync(a, e, r.act("emergency_over", map[string]string{"emergency_id": e.ActionID}))
	_, v := r.call("GET", "/api/v1/desk", d, nil)
	r.want("the desk still sees it until someone answers", len(v["emergencies"].([]any)), 1)
}

func TestEmergencyTripMustBeAnswered(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	r.f.status["T3"], r.f.shift["T3"], r.f.kind["T3"] = "assigned", "S1", "emergency"
	r.tick()
	_, day := r.sync(a)
	r.want("the phone rings", strings.Contains(fmt.Sprint(day["trips"]), "must_answer:true"), true)
	r.want("both crew members texted, without details", r.count(`crew.outbox WHERE text='NEW EMERGENCY TRIP. Open the crew app now.'`), 2)
	r.pass(61 * time.Second)
	r.want("dispatch is told nobody answered", r.count(`crew.items WHERE kind='unanswered' AND closed_at IS NULL`), 1)
	_, day = r.sync(a, r.act("got_it", map[string]string{"trip_id": "T3", "shift_id": "S1"}))
	r.want("the phone is quiet", strings.Contains(fmt.Sprint(day["trips"]), "must_answer:true"), false)
	r.tick()
	r.want("and the desk too", r.count(`crew.items WHERE kind='unanswered' AND closed_at IS NULL`), 0)
}

func TestPositionsOnlyWhileClockedIn(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	send := func(at time.Time) {
		r.call("POST", "/api/v1/sync", a, map[string]any{"phone_id": "ph", "actions": []any{}, "shift_id": "S1", "positions": []Position{{At: at, Lat: 31.4, Lon: -98.2}}})
	}
	send(r.s.Now())
	r.want("before the shift", r.count(`crew.positions`), 0)
	r.sync(a, r.act("clock_in", map[string]string{"shift_id": "S1"}))
	send(r.s.Now().Add(-time.Minute))
	r.want("from before clocking in", r.count(`crew.positions`), 0)
	r.pass(time.Minute)
	send(r.s.Now())
	r.want("on the clock", r.count(`crew.positions`), 1)
	r.sync(a, r.press("T1", "enroute"))
	r.tick()
	_, day := r.sync(a)
	r.want("an arrival time from where they are", strings.Contains(fmt.Sprint(day["trips"]), "arrive_at:2027"), true)
	r.sync(a, r.act("clock_out", map[string]string{"shift_id": "S1"}))
	r.pass(time.Minute)
	send(r.s.Now())
	r.want("after the shift", r.count(`crew.positions`), 1)
	r.pass(8 * 24 * time.Hour)
	r.want("gone after a week", r.count(`crew.positions`), 0)
}

func TestTheDeskDecides(t *testing.T) {
	r := start(t)
	a, c, d := r.signIn("C1-A"), r.signIn("C2-A"), r.signIn("D-A")
	got, _ := r.sync(a, r.act("breakdown", map[string]any{"shift_id": "S1", "trip_id": "T1", "what": "Flat tire", "can_drive": false, "patient_aboard": true, "odometer_tenths": nil, "lat": 31.4, "lon": -98.2, "photo_ids": []string{}}))
	r.want("breakdown", got, "taken")
	got, _ = r.sync(c, r.act("sick", map[string]string{"shift_id": "S1"}), r.act("shift_request", map[string]string{"shift_id": "S2"}), r.act("shift_request", map[string]string{"shift_id": "S1"}))
	r.want("sick, ask, ask for a full one", got, "taken,taken,refused")
	_, v := r.call("GET", "/api/v1/desk", d, nil)
	for _, x := range v["items"].([]any) {
		i := x.(map[string]any)
		if i["kind"] == "not_accepted" {
			continue
		}
		if i["kind"] == "breakdown" && (i["urgent"] != true || !strings.Contains(i["message"].(string), "A patient is aboard")) {
			t.Errorf("the breakdown should be urgent: %v", i)
		}
		path := fmt.Sprintf("/api/v1/desk/items/%.0f", i["item_id"])
		r.f.away = i["kind"] == "sick"
		if r.f.away {
			code, _ := r.call("POST", path, d, map[string]any{"yes": true})
			r.want("dispatch is away: nothing changes", code, 502)
			r.f.away = false
		}
		code, out := r.call("POST", path, d, map[string]any{"yes": true})
		if code != 200 {
			t.Errorf("%v: %v", i["kind"], out)
		}
		code, _ = r.call("POST", path, d, map[string]any{"yes": true})
		r.want("only once", code, 409)
	}
	all := strings.Join(r.f.changes, "\n")
	for _, w := range []string{`/AGY-A/vehicles/V1/status D-A {"lat":31.4,"lon":-98.2,"note":"Flat tire"`, `/AGY-A/shifts/S1/crew D-A {"off_staff_id":"C2-A","on_staff_id":""`, `/AGY-A/shifts/S2/crew D-A {"off_staff_id":"","on_staff_id":"C2-A"`} {
		if !strings.Contains(all, w) {
			t.Errorf("dispatch was not told %s\n%s", w, all)
		}
	}
	r.want("three changes", len(r.f.changes), 3)
	_, day := r.sync(c)
	r.want("the person hears back", len(day["messages"].([]any)), 2)
}

func TestVehicleCheckAndPhotos(t *testing.T) {
	r := start(t)
	a, d, other := r.signIn("C1-A"), r.signIn("D-A"), r.signIn("D-B")
	items := []map[string]string{}
	for _, c := range CheckItems {
		items = append(items, map[string]string{"key": c.Key, "state": "ok", "note": ""})
	}
	id := newID()
	body := map[string]any{"shift_id": "S1", "vehicle_id": "V1", "odometer_tenths": 451204, "items": items[1:], "photo_ids": []string{id}}
	got, _ := r.sync(a, r.act("check", body))
	r.want("an unfinished check", got, "refused")
	items[1]["state"], items[1]["note"] = "problem", "Soft pedal"
	body["items"] = items
	r.sync(a, r.act("check", body))
	r.want("bad brakes are urgent", r.count(`crew.items WHERE kind='check' AND urgent AND message LIKE '%Soft pedal%unsafe%'`), 1)
	r.want("the reading is remembered", r.count(`crew.vehicles WHERE odometer_tenths=451204`), 1)
	jpeg := append([]byte{0xff, 0xd8, 0xff}, make([]byte, 200)...)
	code, _ := r.call("PUT", "/api/v1/photos/"+id, a, []byte("<script>alert(1)</script>"+strings.Repeat(" ", 200)))
	r.want("not a photo", code, 400)
	for range 2 {
		code, _ = r.call("PUT", "/api/v1/photos/"+id, a, jpeg)
		r.want("a photo, sent twice", code, 200)
	}
	code, _ = r.call("GET", "/api/v1/photos/"+id, d, nil)
	r.want("the dispatcher sees it", code, 200)
	code, _ = r.call("GET", "/api/v1/photos/"+id, other, nil)
	r.want("another agency does not", code, 404)
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	a, d := r.signIn("C1-A"), r.signIn("D-A")
	for _, x := range []struct {
		method, path, token string
		want                int
	}{{"GET", "/api/v1/desk", "", 401}, {"GET", "/api/v1/desk", "made-up", 401}, {"GET", "/api/v1/desk", a, 403}, {"GET", "/api/v1/hours?from=2027-03-01&to=2027-03-01", a, 403}, {"GET", "/api/v1/live", a, 403}, {"GET", "/api/v1/trips/T1/times", a, 403}, {"POST", "/api/v1/sync", d, 403}, {"GET", "/api/v1/nothing", a, 404}, {"GET", "/api/v1/hours?from=x&to=y", d, 400}, {"GET", "/api/v1/live", d, 200}, {"GET", "/healthz", "", 200}} {
		code, _ := r.call(x.method, x.path, x.token, map[string]any{})
		r.want(x.method+" "+x.path, code, x.want)
	}
	for range 5 {
		r.call("POST", "/api/v1/sign-in", "", map[string]string{"staff_id": "C2-A", "pin": "111111"})
	}
	code, _ := r.call("POST", "/api/v1/sign-in", "", map[string]string{"staff_id": "C2-A", "pin": SamplePIN})
	r.want("after five wrong tries even the right PIN waits", code, 429)
	r.pass(61 * time.Second)
	r.signIn("C2-A")
	if err := r.s.SetPIN(context.Background(), "C1-A", "998877"); err != nil {
		t.Fatal(err)
	}
	code, _ = r.call("POST", "/api/v1/sync", a, map[string]any{})
	r.want("a new PIN signs the old phone out", code, 401)
	code, _ = r.call("POST", "/api/v1/sign-in", "", map[string]string{"staff_id": "C1-A", "pin": SamplePIN})
	r.want("the sample PIN no longer works for them", code, 401)
}

func TestTimesHoursAndPrivacy(t *testing.T) {
	r := start(t)
	a, d := r.signIn("C1-A"), r.signIn("D-A")
	r.sync(a, r.act("clock_in", map[string]string{"shift_id": "S1"}))
	for _, s := range steps {
		r.sync(a, r.press("T1", s))
		r.pass(10 * time.Minute)
	}
	_, day := r.sync(a)
	r.sync(a, r.act("clock_out", map[string]string{"shift_id": "S1"}))
	trip := day["trips"].([]any)[0].(map[string]any)
	r.want("a finished trip names nobody", fmt.Sprint(trip["patient_name"], trip["hidden"]), "true")
	_, v := r.call("GET", "/api/v1/hours?from=2027-03-01&to=2027-03-01", d, nil)
	r.want("50 minutes worked", v["hours"].([]any)[0].(map[string]any)["minutes"], 50)
	_, v = r.call("GET", "/api/v1/trips/T1/times", d, nil)
	r.want("the crew's own times", v["steps"].([]any)[4].(map[string]any)["at"], "2027-03-01T09:40:00-06:00")
	r.want("no text names a patient or a place", r.count(`crew.outbox WHERE text ~ 'Finley|Samplin|Residence|Kidney'`), 0)
}

func TestTheSharedSignIn(t *testing.T) {
	r := start(t)
	var mu sync.Mutex
	yes, down := map[string]bool{"C1-A": true, "D-A": true}, false
	var seen []string
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if down || q.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(503)
			return
		}
		var in struct {
			UserID  string   `json:"user_id"`
			TripIDs []string `json:"trip_ids"`
		}
		json.NewDecoder(q.Body).Decode(&in)
		if q.URL.Path == "/v1/seen" {
			seen = append(seen, in.UserID+" "+in.TripIDs[0])
			w.Write([]byte(`{"written":true}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"allowed": yes[in.UserID], "emergency": ""})
	}))
	defer web.Close()
	r.s.Access = &Access{URL: web.URL, Key: "k", HTTP: http.DefaultClient}
	set := func(f func()) { mu.Lock(); f(); mu.Unlock() }
	code, _ := r.call("POST", "/api/v1/sign-in", "", map[string]string{"staff_id": "C2-A", "pin": SamplePIN})
	r.want("someone access does not know", code, 403)
	a := r.signIn("C1-A")
	r.sync(a)
	r.tick()
	r.want("access hears who saw which trip, once", strings.Join(seen, "; "), "C1-A T1; C1-A T2")
	r.sync(a)
	r.tick()
	r.want("still once", len(seen), 2)
	set(func() { down = true })
	r.pass(2 * time.Minute)
	got, _ := r.sync(a, r.press("T1", "enroute"))
	r.want("a crew keeps working while access is down", got, "taken")
	code, _ = r.call("POST", "/api/v1/sign-in", "", map[string]string{"staff_id": "C3-A", "pin": SamplePIN})
	r.want("nobody new gets in while it is down", code, 503)
	set(func() { down = false; yes["C1-A"] = false })
	r.pass(2 * time.Minute)
	code, _ = r.call("POST", "/api/v1/sync", a, map[string]any{})
	r.want("removed there, out here within a minute", code, 401)
}

// A phone's keyboard or a broken memory chip can put a zero byte or half a letter in a
// message. It must not hold up everything the phone sends after it.
func TestBrokenLetters(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	at := r.s.Now().UTC().Format(time.RFC3339)
	for i, text := range []string{`one\u0000two`, `half \ud83d a letter`, "raw \xff byte", `a real backslash \\u0000 stays`, `\u0000`} {
		raw := fmt.Sprintf(`{"phone_id":"p\u0000h","actions":[{"action_id":"%s","n":%d,"kind":"message","at":"%s","body":{"text":"%s"}},{"action_id":"%s","n":%d,"kind":"message","at":"%s","body":{"text":"after %d"}}],"shift_id":"","positions":[]}`, newID(), 1000+2*i, at, text, newID(), 1001+2*i, at, i)
		code, v := r.call("POST", "/api/v1/sync", a, []byte(raw))
		if code != 200 || len(v["results"].([]any)) != 2 {
			t.Fatalf("%q: %d %v", text, code, v)
		}
		r.want("the message after it", r.count(`crew.messages WHERE text=$1`, fmt.Sprint("after ", i)), 1)
	}
	r.want("the zero byte is left out", r.count(`crew.messages WHERE text='onetwo'`), 1)
	r.want("a written backslash stays", r.count(`crew.messages WHERE text LIKE '%\\u0000 stays'`), 1)
	for _, p := range []string{"/api/v1/hours?from=%00&to=2027-03-01", "/api/v1/trips/a%00b/times", "/api/v1/trips/%ff/times"} {
		if code, _ := r.call("GET", p, r.signIn("D-A"), nil); code != 400 {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestASignInLastsWhileItIsUsed(t *testing.T) {
	r := start(t)
	used, left := r.signIn("D-A"), r.signIn("C1-A")
	for range 5 {
		r.pass(9 * 24 * time.Hour)
		code, _ := r.call("GET", "/api/v1/desk", used, nil)
		r.want("a screen in use stays signed in", code, 200)
	}
	code, _ := r.call("POST", "/api/v1/sync", left, map[string]any{})
	r.want("a phone nobody used for 45 days", code, 401)
	r.pass(31 * 24 * time.Hour)
	code, _ = r.call("GET", "/api/v1/desk", used, nil)
	r.want("and so does the screen once nobody uses it", code, 401)
}

func TestTheVehicleLogForAnotherProgram(t *testing.T) {
	r := start(t)
	a := r.signIn("C1-A")
	items := []map[string]string{}
	for _, c := range CheckItems {
		items = append(items, map[string]string{"key": c.Key, "state": "ok", "note": ""})
	}
	r.sync(a, r.act("check", map[string]any{"shift_id": "S1", "vehicle_id": "V1", "odometer_tenths": 1, "items": items[1:], "photo_ids": []string{}})) // refused, so not in the log
	items[0]["state"], items[0]["note"] = "problem", "Bald"
	r.sync(a, r.act("check", map[string]any{"shift_id": "S1", "vehicle_id": "V1", "odometer_tenths": 451204, "items": items, "photo_ids": []string{}}))
	r.sync(a, r.act("breakdown", map[string]any{"shift_id": "S1", "trip_id": "", "what": "Will not start", "can_drive": false, "patient_aboard": false, "odometer_tenths": nil, "lat": nil, "lon": nil, "photo_ids": []string{}}))
	ask := func(key, after string) (int, map[string]any) {
		q := httptest.NewRequest("GET", "/api/v1/vehicle-log?after="+after, nil)
		q.SetBasicAuth("fleet", key)
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, q)
		out := map[string]any{}
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	r.s.Sample = false
	code, _ := ask("", "0")
	r.want("no key is set up", code, 401)
	r.s.ProgramKey = "a long made-up key"
	code, _ = ask("wrong", "0")
	r.want("a wrong key", code, 401)
	_, v := ask("a long made-up key", "0")
	r.want("the newest wait a few seconds", len(v["notes"].([]any)), 0)
	r.pass(10 * time.Second)
	_, v = ask("a long made-up key", "0")
	notes := v["notes"].([]any)
	if len(notes) != 2 {
		t.Fatalf("%d notes: %v", len(notes), notes)
	}
	first, second := notes[0].(map[string]any), notes[1].(map[string]any)
	it := first["items"].([]any)[0].(map[string]any)
	r.want("the check", fmt.Sprint(first["kind"], first["vehicle_id"], it["state"], it["note"], it["must"], len(first["items"].([]any))), "checkV1problemBaldtrue 15")
	r.want("the breakdown", fmt.Sprint(second["kind"], second["vehicle_id"], second["what"], second["can_drive"]), "breakdownV1Will not startfalse")
	r.want("the odometer", v["odometers"].([]any)[0].(map[string]any)["odometer_tenths"], 451204)
	_, v = ask("a long made-up key", fmt.Sprint(int64(first["seq"].(float64))))
	r.want("from a point on", len(v["notes"].([]any)), 1)
}

func TestTheTimeLogForAnotherProgram(t *testing.T) {
	r := start(t)
	r.s.ProgramKey = "a long made-up key"
	ask := func(from, to time.Time, want int) map[string]any {
		t.Helper()
		q := httptest.NewRequest("GET", "/api/v1/time-log?from="+url.QueryEscape(from.Format(time.RFC3339))+"&to="+url.QueryEscape(to.Format(time.RFC3339)), nil)
		q.SetBasicAuth("hours", "a long made-up key")
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, q)
		r.want("the time log", w.Code, want)
		out := map[string]any{}
		json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	a := r.signIn("C1-A")
	now := r.s.Now()
	r.sync(a, r.act("clock_in", map[string]any{"shift_id": "S1"}))
	r.pass(time.Minute)
	r.sync(a, r.press("T1", "enroute"))
	v := ask(now.Add(-time.Hour), now.Add(time.Hour), 200)
	c := v["clocks"].([]any)
	if len(c) != 1 || c[0].(map[string]any)["staff_id"] != "C1-A" || c[0].(map[string]any)["out_at"] != nil {
		t.Fatalf("%v", v)
	}
	call := v["calls"].([]any)
	if len(call) != 1 || call[0].(map[string]any)["trip_id"] != "T1" || call[0].(map[string]any)["to_at"] != nil {
		t.Fatalf("%v", v)
	}
	r.pass(7 * time.Hour) // nobody pressed the last step
	if v = ask(now, now.Add(time.Hour), 200); v["calls"].([]any)[0].(map[string]any)["to_at"] == nil {
		t.Fatalf("a call that was forgotten goes on for ever: %v", v)
	}
	if v = ask(now.Add(-48*time.Hour), now.Add(-24*time.Hour), 200); len(v["clocks"].([]any)) != 0 {
		t.Fatalf("%v", v)
	}
	ask(now, now, 400)
	ask(now, now.AddDate(0, 6, 0), 400)
	r.s.ProgramKey = "another key"
	ask(now, now.Add(time.Hour), 401)
	r.s.ProgramKey, r.s.Sample = "", false
	ask(now, now.Add(time.Hour), 401)
	r.s.Sample = true // made-up people only
	ask(now, now.Add(time.Hour), 200)
}

func TestTheBookOfProtocols(t *testing.T) {
	r := start(t)
	r.want("no book, no word of it", func() any { _, d := r.sync(r.signIn("C1-A")); return d["book"] }(), "")
	var mu sync.Mutex
	number, away, reads, said := "1", false, []string{}, `{"code":"wrong_answer","error":"One answer is not right."}`
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_, key, _ := q.BasicAuth()
		switch {
		case away:
			w.WriteHeader(502)
		case key != "k":
			w.WriteHeader(401)
		case q.URL.Query().Get("agency_id") != "AGY-A":
			w.WriteHeader(404)
			w.Write([]byte(`{"code":"no_agency","error":"There is no such agency here."}`))
		case q.URL.Path == "/api/v1/file":
			w.Write([]byte("%PDF"))
		case q.Method == "POST":
			var in struct {
				Staff   string `json:"staff_id"`
				Version string `json:"version_id"`
				Answers []int
				At      time.Time `json:"read_at"`
			}
			json.NewDecoder(q.Body).Decode(&in)
			if len(in.Answers) == 0 {
				w.WriteHeader(400)
				w.Write([]byte(said))
				return
			}
			reads = append(reads, in.Staff+" "+in.Version+" "+in.At.UTC().Format("15:04"))
			w.Write([]byte(`{"ok":true}`))
		default:
			fmt.Fprintf(w, `{"day":"2027-03-01","documents":[{"doc_id":"D1","title":"Stroke","levels":[],"version":{"version_id":"V%s","number":1,"text":"x","must_read":true},"next":null,"read_by":"2027-03-15"}]}`, number)
		}
	}))
	defer web.Close()
	r.s.Protocols = &Protocols{URL: web.URL, Key: "wrong", HTTP: http.DefaultClient}
	if r.tick() == nil {
		t.Error("a wrong key went unseen")
	}
	r.s.Protocols.Key = "k"
	r.pass(2 * time.Minute)
	c1 := r.signIn("C1-A")
	_, day := r.sync(c1)
	tag := day["book"]
	code, b := r.call("GET", "/api/v1/book", c1, nil)
	if tag == "" || code != 200 || b["tag"] != tag {
		t.Fatal(tag, code, b)
	}
	if _, d := r.sync(r.signIn("C1-B")); d["book"] != "" {
		t.Error("another agency's book")
	}
	page := func() map[string]any {
		_, b := r.call("GET", "/api/v1/book", c1, nil)
		return b["pages"].([]any)[0].(map[string]any)
	}
	// Read while protocols is away: it waits here, is shown as read, and goes out later.
	mu.Lock()
	away = true
	mu.Unlock()
	a := r.act("read_page", map[string]any{"version_id": "V1", "answers": []int{1}})
	st, day := r.sync(c1, a)
	r.want("taken", st, "taken")
	r.want("the tag stays while protocols is away", day["book"], tag)
	r.tick()
	if code, _ := r.call("GET", "/api/v1/book", c1, nil); code != 503 {
		t.Error("the book came from nowhere", code)
	}
	mu.Lock()
	away = false
	mu.Unlock()
	if page()["read_at"] == nil {
		t.Error("what waits here does not count as read")
	}
	r.pass(2 * time.Minute)
	st, _ = r.sync(c1, a) // the answer was lost, so the phone sends it again
	r.want("sent twice", st, "already")
	r.pass(2 * time.Minute)
	r.want("protocols has it once", reads, "[C1-A V1 15:02]")
	// Protocols says no: the phone shows the page as unread again, and it can be read once more.
	c2 := r.signIn("C2-A")
	r.sync(c2, r.act("read_page", map[string]any{"version_id": "V1"}))
	r.tick()
	r.want("refused", r.count("crew.reads WHERE state='refused' AND detail='One answer is not right'"), 1)
	r.sync(c2, r.act("read_page", map[string]any{"version_id": "V1", "answers": []int{1}}))
	r.tick()
	r.want("and read again", len(reads), 2)
	st, _ = r.sync(c1, r.act("read_page", map[string]any{"version_id": ""}))
	r.want("a page without a name", st, "refused")
	// A new version is a new tag.
	mu.Lock()
	number = "2"
	mu.Unlock()
	r.pass(2 * time.Minute)
	if _, d := r.sync(c1); d["book"] == tag || d["book"] == "" {
		t.Error("the phone is not told about the new version")
	}
	if code, _ := r.call("GET", "/api/v1/book/files/V1", c1, nil); code != 200 {
		t.Error("no file", code)
	}
	if code, _ := r.call("GET", "/api/v1/book", r.signIn("D-A"), nil); code != 403 {
		t.Error("the phone's book on the desk", code)
	}
}

// Reports go from the phone to the part that looks into them, and leave no words here.
func TestReportsFromTheRoad(t *testing.T) {
	r := start(t)
	_, day := r.sync(r.signIn("C1-A"))
	r.want("nobody takes reports", fmt.Sprint(day["report_to"]), "[]")
	var mu sync.Mutex
	away, no, got := true, 0, map[string][]map[string]any{}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_, key, _ := q.BasicAuth()
		switch {
		case away:
			w.WriteHeader(502)
		case key != "k":
			w.WriteHeader(401)
		case no != 0:
			w.WriteHeader(no)
			w.Write([]byte(`{"code":"no_person","error":"There is no such person."}`))
		case q.Method == "GET":
			w.Write([]byte(`{"clinic":"Sample Hospital","officer":"Morgan","officer_phone":"555-0142"}`))
		default:
			var in map[string]any
			json.NewDecoder(q.Body).Decode(&in)
			part := strings.Split(q.URL.Path, "/")[1]
			got[part] = append(got[part], in)
			w.Write([]byte(`{"case_id":"X"}`))
		}
	}))
	defer web.Close()
	set := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	r.s.Safety = &Program{Name: "safety", URL: web.URL + "/safety", Key: "k", HTTP: http.DefaultClient}
	c1 := r.signIn("C1-A")
	send := func(more map[string]any) (Action, any) {
		b := map[string]any{"part": "safety", "kind": "sharps", "happened": "Secret words", "where": "", "happened_at": r.s.Now().Add(-time.Hour), "staff_id": "", "blood": true, "victim": "", "injured": false, "damaged": false, "unnamed": false, "shift_id": "", "trip_id": ""}
		for k, v := range more {
			b[k] = v
		}
		a := r.act("report", b)
		st, _ := r.sync(c1, a)
		return a, st
	}
	_, st := send(map[string]any{"part": "incidents", "kind": "patient"})
	r.want("nobody takes this one", st, "refused")
	r.s.Incidents = &Program{Name: "incidents", URL: web.URL + "/incidents", Key: "k", HTTP: http.DefaultClient}
	for _, bad := range []map[string]any{{"kind": "patient"}, {"happened": "  "}, {"staff_id": "C2-A"}, {"part": "incidents", "kind": "abuse"}, {"part": "incidents", "kind": "sharps"}, {"part": "elsewhere"}} {
		if _, st := send(bad); st != "refused" {
			t.Error("taken:", bad)
		}
	}
	a, st := send(nil)
	r.want("taken", st, "taken")
	if r.tick() == nil {
		t.Error("a part that is away went unseen")
	}
	st, _ = r.sync(c1, a)
	r.want("sent twice", st, "already")
	_, st = send(map[string]any{"part": "incidents", "kind": "vehicle", "unnamed": true, "trip_id": "T1"})
	r.want("without a name", st, "taken")
	r.want("they wait", r.count("crew.reports WHERE state='taken'"), 2)
	set(func() { away = false })
	r.pass(2 * time.Minute)
	set(func() {
		if len(got["safety"]) != 1 || len(got["incidents"]) != 1 {
			t.Fatal(got)
		}
		s, i := got["safety"][0], got["incidents"][0]
		r.want("who", s["staff_id"], "C1-A")
		r.want("the phone's own ID", s["report_id"], a.ActionID)
		if x := fmt.Sprint(i["form"]); strings.Contains(x, "T1") || i["unnamed"] != true || i["report_id"] == nil {
			t.Error(i)
		}
	})
	r.want("no words are left", r.count("crew.reports WHERE state='sent' AND body='{}'"), 2)
	r.want("nor in the list of entries", r.count("crew.actions WHERE body::text LIKE '%Secret%'"), 0)
	r.want("nor at the desk", r.count("crew.items WHERE detail::text LIKE '%Secret%' OR message LIKE '%Secret%'"), 0)
	if _, d := r.sync(c1); d["care"].(map[string]any)["clinic"] != "Sample Hospital" || len(d["report_to"].([]any)) != 2 {
		t.Error(d["care"], d["report_to"])
	}
	// Somebody whom the other part does not know yet: it waits a day, and then the desk hears of it.
	set(func() { no = 404 })
	send(nil)
	r.pass(2 * time.Minute)
	r.want("it waits", r.count("crew.reports WHERE state='taken'"), 1)
	set(func() { no = 400 })
	r.pass(2 * time.Minute)
	r.want("refused", r.count("crew.reports WHERE state='refused' AND body='{}'"), 1)
	r.want("the desk hears of it", r.count("crew.items WHERE message LIKE '%did not arrive in safety%'"), 1)
}
