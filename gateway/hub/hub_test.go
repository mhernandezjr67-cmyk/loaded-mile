package hub_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/gateway/bank"
	"loadedmile/gateway/door"
	"loadedmile/gateway/hub"
	"loadedmile/gateway/letter"
	"loadedmile/gateway/pass"
	"loadedmile/gateway/pretend"
	"loadedmile/gateway/prove"
)

// scratch makes an empty database on the server in TEST_DATABASE_URL and drops it afterwards.
// A user who may not make databases gets the one named there, but only if no gateway lives in it.
func scratch(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("set TEST_DATABASE_URL to a PostgreSQL server")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "gateway"
	name := fmt.Sprintf("gateway_test_%d", time.Now().UnixNano())
	undo := "DROP DATABASE " + name + " WITH (FORCE)"
	var no *pgconn.PgError
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err == nil {
		cfg.ConnConfig.Database = name
	} else if errors.As(err, &no) && no.Code == "42501" {
		var there bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname='gateway')").Scan(&there); err != nil || there {
			t.Fatalf("this user may not make databases, and the one it has already holds a gateway (%v)", err)
		}
		undo = "DROP SCHEMA IF EXISTS gateway CASCADE"
	} else {
		t.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		if _, err := admin.Exec(ctx, undo); err != nil {
			t.Error(err)
		}
		admin.Close(ctx)
	})
	for range 2 { // twice changes nothing
		if err := hub.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

type bench struct {
	*hub.Hub
	t   *testing.T
	now time.Time
	c   *pretend.Carrier
	url string
}

func start(t *testing.T) *bench {
	b := &bench{t: t, now: time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return b.now }
	b.c = pretend.NewCarrier(1, clock)
	cs := httptest.NewServer(b.c)
	t.Cleanup(cs.Close)
	acc := func(n, f string) hub.Account {
		return hub.Account{Number: n, Format: f, NotPayers: []string{"card processor"}, Rules: bank.Rules{DateColumn: "Posted", CreditColumn: "Deposit", DebitColumn: "Withdrawal", CheckColumn: "Check No", TextColumn: "Details", DateFormat: "MM/DD/YYYY"}}
	}
	set := &hub.Setup{MadeUp: true, Carrier: cs.URL, Agencies: []hub.Agency{
		{AgencyID: "A", Name: "A EMS", NPI: "1", Payers: []hub.Payer{{OfficeAllyID: "P", Name: "Payer", Reach: hub.Reach{Fax: "555-1", Mail: []string{"Box 1"}}}, {OfficeAllyID: "F", Name: "Fax only", Reach: hub.Reach{Fax: "555-2"}}}, Accounts: []hub.Account{acc("111", "bai2"), acc("222", "ofx"), acc("333", "csv")}},
		{AgencyID: "B", Name: "B EMS", NPI: "2", Accounts: []hub.Account{acc("999", "bai2")}},
	}}
	b.Hub = &hub.Hub{DB: scratch(t), Set: set, Now: clock}
	s := httptest.NewServer(b.Handler())
	t.Cleanup(s.Close)
	b.url = s.URL
	return b
}

func (b *bench) load(raw []byte, account, want string) *hub.Import {
	b.t.Helper()
	r, err := b.LoadBank(context.Background(), "f", raw, account)
	if err != nil {
		b.t.Fatal(err)
	}
	if r.Status != want {
		b.t.Fatalf("%+v, want %s", r, want)
	}
	return r
}

// money is what the billing side believes: the last word on each deposit.
func (b *bench) money(agency string) map[string]int64 {
	b.t.Helper()
	list, err := b.Deposits(context.Background(), agency, 0)
	if err != nil {
		b.t.Fatal(err)
	}
	last, out := map[string]hub.Deposit{}, map[string]int64{}
	for _, d := range list {
		last[d.DepositID] = d
	}
	for _, d := range last {
		out[d.Trace] += d.AmountCents
	}
	return out
}

func (b *bench) open(agency string) []hub.Question {
	b.t.Helper()
	q, err := b.Questions(context.Background(), agency)
	if err != nil {
		b.t.Fatal(err)
	}
	return q
}

func (b *bench) pass(d time.Duration) {
	b.t.Helper()
	for end := b.now.Add(d); b.now.Before(end); b.now = b.now.Add(time.Hour) {
		if _, err := b.Work(context.Background()); err != nil {
			b.t.Fatal(err)
		}
	}
}

func same(t *testing.T, got, want map[string]int64) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBankFilesCountOnce(t *testing.T) {
	b := start(t)
	one := []pretend.Entry{{Cents: 1000, Type: "142", Trace: "T1"}, {Cents: 500, Type: "301", Check: "0077"}, {Cents: 700, Type: "165", Words: "Card Processor 1"}, {Cents: -300, Type: "455", Words: "PAYROLL"}}
	raw := pretend.BAI2("111", "2026-03-02", one)
	b.load(raw, "", "read")
	b.load(raw, "", "seen_before")
	if r := b.load([]byte(strings.Replace(string(raw), ",0600,", ",0900,", 1)), "", "read"); r.New != 0 {
		t.Fatalf("the same lines counted again: %+v", r)
	}
	same(t, b.money("A"), map[string]int64{"T1": 1000, "77": 500})
	same(t, b.money("B"), map[string]int64{})
	// The same number at another agency is another deposit.
	b.load(pretend.BAI2("999", "2026-03-02", one[:1]), "", "read")
	b.load(pretend.BAI2("111", "2026-03-03", []pretend.Entry{{Cents: -1000, Type: "455", Trace: "T1", Words: "REVERSAL"}}), "", "read")
	same(t, b.money("A"), map[string]int64{"T1": 0, "77": 500})
	same(t, b.money("B"), map[string]int64{"T1": 1000})
}

func TestTakenBackBeforeItCameIn(t *testing.T) {
	b := start(t)
	b.load(pretend.BAI2("111", "2026-03-03", []pretend.Entry{{Cents: -400, Type: "455", Trace: "T1", Words: "REVERSAL"}}), "", "read")
	if len(b.open("A")) != 1 {
		t.Fatal("nobody was asked")
	}
	b.load(pretend.BAI2("111", "2026-03-02", []pretend.Entry{{Cents: 1000, Type: "142", Trace: "T1"}}), "", "read")
	same(t, b.money("A"), map[string]int64{"T1": 600})
	if len(b.open("A")) != 0 {
		t.Fatal("the question is still open")
	}
}

func TestDamagedFilesAreRefused(t *testing.T) {
	b := start(t)
	list := []pretend.Entry{{Day: "2026-03-02", Cents: 123456, Type: "142", Trace: "T1", ID: "1"}, {Day: "2026-03-02", Cents: 500, Type: "142", Trace: "T2", ID: "2"}}
	bai := string(pretend.BAI2("111", "2026-03-02", list))
	for name, raw := range map[string]string{
		"cut off":       bai[:len(bai)-30],
		"a digit":       strings.Replace(bai, "123456", "123457", 1),
		"a line gone":   strings.Replace(bai, "\r\n16,142,500", "\r\n88,142,500", 1),
		"a test":        strings.Replace(bai, "02,LOADEDMILE,PRETENDBK,1", "02,LOADEDMILE,PRETENDBK,4", 1),
		"same day":      strings.Replace(bai, "USD,2/", "USD,3/", 1),
		"no such bank":  strings.Replace(bai, "03,111", "03,112", 1),
		"another money": strings.Replace(bai, "111,USD", "111,CAD", 1),
	} {
		if raw == bai {
			t.Fatalf("%s changed nothing", name)
		}
		if r := b.load([]byte(raw), "", "refused"); r.Why == "" {
			t.Fatal("no reason")
		}
	}
	ofx := pretend.OFX("222", list)
	b.load(ofx[:len(ofx)-20], "", "refused")
	csv := pretend.CSV(list)
	b.load(csv[:len(csv)-3], "333", "refused")
	b.load(csv, "", "refused")                      // it does not say whose it is
	b.load(pretend.OFX("111", list), "", "refused") // an account that sends BAI2 files
	same(t, b.money("A"), map[string]int64{})       // nothing of them was posted
	b.load([]byte(bai), "", "read")                 // the good one still works
	same(t, b.money("A"), map[string]int64{"T1": 123456, "T2": 500})
}

func TestDownloadsThatOverlap(t *testing.T) {
	b := start(t)
	day := func(n int) string { return fmt.Sprintf("2026-03-%02d", n) }
	twin := pretend.Entry{Day: day(2), Cents: 5000, Words: "COUNTY"}
	csv := []pretend.Entry{{Day: day(1), Cents: 123456, Trace: "T1"}, twin, twin, {Day: day(2), Cents: -100, Words: "FEE"}}
	b.load(pretend.CSV(csv[:3]), "333", "read")
	if r := b.load(pretend.CSV(csv[1:]), "333", "read"); r.New != 1 {
		t.Fatalf("%+v", r)
	}
	var sum int64
	for tr, c := range b.money("A") {
		if sum += c; tr == "" {
			t.Fatal("a deposit without a name")
		}
	}
	if sum != 123456+10000 {
		t.Fatal(sum)
	}
	ofx := []pretend.Entry{{Day: day(3), ID: "1", Cents: 900, Trace: "O1"}, {Day: day(3), ID: "2", Cents: 800, Trace: "O2"}, {Day: day(4), ID: "3", Cents: 950, Fixes: "1", Words: "CORRECTED"}, {Day: day(4), ID: "4", Cents: 800, Fixes: "2", Drop: true}}
	b.load(pretend.OFX("222", ofx[:2]), "", "read")
	b.load(pretend.OFX("222", ofx), "", "read")
	if m := b.money("A"); m["O1"] != 950 || m["O2"] != 0 {
		t.Fatal(m)
	}
}

// Some banks leave the control sums at zero. Then the record counts still show that a line is missing.
func TestABankWithoutSums(t *testing.T) {
	b := start(t)
	b.Set.Agencies[0].Accounts[0].Rules.SkipSums = true
	raw := string(pretend.BAI2("111", "2026-03-02", []pretend.Entry{{Cents: 1000, Type: "142", Trace: "T1"}, {Cents: 2000, Type: "142", Trace: "T2"}}))
	i := strings.Index(raw, "16,142,2000")
	b.load([]byte(raw[:i]+raw[i+strings.Index(raw[i:], "\n")+1:]), "", "refused")
	b.load([]byte(raw), "", "read")
	same(t, b.money("A"), map[string]int64{"T1": 1000, "T2": 2000})
}

// Banks write names in old alphabets, and a damaged file can hold a zero byte.
func TestStrangeLettersInABankFile(t *testing.T) {
	b := start(t)
	raw := pretend.BAI2("111", "2026-03-02", []pretend.Entry{{Cents: 1000, Type: "142", Trace: "T1", Words: "NU\xd1EZ"}})
	b.load(raw, "", "read")
	same(t, b.money("A"), map[string]int64{"T1": 1000})
	b.load([]byte(strings.Replace(string(raw), "EZ", "E\x00", 1)), "", "refused")
}

// Half a last row looks whole when the bank uses no quotes. Tomorrow's file would bring it again as another deposit.
func TestASpreadsheetCutInItsLastRow(t *testing.T) {
	b := start(t)
	raw := "Check No,Withdrawal,Posted,Details,Deposit\n11,,03/02/2026,CHECK,10.00\n12,,03/02/2026,CHECK,4215.75\n"
	b.load([]byte(raw[:len(raw)-4]), "333", "refused")
	b.load([]byte(raw), "333", "read")
	same(t, b.money("A"), map[string]int64{"11": 1000, "12": 421575})
}

// "Return" is a word for a check that bounced, for a tax return and for a fee. Only the first is money of a payer.
func TestWhatReturnMeans(t *testing.T) {
	b := start(t)
	b.load([]byte("Check No,Withdrawal,Posted,Details,Deposit\n11,,03/02/2026,CHECK,10.00\n12,,03/02/2026,CHECK,75.00\n13,,03/02/2026,CHECK,12.00\n14,,03/02/2026,CHECK,99.00\n"), "333", "read")
	b.load([]byte("Check No,Withdrawal,Posted,Details,Deposit\n"+
		",941.00,03/09/2026,941 TAX RETURN PAYMENT,\n"+
		"11,10.00,03/09/2026,RETURNED DEPOSITED ITEM,\n"+ // the check, with its number
		"11,12.00,03/09/2026,RETURNED ITEM FEE,\n"+
		"14,40.00,03/09/2026,RETURNED DEPOSITED ITEM,\n"+ // the right number and another amount
		",5.00,03/09/2026,MERCHANDISE RETURN LABELS,\n"), "333", "read")
	want := map[string]int64{"11": 0, "12": 7500, "13": 1200, "14": 9900}
	same(t, b.money("A"), want)
	if q := b.open("A"); len(q) != 1 || !strings.Contains(q[0].Text, "$40.00") {
		t.Fatalf("%+v", q)
	}
	b.load([]byte("Check No,Withdrawal,Posted,Details,Deposit\n,75.00,03/10/2026,RETURNED ITEM,\n"), "333", "read") // no number, but the amount of a deposit
	same(t, b.money("A"), want)
	if q := b.open("A"); len(q) != 2 || !strings.Contains(q[1].Text, "came in on 2026-03-02") {
		t.Fatalf("%+v", q)
	}
}

// Many files at once, and a reader who only ever asks for what is new. It must not miss one deposit.
func TestTheReaderMissesNothing(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	const files, lines = 60, 40
	var wg sync.WaitGroup
	for f := range files {
		wg.Go(func() {
			var list []pretend.Entry
			for n := range lines {
				list = append(list, pretend.Entry{Cents: 100, Type: "142", Trace: fmt.Sprintf("T%d-%d", f, n)})
			}
			if _, err := b.LoadBank(ctx, "f", pretend.BAI2("111", "2026-03-02", list), ""); err != nil {
				t.Error(err)
			}
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	seen, at := map[string]bool{}, int64(0)
	read := func() {
		list, err := b.Deposits(ctx, "A", at)
		if err != nil {
			t.Error(err)
		}
		for _, d := range list {
			seen[d.DepositID], at = true, d.Seq
		}
	}
	for busy := true; busy; {
		select {
		case <-done:
			busy = false
		default:
		}
		read()
	}
	for range 5 {
		read()
	}
	if len(seen) != files*lines {
		t.Fatalf("the reader saw %d of %d deposits", len(seen), files*lines)
	}
}

func (b *bench) write(id, payer string) hub.Letter {
	b.t.Helper()
	l := hub.Letter{LetterID: id, Kind: "appeal", AgencyID: "A", ClaimNumber: "C1", PayerID: payer, Text: "Please look again."}
	if err := b.TakeLetter(context.Background(), l); err != nil {
		b.t.Fatal(err)
	}
	return l
}

func (b *bench) state(id string) *hub.LetterView {
	b.t.Helper()
	v, _, err := b.OneLetter(context.Background(), "A", id)
	if err != nil {
		b.t.Fatal(err)
	}
	return v
}

func TestLetters(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	l := b.write("L1", "P")
	if err := b.TakeLetter(ctx, l); err != nil { // handed over again
		t.Fatal(err)
	}
	l.Text = "Something else"
	if err := b.TakeLetter(ctx, l); err == nil {
		t.Fatal("another letter took the same number")
	}
	b.c.Plan("L2|555-1", "partial", "delivered")
	b.write("L2", "P")
	b.c.Plan("L3|555-1", "wrong_number")
	b.write("L3", "P")
	b.c.Plan("L4|555-2", "busy")
	b.write("L4", "F")
	b.write("L5", "WHO")
	b.pass(72 * time.Hour)
	for id, want := range map[string]string{"L1": "delivered fax 1", "L2": "delivered fax 2", "L3": "delivered mail 1", "L4": "needs_person fax 4", "L5": "needs_person  0"} {
		v := b.state(id)
		n := 0
		for key := range b.c.Jobs {
			if strings.HasPrefix(key, id+"/"+"1/"+v.Channel) {
				n++
			}
		}
		if got := fmt.Sprintf("%s %s %d", v.Status, v.Channel, n); got != want {
			t.Errorf("%s: %s, want %s (%+v)", id, got, want, v.History)
		}
	}
	if err := b.Resolve(ctx, "B", "L4", "Pat", "send", "x", "555-9", nil); err == nil {
		t.Fatal("another agency moved a letter")
	}
	if err := b.Resolve(ctx, "A", "L1", "Pat", "send", "x", "555-9", nil); err == nil {
		t.Fatal("a delivered letter was sent again")
	}
	if err := b.Resolve(ctx, "A", "L4", "Pat", "send", "called them", "555-9", nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Resolve(ctx, "A", "L5", "Pat", "close", "written by hand", "", nil); err != nil {
		t.Fatal(err)
	}
	b.pass(24 * time.Hour)
	if v := b.state("L4"); v.Status != "delivered" || v.SentTo != "555-9" {
		t.Fatalf("%+v", v)
	}
	if v := b.state("L5"); v.Status != "closed" || len(b.open("A")) != 0 {
		t.Fatalf("%+v %v", v, b.open("A"))
	}
}

// The app also writes to the bank. The question names a payment, so the bank has to be clear.
func TestAQuestionForTheBank(t *testing.T) {
	b := start(t)
	ask := func(id string) *hub.LetterView {
		if err := b.TakeLetter(context.Background(), hub.Letter{LetterID: id, Kind: "bank_question", AgencyID: "A", ClaimNumber: "82601", AmountCents: 100, Text: "Where is this payment?"}); err != nil {
			t.Fatal(err)
		}
		b.pass(2 * time.Hour)
		return b.state(id)
	}
	if v := ask("Q1"); v.Status != "needs_person" {
		t.Fatalf("%+v", v)
	}
	acc := b.Set.Agencies[0].Accounts
	acc[0].Bank = hub.BankDesk{Name: "Sample Bank", Reach: hub.Reach{Fax: "555-7"}}
	acc[1].Bank = acc[0].Bank
	if v := ask("Q2"); v.Status != "delivered" || v.SentTo != "555-7" {
		t.Fatalf("%+v", v)
	}
	acc[1].Bank.Fax = "555-8"
	if v := ask("Q3"); v.Status != "needs_person" {
		t.Fatalf("%+v", v)
	}
}

// A letter that says papers are enclosed never leaves without them, and leaves by itself when they are there.
func TestALetterWaitsForItsPapers(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	say := func(id string) {
		if err := b.TakeLetter(ctx, hub.Letter{LetterID: id, Kind: "appeal", AgencyID: "A", ClaimNumber: "C1", PayerID: "P", Text: "From the records enclosed: ..."}); err != nil {
			t.Fatal(err)
		}
	}
	say("L0") // the packets part is not connected: it goes out as before, and says so
	b.pass(2 * time.Hour)
	if v := b.state("L0"); v.Status != "delivered" || !strings.Contains(fmt.Sprint(v.History), "goes without them") {
		t.Fatalf("%+v", v)
	}
	b.c.Jobs = map[string]*pretend.Job{}
	doc, n := letter.Sheet{Date: "2026-03-02", Subject: "LETTER AND RUN REPORT", Text: strings.Repeat("x\n", 100)}.PDF()
	state := "missing"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch sum := sha256.Sum256(doc); state {
		case "missing":
			w.WriteHeader(422)
			fmt.Fprint(w, `{"code":"papers_missing","message":"The letter promises the run report."}`)
		case "down":
			w.WriteHeader(503)
		case "damaged":
			json.NewEncoder(w).Encode(map[string]any{"pages": n, "sha256": hex.EncodeToString(sum[:]), "pdf": doc[:100]})
		case "none":
			json.NewEncoder(w).Encode(map[string]any{"papers": 0, "pages": n, "sha256": hex.EncodeToString(sum[:]), "pdf": doc})
		default:
			json.NewEncoder(w).Encode(map[string]any{"pages": n, "sha256": hex.EncodeToString(sum[:]), "pdf": doc, "papers": 1})
		}
	}))
	defer s.Close()
	b.Set.Packets = s.URL
	say("L1")
	for _, x := range []string{"missing", "down", "damaged"} {
		state = x
		b.pass(30 * time.Hour)
		if v := b.state("L1"); v.Status != "waiting" || len(b.c.Jobs) != 0 {
			t.Fatalf("%s: %+v", x, v)
		}
	}
	if q := b.open("A"); len(q) != 1 || !strings.Contains(q[0].Text, "waits for its papers") {
		t.Fatalf("%+v", q)
	}
	// A person who gives another fax number does not get around the papers.
	if err := b.Resolve(ctx, "A", "L1", "Pat", "send", "they moved", "555-9", nil); err != nil {
		t.Fatal(err)
	}
	b.pass(2 * time.Hour)
	if v := b.state("L1"); v.Status != "waiting" || len(b.c.Jobs) != 0 {
		t.Fatalf("%+v", v)
	}
	state = "ready"
	b.pass(2 * time.Hour)
	v := b.state("L1")
	if v.Status != "delivered" || v.SentTo != "555-9" || v.Pages != n || len(b.open("A")) != 0 {
		t.Fatalf("%+v %+v", v, b.open("A"))
	}
	// When the fax fails, the letter goes by mail, printed again without a cover page.
	b.c.Plan("L2|555-1", "wrong_number")
	say("L2")
	b.pass(96 * time.Hour)
	if v := b.state("L2"); v.Status != "delivered" || v.Channel != "mail" || v.Pages != n {
		t.Fatalf("%+v", v)
	}
	state = "none"
	say("L3")
	b.pass(2 * time.Hour)
	if v := b.state("L3"); v.Status != "needs_person" {
		t.Fatalf("%+v", v)
	}
}

func TestALetterThatHangsIsShown(t *testing.T) {
	b := start(t)
	b.c.Plan("L1|555-1", "queued")
	b.write("L1", "P")
	b.pass(20 * time.Hour)
	if len(b.open("A")) != 0 {
		t.Fatal("asked too early")
	}
	b.pass(10 * time.Hour)
	if q := b.open("A"); len(q) != 1 || !strings.Contains(q[0].Text, "under way") {
		t.Fatal(q)
	}
	b.c.Finish("L1/1/fax/1") // it arrives after all
	b.pass(3 * time.Hour)
	if v := b.state("L1"); v.Status != "delivered" || len(b.open("A")) != 0 {
		t.Fatalf("%+v", v)
	}
	// A service that has died is also shown, and a person can send the letter another way.
	b.Set.Carrier = "http://127.0.0.1:1"
	b.write("L2", "P")
	b.pass(30 * time.Hour)
	if len(b.open("A")) != 1 {
		t.Fatal("nobody was told")
	}
}

func TestATrialSendsNothing(t *testing.T) {
	b := start(t)
	b.Quiet = true
	b.write("L1", "P")
	b.pass(48 * time.Hour)
	if len(b.c.Jobs) != 0 {
		t.Fatal("a trial sent a letter")
	}
}

func TestTheWeb(t *testing.T) {
	b := start(t)
	b.write("L1", "P")
	b.pass(2 * time.Hour)
	call := func(method, path, host, kind, body string) (int, string) {
		req, _ := http.NewRequest(method, b.url+path, strings.NewReader(body))
		if host != "" {
			req.Host = host
		}
		req.Header.Set("Content-Type", kind)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	j := "application/json"
	for _, c := range []struct {
		method, path, host, kind, body string
		want                           int
	}{
		{"GET", "/healthz", "", "", "", 200},
		{"GET", "/healthz", "evil.example", "", "", 403},
		{"GET", "/", "", "", "", 200},
		{"POST", "/letters", "", "text/plain", `{}`, 415},
		{"POST", "/letters", "", j, `{"letter_id":"X","surprise":1}`, 400},
		{"POST", "/letters", "", j, `{"letter_id":"X","agency_id":"NOBODY","kind":"appeal","text":"x"}`, 400},
		{"POST", "/bank/files", "", "", "x", 400},
		{"GET", "/bank/deposits?agency_id=A&after=x", "", "", "", 400},
		{"GET", "/letters/L1?agency_id=A", "", "", "", 200},
		{"GET", "/letters/L1?agency_id=B", "", "", "", 404},
		{"GET", "/letters/L1/document?agency_id=B", "", "", "", 404},
		{"POST", "/eligibility", "", j, `{}`, 503},
		// Found by the stress part: text the database cannot keep.
		{"GET", "/letters/a%00b?agency_id=A", "", "", "", 400},
		{"GET", "/letters?agency_id=%ff", "", "", "", 400},
		{"POST", "/letters", "", j, `{"letter_id":"Z","agency_id":"A","kind":"appeal","text":"a\u0000b"}`, 400},
		{"POST", "/letters", "", j, "{\"letter_id\":\"Z\",\"text\":\"\xff\"}", 400},
	} {
		if got, body := call(c.method, c.path, c.host, c.kind, c.body); got != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, got, body, c.want)
		}
	}
	if _, doc := call("GET", "/letters/L1/document?agency_id=A", "", "", ""); !strings.HasPrefix(doc, "%PDF-") {
		t.Error("no document")
	}
}

// Whatever the coverage part says goes through unchanged, and trouble never looks like an answer.
func TestCoverageIsPassedOn(t *testing.T) {
	b := start(t)
	answer := func(w http.ResponseWriter, r *http.Request) {
		in, _ := io.ReadAll(r.Body)
		w.WriteHeader(422)
		fmt.Fprintf(w, `{"code":"x","message":%q}`, r.URL.Path+string(in))
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) }))
	defer s.Close()
	b.Set.Coverage = s.URL
	ask := func() (int, map[string]string) {
		resp, err := http.Post(b.url+"/eligibility", "application/json", strings.NewReader(`{"q":1}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]string
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, out := ask(); code != 422 || out["message"] != `/eligibility{"q":1}` {
		t.Fatal(code, out)
	}
	answer = func(w http.ResponseWriter, r *http.Request) { // hangs up in the middle
		w.Header().Set("Content-Length", "1000")
		fmt.Fprint(w, `{"covers":[`)
	}
	if code, out := ask(); code != 503 {
		t.Fatal(code, out)
	}
}

func TestSetupRefusesTheOutside(t *testing.T) {
	for _, s := range []string{
		`{"made_up_data":false}`,
		`{"made_up_data":true,"carrier_url":"https://fax.example.com"}`,
		`{"made_up_data":true,"coverage_url":"http://127.0.0.1.example.com"}`,
		`{"made_up_data":true,"password":"x"}`,
		`{"made_up_data":true,"agencies":[{"agency_id":"A","accounts":[{"number":"1","format":"bai2"}]},{"agency_id":"B","accounts":[{"number":"1","format":"bai2"}]}]}`,
	} {
		if _, err := hub.Parse([]byte(s)); err == nil {
			t.Errorf("accepted: %s", s)
		}
	}
}

func TestProof(t *testing.T) {
	db := scratch(t)
	r, err := prove.Run(context.Background(), db, prove.Plan{Seed: 7, Days: 25, Letters: 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Wrong) > 0 || r.Crashes == 0 || r.FilesDamaged == 0 || r.TakenBack == 0 {
		raw, _ := json.MarshalIndent(r, "", " ")
		t.Fatal(string(raw))
	}
}

// Behind the sign-in, a person sees one agency, a program does only what programs do, and a typed name is worth nothing.
func TestBehindTheSignIn(t *testing.T) {
	b := start(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600)
	const program = "a-long-enough-key-for-programs"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_GATEWAY_KEY", program)
	b.Door = door.FromEnv("gateway", "LM_GATEWAY_KEY")
	s := httptest.NewServer(b.Handler())
	defer s.Close()
	b.write("L1", "WHO") // it needs a person
	b.pass(2 * time.Hour)
	call := func(may map[string][]string, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		if may == nil {
			req.SetBasicAuth("app", program)
		} else if len(may) > 0 {
			req.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "gateway", UserID: "ms", Name: "Maya Salinas", May: may, Method: method, Path: req.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-File-Name", "f")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	mailA := map[string][]string{"A": {"mail.look", "mail.work"}}
	billsA := map[string][]string{"A": {"bills.look", "bills.work"}}
	reads := map[string][]string{"*": {"mail.look", "bills.look"}}
	none := map[string][]string{}
	resolve := `{"agency_id":"A","by":"Somebody Else","action":"close","note":"x","fax":"","mail":[]}`
	for _, c := range []struct {
		who                map[string][]string
		method, path, body string
		want               int
		has                string
	}{
		{none, "GET", "/letters?agency_id=A", "", 401, ""},
		{none, "GET", "/healthz", "", 200, ""},
		{mailA, "GET", "/letters?agency_id=A", "", 200, "L1"},
		{mailA, "GET", "/letters?agency_id=B", "", 403, ""},
		{mailA, "GET", "/letters/L1?agency_id=B", "", 403, ""},
		{billsA, "GET", "/letters/L1/document?agency_id=A", "", 403, ""},
		{mailA, "GET", "/questions?agency_id=A", "", 200, "WHO"},
		{billsA, "GET", "/questions?agency_id=A", "", 200, `"questions":[]`},
		{mailA, "GET", "/questions?agency_id=", "", 200, `"questions":[]`},
		{mailA, "GET", "/agencies", "", 200, `"you":"Maya Salinas"`},
		{billsA, "GET", "/bank/files", "", 200, `"files":[]`},
		{billsA, "POST", "/bank/files", "x", 403, ""},
		{reads, "POST", "/bank/files", "x", 403, ""},
		{mailA, "POST", "/letters", "{}", 403, ""},
		{mailA, "GET", "/bank/deposits?agency_id=A", "", 403, ""},
		{mailA, "POST", "/eligibility", "{}", 403, ""},
		{nil, "GET", "/bank/deposits?agency_id=A", "", 200, "deposits"},
		{nil, "GET", "/letters?agency_id=A", "", 403, ""},
		{nil, "POST", "/letters/L1/resolve", resolve, 403, ""},
		{reads, "POST", "/letters/L1/resolve", resolve, 403, ""},
		{mailA, "POST", "/letters/L1/resolve", strings.Replace(resolve, `"A"`, `"B"`, 1), 403, ""},
		{mailA, "POST", "/letters/L1/resolve", resolve, 200, ""},
		{mailA, "GET", "/letters/L1?agency_id=A", "", 200, "Maya Salinas"},
	} {
		if got, body := call(c.who, c.method, c.path, c.body); got != c.want || !strings.Contains(body, c.has) || strings.Contains(body, "Somebody Else") {
			t.Errorf("%v %s %s: %d %.200s, want %d with %q", c.who, c.method, c.path, got, body, c.want, c.has)
		}
	}
}
