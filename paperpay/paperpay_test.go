package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/join"
	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/demo/payments"
	"loadedmile/demo/payments/edi835"
	"loadedmile/ops/pg"
	"loadedmile/paperpay/door"
)

var noon = time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC)

// shelf is a small set of claims in place of app's books.
type shelf struct {
	list []Claim
	err  error
}

func (s *shelf) Claims(_ context.Context, agency, payer string, numbers []string, words string) ([]Claim, error) {
	out := []Claim{}
	for _, c := range s.list {
		fits := numbers == nil
		for _, w := range strings.Fields(strings.ToUpper(words)) {
			fits = fits && strings.Contains(strings.ToUpper(c.ID+c.Patient+c.Day), w)
		}
		if c.AgencyID == agency && c.PayerID == payer && (fits || slices.Contains(numbers, c.ID)) {
			out = append(out, *clone(&c))
		}
	}
	return out, s.err
}

func claim(id string, cents ...int64) Claim {
	c := Claim{ID: id, AgencyID: "BAY", PayerID: "UNI", Trips: []string{"T-" + id}, Patient: "O'Sample-Ruiz, Pat", Member: "M" + id, Day: "2026-05-01", Order: 1, Answered: []string{}}
	for i, x := range cents {
		l := ClaimLine{LineID: fmt.Sprintf("%s-%d", id, i+1), Trip: "T-" + id, Code: []string{"A0429", "A0425"}[i%2], Mods: []string{"RH"}, Tenths: []int64{10, 83}[i%2], Cents: x, Day: "2026-05-01"}
		c.Lines, c.Cents = append(c.Lines, l), c.Cents+x
	}
	return c
}

func setup() *parts.Setup {
	s := &parts.Setup{MadeUp: true}
	for _, a := range []string{"BAY", "CFA"} {
		s.Agencies = append(s.Agencies, parts.Agency{AgencyID: a, Timezone: "America/Chicago", Billing: engine.Agency{Name: a + " EMS (made up)", NPI: "1999999901"},
			Payers: []parts.Payer{{PayerID: "UNI", Name: "Harbor Union Plan", RemitIDs: []string{"R0005"}}, {PayerID: "AUTO", Name: "Sample Auto"}}})
	}
	return s
}

