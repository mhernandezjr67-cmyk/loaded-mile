package server_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/hours/server"
	"loadedmile/state/pass"
)

type j = map[string]any

type rig struct {
	*testing.T
	s   *server.Server
	web *httptest.Server
	now time.Time
}

// start is an agency on Friday, 19 June 2026, at noon. Its two-week period began on 7 June.
func start(t *testing.T) *rig {
	r := &rig{T: t, s: open(t), now: time.Date(2026, 6, 19, 17, 0, 0, 0, time.UTC)}
	r.s.Now = func() time.Time { return r.now }
	r.ok(r.s.AddAgency(t.Context(), "A", "Agency A", ""))
	r.ok(r.s.AddAgency(t.Context(), "B", "Agency B", "America/Los_Angeles"))
	r.web = httptest.NewServer(r.s.Handler())
	t.Cleanup(r.web.Close)
	set := server.Usual()
	set.Sleep = true
	r.ok(r.s.SaveSettings(t.Context(), "A", "HR", 0, set))
	for _, id := range []string{"P1", "P2"} {
		r.want("POST", "/people", j{"staff_id": id, "name": "Name " + id, "active": true}, 200, "")
		r.want("POST", "/people/"+id+"/rates", j{"kind": "ambulance", "from_date": "2026-01-01", "cents": 2000}, 200, "")
	}
	return r
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) want(method, path string, in any, status int, word string) j {
	r.Helper()
	b, _ := json.Marshal(in)
	if in == nil {
		b = nil
	}
	q, _ := http.NewRequest(method, r.web.URL+"/api/agencies/A"+path, bytes.NewReader(b))
	res, err := http.DefaultClient.Do(q)
	r.ok(err)
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != status || !strings.Contains(string(out), word) {
		r.Fatalf("%s %s: %d %.600s, wanted %d with %q", method, path, res.StatusCode, out, status, word)
	}
	v := j{}
	json.Unmarshal(out, &v) //nolint:errcheck // a file is not JSON
	return v
}

func (r *rig) at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", "2026-"+s, r.s.Zone)
	r.ok(err)
	return t
}

func (r *rig) work(who, from, to string) string {
	r.Helper()
	return r.want("POST", "/duties", j{"staff_id": who, "from": r.at(from), "to": r.at(to), "why": "Paper sheet"}, 200, "")["duty_id"].(string)
}

func (r *rig) slip(day, who string) j {
	r.Helper()
	for _, x := range r.want("GET", "/periods/"+day, nil, 200, "")["slips"].([]any) {
		if x.(j)["staff_id"] == who {
			return x.(j)
		}
	}
	r.Fatalf("no slip for %s", who)
	return nil
}

