package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/pretend"
	"loadedmile/coverage/serve"
	"loadedmile/coverage/status"
	dispatchapi "loadedmile/dispatch/api"
	dispatch "loadedmile/dispatch/core"
	"loadedmile/ops/pg"
	"loadedmile/recheck/door"
	"loadedmile/recheck/pass"
)

// world is the real dispatch with its database, the real coverage part, and
// made-up payers behind it whose members can change.
type world struct {
	t     *testing.T
	desk  *Desk
	house *pretend.House
	db    *pgxpool.Pool
	clock time.Time
	dir   string
	conf  *Config
}

var shared struct {
	once sync.Once
	dsn  string
	err  error
	stop func()
}

func TestMain(m *testing.M) {
	code := m.Run()
	if shared.stop != nil {
		shared.stop()
	}
	os.Exit(code)
}

func database(t *testing.T) string {
	shared.once.Do(func() {
		shared.err = func() error {
			dir, err := os.MkdirTemp("", "recheck-")
			if err != nil {
				return err
			}
			os.Chmod(dir, 0o755) //nolint:errcheck // when root runs this, the database runs as somebody else
			bin, err := pg.FindBin()
			if err != nil {
				return err
			}
			port, err := pg.FreePort(0)
			if err != nil {
				return err
			}
			s, err := pg.Local(bin, filepath.Join(dir, "postgres"), port)
			if err != nil {
				return err
			}
			if err := s.Start(context.Background()); err != nil {
				return err
			}
			shared.stop = func() { s.Stop(); os.RemoveAll(dir) } //nolint:errcheck // the test is over
			secret, err := pg.Secret(filepath.Join(dir, "secret"))
			if err != nil {
				return err
			}
			shared.dsn, err = s.Ensure(context.Background(), "recheck_dispatch", secret)
			return err
		}()
	})
	if shared.err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(shared.err)
		}
		t.Skip("no PostgreSQL here:", shared.err)
	}
	return shared.dsn
}

