package books

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/clients/internal/scratch"
)

type bench struct {
	*testing.T
	s        *Service
	now      time.Time
	mu       sync.Mutex
	one, two *Viewer // managers
	password string
	secret   string
}

func (b *bench) at(s string) {
	b.Helper()
	loc, _ := time.LoadLocation("America/Chicago")
	n, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		b.Fatal(err)
	}
	b.mu.Lock()
	b.now = n
	b.mu.Unlock()
}

func start(t *testing.T) *bench {
	b := &bench{T: t}
	dsn, ctx := scratch.DB(t), context.Background()
	for range 2 {
		if err := Migrate(ctx, dsn); err != nil {
			t.Fatal(err)
		}
	}
	b.at("2026-03-10 09:00")
	var err error
	b.s, err = Open(ctx, dsn, func() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.s.DB.Close)
	for _, id := range []string{"AAA", "BBB"} {
		b.ok(b.s.AddAgency(ctx, Agency{ID: id, Name: id + " EMS", Timezone: "America/Chicago", CloseDay: 5}, "2026-03"))
	}
	b.one, b.two = b.person("one@x.example", "manager"), b.person("two@x.example", "manager")
	return b
}

func (b *bench) person(email, role string, at ...string) *Viewer {
	b.Helper()
	var err error
	b.password, b.secret, err = b.s.AddPerson(context.Background(), email, strings.Split(email, "@")[0], role, at)
	b.ok(err)
	v := &Viewer{Email: email, Role: role, Side: "agency", Agencies: at, Name: strings.Split(email, "@")[0]}
	if role == "manager" || role == "biller" {
		v.Side = "company"
	}
	if role == "manager" {
		v.Agencies = []string{"AAA", "BBB"}
	}
	b.ok(b.s.DB.QueryRow(context.Background(), "SELECT person_id FROM people WHERE email=$1", email).Scan(&v.ID))
	return v
}

func (b *bench) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func (b *bench) no(err error, code string) {
	b.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		b.Fatalf("got %v, wanted the refusal %q", err, code)
	}
}

func flat(goes string, f Fee) Terms {
	f.PayerKinds = Kinds
	return Terms{MoneyGoesTo: goes, Fees: []Fee{f}, DueDays: 30}
}

func (b *bench) contract(agency, month string, c Terms) {
	b.Helper()
	id, err := b.s.ProposeContract(context.Background(), b.one, agency, month, c)
	b.ok(err)
	b.no(b.s.DecideContract(context.Background(), b.one, agency, id, true), "second_person")
	b.ok(b.s.DecideContract(context.Background(), b.two, agency, id, true))
}

func trip(id, status string) Trip {
	return Trip{TripID: id, Version: 1, ServiceDate: "2026-03-02", Patient: "Test Person", PayerKind: "medicare", Status: status}
}
func entry(id, trip, date, kind string, cents int64) Entry {
	return Entry{EntryID: id, TripID: trip, Date: date, Kind: kind, PayerKind: "medicare", Cents: cents}
}

func TestPercentageRule(t *testing.T) {
	pct := Fee{Type: "percent", Bps: 600}
	for _, c := range []struct {
		name  string
		terms Terms
		code  string
	}{
		{"agency's own account", flat("agency", pct), ""},
		{"Medicare pays us", flat("billing_company", pct), "percent_not_allowed"},
		{"fixed amount while Medicare pays us", flat("billing_company", Fee{Type: "per_trip", Cents: 3000}), ""},
		{"only Medicaid by percentage", Terms{MoneyGoesTo: "billing_company", Fees: []Fee{{PayerKinds: []string{"medicaid"}, Type: "percent", Bps: 1}, {PayerKinds: slices.DeleteFunc(slices.Clone(Kinds), func(k string) bool { return k == "medicaid" }), Type: "none"}}}, "percent_not_allowed"},
		{"a payer left out", Terms{MoneyGoesTo: "agency", Fees: []Fee{{PayerKinds: Kinds[1:], Type: "none"}}}, "bad_terms"},
		{"a payer named twice", Terms{MoneyGoesTo: "agency", Fees: []Fee{{PayerKinds: Kinds, Type: "none"}, {PayerKinds: Kinds[:1], Type: "none"}}}, "bad_terms"},
		{"over 30 percent", flat("agency", Fee{Type: "percent", Bps: 3001}), "bad_terms"},
	} {
		b := &bench{T: t}
		if err := c.terms.Check(); c.code == "" && err != nil {
			t.Errorf("%s: %v", c.name, err)
		} else if c.code != "" {
			b.no(err, c.code)
		}
	}
}

