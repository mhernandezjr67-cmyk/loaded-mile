package flow_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

// These tests need a real PostgreSQL. Each makes its own agency, so they can
// share a database. Set TEST_DATABASE_URL to an owner login.

type world struct {
	*Service
	t        *testing.T
	ctx      context.Context
	agency   string
	now      time.Time
	house    *pretend.House
	patients *pretend.Patients
	biller   User
	manager  User
	n        int
}

var migrate sync.Once

func setup(t *testing.T, f pretend.Faults) *world {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("set TEST_DATABASE_URL to run")
	}
	ctx := context.Background()
	migrate.Do(func() {
		if err := Migrate(ctx, dsn); err != nil {
			t.Fatal(err)
		}
	})
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.DB.Close)
	w := &world{Service: s, t: t, ctx: ctx, agency: strings.ToLower(NewID("t")), now: time.Date(2026, 12, 30, 16, 0, 0, 0, time.UTC),
		house: pretend.NewHouse(f), patients: pretend.NewPatients(f)}
	s.Now = func() time.Time { return w.now }
	s.Tune = Tune{Lease: 400 * time.Millisecond, Send: 100 * time.Millisecond, Margin: 50 * time.Millisecond, Cool: 50 * time.Millisecond}
	srv := httptest.NewServer(pretend.Handler(w.house, w.patients))
	t.Cleanup(srv.Close)
	w.ok(s.AddAgency(ctx, w.agency, "Test EMS", "9000000015", ExamplePrices, []string{"IV access"}))
	if s.Out, err = NewRemote(srv.URL, srv.URL, map[string]string{w.agency: pretend.Key(w.agency)}); err != nil {
		t.Fatal(err)
	}
	for role, to := range map[string]*User{"biller": &w.biller, "manager": &w.manager} {
		id := NewID("usr")
		_, err := s.DB.Exec(ctx, "INSERT INTO users (user_id, email, name, password_hash, totp_secret) VALUES ($1,$1,$2,'x','x')", id, role)
		w.ok(err)
		*to = User{ID: id, Name: role, Role: role}
	}
	return w
}

func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) wants(err error, code string) {
	w.t.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		w.t.Fatalf("got %v, want problem %q", err, code)
	}
}

type obj = map[string]any

// trip is a clean 911 trip billed to Medicare. member decides what the payer does.
func (w *world) trip(id, member string, change func(obj)) obj {
	home := obj{"street": "1 Example St", "city": "Pecan", "state": "TX", "zip": "75000"}
	t := obj{"agency_id": w.agency, "trip_id": id, "date_of_service": "2026-12-28", "pickup_time": "09:05", "vehicle": "ground", "outcome": "transported",
		"patient": obj{"first_name": "Pat", "last_name": "Example" + id, "birth_date": "1950-02-03", "address": home, "language": "en"},
		"call":    obj{"immediate_response": true}, "care": obj{"procedures": []any{obj{"name": "Splinting"}}},
		"origin": obj{"kind": "residence", "address": home}, "destination": obj{"kind": "hospital", "address": home},
		"nearest_appropriate": true, "mileage": obj{"charted_miles": 9.4}, "necessity": obj{"why_other_transport_unsafe": "hip fracture"},
		"signature": obj{"kind": "patient", "authorizes_billing": true},
		"payers":    []any{obj{"kind": "medicare", "name": "Medicare Part B", "member_id": member}}}
	if change != nil {
		change(t)
	}
	return t
}

func (w *world) post(t obj) (Status, error) {
	w.n++
	raw, _ := json.Marshal(obj{"message_id": fmt.Sprint("m-", w.n), "trip": t})
	return w.postRaw(raw)
}

func (w *world) postRaw(raw []byte) (st Status, err error) {
	out, err := w.TakeTrip(w.ctx, w.agency, raw)
	json.Unmarshal(out, &st)
	return st, err
}

func (w *world) take(id, member string, change func(obj)) {
	w.t.Helper()
	_, err := w.post(w.trip(id, member, change))
	w.ok(err)
}

// idle works until nothing is due right now.
func (w *world) idle() {
	w.t.Helper()
	for range 10000 {
		w.ok(w.PullPatientEvents(w.ctx, w.agency))
		did, err := w.Step(w.ctx, w.agency)
		w.ok(err)
		if !did {
			return
		}
	}
	w.t.Fatal("the work never ends")
}

func (w *world) days(n int) {
	w.t.Helper()
	for range n {
		w.now = w.now.AddDate(0, 0, 1)
		w.idle()
	}
}

func (w *world) see(id string) *Status {
	w.t.Helper()
	st, err := w.Status(w.ctx, w.agency, id)
	w.ok(err)
	return st
}

// at checks where a trip stands: "stage", "stage/reason" or "finished/outcome".
func (w *world) at(id, want string) *Status {
	w.t.Helper()
	st := w.see(id)
	got := st.Stage
	if st.Waiting != nil {
		got += "/" + st.Waiting.Reason
	} else if st.Outcome != "" {
		got += "/" + st.Outcome
	}
	if got != want {
		w.t.Fatalf("%s is at %s, want %s: %+v %+v", id, got, want, st, st.Waiting)
	}
	return st
}

func (w *world) act(id string, who User, action string, f Form) error {
	return w.Act(w.ctx, w.agency, id, who, action, f)
}

// billed counts what reached payers and was accepted, by claim or appeal. A
// worker serves every agency, so other tests' trips are left out.
func (w *world) billed(kind string) (n int) {
	for _, r := range w.house.Received() {
		if r.AgencyID == w.agency && r.Kind == kind && r.Answer.Status == "accepted" {
			n++
		}
	}
	return
}

func (w *world) sql(sql string, args ...any) error {
	return w.In(w.ctx, w.agency, func(t *Tx) error { _, err := t.Exec(w.ctx, sql, args...); return err })
}

