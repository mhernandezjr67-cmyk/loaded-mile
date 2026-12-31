package bill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests need a real PostgreSQL. Each run makes its own agencies, so they
// can share a database. Set TEST_DATABASE_URL to an owner login.

type world struct {
	*Service
	t        *testing.T
	ctx      context.Context
	agency   string
	now      time.Time
	biller   Staff
	approver Staff
	n        int
}

var (
	migrate  sync.Once
	texas, _ = time.LoadLocation("America/Chicago")
)

func setup(t *testing.T) *world {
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
	s, err := Open(ctx, dsn, "https://bill.example.com")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.DB.Close)
	w := &world{Service: s, t: t, ctx: ctx, agency: "t-" + randomLetters(10), now: time.Date(2026, 12, 30, 16, 0, 0, 0, time.UTC)}
	s.Now = func() time.Time { return w.now }
	w.addAgency(w.agency)
	w.biller, w.approver = w.staff("biller"), w.staff("approver")
	return w
}

func (w *world) addAgency(id string) {
	w.t.Helper()
	_, err := w.DB.Exec(w.ctx, "INSERT INTO agencies (agency_id, name, phone, address) VALUES ($1,'Test EMS','555-010-0100','1 Example Road')", id)
	w.ok(err)
}

func (w *world) staff(role string) Staff {
	w.t.Helper()
	id := NewID("stf")
	_, err := w.DB.Exec(w.ctx, "INSERT INTO staff (staff_id, email, name, password_hash, totp_secret) VALUES ($1,$1,'Test','x','x')", id)
	w.ok(err)
	return Staff{id, "Test " + role, role}
}

func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// wants checks that err is a Problem with this code.
func (w *world) wants(err error, code string) {
	w.t.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		w.t.Fatalf("got %v, want problem %q", err, code)
	}
}

func (w *world) days(n int) { w.now = w.now.AddDate(0, 0, n) }

// balance builds a commercial balance where the patient owes $300.
func (w *world) balance(trip string, change func(*Balance)) Balance {
	w.n++
	b := Balance{MessageID: fmt.Sprintf("m-%d", w.n), AgencyID: w.agency, TripID: trip, ClaimID: "C-" + trip,
		AsOf: w.now.In(texas).Format(time.DateOnly), DateOfService: "2026-12-01", ServiceState: "TX", Transport: "ground"}
	p := &b.Patient
	p.FirstName, p.LastName, p.DateOfBirth, p.Language = "Pat"+trip, "Example", "1970-02-03", "en"
	p.Email, p.EmailConsent, p.Phone, p.TextConsent = "pat@example.com", true, "(555) 010-0123", true
	p.Address = Address{Line1: "1 Example St", City: "Pecan", State: "TX", Zip: "75000"}
	b.Coverage.Type, b.Coverage.ClaimStatus, b.Coverage.PayerName = "commercial", "paid", "Example Health"
	b.Amounts.Charge, b.Amounts.InsurancePaid, b.Amounts.Coinsurance, b.Amounts.PatientResponsibility = 150000, 90000, 30000, 60000
	b.Lines = []Line{{"A0429", "Basic life support, emergency", "", "1", 150000}}
	if change != nil {
		change(&b)
	}
	return b
}

func (w *world) post(b Balance) (Answer, error) {
	raw, _ := json.Marshal(b)
	out, err := w.TakeBalance(w.ctx, w.agency, raw)
	var a Answer
	json.Unmarshal(out, &a)
	return a, err
}

func (w *world) take(trip string, change func(*Balance)) Answer {
	w.t.Helper()
	a, err := w.post(w.balance(trip, change))
	w.ok(err)
	return a
}

func (w *world) work() {
	w.t.Helper()
	// Only this test's agency: other tests share the database.
	w.ok(w.RunAgency(w.ctx, w.agency, &Counts{}))
}

func (w *world) see(trip string) *Account {
	w.t.Helper()
	v, err := w.View(w.ctx, w.agency, trip)
	w.ok(err)
	return v.A
}

func (w *world) count(sql string, args ...any) (n int) {
	w.t.Helper()
	w.ok(w.In(w.ctx, w.agency, func(t *Tx) error {
		return t.QueryRow(w.ctx, sql, append([]any{w.agency}, args...)...).Scan(&n)
	}))
	return
}

