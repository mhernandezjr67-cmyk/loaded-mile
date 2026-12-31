package desk

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/dispatch/api"
	"loadedmile/dispatch/core"
	"loadedmile/staffing/cover"
	"loadedmile/staffing/door"
	"loadedmile/staffing/load"
	"loadedmile/staffing/pass"
	"loadedmile/staffing/stand"
)

var ctx = context.Background()

func desk(t *testing.T, dispatch string) *Desk {
	t.Helper()
	s, err := Parse([]byte(Sample))
	if err != nil {
		t.Fatal(err)
	}
	s.Dispatch = dispatch
	return &Desk{Set: s, Now: func() time.Time { return time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC) }}
}

// What the plan says must be what the plan does.
func TestAPlanIsWhatItSays(t *testing.T) {
	d := desk(t, "")
	p, err := d.Make(ctx, "BAY", "AMB", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.From != "2026-06-28" || p.To != "2026-12-26" || p.TryFrom != "2026-11-01" || p.Weeks != 26 || p.TryWeeks != 8 || !p.MadeUp || len(p.Hours) != 168 {
		t.Errorf("%+v", p)
	}
	check := func(c *Choice, r Rules, hours []Hour) {
		t.Helper()
		sum, n, have := 0, 0, make([]int, 168)
		if len(c.Rows) > r.Kinds {
			t.Errorf("%d kinds of shift", len(c.Rows))
		}
		for _, x := range c.Rows {
			var start, end int
			fmt.Sscanf(x.Start, "%d:00", &start)
			fmt.Sscanf(x.End, "%d:00", &end)
			if !slices.Contains(r.Starts, start) || !slices.Contains(r.Long, x.Hours) || (start+x.Hours)%24 != end {
				t.Errorf("a shift the rules do not know: %+v", x)
			}
			for day, k := range x.Each {
				sum, n = sum+k*x.Hours, n+k
				for i := range x.Hours {
					have[(day*24+start+i)%168] += k
				}
			}
		}
		if sum != c.Hours || n != c.Shifts || c.Paid != float64(sum)+float64(n*r.Ready)/60 || c.Fewest > c.Paid || c.Cents != int64(c.Paid*float64(r.HourPay)+1e-6) {
			t.Errorf("%d hours in %d shifts: %+v", sum, n, c)
		}
		for h, x := range hours {
			if x.Plan != have[h] || x.Plan < x.Need || x.Need < r.Least {
				t.Errorf("hour %d: %+v, and the shifts give %d", h, x, have[h])
			}
		}
	}
	check(p.Best, p.Rules, p.Hours)
	last := 1 << 30
	for i, c := range p.Others {
		check(&c, p.Rules, nil)
		if c.Hours > last || c.Share > c.Wait*100 || c.Wait != []int{1, 2, 10, 20}[i] {
			t.Errorf("%d%%: %d hours, %d wait", c.Wait, c.Hours, c.Share)
		}
		last = c.Hours
	}
	if p.Best.Wait != 5 || p.Best.Share > 500 || p.Best.Hours > p.Others[1].Hours || p.Best.Hours < p.Others[2].Hours {
		t.Errorf("%+v", p.Best)
	}
	if p.Now.WeekHours != 840 && p.Now.WeekHours != 843 && p.Now.WeekHours != 842.88 && p.Now.WeekHours != 841.5 {
		t.Error("the shifts of now:", p.Now.WeekHours)
	}
	if p.Same == nil || float64(p.Same.TriedPlan) > p.Now.WeekHours+.5 || p.Same.Tried.WaitedPart >= p.Now.WaitedPart {
		t.Errorf("%+v against %+v", p.Same, p.Now)
	}
	check(p.Same, p.Rules, nil)
	if p.Now.Emergencies != p.Best.Tried.Emergencies || p.Now.Rides != p.Best.Tried.Rides || p.Now.Emergencies == 0 || p.Now.Rides == 0 {
		t.Error("not the same trips")
	}
	lines := strings.Split(strings.TrimSpace(p.File()), "\n")
	total := 0
	for _, l := range lines[1:] {
		var n int
		f := strings.Split(l, ",")
		fmt.Sscan(f[4], &n)
		total += n
	}
	if lines[0] != "day,start,end,hours,ambulances" || total != p.Best.Shifts || !strings.HasPrefix(lines[1], "Sunday,") {
		t.Error(p.File())
	}
	// Other rules.
	r := p.Rules
	r.Starts, r.Long, r.Least, r.Wait, r.Kinds = []int{7, 19}, []int{12}, 6, 7, 2
	q, err := d.Make(ctx, "BAY", "AMB", &r, false)
	if err != nil {
		t.Fatal(err)
	}
	check(q.Best, r, q.Hours)
	if q.Best.Wait != 7 || len(q.Others) != 5 || q.Best.Fewest != q.Best.Paid || q.Best.Hours <= p.Best.Hours {
		t.Errorf("%+v", q.Best)
	}
	r.Least, r.Wait = 30, 5 // so many that every promise is kept by the same plan
	if q, err = d.Make(ctx, "BAY", "AMB", &r, false); err != nil || q.Best.Wait != 5 || q.Best.Hours != 30*168 || q.Others[0].Wait != 1 || q.Others[3].Wait != 20 || q.Same != nil {
		t.Errorf("%v %+v", err, q)
	}
	if one, err := d.Make(ctx, "BAY", "ALS", nil, false); err != nil || one.Trips >= p.Trips || one.Now.WeekHours >= p.Now.WeekHours || one.Hours[10].Now >= p.Hours[10].Now {
		t.Error("the fleet with paramedics", err)
	}
	if _, err := Prove(ctx, 3); err != nil {
		t.Error(err)
	}
}

// The plan that is tried must not know the weeks it is tried on.
func TestTheTrialIsFair(t *testing.T) {
	d := desk(t, "")
	p, err := d.Make(ctx, "BAY", "AMB", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	cut, _ := time.ParseInLocation(time.DateOnly, p.TryFrom, d.Set.Agencies[0].zone)
	x := d.past["BAY"]
	for _, w := range x.work { // the last weeks get three times the work
		if w.From.After(cut) {
			x.work = append(x.work, w, w)
		}
	}
	q, err := d.Make(ctx, "BAY", "AMB", nil, false)
	if err != nil || q.Best.TriedPlan != p.Best.TriedPlan || q.Best.Tried.Emergencies != 3*p.Best.Tried.Emergencies || q.Best.Hours <= p.Best.Hours || q.Trend < 150 {
		t.Errorf("%v: %d hours, %d before", err, q.Best.TriedPlan, p.Best.TriedPlan)
	}
}

func TestTheLists(t *testing.T) {
	d := desk(t, "")
	p, err := d.Stand(ctx, "BAY", "AMB", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Parts) != 2 || p.Parts[0].From != 7 || p.Parts[0].To != 19 || p.Parts[1].From != 19 || p.Parts[1].To != 7 || !p.MadeUp || p.TryFrom != "2026-11-01" || p.Unknown != 0 {
		t.Errorf("%+v", p)
	}
	calls := 0
	for _, x := range p.Parts {
		calls += x.Calls
		last := Place{Often: 10001}
		for _, y := range x.Places {
			if y.Reached < last.Reached || y.Often > last.Often || y.Name == "" || y.Lat == 0 {
				t.Errorf("%+v after %+v", y, last)
			}
			last = y
		}
		if len(x.Places) < 3 || last.Reached < 9000 {
			t.Error(x)
		}
	}
	all, shown := 0, 0
	for _, w := range d.past["BAY"].work {
		if w.Emergency {
			all++
		}
	}
	for _, c := range p.Cells {
		if shown += c.Calls; c.Calls < 3 {
			t.Error("a square that could be a home:", c)
		}
	}
	if calls != all || shown > all || shown < all*8/10 {
		t.Error(calls, shown, all)
	}
	if p.Fill.Reached <= p.Now.Reached || p.Move.Reached <= p.Fill.Reached || p.Fill.Moves != 0 || p.Move.Moves == 0 || p.Now.Emergencies != p.Move.Emergencies || p.Real.Emergencies != p.Now.Emergencies {
		t.Errorf("%+v %+v %+v", p.Now, p.Fill, p.Move)
	}
	// One more ambulance on one single night is no reason for a longer list.
	x := d.past["BAY"]
	night := slices.IndexFunc(x.duty, func(y duty) bool { return y.From.In(d.Set.Agencies[0].zone).Hour() == 19 })
	x.duty = append(x.duty, x.duty[night])
	if q, err := d.Stand(ctx, "BAY", "AMB", nil, false); err != nil || len(q.Parts[1].Places) != len(p.Parts[1].Places) {
		t.Errorf("%v %+v", err, q.Parts[1])
	}
	x.duty = x.duty[:len(x.duty)-1]
	// The list that is tried does not know the weeks it is tried on: then all calls suddenly come from a far place, where one could
	// wait too. The list for tomorrow does know.
	cut, _ := time.ParseInLocation(time.DateOnly, p.TryFrom, d.Set.Agencies[0].zone)
	far := stand.Point{Lat: x.spots[0].Lat + .4, Lon: x.spots[0].Lon}
	x.spots = append(x.spots, stand.Spot{ID: "FAR", Name: "Far", Kind: "post", Point: far})
	for i := range x.work {
		if x.work[i].From.After(cut) {
			x.work[i].from, x.work[i].to = far, far
		}
	}
	x.work[0].Emergency, x.work[0].known = true, false
	has := func(q *Posts) bool {
		return slices.ContainsFunc(q.Parts, func(p DayPart) bool {
			return slices.ContainsFunc(p.Places, func(y Place) bool { return y.ID == "FAR" })
		})
	}
	if q, err := d.Stand(ctx, "BAY", "AMB", nil, false); err != nil || q.Fill.Reached > q.Now.Emergencies*35/100 || !has(q) || has(p) || q.Unknown != 1 {
		t.Errorf("%v %+v", err, q.Fill)
	}
	for range 12 { // many more ambulances: the list stays short, and holds only what happens
		for _, y := range x.duty[:len(x.duty):len(x.duty)] {
			if y.level == "ALS" && len(x.duty) < 12000 {
				x.duty = append(x.duty, y)
			}
		}
	}
	if q, err := d.Stand(ctx, "BAY", "AMB", nil, false); err != nil || len(q.Parts[0].Places) != longest || len(q.Parts[1].Places) != longest {
		t.Errorf("%v %+v", err, q.Parts)
	}
	for _, x := range p.Parts {
		if len(x.Places) > longest || x.Places[len(x.Places)-1].Often < 100 {
			t.Error(x)
		}
	}
	r := *d.Set.Agencies[0].Fleets[0].Wait
	r.Starts, r.Reach = []int{0}, 30
	d.past = nil
	if q, err := d.Stand(ctx, "BAY", "AMB", &r, false); err != nil || len(q.Parts) != 1 || q.Parts[0].Calls != all || q.Parts[0].Places[0].Reached != 10000 || q.Now.ReachedPart <= p.Move.ReachedPart {
		t.Errorf("%v %+v", err, q.Parts)
	}
	x = d.past["BAY"]
	x.duty = nil
	var n *No
	if _, err := d.Stand(ctx, "BAY", "AMB", &r, false); !errors.As(err, &n) || n.Code != "no_shifts" {
		t.Error(err)
	}
	x.spots = x.spots[:1]
	if _, err := d.Stand(ctx, "BAY", "AMB", &r, false); !errors.As(err, &n) || n.Code != "no_places" {
		t.Error(err)
	}
}

func TestWhatATripAsksOfAnAmbulance(t *testing.T) {
	at := func(m int) *time.Time { x := time.Date(2026, 5, 5, 12, m, 0, 0, time.UTC); return &x }
	for what, x := range map[string]struct {
		t        trip
		ok, gap  bool
		from, to int
	}{
		"an emergency counts from the call":            {trip{Priority: "emergency", Status: "completed", Created: *at(0), Confirmed: at(10), Enroute: at(12), Completed: at(50)}, true, false, 0, 40},
		"no word when a person confirmed":              {trip{Priority: "emergency", Status: "completed", Created: *at(0), Enroute: at(12), Completed: at(50)}, true, false, 0, 38},
		"a ride counts from the moment they left":      {trip{Priority: "scheduled", Status: "completed", Created: *at(-6000), Confirmed: at(-5000), Enroute: at(12), Completed: at(50)}, true, false, 12, 50},
		"called off on the way":                        {trip{Priority: "emergency", Status: "cancelled", Created: *at(0), Confirmed: at(3), Enroute: at(4), Cancelled: at(9)}, true, false, 0, 6},
		"called off before anyone went":                {trip{Priority: "scheduled", Status: "cancelled", Created: *at(0), Cancelled: at(9)}, false, false, 0, 0},
		"still under way":                              {trip{Priority: "emergency", Status: "transporting", Created: *at(0), Confirmed: at(3)}, false, false, 0, 0},
		"no end":                                       {trip{Priority: "scheduled", Status: "completed", Created: *at(0), Enroute: at(3)}, true, true, 0, 0},
		"no start":                                     {trip{Priority: "scheduled", Status: "completed", Created: *at(0), Completed: at(3)}, true, true, 0, 0},
		"an end before the start":                      {trip{Priority: "scheduled", Status: "completed", Created: *at(0), Enroute: at(5), Completed: at(3)}, true, true, 0, 0},
		"two days long":                                {trip{Priority: "scheduled", Status: "completed", Created: *at(0), Enroute: at(5), Completed: at(3000)}, true, true, 0, 0},
		"an emergency written down the day before":     {trip{Priority: "emergency", Status: "completed", Created: *at(-1000), Confirmed: at(3), Completed: at(30)}, true, false, 3, 30},
		"called off in the same second as it was sent": {trip{Priority: "emergency", Status: "cancelled", Created: *at(0), Confirmed: at(3), Cancelled: at(3)}, false, false, 0, 0},
	} {
		j, ok := x.t.job()
		x.t.FromLat, x.t.FromLon, x.t.ToLat, x.t.ToLon, x.t.OnScene = 31, -98, 32, -99, at(20)
		if ok {
			x.t.place(&j)
		}
		if ok && !j.gap {
			want := where{known: true, from: stand.Point{Lat: 31, Lon: -98}, to: stand.Point{Lat: 32, Lon: -99}}
			if x.t.Status == "cancelled" {
				want.to = want.from
			} else if want.rest = x.t.Completed.Sub(*at(20)); j.Emergency {
				want.came = at(20).Sub(*at(x.from))
			}
			if j.where != want {
				t.Errorf("%s: %+v, want %+v", what, j.where, want)
			}
		} else if j.known {
			t.Errorf("%s: %+v", what, j.where)
		}
		if ok != x.ok || j.gap != x.gap || ok && !j.gap && (!j.From.Equal(*at(x.from)) || !j.To.Equal(*at(x.to))) {
			t.Errorf("%s: %v %+v", what, ok, j)
		}
	}
}

func TestRules(t *testing.T) {
	for want, x := range map[string][2]string{
		"must be true": {`"made_up_data": true`, `"made_up_data": false`}, "not on this computer": {`"dispatch_url": ""`, `"dispatch_url": "https://example.com"`}, "is not an address": {`"dispatch_url": ""`, `"dispatch_url": "file://localhost/x"`},
		"there twice": {`"agency_id": "BAY"`, `"agency_id": ""`}, "time_zone": {"America/Chicago", "Local"}, "its own fleet_id": {`"fleet_id": "ALS"`, `"fleet_id": "AMB"`}, "needs its own": {`["ALS", "CCT"]`, `[]`},
		"shift_starts needs": {"[6, 7, 18, 19]", "[6, 7, 18, 24]"}, "each once": {"[6, 7, 18, 19]", "[6, 6, 18]"}, "shift_hours needs": {"[12]", "[25]"}, "is on duty at": {"[6, 7, 18, 19]", "[6, 7]"},
		"different_shifts": {`"different_shifts": 6`, `"different_shifts": 0`}, "at_least": {`"at_least": 2`, `"at_least": -1`}, "wait_percent": {`"wait_percent": 5`, `"wait_percent": 0`}, "ready_minutes": {`"ready_minutes": 30`, `"ready_minutes": 121`},
		"crew_hour_cents": {`6200`, `-1`}, "weeks must be": {`"weeks": 26`, `"weeks": 7`}, "try_weeks must": {`"try_weeks": 8`, `"try_weeks": 23`}, "unknown field": {`"made_up_data"`, `"real_data"`}, "minutes must": {`"minutes": 9`, `"minutes": 2`}, "turnout_seconds must": {`"turnout_seconds": 60`, `"turnout_seconds": 500`}, "lights_percent": {`"lights_percent": 80`, `"lights_percent": 10`}, "parts_of_the_day_begin": {`[7, 19]}`, `[7, 7]}`},
		"post \"A\"": {`"time_zone": "America/Chicago",`, `"time_zone": "America/Chicago", "posts": [{"place_id": "A", "name": "A", "lat": 0, "lon": 0}],`}, "has no fleets": {`"fleets": [`, `"fleets": []}, {"agency_id": "B2", "name": "x", "time_zone": "UTC", "fleets": [`},
	} {
		if !strings.Contains(Sample, x[0]) {
			t.Fatal("the sample has no", x[0])
		}
		if _, err := Parse([]byte(strings.Replace(Sample, x[0], x[1], 1))); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q instead of %q: %v", x[1], x[0], err)
		}
	}
	d := desk(t, "")
	h := d.Handler(nil)
	get := func(path string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		return w.Code, w.Body.String()
	}
	const plan = "/v1/plan?agency_id=BAY&fleet_id=AMB"
	for path, want := range map[string]int{"/healthz": 200, "/v1/fleets": 200, "/": 200, "/v1/plan?agency_id=BAY&fleet_id=NO": 404, "/v1/plan?agency_id=NO&fleet_id=AMB": 404, plan + "&wait_percent=x": 400, plan + "&wait_percent=0": 400, plan + "&shift_hours=8,,10": 400,
		plan + "&shift_starts=7": 400, plan + "&shift_starts=19,7&shift_hours=12&at_least=3&different_shifts=2&weeks=12&try_weeks=4&ready_minutes=0&wait_percent=9": 200, "/v1/plan.csv?agency_id=BAY&fleet_id=ALS": 200, "/v1/plan.csv?agency_id=BAY&fleet_id=NO": 404,
		"/v1/posts?agency_id=BAY&fleet_id=AMB": 200, "/v1/posts?agency_id=BAY&fleet_id=ALS": 409, "/v1/posts?agency_id=BAY&fleet_id=AMB&minutes=NaN": 400, "/v1/posts?agency_id=BAY&fleet_id=AMB&minutes=2": 400, "/v1/posts?agency_id=BAY&fleet_id=AMB&minutes=8.98&parts_of_the_day_begin=0&turnout_seconds=30&lights_percent=100": 200, "/v1/posts?agency_id=NO&fleet_id=AMB": 404} {
		if got, body := get(path); got != want {
			t.Errorf("%s: %d, want %d: %.200s", path, got, want, body)
		}
	}
	var p Plan
	_, body := get(plan + "&shift_starts=19,7&shift_hours=12&at_least=3&different_shifts=2&weeks=12&try_weeks=4&ready_minutes=0&wait_percent=9")
	if err := json.Unmarshal([]byte(body), &p); err != nil || !slices.Equal(p.Rules.Starts, []int{7, 19}) || p.Rules.Least != 3 || p.Weeks != 12 || p.TryWeeks != 4 || p.Best.Wait != 9 || p.Best.Paid != float64(p.Best.Hours) {
		t.Errorf("%v %+v", err, p.Rules)
	}
	if !slices.Equal(d.Set.Agencies[0].Fleets[0].Starts, []int{5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}) || d.Set.Agencies[0].Fleets[0].Least != 2 || d.Set.Agencies[0].Fleets[0].Wait.Reach != 9 || d.Set.Agencies[0].Fleets[0].Wait.Lights != 80 {
		t.Error("the setup was changed by a question")
	}
	r := httptest.NewRequest("GET", "http://evil.example/v1/fleets", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Error("another name for this computer:", w.Code)
	}
}

func TestTheDoor(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	f := filepath.Join(t.TempDir(), "public.txt")
	os.WriteFile(f, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600)
	t.Setenv("LM_ACCESS_KEYS", f)
	t.Setenv("LM_STAFFING_KEY", "program-key-of-24-letters")
	d := desk(t, "")
	d.Set.Agencies = append(d.Set.Agencies, d.Set.Agencies[0])
	d.Set.Agencies[1].AgencyID = "CFA"
	h := d.Handler(door.FromEnv("staffing", "LM_STAFFING_KEY"))
	ask := func(path string, may ...string) (int, string) {
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		if len(may) == 1 && may[0] == "program" {
			r.SetBasicAuth("ops", "program-key-of-24-letters")
		} else if may != nil {
			p := pass.Pass{Part: "staffing", UserID: "u", Name: "Maya", May: map[string][]string{"BAY": may}, Method: "GET", Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}
			r.Header.Set(pass.Header, pass.Sign(p, "k", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	const plan = "/v1/plan?fleet_id=ALS&agency_id="
	for _, x := range []struct {
		path string
		may  []string
		want int
	}{{plan + "BAY", nil, 401}, {"/", nil, 401}, {"/healthz", nil, 200}, {plan + "BAY", []string{"mail.look"}, 403}, {plan + "BAY", []string{"dispatch.look"}, 200}, {plan + "CFA", []string{"dispatch.look"}, 403},
		{"/v1/plan.csv?fleet_id=ALS&agency_id=CFA", []string{"dispatch.work"}, 403}, {plan + "NO", []string{"dispatch.look"}, 403}, {plan + "CFA", []string{"program"}, 200}, {"/v1/posts?fleet_id=AMB&agency_id=BAY", nil, 401}, {"/v1/posts?fleet_id=AMB&agency_id=CFA", []string{"dispatch.look"}, 403}, {"/v1/posts?fleet_id=AMB&agency_id=BAY", []string{"dispatch.look"}, 200}} {
		if got, _ := ask(x.path, x.may...); got != x.want {
			t.Errorf("%s with %v: %d, want %d", x.path, x.may, got, x.want)
		}
	}
	if _, body := ask("/v1/fleets", "dispatch.look"); !strings.Contains(body, `"BAY"`) || strings.Contains(body, `"CFA"`) {
		t.Error(body)
	}
	if _, body := ask("/v1/fleets", "mail.look"); !strings.Contains(body, `"agencies":[]`) {
		t.Error(body)
	}
}

// The real dispatch, with ten weeks of trips that are easy to count.
func TestWithTheRealDispatch(t *testing.T) {
	db := scratch(t)
	dis := core.New(db)
	now := time.Date(2026, 8, 12, 15, 0, 0, 0, time.UTC) // a Wednesday
	dis.Now = func() time.Time { return now }
	if err := dis.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	do := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, a...); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"AGY", "ELSE"} {
		do(`INSERT INTO agencies (agency_id,name,timezone) VALUES ($1,$1,'America/Chicago')`, id)
		do(`INSERT INTO staff (staff_id,agency_id,name,role,cert) VALUES ($1||'-D',$1,'Dee','dispatcher','NONE')`, id)
		do(`INSERT INTO places (place_id,agency_id,name,kind,lat,lon) VALUES ('B',$1,'Base','base',31,-98),('H',$1,'Hospital','hospital',31.1,-98),('P',$1,'Home of a patient','residence',31.02,-98)`, id)
		do(`INSERT INTO vehicles (vehicle_id,agency_id,name,level,max_weight_lb,base_id) VALUES ($1||'-V1',$1,'Medic 1','ALS',500,'B'),($1||'-V2',$1,'Van 2','WC',500,'B')`, id)
	}
	zone, _ := time.LoadLocation("America/Chicago")
	trips := 0
	trip := func(agency, priority, level, status string, from, to time.Time) {
		trips++
		id := fmt.Sprintf("T%05d", trips)
		var sent, end, off, sure any = from, to, nil, nil
		var dee any
		why := ""
		if priority == "emergency" {
			sure, dee = from, agency+"-D"
		}
		if status == "cancelled" {
			end, off, why = nil, to, "Not needed"
		}
		if status == "gap" {
			status, sent = "completed", nil
		}
		do(`INSERT INTO trips (trip_id,agency_id,service_date,priority,level,origin_id,destination_id,pickup_at,miles_estimated_tenths,quote_cents,status,shift_id,assigned_by,confirmed_by,confirmed_at,enroute_at,completed_at,cancelled_at,cancel_reason,created_at)
			VALUES ($1,$2,$3::timestamptz AT TIME ZONE 'America/Chicago',$4,$5,'B','H',$3,10,100,$6,$7,$8,$9,$10,$11,$12,$13,$14,$3)`, id, agency, from, priority, level, status, agency+"-S", dee, dee, sure, sent, end, off, why)
	}
	for _, id := range []string{"AGY", "ELSE"} {
		do(`INSERT INTO shifts (shift_id,agency_id,vehicle_id,service_date,start_at,end_at) VALUES ($1||'-S',$1,$1||'-V1','2025-01-01','2025-01-01 13:00Z','2025-01-01 14:00Z')`, id)
	}
	sunday := time.Date(2026, 5, 31, 0, 0, 0, 0, zone) // ten weeks before the last Sunday
	for day := range 70 {
		d := func(h, m int) time.Time { return time.Date(2026, 5, 31+day, h, m, 0, 0, zone) }
		trip("AGY", "emergency", "ALS", "completed", d(9, 0), d(10, 30))
		trip("AGY", "scheduled", "BLS", "completed", d(9, 30), d(10, 0))
		trip("AGY", "urgent", "BLS", "cancelled", d(23, 30), d(24, 15))
		trip("AGY", "scheduled", "WC", "completed", d(9, 0), d(12, 0)) // a van does not count
		trip("ELSE", "emergency", "ALS", "completed", d(9, 0), d(12, 0))
		if day%7 == 0 {
			trip("AGY", "scheduled", "ALS", "gap", d(5, 0), d(6, 0))
		}
		do(`INSERT INTO shifts (shift_id,agency_id,vehicle_id,service_date,start_at,end_at,status,drop_reason,held_for) VALUES ($1,'AGY','AGY-V1',$2::timestamptz AT TIME ZONE 'America/Chicago',$2,$3,'ready','',''),($1||'d','AGY','AGY-V1',$2::timestamptz AT TIME ZONE 'America/Chicago',$2,$3,'dropped','Sick',''),
			($1||'h','AGY','AGY-V1',$2::timestamptz AT TIME ZONE 'America/Chicago',$3,$4,'ready','','Rodeo'),($1||'v','AGY','AGY-V2',$2::timestamptz AT TIME ZONE 'America/Chicago',$2,$3,'ready','','')`, fmt.Sprintf("S%03d", day), d(8, 0), d(20, 0), d(23, 0))
	}
	trip("AGY", "scheduled", "BLS", "completed", sunday.Add(-20*time.Minute), sunday.Add(40*time.Minute)) // over the edge
	broken, asked := false, 0
	real := api.Handler(dis)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if broken {
			http.Error(w, "{}", 503)
			return
		}
		if _, key, _ := r.BasicAuth(); key != "a key" {
			t.Error("no key was sent")
		}
		real.ServeHTTP(w, r)
	}))
	defer srv.Close()
	d := desk(t, srv.URL)
	d.Set.DispatchKey, d.Now = "a key", func() time.Time { return now }
	d.Set.Agencies[0].DispatchID = "AGY"
	d.Set.Agencies[0].Fleets[0].Try = 4
	p, err := d.Make(ctx, "BAY", "AMB", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.From != "2026-05-31" || p.To != "2026-08-08" || p.Weeks != 10 || p.TryWeeks != 4 || p.Trips != 211 || p.Gaps != 10 || p.MadeUp || p.Trend != 0 {
		t.Errorf("%+v", p)
	}
	for h, want := range map[int]float64{9: 1.5, 10: .5, 24 + 9: 1.5, 23: .5, 24: .25, 0: .29, 11: 0} { // midnight: a quarter hour each day but the first, and 40 minutes there
		if got := p.Hours[h].Busy; got != want && p.Method == "each hour by itself" {
			t.Errorf("hour %d: %v busy, want %v", h, got, want)
		}
		if got := p.Hours[h].Now; (h%24 >= 8 && h%24 < 20) != (got == 1) || got != 0 && got != 1 {
			t.Errorf("hour %d: %v on duty", h, got)
		}
	}
	jobs, _, _ := d.past["BAY"].of(&d.Set.Agencies[0].Fleets[0], sunday, now)
	raw := load.Count(jobs, sunday, 10, zone)
	if raw[9] != 1.5 || raw[10] != .5 || raw[23] != .5 || raw[24] != .25 || raw[0] < .29 || raw[0] > .2917 || raw[11] != 0 {
		t.Error(raw[:25])
	}
	if p.Now.WeekHours != 84 || p.Now.Emergencies != 28 || p.Now.Rides != 56 || p.Now.Waited != 0 || p.Now.Late != 56 { // the ride at half past nine waits an hour, the one at 23:30 until eight
		t.Errorf("%+v", p.Now)
	}
	var n *No
	if _, err := d.Stand(ctx, "BAY", "AMB", nil, false); !errors.As(err, &n) || n.Code != "too_little" { // no arrival is written down anywhere
		t.Error(err)
	}
	do(`UPDATE trips SET on_scene_at=enroute_at+interval '10 minutes', transporting_at=enroute_at+interval '15 minutes', arrived_at=enroute_at+interval '30 minutes' WHERE status='completed'`)
	do(`INSERT INTO trips (trip_id,agency_id,service_date,priority,level,origin_id,destination_id,pickup_at,miles_estimated_tenths,quote_cents,status,shift_id,assigned_by,confirmed_by,confirmed_at,enroute_at,on_scene_at,completed_at,created_at)
		SELECT trip_id||'b', agency_id, service_date, priority, level, 'H', 'B', pickup_at, 10, 100, status, shift_id, assigned_by, confirmed_by, confirmed_at+interval '4 hours', enroute_at+interval '4 hours', on_scene_at+interval '4 hours', completed_at+interval '4 hours', created_at+interval '4 hours' FROM trips WHERE priority='emergency' AND agency_id='AGY'`)
	d.Set.Agencies[0].Posts = []Post{{"LOT", "Parking lot", 31.05, -98}}
	s, err := d.Stand(ctx, "BAY", "AMB", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	// One ambulance is on duty from eight to eight. At nine a call comes from the base, at one from the hospital, seven miles away.
	// From the base it reaches the first only. The parking lot is in the middle, and from there it reaches both.
	if len(s.Spots) != 3 || s.Spots[2].Kind != "post" || s.Unknown != 0 || s.Real == nil || s.Real.Emergencies != 56 || s.Real.Reached != 0 || s.Real.Middle != 10 || s.Speed != stand.Assumed {
		t.Errorf("%+v %+v", s, s.Real)
	}
	if b := d.past["BAY"].duty[0].base; b == nil || b.Lat != 31 {
		t.Error("the base of a shift:", b)
	}
	if s.Now.Emergencies != 56 || s.Now.Reached != 28 || s.Now.NoneFree != 0 || s.Fill.Reached != 56 || len(s.Parts) != 2 || s.Parts[0].Calls != 140 || len(s.Parts[0].Places) != 1 || s.Parts[0].Places[0].ID != "LOT" || s.Parts[0].Places[0].Reached != 10000 || s.Parts[1].Calls != 0 || len(s.Parts[1].Places) != 0 {
		t.Errorf("%+v %+v %+v", s.Now, s.Fill, s.Parts)
	}
	short := *d.Set.Agencies[0].Fleets[0].Wait
	short.Reach = 8.2 // half a minute too short from the parking lot, but only with the time until they roll
	if s, err = d.Stand(ctx, "BAY", "AMB", &short, false); err != nil || s.Parts[0].Places[0].Reached != 5000 {
		t.Errorf("%v %+v", err, s.Parts)
	}
	before := asked
	if _, err := d.Make(ctx, "BAY", "ALS", nil, false); err != nil || asked != before {
		t.Error("it asked dispatch again", err)
	}
	if _, err := d.Make(ctx, "BAY", "ALS", nil, true); err != nil || asked == before {
		t.Error("it did not ask dispatch again", err)
	}
	// Only the ten weeks: the trip that began the evening before still counts, and a longer look back asks again.
	e := desk(t, srv.URL)
	e.Set.DispatchKey, e.Now, e.Set.Agencies[0].DispatchID = "a key", d.Now, "AGY"
	ten := d.Set.Agencies[0].Fleets[0].Rules
	ten.Weeks = 10
	if p, err := e.Make(ctx, "BAY", "AMB", &ten, false); err != nil || p.Weeks != 10 || p.Trips != 281 {
		t.Errorf("%v %+v", err, p)
	}
	ten.Weeks, before = 14, asked
	if p, err := e.Make(ctx, "BAY", "AMB", &ten, false); err != nil || p.Trips != 281 || asked == before {
		t.Errorf("%v %+v", err, p)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // a dispatch that mixes agencies up
		r.URL.Path = strings.Replace(r.URL.Path, "/AGY/", "/ELSE/", 1)
		real.ServeHTTP(w, r)
	}))
	defer other.Close()
	e.Set.Dispatch = other.URL
	if _, err := e.Make(ctx, "BAY", "AMB", &ten, true); err == nil {
		t.Error("the trips of another agency were taken")
	}
	broken = true
	if _, err := d.Make(ctx, "BAY", "ALS", nil, false); err != nil {
		t.Error("what was read an instant ago is still good:", err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := d.Make(ctx, "BAY", "ALS", nil, false); !errors.As(err, &n) || n.Status != 502 {
		t.Error(err)
	}
	broken = false
	do(`DELETE FROM trips WHERE service_date < '2026-06-20'`)
	if _, err := d.Make(ctx, "BAY", "AMB", nil, true); !errors.As(err, &n) || n.Code != "too_little" {
		t.Error(err)
	}
	d.Set.Agencies[0].DispatchID = "NOBODY"
	if _, err := d.Make(ctx, "BAY", "AMB", nil, true); !errors.As(err, &n) || n.Status != 502 {
		t.Error(err)
	}
}

func TestFewKinds(t *testing.T) {
	busy := make([]float64, 168)
	for h := range busy {
		busy[h] = 1 + float64(h%24)/8
	}
	r := Rules{Starts: []int{0, 3, 6, 9, 12, 15, 18, 21}, Long: []int{8, 10, 12}, Least: 1, Wait: 5, Ready: 30}
	last := 0.0
	for _, r.Kinds = range []int{30, 6, 4, 3, 2} {
		c, err := draw(busy, 10, r)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Rows) > r.Kinds || c.Paid < last || last == 0 && c.Paid > c.Fewest*1.02 {
			t.Errorf("%d kinds: %d, %v paid hours, %v before", r.Kinds, len(c.Rows), c.Paid, last)
		}
		last = c.Paid
	}
	if r.Kinds = 1; true { // one kind of eight to twelve hours cannot cover a day
		if c, err := draw(busy, 10, r); err != nil || len(c.Rows) != 2 {
			t.Error(err, c)
		}
	}
	if (cover.Shift{Start: 167, Long: 2}).Covers(1) || !(cover.Shift{Start: 167, Long: 2}).Covers(0) {
		t.Error("over the end of the week")
	}
}

func scratch(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("set TEST_DATABASE_URL to a PostgreSQL server")
	}
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("staffing_test_%d", time.Now().UnixNano())
	undo := "DROP DATABASE " + name + " WITH (FORCE)"
	var no *pgconn.PgError
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err == nil {
		cfg.ConnConfig.Database = name
	} else if errors.As(err, &no) && no.Code == "42501" {
		t.Skip("this user may not make databases")
	} else {
		t.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); admin.Exec(ctx, undo); admin.Close(ctx) })
	return db
}