func TestAPeriodAndAChangeAfterIt(t *testing.T) {
	r := start(t)
	// The period of 24 May to 6 June: 44 hours in the first week, 12 in the second.
	r.work("P1", "05-25 07:00", "05-25 19:00")
	r.work("P1", "05-26 07:00", "05-26 19:00")
	r.work("P1", "05-27 07:00", "05-27 19:00")
	last := r.work("P1", "05-28 07:00", "05-28 15:00")
	r.work("P1", "06-01 07:00", "06-01 19:00")
	// 56 hours at $20, and 4 at half of it.
	sl := r.slip("2026-05-24", "P1")
	if sl["cents"].(float64) != 112000+4000 || sl["overtime_minutes"].(float64) != 240 {
		t.Fatalf("%v", sl)
	}
	r.want("POST", "/periods/2026-06-07/approve", j{"cents": 0}, 409, "not_over")
	r.want("GET", "/periods/2026-05-24?as=csv", nil, 409, "not_approved")
	r.want("POST", "/periods/2026-05-24/approve", j{"cents": 115999}, 409, "changed")
	r.want("POST", "/periods/2026-05-24/approve", j{"cents": 116000}, 200, "")
	r.want("POST", "/periods/2026-05-24/approve", j{"cents": 116000}, 409, "approved")
	r.want("GET", "/periods/2026-05-24?as=csv", nil, 200, "2026-05-24,2026-06-06,,P1,Name P1,OVERTIME,week of May 24,4.00,10.00,40.00")

	// Afterward it turns out that they stayed two hours longer: $40 and $20 for overtime.
	r.want("PUT", "/duties/"+last, j{"from": r.at("05-28 07:00"), "to": r.at("05-28 17:00"), "why": ""}, 400, "no_why")
	r.want("PUT", "/duties/"+last, j{"from": r.at("05-28 07:00"), "to": r.at("05-28 17:00"), "why": "Trip record"}, 200, "")
	if sl := r.slip("2026-05-24", "P1"); sl["cents"].(float64) != 116000 {
		t.Fatal("an approved period changed", sl)
	}
	r.work("P1", "06-08 07:00", "06-08 17:00")
	sl = r.slip("2026-06-07", "P1")
	if sl["cents"].(float64) != 20000+6000 || !strings.Contains(marshal(sl), `"code":"correction"`) {
		t.Fatalf("%v", sl)
	}
	// Paid with the next one, and only once.
	r.now = r.at("06-22 09:00")
	r.want("POST", "/periods/2026-06-07/approve", j{"cents": 26000}, 200, "")
	r.work("P1", "06-21 07:00", "06-21 08:00")
	if sl = r.slip("2026-06-21", "P1"); sl["cents"].(float64) != 2000 {
		t.Fatalf("the correction came twice: %v", sl)
	}
	// Too much was approved: it is said, and nothing is taken off.
	r.want("PUT", "/duties/"+last, j{"from": r.at("05-28 07:00"), "to": r.at("05-28 16:00"), "why": "One hour less"}, 200, "")
	if sl = r.slip("2026-06-21", "P1"); sl["cents"].(float64) != 2000 || !strings.Contains(marshal(sl), "$30.00 too much") {
		t.Fatalf("%v", sl)
	}
	if n := len(r.want("GET", "/duties/"+last+"/changes", nil, 200, "Trip record")["changes"].([]any)); n != 3 {
		t.Fatal(n)
	}
	if h := r.want("GET", "/staff-hours?from=2026-01-01&to=2026-12-31", nil, 200, ""); marshal(h["staff"]) != `[{"minutes":3960,"staff_id":"P1","wages_cents":142000}]` {
		t.Fatal(marshal(h))
	}
	for _, q := range []string{`UPDATE hours.periods SET approved_by='x'`, `DELETE FROM hours.fixes`, `DELETE FROM hours.rates`, `TRUNCATE hours.periods`} {
		if _, err := r.s.DB.Exec(t.Context(), q); err == nil {
			t.Errorf("%s went through", q)
		}
	}
}

