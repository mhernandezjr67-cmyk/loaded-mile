package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/demo/payments"
	"loadedmile/enroll"
	"loadedmile/ops/pg"
	"loadedmile/owed"
	"loadedmile/rounds/door"
	"loadedmile/series/desk"
)

func yes() *bool { t := true; return &t }

var noon = time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC)

func setup() *parts.Setup {
	a := parts.Agency{AgencyID: "BAY", Timezone: "America/Chicago", Payers: []parts.Payer{
		{PayerID: "MCR", Name: "Medicare Part B", Kind: engine.Medicare}, {PayerID: "COM", Name: "Gulf Made-up Health", Kind: engine.Commercial}, {PayerID: "MCD", Name: "Texas Medicaid", Kind: engine.TexasMedicaid}}}
	a.Billing.Name, a.Billing.NPI = "Bayline EMS (made up)", "1000000004"
	return &parts.Setup{Agencies: []parts.Agency{a}}
}

func ride(id, payer string) *Ride {
	c := &engine.Trip{AgencyID: "BAY", TripID: id, DateOfService: "2026-05-04", Diagnoses: []string{"R07.9"}}
	c.Patient.LastName, c.Patient.FirstName = "Sample", "Pat"
	c.Origin = engine.Place{Kind: "scene", Address: engine.Address{City: "Harbor Point", State: "TX", Zip: "77001"}}
	c.Destination = engine.Place{Kind: "hospital", Name: "Sample Hospital", Address: engine.Address{Street: "1 Example Way", City: "Houston", State: "TX", Zip: "77002"}}
	c.Call.EmergencyLine, c.Call.ImmediateResponse = yes(), yes()
	return &Ride{Agency: "BAY", Trip: id, Stage: "in_core", Day: "2026-05-04", Order: []string{payer}, Emergency: true, Chart: c, Coverage: &parts.Coverage{CheckedOn: "2026-05-04"},
		Lines: []payments.ClaimLine{{LineID: id + "-1", Code: "A0427", UnitsTenths: 10, ChargeCents: 190000}, {LineID: id + "-2", Code: "A0425", UnitsTenths: 105, ChargeCents: 31500}}}
}

func round(rides ...*Ride) *Round {
	return &Round{set: setup(), now: noon, web: http.DefaultClient, kept: true, rides: func(context.Context, *parts.Agency) ([]*Ride, error) { return rides, nil }}
}