// bills counts statements, reminders and plan notices that were made and not pulled back.
func (w *world) bills(trip string) int {
	w.t.Helper()
	return w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND trip_id=$2 AND kind NOT IN ('answer','receipt') AND status <> 'cancelled'`, trip)
}

func (w *world) approval(trip, kind string) (id string, cents int64) {
	w.t.Helper()
	items, err := w.Work(w.ctx, w.agency)
	w.ok(err)
	for _, i := range items {
		if i.TripID == trip && i.Kind == "approval:"+kind {
			return i.ID, i.Cents
		}
	}
	w.t.Fatalf("no %s is waiting for %s: %+v", kind, trip, items)
	return
}

func (w *world) event(trip, typ string) map[string]any {
	w.t.Helper()
	ev, err := w.Events(w.ctx, w.agency, 500)
	w.ok(err)
	slices.Reverse(ev)
	for _, e := range ev {
		m := map[string]any{}
		json.Unmarshal(e, &m)
		if m["trip_id"] == trip && m["type"] == typ {
			return m
		}
	}
	w.t.Fatalf("no %s event for %s", typ, trip)
	return nil
}

var (
	medicaid = Insurance{Kind: "medicaid", PayerName: "Texas Medicaid", MemberID: "TEST-12345", Relationship: "self"}
	estate   = Address{Line1: "9 Example Ct", City: "Pecan", State: "TX", Zip: "75000"}
)

// ---- The pause rules ----

// Every reason to pause, how it starts, and how it properly ends.
var pauseCases = []struct {
	reason string
	start  func(*world, string)
	end    func(*world, string)
	owes   int64 // after it ends
}{
	{PausePayer,
		func(w *world, trip string) {
			w.take(trip, func(b *Balance) {
				b.Coverage.ClaimStatus, b.Amounts.InsurancePaid, b.Amounts.Coinsurance = "pending", 0, 0
			})
		},
		func(w *world, trip string) { w.take(trip, nil) }, 30000},
	{PauseInsurance,
		func(w *world, trip string) {
			_, err := w.AddInsurance(w.ctx, w.agency, trip, medicaid)
			w.ok(err)
		},
		func(w *world, trip string) {
			id := w.event(trip, "claim.refile_requested")["event_id"].(string)
			w.take(trip, func(b *Balance) { b.RefileEventID, b.Amounts.Coinsurance = id, 12000 })
		}, 12000},
	{PauseDispute,
		func(w *world, trip string) {
			w.ok(w.Dispute(w.ctx, w.agency, trip, Dispute{"wrong_amount", "Too many miles"}))
		},
		func(w *world, trip string) {
			w.ok(w.Answer(w.ctx, w.agency, trip, w.biller, "dispute", "We checked the map. The miles are right."))
		}, 30000},
	{PauseHelp,
		func(w *world, trip string) {
			w.ok(w.AskForHelp(w.ctx, w.agency, trip, Help{Household: 3, YearlyIncomeCents: 40_000_00}))
		},
		func(w *world, trip string) {
			w.ok(w.AskWriteOff(w.ctx, w.agency, trip, w.biller, "help", 20000, "Income is under the limit."))
			id, _ := w.approval(trip, "write_off")
			w.ok(w.Decide(w.ctx, w.agency, id, w.approver, true, ""))
		}, 10000},
	{PauseBankruptcy,
		func(w *world, trip string) {
			w.ok(w.TakeNotice(w.ctx, w.agency, "system", Notice{trip, "bankruptcy", "2026-12-15", "26-00001"}))
		},
		func(w *world, trip string) { w.ok(w.Dismissed(w.ctx, w.agency, trip, w.biller, "26-00001 dismissed")) }, 30000},
	{PauseDeath,
		func(w *world, trip string) {
			w.ok(w.TakeNotice(w.ctx, w.agency, "patient", Notice{trip, "death", "2026-12-15", ""}))
		},
		func(w *world, trip string) { w.ok(w.BillEstate(w.ctx, w.agency, trip, w.biller, "Ex Ecutor", estate)) }, 30000},
	{PauseReview,
		func(w *world, trip string) {
			w.take(trip, func(b *Balance) { b.Coverage.ClaimStatus, b.Coverage.DenialReason = "denied", "provider_error" })
		},
		func(w *world, trip string) {
			w.ok(w.Review(w.ctx, w.agency, trip, w.biller, 25000, "", "Appeal lost; the plan set this share."))
		}, 25000},
	{PauseAddress,
		func(w *world, trip string) {
			w.ok(w.TakeNotice(w.ctx, w.agency, "mailroom", Notice{trip, "bad_address", "2026-12-30", "Moved, no new address"}))
		},
		func(w *world, trip string) { w.ok(w.SetAddress(w.ctx, w.agency, trip, newHome, true)) }, 30000},
	{PauseCard,
		func(w *world, trip string) {
			w.ok(w.AddPhotos(w.ctx, w.agency, trip, "card", [][]byte{[]byte("a picture")}))
		},
		func(w *world, trip string) {
			w.ok(w.Answer(w.ctx, w.agency, trip, w.biller, "card", "We cannot read it. Please send it again."))
		}, 30000},
}

func TestEveryPauseReasonIsTested(t *testing.T) {
	for _, r := range PauseReasons {
		found := false
		for _, c := range pauseCases {
			found = found || c.reason == r
		}
		if !found {
			t.Errorf("no test for %s", r)
		}
	}
}

func TestPauseRules(t *testing.T) {
	for _, c := range pauseCases {
		t.Run(c.reason, func(t *testing.T) {
			w := setup(t)
			const trip = "T1"
			w.take(trip, nil)
			w.now = time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC) // 10 p.m. in Texas: the text waits
			w.work()
			if n := w.bills(trip); n != 3 { // mail, email, text
				t.Fatalf("before the pause: %d notices, want 3", n)
			}

			c.start(w, trip)
			a := w.see(trip)
			if !a.PausedFor(c.reason) || a.NextStatement != nil {
				t.Fatalf("not paused: %+v", a.Pauses)
			}
			if n := w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND status='queued' AND kind='statement'`); n != 0 {
				t.Fatal("the waiting text was not pulled back")
			}
			w.event(trip, "billing.paused")
			before := w.bills(trip)

			// A year of worker runs must not send one bill or ask for collections.
			for range 13 {
				w.days(30)
				w.work()
			}
			if n := w.bills(trip); n != before {
				t.Fatalf("%d bills went out during the pause", n-before)
			}
			if n := w.count(`SELECT count(*) FROM approvals WHERE agency_id=$1 AND kind='collections'`); n != 0 {
				t.Fatal("asked for collections during the pause")
			}
			// No money is taken and no plan starts.
			w.wants(w.Pay(w.ctx, w.agency, trip, 100, TestCardOK, "p1"), "paused")
			w.wants(w.StartPlan(w.ctx, w.agency, trip, 2), "paused")
			// The database refuses a bill even if the program forgets to check.
			err := w.In(w.ctx, w.agency, func(tx *Tx) error {
				a, err := tx.Account(trip)
				if err != nil {
					return err
				}
				day := tx.Today
				a.DueOn = &day
				return tx.send(a, "statement", "sneak", "statement", nil)
			})
			if err == nil || !strings.Contains(err.Error(), "billing is paused") {
				t.Fatalf("the database allowed a bill: %v", err)
			}

			c.end(w, trip)
			a = w.see(trip)
			if a.Paused() || a.Balance != c.owes || a.Status != "open" {
				t.Fatalf("after: pauses %v, owes %d, status %s", a.Pauses, a.Balance, a.Status)
			}
			if a.NextStatement == nil || a.Sent != 0 {
				t.Fatalf("statements did not start over: next %v, sent %d", a.NextStatement, a.Sent)
			}
			w.event(trip, "billing.resumed")
			w.days(7)
			w.work()
			if w.bills(trip) <= before {
				t.Fatal("billing did not start again")
			}
		})
	}
}