func (w *world) count(sql string) (n int) {
	w.t.Helper()
	w.ok(w.In(w.ctx, w.agency, func(t *Tx) error { return t.QueryRow(w.ctx, sql, w.agency).Scan(&n) }))
	return
}

// ---- The whole way through ----

func TestEveryKindOfTrip(t *testing.T) {
	w := setup(t, pretend.Faults{})
	made := pretend.Trips(w.agency, 60, 3, w.now)
	want := 0
	for _, m := range made {
		_, err := w.post(m.Trip)
		w.ok(err)
		want += m.Payers
	}
	w.idle()
	for _, m := range made { // the late papers come in
		if m.Later != nil {
			_, err := w.post(m.Later)
			w.ok(err)
		}
	}
	w.days(80)
	for _, m := range made {
		st := w.see(m.Trip["trip_id"].(string))
		reason := ""
		if st.Waiting != nil {
			reason = st.Waiting.Reason
		}
		if !m.Right(st.Outcome, reason) {
			t.Errorf("%s: got %q %q at %s, want %q %q (%+v)", m.Kind, st.Outcome, reason, st.Stage, m.Outcome, m.Reason, st.Waiting)
		}
	}
	if got := w.billed("claim"); got != want {
		t.Errorf("payers got %d claims, want %d", got, want)
	}
}

func TestStagesInOrder(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-PAID", nil)
	w.days(40)
	st := w.at("A", "finished/paid_by_patient")
	d, err := w.Detail(w.ctx, w.agency, "A")
	w.ok(err)
	var path []string
	for i := len(d.Log) - 1; i >= 0; i-- {
		var m struct{ To string }
		json.Unmarshal([]byte(d.Log[i].Detail), &m)
		if d.Log[i].Action == "moved" {
			path = append(path, m.To)
		}
	}
	if got := strings.Join(path, " "); got != "qa authorization insurance_review coding filing transmission awaiting_payment invoicing" {
		t.Fatal(got)
	}
	// 9.4 miles at $22.00 is $206.80, plus $1,150.00.
	if st.Claims[0].ChargeCents != 135680 {
		t.Fatal(st.Claims[0].ChargeCents)
	}
	b := w.patients.Balances()[w.agency+"/A"]
	if m := b.Amounts; m.Charge != 135680 || m.InsurancePaid+m.Adjustment+m.PatientResponsibility != m.Charge || b.Coverage.Type != "medicare" || b.Lines[1].Quantity != "9.4" {
		t.Fatalf("%+v", b)
	}
}

// ---- Never bills twice ----

func TestCrashAtEveryPointOfASend(t *testing.T) {
	// A worker dies at each point around sending. Whatever happened, the payer
	// must end up with exactly one claim.
	for name, f := range map[string]struct {
		arrives bool
		faults  pretend.Faults
	}{
		"died before the claim left":     {false, pretend.Faults{}},
		"died after the claim arrived":   {true, pretend.Faults{}},
		"the reply is lost":              {false, pretend.Faults{LostReply: 1, OnlySends: true}},
		"the clearinghouse is very slow": {false, pretend.Faults{Slow: 1, Stall: 250 * time.Millisecond, OnlySends: true}},
	} {
		t.Run(name, func(t *testing.T) {
			w := setup(t, pretend.Faults{})
			w.take("A", "TEST-PAID", nil)
			real := w.Out
			if f.faults == (pretend.Faults{}) {
				w.Out = dying{real, f.arrives}
				func() {
					defer func() { recover() }()
					w.stepUntilDeath()
				}()
			} else {
				w.house.SetFaults(f.faults)
				for try := 0; w.count("SELECT count(*) FROM sends WHERE agency_id=$1") == 0; try++ {
					if try > 1000 {
						t.Fatal("it never got to a send")
					}
					w.Step(w.ctx, w.agency)
					w.now = w.now.Add(time.Minute) // on a slow machine a step can fail and be put off
				}
				w.house.SetFaults(pretend.Faults{})
			}
			w.Out = real
			if n := w.count("SELECT count(*) FROM sends WHERE agency_id=$1 AND state='sending'"); n != 1 {
				t.Fatalf("%d sends are marked as unknown, want 1", n)
			}
			time.Sleep(600 * time.Millisecond) // the lease runs out
			for range 3 {
				w.now = w.now.Add(time.Hour)
				w.idle()
			}
			w.at("A", "awaiting_payment")
			if n := w.billed("claim"); n != 1 {
				t.Fatalf("the payer got %d claims", n)
			}
			w.days(40)
			w.at("A", "finished/paid_by_patient")
		})
	}
}

// dying is a worker that stops dead at the send.
type dying struct {
	Partners
	arrives bool
}

type death struct{}

func (d dying) Send(ctx context.Context, a SendAsk) (SendAnswer, error) {
	if d.arrives {
		d.Partners.Send(ctx, a)
	}
	panic(death{})
}

// stepUntilDeath works like Step but lets the death through, the way a killed
// process would: nothing after the send runs.
func (w *world) stepUntilDeath() {
	defer KeepPanics()()
	for range 50 {
		w.Step(w.ctx, w.agency)
	}
	w.t.Fatal("it never got to a send")
}

func TestNotFoundIsNotBelievedTooSoon(t *testing.T) {
	// The clearinghouse is still chewing on our claim when we ask about it. It
	// says "not found", and that must not lead to a second claim.
	w := setup(t, pretend.Faults{})
	w.house.SetFaults(pretend.Faults{Slow: 1, Stall: 1200 * time.Millisecond, OnlySends: true})
	w.take("A", "TEST-PAID", nil)
	for w.count("SELECT count(*) FROM sends WHERE agency_id=$1") == 0 {
		w.now = w.now.Add(time.Hour)
		w.Step(w.ctx, w.agency)
	}
	w.house.SetFaults(pretend.Faults{})
	for end := time.Now().Add(2500 * time.Millisecond); time.Now().Before(end); {
		w.now = w.now.Add(time.Minute)
		w.Step(w.ctx, w.agency)
		time.Sleep(5 * time.Millisecond)
	}
	if n := w.billed("claim"); n != 1 {
		t.Fatalf("the payer got %d claims", n)
	}
	w.at("A", "awaiting_payment")
}

