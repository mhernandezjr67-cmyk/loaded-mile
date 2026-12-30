package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/charting/sample"
	"loadedmile/charting/setup"
)

func init() { pinRounds = 1000 } // the real number would make the tests slow

type rig struct {
	t   *testing.T
	dir string
	st  *Store
	s   *Server
	url string
}

func start(t *testing.T) *rig {
	g := &rig{t: t, dir: t.TempDir()}
	g.open()
	t.Cleanup(func() { g.st.Close() })
	return g
}

func (g *rig) open() {
	f, err := setup.Read(sample.Setup)
	if err != nil {
		g.t.Fatal(err)
	}
	if g.st, err = Open(g.dir, f); err != nil {
		g.t.Fatal(err)
	}
	web := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}, "sw.js": {Data: []byte("__VERSION__ __FILES__")}, "chart.wasm": {Data: []byte("x")}, "wasm_exec.js": {Data: []byte("x")}}
	if g.s, err = New(g.st, f, web); err != nil {
		g.t.Fatal(err)
	}
	h := httptest.NewServer(g.s.Handler())
	g.t.Cleanup(h.Close)
	g.url = h.URL
}

func (g *rig) call(method, path, token string, body any) (int, map[string]any) {
	g.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, g.url+path, bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		g.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	m := map[string]any{}
	json.Unmarshal(raw, &m)
	m["_raw"] = string(raw)
	return res.StatusCode, m
}

func (g *rig) signIn(user, pin string) string {
	g.t.Helper()
	code, m := g.call("POST", "/api/v1/sign-in", "", map[string]string{"user_id": user, "pin": pin, "device_id": "dev-" + user})
	if code != 200 {
		g.t.Fatalf("sign in %s: %d %v", user, code, m)
	}
	return m["token"].(string)
}

func (g *rig) push(token string, events ...chart.Event) []Result {
	g.t.Helper()
	code, m := g.call("POST", "/api/v1/sync", token, map[string]any{"device_time": time.Now().Format(time.RFC3339), "events": events})
	if code != 200 {
		g.t.Fatalf("sync: %d %v", code, m)
	}
	var out struct{ Results []Result }
	json.Unmarshal([]byte(m["_raw"].(string)), &out)
	return out.Results
}

func ev(n int, user, kind string, changes ...chart.Change) chart.Event {
	return chart.Event{EventID: fmt.Sprintf("%08x-0000-4000-8000-000000000000", n), AgencyID: "BAY", TripID: "261230-AAA111", DeviceID: "dev", UserID: user, Kind: kind, MadeAt: "2026-12-30T10:00:00-06:00", Changes: changes}
}

func TestSendingTwiceStoresOnce(t *testing.T) {
	g := start(t)
	tok := g.signIn("BAY-101", "246810")
	e := ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Smith"})
	if r := g.push(tok, e); r[0].Status != "stored" {
		t.Fatal(r)
	}
	// The answer was lost on the way back, so the tablet sends it again.
	if r := g.push(tok, e, e); r[0].Status != "already_stored" || r[1].Status != "already_stored" {
		t.Fatal(r)
	}
	rec, _, _ := g.st.Records("BAY", e.TripID, 0, 100)
	if len(rec) != 1 || rec[0].UserName != "Jude Okafor" {
		t.Fatalf("%+v", rec)
	}
}

