package month

import (
	"bytes"
	"encoding/csv"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func accrual() *Map {
	m := &Map{Basis: "accrual", Accounts: map[string]Account{}}
	for _, a := range Accounts {
		m.Accounts[a.Key] = Account{Name: "Their " + a.Key}
	}
	m.Accounts["owed"] = Account{"Receivables", "Ambulance billing"}
	m.Accounts["written_off/write_off_patient"] = Account{Name: "Charity Care"}
	return m
}

func pair(day, kind, debit, credit string, cents int64) []Sum {
	return []Sum{{day, kind, debit, cents, 1}, {day, kind, credit, -cents, 1}}
}

func join(l ...[]Sum) (out []Sum) {
	for _, x := range l {
		out = append(out, x...)
	}
	return
}

func build(t *testing.T, month string, m *Map, s []Sum, before *Close, daily bool) *Close {
	t.Helper()
	c, err := Build("BAY", month, m, s, before, daily)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func closing(c *Close, name string) int64 {
	for _, b := range c.Balances {
		if b.Account == name {
			return b.Closing
		}
	}
	return 0
}

var march = join(pair("2026-03-02", "charge", "owed", "charges", 100000), pair("2026-03-20", "payer_payment", "payer_cash_due", "owed", 40000), pair("2026-03-25", "deposit", "bank", "payer_cash_due", 40000),
	pair("2026-03-26", "terms", "contractual", "owed", 45000), pair("2026-03-28", "write_off_patient", "written_off", "owed", 5000), pair("2026-03-28", "patient_payment", "card_payments", "owed", 3000))

func TestAMonthByHand(t *testing.T) {
	c := build(t, "2026-03", accrual(), march, nil, false)
	for name, want := range map[string]int64{"Receivables": 7000, "Their bank": 40000, "Their payer_cash_due": 0, "Their charges": -100000, "Their contractual": 45000, "Charity Care": 5000, "Their written_off": 0, "Their card_payments": 3000} {
		if got := closing(c, name); got != want {
			t.Errorf("%s closes at %d, by hand %d", name, got, want)
		}
	}
	if len(c.Lines) != 12 || c.Deposits != 40000 || c.LateCount != 0 {
		t.Errorf("%d lines, deposits %d, late %d", len(c.Lines), c.Deposits, c.LateCount)
	}
}

func TestCashBasisCountsOnlyMoneyThatMoved(t *testing.T) {
	m := &Map{Basis: "cash", Accounts: map[string]Account{"bank": {Name: "Bank"}, "card_payments": {Name: "Cards"}, CashRevenue: {Name: "Revenue"}}}
	s := join(march, pair("2026-03-30", "refund_to_payer", "owed", "bank", 1500))
	c := build(t, "2026-03", m, s, nil, false)
	if closing(c, "Bank") != 38500 || closing(c, "Cards") != 3000 || closing(c, "Revenue") != -41500 {
		t.Errorf("%+v", c.Balances)
	}
}

func TestLateEventsGoToTheNextMonth(t *testing.T) {
	a := build(t, "2026-03", accrual(), march, nil, false)
	a.SHA256 = a.sum()
	b := build(t, "2026-04", accrual(), join(pair("2026-03-30", "charge", "owed", "charges", 20000), pair("2026-04-02", "charge", "owed", "charges", 30000)), a, true)
	if b.LateCount != 2 || b.LateCents != 20000 || closing(b, "Receivables") != 57000 {
		t.Errorf("late %d for %d, receivables %d", b.LateCount, b.LateCents, closing(b, "Receivables"))
	}
	late := 0
	for _, l := range b.Lines {
		if strings.HasSuffix(l.Journal, "-LATE") {
			late++
			if l.Date != "2026-04-30" || !strings.Contains(l.Words, "already closed") {
				t.Errorf("a late line looks like any other: %+v", l)
			}
		} else if l.Journal != "BAY-2026-04-02" {
			t.Errorf("daily journal number %s", l.Journal)
		}
	}
	if late != 2 {
		t.Errorf("%d late lines", late)
	}
	if _, err := Build("BAY", "2026-05", accrual(), nil, a, false); err == nil {
		t.Error("a month was skipped")
	}
	cash := &Map{Basis: "cash", Accounts: map[string]Account{"bank": {Name: "Bank"}, "card_payments": {Name: "Cards"}, CashRevenue: {Name: "Revenue"}}}
	if _, err := Build("BAY", "2026-04", cash, nil, a, false); err == nil {
		t.Error("the basis changed between months")
	}
}

func TestWhatDoesNotBalanceIsRefused(t *testing.T) {
	if _, err := Build("BAY", "2026-03", accrual(), []Sum{{"2026-03-01", "charge", "owed", 100, 1}, {"2026-03-01", "charge", "charges", -99, 1}}, nil, false); err == nil || !strings.Contains(err.Error(), "do not balance") {
		t.Errorf("got %v", err)
	}
	if _, err := Build("BAY", "2026-03", accrual(), pair("2026-04-01", "charge", "owed", "charges", 1), nil, false); err == nil {
		t.Error("an event of the next month was taken")
	}
	if _, err := Build("BAY", "2026-03", accrual(), pair("2026-03-01", "charge", "owed", "new_account", 1), nil, false); err == nil {
		t.Error("an account nobody mapped was taken")
	}
	c := build(t, "2026-03", accrual(), pair("2026-03-01", "brand_new", "owed", "charges", 1), nil, false)
	if c.Lines[0].Words != "brand new" {
		t.Errorf("a new kind of event is hidden: %+v", c.Lines[0])
	}
}

func TestMapsAreChecked(t *testing.T) {
	for name, change := range map[string]func(*Map){
		"missing account": func(m *Map) { delete(m.Accounts, "contractual") },
		"unknown account": func(m *Map) { m.Accounts["contractural"] = Account{Name: "x"} },
		"unknown basis":   func(m *Map) { m.Basis = "both" },
		"empty name":      func(m *Map) { m.Accounts["bank"] = Account{} },
		"stray space":     func(m *Map) { m.Accounts["bank"] = Account{Name: "Bank "} },
	} {
		m := accrual()
		if change(m); m.Check() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestClosedMonthsCannotChange(t *testing.T) {
	dir := t.TempDir()
	a := build(t, "2026-03", accrual(), march, nil, false)
	if err := Save(dir, a); err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, a); !errors.Is(err, ErrClosed) {
		t.Errorf("a month was closed twice: %v", err)
	}
	b := build(t, "2026-04", accrual(), nil, a, false)
	if err := Save(dir, b); err != nil {
		t.Fatal(err)
	}
	if l, err := Load(dir, "BAY"); err != nil || len(l) != 2 {
		t.Fatalf("%d months, %v", len(l), err)
	}
	if _, err := Load(dir, "NLM"); err == nil {
		t.Error("another agency's months were read")
	}
	name := filepath.Join(dir, "2026-03.json")
	raw, _ := os.ReadFile(name)
	os.WriteFile(name, bytes.Replace(raw, []byte("100000"), []byte("100001"), 1), 0o600)
	if _, err := Load(dir, "BAY"); err == nil {
		t.Error("a changed month went unseen")
	}
	os.Remove(name)
	if _, err := Load(dir, "BAY"); err == nil {
		t.Error("a missing month went unseen")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".new-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestTheFilesAddUp(t *testing.T) {
	m := accrual()
	m.Accounts["bank"] = Account{Name: "=Bank"}
	c := build(t, "2026-03", m, march, nil, true)
	for name, write := range map[string]func(*bytes.Buffer) error{"quickbooks": func(b *bytes.Buffer) error { return c.QuickBooks(b) }, "plain": func(b *bytes.Buffer) error { return c.Plain(b) }} {
		var buf bytes.Buffer
		if err := write(&buf); err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(&buf).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		by := map[string]int64{}
		for _, r := range rows[1:] {
			i := 3
			if name == "plain" {
				i = 4
			}
			d, _ := Cents(r[i])
			k, _ := Cents(r[i+1])
			by[r[0]] += d - k
			if (d == 0) == (k == 0) {
				t.Errorf("%s: a line needs one side: %v", name, r)
			}
			if name == "quickbooks" && !strings.HasPrefix(r[1], "03/") {
				t.Errorf("date %s", r[1])
			}
			if strings.HasPrefix(r[2], "=") {
				t.Errorf("a spreadsheet would run %q", r[2])
			}
		}
		if len(by) < 4 {
			t.Errorf("%s: %d journals for the days", name, len(by))
		}
		for j, v := range by {
			if v != 0 {
				t.Errorf("%s: journal %s is off by %d", name, j, v)
			}
		}
	}
}

func TestTheAccountantsTrialBalance(t *testing.T) {
	a := build(t, "2026-03", accrual(), march, nil, false)
	c := build(t, "2026-04", accrual(), join(pair("2026-04-02", "charge", "owed", "charges", 30000), pair("2026-04-05", "deposit", "bank", "payer_cash_due", 700)), a, false)
	good := "\ufeffPinewater,,\nAccount,Debit,Credit\nReceivables,\"$370.00\",\nTheir bank,407.00,\nTheir payer_cash_due,,7.00\nTheir charges,,\"1,300.00\"\nTheir contractual,450.00,\nCharity Care,50.00,\nTheir card_payments,30.00,\nPayroll,99.00,\nTOTAL,1,1\n"
	if l, err := c.Compare(strings.NewReader(good)); err != nil || len(l) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
	for name, x := range map[string]struct{ from, to, words string }{
		"not posted":   {"\"1,300.00\"", "\"1,000.00\"", "not posted"},
		"posted twice": {"\"1,300.00\"", "\"1,600.00\"", "posted twice"},
		"swapped":      {"Their contractual,450.00,", "Their contractual,,450.00", "swapped"},
		"missing":      {"Charity Care,50.00,\n", "", "does not have"},
		"plain wrong":  {"407.00", "407.50", "Off by $0.50."},
	} {
		l, err := c.Compare(strings.NewReader(strings.Replace(good, x.from, x.to, 1)))
		if err != nil || len(l) != 1 || !strings.Contains(l[0].Words, x.words) {
			t.Errorf("%s: %+v %v", name, l, err)
		}
	}
	for _, bad := range []string{"", "a,b\n1,2\n", "Account,Debit,Credit\nTheir bank,\"25,50\",\n"} {
		if _, err := c.Compare(strings.NewReader(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestAmounts(t *testing.T) {
	for s, want := range map[string]int64{"": 0, "-": 0, "12": 1200, "12.5": 1250, "$1,234.56": 123456, "(5.00)": -500, "-5.00": -500, "0.07": 7} {
		if got, err := Cents(s); err != nil || got != want {
			t.Errorf("%q is %d, %v", s, got, err)
		}
	}
	for _, s := range []string{"1,23", "12,34.00", "1.234", "abc", "1..2", ",123", "1.", "99999999999999999999", "--5"} {
		if v, err := Cents(s); err == nil {
			t.Errorf("%q was read as %d", s, v)
		}
	}
}

// Any split of any events into months ends at the same balances.
func TestMonthsAlwaysEndAtTheSameBalances(t *testing.T) {
	kinds := []struct{ kind, debit, credit string }{{"charge", "owed", "charges"}, {"payer_payment", "payer_cash_due", "owed"}, {"deposit", "bank", "payer_cash_due"}, {"terms", "contractual", "owed"}, {"patient_payment", "card_payments", "owed"}, {"collections", "collections", "owed"}, {"refund_to_payer", "owed", "bank"}, {"write_off_patient", "written_off", "owed"}}
	for seed := uint64(0); seed < 40; seed++ {
		r := rand.New(rand.NewPCG(seed, 9))
		months := []string{"2026-01", "2026-02", "2026-03", "2026-04"}
		total, parts := map[string]int64{}, make([][]Sum, len(months))
		m := accrual()
		for i := 0; i < 200; i++ {
			k, at := kinds[r.IntN(len(kinds))], r.IntN(len(months))
			seen := at + r.IntN(len(months)-at) // some are heard of late
			v := int64(r.IntN(100000) - 20000)
			p := pair(months[at]+"-15", k.kind, k.debit, k.credit, v)
			parts[seen] = append(parts[seen], p...)
			total[m.to(k.debit, k.kind).Name] += v
			total[m.to(k.credit, k.kind).Name] -= v
		}
		var last *Close
		for i, name := range months {
			last = build(t, name, m, parts[i], last, seed%2 == 0)
			last.SHA256 = last.sum()
		}
		for n, v := range total {
			if closing(last, n) != v {
				t.Fatalf("seed %d: %s closes at %d, not %d", seed, n, closing(last, n), v)
			}
		}
	}
}