func TestLateWakerDoesNotSend(t *testing.T) {
	// A frozen worker wakes up after its time to send is over.
	w := setup(t, pretend.Faults{})
	ctx, cancel := context.WithDeadline(w.ctx, time.Now().Add(-time.Second))
	defer cancel()
	_, err := w.Out.Send(noCancel{ctx}, SendAsk{SendID: "x", Kind: "claim"})
	var no NotSent
	if !errors.As(err, &no) || len(w.house.Received()) != 0 {
		t.Fatalf("it sent anyway: %v", err)
	}
}

func TestFrozenRightAfterSavingTheSend(t *testing.T) {
	// The 10,000-trip crash test found this one. A worker saves "sending" and
	// freezes before its request starts. Others take over and send the claim.
	// When it wakes, it must not send too.
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-PAID", nil)
	froze := false
	for range 10 {
		FreezeAfterLease(func() {
			if w.count("SELECT count(*) FROM sends WHERE agency_id=$1") == 0 {
				return // a call that is not the send
			}
			froze = true
			time.Sleep(600 * time.Millisecond) // the lease runs out
			for range 5 {
				w.now = w.now.Add(time.Hour)
				w.idle()
			}
			if w.billed("claim") != 1 {
				t.Error("the others did not take over")
			}
		})
		if w.Step(w.ctx, w.agency); froze {
			break
		}
	}
	if !froze {
		t.Fatal("the test missed the moment")
	}
	if n := w.billed("claim"); n != 1 {
		t.Fatalf("the payer got %d claims", n)
	}
	w.at("A", "awaiting_payment")
}

// noCancel keeps the deadline but does not cancel, like a process whose timers
// have not caught up yet.
type noCancel struct{ context.Context }

func (noCancel) Done() <-chan struct{} { return nil }
func (noCancel) Err() error            { return nil }

func TestDatabaseRefusesASecondBill(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-PAID", nil)
	w.idle()
	copyClaim := `INSERT INTO claims (agency_id, claim_id, trip_id, payer_key, payer, frequency, replaces, lines, charge_cents, status, created_on)
		SELECT agency_id, 'LMCOPY', trip_id, payer_key, payer, frequency, replaces, lines, charge_cents, 'ready', created_on FROM claims WHERE agency_id=$1`
	if err := w.sql(copyClaim, w.agency); err == nil || !strings.Contains(err.Error(), "claims_one_original") {
		t.Fatalf("a second claim was allowed: %v", err)
	}
	copySend := `INSERT INTO sends (agency_id, send_id, claim_id, kind, state) SELECT agency_id, 'COPY', claim_id, kind, 'sending' FROM sends WHERE agency_id=$1`
	if err := w.sql(copySend, w.agency); err == nil || !strings.Contains(err.Error(), "sends_one_live") {
		t.Fatalf("a second send was allowed: %v", err)
	}
	if err := w.sql("UPDATE claims SET charge_cents = charge_cents + 1 WHERE agency_id=$1", w.agency); err == nil {
		t.Fatal("a sent claim was changed")
	}
}