func TestBadEntriesAreKeptAsideAndDoNotBlockGoodOnes(t *testing.T) {
	g := start(t)
	tok := g.signIn("BAY-101", "246810")
	good := ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Smith"})
	reused := ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Jones"})
	bad := ev(2, "BAY-101", "edit", chart.Change{Path: "patient/nothing", Value: "x"})
	other := ev(3, "BAY-102", "edit", chart.Change{Path: "patient/last_name", Value: "x"})
	away := ev(4, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "x"})
	away.AgencyID = "CFA"
	last := ev(5, "BAY-101", "edit", chart.Change{Path: "patient/first_name", Value: "Ann"})
	r := g.push(tok, good, reused, bad, other, away, last)
	want := []string{"stored", "refused", "refused", "refused", "refused", "stored"}
	for i := range want {
		if r[i].Status != want[i] {
			t.Errorf("%d: %+v", i, r[i])
		}
	}
	g.push(tok, bad)
	_, m := g.call("GET", "/api/v1/agencies/BAY/refused", tok, nil)
	if n := len(m["refused"].([]any)); n != 4 || !strings.Contains(m["_raw"].(string), "Jones") {
		t.Fatalf("every refused entry must be kept once, got %d", n)
	}
	st, _ := g.st.Chart("BAY", good.TripID)
	if st.Str("patient/last_name") != "Smith" || st.Str("patient/first_name") != "Ann" {
		t.Fatalf("%v", st.Values)
	}
	unknown := `{"events":[{"event_id":"00000009-0000-4000-8000-000000000000","agency_id":"BAY","trip_id":"261230-AAA111","device_id":"d","user_id":"BAY-101","kind":"edit","made_at":"2026-12-30T10:00:00-06:00","changes":[{"path":"patient/last_name","value":"x"}],"new_thing":1}]}`
	req, _ := http.NewRequest("POST", g.url+"/api/v1/sync", strings.NewReader(unknown))
	req.Header.Set("Authorization", "Bearer "+tok)
	res, _ := http.DefaultClient.Do(req)
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), "new_thing") || !strings.Contains(string(b), "refused") {
		t.Fatalf("a part this server does not know must not vanish: %s", b)
	}
}