func open(t *testing.T, dir string, claims ...Claim) *Desk {
	t.Helper()
	d, err := openDesk(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.now, d.books = func() time.Time { return noon }, &shelf{list: claims}
	d.set = func() (*parts.Setup, error) { return setup(), nil }
	return d
}

func check(number string, total int64) Notice {
	return Notice{AgencyID: "BAY", PayerID: "UNI", Kind: "check", Number: number, Date: "2026-06-10", Total: total}
}

func entry(c Claim, paid int64, why ...Why) Entry {
	return Entry{ClaimID: c.ID, PayerClaim: "ICN" + c.ID, Lines: spread(&c, paid, why)}
}

// full starts, fills and finishes a notice.
func full(t *testing.T, d *Desk, n Notice, others []Other, entries ...Entry) *Notice {
	t.Helper()
	x, err := d.Start(n, "Dana")
	if err != nil {
		t.Fatal(err)
	}
	x.Entries, x.Others = entries, others
	if x, err = d.Save(*x); err != nil {
		t.Fatal(err)
	}
	if x, err = d.Finish(t.Context(), x.ID, x.Version, "Dana"); err != nil {
		t.Fatal(err)
	}
	return x
}

func (d *Desk) text(t *testing.T, n *Notice) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(d.dir, "files", n.File))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// books gives the files to the real payments part, with the bank's list.
func book(t *testing.T, claims []Claim, deposits []payments.Deposit, files ...string) *payments.Output {
	t.Helper()
	in := &payments.Input{AsOf: "2026-06-30", Agencies: []payments.Agency{{AgencyID: "BAY", Name: "BAY EMS", PayeeIDs: []string{"1999999901"}}},
		Payers:   []payments.Payer{{PayerID: "UNI", Name: "Harbor Union Plan", Kind: "commercial", RemitIDs: []string{"R0005"}, PayDays: 45, AppealDays: 180, FilingDays: 180, CorrectionDays: 180, TakebackDisputeDays: 30}},
		Deposits: deposits}
	for _, c := range claims {
		last, first, _ := strings.Cut(c.Patient, ", ")
		in.Patients = append(in.Patients, payments.Patient{PatientID: "P" + c.ID, LastName: last, FirstName: first, BirthDate: "1970-01-01", CoverageCheckedOn: "2026-06-01"})
		in.Trips = append(in.Trips, payments.Trip{TripID: "T-" + c.ID, AgencyID: "BAY", PatientID: "P" + c.ID, ServiceDate: c.Day, OriginType: "R", DestinationType: "H", PickupZip: "77034", LoadedMilesTenth: 83, Emergency: true})
		x := payments.Claim{ClaimID: c.ID, AgencyID: "BAY", PatientID: "P" + c.ID, PickupZip: "77034", Coverages: []payments.Coverage{{PayerID: "UNI", MemberID: c.Member, SubmittedOn: "2026-05-03"}}}
		for i, l := range c.Lines {
			x.Lines = append(x.Lines, payments.ClaimLine{LineID: fmt.Sprint(i + 1), TripID: "T-" + c.ID, Code: l.Code, Modifiers: l.Mods, UnitsTenths: l.Tenths, UnitChargeCents: l.Cents, ChargeCents: l.Cents})
		}
		in.Claims = append(in.Claims, x)
	}
	for i, f := range files {
		in.PaymentFiles = append(in.PaymentFiles, payments.PaymentFile{FileName: fmt.Sprintf("%d.835", i), Content: f})
	}
	out, err := payments.Run(in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Two checks go to the bank in one deposit. The payments part, which has never heard
// of paper, posts every line and balances both to the cent.
func TestRealPayments(t *testing.T) {
	a, b, c := claim("LMA", 115000, 35640), claim("LMB", 115000, 17600), claim("LMC", 90000)
	d := open(t, t.TempDir(), a, b, c)
	one := full(t, d, check("5501", 84358+2000+125), []Other{{Kind: "interest", Cents: 125}},
		entry(a, 84358, Why{"contract", "", 45192}, Why{"coinsurance", "", 21090}), entry(b, 2000, Why{"contract", "", 30600}, Why{"deductible", "", 100000}))
	two := full(t, d, check("5502", 100), nil, entry(c, 100, Why{"code", "OA-23", 89900}))
	s, err := d.Bank("BAY", "2026-06-12", []string{one.ID, two.ID}, "Dana")
	if err != nil || s.Cents != 86583 {
		t.Fatal(s, err)
	}
	out := book(t, []Claim{a, b, c}, []payments.Deposit{{DepositID: s.ID, AgencyID: "BAY", Date: s.Date, AmountCents: s.Cents, Traces: s.Checks}}, d.text(t, one), d.text(t, two))
	for _, f := range out.Files {
		if f.Status != "posted" || len(f.Problems) > 0 || f.HeldLines > 0 {
			t.Errorf("%+v", f)
		}
	}
	for _, p := range out.Payments {
		if p.Status != "balanced" || p.PayerID != "UNI" || p.FileOffByCents != 0 || p.BankOffByCents != 0 {
			t.Errorf("%+v", p)
		}
	}
	paid := map[string]int64{}
	for _, p := range out.State.Postings {
		paid[p.ClaimID] += p.PaidCents
	}
	if len(out.Payments) != 2 || paid["LMA"] != 84358 || paid["LMB"] != 2000 || paid["LMC"] != 100 {
		t.Errorf("%d payments, %v", len(out.Payments), paid)
	}
}

// A payer kept money back for an older claim, and later gives it back.
func TestKeptAndGivenBack(t *testing.T) {
	a, b := claim("LMA", 100000), claim("LMB", 100000)
	d := open(t, t.TempDir(), a, b)
	old := full(t, d, check("1", 60000), nil, entry(a, 60000, Why{"contract", "", 40000}))
	kept := full(t, d, check("2", 20000), []Other{{"kept_back", "LMA", 30000}}, entry(b, 50000, Why{"contract", "", 50000}))
	gave := full(t, d, check("3", 30000), []Other{{"given_back", "LMA", 30000}})
	deposits := []payments.Deposit{{DepositID: "D1", AgencyID: "BAY", Date: "2026-06-12", AmountCents: 60000, Trace: "1"}, {DepositID: "D2", AgencyID: "BAY", Date: "2026-06-12", AmountCents: 20000, Trace: "2"}, {DepositID: "D3", AgencyID: "BAY", Date: "2026-06-12", AmountCents: 30000, Trace: "3"}}
	out := book(t, []Claim{a, b}, deposits, d.text(t, old), d.text(t, kept), d.text(t, gave))
	for _, p := range out.Payments {
		if p.Status != "balanced" || p.FileOffByCents != 0 || p.BankOffByCents != 0 || p.HeldCents != 0 {
			t.Errorf("%+v", p)
		}
		for _, x := range p.Provider {
			if x.ClaimID != "LMA" {
				t.Errorf("nobody knows for which claim: %+v", x)
			}
		}
	}
	for _, c := range out.Claims {
		if c.WithheldCents != 0 {
			t.Errorf("%s: %d still count as kept back", c.ClaimID, c.WithheldCents)
		}
	}
}

// Somebody mixed two trips up. Putting it right takes everything back and enters it
// again, and the books end where the paper is.
func TestPutRight(t *testing.T) {
	a, b := claim("LMA", 100000, 20000), claim("LMB", 100000, 20000)
	d := open(t, t.TempDir(), a, b)
	wrong := full(t, d, check("77", 90000), nil, entry(a, 60000, Why{"contract", "", 60000}), entry(b, 30000, Why{"contract", "", 90000}))
	fix, err := d.Fix(wrong.ID, "Eve")
	if err != nil || len(fix.Entries) != 4 || !fix.Entries[0].Back || fix.Entries[3].Back {
		t.Fatal(fix, err)
	}
	if again, err := d.Fix(wrong.ID, "Eve"); err != nil || again.ID != fix.ID {
		t.Error("two people put it right at once:", again, err)
	}
	// Money that does not match the check cannot get in this way.
	bad := *clone(fix)
	bad.Entries = []Entry{entry(a, 30000, Why{"contract", "", 90000}), entry(b, 70000, Why{"contract", "", 50000})}
	x, err := d.Save(bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Finish(t.Context(), x.ID, x.Version, "Eve"); err == nil || !strings.Contains(err.Error(), "$100.00") {
		t.Error("the check is $900.00 and $1,000.00 went in:", err)
	}
	x.Entries = []Entry{entry(a, 30000, Why{"contract", "", 90000}), entry(b, 60000, Why{"contract", "", 60000})}
	if x, err = d.Save(*x); err != nil || len(x.Entries) != 4 {
		t.Fatal(x, err)
	}
	if x, err = d.Finish(t.Context(), x.ID, x.Version, "Eve"); err != nil {
		t.Fatal(err)
	}
	if y := d.Get(wrong.ID); y.FixedBy != x.ID {
		t.Error("the wrong notice does not say so")
	}
	if _, err := d.Fix(wrong.ID, "Eve"); err == nil {
		t.Error("it was put right a second time")
	}
	out := book(t, []Claim{a, b}, []payments.Deposit{{DepositID: "D1", AgencyID: "BAY", Date: "2026-06-12", AmountCents: 90000, Trace: "77"}}, d.text(t, wrong), d.text(t, x))
	paid := map[string]int64{}
	for _, p := range out.State.Postings {
		paid[p.ClaimID] += p.PaidCents
	}
	if paid["LMA"] != 30000 || paid["LMB"] != 60000 {
		t.Error(paid)
	}
	for _, p := range out.Payments {
		if p.HeldCents != 0 || len(p.Held) > 0 || p.FileOffByCents != 0 {
			t.Errorf("%+v", p)
		}
	}
}

func TestTrouble(t *testing.T) {
	a := claim("LMA", 100000, 20000)
	old := claim("LMO", 5000)
	old.Answered = []string{"2026-05-20"}
	claims := map[string]*Claim{"LMA": &a, "LMO": &old}
	good := func() *Notice {
		n := check("88", 60000)
		n.Entries = []Entry{entry(a, 60000, Why{"contract", "", 60000})}
		return &n
	}
	if bad := good().trouble(claims, "2026-06-15"); len(bad) != 0 {
		t.Fatal(bad)
	}
	for want, f := range map[string]func(n *Notice){
		"still to come":           func(n *Notice) { n.Date = "2026-06-16" },
		"number is missing":       func(n *Notice) { n.Number = "" },
		"up to 30":                func(n *Notice) { n.Number = "12*34" },
		"$1.00 is missing":        func(n *Notice) { n.Total += 100 },
		"$0.01 too much":          func(n *Notice) { n.Total-- },
		"no such claim":           func(n *Notice) { n.PayerID = "AUTO" },
		"No trip is entered":      func(n *Notice) { n.Entries = nil },
		"on this notice twice":    func(n *Notice) { n.Entries = append(n.Entries, n.Entries[0]) },
		"$5.00 of it is not":      func(n *Notice) { n.Entries[0].Lines[0].Why[0].Cents -= 500 },
		"explains $5.00 too much": func(n *Notice) { n.Entries[0].Lines[0].Why[0].Cents += 500 },
		"not a reason we know":    func(n *Notice) { n.Entries[0].Lines[0].Why[0] = Why{"code", "XX-1", 50000} },
		"nothing is booked":       func(n *Notice) { n.Entries[0].Back = true },
		"answered it before, on":  func(n *Notice) { n.Entries[0] = entry(old, 5000) },
		"has no claim \"LMZ\"":    func(n *Notice) { n.Others = []Other{{"kept_back", "LMZ", 5}} },
		"the amount is missing":   func(n *Notice) { n.Others = []Other{{"interest", "", 0}} },
		"With no money":           func(n *Notice) { n.Kind = "no_money" },
		"lines and 1 are entered": func(n *Notice) { n.Entries[0].Lines = n.Entries[0].Lines[:1] },
		"cannot be right":         func(n *Notice) { n.Entries[0].Lines[0].Why = []Why{{"contract", "", 50001}, {"copay", "", -1}} },
	} {
		n := good()
		f(n)
		if bad := n.trouble(claims, "2026-06-15"); len(bad) == 0 || !strings.Contains(strings.Join(bad, " "), want) {
			t.Errorf("%s: %q", want, bad)
		}
	}
}

// Whatever sums a notice gives for a trip, the lines add up to them to the cent, and
// the file says the same when the payments part reads it.
func TestSpread(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		cents := []int64{}
		for range 1 + r.IntN(6) {
			cents = append(cents, 1+r.Int64N(300000))
		}
		c := claim("LMR", cents...)
		left := c.Cents
		cut := func() int64 { x := r.Int64N(left + 1); left -= x; return x }
		paid, share := cut(), cut()
		n := check("9", max(paid, 1))
		if paid == 0 {
			n.Kind, n.Total, n.Number, n.ID = "no_money", 0, "", "PN1"
		}
		why := []Why{{"contract", "", left}, {"coinsurance", "", share}}
		n.Entries = []Entry{entry(c, paid, why...)}
		if bad := n.trouble(map[string]*Claim{"LMR": &c}, "2026-06-15"); len(bad) > 0 {
			t.Fatal(cents, paid, share, bad)
		}
		f := edi835.Parse(file835(&n, map[string]*Claim{"LMR": &c}, Party{"Härbor*Union~Plan", "R5"}, Party{"Bay", "1999999901"}, 7, noon))
		x := f.Transactions[0]
		if f.Fatal != "" || x.Fatal != "" || len(f.Problems)+len(x.Problems)+len(x.Claims[0].Problems) > 0 || x.Payment != n.Total || x.Claims[0].Paid != paid || x.Claims[0].Charge != c.Cents || x.PayerName != "H RBOR UNION PLAN" {
			t.Fatalf("%+v %+v %+v", f, x, x.Claims[0])
		}
		for i, l := range x.Claims[0].Lines {
			sum := l.Paid
			for _, a := range l.Adjs {
				sum += a.Cents
			}
			if len(l.Problems) > 0 || sum != cents[i] || l.Charge != cents[i] {
				t.Fatalf("%+v", l)
			}
		}
	}
}

func TestAtTheSameTime(t *testing.T) {
	a := claim("LMA", 1000)
	dir := t.TempDir()
	d := open(t, dir, a)
	var all sync.WaitGroup
	good := make(chan string, 20)
	for range 20 {
		all.Go(func() {
			if n, err := d.Start(check(" 12 34", 1000), "Dana"); err == nil {
				good <- n.ID
			}
		})
	}
	all.Wait()
	if len(good) != 1 {
		t.Fatalf("one check was entered %d times", len(good))
	}
	n := d.Get(<-good)
	n.Entries = []Entry{entry(a, 1000)}
	x, err := d.Save(*n)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Save(*n); !errors.Is(err, errOld) {
		t.Error("an old page wrote over a newer one:", err)
	}
	files := make(chan string, 20)
	for i := range 20 {
		all.Go(func() {
			if y, err := d.Finish(context.Background(), x.ID, x.Version, fmt.Sprint("P", i%2)); err == nil {
				files <- y.File
			}
		})
	}
	all.Wait()
	list, _ := os.ReadDir(filepath.Join(dir, "files"))
	if len(files) == 0 || len(list) != 1 {
		t.Errorf("%d said yes, %d files", len(files), len(list))
	}
	// After a crash everything is still there, and a damaged file stops the start.
	if y := open(t, dir, a).Get(x.ID); y == nil || y.Status != "done" {
		t.Error("it is gone")
	}
	if err := os.WriteFile(filepath.Join(dir, "notices.json"), []byte(`{"notices":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openDesk(dir); err == nil {
		t.Error("it started on a damaged file")
	}
}

// When the disk is full nothing is half done.
func TestCannotSave(t *testing.T) {
	a := claim("LMA", 1000)
	dir := t.TempDir()
	d := open(t, dir, a)
	x, err := d.Start(check("1", 1000), "Dana")
	if err != nil {
		t.Fatal(err)
	}
	x.Entries = []Entry{entry(a, 1000)}
	if x, err = d.Save(*x); err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(dir, "files")
	if err := os.Remove(away); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Finish(t.Context(), x.ID, x.Version, "Dana"); err == nil {
		t.Fatal("it says it is done, and there is no file")
	}
	if y := d.Get(x.ID); y.Status != "draft" || y.Version != x.Version {
		t.Errorf("%+v", y)
	}
	if err := os.Mkdir(away, 0o700); err != nil {
		t.Fatal(err)
	}
	if y, err := d.Finish(t.Context(), x.ID, x.Version, "Dana"); err != nil || y.Status != "done" {
		t.Error(y, err)
	}
}

func site(t *testing.T, d *Desk, mail *Mailroom) string {
	s := httptest.NewServer(d.site(door.FromEnv("paperpay", "LM_PAPERPAY_KEY"), mail, ""))
	t.Cleanup(s.Close)
	return s.URL
}

func read(t *testing.T, resp *http.Response, err error) (int, string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

var aVersion = regexp.MustCompile(`name="version" value="(\d+)"`)

// A person at the page: a scan from the mailroom, a trip found by name, the sums of a
// trip laid over its lines, and the file.
func TestPages(t *testing.T) {
	a, b := claim("LMA", 100000, 20000), claim("LMB", 100000)
	b.Patient = "<b>Mallory</b>, Eve"
	mail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"documents":[{"doc_id":"d-1","status":"clear","kind":"payment_statement","source":{"received_on":"2026-06-11"},"match":{"status":"lines"},
			"facts":[{"name":"payer_name","type":"text","value":"HARBOR UNION PLAN"},{"name":"payment_number","type":"id","value":"44 55"},{"name":"payment_date","type":"date","value":"2026-06-09"},{"name":"total_paid_cents","type":"money","value":70000}],
			"payment_lines":[{"agency_id":"BAY","claim_id":"LMA","patient_name":"O'Sample-Ruiz, Pat","service_date":"2026-05-01","billed_cents":120000,"allowed_cents":80000,"paid_cents":70000,"patient_owes_cents":10000}]},
			{"doc_id":"d-2","status":"review","kind":"payment_statement"},{"doc_id":"d-3","status":"clear","kind":"pcs"}]}`) //nolint:errcheck // a test
	}))
	defer mail.Close()
	d := open(t, t.TempDir(), a, b)
	at := site(t, d, newMailroom(mail.URL))
	get := func(path string) (int, string) { r, err := http.Get(at + path); return read(t, r, err) }
	post := func(path string, kv ...string) (int, string) {
		f := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			f.Add(kv[i], kv[i+1])
		}
		r, err := http.PostForm(at+path, f)
		return read(t, r, err)
	}
	if code, p := get("/"); code != 200 || !strings.Contains(p, `value="4455"`) || !strings.Contains(p, `value="700.00"`) || !strings.Contains(p, `value="BAY UNI" selected`) || strings.Contains(p, "d-2") {
		t.Fatal(code, p)
	}
	code, p := post("/start", "doc", "d-1", "payer", "BAY UNI", "kind", "check", "number", "4455", "date", "2026-06-09", "total", "$700.00", "by", "Dana")
	if code != 200 || !strings.Contains(p, "What the mailroom read") || !strings.Contains(p, "$700.00 is missing") {
		t.Fatal(code, p)
	}
	id := regexp.MustCompile(`PN\d+`).FindString(p)
	v := func() string { return aVersion.FindStringSubmatch(p)[1] }
	if _, p = get("/notices/" + id + "?q=mallory"); !strings.Contains(p, "&lt;b&gt;Mallory") || strings.Contains(p, "<b>Mallory</b>") {
		t.Error("a name became code, or was not found")
	}
	if _, p = post("/notices/"+id, "version", v(), "do", "add", "claim", "LMA"); !strings.Contains(p, "Ride, basic care, emergency") {
		t.Fatal(p)
	}
	if code, p = post("/notices/"+id, "version", v(), "do", "save", "claim", "LMA", "l0_paid", "12.3.4"); code != 422 || !strings.Contains(p, "is no amount") {
		t.Error(code)
	}
	if code, p = post("/notices/"+id, "version", v(), "do", "split", "claim", "LMA", "payer_claim", "X1", "all_paid", "700", "all_contract", "400", "all_coinsurance", "100"); code != 200 || !strings.Contains(p, "Everything adds up") {
		t.Fatal(code, p)
	}
	old := v()
	if _, p = post("/notices/"+id, "version", v(), "do", "save", "claim", "LMA", "l0_paid", "600", "l0_other", "5", "l0_other_why", "", "l1_paid", "100"); !strings.Contains(p, "say why $5.00") {
		t.Error("an amount without a reason went in")
	}
	if _, p = post("/notices/"+id, "version", v(), "do", "rest", "claim", "LMA", "l0_paid", "600.00", "l0_other", "5", "l0_other_code", "co-253", "l1_paid", "100"); !strings.Contains(p, "Everything adds up") {
		t.Fatal(p)
	}
	if n := d.Get(id); n.Entries[0].Lines[0].Why[0] != (Why{"contract", "", 39500}) || n.Entries[0].Lines[0].Why[1] != (Why{"code", "CO-253", 500}) || n.Entries[0].Lines[1].Why[0].Cents != 10000 {
		t.Errorf("%+v", n.Entries)
	}
	if code, _ = post("/notices/"+id, "version", old, "do", "remove", "claim", "LMA"); code != 409 {
		t.Error("an old page could change it:", code)
	}
	if code, p = post("/notices/"+id, "version", v(), "do", "finish", "by", "Dana"); code != 200 || !strings.Contains(p, "Finished") {
		t.Fatal(code, p)
	}
	file := regexp.MustCompile(`835_PAPER_BAY_PN\d+\.835`).FindString(p)
	if code, p = get("/v1/files/" + file); code != 200 || !strings.Contains(p, "TRN*1*4455*R0005~") || !strings.Contains(p, "CAS*CO*253*5~") {
		t.Error(code, p)
	}
	if _, p = get("/"); strings.Contains(p, "Start with this scan") {
		t.Error("the scan is still waiting")
	}
	if code, p = post("/bank", "agency", "BAY", "check", id, "date", "2026-06-12", "by", "Dana"); code != 200 || !strings.Contains(p, "DS00000") {
		t.Error(code, p)
	}
	if code, p = post("/bank", "agency", "BAY", "check", id, "date", "2026-06-12", "by", "Dana"); code != 422 || !strings.Contains(p, "went to the bank already") {
		t.Error("a check went to the bank twice:", code)
	}
	var out struct {
		Deposits []Deposit `json:"deposits"`
	}
	_, p = get("/v1/deposits?agency_id=BAY")
	if json.Unmarshal([]byte(p), &out) != nil || len(out.Deposits) != 1 || out.Deposits[0].Cents != 70000 || out.Deposits[0].Traces[0] != "4455" {
		t.Error(p)
	}
	for _, x := range []string{"/v1/files/..%2fnotices.json", "/v1/files/notices.json", "/notices/PN999999"} {
		if code, _ := get(x); code != 404 {
			t.Error(x, code)
		}
	}
	req, _ := http.NewRequest("POST", at+"/notices/"+id, strings.NewReader("do=fix&by=Mallory"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://elsewhere.example")
	resp, err := http.DefaultClient.Do(req)
	if code, _ := read(t, resp, err); code != 403 {
		t.Error("another website could post:", code)
	}
	req, _ = http.NewRequest("GET", at+"/v1/notices", nil)
	req.Host = "elsewhere.example"
	resp, err = http.DefaultClient.Do(req)
	if code, _ := read(t, resp, err); code != 403 {
		t.Error("another name could read:", code)
	}
}

func TestCents(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "5": 500, "$1,234.50": 123450, ".07": 7, "12.": 1200, " 3.10 ": 310, "999999999.99": 99999999999} {
		if got, ok := cents(in); !ok || got != want {
			t.Errorf("%q: %d %v", in, got, ok)
		}
	}
	for _, in := range []string{"1.2", "1.234", "-5", "abc", "1e3", "1.2.3", "+4", ".", "1234567890", "0x10", "5-"} {
		if got, ok := cents(in); ok {
			t.Errorf("%q was read as %d", in, got)
		}
	}
}