func TestStaffSeeTheAgencysDates(t *testing.T) {
	t.Setenv("TZ", "Asia/Tokyo")
	w := setup(t)
	w.now = time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC) // still December 30 in Texas
	w.take("T1", nil)
	w.ok(w.TakeNotice(w.ctx, w.agency, "system", Notice{"T1", "death", "2026-12-20", ""}))
	w.ok(w.Dispute(w.ctx, w.agency, "T1", Dispute{"other", ""}))
	items, err := w.Work(w.ctx, w.agency)
	w.ok(err)
	h, err := w.History(w.ctx, w.agency, "T1")
	w.ok(err)
	days := []time.Time{h.Ledger[0].At, h.Audit[0].At, h.Pauses[0].Opened}
	for _, i := range items {
		days = append(days, i.Since)
	}
	for _, d := range days {
		if d.Format(time.DateOnly) != "2026-12-30" {
			t.Errorf("shows %s", d.Format(time.DateOnly))
		}
	}
	w.wants(w.TakeNotice(w.ctx, w.agency, "patient", Notice{"T1", "death", "2026-11-01", ""}), "bad_date")
}

func TestTwoPausesBothMustEnd(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.ok(w.Dispute(w.ctx, w.agency, "T1", Dispute{"other", "x"}))
	w.ok(w.AskForHelp(w.ctx, w.agency, "T1", Help{Household: 1}))
	w.ok(w.Answer(w.ctx, w.agency, "T1", w.biller, "dispute", "It is right."))
	w.days(60)
	w.work()
	if w.bills("T1") != 0 || !w.see("T1").PausedFor(PauseHelp) {
		t.Fatal("billed while the help request was still open")
	}
}

func TestInsurancePauseNeedsTheRightAnswer(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	id1, err := w.AddInsurance(w.ctx, w.agency, "T1", medicaid)
	w.ok(err)
	ev := w.event("T1", "claim.refile_requested")
	if ev["claim_id"] != "C-T1" || ev["agency_id"] != w.agency || ev["date_of_service"] != "2026-12-01" ||
		ev["insurance"].(map[string]any)["member_id"] != "TEST-12345" {
		t.Fatalf("the claim people did not get what they need: %v", ev)
	}
	// Late news about the old claim, and an answer that is still pending, change nothing.
	w.take("T1", nil)
	w.take("T1", func(b *Balance) { b.RefileEventID, b.Coverage.ClaimStatus = id1, "pending" })
	if a := w.see("T1"); !a.PausedFor(PauseInsurance) || !a.PausedFor(PausePayer) {
		t.Fatalf("pauses: %+v", a.Pauses)
	}
	// A correction replaces the first try, and only its answer counts.
	fixed := medicaid
	fixed.MemberID = "TEST-99999"
	id2, err := w.AddInsurance(w.ctx, w.agency, "T1", fixed)
	w.ok(err)
	if w.event("T1", "claim.refile_requested")["replaces_event_id"] != id1 {
		t.Fatal("the correction does not name what it replaces")
	}
	w.take("T1", func(b *Balance) { b.RefileEventID = id1 })
	if !w.see("T1").PausedFor(PauseInsurance) {
		t.Fatal("the old answer ended the pause")
	}
	// Medicaid paid: the patient owes nothing, for good.
	a := w.take("T1", func(b *Balance) { b.RefileEventID, b.Coverage.Type = id2, "medicaid" })
	if a.Action != "do_not_bill" || a.BalanceCents != 0 || len(a.Paused) != 0 || a.Status != "not_billable" {
		t.Fatalf("%+v", a)
	}
	w.days(90)
	w.work()
	if w.bills("T1") != 0 {
		t.Fatal("billed a Medicaid patient")
	}
}

func TestDeathAndBankruptcyCoverThePerson(t *testing.T) {
	for _, kind := range []string{"death", "bankruptcy"} {
		w := setup(t)
		same := func(b *Balance) { b.Patient.FirstName, b.Patient.LastName = "Sam", "Example" }
		w.take("T1", same)
		w.take("T2", func(b *Balance) { same(b); b.Patient.FirstName = " SAM " })
		w.take("T3", nil) // someone else
		w.ok(w.TakeNotice(w.ctx, w.agency, "system", Notice{"T1", kind, "2026-12-20", ""}))
		w.take("T4", same) // a trip that shows up later
		w.work()
		for _, trip := range []string{"T1", "T2", "T4"} {
			if !w.see(trip).PausedFor(kind) || w.bills(trip) != 0 {
				t.Errorf("%s: %s is not paused", kind, trip)
			}
		}
		if w.see("T3").Paused() || w.bills("T3") == 0 {
			t.Errorf("%s: paused the wrong person", kind)
		}
	}
}