func serve(t *testing.T, h http.Handler) string {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func find(t *testing.T, list []Finding, code string) *Finding {
	t.Helper()
	for i := range list {
		if list[i].Code == code {
			return &list[i]
		}
	}
	t.Fatalf("nothing found under %q; there is %+v", code, list)
	return nil
}

// The real part answers. Gulf paid 656.00 of a price the law sets at 1,744.20.
func TestOwed(t *testing.T) {
	raw, err := os.ReadFile("../owed/testdata/rates.json")
	if err != nil {
		t.Fatal(err)
	}
	rates, err := owed.ReadTable(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	at := serve(t, owed.Handler(rates, func() time.Time { return noon }))
	short, whole, none, mine := ride("T1", "COM"), ride("T2", "COM"), ride("T3", "COM"), ride("T4", "MCR")
	for _, x := range []*Ride{short, whole, none, mine} {
		x.Filings = []Filing{{ID: "LM" + x.Trip, Payer: x.Order[0], Status: "answered", Accepted: "2026-05-06"}}
	}
	none.Filings[0].Accepted = "2026-06-01" // the plan still has time
	say := func(x *Ride, answer, reverses string, ride, miles int64) {
		pr := []payments.Adjustment{{Group: "PR", Reason: "2", AmountCents: 1000}, {Group: "CO", Reason: "45", AmountCents: 99}}
		x.Postings = append(x.Postings, payments.Posting{AnswerID: answer, Reverses: reverses, PayerID: "COM", LineID: x.Trip + "-1", PaidCents: ride, Date: "2026-05-20", Adjustments: pr},
			payments.Posting{AnswerID: answer, Reverses: reverses, PayerID: "COM", LineID: x.Trip + "-2", PaidCents: miles, Date: "2026-05-20"})
	}
	say(short, "a1", "", 57600, 8000)
	say(whole, "b1", "", 1, 1) // taken back, so it does not count
	say(whole, "b2", "b1", -1, -1)
	say(whole, "b3", "", 153000-1000, 21420)
	got, told, err := owedErrand(at, map[string]Plan{"COM": {Kind: "texas_ppo", Network: "out"}})(t.Context(), round(short, whole, none, mine))
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, got, "COM/owed")
	if len(got) != 1 || len(f.Trips) != 1 || f.Trips[0] != "T1" || f.Cents != 174420-57600-8000-1000 || !strings.Contains(f.Papers[0].Text, "DRAFT") || !strings.HasPrefix(told, "3 claims") {
		t.Errorf("%q %+v", told, got)
	}
	if got, _, err = owedErrand(at, nil)(t.Context(), round(short)); err != nil || find(t, got, "COM/ask/plan_kind").Trips[0] != "T1" {
		t.Error("a plan nobody described must become a question", got, err)
	}
}

func TestEnroll(t *testing.T) {
	s, err := enroll.Open(t.TempDir(), func() time.Time { return noon })
	if err != nil {
		t.Fatal(err)
	}
	h := enroll.Handler(s, func() time.Time { return noon })
	at := serve(t, h)
	raw, err := os.ReadFile("../enroll/testdata/record.json")
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	rec["version"] = 0
	r := round()
	if err := r.call(t.Context(), "PUT", at+"/v1/records/BAY", nil, rec, nil); err != nil {
		t.Fatal(err)
	}
	out, paid, over, lost := ride("T1", "MCR"), ride("T2", "MCR"), ride("T3", "MCR"), ride("T4", "NOBODY")
	for _, x := range []*Ride{out, paid, over} {
		x.Day = "2026-04-10" // Medicare had switched the agency off
	}
	paid.Postings = []payments.Posting{{AnswerID: "a", PayerID: "MCR", PaidCents: 41250}}
	over.Stage = "closed"
	got, _, err := enrollErrand(at)(t.Context(), round(out, paid, over, lost))
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, got, "MCR/deactivated")
	if strings.Join(f.Trips, " ") != "T1 T2" {
		t.Errorf("%+v", f)
	}
	for _, f := range got { // a claim that may not go has no last day to file, and money to give back least of all
		if strings.HasPrefix(f.Code, "MCR/") && f.Due != "" {
			t.Errorf("%s is due %s", f.Code, f.Due)
		}
	}
	sum := int64(0)
	for _, f := range got {
		sum += f.Cents
	}
	if sum != 41250 {
		t.Errorf("the money to give back is counted as %d", sum)
	}
	find(t, got, "NOBODY/payer_unknown")
	wait := ride("T5", "MCR") // the application is with Medicare and not approved yet: this claim may still go
	wait.Day = "2026-04-02"
	rec["version"] = 1
	for _, p := range rec["payers"].([]any) {
		if p := p.(map[string]any); p["payer_id"] == "MCR" {
			delete(p, "approved_date")
			delete(p, "bill_from_date")
			delete(p, "gaps")
			p["filed_date"] = "2026-03-20"
		}
	}
	if err := r.call(t.Context(), "PUT", at+"/v1/records/BAY", nil, rec, nil); err != nil {
		t.Fatal(err)
	}
	if got, _, err = enrollErrand(at)(t.Context(), round(wait)); err != nil {
		t.Fatal(err)
	}
	if f := find(t, got, "MCR/enrollment_open"); f.Due != "2027-04-02" {
		t.Errorf("a claim on hold must show its last day: %+v", f)
	}
}

// dispatch hands its list over, and the real series part says what may be billed.
func TestSeries(t *testing.T) {
	s, err := desk.Open(t.TempDir(), func() time.Time { return noon })
	if err != nil {
		t.Fatal(err)
	}
	at := serve(t, desk.Handler(s))
	trips := []map[string]any{}
	rides := []*Ride{}
	for d := range 6 {
		for leg, way := range [][2]string{{"HOME", "DIAL"}, {"DIAL", "HOME"}} {
			id := "T" + string(rune('A'+2*d+leg))
			day := noon.AddDate(0, 0, -14+2*d).Format(time.DateOnly)
			trips = append(trips, map[string]any{"trip_id": id, "agency_id": "BAY", "patient_id": "P1", "patient_name": "Dale Pickering", "member_id": "0EG4TE5MK71", "payer_kind": "medicare", "payer_name": "Medicare Part B", "service_date": day,
				"status": "completed", "priority": "scheduled", "level": "BLS", "origin_id": way[0], "origin_name": way[0], "destination_id": way[1], "destination_name": way[1], "pickup_at": day + "T10:00:00Z"})
			x := ride(id, "MCR")
			x.Day, x.Booked, x.Emergency = day, true, false
			rides = append(rides, x)
		}
	}
	asked := ""
	dispatch := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Header.Get("X-User-Id")
		out := []map[string]any{}
		for _, x := range trips {
			if d := x["service_date"].(string); d >= r.URL.Query().Get("from") && d <= r.URL.Query().Get("to") {
				out = append(out, x)
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"agency_id": "BAY", "from": r.URL.Query().Get("from"), "to": r.URL.Query().Get("to"), "counts": map[string]int{}, "trips": out}) //nolint:errcheck // to memory
	}))
	run := seriesErrand(at, dispatch, "billing")
	for range 2 { // the second time changes nothing
		got, told, err := run(t.Context(), round(rides...))
		if err != nil {
			t.Fatal(err)
		}
		if asked != "billing" || !strings.HasPrefix(told, "12 planned rides handed over, 12 claims asked about") {
			t.Error(asked, told)
		}
		held := 0
		for _, f := range got {
			if f.Code == "wait" || f.Code == "no_certification" {
				held += len(f.Trips)
			}
		}
		if held == 0 {
			t.Errorf("twelve rides without any approval, and none is held: %+v", got)
		}
	}
}