// The question to app's books, against app's own tables: one claim alone, one that
// carried two rides of a day, and one of another agency with the same patient.
func TestAppBooks(t *testing.T) {
	bin, err := pg.FindBin()
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip("no PostgreSQL here:", err)
	}
	ctx, dir := t.Context(), t.TempDir()
	os.Chmod(filepath.Dir(dir), 0o755) //nolint:errcheck // when root runs this, the database runs as somebody else
	os.Chmod(dir, 0o755)               //nolint:errcheck // the same
	port, err := pg.FreePort(0)
	if err != nil {
		t.Fatal(err)
	}
	s, err := pg.Local(bin, filepath.Join(dir, "postgres"), port)
	if err == nil {
		err = s.Start(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop() //nolint:errcheck // the test is over
	secret, err := pg.Secret(filepath.Join(dir, "secret"))
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := s.Ensure(ctx, "paperpay_app", secret)
	if err == nil {
		err = join.Migrate(ctx, dsn)
	}
	if err != nil {
		t.Fatal(err)
	}
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx) //nolint:errcheck // the test is over
	do := func(agency, sql string, args ...any) {
		t.Helper()
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck // after a commit it does nothing
		if _, err = tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err == nil {
			if _, err = tx.Exec(ctx, sql, args...); err == nil {
				err = tx.Commit(ctx)
			}
		}
		if err != nil {
			t.Fatal(sql, err)
		}
	}
	add := func(agency, filing, trip, joined, status string, sent *engine.Claim) {
		t.Helper()
		do(agency, "INSERT INTO app.trips (agency_id, trip_id, claim_id, stage, service_date, record, created_at) VALUES ($1,$2,$3,'settling','2026-05-01','{}',now())", agency, trip, "C-"+trip)
		var flow any
		if sent != nil {
			flow = map[string]any{"attempts": []any{map[string]any{"claim": nil}, map[string]any{"claim": sent}}}
		}
		raw, _ := json.Marshal(flow)
		do(agency, `INSERT INTO app.filings (agency_id, filing_id, trip_id, core_claim, payer_id, cover, attempt, frequency, status, engine_id, charge_cents, flow, queued_at, sent_on, joined)
			VALUES ($1,$2,$3,$2,'UNI',0,1,'1',$4,$2,100,$5,now(),'2026-05-02',$6)`, agency, filing, trip, status, raw, joined)
	}
	sent := func(id, last string, lines ...engine.ClaimLine) *engine.Claim {
		c := &engine.Claim{ClaimID: id, DateOfService: "2026-05-01", Patient: engine.ClaimPerson{LastName: last, FirstName: "Pat"}, Payer: engine.ClaimPayer{MemberID: "M_1%"}, Lines: lines}
		for _, l := range lines {
			c.TotalCents += l.ChargeCents
		}
		return c
	}
	line := func(trip, code string, units engine.Quantity, cents int64) engine.ClaimLine {
		return engine.ClaimLine{TripID: trip, HCPCS: code, Modifiers: []string{"RJ"}, Units: units, ChargeCents: cents}
	}
	add("BAY", "LM1", "T1", "", "accepted", sent("LM1", "Sample", line("", "A0428", 1000, 90000), line("", "A0425", 8300, 9130)))
	add("BAY", "LMD", "T2", "", "answered", sent("LMD", "Mockery", line("T2", "A0428", 1000, 90000), line("T3", "A0428", 1000, 90000)))
	add("BAY", "LMJ", "T3", "LMD", "answered", nil)
	add("BAY", "LMQ", "T4", "", "queued", sent("LMQ", "Sample", line("", "A0428", 1000, 1)))
	do("BAY", `INSERT INTO app.postings (agency_id, posting_id, trip_id, claim_id, payer_id, trace, paid_cents, body) VALUES ('BAY','P2','T1','C-T1','UNI','8',7,'{"date":"2026-05-21","paid_cents":7,"payer_claim_number":"ICN7"}')`)
	add("CFA", "LMX", "T9", "", "accepted", sent("LMX", "Sample", line("", "A0428", 1000, 1)))
	do("BAY", `INSERT INTO app.postings (agency_id, posting_id, trip_id, claim_id, payer_id, trace, paid_cents, body) VALUES ('BAY','P1','T3','C-T3','UNI','9',500,'{"date":"2026-05-20","paid_cents":500,"payer_claim_number":"ICN9"}')`)
	b := &appBooks{dsn}
	find := func(numbers []string, words string) string {
		t.Helper()
		list, err := b.Claims(ctx, "BAY", "UNI", numbers, words)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, c := range list {
			ids = append(ids, c.ID)
		}
		return strings.Join(ids, " ")
	}
	for words, want := range map[string]string{"": "LM1 LMD", "sample": "LM1", "pat, mockery": "LMD", "05/01/2026": "LM1 LMD", "T1": "LM1", "_1%": "LM1 LMD", "icn7": "LM1", "%x": "", "'; DROP": ""} {
		if got := find(nil, words); got != want {
			t.Errorf("%q: %q, want %q", words, got, want)
		}
	}
	if got := find([]string{"LMX", "LM1", "LMQ", "LMJ"}, ""); got != "LM1" {
		t.Error("by number:", got)
	}
	list, _ := b.Claims(ctx, "BAY", "UNI", []string{"LMD", "LM1"}, "")
	one, day := list[0], list[1]
	if one.Cents != 99130 || one.Lines[1].Tenths != 83 || one.Lines[1].LineID != "LM1-2" || one.Order != 1 || one.Patient != "Sample, Pat" || len(one.Theirs) != 1 || one.Theirs[0] != "ICN7" {
		t.Errorf("%+v", one)
	}
	if len(day.Trips) != 2 || day.Lines[1].Trip != "T3" || len(day.Answered) != 1 || day.Paid != 500 {
		t.Errorf("%+v", day)
	}
}