func marshal(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestOtherPay(t *testing.T) {
	r := start(t)
	for _, d := range []string{"05-25", "05-26", "05-27", "05-28"} {
		r.work("P1", d+" 07:00", d+" 18:30") // 46 hours
	}
	r.work("P1", "06-01 07:00", "06-01 17:00")
	add := func(in j, status int, word string) {
		t.Helper()
		in["staff_id"], in["on_date"] = "P1", "2026-06-02"
		r.want("POST", "/others", in, status, word)
	}
	add(j{"kind": "leave", "minutes": 480}, 200, "") // $160, and no overtime
	add(j{"kind": "gift", "cents": 5000}, 200, "")
	add(j{"kind": "expense", "cents": 1200}, 200, "")
	add(j{"kind": "deduction", "cents": 1000}, 400, "no_consent")
	add(j{"kind": "deduction", "cents": 1000, "note": "Uniform, signed 2026-05-30"}, 200, "")
	add(j{"kind": "tips", "cents": 1000}, 400, "bad_kind")
	// $92 for the two weeks: $46 belongs to the week of 46 hours, $1 for each. Half of it
	// for 6 hours is $3.
	add(j{"kind": "bonus", "cents": 9200, "from_date": "2026-05-24", "to_date": "2026-06-06", "note": "No sick day"}, 200, "")
	sl := r.slip("2026-05-24", "P1")
	want := 56*2000 + 6*1000 + 16000 + 5000 + 1200 - 1000 + 9200 + 300
	if sl["cents"].(float64) != float64(want) {
		t.Fatalf("%v, wanted %d: %s", sl["cents"], want, marshal(sl["lines"]))
	}
	var id string
	for _, o := range r.want("GET", "/others?from=2026-06-01&to=2026-06-30", nil, 200, "")["others"].([]any) {
		if o.(j)["kind"] == "gift" {
			id = o.(j)["other_id"].(string)
		}
	}
	r.want("POST", "/others/"+id+"/undo", nil, 200, "")
	if sl := r.slip("2026-05-24", "P1"); sl["cents"].(float64) != float64(want-5000) {
		t.Fatal(sl["cents"])
	}
}

// Everything that can be wrong with a day, and the ways out of it.
func TestWhatHasToBeFixed(t *testing.T) {
	r := start(t)
	ctx := t.Context()
	day := func(d, shift, from, to string, who ...string) {
		r.ok(r.s.TakeShifts(ctx, "A", "2026-"+d, []server.Unit{server.MakeUnit(shift, "Medic 1", "2026-"+d, r.at(d+" "+from), r.at(d+" "+to), who)}))
	}
	clock := func(who, shift string, in time.Time, out *time.Time) {
		r.ok(r.s.TakeTimes(ctx, []server.Clocked{{AgencyID: "A", StaffID: who, ShiftID: shift, In: in, Out: out}}, nil))
	}
	when := func(s string) *time.Time { x := r.at(s); return &x }
	issues := func() string {
		s := ""
		for _, i := range r.want("GET", "/fix", nil, 200, "")["issues"].([]any) {
			s += i.(j)["code"].(string) + ":" + i.(j)["staff_id"].(string) + " "
		}
		return strings.TrimSpace(s)
	}
	day("06-15", "S1", "07:00", "19:00", "P1", "P2")
	clock("P1", "S1", r.at("06-15 06:58"), nil)
	if got := issues(); got != "open:P1 missed:P2" {
		t.Fatal(got)
	}
	r.want("POST", "/periods/2026-06-07/approve", j{"cents": 0}, 409, "not_over")
	r.now = r.at("06-21 09:00")
	r.want("POST", "/periods/2026-06-07/approve", j{"cents": 0}, 409, "2 things")
	id := "DTY-S1-P1"
	r.want("POST", "/duties/"+id+"/okay", j{"code": "open"}, 400, "bad_code")
	r.want("PUT", "/duties/"+id, j{"from": r.at("06-15 06:58"), "to": r.at("06-15 19:05"), "why": "Asked their partner"}, 200, "")
	r.want("POST", "/shifts/S1/not-worked", j{"staff_id": "P2"}, 200, "")
	if got := issues(); got != "" {
		t.Fatal(got)
	}
	// The dead phone comes back with another time.
	clock("P1", "S1", r.at("06-15 06:58"), when("06-15 21:40"))
	if got := issues(); got != "phone_news:P1" {
		t.Fatal(got)
	}
	if m := r.slip("2026-06-07", "P1")["minutes"].(float64); m != 727 {
		t.Fatal("the phone wrote over what a person had fixed", m)
	}
	r.want("POST", "/duties/"+id+"/okay", j{"code": "phone_news"}, 200, "")
	clock("P1", "S1", r.at("06-15 06:58"), when("06-15 21:40")) // the same again
	if got := issues(); got != "" {
		t.Fatal(got)
	}
	// Late, with and without a call that explains it.
	day("06-16", "S2", "07:00", "19:00", "P1", "P2")
	clock("P1", "S2", r.at("06-16 07:00"), when("06-16 21:00"))
	clock("P2", "S2", r.at("06-16 07:00"), when("06-16 19:10"))
	if got := issues(); got != "late_out:P1" {
		t.Fatal(got)
	}
	r.ok(r.s.TakeTimes(ctx, nil, []server.Called{{AgencyID: "A", ShiftID: "S2", TripID: "T1", From: r.at("06-16 18:30"), To: when("06-16 20:50")}}))
	if got := issues(); got != "" {
		t.Fatal(got)
	}
	// The same hours twice, and somebody without a rate.
	double := r.work("P2", "06-16 18:00", "06-16 20:00")
	r.want("POST", "/people", j{"staff_id": "P3", "name": "New", "active": true}, 200, "")
	r.work("P3", "06-17 07:00", "06-17 09:00")
	if got := issues(); got != "overlap:P2 no_rate:P3" {
		t.Fatal(got)
	}
	r.want("POST", "/duties/"+double+"/remove", j{"why": "Entered twice"}, 200, "")
	r.want("POST", "/people/P3/rates", j{"kind": "ambulance", "from_date": "2026-06-18", "cents": 1500}, 200, "")
	if got := issues(); got != "no_rate:P3" {
		t.Fatal("a rate from tomorrow does not pay for yesterday", got)
	}
	r.want("POST", "/people/P3/rates", j{"kind": "ambulance", "from_date": "2026-06-01", "cents": 1500}, 200, "")
	if got := issues(); got != "" {
		t.Fatal(got)
	}
	// Dispatch takes somebody off a shift before it starts.
	day("06-20", "S9", "07:00", "19:00", "P1")
	day("06-20", "S9", "07:00", "19:00")
	if got := issues(); got != "" {
		t.Fatal(got)
	}
	r.want("POST", "/duties", j{"staff_id": "P1", "from": r.at("06-25 07:00"), "to": r.at("06-25 08:00"), "why": "x"}, 400, "not come yet")
	r.want("POST", "/duties", j{"staff_id": "NOBODY", "from": r.at("06-19 07:00"), "to": r.at("06-19 08:00"), "why": "x"}, 404, "no_person")
}

func TestTheWeekAhead(t *testing.T) {
	r := start(t)
	ctx := t.Context()
	// Friday noon. P1 has 36 hours and is planned for 12 today and 12 tomorrow.
	for _, d := range []string{"06-15", "06-16", "06-17"} {
		r.work("P1", d+" 07:00", d+" 19:00")
	}
	r.ok(r.s.TakeShifts(ctx, "A", "2026-06-19", []server.Unit{server.MakeUnit("S1", "Medic 1", "2026-06-19", r.at("06-19 07:00"), r.at("06-19 19:00"), []string{"P1", "P2"})}))
	r.ok(r.s.TakeShifts(ctx, "A", "2026-06-20", []server.Unit{server.MakeUnit("S2", "Medic 1", "2026-06-20", r.at("06-20 19:00"), r.at("06-21 07:00"), []string{"P1"})}))
	r.ok(r.s.TakeTimes(ctx, []server.Clocked{{AgencyID: "A", StaffID: "P1", ShiftID: "S1", In: r.at("06-19 07:00")}}, nil))
	w := r.want("GET", "/week", nil, 200, "")
	p := w["people"].([]any)[0].(j)
	// 36 + 5 hours done, 7 to go today, and 5 of the night belong to this workweek.
	if p["staff_id"] != "P1" || p["done_minutes"].(float64) != 41*60 || p["planned_minutes"].(float64) != 12*60 || p["over_minutes"].(float64) != 13*60 || p["overtime_cents"].(float64) != 13000 || p["on_duty"] != true || p["next"] != "Sat 7:00 PM" {
		t.Fatalf("%v", p)
	}
	if q := w["people"].([]any)[1].(j); q["staff_id"] != "P2" || q["planned_minutes"].(float64) != 12*60 {
		t.Fatalf("%v", q)
	}
}

func TestSettingsAndPeriods(t *testing.T) {
	r := start(t)
	set := server.Usual()
	put := func(v int, status int, word string) {
		t.Helper()
		r.want("PUT", "/settings", j{"version": v, "settings": set}, status, word)
	}
	set.PeriodFirst = "2026-01-05"
	put(1, 400, "start on the day the workweek starts")
	set.PeriodFirst, set.Round = "2026-01-04", 30
	put(1, 400, "785.48")
	set.Round, set.SleepFrom, set.SleepTo = 15, 21*60, 7*60
	put(1, 400, "5 to 8 hours")
	set.SleepFrom, set.SleepTo = 22*60, 6*60
	set.Kinds = set.Kinds[1:]
	r.work("P1", "06-08 07:00", "06-08 17:00")
	put(1, 400, "in use")
	set = server.Usual()
	set.Period = "half_month"
	put(1, 200, "")
	put(1, 409, "changed")
	// Sunday 14 June to Saturday 20 June lies in both halves: its overtime comes with the
	// second one.
	for _, d := range []string{"06-14", "06-15", "06-16", "06-17"} {
		r.work("P1", d+" 07:00", d+" 19:00")
	}
	a, b := r.slip("2026-06-01", "P1"), r.slip("2026-06-16", "P1")
	if a["cents"].(float64) != 34*2000 || !strings.Contains(marshal(a), `"overtime_later":true`) || b["cents"].(float64) != 24*2000+8*1000 {
		t.Fatalf("%v\n%v", a, b)
	}
}

func TestOtherParts(t *testing.T) {
	r := start(t)
	ctx := t.Context()
	down := false
	dispatch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if down {
			w.WriteHeader(503)
			return
		}
		switch {
		case q.URL.Path == "/api/agencies":
			io.WriteString(w, `{"agencies":[{"agency_id":"A","name":"Agency A","timezone":"America/Denver"}]}`)
		case strings.HasSuffix(q.URL.Path, "/setup"):
			io.WriteString(w, `{"staff":[{"id":"P1","name":"New Name","kind":"EMT"},{"id":"P7","name":"Seven","kind":"EMT"}]}`)
		default:
			u := []server.Unit{}
			if q.URL.Query().Get("date") == "2026-06-18" {
				u = append(u, server.MakeUnit("S1", "Medic 1", "2026-06-18", r.at("06-18 07:00"), r.at("06-18 19:00"), []string{"P7"}))
			}
			if d := q.URL.Query().Get("date"); d == "2026-06-19" { // a night shift is on the board of both days
				u = append(u, server.MakeUnit("S0", "Medic 2", "2026-06-18", r.at("06-18 19:00"), r.at("06-19 07:00"), []string{"P1"}))
			}
			json.NewEncoder(w).Encode(j{"units": u}) //nolint:errcheck // a test
		}
	}))
	defer dispatch.Close()
	asked := 0
	crew := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		_, key, _ := q.BasicAuth()
		if key != "k" {
			w.WriteHeader(401)
			return
		}
		asked++
		io.WriteString(w, `{"clocks":[{"agency_id":"A","staff_id":"P7","shift_id":"S1","in_at":"2026-06-18T07:01:00-05:00","out_at":"2026-06-18T19:02:00-05:00"},{"agency_id":"GONE","staff_id":"X","shift_id":"S","in_at":"2026-06-18T07:01:00-05:00","out_at":null}],"calls":[{"agency_id":"A","shift_id":"S1","trip_id":"T","from_at":"2026-06-18T08:00:00-05:00","to_at":null}]}`)
	}))
	defer crew.Close()
	r.s.Dispatch, r.s.Crews = &server.Part{Name: "Dispatch", URL: dispatch.URL}, &server.Part{Name: "The crews' program", URL: crew.URL, Key: "k"}
	r.ok(r.s.Work(ctx, true))
	r.ok(r.s.Work(ctx, false))
	if asked < 5 {
		t.Fatal("ten weeks are asked for in pieces", asked)
	}
	r.want("GET", "/people", nil, 200, "New Name")
	r.want("GET", "/time?from=2026-06-18&to=2026-06-18", nil, 200, `"work_minutes":721`)
	// The agency's own clock: half past midnight in Texas is still Saturday, and the old period, in Denver.
	z := r.at("06-21 00:30")
	r.now = r.at("06-21 12:00")
	r.want("POST", "/duties", j{"staff_id": "P1", "from": r.at("06-20 20:30"), "to": z, "why": "test", "kind": "", "long": false, "off": []j{}, "shift_id": ""}, 200, "")
	r.want("GET", "/periods/2026-06-07", nil, 200, `{"date":"2026-06-20","minutes":240}`)
	down = true
	if err := r.s.Work(ctx, false); err == nil {
		t.Fatal("a silence went unseen")
	}
	r.want("GET", "/settings", nil, 200, `"trouble":"Dispatch answered with status 503`)
}