func TestPrice(t *testing.T) {
	st := func(trips int, got int64) *Statement {
		return &Statement{ByPayer: []PayerLine{{PayerKind: "medicare", TripsBilled: trips, CollectedCents: got}}}
	}
	pct := flat("agency", Fee{Type: "percent", Bps: 625})
	low := pct
	low.MinimumCents = 50000
	each := flat("agency", Fee{Type: "per_trip", Cents: 3250})
	for _, c := range []struct {
		name         string
		terms        Terms
		st           *Statement
		carried      int64
		total, carry int64
	}{
		{"6.25% of $100.08 is $6.255, rounded up", pct, st(1, 10008), 0, 626, 0},
		{"a takeback month owes them", pct, st(0, -10008), 0, 0, -626},
		{"the credit is used next month", pct, st(0, 20000), -626, 624, 0},
		{"the credit is larger than the month", pct, st(0, 1600), -626, 0, -526},
		{"the minimum", low, st(1, 10000), 0, 50000, 0},
		{"the minimum with a credit moved on", low, st(1, -10000), 0, 50000, -625},
		{"by the trip", each, st(3, 99999), 0, 9750, 0},
	} {
		lines, total, carry := Price(&c.terms, c.st, c.carried)
		var sum int64
		for _, l := range lines {
			sum += l.Cents
		}
		if total != c.total || carry != c.carry || sum != total {
			t.Errorf("%s: total %d carry %d, lines add to %d", c.name, total, carry, sum)
		}
	}
}

func TestSignIn(t *testing.T) {
	b, ctx := start(t), context.Background()
	v := b.person("staff@a.example", "agency_staff", "AAA")
	in := func(pw, code string) (string, error) { return b.s.SignIn(ctx, " Staff@A.example ", pw, code) }
	code := Code(b.secret, b.now)
	token, err := in(b.password, code)
	b.ok(err)
	if _, err = in(b.password, code); err == nil {
		t.Fatal("a code worked twice")
	}
	who, err := b.s.Who(ctx, token)
	b.ok(err)
	if who == nil || who.ID != v.ID || !slices.Equal(who.Agencies, []string{"AAA"}) {
		t.Fatalf("signed in as %+v", who)
	}
	b.now = b.now.Add(31 * time.Minute)
	if who, _ = b.s.Who(ctx, token); who != nil {
		t.Fatal("a session that rested 31 minutes still works")
	}
	// Forty guesses at the same moment: no more than five are really checked before the lock.
	var g sync.WaitGroup
	var mu sync.Mutex
	checked := 0
	for range 40 {
		g.Go(func() {
			_, err := in("wrong", "000000")
			var p *Problem
			if errors.As(err, &p) && p.Code == "sign_in" {
				mu.Lock()
				checked++
				mu.Unlock()
			}
		})
	}
	g.Wait()
	if checked > maxTries {
		t.Fatalf("%d guesses were checked", checked)
	}
	_, err = in(b.password, Code(b.secret, b.now))
	b.no(err, "locked")
	b.now = b.now.Add(16 * time.Minute)
	token, err = in(b.password, Code(b.secret, b.now))
	b.ok(err)
	for range 22 { // busy all day, but no longer than ten hours
		b.now = b.now.Add(28 * time.Minute)
		who, _ = b.s.Who(ctx, token)
	}
	if who != nil {
		t.Fatal("a session outlived ten hours")
	}
	b.now = b.now.Add(time.Minute)
	token, err = in(b.password, Code(b.secret, b.now))
	b.ok(err)
	b.ok(b.s.RemovePerson(ctx, "staff@a.example"))
	if who, _ = b.s.Who(ctx, token); who != nil {
		t.Fatal("a removed person is still signed in")
	}
}