func TestDatabaseRefusesToChangeOrDeleteEntries(t *testing.T) {
	g := start(t)
	g.push(g.signIn("BAY-101", "246810"), ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Smith"}))
	for _, q := range []string{"UPDATE events SET body='x'", "DELETE FROM events", "INSERT OR REPLACE INTO events SELECT seq, agency_id, trip_id, event_id, kind, user_id, 'X', synced_by, received_at, clock_offset_ms, body FROM events"} {
		if _, err := g.st.db.Exec(q); err == nil {
			t.Errorf("%s worked", q)
		}
	}
	if rec, _, _ := g.st.Records("BAY", "261230-AAA111", 0, 10); len(rec) != 1 || rec[0].UserName != "Jude Okafor" {
		t.Fatalf("%+v", rec)
	}
}

func TestEverythingIsStillThereAfterARestart(t *testing.T) {
	g := start(t)
	tok := g.signIn("BAY-101", "246810")
	g.push(tok, ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Smith"}))
	g.st.Close()
	g.open()
	if r := g.push(tok, ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Smith"})); r[0].Status != "already_stored" {
		t.Fatal(r)
	}
}

func TestManyTabletsAtOnce(t *testing.T) {
	g := start(t)
	a, b := g.signIn("BAY-101", "246810"), g.signIn("BAY-102", "246810")
	var wg sync.WaitGroup
	for n := range 40 {
		user, tok := "BAY-101", a
		if n%2 == 1 {
			user, tok = "BAY-102", b
		}
		wg.Go(func() {
			for k := range 5 {
				g.push(tok, ev(n*100+k+1, user, "edit", chart.Change{Path: fmt.Sprintf("vitals/item%02d%d/hr", n, k), Value: 80.0}))
			}
		})
	}
	wg.Wait()
	st, _ := g.st.Chart("BAY", "261230-AAA111")
	if len(st.Items["vitals"]) != 200 || len(st.Conflicts) != 0 {
		t.Fatalf("%d sets of vital signs, %d conflicts", len(st.Items["vitals"]), len(st.Conflicts))
	}
}

func TestLateEntryAfterClosingIsKeptAndHoldsTheExport(t *testing.T) {
	g := start(t)
	tok := g.signIn("BAY-101", "246810")
	c := sample.Charts()[0]
	g.push(tok, c.Events...)
	path := "/api/v1/agencies/BAY/trips/" + c.Trip
	if code, m := g.call("GET", path+"/nemsis", tok, nil); code != 200 || !strings.Contains(m["_raw"].(string), "<EMSDataSet") {
		t.Fatal(code, m)
	}
	late := ev(77, "BAY-102", "edit", chart.Change{Path: "patient/last_name", Value: "Other"})
	late.TripID = c.Trip
	g.push(g.signIn("BAY-102", "246810"), late)
	_, m := g.call("GET", path, tok, nil)
	if m["patient"].(map[string]any)["last_name"] != "Hargrove" || !strings.Contains(m["_raw"].(string), `"late_entries_waiting"`) {
		t.Fatalf("%v", m["patient"])
	}
	if code, _ := g.call("GET", path+"/nemsis", tok, nil); code != 409 {
		t.Fatal("export should wait for a decision", code)
	}
	am := ev(78, "BAY-101", "amend")
	am.TripID, am.Reason, am.Settles = c.Trip, "Typed on the wrong chart", []string{late.EventID}
	g.push(tok, am)
	if code, _ := g.call("GET", path+"/nemsis", tok, nil); code != 200 {
		t.Fatal("export should work once decided", code)
	}
}

func TestWhoCanSeeWhat(t *testing.T) {
	g := start(t)
	bay, cfa, bill := g.signIn("BAY-101", "246810"), g.signIn("CFA-201", "246810"), g.signIn("BILL-1", "135791")
	g.push(bay, sample.Charts()[0].Events...)
	g.push(bay, ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Smith"}))
	for _, x := range []struct {
		who, token, path string
		want             int
	}{
		{"nobody", "", "/api/v1/agencies/BAY/trips", 401},
		{"made-up token", "abc", "/api/v1/agencies/BAY/trips", 401},
		{"another agency", cfa, "/api/v1/agencies/BAY/trips", 403},
		{"another agency", cfa, "/api/v1/agencies/BAY/trips/261228-SMPLA1", 403},
		{"another agency", cfa, "/api/v1/agencies/CFA/trips/261228-SMPLA1", 404},
		{"crew", bay, "/api/v1/agencies/BAY/trips/261230-AAA111", 200},
		{"billing, open chart", bill, "/api/v1/agencies/BAY/trips/261230-AAA111", 404},
		{"billing, open chart history", bill, "/api/v1/agencies/BAY/trips/261230-AAA111/history", 404},
		{"billing, finished chart", bill, "/api/v1/agencies/BAY/trips/261228-SMPLA1", 200},
	} {
		if code, m := g.call("GET", x.path, x.token, nil); code != x.want {
			t.Errorf("%s %s: got %d, want %d (%v)", x.who, x.path, code, x.want, m)
		}
	}
	if code, _ := g.call("POST", "/api/v1/sync", bill, map[string]any{}); code != 403 {
		t.Error("billing must not write to charts")
	}
	if code, _ := g.call("POST", "/api/v1/sync", cfa, map[string]any{"pull": []any{map[string]any{"agency_id": "BAY", "trip_id": "261228-SMPLA1"}}}); code != 403 {
		t.Error("another agency must not pull a chart")
	}
	_, m := g.call("GET", "/api/v1/agencies/BAY/trips", bill, nil)
	if n := len(m["trips"].([]any)); n != 1 || strings.Contains(m["_raw"].(string), "Hargrove") {
		t.Errorf("billing should list one finished trip without the full name: %v", m["_raw"])
	}
	for status, want := range map[string]int{"open": 1, "finished": 1, "": 2} {
		if _, m := g.call("GET", "/api/v1/agencies/BAY/trips?status="+status, bay, nil); len(m["trips"].([]any)) != want {
			t.Errorf("status %q: %v", status, m["_raw"])
		}
	}
	g.call("POST", "/api/v1/sign-out", bay, nil)
	if code, _ := g.call("GET", "/api/v1/agencies/BAY/trips", bay, nil); code != 401 {
		t.Error("signing out must end the session")
	}
}

func TestPINTriesAreLimitedAndSessionsEnd(t *testing.T) {
	g := start(t)
	tok := g.signIn("BAY-102", "246810")
	for range 5 {
		if code, _ := g.call("POST", "/api/v1/sign-in", "", map[string]string{"user_id": "BAY-101", "pin": "000000", "device_id": "d"}); code != 401 {
			t.Fatal(code)
		}
	}
	if code, _ := g.call("POST", "/api/v1/sign-in", "", map[string]string{"user_id": "BAY-101", "pin": "246810", "device_id": "d"}); code != 429 {
		t.Fatal(code)
	}
	g.st.Now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	if code, _ := g.call("GET", "/api/v1/agencies/BAY/trips", tok, nil); code != 401 {
		t.Fatal("old sessions must end", code)
	}
}

func TestTwoChartsForOneRunAreShownTogether(t *testing.T) {
	g := start(t)
	tok := g.signIn("BAY-101", "246810")
	a := ev(1, "BAY-101", "edit", chart.Change{Path: "trip/run_number", Value: "26-1"}, chart.Change{Path: "trip/service_date", Value: "2026-12-30"})
	b := ev(2, "BAY-101", "edit", a.Changes...)
	b.TripID = "261230-BBB222"
	g.push(tok, a, b)
	_, m := g.call("GET", "/api/v1/agencies/BAY/trips?from=2026-12-30&to=2026-12-30&status=open", tok, nil)
	l := m["trips"].([]any)
	if len(l) != 2 || l[0].(map[string]any)["same_run_as"].([]any)[0] != "261230-BBB222" {
		t.Fatal(m["_raw"])
	}
}

func TestCheckNeverClaimsAPassItDidNotMake(t *testing.T) {
	g := start(t)
	tok := g.signIn("BAY-101", "246810")
	c := sample.Charts()[0]
	g.push(tok, c.Events...)
	for _, cmd := range [][]string{nil, {"false"}, {"no-such-program"}, {"echo", "[]"}} {
		g.s.CheckCommand = cmd
		_, m := g.call("GET", "/api/v1/agencies/BAY/trips/"+c.Trip+"/nemsis/check", tok, nil)
		if m["checked"] != false || m["passed"] != nil {
			t.Errorf("%v: %v", cmd, m["_raw"])
		}
	}
}

func TestTripListStaysQuickWithManyFinishedCharts(t *testing.T) {
	g := start(t)
	p := &Person{UserID: "BAY-101", Name: "Jude Okafor", Role: "crew", AgencyIDs: []string{"BAY"}}
	base := sample.Charts()[0].Events
	var raw []json.RawMessage
	n := 0
	for trip := range 1500 {
		ids := map[string]string{}
		for _, e := range base {
			n++
			ids[e.EventID] = fmt.Sprintf("%08x-1111-4000-8000-000000000000", n)
			e.EventID, e.TripID = ids[e.EventID], fmt.Sprintf("BULK-%05d", trip)
			if e.Kind == "close" {
				e.Includes = append([]string{}, e.Includes...)
				for i := range e.Includes {
					e.Includes[i] = ids[e.Includes[i]]
				}
			}
			b, _ := json.Marshal(e)
			raw = append(raw, b)
		}
	}
	if _, err := g.st.Add(p, raw, 0); err != nil {
		t.Fatal(err)
	}
	tok := g.signIn("BAY-101", "246810")
	g.push(tok, ev(1, "BAY-101", "edit", chart.Change{Path: "patient/last_name", Value: "Smith"}))
	at := time.Now()
	_, m := g.call("GET", "/api/v1/agencies/BAY/trips?status=open", tok, nil)
	if took := time.Since(at); len(m["trips"].([]any)) != 1 || took > 2*time.Second {
		t.Fatalf("%d open trips in %s", len(m["trips"].([]any)), took)
	} else {
		t.Logf("one open trip found among 1500 finished in %s", took)
	}
}