func TestNoticeInsideABalance(t *testing.T) {
	w := setup(t)
	died := func(b *Balance) { b.Patient.DeceasedOn = "2026-12-05" }
	if a := w.take("T1", died); !slices.Contains(a.Paused, PauseDeath) || a.NextStatementOn != nil {
		t.Fatalf("%+v", a)
	}
	w.ok(w.BillEstate(w.ctx, w.agency, "T1", w.biller, "Ex Ecutor", estate))
	if a := w.take("T1", died); len(a.Paused) != 0 || a.BillTo != "estate" {
		t.Fatalf("a repeat of settled news paused it again: %+v", a)
	}
	w.days(7)
	w.work()
	v, err := w.View(w.ctx, w.agency, "T1")
	w.ok(err)
	if len(v.Letters) != 1 || !strings.HasPrefix(v.Letters[0].SendTo, "Estate of PatT1 Example, care of Ex Ecutor\n9 Example Ct") {
		t.Fatalf("%+v", v.Letters)
	}
	if w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND channel <> 'mail'`) != 0 {
		t.Fatal("wrote to a dead person's phone or email")
	}
}

func TestPauseRecallsCollections(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	for range 5 {
		w.work()
		w.days(30)
	}
	w.days(1)
	w.work()
	id, _ := w.approval("T1", "collections")
	w.ok(w.Decide(w.ctx, w.agency, id, w.approver, true, "no answer"))
	if w.see("T1").Status != "collections" {
		t.Fatal("not in collections")
	}
	w.event("T1", "collections.placed")
	w.ok(w.Dispute(w.ctx, w.agency, "T1", Dispute{"not_me", ""}))
	w.event("T1", "collections.recall")
	if a := w.see("T1"); a.Status != "open" || !a.PausedFor(PauseDispute) {
		t.Fatalf("%s %v", a.Status, a.Pauses)
	}
}

func TestPauseWithdrawsWaitingCollections(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	for range 5 {
		w.work()
		w.days(30)
	}
	w.days(1)
	w.work()
	id, _ := w.approval("T1", "collections")
	w.ok(w.Dispute(w.ctx, w.agency, "T1", Dispute{"not_me", ""}))
	w.wants(w.Decide(w.ctx, w.agency, id, w.approver, true, ""), "already_decided")
}

func TestPauseAndStatementCannotCross(t *testing.T) {
	w := setup(t)
	for i := range 12 {
		w.take(fmt.Sprintf("T%d", i), nil)
	}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.Dispute(w.ctx, w.agency, fmt.Sprintf("T%d", i), Dispute{"other", ""}); err != nil {
				t.Error(err)
			}
		}()
	}
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.RunAgency(w.ctx, w.agency, &Counts{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// Whatever the order was, nothing is left waiting to go out, and no trip
	// got the same statement twice.
	if n := w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND status='queued'`); n != 0 {
		t.Fatalf("%d still queued for paused trips", n)
	}
	if n := w.count(`SELECT count(*) FROM (SELECT 1 FROM messages WHERE agency_id=$1 AND channel='mail' GROUP BY trip_id HAVING count(*) > 1) x`); n != 0 {
		t.Fatalf("%d trips got two statements", n)
	}
	before := w.count(`SELECT count(*) FROM messages WHERE agency_id=$1`)
	w.days(30)
	w.work()
	if w.count(`SELECT count(*) FROM messages WHERE agency_id=$1`) != before {
		t.Fatal("billed after the pause")
	}
}

// ---- Statements and the schedule ----

func TestSchedule(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	start := w.now
	for d := 0; d <= 121; d++ {
		w.now = start.AddDate(0, 0, d)
		w.work()
		w.work() // running twice changes nothing
		want := min(d/30+1, 4)
		if got := w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND kind='statement' AND channel='mail'`); got != want {
			t.Fatalf("day %d: %d statements, want %d", d, got, want)
		}
		asked := w.count(`SELECT count(*) FROM approvals WHERE agency_id=$1 AND kind='collections'`)
		if (d == 121) != (asked == 1) {
			t.Fatalf("day %d: %d collections requests", d, asked)
		}
	}
	if w.see("T1").Status != "open" {
		t.Fatal("went to collections without a person")
	}
	if n := w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND kind='reminder' AND channel='email'`); n != 4 {
		t.Fatalf("%d reminders, want 4", n)
	}
	// Declined: it is not asked again.
	id, _ := w.approval("T1", "collections")
	w.ok(w.Decide(w.ctx, w.agency, id, w.approver, false, "call them first"))
	w.days(60)
	w.work()
	if n := w.count(`SELECT count(*) FROM approvals WHERE agency_id=$1 AND kind='collections'`); n != 1 {
		t.Fatal("asked again after a no")
	}
}

func TestNoToCollectionsIsNotForgotten(t *testing.T) {
	w := setup(t)
	w.take("A", nil)
	until := func() string {
		t.Helper()
		for range 200 {
			w.work()
			if w.count("SELECT count(*) FROM approvals WHERE agency_id=$1 AND kind='collections' AND status='waiting'") > 0 {
				id, _ := w.approval("A", "collections")
				return id
			}
			w.days(1)
		}
		t.Fatal("nobody was ever asked")
		return ""
	}
	id, before := until(), w.bills("A")
	w.ok(w.Decide(w.ctx, w.agency, id, w.approver, false, "Give them time"))
	a := w.see("A")
	if a.Status != "open" || a.NextStatement == nil || !a.NextStatement.Equal(w.now.In(texas).Truncate(24*time.Hour).AddDate(0, 0, 30)) && a.NextStatement.Sub(w.now) < 28*24*time.Hour {
		t.Fatalf("after a no the bill stands still: %+v", a)
	}
	asked := w.now
	again := until()
	if again == id || w.now.Sub(asked) < 120*24*time.Hour {
		t.Errorf("asked again after %v", w.now.Sub(asked))
	}
	if w.bills("A") <= before {
		t.Error("asked again with no new statements")
	}
	w.ok(w.Decide(w.ctx, w.agency, again, w.approver, true, ""))
	if s := w.see("A").Status; s != "collections" {
		t.Error(s)
	}
}