func TestManyWorkersOneTrip(t *testing.T) {
	w := setup(t, pretend.Faults{LostReply: .2, Broken: .2, Slow: .1, Stall: 150 * time.Millisecond})
	for i := range 30 {
		w.take(fmt.Sprint("A", i), "TEST-PAID", nil)
	}
	start := time.Now()
	var mu sync.Mutex
	base := w.now
	w.Service.Now = func() time.Time { // an hour every 10 ms
		mu.Lock()
		defer mu.Unlock()
		return base.Add(time.Since(start) * 360000)
	}
	Speed = 360000
	defer func() { Speed = 1 }()
	ctx, stop := context.WithTimeout(w.ctx, 60*time.Second)
	defer stop()
	go func() {
		for ctx.Err() == nil {
			if n := w.count("SELECT count(*) FROM trips WHERE agency_id=$1 AND status='moving'"); n == 0 {
				stop()
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	w.Run(ctx, 12)
	for i := range 30 { // one in five calls fails, so now and then a claim is lost five times and a person says "try again"
		id := fmt.Sprint("A", i)
		for range 5 {
			if s := w.see(id); s.Waiting == nil || !strings.Contains(s.Waiting.Detail, "lost this claim") {
				break
			}
			w.ok(w.act(id, w.biller, "retry", nil))
			for deadline := time.Now().Add(20 * time.Second); w.see(id).Status == "moving" && time.Now().Before(deadline); {
				if did, _ := w.Step(w.ctx, w.agency); !did {
					time.Sleep(20 * time.Millisecond)
				}
			}
		}
	}
	for i := range 30 {
		w.at(fmt.Sprint("A", i), "finished/paid_by_patient")
	}
	if n := w.billed("claim"); n != 30 {
		t.Fatalf("30 trips made %d claims", n)
	}
}

func TestUpdatingTheTablesWhileWorking(t *testing.T) {
	// "migrate" runs at every start, and an older copy may still be at work. It
	// used to knot up with the workers, and PostgreSQL then stopped one of them.
	w := setup(t, pretend.Faults{})
	knots := func() int {
		time.Sleep(1200 * time.Millisecond) // PostgreSQL writes its counts once a second
		return w.count("SELECT deadlocks FROM pg_stat_database WHERE datname=current_database() AND $1<>''")
	}
	before := knots()
	until := time.Now().Add(4 * time.Second) // by the clock: cutting work off would look like a fault
	busy := func() bool { return time.Now().Before(until) }
	var wg sync.WaitGroup
	var taken, updates atomic.Int64
	for n := range 10 {
		wg.Go(func() {
			for i := 0; busy(); i++ {
				id := fmt.Sprintf("W%d-%d", n, i)
				raw, _ := json.Marshal(obj{"message_id": id, "trip": w.trip(id, "TEST-PAID", func(t obj) { t["patient"].(obj)["last_name"] = "Busy" + id })})
				_, err := w.TakeTrip(w.ctx, w.agency, raw)
				if err == nil {
					taken.Add(1)
					_, err = w.Step(w.ctx, w.agency)
				}
				if err != nil {
					t.Error("live work was stopped:", err)
				}
			}
		})
	}
	for busy() {
		if err := Migrate(w.ctx, os.Getenv("TEST_DATABASE_URL")); err != nil {
			t.Error("the update was stopped:", err)
		} else if err == nil {
			updates.Add(1)
		}
	}
	wg.Wait()
	if n := knots() - before; n > 0 {
		t.Errorf("PostgreSQL had to break %d knots", n)
	}
	t.Logf("%d trips taken during %d updates", taken.Load(), updates.Load())
	if taken.Load() < 20 || updates.Load() == 0 {
		t.Error("one kept the other from working")
	}
}

func TestDuplicateTrips(t *testing.T) {
	w := setup(t, pretend.Faults{})
	same := func(t obj) { t["patient"].(obj)["last_name"] = "Twice" }
	w.take("A", "TEST-PAID", same)
	w.take("B", "TEST-PAID", same)
	w.take("C", "TEST-PAID", func(t obj) { same(t); t["pickup_time"] = "15:30" }) // the ride home
	w.take("D", "TEST-PAID", func(t obj) { same(t); delete(t, "pickup_time") })   // no time, same route
	w.idle()
	w.at("A", "awaiting_payment")
	w.at("B", "received/possible_duplicate")
	w.at("C", "awaiting_payment")
	w.at("D", "received/possible_duplicate")
	w.wants(w.act("B", w.biller, "close_duplicate", nil), "need_words")
	w.ok(w.act("B", w.biller, "close_duplicate", Form{"words": "typed in twice"}))
	w.ok(w.act("D", w.biller, "separate", nil))
	w.idle()
	w.at("B", "finished/duplicate")
	w.at("D", "awaiting_payment")
	if n := w.billed("claim"); n != 3 {
		t.Fatal(n)
	}
}

// ---- Retries and outages ----

func TestOutageDoesNotBotherPeople(t *testing.T) {
	w := setup(t, pretend.Faults{})
	for i := range 40 {
		w.take(fmt.Sprint("A", i), "TEST-PAID", nil)
	}
	w.house.Off(true)
	for range 200 { // about eight days of trying
		w.now = w.now.Add(time.Hour)
		for range 20 {
			w.Step(w.ctx, w.agency)
		}
		time.Sleep(time.Millisecond)
	}
	if n := w.count("SELECT count(*) FROM tasks WHERE agency_id=$1"); n != 0 {
		t.Fatalf("an outage made work for people: %d tasks", n)
	}
	b, err := w.Board(w.ctx, w.agency)
	w.ok(err)
	if len(b.Down) == 0 {
		t.Fatal("the work page does not say that something is down")
	}
	w.house.Off(false)
	time.Sleep(60 * time.Millisecond)
	w.now = w.now.Add(2 * time.Hour)
	w.idle()
	w.days(2)
	for i := range 40 {
		w.at(fmt.Sprint("A", i), "awaiting_payment")
	}
	if b, _ = w.Board(w.ctx, w.agency); slices.Contains(b.Down, "eligibility") || slices.Contains(b.Down, "clearinghouse") {
		t.Fatal(b.Down) // patient billing may be down in another test
	}
}

// noLine can reach everyone but the clearinghouse.
type noLine struct {
	Partners
	dead Partners
	off  atomic.Bool
	lose atomic.Bool // or it can be reached, and every claim gets lost on the way
}

func (n *noLine) Send(ctx context.Context, a SendAsk) (SendAnswer, error) {
	if n.off.Load() {
		return n.dead.Send(ctx, a)
	}
	if n.lose.Load() {
		return SendAnswer{}, errors.New("the line broke")
	}
	return n.Partners.Send(ctx, a)
}

func TestNoLineToTheClearinghouse(t *testing.T) {
	w := setup(t, pretend.Faults{})
	gone := httptest.NewServer(nil)
	gone.Close()
	dead, err := NewRemote(gone.URL, gone.URL, nil)
	w.ok(err)
	line := &noLine{Partners: w.Out, dead: dead}
	line.off.Store(true)
	w.Out = line
	for i := range 4 {
		w.take(fmt.Sprint("A", i), "TEST-PAID", nil)
	}
	for range 100 { // four days without a line
		w.now = w.now.Add(time.Hour)
		time.Sleep(55 * time.Millisecond)
		for range 25 {
			w.Step(w.ctx, w.agency)
		}
	}
	if n := w.count("SELECT count(*) FROM tasks WHERE agency_id=$1"); n != 0 {
		t.Errorf("no line to the clearinghouse made %d questions for people", n)
	}
	if n := w.count("SELECT count(*) FROM sends WHERE agency_id=$1"); n < 30 {
		t.Errorf("only %d tries; the test proves nothing", n)
	}
	line.off.Store(false)
	for range 4 {
		time.Sleep(60 * time.Millisecond)
		w.now = w.now.Add(2 * time.Hour)
		w.idle()
	}
	for i := range 4 {
		w.at(fmt.Sprint("A", i), "awaiting_payment")
	}
	if n := w.billed("claim"); n != 4 {
		t.Errorf("4 trips made %d claims", n)
	}
}

func TestTryAgainAfterLostClaims(t *testing.T) {
	w := setup(t, pretend.Faults{})
	line := &noLine{Partners: w.Out}
	line.lose.Store(true)
	w.Out = line
	w.take("A", "TEST-PAID", nil)
	lost := func() {
		t.Helper()
		for range 60 {
			time.Sleep(30 * time.Millisecond)
			w.now = w.now.Add(time.Hour)
			w.idle()
			if w.see("A").Waiting != nil {
				break
			}
		}
		if d := w.at("A", "transmission/kept_failing").Waiting.Detail; !strings.Contains(d, "lost this claim 5 times") {
			t.Fatal(d)
		}
	}
	lost()
	w.ok(w.act("A", w.biller, "retry", nil))
	lost() // five more tries, not none
	if n := w.count("SELECT count(*) FROM sends WHERE agency_id=$1"); n != 10 {
		t.Errorf("%d tries, want 10", n)
	}
	line.lose.Store(false)
	w.ok(w.act("A", w.biller, "retry", nil))
	w.idle()
	w.at("A", "awaiting_payment")
	if n := w.billed("claim"); n != 1 {
		t.Errorf("the payer got %d claims", n)
	}
}

func TestRestartClearsAnOldOutage(t *testing.T) {
	w := setup(t, pretend.Faults{})
	_, err := w.DB.Exec(w.ctx, "INSERT INTO services (name, down_since) VALUES ('eligibility', now()) ON CONFLICT (name) DO UPDATE SET down_since=now()")
	w.ok(err)
	w.take("A", "TEST-PAID", nil)
	w.idle()
	if b, _ := w.Board(w.ctx, w.agency); slices.Contains(b.Down, "eligibility") {
		t.Fatal("the work page still says eligibility is down")
	}
}

func TestOneBadTripGoesToAPerson(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("BAD", "TEST-PAID", nil)
	real := w.Out
	w.Out = tripping{real}
	for i := range 12 {
		if i%2 == 0 {
			w.take(fmt.Sprint("A", i), "TEST-PAID", nil)
		}
		w.now = w.now.Add(2 * time.Hour)
		w.idle()
		time.Sleep(420 * time.Millisecond) // its lease runs out
	}
	st := w.at("BAD", "insurance_review/kept_failing")
	w.at("A0", "awaiting_payment") // the others were not held up
	if !strings.Contains(st.Waiting.Detail, "tripped") {
		t.Fatal(st.Waiting.Detail)
	}
	w.Out = real
	w.ok(w.act("BAD", w.biller, "retry", nil))
	w.idle()
	w.at("BAD", "awaiting_payment")
}

type tripping struct{ Partners }

func (p tripping) Eligibility(ctx context.Context, a EligibilityAsk) (EligibilityAnswer, error) {
	if a.LastName == "ExampleBAD" {
		panic("bad data")
	}
	return p.Partners.Eligibility(ctx, a)
}

// ---- What people do ----

func TestDenialAppealWins(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-DENYWIN", nil)
	w.days(25)
	st := w.at("A", "appeal/denied")
	if !strings.Contains(st.Waiting.Detail, "Medicare takes appeals until") {
		t.Fatal(st.Waiting.Detail)
	}
	w.wants(w.act("A", w.biller, "appeal", nil), "need_words")
	w.wants(w.act("A", w.biller, "correct", Form{"words": "x"}), "medicare_no_replacement")
	w.wants(w.act("A", w.biller, "close", Form{"words": "x"}), "need_manager")
	w.ok(w.act("A", w.biller, "appeal", Form{"words": "The chart shows a hip fracture. She could not stand or sit."}))
	w.idle()
	w.days(50)
	w.at("A", "finished/paid_by_patient")
	if w.billed("claim") != 1 || w.billed("appeal") != 1 {
		t.Fatal(w.billed("claim"), w.billed("appeal"))
	}
}

func TestBalanceRetriedDaysLaterIsTheSame(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "", func(t obj) { t["payers"] = []any{} })
	w.patients.SetFaults(pretend.Faults{LostReply: 1})
	for range 5 {
		w.now = w.now.AddDate(0, 0, 1)
		for range 6 {
			w.Step(w.ctx, w.agency)
		}
	}
	w.patients.SetFaults(pretend.Faults{})
	time.Sleep(60 * time.Millisecond)
	w.days(20)
	w.at("A", "finished/paid_by_patient")
	if w.patients.Changed != 0 {
		t.Fatal("the retry was a different message")
	}
}

func TestCorrectedClaim(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-DENY", func(t obj) {
		t["payers"] = []any{obj{"kind": "commercial", "name": "Example Health", "member_id": "TEST-DENY"}}
	})
	w.days(25)
	w.at("A", "appeal/denied")
	w.ok(w.act("A", w.biller, "correct", Form{"words": "Miles were wrong", "miles": "12.0"}))
	w.idle()
	st := w.at("A", "awaiting_payment")
	if len(st.Claims) != 2 {
		t.Fatalf("%+v", st.Claims)
	}
	var first, second pretend.Received
	for _, r := range w.house.Received() {
		if r.Frequency == "1" {
			first = r
		} else {
			second = r
		}
	}
	if second.Frequency != "7" || second.Replaces != first.ClaimID || second.Lines[1].Quantity != "12.0" {
		t.Fatalf("%+v", second)
	}
	// To the patient at last.
	w.days(25)
	w.at("A", "appeal/denied")
	w.ok(w.act("A", w.biller, "to_patient", Form{"words": "The plan says it is not covered"}))
	w.days(15)
	w.at("A", "finished/paid_by_patient")
	if b := w.patients.Balances()[w.agency+"/A"]; b.Coverage.ClaimStatus != "denied" || b.Coverage.DenialReason != "not_medically_necessary" || b.Amounts.PatientResponsibility != b.Amounts.Charge {
		t.Fatalf("%+v", b)
	}
}