// A class is work. Whoever came to one and has no time for it is asked about.
func TestClassTime(t *testing.T) {
	r := start(t)
	took := func(came ...string) {
		r.ok(r.s.TakeClasses(t.Context(), r.at("06-10 00:00"), []server.Attended{{AgencyID: "A", ClassID: "C1", Title: "Yearly class", From: r.at("06-15 18:00"), To: r.at("06-15 20:30"), Came: came}, {AgencyID: "GONE", ClassID: "C2", Came: []string{"X"}, From: r.at("06-15 18:00"), To: r.at("06-15 20:30")}}))
	}
	r.work("P2", "06-15 12:00", "06-15 22:00") // on duty at the time
	took("P1", "P2")
	v := r.want("GET", "/fix", nil, 200, `Came to the class \"Yearly class\" on Mon Jun 15, 6:00 PM, for 2 h 30 min, and has no time for it.`)
	if n := len(v["issues"].([]any)); n != 1 || len(v["shifts"].([]any)) != 1 {
		t.Fatal(n)
	}
	r.want("POST", "/classes/C1/not-work", j{"staff_id": "P1", "why": ""}, 400, "no_why")
	r.want("POST", "/classes/C1/not-work", j{"staff_id": "P9", "why": "x"}, 404, "no_class")
	took("P2") // P1 was ticked by mistake
	r.want("GET", "/fix", nil, 200, `"issues":[]`)
	took("P1")
	r.want("POST", "/duties", j{"staff_id": "P1", "from": r.at("06-15 18:00"), "to": r.at("06-15 20:30"), "kind": "training", "why": "Sign-in sheet"}, 200, "")
	r.want("GET", "/fix", nil, 200, `"issues":[]`)
	r.ok(r.s.TakeClasses(t.Context(), r.at("06-10 00:00"), []server.Attended{{AgencyID: "A", ClassID: "C3", Title: "Cooking", From: r.at("06-16 18:00"), To: r.at("06-16 20:00"), Came: []string{"P1"}}}))
	r.want("POST", "/classes/C3/not-work", j{"staff_id": "P1", "why": "On their own, not about the job"}, 200, "")
	r.want("GET", "/fix", nil, 200, `"issues":[]`)
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	id := r.work("P1", "06-08 07:00", "06-08 17:00")
	pub, key, err := ed25519.GenerateKey(nil)
	r.ok(err)
	file := filepath.Join(t.TempDir(), "keys")
	r.ok(os.WriteFile(file, []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	r.s.Gated = true
	web := httptest.NewServer(r.s.Handler())
	defer web.Close()
	call := func(user string, may []string, method, path, body string, want int) string {
		t.Helper()
		q, _ := http.NewRequest(method, web.URL+path, strings.NewReader(body))
		if may != nil {
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "hours", UserID: user, Name: user, May: map[string][]string{"A": may}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
		}
		res, err := http.DefaultClient.Do(q)
		r.ok(err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Errorf("%s %s %s: %d, wanted %d: %s", user, method, path, res.StatusCode, want, b)
		}
		return string(b)
	}
	const a = "/api/agencies/A"
	looks, works, boss := []string{"dispatch.look"}, []string{"dispatch.work"}, []string{"people.manage"}
	call("", nil, "GET", a+"/week", "", 401)
	call("X", []string{"bills.work"}, "GET", a+"/week", "", 403)
	if b := call("D", works, "GET", a+"/week", "", 200); strings.Contains(b, "overtime_cents") {
		t.Error("a dispatcher sees money")
	}
	if b := call("HR", boss, "GET", a+"/week", "", 200); !strings.Contains(b, "overtime_cents") {
		t.Error("a manager does not see it")
	}
	for _, p := range []string{"/people", "/periods", "/periods/2026-06-07", "/others?from=2026-06-01&to=2026-06-02", "/events", "/staff-hours?from=2026-06-01&to=2026-06-02"} {
		call("D", works, "GET", a+p, "", 403)
		call("HR", boss, "GET", a+p, "", 200)
	}
	fix := `{"from":"2026-06-08T07:00:00-05:00","to":"2026-06-08T18:00:00-05:00","why":"x"}`
	call("L", looks, "PUT", a+"/duties/"+id, fix, 403)
	call("p1", works, "PUT", a+"/duties/"+id, fix, 403) // their own time
	call("P1", boss, "POST", a+"/people/P1/rates", `{"kind":"ambulance","from_date":"2026-06-01","cents":9900}`, 403)
	call("P1", boss, "POST", a+"/others", `{"staff_id":"P1","on_date":"2026-06-08","kind":"gift","cents":100}`, 403)
	call("D", works, "PUT", a+"/duties/"+id, fix, 200)
	call("HR", boss, "GET", "/api/agencies/B/week", "", 403)
}