func TestTextHours(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	texts := func() int {
		return w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND channel='text' AND status='test_sent'`)
	}
	w.now = time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC) // 8 p.m. in Texas
	w.work()
	if texts() != 0 {
		t.Fatal("texted at night")
	}
	w.now = time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC) // 9 a.m.
	w.work()
	if texts() != 1 {
		t.Fatal("the text never went")
	}
	stopped, err := w.TextReply(w.ctx, w.agency, "+1 555-010-0123", " Stop. ")
	w.ok(err)
	w.take("T1", nil) // the sender still says texts are fine
	w.days(30)
	w.work()
	if !stopped || texts() != 1 {
		t.Fatal("texted after STOP")
	}
}

func TestLettersAreClear(t *testing.T) {
	w := setup(t)
	w.take("T1", func(b *Balance) { b.Patient.Language = "es"; b.Lines[0].Spanish = "Soporte vital básico" })
	w.work()
	v, err := w.View(w.ctx, w.agency, "T1")
	w.ok(err)
	body, err := w.Letter(w.ctx, w.agency, "T1", v.Letters[0].ID)
	w.ok(err)
	for _, s := range []string{`lang="es"`, "Usted debe", "$300.00", "29 de enero de 2027", "Soporte vital básico",
		ShowCode(v.A.Code), "Pida ayuda", "$1,500.00", "-$900.00"} {
		if !strings.Contains(body, s) {
			t.Errorf("the letter does not say %q", s)
		}
	}
	if strings.Contains(body, "[") {
		t.Error("a phrase is missing")
	}
	// Emails and texts must not give away health or money details.
	w.ok(w.In(w.ctx, w.agency, func(tx *Tx) error {
		all, err := tx.messages("T1")
		for _, m := range all {
			if m.Channel != "mail" && (strings.Contains(m.Body+m.Subject, "PatT1") || strings.Contains(m.Body, "$") || strings.Contains(m.Body, "2026")) {
				t.Errorf("%s says too much: %s", m.Channel, m.Body)
			}
		}
		return err
	}))
	lines := v.A.Math()
	var sum int64
	for _, l := range lines[:len(lines)-1] {
		sum += l.Cents
	}
	if last := lines[len(lines)-1]; sum != last.Cents || last.Cents != 30000 {
		t.Errorf("the lines add to %d, not %d", sum, last.Cents)
	}
}

// ---- Who may be billed, end to end ----

func TestNeverBillsWhoItMayNot(t *testing.T) {
	w := setup(t)
	cases := map[string]func(*Balance){
		"MEDICAID": func(b *Balance) { b.Coverage.Type = "medicaid" },
		"QMB":      func(b *Balance) { b.Coverage.Type, b.Coverage.QMB = "medicare", true },
		"COMP":     func(b *Balance) { b.Coverage.Type = "workers_comp" },
		"VA":       func(b *Balance) { b.Coverage.Type = "va" },
		"CHILD":    func(b *Balance) { b.Patient.DateOfBirth = "2015-01-01" },
		"LATE":     func(b *Balance) { b.DateOfService = "2025-11-01" },
		"NOWHERE": func(b *Balance) {
			b.Patient.Address, b.Patient.EmailConsent, b.Patient.TextConsent = Address{}, false, false
		},
	}
	for trip, f := range cases {
		w.take(trip, f)
	}
	for range 6 {
		w.work()
		w.days(30)
	}
	for trip := range cases {
		if n := w.bills(trip); n != 0 {
			t.Errorf("%s was billed %d times", trip, n)
		}
	}
	// A child's bill goes to the guardian once one is named.
	w.wants(w.Review(w.ctx, w.agency, "CHILD", w.biller, 30000, "", "x"), "need_guardian")
	w.ok(w.Review(w.ctx, w.agency, "CHILD", w.biller, 30000, "Gar Dian", "Mother is on file at the hospital"))
	w.days(7)
	w.work()
	v, err := w.View(w.ctx, w.agency, "CHILD")
	w.ok(err)
	if !strings.HasPrefix(v.Letters[0].SendTo, "Parent or guardian Gar Dian, for PatCHILD") {
		t.Fatalf("sent to %s", v.Letters[0].SendTo)
	}
}

// ---- Money ----

func TestPaymentsPostOnce(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	var wg sync.WaitGroup
	for range 8 { // the same tap, many times at once
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.Pay(w.ctx, w.agency, "T1", 10000, TestCardOK, "tap"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if a := w.see("T1"); a.Balance != 20000 || a.Paid != 10000 {
		t.Fatalf("owes %d, paid %d", a.Balance, a.Paid)
	}
	w.wants(w.Pay(w.ctx, w.agency, "T1", 20001, TestCardOK, "b"), "bad_amount")
	w.wants(w.Pay(w.ctx, w.agency, "T1", 0, TestCardOK, "c"), "bad_amount")
	w.wants(w.Pay(w.ctx, w.agency, "T1", 100, TestCardDeclined, "d"), "declined")
	w.wants(w.Pay(w.ctx, w.agency, "T1", 100, "4111111111111111", "e"), "test_only")
	w.ok(w.Pay(w.ctx, w.agency, "T1", 20000, TestCardOK, "f"))
	if a := w.see("T1"); a.Status != "paid" {
		t.Fatal(a.Status)
	}
	w.wants(w.Pay(w.ctx, w.agency, "T1", 1, TestCardOK, "g"), "nothing_owed")
}

func TestRefundWaitsForAPerson(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.ok(w.Pay(w.ctx, w.agency, "T1", 30000, TestCardOK, "a"))
	id, err := w.AddInsurance(w.ctx, w.agency, "T1", medicaid) // after paying in full
	w.ok(err)
	w.take("T1", func(b *Balance) { b.RefileEventID, b.Coverage.Type = id, "medicaid" })
	apr, cents := w.approval("T1", "refund")
	if a := w.see("T1"); cents != 30000 || a.Balance != -30000 {
		t.Fatalf("refund %d, balance %d", cents, a.Balance)
	}
	w.wants(w.Decide(w.ctx, w.agency, apr, w.biller, true, ""), "not_approver")
	w.ok(w.Decide(w.ctx, w.agency, apr, w.approver, true, ""))
	w.wants(w.Decide(w.ctx, w.agency, apr, w.approver, true, ""), "already_decided")
	if a := w.see("T1"); a.Balance != 0 || a.Paid != 0 {
		t.Fatalf("after: %d %d", a.Balance, a.Paid)
	}
	w.event("T1", "refund.posted")
}

func TestWriteOffNeedsTwoPeople(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.ok(w.AskWriteOff(w.ctx, w.agency, "T1", w.approver, "", 5000, "courtesy"))
	id, _ := w.approval("T1", "write_off")
	w.wants(w.Decide(w.ctx, w.agency, id, w.approver, true, ""), "own_request")
	// The database holds the line too: no self-approval, no unapproved money.
	raw := func(sql string, args ...any) error {
		return w.In(w.ctx, w.agency, func(t *Tx) error { return t.exec(sql, args...) })
	}
	if raw("UPDATE approvals SET status='approved', decided_by=$1, decided_at=now() WHERE approval_id=$2", w.approver.ID, id) == nil {
		t.Fatal("the database let someone approve their own request")
	}
	if raw("UPDATE approvals SET status='approved' WHERE approval_id=$1", id) == nil {
		t.Fatal("the database let nobody approve it")
	}
	for kind, amount := range map[string]int{"write_off": -5000, "refund": 5000} {
		err := raw("INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, approval_id, created_at) VALUES ($1,'T1',$2,$3,'x',$4,now())", w.agency, kind, amount, id)
		if err == nil || !strings.Contains(err.Error(), "approved request") {
			t.Fatalf("the database took a %s with no approval: %v", kind, err)
		}
	}
	w.ok(w.Decide(w.ctx, w.agency, id, w.staff("approver"), true, ""))
	if b := w.see("T1").Balance; b != 25000 {
		t.Fatal(b)
	}
	// Writing off more than is left never turns into a refund of money nobody paid.
	w.take("T1", func(b *Balance) { b.Amounts.Coinsurance = 1000 })
	if n := w.count(`SELECT count(*) FROM approvals WHERE agency_id=$1 AND kind='refund'`); n != 0 {
		t.Fatal("offered to refund money nobody paid")
	}
}

func TestDeclinedHelpStaysPaused(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.ok(w.AskForHelp(w.ctx, w.agency, "T1", Help{Household: 2, YearlyIncomeCents: 1_000_000}))
	w.ok(w.AskWriteOff(w.ctx, w.agency, "T1", w.biller, "help", 30000, "x"))
	id, _ := w.approval("T1", "write_off")
	w.ok(w.Decide(w.ctx, w.agency, id, w.approver, false, "need more facts"))
	if a := w.see("T1"); !a.PausedFor(PauseHelp) || a.Balance != 30000 {
		t.Fatal("a no from the approver restarted billing")
	}
	w.ok(w.Answer(w.ctx, w.agency, "T1", w.biller, "help", "Your income is over our limit."))
	if w.see("T1").Paused() {
		t.Fatal("still paused after the answer")
	}
}

func TestBankruptcyDischarge(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.ok(w.TakeNotice(w.ctx, w.agency, "system", Notice{"T1", "bankruptcy", "2026-12-20", ""}))
	w.wants(w.AskWriteOff(w.ctx, w.agency, "T1", w.biller, "bankruptcy", 100, "part"), "bad_amount")
	w.ok(w.AskWriteOff(w.ctx, w.agency, "T1", w.biller, "bankruptcy", 30000, "discharged"))
	if !w.see("T1").PausedFor(PauseBankruptcy) {
		t.Fatal("asking ended the pause")
	}
	id, _ := w.approval("T1", "write_off")
	w.ok(w.Decide(w.ctx, w.agency, id, w.approver, true, ""))
	if a := w.see("T1"); a.Balance != 0 || a.Status != "closed" {
		t.Fatalf("%d %s", a.Balance, a.Status)
	}
	if n := w.count(`SELECT count(*) FROM messages WHERE agency_id=$1`); n != 0 {
		t.Fatal("wrote to someone in bankruptcy")
	}
}

// ---- Plans ----

func TestPlan(t *testing.T) {
	w := setup(t)
	w.take("T1", func(b *Balance) { b.Amounts.Coinsurance = 10001 })
	w.wants(w.StartPlan(w.ctx, w.agency, "T1", 5), "need_plan")
	w.wants(w.StartPlan(w.ctx, w.agency, "T1", 12), "need_plan") // under the $25 minimum
	w.ok(w.StartPlan(w.ctx, w.agency, "T1", 3))
	p := w.see("T1").Plan
	var sum int64
	for _, i := range p.Items {
		sum += i.AmountCents
	}
	if len(p.Items) != 3 || sum != 10001 || p.Items[0].AmountCents != 3334 || p.Items[2].AmountCents != 3333 {
		t.Fatalf("%+v", p.Items)
	}
	w.work()
	if w.bills("T1") != 0 {
		t.Fatal("sent an ordinary statement during a plan")
	}
	w.days(23) // a week before the first payment
	w.work()
	w.work()
	if n := w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND kind='plan_due' AND channel='mail'`); n != 1 {
		t.Fatalf("%d notices", n)
	}
	w.ok(w.Pay(w.ctx, w.agency, "T1", 5000, TestCardOK, "a")) // one and a half payments
	if n := w.see("T1").Plan.Next(); n.Number != 2 || n.Left() != 1668 {
		t.Fatalf("%+v", n)
	}
	// Money trouble in the middle: the pause moves the dates.
	w.days(30)
	w.ok(w.AskForHelp(w.ctx, w.agency, "T1", Help{Household: 1}))
	w.days(100)
	w.work()
	if w.see("T1").Plan == nil {
		t.Fatal("the plan broke during a pause")
	}
	w.ok(w.Answer(w.ctx, w.agency, "T1", w.biller, "help", "We need proof of income."))
	a := w.see("T1")
	if got, want := a.Plan.Next().DueOn.Format(time.DateOnly), w.now.AddDate(0, 0, 14).Format(time.DateOnly); got != want {
		t.Fatalf("next payment due %s, want %s", got, want)
	}
	w.ok(w.Pay(w.ctx, w.agency, "T1", a.Balance, TestCardOK, "b"))
	if a := w.see("T1"); a.Plan != nil || a.Status != "paid" {
		t.Fatal("the plan did not finish")
	}
}