func TestFileBy(t *testing.T) {
	day := func(s string) time.Time { d, _ := time.Parse(time.DateOnly, s); return d }
	trip, answer := day("2026-01-10"), day("2026-03-01")
	limit := func(n int, from string) *Terms { return &Terms{Source: from, FilingLimitDays: &n} }
	for name, c := range map[string]struct {
		p     Payer
		first *time.Time
		want  string
	}{
		"Medicare":                            {Payer{Kind: Medicare}, nil, "2027-01-10"},
		"Medicare, second":                    {Payer{Kind: Medicare}, &answer, "2027-01-10"},
		"Medicare, whatever a contract says":  {Payer{Kind: Medicare, Contract: limit(30, "x")}, nil, "2027-01-10"},
		"Medicaid":                            {Payer{Kind: TexasMedicaid}, nil, "2026-04-15"},
		"Medicaid, second":                    {Payer{Kind: TexasMedicaid}, &answer, "2026-06-04"},
		"Medicaid, whatever a contract says":  {Payer{Kind: TexasMedicaid, Contract: limit(365, "x")}, nil, "2026-04-15"},
		"Medicaid given later":                {Payer{Kind: TexasMedicaid, AddedDate: "2026-05-01"}, nil, "2026-08-04"},
		"Medicaid given very late":            {Payer{Kind: TexasMedicaid, AddedDate: "2026-12-01"}, nil, "2027-01-10"},
		"Medicaid given before":               {Payer{Kind: TexasMedicaid, AddedDate: "2025-12-01"}, nil, "2026-04-15"},
		"Advantage":                           {Payer{Kind: Advantage}, nil, "2027-01-10"},
		"Advantage with a contract":           {Payer{Kind: Advantage, Contract: limit(180, "2026 contract")}, nil, "2026-07-09"},
		"commercial":                          {Payer{Kind: Commercial}, nil, "2026-04-15"},
		"commercial with a contract":          {Payer{Kind: Commercial, Contract: limit(180, "2026 contract")}, nil, "2026-07-09"},
		"commercial, second, with a contract": {Payer{Kind: Commercial, Contract: limit(60, "2026 contract")}, &answer, "2026-04-30"},
		"a contract that does not say whose":  {Payer{Kind: Commercial, Contract: limit(365, " ")}, nil, "2026-04-15"},
		"a contract with no limit":            {Payer{Kind: Commercial, Contract: &Terms{Source: "2026 contract"}}, nil, "2026-04-15"},
		"car insurance with a contract":       {Payer{Kind: Auto, Contract: limit(365, "setup")}, nil, "2027-01-10"},
		"workers' comp counts from the trip":  {Payer{Kind: WorkersComp}, &answer, "2026-04-15"},
	} {
		if got, why := FileBy(&c.p, trip, c.first); got.Format(time.DateOnly) != c.want || why == "" {
			t.Errorf("%s: %s, want %s", name, got.Format(time.DateOnly), c.want)
		}
	}
}

