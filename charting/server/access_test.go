package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// desk stands in for the shared sign-in part.
type desk struct {
	mu    sync.Mutex
	down  bool
	out   map[string]any // user_id: nil when only the job is gone, a time when removed
	asked []string
	seen  []map[string]any
}

func (d *desk) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var in map[string]any
	json.NewDecoder(r.Body).Decode(&in)
	if d.down || r.Header.Get("Authorization") != "Bearer k" {
		w.WriteHeader(503)
		return
	}
	id := in["user_id"].(string)
	if r.URL.Path == "/v1/seen" {
		d.seen = append(d.seen, in)
		json.NewEncoder(w).Encode(map[string]bool{"written": true})
		return
	}
	d.asked = append(d.asked, id+" "+in["permission"].(string)+" "+in["agency_id"].(string))
	at, gone := d.out[id]
	json.NewEncoder(w).Encode(map[string]any{"allowed": !gone && id != "BILL-1", "emergency": "", "ended_at": at})
}

func (d *desk) set(f func()) { d.mu.Lock(); defer d.mu.Unlock(); f() }

func withDesk(t *testing.T) (*rig, *desk, *time.Time) {
	g, d := start(t), &desk{out: map[string]any{}}
	h := httptest.NewServer(d)
	t.Cleanup(h.Close)
	g.s.Access = &Access{URL: h.URL, Key: "k", HTTP: h.Client()}
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	g.st.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	return g, d, &now
}

func (g *rig) pin(user, pin string) (int, map[string]any) {
	return g.call("POST", "/api/v1/sign-in", "", map[string]any{"user_id": user, "pin": pin, "device_id": "tab-1"})
}

func entry(id, made string) map[string]any {
	return map[string]any{"event_id": id + "-0000-4000-8000-000000000000", "agency_id": "BAY", "trip_id": "T-1", "device_id": "tab-1", "user_id": "BAY-101", "kind": "edit", "made_at": made,
		"changes": []any{map[string]any{"path": "trip/run_number", "value": id}}}
}

func (g *rig) hand(token, clock string, events ...any) (int, map[string]any) {
	return g.call("POST", "/api/v1/sync", token, map[string]any{"device_time": clock, "events": events, "pull": []any{map[string]any{"agency_id": "BAY", "trip_id": "T-1", "after": 0}}})
}