func TestMissedPlanGoesBackToBills(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	w.ok(w.StartPlan(w.ctx, w.agency, "T1", 6))
	w.days(45)
	w.work()
	if w.see("T1").Plan == nil || w.count(`SELECT count(*) FROM messages WHERE agency_id=$1 AND kind='plan_late' AND channel='mail'`) != 1 {
		t.Fatal("one missed payment should get one letter")
	}
	w.days(30)
	w.work()
	w.work()
	if a := w.see("T1"); a.Plan != nil || a.Sent != 1 || a.Status != "open" {
		t.Fatalf("plan %v, sent %d", a.Plan, a.Sent)
	}
	if w.count(`SELECT count(*) FROM approvals WHERE agency_id=$1`) != 0 {
		t.Fatal("went straight toward collections")
	}
}

func TestMonthEnds(t *testing.T) {
	d := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	for n, want := range []string{"2027-01-31", "2027-02-28", "2027-03-31", "2027-04-30"} {
		if got := monthsAfter(d, n).Format(time.DateOnly); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
}

// ---- Taking balances in ----

func TestBalanceMessages(t *testing.T) {
	w := setup(t)
	b := w.balance("T1", nil)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := w.post(b); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := w.count("SELECT count(*) FROM ledger WHERE agency_id=$1"); n != 1 {
		t.Fatalf("%d ledger entries for one balance", n)
	}
	changed := b
	changed.Amounts.Coinsurance = 1
	_, err := w.post(changed)
	w.wants(err, "message_reused")
	_, err = w.post(w.balance("T1", func(b *Balance) { b.AsOf = "2026-12-29" }))
	w.wants(err, "out_of_date")
	_, err = w.post(w.balance("T1", func(b *Balance) { b.Patient.LastName = "Other" }))
	w.wants(err, "different_patient")

	for name, c := range map[string]struct {
		code   string
		change func(*Balance)
	}{
		"id":       {"bad_id", func(b *Balance) { b.TripID = "a b" }},
		"date":     {"bad_date", func(b *Balance) { b.DateOfService = "12/01/2026" }},
		"noday":    {"bad_date", func(b *Balance) { b.DateOfService = "2026-02-30" }},
		"future":   {"bad_date", func(b *Balance) { b.DateOfService = "2027-06-01" }},
		"negative": {"bad_amount", func(b *Balance) { b.Amounts.InsurancePaid = -1 }},
		"lines":    {"bad_amount", func(b *Balance) { b.Lines[0].ChargeCents-- }},
		"coverage": {"bad_value", func(b *Balance) { b.Coverage.Type = "medicade" }},
		"denied":   {"bad_value", func(b *Balance) { b.Coverage.ClaimStatus = "denied" }},
		"died":     {"bad_date", func(b *Balance) { b.Patient.DeceasedOn = "2026-11-30" }},
		"name":     {"missing", func(b *Balance) { b.Patient.FirstName = " " }},
	} {
		_, err := w.post(w.balance("X"+name, c.change))
		var p *Problem
		if !errors.As(err, &p) || p.Code != c.code {
			t.Errorf("%s: got %v, want %s", name, err, c.code)
		}
	}
	_, err = w.TakeBalance(w.ctx, w.agency, []byte(`{"ammount": 1}`))
	w.wants(err, "bad_json")
	_, err = w.TakeBalance(w.ctx, w.agency, []byte(`{"amounts": {"charge_cents": 10.5}}`))
	w.wants(err, "bad_json")
	if n := w.count("SELECT count(*) FROM accounts WHERE agency_id=$1"); n != 1 {
		t.Fatal("a bad message left something behind")
	}
}

func TestAmountChangeStartsOver(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	for range 3 {
		w.work()
		w.days(30)
	}
	w.ok(w.Pay(w.ctx, w.agency, "T1", 1000, TestCardOK, "a"))
	a := w.take("T1", func(b *Balance) { b.Amounts.Coinsurance = 20000 })
	if a.BalanceCents != 19000 || a.StatementsSent != 0 || a.NextStatementOn == nil {
		t.Fatalf("%+v", a)
	}
}

// ---- Separation and records ----

func TestAgenciesAreSeparate(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	other := "t-" + randomLetters(10)
	w.addAgency(other)
	_, err := w.Trip(w.ctx, other, "T1")
	w.wants(err, "not_found")
	_, err = w.post(w.balance("T2", func(b *Balance) { b.AgencyID = other }))
	w.wants(err, "wrong_agency")
	// Even a query with no agency filter sees nothing.
	for _, table := range []string{"accounts", "intake", "ledger", "messages", "outbox", "audit_log", "pauses", "requests", "plans", "installments", "approvals"} {
		w.ok(w.In(w.ctx, other, func(tx *Tx) error {
			var n int
			err := tx.QueryRow(w.ctx, "SELECT count(*) FROM "+table).Scan(&n)
			if n != 0 {
				t.Errorf("%s leaks %d rows", table, n)
			}
			return err
		}))
	}
	var n int
	w.ok(w.DB.QueryRow(w.ctx, "SELECT count(*) FROM accounts").Scan(&n))
	if n != 0 {
		t.Error("a query with no agency set sees rows")
	}
}

func TestRecordsCannotBeEdited(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	for _, table := range []string{"audit_log", "ledger"} {
		for _, role := range []string{"patients_app", "none"} { // the program, then the database owner
			for _, sql := range []string{"UPDATE patients.%s SET trip_id='x'", "DELETE FROM patients.%s", "TRUNCATE patients.%s"} {
				tx, err := w.DB.Begin(w.ctx)
				w.ok(err)
				_, err = tx.Exec(w.ctx, "SET LOCAL ROLE "+role)
				w.ok(err)
				_, err = tx.Exec(w.ctx, "SELECT set_config('app.agency_id', $1, true)", w.agency)
				w.ok(err)
				if _, err := tx.Exec(w.ctx, fmt.Sprintf(sql, table)); err == nil {
					t.Errorf("%s as %s worked", fmt.Sprintf(sql, table), role)
				}
				tx.Rollback(w.ctx)
			}
		}
	}
}

// ---- Signing in ----

func TestPatientSignIn(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	code := ShowCode(w.see("T1").Code)
	tok, err := w.PatientSignIn(w.ctx, strings.ToLower(" "+code), "1970-02-03")
	w.ok(err)
	if a, trip, err := w.PatientSession(w.ctx, tok); err != nil || a != w.agency || trip != "T1" {
		t.Fatal(a, trip, err)
	}
	w.now = w.now.Add(31 * time.Minute)
	_, _, err = w.PatientSession(w.ctx, tok)
	w.wants(err, "sign_in")
	_, err = w.PatientSignIn(w.ctx, "AAAAA-AAAAA", "1970-02-03")
	w.wants(err, "sign_in")
	for i := range 5 {
		_, err = w.PatientSignIn(w.ctx, code, "1980-01-01")
		w.wants(err, map[bool]string{true: "locked", false: "sign_in"}[i == 4])
	}
	_, err = w.PatientSignIn(w.ctx, code, "1970-02-03")
	w.wants(err, "locked")
	w.now = w.now.Add(16 * time.Minute)
	_, err = w.PatientSignIn(w.ctx, code, "1970-02-03")
	w.ok(err)
}

func TestStaffSignIn(t *testing.T) {
	w := setup(t)
	email := strings.ToLower(randomLetters(10)) + "@example.com"
	_, secret, err := w.AddStaff(w.ctx, email, "Bea", "a long password", map[string]string{w.agency: "biller"})
	w.ok(err)
	code := TOTP(secret, w.now.Unix()/30)
	_, err = w.StaffSignIn(w.ctx, email, "a long password", "000000")
	w.wants(err, "sign_in")
	_, err = w.StaffSignIn(w.ctx, email, "wrong password", code)
	w.wants(err, "sign_in")
	tok, err := w.StaffSignIn(w.ctx, email, "a long password", code)
	w.ok(err)
	_, err = w.StaffSignIn(w.ctx, email, "a long password", code) // a code works once
	w.wants(err, "sign_in")
	who, agencies, err := w.StaffSession(w.ctx, tok)
	w.ok(err)
	if who.Name != "Bea" || len(agencies) != 1 || agencies[0].Role != "biller" {
		t.Fatal(who, agencies)
	}
}

func TestTOTPMatchesTheStandard(t *testing.T) {
	// RFC 6238, appendix B, last six digits.
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 20000000000: "353130"} {
		if got := TOTP(secret, at/30); got != want {
			t.Errorf("%d: %s, want %s", at, got, want)
		}
	}
}

