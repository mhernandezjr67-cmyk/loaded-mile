package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/approvals/door"
	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/pretend"
	"loadedmile/coverage/serve"
	"loadedmile/coverage/status"
	dispatchapi "loadedmile/dispatch/api"
	dispatch "loadedmile/dispatch/core"
	"loadedmile/ops/pg"
)

var noon = time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC)

// world is the real dispatch with its database, the real coverage part, and a
// made-up plan behind it.
type world struct {
	t      *testing.T
	desk   *Desk
	site   string
	db     *pgxpool.Pool
	plan   *pretend.House
	block  bool // coverage cannot be reached
	lose   bool // coverage hears the question and its answer is lost
	mu     sync.Mutex
	dir    string
	config *Config
	clock  *time.Time
}

// now moves the time for every part.
func (w *world) now(t time.Time) { *w.clock = t }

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
		dir, err := os.MkdirTemp("", "approvals-")
		if err != nil {
			shared.err = err
			return
		}
		os.Chmod(dir, 0o755) //nolint:errcheck // when root runs this, the database runs as somebody else
		shared.err = func() error {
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
			shared.dsn, err = s.Ensure(context.Background(), "approvals_dispatch", secret)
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
	clock := noon
	w := &world{t: t, dir: t.TempDir(), clock: &clock}
	var err error
	if w.db, err = pgxpool.New(ctx, database(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.db.Close)
	if _, err := w.db.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	s := dispatch.New(w.db)
	s.Now = func() time.Time { return clock }
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO agencies (agency_id, name, timezone, autopilot) VALUES ('BAY','Bayline EMS (made up)','America/Chicago',false),('CFA','Cedar Fork (made up)','America/Chicago',false)`,
		`INSERT INTO rates VALUES ('BAY','BLS',42500,1185),('BAY','ALS',68500,1395),('BAY','WC',4500,275),('BAY','CCT',142000,1875),('CFA','BLS',42500,1185)`,
		`INSERT INTO staff (staff_id, agency_id, name, role) VALUES ('DSP','BAY','Dana Desk (made up)','dispatcher'),('DSC','CFA','Cleo Desk (made up)','dispatcher')`,
		`INSERT INTO places VALUES ('BASE','BAY','Station','base','1 Example Road',29.76,-95.36),('HOME','BAY','Oak Meadow Nursing','nursing_home','2 Example Road',29.7,-95.5),('DIAL','BAY','Sample Dialysis','dialysis','3 Example Road',29.8,-95.4)`,
		`INSERT INTO places VALUES ('CBASE','CFA','Station','base','1 Example Road',29.76,-95.36),('CHOME','CFA','Pine Home','nursing_home','2 Example Road',29.7,-95.5),('CDIAL','CFA','Sample Clinic','clinic','3 Example Road',29.8,-95.4)`,
		`INSERT INTO payers VALUES ('P-ADV','BAY','Live Oak Advantage','commercial','non_emergency'),('P-GPH','BAY','Gulf Prairie Health','commercial','never'),('P-MCR','BAY','Medicare Part B','medicare','repeat'),('P-UNI','BAY','Harbor Union Plan','commercial','never'),('P-ODD','BAY','Somebody Else','commercial','non_emergency'),('C-ADV','CFA','Live Oak Advantage','commercial','non_emergency')`,
	} {
		if _, err := w.db.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	board := httptest.NewServer(dispatchapi.Handler(s))
	t.Cleanup(board.Close)

	t.Setenv("APPROVALS_TEST_PASSWORD", "made-up")
	w.plan = &pretend.House{User: "pretend", Password: "made-up"}
	house := httptest.NewServer(w.plan)
	t.Cleanup(house.Close)
	c := &check.Config{Test: true, SenderID: "PRETENDBILL", Connector: link.Settings{URL: house.URL + "/", Username: "pretend", PasswordEnv: "APPROVALS_TEST_PASSWORD", TimeoutSeconds: 10}}
	for _, a := range []string{"BAY", "CFA"} {
		c.Agencies = append(c.Agencies, check.Agency{AgencyID: a, Name: a, NPI: "1234567893"})
	}
	for _, p := range [][3]string{{"ADV", "Live Oak Advantage", "medicare_advantage"}, {"GPH", "Gulf Prairie Health", "commercial"}, {"UNI", "Harbor Union Plan", "commercial"}} {
		c.Payers = append(c.Payers, check.Payer{PayerID: p[0], Name: p[1], Kind: p[2], OfficeAllyID: "OA" + p[0], AskAs: "PL" + p[0], ReceiverID: "HUB", Ask: "when_named", Searches: [][]string{{"member_id", "last_name", "first_name", "birth_date"}}, PastDays: 900, FutureDays: 60, Auth: &check.AuthSetup{AskAs: "PL" + p[0], ReceiverID: "HUB", DateCode: "AAH", Inquiry: map[string]string{"ADV": "51"}[p[0]]}})
	}
	l, err := link.From(c)
	if err != nil {
		t.Fatal(err)
	}
	store, err := serve.Open(filepath.Join(w.dir, "coverage"))
	if err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return clock }
	real := serve.Handler(&check.Checker{Config: c, Carrier: l, Now: now, Keep: store.Keep, Rulings: store.Rulings}, &status.Asker{Config: c, Carrier: l, Now: now, Keep: store.KeepStatus}, &auth.Desk{Config: c, Carrier: l, Now: now, Keep: store.KeepAuth, Log: store.LogAuth}, store)
	real = serve.Locked(real)
	front := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		block, lose := w.block, w.lose
		w.mu.Unlock()
		if block {
			rw.WriteHeader(502)
			return
		}
		if lose {
			real.ServeHTTP(httptest.NewRecorder(), r)
			rw.WriteHeader(502)
			return
		}
		real.ServeHTTP(rw, r)
	}))
	t.Cleanup(front.Close)

	setup := filepath.Join(w.dir, "setup.json")
	payers := `[{"payer_id":"ADV","name":"Live Oak Advantage","kind":"medicare_advantage","authorization_for_non_emergency":true},{"payer_id":"GPH","name":"Gulf Prairie Health","kind":"commercial","authorization_for_non_emergency":true},{"payer_id":"UNI","name":"Harbor Union Plan","kind":"commercial","authorization_for_non_emergency":false},{"payer_id":"MCR","name":"Medicare Part B","kind":"medicare","authorization_for_non_emergency":true}]`
	if err := os.WriteFile(setup, []byte(`{"agencies":[{"agency_id":"BAY","timezone":"America/Chicago","billing":{"name":"Bayline EMS (made up)"},"payers":`+payers+`},{"agency_id":"CFA","timezone":"America/Chicago","billing":{"name":"Cedar Fork (made up)"},"payers":`+payers+`}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	conf, _ := json.Marshal(map[string]any{"test": true, "dispatch_url": board.URL, "coverage_url": front.URL, "app_setup": setup, "dispatchers": map[string]string{"BAY": "DSP", "CFA": "DSC"}})
	path := filepath.Join(w.dir, "c.json")
	if err := os.WriteFile(path, conf, 0o600); err != nil {
		t.Fatal(err)
	}
	if w.config, err = readConfig(path); err != nil {
		t.Fatal(err)
	}
	if err := w.config.readSetup(); err != nil {
		t.Fatal(err)
	}
	w.again()
	page := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.desk.site(door.FromEnv("approvals", "LM_APPROVALS_KEY"), "").ServeHTTP(rw, r)
	}))
	t.Cleanup(page.Close)
	w.site = page.URL
	return w
}