func TestCoding(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "coding.exe")
	if raw, err := command("../coding", "go", "build", "-o", bin, "./cmd/coding"); err != nil {
		t.Fatal(err, raw)
	}
	at := start(t, bin, nil, "serve", "-addr")
	good, bad, over := ride("T1", "MCR"), ride("T2", "MCR"), ride("T3", "MCR")
	bad.Chart.Diagnoses, over.Chart.Diagnoses = []string{"M54.5"}, []string{"M54.5"}
	over.Stage = "closed"
	got, _, err := codingErrand(at)(t.Context(), round(good, bad, over))
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, got, "M54.5")
	if len(got) != 1 || len(f.Trips) != 1 || f.Trips[0] != "T2" || !strings.Contains(f.Do, "M54.50") {
		t.Errorf("%+v", got)
	}
}

// The real facilities part, with its database: a ride for a test during a stay
// that Medicare Part A was paying for belongs to the nursing home.
func TestFacilities(t *testing.T) {
	bindir, err := pg.FindBin()
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip("PostgreSQL is not on this computer")
	}
	dir := t.TempDir()
	os.Chmod(filepath.Dir(dir), 0o755) //nolint:errcheck // when root runs this, the database runs as somebody else
	port, err := pg.FreePort(0)
	if err != nil {
		t.Fatal(err)
	}
	db, err := pg.Local(bindir, filepath.Join(dir, "postgres"), port)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer db.Stop() //nolint:errcheck // the folder goes with it
	secret, err := pg.Secret(filepath.Join(dir, "secret"))
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := db.Ensure(t.Context(), "rounds_facilities", secret)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "facilities.exe")
	if raw, err := command("../facilities", "go", "build", "-o", bin, "./cmd/facilities"); err != nil {
		t.Fatal(err, raw)
	}
	env := []string{"DATABASE_URL=" + dsn}
	do := func(args ...string) string {
		t.Helper()
		c := exec.Command(bin, args...)
		c.Env = append(os.Environ(), env...)
		raw, err := c.Output()
		if err != nil {
			t.Fatal(args, err, string(raw))
		}
		return strings.TrimSpace(string(raw))
	}
	do("migrate")
	do("add-agency", "-id", "BAY", "-name", "Bayline EMS (made up)", "-billed-through", "2026-04-30")
	key := do("add-key", "BAY", "rounds")
	at := start(t, bin, env, "serve", "-addr")

	stay := ride("T1", "MCR")
	stay.Emergency = false
	stay.Chart.Origin = engine.Place{Kind: "skilled_nursing", Name: "Oak Meadow  Nursing", Address: engine.Address{City: "Houston", State: "TX", Zip: "77004"}}
	stay.Chart.Destination.Kind = "physician_office"
	stay.Chart.Necessity.CannotWalk = yes()
	stay.Coverage.Covers = []parts.Cover{{OfficeAllyID: "T0001", SNFPartA: yes()}}
	refused := ride("T2", "MCD")
	refused.Emergency = false
	refused.Filings = []Filing{{ID: "LM2", Payer: "MCD", Status: "answered", Cents: 71234}}
	refused.Postings = []payments.Posting{{AnswerID: "a", PayerID: "MCD", LineID: "T2-1", Date: "2026-05-30", Adjustments: []payments.Adjustment{{Group: "CO", Reason: "197", AmountCents: 71234}}}}
	plain := ride("T3", "MCR")
	run := facilitiesErrand(at, func(string) string { return key })
	for range 2 {
		if _, told, err := run(t.Context(), round(stay, refused, plain)); err != nil || told != "2 trips handed over" {
			t.Fatal(told, err)
		}
	}
	if _, _, err := facilitiesErrand(at, func(string) string { return "wrong" })(t.Context(), round(stay)); err == nil {
		t.Error("a wrong key must be an error")
	}
	if _, _, err := facilitiesErrand(at, func(string) string { return "" })(t.Context(), round(stay)); err == nil {
		t.Error("a missing key must be an error")
	}
}