func TestMonth(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.contract("AAA", "2026-03", flat("agency", Fee{Type: "percent", Bps: 1000}))
	first := &Feed{MessageID: "m1", AgencyID: "AAA", Trips: []Trip{trip("t1", "closed")},
		Entries: []Entry{entry("e1", "t1", "2026-03-04", "charge", 100000), entry("e2", "t1", "2026-03-20", "payer_payment", 40000), entry("e3", "t1", "2026-03-20", "contractual", 50000)}}
	for range 2 {
		got, err := b.s.Take(ctx, first)
		b.ok(err)
		if *got != (Taken{Trips: 1, Entries: 3}) {
			t.Fatalf("took %+v", got)
		}
	}
	other := *first
	other.Trips = nil
	_, err := b.s.Take(ctx, &other)
	b.no(err, "message_changed")
	_, err = b.s.Take(ctx, &Feed{MessageID: "m2", AgencyID: "AAA", Trips: []Trip{trip("t9", "closed")}, Entries: []Entry{entry("e2", "t1", "2026-03-20", "payer_payment", 40001)}})
	b.no(err, "entry_changed")
	var n int
	b.ok(b.s.In(ctx, "AAA", func(tx *Tx) error { _, err := tx.one("SELECT count(*) FROM trips", nil, &n); return err }))
	if n != 1 {
		t.Fatal("part of a refused message was kept")
	}
	months := func() int {
		n, err := b.s.CloseDue(ctx, "AAA")
		b.ok(err)
		return n
	}
	b.at("2026-04-05 05:59")
	if months() != 0 {
		t.Fatal("March closed too soon")
	}
	b.at("2026-04-05 06:00")
	if months() != 1 || months() != 0 {
		t.Fatal("March did not close once")
	}
	before, err := b.s.KeyStatement(ctx, "AAA", "2026-03")
	b.ok(err)
	if before.ClosingCents != 10000 || before.CollectedCents != 40000 {
		t.Fatalf("March is %+v", before)
	}
	// Money for March that arrives now goes to April, marked late. March stays as it was.
	got, err := b.s.Take(ctx, &Feed{MessageID: "m3", AgencyID: "AAA", Entries: []Entry{entry("e4", "t1", "2026-03-31", "payer_payment", 10000), entry("e5", "t1", "2026-04-02", "payer_payment", -45000)}})
	b.ok(err)
	if got.Late != 1 {
		t.Fatalf("%d were late", got.Late)
	}
	b.at("2026-05-05 06:00")
	months()
	april, err := b.s.KeyStatement(ctx, "AAA", "2026-04")
	b.ok(err)
	if april.OpeningCents != 10000 || april.ClosingCents != 45000 || april.LateCount != 1 || april.Late[0].EntryID != "e4" {
		t.Fatalf("April is %+v", april)
	}
	if after, _ := b.s.KeyStatement(ctx, "AAA", "2026-03"); string(mustJSON(after)) != string(mustJSON(before)) {
		t.Fatal("a closed statement changed")
	}
	for _, sql := range []string{"UPDATE statements SET body='{}'", "DELETE FROM statements", "UPDATE entries SET cents=1", "DELETE FROM entries", "DELETE FROM log", "UPDATE invoices SET total_cents=1", "DELETE FROM invoices", "TRUNCATE entries"} {
		if b.s.In(ctx, "AAA", func(tx *Tx) error { return tx.exec(sql) }) == nil {
			t.Errorf("the database allowed %s", sql)
		}
	}
	// The takeback made April's bill negative: nothing due, and the credit moves on.
	inv, _, _, err := b.s.Invoice(ctx, b.one, "AAA", "inv-2026-04")
	b.ok(err)
	if inv.Total != 0 || inv.Carried != -3500 {
		t.Fatalf("April's invoice is %+v", inv)
	}
	_, err = b.s.ProposeContract(ctx, b.one, "AAA", "2026-04", flat("agency", Fee{Type: "none"}))
	b.no(err, "month_closed")
}