func TestLateClaim(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "", func(t obj) {
		t["date_of_service"] = "2026-09-01"
		t["payers"] = []any{obj{"kind": "commercial", "name": "Example Health", "member_id": "TEST-PAID"}}
	})
	w.idle()
	w.at("A", "filing/too_late_to_file")
	w.ok(w.act("A", w.biller, "file_anyway", Form{"words": "The employer's own plan allows a year"}))
	w.idle()
	w.at("A", "awaiting_payment")
}

func TestRejectedClaimIsFixed(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-REJECT", nil)
	w.idle()
	w.at("A", "transmission/claim_rejected")
	w.wants(w.act("A", w.biller, "insurance", Form{"kind": "medicare"}), "need_payer")
	w.ok(w.act("A", w.biller, "insurance", Form{"kind": "medicare", "name": "Medicare Part B", "member": "TEST-PAID"}))
	w.idle()
	w.at("A", "awaiting_payment")
	if w.billed("claim") != 1 {
		t.Fatal(w.billed("claim"))
	}
}

func TestPeopleFixCharts(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("F", "TEST-PAID", func(t obj) { t["necessity"], t["origin"] = obj{}, obj{}; delete(t, "mileage"); delete(t, "call") })
	w.take("M", "TEST-PAID", func(t obj) {
		t["mileage"] = obj{"charted_miles": 9.4, "odometer_at_pickup": 100, "odometer_at_destination": 150}
	})
	w.take("L", "TEST-PAID", func(t obj) { t["care"] = obj{"medications": []any{obj{"name": "x", "administrations": 3}}} })
	w.take("S", "TEST-PAID", func(t obj) { delete(t, "signature") })
	w.take("P", "TEST-PAID", func(t obj) {
		t["payers"] = []any{obj{"kind": "commercial", "name": "One", "member_id": "1"}, obj{"kind": "commercial", "name": "Two", "member_id": "2"}}
	})
	w.take("X", "TEST-PAID", func(t obj) {
		t["outcome"], t["payers"] = "died_before_dispatch", []any{obj{"kind": "commercial", "name": "One", "member_id": "TEST-PAID"}}
	})
	w.days(8)
	w.at("F", "qa/missing_facts")
	w.at("M", "qa/miles_disagree")
	w.at("L", "coding/check_level")
	w.at("S", "qa/missing_paper")
	w.at("P", "insurance_review/payer_order")
	w.at("X", "received/check_outcome")
	w.wants(w.act("F", w.biller, "level", Form{"level": "A0429"}), "wrong_action")
	w.ok(w.act("F", w.biller, "facts", Form{"from": "scene", "emergency": "yes", "miles": "3.2", "words": "chest pain"}))
	w.ok(w.act("M", w.biller, "miles", Form{"miles": "50"}))
	w.ok(w.act("L", w.biller, "level", Form{"level": "A0433"}))
	w.wants(w.act("S", w.biller, "paper", Form{"words": "x"}), "need_paper")
	w.ok(w.act("S", w.biller, "paper", Form{"signature": "on", "words": "Signed form is in the file"}))
	w.ok(w.act("P", w.biller, "first_payer", Form{"first": "1"}))
	w.ok(w.act("X", w.biller, "level", Form{"level": "A0429"}))
	w.idle()
	for id, charge := range map[string]int64{"F": 115000 + 7040, "M": 115000 + 110000, "L": 195000 + 20680, "S": 135680, "P": 135680, "X": 135680} {
		if c := w.at(id, "awaiting_payment").Claims; c[0].ChargeCents != charge || id == "P" && c[0].Payer != "Two" {
			t.Errorf("%s: %+v, want %d", id, c, charge)
		}
	}
	w.wants(w.act("F", w.biller, "facts", nil), "nothing_waiting")
}