func command(dir, name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Dir = dir
	raw, err := c.CombinedOutput()
	return string(raw), err
}

// start runs a program of another part until the test ends.
func start(t *testing.T, bin string, env []string, args ...string) string {
	t.Helper()
	port, err := pg.FreePort(0)
	if err != nil {
		t.Fatal(err)
	}
	at := "127.0.0.1:" + itoa(port)
	c := exec.Command(bin, append(args, at)...)
	c.Env = append(os.Environ(), env...)
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() }) //nolint:errcheck // the test is over
	for range 200 {
		if resp, err := http.Get("http://" + at + "/healthz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return "http://" + at
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal(bin, "does not answer")
	return ""
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestBook(t *testing.T) {
	dir := t.TempDir()
	b, err := openBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	took := func(errand string, keep bool, list ...Finding) {
		t.Helper()
		if err := b.took(errand, list, "", keep, noon); err != nil {
			t.Fatal(err)
		}
		if b, err = openBook(dir); err != nil { // as after a crash
			t.Fatal(err)
		}
	}
	f := func(code string, trips ...string) Finding { return Finding{AgencyID: "BAY", Code: code, Trips: trips} }
	open := func() string {
		list, _ := b.list("BAY", false)
		s := []string{}
		for _, x := range list {
			s = append(s, x.Code+":"+strings.Join(x.Trips, "+"))
		}
		return strings.Join(s, " ")
	}
	took("one", false, f("a", "T2", "T1", "T2"))
	took("two", false, f("b", "T9"))
	list, _ := b.list("", false)
	for _, x := range list {
		if x.Code == "a" {
			if err := b.done(x.ID, Done{By: "Dana", Note: "called them"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	took("one", false, f("a", "T1")) // fewer trips: still dealt with
	if s := open(); s != "b:T9" {
		t.Error("what a person settled came back:", s)
	}
	took("one", false, f("a", "T1", "T3")) // a new one joined
	if s := open(); !strings.Contains(s, "a:T1+T3") {
		t.Error("a new trip must bring it back:", s)
	}
	b.failed("one", errors.New("it is away"), noon)
	if s := open(); !strings.Contains(s, "a:T1+T3") {
		t.Error("trouble must not hide what was found:", s)
	}
	took("one", false)
	if s := open(); s != "b:T9" {
		t.Error("what is over must go:", s)
	}
	took("three", true, f("x", "T1"))
	took("three", true, f("y", "T2"))
	if s := open(); !strings.Contains(s, "x:T1") || !strings.Contains(s, "y:T2") {
		t.Error("an errand that hears things once must keep them:", s)
	}
	if b.done("fnd-nothing", Done{By: "Dana"}) != errNoSuch {
		t.Error("a finding that is not there was settled")
	}
	if err := os.WriteFile(filepath.Join(dir, "book.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openBook(dir); err == nil {
		t.Error("a damaged book must stop the start")
	}
}

func TestSite(t *testing.T) {
	set, _ := json.Marshal(setup())
	dir := t.TempDir()
	path := filepath.Join(dir, "setup.json")
	if err := os.WriteFile(path, set, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := openBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	x := Finding{AgencyID: "BAY", Code: "a", Say: "<b>Look</b>", Do: "Do it.", Trips: []string{"T1"}, Cents: 123456, Due: "2026-07-01", Papers: []Paper{{"T1", "DRAFT"}}}
	if err := b.took("owed", []Finding{x}, "1 claim", false, noon); err != nil {
		t.Fatal(err)
	}
	w := &Walker{conf: &Config{AppSetup: path}, book: b, now: func() time.Time { return noon }}
	at := serve(t, w.site(door.FromEnv("rounds", "LM_ROUNDS_KEY")))
	resp, err := http.Get(at + "/")
	if err != nil {
		t.Fatal(err)
	}
	page := body(resp)
	for _, s := range []string{"&lt;b&gt;Look", "$1,234.56", "July 1, 2026", "BAY", "DRAFT"} {
		if !strings.Contains(page, s) {
			t.Errorf("the page does not show %q", s)
		}
	}
	id := x.withErrand("owed").id()
	if resp, err = http.PostForm(at+"/done/"+id, url.Values{"by": {" "}}); err != nil || resp.StatusCode != 422 {
		t.Error("nobody settled it, and it was taken", err)
	}
	req, _ := http.NewRequest("POST", at+"/done/"+id, strings.NewReader("by=Mallory"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://elsewhere.example")
	if resp, err = http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Error("another website could settle it", err)
	}
	req, _ = http.NewRequest("GET", at+"/", nil)
	req.Host = "elsewhere.example"
	if resp, err = http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Error("another name for this computer could read it", err)
	}
	if resp, err = http.PostForm(at+"/done/"+id, url.Values{"by": {"Dana"}}); err != nil || resp.StatusCode != 200 || !strings.Contains(body(resp), "Nothing to look at") {
		t.Error("it is still there after it was settled", err)
	}
	if resp, err = http.Get(at + "/v1/findings?all=true"); err != nil || !strings.Contains(body(resp), `"by":"Dana"`) {
		t.Error("nobody can see who settled it", err)
	}
}

func (f Finding) withErrand(e string) *Finding { f.Errand = e; return &f }

func body(r *http.Response) string {
	defer r.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

// ops starts every part with nothing but an address and a folder. This one then
// stays up and says what it needs.
func TestStartsBare(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "rounds.exe")
	if raw, err := command(".", "go", "build", "-o", bin, "."); err != nil {
		t.Fatal(err, raw)
	}
	env := []string{"LM_TEST=1", "APP_DATABASE_URL=", "APP_SETUP=", "DATA_DIR=" + t.TempDir()}
	resp, err := http.Get(start(t, bin, env, "serve", "-addr") + "/")
	if err != nil {
		t.Fatal(err)
	}
	if s := body(resp); !strings.Contains(s, "No errand goes yet") || !strings.Contains(s, "APP_DATABASE_URL") {
		t.Error("the page does not say what is missing")
	}
	t.Setenv("LM_TEST", "1")
	t.Setenv("ENROLL_URL", "http://127.0.0.1:1")
	t.Setenv("SERIES_URL", "http://127.0.0.1:2") // without dispatch there is nothing to hand over
	t.Setenv("DISPATCH_URL", "")
	c, err := readConfig(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || c.Enroll == nil || c.Series != nil || c.Owed != nil {
		t.Error(c, err)
	}
}

func TestConfig(t *testing.T) {
	try := func(s string) error {
		p := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := readConfig(p)
		if err == nil {
			_, err = c.errands()
		}
		return err
	}
	if err := try(`{"test":true,"app_setup":"s","enroll":{"url":"http://127.0.0.1:1"},"commands":[{"name":"x","run":["y"],"every":"1h","when_it_says_no":"","do":""}]}`); err != nil {
		t.Error(err)
	}
	for _, s := range []string{`{"app_setup":"s"}`, `{"test":true,"enroll":{"url":"http://example.com:80"}}`, `{"test":true,"enroll":{"url":"https://127.0.0.1:1"}}`, `{"test":true,"nothing":1}`,
		`{"test":true,"owed":{"url":"http://127.0.0.1:1","every":"soon"}}`, `{"test":true,"commands":[{"name":"x","run":["y"]},{"name":"x","run":["y"]}]}`} {
		if try(s) == nil {
			t.Error("taken:", s)
		}
	}
}

// Behind the shared sign-in each part wants its own key, and nobody else's.
func TestKeys(t *testing.T) {
	got := map[string]string{}
	at := func(name string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, got[name], _ = r.BasicAuth()
			w.Write([]byte("{}")) //nolint:errcheck // a test
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	c := &Config{Enroll: &Site{URL: at("enroll")}, Coding: &Site{URL: at("coding") + "/"}, Series: &Site{}}
	c.Series.URL, c.Series.DispatchURL = at("series"), at("dispatch")
	for _, n := range []string{"ENROLL", "SERIES", "DISPATCH"} {
		t.Setenv("LM_"+n+"_KEY", "key-of-"+n)
	}
	r := &Round{conf: c, web: http.DefaultClient}
	for _, u := range []string{c.Enroll.URL, strings.TrimRight(c.Coding.URL, "/"), c.Series.URL, c.Series.DispatchURL} {
		if err := r.call(t.Context(), "GET", u+"/v1/x", nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got["enroll"] != "key-of-ENROLL" || got["series"] != "key-of-SERIES" || got["dispatch"] != "key-of-DISPATCH" || got["coding"] != "" {
		t.Errorf("%q", got)
	}
}