func TestInvoiceMoney(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.contract("AAA", "2026-03", flat("agency", Fee{Type: "per_trip", Cents: 10000}))
	_, err := b.s.Take(ctx, &Feed{MessageID: "m", AgencyID: "AAA", Trips: []Trip{trip("t1", "sent")}, Entries: []Entry{entry("e1", "t1", "2026-03-04", "charge", 100000)}})
	b.ok(err)
	b.at("2026-04-06 10:00")
	_, err = b.s.CloseDue(ctx, "AAA")
	b.ok(err)
	boss := b.person("boss@a.example", "agency_manager", "AAA")
	l, err := b.s.Invoices(ctx, boss, "AAA")
	b.ok(err)
	if len(l) != 0 {
		t.Fatal("an agency saw a bill nobody approved")
	}
	id := "inv-2026-03"
	b.no(b.s.Receive(ctx, b.one, "AAA", id, "2026-04-06", 100, "early"), "not_issued")
	n, err := b.s.Approve(ctx, b.one, "AAA", id)
	b.ok(err)
	if n != 1001 {
		t.Fatalf("the first number is %d", n)
	}
	_, err = b.s.Approve(ctx, b.two, "AAA", id)
	b.no(err, "already_decided")
	b.no(b.s.Receive(ctx, b.one, "AAA", id, "2026-04-07", 100, "tomorrow"), "bad_date")
	b.no(b.s.Receive(ctx, b.one, "AAA", id, "2026-04-06", 10001, "too much"), "bad_amount")
	// Ten people record the same check at once. It counts once.
	var g sync.WaitGroup
	for range 10 {
		g.Go(func() { b.s.Receive(ctx, b.one, "AAA", id, "2026-04-06", 4000, "CHK 1") }) //nolint:errcheck // nine are refused
	}
	g.Wait()
	b.ok(b.s.Credit(ctx, b.one, "AAA", id, 1000, "Goodwill for a late bill"))
	_, _, credits, err := b.s.Invoice(ctx, b.one, "AAA", id)
	b.ok(err)
	b.no(b.s.Credit(ctx, b.one, "AAA", id, 9001, "More than is left"), "bad_amount")
	_, err = b.s.Approve(ctx, b.one, "AAA", credits[0].ID)
	b.no(err, "second_person")
	if n, err = b.s.Approve(ctx, b.two, "AAA", credits[0].ID); err != nil || n != 1002 {
		t.Fatalf("the credit is %d, %v", n, err)
	}
	inv, paid, _, err := b.s.Invoice(ctx, boss, "AAA", id)
	b.ok(err)
	if inv.Balance() != 5000 || len(paid) != 1 {
		t.Fatalf("%d is owed after %d payments", inv.Balance(), len(paid))
	}
}