func TestDollars(t *testing.T) {
	for c, want := range map[int64]string{0: "$0.00", 5: "$0.05", 123456: "$1,234.56", -100: "-$1.00", 100000000: "$1,000,000.00"} {
		if got := Dollars(c); got != want {
			t.Errorf("%d: %s, want %s", c, got, want)
		}
	}
}

// ---- Updating while working ----

func TestUpdatingTheTablesWhileWorking(t *testing.T) {
	// "migrate" runs at every start, and an older copy may still be at work. It
	// used to knot up with live work, and PostgreSQL then stopped one of them.
	w := setup(t)
	knots := func() (n int) {
		time.Sleep(1200 * time.Millisecond) // PostgreSQL writes its counts once a second
		w.ok(w.DB.QueryRow(w.ctx, "SELECT deadlocks FROM pg_stat_database WHERE datname=current_database()").Scan(&n))
		return
	}
	before := knots()
	until := time.Now().Add(4 * time.Second) // by the clock: cutting work off would look like a fault
	busy := func() bool { return time.Now().Before(until) }
	like := w.balance("X", nil)
	var wg sync.WaitGroup
	var taken, updates atomic.Int64
	for n := range 10 {
		wg.Go(func() {
			for i := 0; busy(); i++ {
				b := like
				b.TripID, b.ClaimID, b.MessageID = fmt.Sprintf("W%d-%d", n, i), fmt.Sprintf("C%d-%d", n, i), fmt.Sprintf("w-%d-%d", n, i)
				b.Patient.LastName = "Busy" + b.TripID
				raw, _ := json.Marshal(b)
				if _, err := w.TakeBalance(w.ctx, w.agency, raw); err == nil {
					taken.Add(1)
				} else {
					t.Error("live work was stopped:", err)
				}
			}
		})
	}
	for busy() {
		if err := Migrate(w.ctx, os.Getenv("TEST_DATABASE_URL")); err == nil {
			updates.Add(1)
		} else {
			t.Error("the update was stopped:", err)
		}
	}
	wg.Wait()
	if n := knots() - before; n > 0 {
		t.Errorf("PostgreSQL had to break %d knots", n)
	}
	t.Logf("%d bills taken during %d updates", taken.Load(), updates.Load())
	if taken.Load() < 20 || updates.Load() == 0 {
		t.Error("one kept the other from working")
	}
}