func TestChartChanges(t *testing.T) {
	w := setup(t, pretend.Faults{})
	// Before billing: the new facts simply win.
	w.take("A", "TEST-PAID", func(t obj) { delete(t, "mileage") })
	w.idle()
	w.at("A", "qa/missing_facts")
	w.take("A", "TEST-PAID", nil)
	w.idle()
	w.at("A", "awaiting_payment")
	// After billing: a person decides, and nothing is sent twice.
	w.take("A", "TEST-PAID", func(t obj) { t["mileage"] = obj{"charted_miles": 4.4} })
	w.at("A", "awaiting_payment/chart_changed")
	w.wants(w.act("A", w.biller, "correct", Form{"words": "x"}), "still_open")
	w.ok(w.act("A", w.biller, "dismiss", Form{"words": "Will fix after the answer"}))
	w.days(25)
	w.at("A", "awaiting_payment/chart_changed") // it comes back once the payer has answered
	w.ok(w.act("A", w.biller, "dismiss", Form{"words": "The first miles were right"}))
	w.days(20)
	w.at("A", "finished/paid_by_patient")
	if w.billed("claim") != 1 {
		t.Fatal(w.billed("claim"))
	}
}

func TestRolesAndTaking(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-REJECT", nil)
	w.take("Q", "TEST-PAID", func(t obj) { delete(t, "mileage") })
	w.idle()
	reviewer, viewer := User{ID: w.biller.ID, Role: "reviewer"}, User{ID: w.biller.ID, Role: "viewer"}
	w.wants(w.act("A", viewer, "resend", nil), "wrong_role")
	w.wants(w.act("A", reviewer, "resend", nil), "wrong_role")
	w.wants(w.act("Q", viewer, "facts", Form{"miles": "3"}), "wrong_role")
	w.ok(w.act("Q", reviewer, "facts", Form{"miles": "3"}))
	w.ok(w.Take(w.ctx, w.agency, "A", w.manager, true))
	w.wants(w.Take(w.ctx, w.agency, "A", w.biller, true), "taken")
	w.wants(w.Take(w.ctx, w.agency, "A", w.biller, false), "not_yours")
	mine, err := w.Queue(w.ctx, w.agency, "", w.manager.ID, 10)
	w.ok(err)
	if len(mine) != 1 || mine[0].TripID != "A" {
		t.Fatalf("%+v", mine)
	}
	w.wants(w.act("A", w.biller, "resend", Form{"task": "tsk_old"}), "task_changed")
	w.ok(w.act("A", w.manager, "close", Form{"words": "not worth it"}))
	w.at("A", "finished/closed_by_manager")
}

func TestPayerNobodyCouldReachIsNotSlow(t *testing.T) {
	// The freeze-heavy crash test found this one. Days when the payer could not
	// be reached must not count as days it kept us waiting.
	w := setup(t, pretend.Faults{})
	w.house.Off(true)
	w.take("A", "", func(t obj) {
		t["payers"] = []any{obj{"kind": "texas_medicaid", "name": "Texas Medicaid", "member_id": "TEST-SLOWAUTH"}}
		t["call"] = obj{"immediate_response": false, "scheduled": true, "repetitive": false}
		t["origin"], t["destination"] = t["destination"], t["origin"]
	})
	for range 20 {
		w.idle()
		w.now = w.now.AddDate(0, 0, 1)
	}
	if s := w.see("A"); s.Stage != "authorization" || s.Status != "moving" {
		t.Fatalf("the test missed the moment: %+v", s)
	}
	w.house.Off(false)
	for range 4 {
		time.Sleep(60 * time.Millisecond) // let the outage mark cool off
		w.days(1)
	}
	if s := w.see("A"); s.Stage != "awaiting_payment" {
		t.Fatalf("%+v", s)
	}
	if w.billed("claim") != 1 {
		t.Fatal("not billed")
	}
}

// ---- Answers from outside ----

func TestAnswersPushed(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-SILENT", nil)
	w.idle()
	claim := w.at("A", "awaiting_payment").Claims[0]
	send := func(id string, change func(*ClaimAnswer)) error {
		a := ClaimAnswer{MessageID: id, AgencyID: w.agency, ClaimID: claim.ClaimID, AnsweredOn: "2026-12-30", Result: "paid", Paid: 100000, Adjustment: 35680}
		if change != nil {
			change(&a)
		}
		raw, _ := json.Marshal(a)
		_, err := w.TakeAnswer(w.ctx, w.agency, raw)
		return err
	}
	w.wants(send("a0", func(a *ClaimAnswer) { a.ClaimID = "nope" }), "not_found")
	w.wants(send("a0", func(a *ClaimAnswer) { a.Result = "maybe" }), "bad_value")
	w.ok(send("a1", nil))
	w.ok(send("a1", nil)) // the same message again
	w.ok(send("a2", nil)) // the same news under a new number
	w.wants(send("a1", func(a *ClaimAnswer) { a.Paid++ }), "message_reused")
	w.idle()
	w.at("A", "finished/paid_by_insurance")
	w.ok(send("a3", func(a *ClaimAnswer) { a.Result, a.Paid, a.Adjustment, a.DenialReason = "denied", 0, 0, "other" }))
	w.at("A", "finished/unexpected_answer")
	if c := w.see("A").Claims[0]; c.PaidCents != 100000 {
		t.Fatal("a surprise answer changed the money")
	}
	w.ok(w.act("A", w.biller, "dismiss", Form{"words": "The payer sent it by mistake"}))
	w.at("A", "finished/paid_by_insurance")
}