// Every rule about who may do what, in one table.
func TestRoles(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.ok2(b.s.Take(ctx, &Feed{MessageID: "m", AgencyID: "AAA", Trips: []Trip{trip("t1", "sent")}, Runs: []Run{{RunID: "r1", Version: 1, ServiceDate: "2026-03-02", Outcome: "transported"}},
		Requests: []Request{{RequestID: "q1", TripID: "t1", Kind: "pcs", AskedOn: "2026-03-05", DueOn: "2026-03-08", Status: "open"}}}))
	biller, boss, staff := b.person("b@x.example", "biller", "AAA"), b.person("m@a.example", "agency_manager", "AAA"), b.person("s@a.example", "agency_staff", "AAA")
	outsider := b.person("m@b.example", "agency_manager", "BBB")
	pdf := []byte("%PDF-1.4 made up")
	for _, c := range []struct {
		what string
		do   func(*Viewer) error
		may  []*Viewer
	}{
		{"trips", func(v *Viewer) error { _, _, err := b.s.Trips(ctx, v, "AAA", Search{}); return err }, []*Viewer{b.one, biller, boss, staff}},
		{"one trip", func(v *Viewer) error { _, err := b.s.Trip(ctx, v, "AAA", "t1"); return err }, []*Viewer{b.one, biller, boss, staff}},
		{"dispatch check", func(v *Viewer) error { _, err := b.s.Runs(ctx, v, "AAA", "2026-03-01", "2026-03-31"); return err }, []*Viewer{b.one, biller, boss, staff}},
		{"papers", func(v *Viewer) error { _, err := b.s.Papers(ctx, v, "AAA"); return err }, []*Viewer{b.one, biller, boss, staff}},
		{"statements", func(v *Viewer) error { _, err := b.s.Statements(ctx, v, "AAA"); return err }, []*Viewer{b.one, biller, boss}},
		{"month so far", func(v *Viewer) error { _, err := b.s.SoFar(ctx, v, "AAA"); return err }, []*Viewer{b.one, biller, boss}},
		{"invoices", func(v *Viewer) error { _, err := b.s.Invoices(ctx, v, "AAA"); return err }, []*Viewer{b.one, boss}},
		{"send a paper", func(v *Viewer) error { return b.s.SendPaper(ctx, v, "AAA", "q1", "pcs.pdf", "", pdf) }, []*Viewer{boss, staff}},
		{"explain a run", func(v *Viewer) error { return b.s.ExplainRun(ctx, v, "AAA", "r1", "Confirmed as a standby") }, []*Viewer{b.one, biller}},
		{"write a contract", func(v *Viewer) error {
			_, err := b.s.ProposeContract(ctx, v, "AAA", "2026-03", flat("agency", Fee{Type: "none"}))
			return err
		}, []*Viewer{b.one}},
		{"see who did what", func(v *Viewer) error { _, err := b.s.Log(ctx, v, "AAA"); return err }, []*Viewer{b.one}},
	} {
		for _, v := range []*Viewer{b.one, biller, boss, staff, outsider} {
			err := c.do(v)
			switch {
			case v == outsider:
				b.no(err, "not_found")
			case slices.Contains(c.may, v) && err != nil:
				t.Errorf("%s (%s) could not: %s: %v", v.Name, v.Role, c.what, err)
			case !slices.Contains(c.may, v) && !errors.Is(err, ErrNotAllowed):
				t.Errorf("%s (%s) could: %s: %v", v.Name, v.Role, c.what, err)
			}
		}
	}
}

func (b *bench) ok2(_ any, err error) { b.Helper(); b.ok(err) }