func code(b map[string]any) string {
	e, _ := b["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func result(t *testing.T, b map[string]any, i int) string {
	t.Helper()
	r, _ := b["results"].([]any)
	if len(r) <= i {
		t.Fatalf("no result %d in %v", i, b)
	}
	m := r[i].(map[string]any)
	why, _ := m["reason"].(string)
	return m["status"].(string) + " " + why
}

func TestRemovedPersonIsOutButTheirChartingArrives(t *testing.T) {
	g, d, now := withDesk(t)
	_, b := g.pin("BAY-101", "246810")
	tok, _ := b["token"].(string)
	if tok == "" {
		t.Fatal(b)
	}
	if s, b := g.hand(tok, "2026-12-30T18:00:00Z", entry("00000001", "2026-12-30T11:59:00-06:00")); s != 200 || b["ended"] != false || len(b["records"].([]any)) != 1 {
		t.Fatal(s, b)
	}
	if len(d.asked) != 1 || d.asked[0] != "BAY-101 dispatch.step BAY" {
		t.Fatal("asked", d.asked)
	}

	d.set(func() { d.out["BAY-101"] = "2026-12-30T18:10:00Z" })
	*now = now.Add(59 * time.Second)
	if s, _ := g.call("GET", "/api/v1/agencies/BAY/trips", tok, nil); s != 200 {
		t.Error("the last answer holds for a minute:", s)
	}
	*now = time.Date(2026, 12, 30, 19, 0, 0, 0, time.UTC)
	for _, p := range []string{"trips", "trips/T-1", "trips/T-1/history", "trips/T-1/nemsis", "trips/T-1/nemsis/check", "refused"} {
		if s, b := g.call("GET", "/api/v1/agencies/BAY/"+p, tok, nil); s != 401 || code(b) != "not_allowed" {
			t.Error(p, "stays open to someone who was removed:", s, b)
		}
	}
	if s, b := g.pin("BAY-101", "246810"); s != 401 || code(b) != "not_allowed" {
		t.Error("their PIN still works:", s, b)
	}
	if s, b := g.pin("BAY-101", "000000"); s != 401 || code(b) != "wrong" {
		t.Error("a wrong PIN learns that they were removed:", s, b)
	}
	// The tablet's clock is ten minutes fast.
	s, b := g.hand(tok, "2026-12-30T19:10:00Z", entry("00000002", "2026-12-30T18:19:59Z"), entry("00000003", "2026-12-30T18:20:01Z"))
	if s != 200 || b["ended"] != true || len(b["records"].([]any)) != 0 {
		t.Fatal(s, b)
	}
	if result(t, b, 0) != "stored " || !strings.HasPrefix(result(t, b, 1), "refused it was made after") {
		t.Error(b["results"])
	}
	if list, err := g.st.Refused("BAY"); err != nil || len(list) != 1 {
		t.Error("the later entry is not kept aside:", list, err)
	}
	*now = time.Date(2027, 1, 6, 18, 10, 0, 0, time.UTC)
	if _, b := g.hand(tok, "2027-01-06T18:10:00Z", entry("00000004", "2026-12-30T18:00:00Z")); result(t, b, 0) != "stored " {
		t.Error("seven days are not over:", b)
	}
	*now = now.Add(time.Second)
	if _, b := g.hand(tok, "2027-01-06T18:10:01Z", entry("00000005", "2026-12-30T18:00:00Z")); !strings.HasPrefix(result(t, b, 0), "refused it arrived more than 7 days") {
		t.Error("after seven days:", b)
	}
	if s, _ := g.call("POST", "/api/v1/sign-out", tok, map[string]any{}); s != 200 {
		t.Error("signing out must always work:", s)
	}
}

func TestJobTakenAway(t *testing.T) {
	g, d, now := withDesk(t)
	_, b := g.pin("BAY-101", "246810")
	tok := b["token"].(string)
	d.set(func() { d.out["BAY-101"] = nil })
	*now = now.Add(time.Minute)
	if s, b := g.hand(tok, "2026-12-30T18:01:00Z", entry("00000001", "2026-12-30T17:00:00Z")); s != 401 || code(b) != "not_allowed" {
		t.Error("entries must wait on the tablet:", s, b)
	}
	d.set(func() { delete(d.out, "BAY-101") })
	*now = now.Add(time.Minute)
	if s, b := g.hand(tok, "2026-12-30T18:02:00Z", entry("00000001", "2026-12-30T17:00:00Z")); s != 200 || result(t, b, 0) != "stored " {
		t.Error("back again:", s, b)
	}
}

func TestSignInPartDoesNotAnswer(t *testing.T) {
	g, d, now := withDesk(t)
	d.set(func() { d.down = true })
	if s, b := g.pin("BAY-102", "246810"); s != 503 || code(b) != "no_answer" {
		t.Error("someone it never let in:", s, b)
	}
	d.set(func() { d.down = false })
	_, b := g.pin("BAY-101", "246810")
	tok := b["token"].(string)
	g.pin("BAY-102", "246810")
	d.set(func() { d.out["BAY-102"] = "2026-12-30T18:00:00Z" })
	*now = now.Add(time.Minute)
	g.pin("BAY-102", "246810")
	d.set(func() { d.down = true })
	// The server also starts again, so only what is on disk is left.
	old := g.s.Access
	g.st.Close()
	clock := g.st.Now
	g.open()
	g.s.Access, g.st.Now = old, clock
	*now = now.Add(time.Hour)
	if s, _ := g.call("GET", "/api/v1/agencies/BAY/trips", tok, nil); s != 200 {
		t.Error("a crew it let in before must keep working:", s)
	}
	if s, _ := g.pin("BAY-101", "246810"); s != 200 {
		t.Error("and may sign in again:", s)
	}
	if s, b := g.pin("BAY-102", "246810"); s != 401 || code(b) != "not_allowed" {
		t.Error("someone removed must stay out:", s, b)
	}
}

func TestSignedInBeforeAccessWasUsed(t *testing.T) {
	g, d, now := withDesk(t)
	a := g.s.Access
	g.s.Access = nil
	_, b := g.pin("BAY-101", "246810")
	g.s.Access = a
	d.set(func() { d.down = true })
	if s, b := g.call("GET", "/api/v1/agencies/BAY/trips", b["token"].(string), nil); s != 200 {
		t.Error(s, b)
	}
	*now = now.Add(31 * 24 * time.Hour)
	if s, b := g.pin("BAY-101", "246810"); s != 503 {
		t.Error("a session that ended says nothing about today:", s, b)
	}
}

func TestOfficeSignIn(t *testing.T) {
	g, d, now := withDesk(t)
	s, b := g.pin("BILL-1", "135791")
	if s != 200 || d.asked[0] != "BILL-1 bills.look BAY" {
		t.Fatal("programs read with this, and access does not know them:", s, b, d.asked)
	}
	d.set(func() { d.out["BILL-1"] = "2026-12-30T18:00:00Z" })
	*now = now.Add(time.Minute)
	if s, _ := g.call("GET", "/api/v1/agencies/BAY/trips", b["token"].(string), nil); s != 401 {
		t.Error("removed:", s)
	}
}

func TestWhoReadChartsReachesTheLog(t *testing.T) {
	g, d, now := withDesk(t)
	_, b := g.pin("BAY-101", "246810")
	tok := b["token"].(string)
	g.hand(tok, "2026-12-30T18:00:00Z", entry("00000001", "2026-12-30T17:00:00Z"))
	g.call("GET", "/api/v1/agencies/BAY/trips/T-1", tok, nil)
	d.set(func() { d.down = true })
	if g.s.TellAccess(t.Context()) == nil {
		t.Error("a failure must be told")
	}
	d.set(func() { d.down = false })
	for range 2 {
		if err := g.s.TellAccess(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	*now = now.Add(20 * time.Second)
	g.call("GET", "/api/v1/agencies/BAY/trips/T-1/history", tok, nil)
	*now = now.Add(time.Hour)
	g.s.TellAccess(t.Context())
	want := []string{"Opened the chart on a tablet", "Read the chart", "Read the chart and its changes, at 2026-12-30 18:00 UTC"}
	if len(d.seen) != len(want) {
		t.Fatal(d.seen)
	}
	for i, w := range want {
		if s := d.seen[i]; s["what"] != w || s["user_id"] != "BAY-101" || s["agency_id"] != "BAY" || s["trip_ids"].([]any)[0] != "T-1" {
			t.Errorf("look %d: %v, want %q", i, s, w)
		}
	}
}