// again starts the desk from what is on disk, as after a crash.
func (w *world) again() {
	w.t.Helper()
	b, err := openBook(filepath.Join(w.dir, "data"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.desk = &Desk{conf: w.config, book: b, parts: newParts(w.config), now: func() time.Time { return *w.clock }}
}

func (w *world) set(block, lose bool) {
	w.mu.Lock()
	w.block, w.lose = block, lose
	w.mu.Unlock()
}

func (w *world) look() {
	w.t.Helper()
	if err := w.desk.look(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
}

var people = 0

// book books a ride there and back with the real dispatch.
func (w *world) book(agency, payer string, in int, patient string) string {
	w.t.Helper()
	pre, dsp := "", "DSP"
	if agency == "CFA" {
		pre, dsp = "C", "DSC"
	}
	at := noon.AddDate(0, 0, in)
	b := map[string]any{"priority": "scheduled", "level": "BLS", "caller_name": "Sample", "caller_phone": "555-0100", "origin_id": pre + "HOME", "destination_id": pre + "DIAL", "pickup_at": at.Format(time.RFC3339), "appointment_at": at.Add(time.Hour).Format(time.RFC3339),
		"return": map[string]any{"pickup_at": at.Add(4 * time.Hour).Format(time.RFC3339), "will_call": false}, "reason": "Dialysis for end-stage kidney disease", "why_ambulance": "Cannot sit upright, needs a stretcher", "payer_id": payer, "member_id": "M123456"}
	if patient != "" {
		b["patient_id"] = patient
	} else {
		people++
		b["new_patient"] = map[string]any{"name": fmt.Sprintf("Pat Sample%d", people), "birth_date": "1950-02-03", "weight_lb": 180}
	}
	raw, _ := json.Marshal(b)
	req, _ := http.NewRequest("POST", w.config.Dispatch+"/api/agencies/"+agency+"/trips", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", dsp)
	req.SetBasicAuth("test", os.Getenv("LM_DISPATCH_KEY"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out) //nolint:errcheck // shown below
	if resp.StatusCode/100 != 2 {
		w.t.Fatal(resp.StatusCode, out)
	}
	var id string
	if err := w.db.QueryRow(w.t.Context(), "SELECT patient_id FROM trips WHERE agency_id=$1 ORDER BY created_at DESC, trip_id LIMIT 1", agency).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func full(name string) Person {
	return Person{LastName: name, FirstName: "Pat", BirthDate: "1950-02-03", Sex: "F", MemberID: "M123456", Diagnoses: []string{"N18.6", "Z99.2"}, Reason: "Cannot sit upright, needs a stretcher", Stretcher: true,
		Cert: Cert{"PCS-1", "Dr. Ina Sample", "2026-06-10", true}}
}

var ends = [2]Place{{"N", "Oak Meadow Nursing", "2 Example Road", "Houston", "TX", "77001"}, {"J", "Sample Dialysis", "3 Example Road", "Houston", "TX", "77002"}}

func (w *world) only() Series {
	w.t.Helper()
	l := w.desk.list(func(string) bool { return true })
	if len(l.Series) != 1 {
		w.t.Fatalf("%d series wait, not 1: %+v", len(l.Series), l.Series)
	}
	return l.Series[0]
}

func (w *world) count(sql string, args ...any) (n int) {
	w.t.Helper()
	if err := w.db.QueryRow(w.t.Context(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return
}

// The whole way: two round trips of one patient, one question, one number, and
// dispatch ties it to all four rides.
func TestApproved(t *testing.T) {
	w := start(t)
	p := w.book("BAY", "P-ADV", 2, "")
	w.book("BAY", "P-ADV", 4, p)
	w.book("BAY", "P-UNI", 3, "") // its contract wants nothing
	w.look()
	s := w.only()
	if len(s.Trips) != 4 || !s.RoundTrip || s.From != "2026-06-17" || s.To != "2026-06-19" || s.PayerID != "ADV" || len(s.Missing) == 0 {
		t.Fatalf("%+v", s)
	}
	if _, err := w.desk.open(t.Context(), s.Key, "Dana"); err == nil || len(w.plan.Heard()) != 0 {
		t.Fatal("a question went out with facts missing", err)
	}
	if err := w.desk.keep(&s, full("Sample1"), ends); err != nil {
		t.Fatal(err)
	}
	if s = w.only(); len(s.Missing) != 0 {
		t.Fatal("still missing:", s.Missing)
	}
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != "approved" || a.Number == "" || !a.InBook || a.By != "Dana" || a.Request.Rides != 4 || !a.Request.Repetitive {
		t.Fatalf("%+v", a)
	}
	if n := w.count("SELECT count(*) FROM trips WHERE auth_id IS NOT NULL"); n != 4 {
		t.Errorf("dispatch tied the number to %d rides, not 4", n)
	}
	w.look()
	if l := w.desk.list(func(string) bool { return true }); len(l.Series) != 0 || len(w.plan.Heard()) != 1 {
		t.Errorf("%d still wait, and the plan was asked %d times", len(l.Series), len(w.plan.Heard()))
	}
	// A ride booked later is a new question. What was typed in is still known.
	w.book("BAY", "P-ADV", 9, p)
	w.look()
	if s = w.only(); len(s.Trips) != 2 || len(s.Missing) != 0 {
		t.Errorf("%+v", s)
	}
}

// Dispatch says "never" for this plan, and its contract says every planned ride.
func TestContractCounts(t *testing.T) {
	w := start(t)
	w.book("BAY", "P-GPH", 2, "")
	w.book("BAY", "P-MCR", 2, "") // one round trip is not repeating, and Medicare is not asked from here
	w.book("BAY", "P-ODD", 2, "")
	w.look()
	l := w.desk.list(func(string) bool { return true })
	got := map[string]string{}
	for _, s := range l.Series {
		got[s.Payer] = s.Closed
	}
	if len(got) != 2 || got["Gulf Prairie Health"] != "" || !strings.Contains(got["Somebody Else"], "setup") {
		t.Errorf("%q", got)
	}
}

func TestLostAnswers(t *testing.T) {
	w := start(t)
	w.book("BAY", "P-ADV", 2, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	w.set(false, true) // the plan is asked, and we never hear it
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil || a.Status != "asking" || a.Trouble == "" {
		t.Fatal(a, err)
	}
	w.again() // and the program dies
	w.set(true, false)
	if err := w.desk.look(t.Context()); err == nil {
		t.Error("nobody was told that coverage is away")
	}
	if l := w.desk.list(func(string) bool { return true }); len(l.Asks) != 1 || l.Away["BAY"] == "" {
		t.Errorf("%+v", l)
	}
	w.set(false, false)
	w.again()
	w.look()
	b := w.desk.ask(a.ID)
	if b.Status != "approved" || !b.InBook || b.Trouble != "" {
		t.Fatalf("%+v", b)
	}
	if n := len(w.plan.Heard()); n != 1 {
		t.Errorf("the plan was asked %d times", n)
	}
	if n := w.count("SELECT count(*) FROM authorizations"); n != 1 {
		t.Errorf("dispatch has the number %d times", n)
	}
	// It dies after dispatch has the number and before we wrote that down.
	if err := w.desk.change(a.ID, func(x *Ask) { x.InBook = false }); err != nil {
		t.Fatal(err)
	}
	w.again()
	w.look()
	if n := w.count("SELECT count(*) FROM authorizations"); n != 1 || !w.desk.ask(a.ID).InBook {
		t.Errorf("after a crash dispatch has the number %d times", n)
	}
}

// The plan's yes comes when the rides have been driven already.
func TestLate(t *testing.T) {
	w := start(t)
	w.book("BAY", "P-ADV", 1, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	w.set(true, false)
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil || a.Status != "asking" {
		t.Fatal(a, err)
	}
	w.set(false, false)
	w.now(noon.AddDate(0, 0, 5))
	w.look()
	if n := w.count("SELECT count(*) FROM trips WHERE auth_id IS NOT NULL"); n != 2 || !w.desk.ask(a.ID).InBook {
		t.Errorf("%d rides have the number", n)
	}
}

// Dispatch has no rule for this plan and never says that it has the number.
func TestNoRuleInDispatch(t *testing.T) {
	w := start(t)
	w.book("BAY", "P-GPH", 2, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil || !a.InBook {
		t.Fatal(a, err)
	}
	if err := w.desk.change(a.ID, func(x *Ask) { x.InBook = false }); err != nil {
		t.Fatal(err)
	}
	w.again()
	var all sync.WaitGroup
	for range 6 {
		all.Go(func() { w.desk.look(context.Background()) }) //nolint:errcheck // counted below
	}
	all.Wait()
	if n := w.count("SELECT count(*) FROM authorizations"); n != 1 {
		t.Errorf("dispatch has the number %d times", n)
	}
	if l := w.desk.list(func(string) bool { return true }); len(l.Series) != 0 || len(w.plan.Heard()) != 1 {
		t.Errorf("the rides came back: %+v", l.Series)
	}
}

// Both other parts stand behind the shared sign-in and let in only programs.
func TestLockedDoors(t *testing.T) {
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("k1 "+base64.StdEncoding.EncodeToString(public)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_DISPATCH_KEY", "a-made-up-key-of-dispatch-1")
	t.Setenv("LM_COVERAGE_KEY", "a-made-up-key-of-coverage-2")
	w := start(t)
	resp, err := http.Get(w.config.Dispatch + "/api/agencies/BAY/billing?from=2026-06-15&to=2026-06-20")
	if err != nil || resp.StatusCode != 401 {
		t.Fatal("dispatch is open to anybody", err)
	}
	resp.Body.Close()
	w.book("BAY", "P-ADV", 2, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	if a, err := w.desk.open(t.Context(), s.Key, "Dana"); err != nil || a.Status != "approved" || !a.InBook {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestPending(t *testing.T) {
	w := start(t)
	w.plan.Approve = func(string) []string { return []string{"HCR*A4", "REF*NT*CASE77"} }
	w.book("BAY", "P-ADV", 2, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil || a.Status != "pending" || a.PlanFile != "CASE77" {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := w.desk.open(t.Context(), s.Key, "Eve"); err == nil {
		t.Error("the same rides were asked about twice")
	}
	for _, bad := range []Word{{Decision: "approved", Reason: "Letter"}, {Decision: "maybe", Reason: "Letter"}, {Decision: "denied"}} {
		if _, err := w.desk.decide(t.Context(), a.ID, bad); err == nil {
			t.Errorf("taken: %+v", bad)
		}
	}
	w.set(false, true) // coverage takes the word, and its answer is lost
	yes := Word{"approved", "PA77", "2026-06-17", "2026-06-17", "Dana", "Letter of June 15"}
	if _, err := w.desk.decide(t.Context(), a.ID, yes); err == nil {
		t.Error("nobody was told")
	}
	w.set(false, false)
	if a, err = w.desk.decide(t.Context(), a.ID, yes); err != nil || a.Status != "approved" || a.Number != "PA77" || !a.InBook {
		t.Fatalf("%+v %v", a, err)
	}
	if n := w.count("SELECT count(*) FROM trips WHERE auth_id IS NOT NULL"); n != 2 {
		t.Errorf("%d rides have the number", n)
	}
	if _, err := w.desk.decide(t.Context(), a.ID, yes); err == nil {
		t.Error("a settled question was settled again")
	}
}

// The plan is asked once a day where it stands, and says yes on the second one.
func TestFollow(t *testing.T) {
	w := start(t)
	w.plan.Approve = func(string) []string { return []string{"HCR*A4", "REF*NT*CASE77"} }
	w.book("BAY", "P-ADV", 6, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil || a.Status != "pending" {
		t.Fatalf("%+v %v", a, err)
	}
	asked := 0
	head := []string{"HL*4*3*EV*1"}
	tail := []string{"REF*NT*CASE77", "DTP*AAH*RD8*20260621-20260621", "HL*5*4*SS*0", "SV1*HC:A0428:NJ**UN*1", "HL*6*4*SS*0", "SV1*HC:A0428:JN**UN*1"}
	w.plan.Inquire = func(string) []string {
		asked++
		if asked == 1 {
			return slices.Concat(head, []string{"HCR*A4**0U"}, tail)
		}
		return slices.Concat(head, []string{"HCR*A1*AU55"}, tail)
	}
	w.look()
	w.look()
	if asked != 0 {
		t.Error("it was asked again the same day")
	}
	for i := 1; i <= 2; i++ {
		w.now(noon.AddDate(0, 0, i))
		w.look()
		w.look()
		if asked != i {
			t.Errorf("day %d: asked %d times", i, asked)
		}
		if x := w.desk.ask(a.ID); i == 1 && (x.Status != "pending" || x.LookedOn != "2026-06-16" || x.Looked == "") {
			t.Errorf("%+v", x)
		}
	}
	if a = w.desk.ask(a.ID); a.Status != "approved" || a.Number != "AU55" || !a.InBook {
		t.Errorf("%+v", a)
	}
	if n := w.count("SELECT count(*) FROM trips WHERE auth_id IS NOT NULL"); n != 2 {
		t.Errorf("%d rides have the number", n)
	}
}

// This plan answers no such question by computer, and says so.
func TestCannotFollow(t *testing.T) {
	w := start(t)
	w.plan.Approve = func(string) []string { return []string{"HCR*A4"} }
	w.book("BAY", "P-GPH", 6, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil {
		t.Fatal(err)
	}
	w.now(noon.AddDate(0, 0, 1))
	w.look()
	if a = w.desk.ask(a.ID); a.Status != "pending" || !strings.Contains(a.Looked, "call") {
		t.Errorf("%+v", a)
	}
	// Somebody enters the word in coverage, and not here.
	if err := w.desk.parts.decide(t.Context(), a.ID, Word{"approved", "PA9", "2026-06-21", "2026-06-21", "Eve", "Phone"}, "2026-06-16"); err != nil {
		t.Fatal(err)
	}
	w.now(noon.AddDate(0, 0, 2))
	w.look()
	if a = w.desk.ask(a.ID); a.Status != "approved" || a.Number != "PA9" || !a.InBook {
		t.Errorf("%+v", a)
	}
}

// After a no, the same rides may be asked about again, under a new number.
func TestDenied(t *testing.T) {
	w := start(t)
	w.plan.Approve = func(string) []string { return []string{"HCR*A3**0T"} }
	w.book("BAY", "P-ADV", 2, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	a, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != "denied" {
		t.Fatalf("%+v", a)
	}
	w.plan.Approve = nil
	w.look()
	s = w.only()
	b, err := w.desk.open(t.Context(), s.Key, "Dana")
	if err != nil || b.ID == a.ID || b.Status != "approved" {
		t.Fatalf("%+v %v", b, err)
	}
}

func TestTwoAtOnce(t *testing.T) {
	w := start(t)
	w.book("BAY", "P-ADV", 2, "")
	w.look()
	s := w.only()
	if err := w.desk.keep(&s, full("Sample9"), ends); err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	good := make(chan string, 8)
	for range 8 {
		all.Go(func() {
			if a, err := w.desk.open(context.Background(), s.Key, "Dana"); err == nil {
				good <- a.ID
			}
		})
	}
	all.Wait()
	if len(good) != 1 || len(w.plan.Heard()) != 1 {
		t.Errorf("%d questions, %d heard by the plan", len(good), len(w.plan.Heard()))
	}
}

func TestPages(t *testing.T) {
	w := start(t)
	w.book("BAY", "P-ADV", 2, "")
	w.look()
	s := w.only()
	get := func(path string) (int, string) {
		resp, err := http.Get(w.site + path)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body(resp)
	}
	if code, page := get("/"); code != 200 || !strings.Contains(page, "things are missing") || !strings.Contains(page, "Live Oak Advantage") {
		t.Error(code, page)
	}
	form := url.Values{"by": {"Dana"}, "do": {"ask"}, "last_name": {"Sample<b>"}, "first_name": {"Pat"}, "birth_date": {"1950-02-03"}, "sex": {"F"}, "member_id": {"M1"}, "diagnoses": {"n18.6, z99.2"}, "reason": {"Cannot sit"}, "stretcher": {"on"}}
	post := func(path string, f url.Values) (int, string) {
		resp, err := http.PostForm(w.site+path, f)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body(resp)
	}
	code, page := post("/series/"+s.Key, form)
	if code != 422 || !strings.Contains(page, "Still missing") || !strings.Contains(page, "Sample&lt;b&gt;") || strings.Contains(page, "Sample<b>") {
		t.Error("a half filled form must be kept, and say what is missing:", code)
	}
	if len(w.plan.Heard()) != 0 {
		t.Error("the plan was asked with facts missing")
	}
	form.Set("last_name", "Sample")
	for i, n := range []string{"from_", "to_"} {
		e := ends[i]
		for k, v := range map[string]string{"letter": e.Letter, "name": e.Name, "street": e.Street, "city": e.City, "state": "tx", "zip": e.Zip} {
			form.Set(n+k, v)
		}
	}
	form.Set("document_id", "PCS-1")
	form.Set("signer_name", "Dr. Ina Sample")
	form.Set("signed_on", "2026-06-10")
	form.Set("certifies", "on")
	if code, page = post("/series/"+s.Key, form); code != 200 || !strings.Contains(page, "Approved") || !strings.Contains(page, "Dispatch has it") {
		t.Error(code, page)
	}
	if code, _ = get("/series/" + s.Key); code != 404 {
		t.Error("the ride is still there to be asked about:", code)
	}
	// Another website, and another name for this computer.
	req, _ := http.NewRequest("POST", w.site+"/series/"+s.Key, strings.NewReader("by=Mallory"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://elsewhere.example")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Error("another website could post", err)
	}
	req, _ = http.NewRequest("GET", w.site+"/v1/work", nil)
	req.Host = "elsewhere.example"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Error("another name could read", err)
	}
}

// The same patient's number in another agency stays out of sight.
func TestAgenciesApart(t *testing.T) {
	w := start(t)
	w.book("BAY", "P-ADV", 2, "")
	w.book("CFA", "C-ADV", 2, "")
	w.look()
	l := w.desk.list(func(a string) bool { return a == "CFA" })
	if len(l.Series) != 1 || l.Series[0].AgencyID != "CFA" || l.Looked["BAY"] != "" {
		t.Errorf("%+v", l)
	}
}

func TestMissing(t *testing.T) {
	s := &Series{Level: "BLS", From: "2026-06-17", Trips: []string{"a", "b", "c"}}
	good, two := full("Sample"), [2]*Place{&ends[0], &ends[1]}
	if m := missing(s, &good, two, "2026-06-15"); len(m) != 0 {
		t.Fatal(m)
	}
	for name, f := range map[string]func(p *Person, s *Series, e *[2]*Place){
		"birth date":    func(p *Person, _ *Series, _ *[2]*Place) { p.BirthDate = "1950-02-30" },
		"sex":           func(p *Person, _ *Series, _ *[2]*Place) { p.Sex = "" },
		"diagnosis":     func(p *Person, _ *Series, _ *[2]*Place) { p.Diagnoses = []string{"kidney"} },
		"certification": func(p *Person, _ *Series, _ *[2]*Place) { p.Cert.SignedOn = "2026-06-16" }, // tomorrow
		"needed":        func(p *Person, _ *Series, _ *[2]*Place) { p.Cert.Certifies = false },
		"newer":         func(p *Person, _ *Series, _ *[2]*Place) { p.Cert.SignedOn = "2026-04-17" }, // 61 days before
		"address":       func(_ *Person, _ *Series, e *[2]*Place) { e[1] = &Place{Letter: "J", Name: "X"} },
		"level":         func(_ *Person, s *Series, _ *[2]*Place) { s.Level = "WC" },
	} {
		p, q, e := full("Sample"), *s, two
		f(&p, &q, &e)
		if m := missing(&q, &p, e, "2026-06-15"); len(m) != 1 || !strings.Contains(m[0], name) {
			t.Errorf("%s: %q", name, m)
		}
	}
	if m := missing(s, nil, [2]*Place{}, "2026-06-15"); !slices.Contains(m, "the birth date") {
		t.Error(m)
	}
}

func body(r *http.Response) string {
	defer r.Body.Close()
	var b strings.Builder
	buf := make([]byte, 8192)
	for {
		n, err := r.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}