// ---- Separation, records, sign-in ----

func TestAgenciesAreSeparate(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-REJECT", nil)
	w.idle()
	other := strings.ToLower(NewID("t"))
	w.ok(w.AddAgency(w.ctx, other, "Other", "", ExamplePrices, nil))
	_, err := w.Status(w.ctx, other, "A")
	w.wants(err, "not_found")
	w.wants(w.Act(w.ctx, other, "A", w.manager, "close", Form{"words": "x"}), "not_found")
	_, err = w.post(w.trip("B", "x", func(t obj) { t["agency_id"] = other }))
	w.wants(err, "wrong_agency")
	for _, table := range []string{"trips", "claims", "sends", "tasks", "intake", "outbox", "audit_log"} {
		var n int
		w.ok(w.In(w.ctx, other, func(tx *Tx) error { return tx.QueryRow(w.ctx, "SELECT count(*) FROM "+table).Scan(&n) }))
		if n != 0 {
			t.Errorf("%s leaks %d rows to another agency", table, n)
		}
		w.ok(w.DB.QueryRow(w.ctx, "SELECT count(*) FROM "+table).Scan(&n))
		if n != 0 {
			t.Errorf("%s shows %d rows with no agency named", table, n)
		}
	}
}

func TestAuditLogCannotBeEdited(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-PAID", nil)
	w.idle()
	for _, role := range []string{"core_app", "none"} { // the program, then the database owner
		for _, sql := range []string{"UPDATE core.audit_log SET who='x'", "DELETE FROM core.audit_log", "TRUNCATE core.audit_log"} {
			tx, err := w.DB.Begin(w.ctx)
			w.ok(err)
			_, err = tx.Exec(w.ctx, "SET LOCAL ROLE "+role)
			w.ok(err)
			_, err = tx.Exec(w.ctx, "SELECT set_config('app.agency_id', $1, true)", w.agency)
			w.ok(err)
			if _, err := tx.Exec(w.ctx, sql); err == nil {
				t.Errorf("%s as %s worked", sql, role)
			}
			tx.Rollback(w.ctx)
		}
	}
}

func TestSignIn(t *testing.T) {
	w := setup(t, pretend.Faults{})
	email := strings.ToLower(NewID("u")) + "@example.com"
	_, secret, err := w.AddUser(w.ctx, email, "Bea", "a long password", map[string]string{w.agency: "biller"})
	w.ok(err)
	code := TOTP(secret, w.now.Unix()/30)
	for _, c := range [][2]string{{"a long password", "000000"}, {"wrong password!", code}} {
		_, err = w.SignIn(w.ctx, email, c[0], c[1])
		w.wants(err, "sign_in")
	}
	tok, err := w.SignIn(w.ctx, email, "a long password", code)
	w.ok(err)
	_, err = w.SignIn(w.ctx, email, "a long password", code) // a code works once
	w.wants(err, "sign_in")
	who, places, err := w.Session(w.ctx, tok)
	w.ok(err)
	if who.Name != "Bea" || len(places) != 1 || places[0].Role != "biller" {
		t.Fatal(who, places)
	}
	if n := w.count("SELECT count(*) FROM audit_log WHERE agency_id=$1 AND action LIKE 'sign_in%'"); n != 4 {
		t.Fatalf("%d sign-ins in the log, want 4", n)
	}
	for range 5 {
		w.SignIn(w.ctx, email, "nope nope nope", "1")
	}
	w.now = w.now.Add(time.Minute)
	_, err = w.SignIn(w.ctx, email, "a long password", TOTP(secret, w.now.Unix()/30))
	w.wants(err, "locked")
	w.ok(w.DisableUser(w.ctx, email))
	_, _, err = w.Session(w.ctx, tok)
	w.wants(err, "sign_in")
}

func TestTripMessages(t *testing.T) {
	w := setup(t, pretend.Faults{})
	trip := w.trip("A", "TEST-PAID", nil)
	raw, _ := json.Marshal(obj{"message_id": "one", "trip": trip})
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, err := w.postRaw(raw); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := w.count("SELECT count(*) FROM trips WHERE agency_id=$1"); n != 1 {
		t.Fatal(n)
	}
	for name, c := range map[string]struct {
		code   string
		change func(obj)
	}{
		"id":      {"bad_id", func(t obj) { t["trip_id"] = "a b" }},
		"date":    {"bad_date", func(t obj) { t["date_of_service"] = "12/28/2026" }},
		"future":  {"bad_date", func(t obj) { t["date_of_service"] = "2027-03-01" }},
		"payer":   {"bad_value", func(t obj) { t["payers"] = []any{obj{"kind": "medicade"}} }},
		"name":    {"missing", func(t obj) { t["patient"].(obj)["last_name"] = "" }},
		"inside":  {"bad_json", func(t obj) { t["core_self_pay"] = true }},
		"patient": {"different_patient", func(t obj) { t["trip_id"] = "A"; t["patient"].(obj)["last_name"] = "Else" }},
	} {
		tr := maps.Clone(w.trip("X"+name, "x", nil))
		c.change(tr)
		_, err := w.post(tr)
		var p *Problem
		if !errors.As(err, &p) || p.Code != c.code {
			t.Errorf("%s: got %v, want %s", name, err, c.code)
		}
	}
}

func TestOnlyThisMachine(t *testing.T) {
	for addr, ok := range map[string]bool{"http://127.0.0.1:1": true, "http://localhost:1": true, "https://clearinghouse.example.com": false, "http://10.0.0.5": false} {
		if _, err := NewRemote(addr, "", nil); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}