func start(t *testing.T) *world {
	t.Helper()
	ctx := t.Context()
	w := &world{t: t, dir: t.TempDir(), clock: time.Date(2026, 12, 28, 18, 0, 0, 0, time.UTC), house: &pretend.House{User: "pretend", Password: "x", Policies: pretend.People(), Medicare: "CMS"}}
	now := func() time.Time { return w.clock }
	var err error
	if w.db, err = pgxpool.New(ctx, database(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.db.Close)
	if _, err := w.db.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	s := dispatch.New(w.db)
	s.Now = now
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO agencies (agency_id, name, timezone, autopilot) VALUES ('BAY','Bayline EMS (made up)','America/Chicago',false)`,
		`INSERT INTO rates VALUES ('BAY','BLS',42500,1185),('BAY','ALS',68500,1395),('BAY','WC',4500,275),('BAY','CCT',142000,1875)`,
		`INSERT INTO staff (staff_id, agency_id, name, role) VALUES ('DSP','BAY','Dana Desk (made up)','dispatcher')`,
		`INSERT INTO places VALUES ('BASE','BAY','Station','base','1 Example Road',29.76,-95.36),('HOME','BAY','Oak Meadow Nursing','nursing_home','2 Example Road',29.7,-95.5),('DIAL','BAY','Sample Dialysis','dialysis','3 Example Road',29.8,-95.4)`,
		`INSERT INTO payers VALUES ('P-MCR','BAY','Medicare Part B','medicare','repeat'),('P-MCD','BAY','Sample State Medicaid','medicaid','never'),('P-ADV','BAY','Gulfstar Advantage','commercial','non_emergency'),('P-COM','BAY','Meridian Health Plan','commercial','never')`,
	} {
		if _, err := w.db.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	board := httptest.NewServer(dispatchapi.Handler(s))
	t.Cleanup(board.Close)
	payers := httptest.NewServer(w.house)
	t.Cleanup(payers.Close)
	f, err := os.Open("../coverage/testdata/setup.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, err := serve.ReadSetup(f)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECHECK_TEST_PASSWORD", "x")
	l, err := link.New(link.Settings{URL: payers.URL, Username: "pretend", PasswordEnv: "RECHECK_TEST_PASSWORD", TimeoutSeconds: 5}, c.SenderID, true)
	if err != nil {
		t.Fatal(err)
	}
	store, err := serve.Open(filepath.Join(w.dir, "coverage"))
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(serve.Handler(&check.Checker{Config: c, Carrier: l, Now: now, Keep: store.Keep, Rulings: store.Rulings}, &status.Asker{Config: c, Carrier: l, Now: now, Keep: store.KeepStatus}, &auth.Desk{Config: c, Carrier: l, Now: now, Keep: store.KeepAuth, Log: store.LogAuth}, store))
	t.Cleanup(front.Close)
	setup := filepath.Join(w.dir, "setup.json")
	if err := os.WriteFile(setup, []byte(`{"agencies":[{"agency_id":"BAY","timezone":"America/Chicago","payers":[{"payer_id":"MCR","name":"Medicare Part B"},{"payer_id":"ADV","name":"Gulfstar Advantage"},{"payer_id":"COM","name":"Meridian Health Plan"},{"payer_id":"MCD","name":"Sample State Medicaid"}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"test": true, "dispatch_url": board.URL, "coverage_url": front.URL, "app_setup": setup})
	conf := filepath.Join(w.dir, "c.json")
	if err := os.WriteFile(conf, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if w.conf, err = readConfig(conf); err != nil {
		t.Fatal(err)
	}
	if err := w.conf.readSetup(); err != nil {
		t.Fatal(err)
	}
	w.again()
	return w
}

// again starts from what is on disk, as after a crash.
func (w *world) again() {
	w.t.Helper()
	d, err := openDesk(w.conf, newParts(w.conf), filepath.Join(w.dir, "data"), func() time.Time { return w.clock })
	if err != nil {
		w.t.Fatal(err)
	}
	w.desk = d
}

// book books a scheduled ride with the real dispatch, on a day at noon in Texas.
func (w *world) book(name, birth, payer, member, day string) string {
	w.t.Helper()
	at := day + "T18:00:00Z"
	b := map[string]any{"priority": "scheduled", "level": "BLS", "caller_name": "Sample", "caller_phone": "555-0100", "origin_id": "HOME", "destination_id": "DIAL", "pickup_at": at, "appointment_at": day + "T19:00:00Z", "reason": "Dialysis", "why_ambulance": "Needs a stretcher", "member_id": member}
	if payer != "" {
		b["payer_id"] = payer
	}
	var id string
	if err := w.db.QueryRow(w.t.Context(), "SELECT patient_id FROM patients WHERE name=$1", name).Scan(&id); err == nil {
		b["patient_id"] = id
	} else {
		b["new_patient"] = map[string]any{"name": name, "birth_date": birth, "weight_lb": 180}
	}
	raw, _ := json.Marshal(b)
	r, _ := http.NewRequest("POST", w.conf.Dispatch+"/api/agencies/BAY/trips", strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-User-Id", "DSP")
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	defer a.Body.Close()
	if out, _ := io.ReadAll(a.Body); a.StatusCode/100 != 2 {
		w.t.Fatal(a.StatusCode, string(out))
	}
	if err := w.db.QueryRow(w.t.Context(), "SELECT trip_id FROM trips ORDER BY created_at DESC, trip_id DESC LIMIT 1").Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) look() Work {
	w.t.Helper()
	if err := w.desk.look(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	return w.desk.work(func(string) bool { return true })
}

func (w *world) asked() int { return len(w.house.Heard()) }

func kinds(x Work) string {
	var s []string
	for _, f := range x.Findings {
		s = append(s, f.Verdict.Kind)
	}
	return strings.Join(s, " ")
}

// A dialysis patient's Medicare is replaced by a plan on January 1. On December
// 28 nobody can know. On January 1 it is found, before the first ride.
func TestNewYear(t *testing.T) {
	w := start(t)
	w.house.Policies = []pretend.Policy{pretend.People()[0]}
	w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2026-12-30")
	w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2027-01-04")
	w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2027-01-06")
	if _, err := w.db.Exec(t.Context(), `INSERT INTO authorizations (auth_id, agency_id, patient_id, payer_id, auth_number, start_date, end_date, trips_allowed, recorded_by) SELECT 'AUT-1','BAY',patient_id,'P-MCR','UTN00000000001','2026-12-01','2027-01-31',40,'DSP' FROM patients`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(t.Context(), `UPDATE trips SET auth_id='AUT-1'`); err != nil {
		t.Fatal(err)
	}
	x := w.look()
	if kinds(x) != "" || x.Checked != 2 || x.NoAnswer != 0 {
		t.Fatalf("%+v", x)
	}
	n := w.asked()
	w.clock = w.clock.Add(48 * time.Hour) // December 30
	if w.look(); w.asked() != n {
		t.Error("asked again without a reason")
	}
	mcr, adv := pretend.People()[3], pretend.People()[4]
	mcr.Last, mcr.First, mcr.Birth, mcr.Number = "PICKERING", "DALE", "1944-07-15", "0EG4TE5MK71"
	adv.Last, adv.First, adv.Birth = "PICKERING", "DALE", "1944-07-15"
	w.house.Policies = []pretend.Policy{mcr, adv}
	w.clock = time.Date(2027, 1, 1, 5, 30, 0, 0, time.UTC) // still December 31 in Texas
	if w.look(); w.asked() != n {
		t.Error("the month has not begun in Texas yet")
	}
	w.clock = time.Date(2027, 1, 1, 6, 30, 0, 0, time.UTC)
	x = w.look()
	if kinds(x) != "changed" {
		t.Fatalf("%+v", x)
	}
	f := x.Findings[0]
	if len(f.Rides) != 2 || f.From != "2027-01-04" || f.To != "2027-01-06" || !slices.Equal(f.Approvals, []string{"UTN00000000001"}) || f.Verdict.Now != "Gulfstar Advantage, number GA7781" || f.PatientName != "Dale Pickering" {
		t.Errorf("%+v", f)
	}
	n = w.asked()
	w.again()
	if x = w.look(); kinds(x) != "changed" || w.asked() != n {
		t.Error("a restart forgot it, or asked again")
	}
	// One ride is corrected in dispatch: it is asked about anew, and the other stays.
	if _, err := w.db.Exec(t.Context(), `UPDATE trips SET payer_id='P-ADV', member_id='GA7781', auth_id=NULL WHERE service_date='2027-01-06'`); err != nil {
		t.Fatal(err)
	}
	if x = w.look(); kinds(x) != "changed" || len(x.Findings[0].Rides) != 1 || x.Checked != 2 {
		t.Errorf("%+v", x)
	}
	if _, err := w.db.Exec(t.Context(), `UPDATE trips SET payer_id='P-ADV', member_id='GA7781', auth_id=NULL`); err != nil {
		t.Fatal(err)
	}
	if x = w.look(); kinds(x) != "" || x.Checked != 1 {
		t.Errorf("%+v", x)
	}
}

func TestFindings(t *testing.T) {
	for _, x := range []struct {
		name, birth, payer, member string
		want, now                  string
	}{
		{"Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "", ""},
		{"Dale Pickering Jr.", "1944-07-15", "P-MCR", "0EG4TE5MK71", "", ""},
		{"Otis Ravenel", "1939-11-20", "P-ADV", "GA7781", "", ""},
		{"Otis Ravenel", "1939-11-20", "P-MCR", "0EG4TE5MK73", "changed", "Gulfstar Advantage, number GA7781"},
		{"Nell Stockard", "1950-05-05", "P-MCR", "0EG4TE5MK74", "pays_first", "Medicare Part B, number 0EG4TE5MK74; Meridian Health Plan, number MH5510"},
		{"Pearl Quillen", "1941-03-02", "P-MCD", "501000001", "person", "Sample State Medicaid, number 501000001"},
		{"Inez Nettles", "1980-02-02", "P-COM", "MH7002", "ended", ""},
		{"Jude Kettle", "1990-09-09", "", "", "found", "Sample State Medicaid, number 502000002"},
		{"Jude Kettle", "1990-09-09", "P-MCD", "999", "new_number", "Sample State Medicaid, number 502000002"},
		{"Nobody Known", "1990-09-09", "", "", "not_asked", ""},
		{"Nobody Known", "1990-09-09", "P-COM", "MH1", "person", ""},
	} {
		w := start(t)
		w.book(x.name, x.birth, x.payer, x.member, "2027-01-02")
		got := w.look()
		if kinds(got) != x.want || x.want != "" && got.Findings[0].Verdict.Now != x.now {
			t.Errorf("%s with %s: %q, %+v", x.name, x.payer, kinds(got), got.Findings)
		}
	}
}

func TestLongNames(t *testing.T) {
	w := start(t)
	p := pretend.People()[0]
	p.Last, p.First = "DE LA CRUZ", "MARIA"
	w.house.Policies = []pretend.Policy{p}
	w.book("Maria De La Cruz", p.Birth, "P-MCR", p.Number, "2027-01-02")
	if x := w.look(); kinds(x) != "" || x.Checked != 1 {
		t.Errorf("%+v", x)
	}
	for in, want := range map[string]string{"Maria De La Cruz": "[[Cruz Maria] [La Cruz Maria] [De La Cruz Maria]]", "Cruz, Maria": "[[Cruz Maria]]", "Dale Q Pickering III": "[[Pickering Dale] [Q Pickering Dale]]", "Cher": "[]", "": "[]", "Jr": "[]"} {
		if got := fmt.Sprint(names(in)); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}

func TestNotAsked(t *testing.T) {
	w := start(t)
	id := w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2027-01-02")
	w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2027-01-20") // too far ahead
	if _, err := w.db.Exec(t.Context(), `UPDATE trips SET status='cancelled', cancel_reason='Feels better', cancelled_at=now() WHERE trip_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if x := w.look(); x.Checked != 0 || w.asked() != 0 {
		t.Errorf("%+v, %d questions", x, w.asked())
	}
	for _, tr := range []Trip{{ServiceDate: "2027-01-02", Priority: "emergency"}, {ServiceDate: "2026-12-27", Priority: "scheduled"}, {ServiceDate: "", Priority: "scheduled"}} {
		p := "P"
		tr.PatientID = &p
		if len(groups("BAY", []Trip{tr}, "2026-12-28")) != 0 {
			t.Errorf("%+v", tr)
		}
	}
}

// A payer that does not answer is asked again, less and less often. After three
// times a person hears of it.
func TestSilence(t *testing.T) {
	w := start(t)
	w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2027-01-02")
	w.house.SetFault(func(_ int, rw http.ResponseWriter, _ string) (bool, func(string) string) {
		rw.WriteHeader(500)
		return true, nil
	})
	x := w.look()
	if kinds(x) != "" || x.NoAnswer != 1 || x.Checked != 0 {
		t.Fatalf("%+v", x)
	}
	n := w.asked()
	if w.look(); w.asked() != n {
		t.Error("asked again at once")
	}
	for i := range 3 {
		w.clock = w.clock.Add(3 * time.Hour)
		if x = w.look(); i == 0 && kinds(x) != "" {
			t.Error("a person hears of it too early")
		}
	}
	if kinds(x) != "no_answer" {
		t.Fatalf("%+v", x)
	}
	w.house.SetFault(nil)
	w.clock = w.clock.Add(9 * time.Hour)
	if x = w.look(); kinds(x) != "" || x.Checked != 1 || x.NoAnswer != 0 {
		t.Errorf("%+v", x)
	}
}

// When dispatch or coverage is away, what was known stays, and the page says so.
func TestAway(t *testing.T) {
	w := start(t)
	w.book("Otis Ravenel", "1939-11-20", "P-MCR", "0EG4TE5MK73", "2027-01-02")
	w.look()
	good := w.desk.parts.dispatch
	w.desk.parts.dispatch = "http://127.0.0.1:1"
	if err := w.desk.look(t.Context()); err == nil {
		t.Fatal("no error")
	}
	if x := w.desk.work(func(string) bool { return true }); kinds(x) != "changed" || x.Trouble["BAY"] == "" {
		t.Errorf("%+v", x)
	}
	w.desk.parts.dispatch, w.desk.parts.coverage = good, "http://127.0.0.1:1"
	w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2027-01-02")
	if err := w.desk.look(t.Context()); err == nil || strings.Contains(err.Error(), "Pickering") {
		t.Error(err)
	}
	if x := w.desk.work(func(string) bool { return true }); x.NoAnswer != 1 || x.Trouble["BAY"] == "" {
		t.Errorf("%+v", x)
	}
}

func TestVerdicts(t *testing.T) {
	name := func(id string) string { return "Plan " + id }
	for want, x := range map[string]struct {
		b Booked
		a string
	}{
		"died":       {Booked{"Medicare", "medicare", "1"}, `{"complete":true,"death_date":"2026-12-20","covers":[{"payer_id":"MCR","kind":"medicare","member_id":"1"}]}`},
		"hospice":    {Booked{"Medicare", "medicare", "1"}, `{"complete":true,"hospice":true,"covers":[{"payer_id":"MCR","kind":"medicare","member_id":"1"}],"asked":[{"payer_id":"MCR","because":"the card names it"}]}`},
		"pays_first": {Booked{"Medicaid", "medicaid", "1"}, `{"complete":true,"covers":[{"payer_id":"MCD","kind":"texas_medicaid","member_id":"1"},{"payer_id":"MCR","kind":"medicare","member_id":"2"}],"asked":[{"payer_id":"MCD","because":"the card names it"}]}`},
		"person":     {Booked{"X", "commercial", "1"}, `{"problems":[{"code":"unknown_payer","why":"not in the setup"},{"code":"no_answer","why":"silent","try_again":true}]}`},
		"no_answer":  {Booked{"X", "commercial", "1"}, `{}`},
		"not_asked":  {Booked{}, `{"complete":true,"covers":[],"insurance_not_asked":true}`},
		"fine":       {Booked{"", "", "a-1"}, `{"complete":true,"covers":[{"payer_id":"COM","kind":"commercial","member_id":"A1"}]}`},
	} {
		var a answer
		if err := json.Unmarshal([]byte(x.a), &a); err != nil {
			t.Fatal(err)
		}
		if v := judge(x.b, &a, name); v.Kind != want {
			t.Errorf("%s: %+v", want, v)
		}
		if titles[want] == "" && want != "fine" {
			t.Errorf("no title for %s", want)
		}
	}
}

func TestPage(t *testing.T) {
	pub, private, _ := ed25519.GenerateKey(nil)
	keys := t.TempDir() + "/keys.txt"
	if err := os.WriteFile(keys, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := start(t)
	w.book("Otis Ravenel", "1939-11-20", "P-MCR", "0EG4TE5MK73", "2027-01-02")
	id := w.look().Findings[0].CheckID
	seen := w.desk.checks[id].AskedAt
	t.Setenv("LM_ACCESS_KEYS", keys)
	t.Setenv("LM_RECHECK_KEY", "a-key-for-programs-that-is-long")
	h := w.desk.site(door.FromEnv("recheck", "LM_RECHECK_KEY"), "")
	ask := func(h http.Handler, method, path string, form url.Values, set func(*http.Request)) (int, string) {
		r := httptest.NewRequest(method, "http://127.0.0.1:8995"+path, strings.NewReader(form.Encode()))
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "http://127.0.0.1:8995")
		}
		if set != nil {
			set(r)
		}
		a := httptest.NewRecorder()
		h.ServeHTTP(a, r)
		return a.Code, html.UnescapeString(a.Body.String())
	}
	as := func(agency string, may ...string) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "recheck", UserID: "ms", Name: "Maya Salinas", May: map[string][]string{agency: may}, Method: r.Method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", private))
		}
	}
	key := func(k string) func(*http.Request) {
		return func(r *http.Request) { r.SetBasicAuth("rounds", k) }
	}
	form := url.Values{"by": {"Somebody Else"}, "note": {"Called the son"}, "asked_at": {seen}}
	at := "/checks/" + id + "/done"
	if _, body := ask(h, "GET", "/", nil, as("BAY", look)); !strings.Contains(body, "Otis Ravenel") || !strings.Contains(body, "In force: Gulfstar Advantage") || strings.Contains(body, "<form") {
		t.Error("the page for somebody who may only look", body)
	}
	if _, body := ask(h, "GET", "/", nil, as("BAY", look, work)); !strings.Contains(body, "<form") || strings.Contains(body, "Your name") {
		t.Error("the page for somebody who may work")
	}
	if _, body := ask(h, "GET", "/", nil, as("CFA", look, work)); strings.Contains(body, "Ravenel") {
		t.Error("another agency sees the patient")
	}
	for agency, want := range map[string]int{"BAY": 1, "CFA": 0} {
		var got Work
		if _, body := ask(h, "GET", "/v1/work", nil, as(agency, look)); json.Unmarshal([]byte(body), &got) != nil || len(got.Findings) != want || len(got.ReadAt) != want {
			t.Errorf("%s sees %+v", agency, got)
		}
	}
	for _, x := range []struct {
		name, method, path string
		form               url.Values
		set                func(*http.Request)
		want               int
	}{
		{"nobody", "GET", "/", nil, nil, 401},
		{"health", "GET", "/healthz", nil, nil, 200},
		{"a program", "GET", "/v1/work", nil, key("a-key-for-programs-that-is-long"), 200},
		{"a wrong key", "GET", "/v1/work", nil, key("a-key-for-programs-that-is-lonG"), 401},
		{"may only look", "POST", at, form, as("BAY", look), 404},
		{"another agency", "POST", at, form, as("CFA", work), 404},
		{"no such check", "POST", "/checks/chk-1/done", form, as("BAY", work), 404},
		{"no note", "POST", at, url.Values{"asked_at": {seen}}, as("BAY", work), 422},
		{"an old page", "POST", at, url.Values{"note": {"x"}, "asked_at": {"2026-01-01T00:00:00Z"}}, as("BAY", work), 409},
		{"another page's form", "POST", at, form, func(r *http.Request) { as("BAY", work)(r); r.Header.Set("Origin", "http://evil.example") }, 403},
		{"another host name", "GET", "/", nil, func(r *http.Request) { as("BAY", look)(r); r.Host = "evil.example" }, 403},
		{"done", "POST", at, form, as("BAY", work), 303},
		{"done twice", "POST", at, form, as("BAY", work), 409},
	} {
		if code, body := ask(h, x.method, x.path, x.form, x.set); code != x.want {
			t.Errorf("%s: %d, want %d %.200s", x.name, code, x.want, body)
		}
	}
	w.again()
	if c := w.desk.checks[id]; c.DoneBy != "Maya Salinas" || c.Note != "Called the son" {
		t.Errorf("%+v", c)
	}
	if x := w.look(); kinds(x) != "" {
		t.Error("it is back")
	}
	// The month begins, the payer says the same: it stays closed. It says something else: open.
	w.clock = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if x := w.look(); kinds(x) != "" || w.desk.checks[id].AskedAt == seen {
		t.Errorf("%+v", x)
	}
	c := *w.desk.checks[id]
	c.AskedAt = seen
	if err := w.desk.save(c); err != nil {
		t.Fatal(err)
	}
	w.house.Policies = nil
	if x := w.look(); kinds(x) != "person" {
		t.Errorf("%+v", x)
	}
	t.Setenv("LM_ACCESS_KEYS", "")
	if _, body := ask(w.desk.site(door.FromEnv("recheck", "LM_RECHECK_KEY"), ""), "GET", "/", nil, nil); !strings.Contains(body, "Your name") {
		t.Error("alone on one computer nobody is asked for a name")
	}
}

func TestBook(t *testing.T) {
	dir := t.TempDir()
	open := func() (*Desk, error) { return openDesk(&Config{}, nil, dir, time.Now) }
	d, err := open()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := d.save(Check{CheckID: "chk-1", Tries: i}); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := os.OpenFile(d.file(), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"check_id":"chk-2","ag`)
	f.Close()
	if d, err = open(); err != nil || len(d.checks) != 1 || d.checks["chk-1"].Tries != 2 {
		t.Fatal(err, d)
	}
	if err := d.save(Check{CheckID: "chk-3"}); err != nil {
		t.Fatal(err)
	}
	if d, err = open(); err != nil || len(d.checks) != 2 {
		t.Fatal(err, d)
	}
	raw, _ := os.ReadFile(d.file())
	os.WriteFile(d.file(), append([]byte("damaged\n"), raw...), 0o600)
	if _, err = open(); err == nil {
		t.Error("damage in the middle was taken")
	}
}

func TestConfig(t *testing.T) {
	at := filepath.Join(t.TempDir(), "c.json")
	for body, ok := range map[string]bool{
		`{"test":true,"dispatch_url":"http://127.0.0.1:1"}`: true,
		`{"test":false}`: false,
		`{"test":true,"dispatch_url":"http://example.com:80"}`: false,
		`{"test":true,"coverage_url":"https://127.0.0.1:1"}`:   false,
		`{"test":true,"days_ahead":61}`:                        false,
		`{"test":true,"every":"soon"}`:                         false,
		`{"test":true,"every_day":1}`:                          false,
	} {
		os.WriteFile(at, []byte(body), 0o600)
		if _, err := readConfig(at); (err == nil) != ok {
			t.Errorf("%s: %v", body, err)
		}
	}
	if err := run(t.Context(), []string{"serve", "-addr", "0.0.0.0:8995", "-data", t.TempDir()}); err == nil {
		t.Error("it listens to the whole network")
	}
	if _, err := readConfig("recheck.example.json"); err != nil {
		t.Error(err)
	}
}

// Every field and every finding is in the README.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	var walk func(reflect.Type)
	walk = func(x reflect.Type) {
		for x.Kind() == reflect.Slice || x.Kind() == reflect.Pointer {
			x = x.Elem()
		}
		if x.Kind() != reflect.Struct {
			return
		}
		for i := range x.NumField() {
			n, _, _ := strings.Cut(x.Field(i).Tag.Get("json"), ",")
			if n != "" && n != "-" && !strings.Contains(doc, "`"+n+"`") && !strings.Contains(doc, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", x.Name(), n)
			}
			walk(x.Field(i).Type)
		}
	}
	walk(reflect.TypeOf(Work{}))
	walk(reflect.TypeOf(Config{}))
	for k := range titles {
		if !strings.Contains(doc, "`"+k+"`") {
			t.Errorf("finding %s is not in the README", k)
		}
	}
	for _, m := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(doc, -1) {
		if !json.Valid([]byte(m[1])) {
			t.Errorf("not JSON: %.60s", m[1])
		}
	}
}

// Two patients whose names begin alike: each is asked about with the own birth date.
func TestWhoIsWho(t *testing.T) {
	w := start(t)
	w.book("Dale Pickering Jr", "1970-01-01", "P-COM", "MH1", "2027-01-05")
	w.book("Dale Pickering", "1944-07-15", "P-MCR", "0EG4TE5MK71", "2027-01-02")
	if x := w.look(); kinds(x) != "person" || x.Findings[0].PatientName != "Dale Pickering Jr" {
		t.Errorf("%+v", x)
	}
	births := map[string]string{"P-COM": "19700101", "P-MCR": "19440715"}
	for _, q := range w.house.Heard() {
		if want := births[map[bool]string{true: "P-COM", false: "P-MCR"}[strings.Contains(q, "*COM01~")]]; !strings.Contains(q, want) && !strings.Contains(q, "MCD01") {
			t.Errorf("no %s in %s", want, q)
		}
	}
	// Dispatch goes away between the list and the search: no name in the error.
	front := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) }))
	defer front.Close()
	w.desk.parts.dispatch = front.URL
	if _, err := w.desk.parts.birth(t.Context(), "BAY", "PAT", "Dale Pickering"); err == nil || strings.Contains(err.Error(), "Pickering") {
		t.Error(err)
	}
}

func TestNewNumberIsAskedAnew(t *testing.T) {
	w := start(t)
	w.clock = time.Date(2027, 1, 1, 5, 30, 0, 0, time.UTC) // still December in Texas
	w.book("Jude Kettle", "1990-09-09", "P-MCD", "999", "2027-01-02")
	if x := w.look(); kinds(x) != "new_number" {
		t.Fatalf("%+v", x)
	}
	n := w.asked()
	if _, err := w.db.Exec(t.Context(), `UPDATE trips SET member_id='502000002'`); err != nil {
		t.Fatal(err)
	}
	if x := w.look(); kinds(x) != "" || w.asked() == n {
		t.Errorf("%+v", x)
	}
	n = w.asked()
	w.clock = w.clock.Add(time.Hour) // January now
	if w.look(); w.asked() == n {
		t.Error("asked in December by the agency's clock, and not again in January")
	}
}