// A run with a trip that claims to be billed, without a charge, is not accounted for.
func TestDispatchCheck(t *testing.T) {
	b, ctx := start(t), context.Background()
	run := func(id, trip, outcome string) Run {
		return Run{RunID: id, Version: 1, ServiceDate: "2026-03-02", Outcome: outcome, TripID: trip}
	}
	no := trip("t4", "not_billed")
	no.Reason = "Patient walked to the ambulance"
	b.ok2(b.s.Take(ctx, &Feed{MessageID: "m", AgencyID: "AAA", Trips: []Trip{trip("t1", "sent"), trip("t2", "sent"), trip("t3", "checking"), no, trip("t5", "closed")},
		Runs:    []Run{run("r1", "t1", "transported"), run("r2", "t2", "transported"), run("r3", "t3", "transported"), run("r4", "t4", "transported"), run("r5", "", "transported"), run("r6", "", "cancelled"), run("r7", "t-gone", "transported")},
		Entries: []Entry{entry("e1", "t1", "2026-03-04", "charge", 1000)}}))
	b.at("2026-03-04 09:00") // two days after: the chart may still come
	c, err := b.s.Runs(ctx, b.one, "AAA", "2026-03-01", "2026-03-31")
	b.ok(err)
	if c.Counts["missing"] != 1 || c.Counts["working"] != 3 {
		t.Errorf("after two days: %v", c.Counts)
	}
	b.at("2026-03-05 09:00")
	c, err = b.s.Runs(ctx, b.one, "AAA", "2026-03-01", "2026-03-31")
	b.ok(err)
	got := map[string]string{}
	for _, r := range c.Runs {
		got[r.RunID] = r.State
	}
	for id, want := range map[string]string{"r1": "billed", "r2": "missing", "r3": "working", "r4": "reason", "r5": "missing", "r6": "reason", "r7": "missing"} {
		if got[id] != want {
			t.Errorf("%s is %s, should be %s", id, got[id], want)
		}
	}
	if !slices.Equal(c.Unlisted, []string{"t5"}) {
		t.Errorf("trips without a run: %v", c.Unlisted)
	}
	b.at("2028-03-10 09:00") // two years later nobody has explained them, so they still count
	o, err := b.s.Overview(ctx, b.one, "AAA")
	b.ok(err)
	if o.Missing != 3 {
		t.Errorf("%d are missing after two years", o.Missing)
	}
}

// The database itself keeps agencies apart, even if a query forgets to ask.
func TestRowRules(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.contract("AAA", "2026-03", flat("agency", Fee{Type: "none"}))
	b.ok2(b.s.Take(ctx, &Feed{MessageID: "m", AgencyID: "AAA", Trips: []Trip{trip("t1", "sent")}, Runs: []Run{{RunID: "r1", Version: 1, ServiceDate: "2026-03-02", Outcome: "transported"}},
		Entries:  []Entry{entry("e1", "t1", "2026-03-04", "charge", 1000)},
		Requests: []Request{{RequestID: "q1", TripID: "t1", Kind: "pcs", AskedOn: "2026-03-05", DueOn: "2026-03-08", Status: "open"}}}))
	staff := b.person("s@a.example", "agency_staff", "AAA")
	b.ok(b.s.SendPaper(ctx, staff, "AAA", "q1", "x.pdf", "", []byte("%PDF-x")))
	b.ok(b.s.DecidePaper(ctx, b.one, "AAA", "q1", true, ""))
	b.at("2026-04-05 07:00")
	b.ok2(b.s.CloseDue(ctx, "AAA"))
	b.ok2(b.s.Approve(ctx, b.one, "AAA", "inv-2026-03"))
	tables := []string{}
	rows, err := b.s.DB.Query(ctx, "SELECT table_name::text FROM information_schema.columns WHERE table_schema='clients' AND column_name='agency_id' AND table_name NOT IN ('agencies','api_keys','people_agencies') ORDER BY 1")
	b.ok(err)
	for rows.Next() {
		var n string
		b.ok(rows.Scan(&n))
		tables = append(tables, n)
	}
	if len(tables) < 11 {
		t.Fatalf("only %v were found", tables)
	}
	for _, name := range tables {
		count := func(agency string) (n int) {
			b.ok(b.s.In(ctx, agency, func(tx *Tx) error {
				_, err := tx.one("SELECT count(*) FROM "+name+" WHERE agency_id='AAA'", nil, &n)
				return err
			}))
			return
		}
		if n := count("AAA"); n == 0 && name != "receipts" {
			t.Errorf("%s is empty, so this proves nothing about it", name)
		}
		if n := count("BBB"); n != 0 {
			t.Errorf("BBB sees %d rows of AAA in %s", n, name)
		}
	}
	if b.s.In(ctx, "BBB", func(tx *Tx) error {
		return tx.exec("INSERT INTO runs (agency_id, run_id, version, service_date, outcome) VALUES ('AAA','x',1,'2026-03-02','refused')")
	}) == nil {
		t.Error("BBB wrote a row for AAA")
	}
}
