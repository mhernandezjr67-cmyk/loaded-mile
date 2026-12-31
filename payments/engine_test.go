package payments_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

// scene loads the sample data with only the first file of each named scenario.
func scene(t testing.TB, names ...string) (*payments.Input, []string) {
	in, want := load(t)
	all := in.PaymentFiles
	in.PaymentFiles = nil
	var claims []string
	for _, n := range names {
		for i, w := range want {
			if w.Scenario == n {
				in.PaymentFiles = append(in.PaymentFiles, all[i])
				for _, c := range w.Claims {
					claims = append(claims, c.ClaimID)
				}
				break
			}
		}
	}
	if len(in.PaymentFiles) != len(names) {
		t.Fatalf("no such scenario in %v", names)
	}
	return in, claims
}

func claimOf(in *payments.Input, id string) *payments.Claim {
	for i := range in.Claims {
		if in.Claims[i].ClaimID == id {
			return &in.Claims[i]
		}
	}
	return nil
}

func patientOf(in *payments.Input, claim string) *payments.Patient {
	for i := range in.Patients {
		if in.Patients[i].PatientID == claimOf(in, claim).PatientID {
			return &in.Patients[i]
		}
	}
	return nil
}

func billed(o *payments.Output, claim string) (n int64) {
	for _, s := range o.Statements {
		if s.ClaimID == claim {
			n += s.AmountCents
		}
	}
	return
}

func account(o *payments.Output, claim string) payments.ClaimAccount {
	for _, c := range o.Claims {
		if c.ClaimID == claim {
			return c
		}
	}
	return payments.ClaimAccount{}
}

func approval(o *payments.Output, claim, kind string) *payments.Proposal {
	for i := range o.Approvals {
		if o.Approvals[i].ClaimID == claim && o.Approvals[i].Type == kind {
			return &o.Approvals[i]
		}
	}
	return nil
}

func TestPatientProtections(t *testing.T) {
	in, c := scene(t, "patient-share")
	if billed(run(t, in), c[0]) == 0 {
		t.Fatal("the plain case should bill the patient")
	}
	cases := map[string]func(*payments.Input, *payments.Patient){
		"medicaid": func(_ *payments.Input, p *payments.Patient) {
			p.Protections = []payments.Protection{{Kind: "medicaid", From: "2026-01-01"}}
		},
		"workers comp": func(_ *payments.Input, p *payments.Patient) {
			p.Protections = []payments.Protection{{Kind: "workers_comp", From: "2026-01-01"}}
		},
		"bankruptcy": func(_ *payments.Input, p *payments.Patient) {
			p.Protections = []payments.Protection{{Kind: "bankruptcy", From: "2026-12-01"}}
		},
		"hardship": func(_ *payments.Input, p *payments.Patient) {
			p.Protections = []payments.Protection{{Kind: "hardship", From: "2026-12-01"}}
		},
		"died":         func(_ *payments.Input, p *payments.Patient) { p.Deceased = true },
		"never looked": func(_ *payments.Input, p *payments.Patient) { p.CoverageCheckedOn = "" },
		"looked early": func(_ *payments.Input, p *payments.Patient) { p.CoverageCheckedOn = "2026-01-02" },
		"minor":        func(_ *payments.Input, p *payments.Patient) { p.BirthDate = "2015-05-05" },
		"no deposit":   func(in *payments.Input, _ *payments.Patient) { in.Deposits = nil },
	}
	for name, change := range cases {
		in, c := scene(t, "patient-share")
		change(in, patientOf(in, c[0]))
		o := run(t, in)
		if n := billed(o, c[0]); n != 0 {
			t.Errorf("%s: billed the patient %d", name, n)
		}
		found := false
		for _, x := range o.NotBilled {
			found = found || x.ClaimID == c[0] && x.Why != ""
		}
		if !found {
			t.Errorf("%s: no reason given", name)
		}
	}
	in, c = scene(t, "patient-share")
	p := patientOf(in, c[0])
	p.BirthDate, p.GuarantorName = "2015-05-05", "Pat Sample"
	if o := run(t, in); billed(o, c[0]) == 0 || o.Statements[0].BillTo != "Pat Sample" {
		t.Error("a minor's bill should go to the responsible adult")
	}
	in, c = scene(t, "patient-share")
	patientOf(in, c[0]).Protections = []payments.Protection{{Kind: "medicaid", From: "2025-01-01", To: "2025-12-31"}}
	if billed(run(t, in), c[0]) == 0 {
		t.Error("Medicaid that ended before the trip should not stop the bill")
	}
}

// Every way a payer can name the patient for something that is not the
// patient's debt.
func TestPayerNamingThePatientIsNotEnough(t *testing.T) {
	for _, code := range []string{"4", "15", "16", "18", "22", "26", "27", "29", "31", "45", "50", "96", "97", "109", "119", "197", "204", "226", "252", "253", "A1", "999"} {
		in, c := scene(t, "necessity-patient-named")
		in.PaymentFiles[0].Content = strings.ReplaceAll(in.PaymentFiles[0].Content, "CAS*PR*50*", "CAS*PR*"+code+"*")
		o := run(t, in)
		if n := billed(o, c[0]); n != 0 {
			t.Errorf("PR-%s billed the patient %d", code, n)
		}
		if len(o.Denials) != 1 || o.Denials[0].Action == "" {
			t.Errorf("PR-%s was not worked: %+v", code, o.Denials)
		}
	}
	// With a signed notice, or a service Medicare never covers, the patient does owe.
	in, c := scene(t, "necessity-patient-named")
	for i := range in.Trips {
		if in.Trips[i].TripID == claimOf(in, c[0]).Lines[0].TripID {
			in.Trips[i].Documents = append(in.Trips[i].Documents, payments.Document{DocumentID: "ABN1", Kind: "abn", Date: in.Trips[i].ServiceDate, Signed: true})
		}
	}
	if billed(run(t, in), c[0]) != claimOf(in, c[0]).Lines[0].ChargeCents+claimOf(in, c[0]).Lines[1].ChargeCents {
		t.Error("a signed notice should let the bill go")
	}
}

func TestSelfPay(t *testing.T) {
	in, c := scene(t, "patient-share")
	in.PaymentFiles = nil
	x := claimOf(in, c[0])
	x.Coverages = nil
	if o := run(t, in); billed(o, c[0]) != 0 {
		t.Error("billed a self-pay patient with no coverage search")
	}
	for i := range in.Trips {
		if in.Trips[i].TripID == x.Lines[0].TripID {
			in.Trips[i].Documents = append(in.Trips[i].Documents, payments.Document{DocumentID: "E1", Kind: "eligibility", Date: "2026-12-01", NoCoverageFound: true})
		}
	}
	if o := run(t, in); billed(o, c[0]) != x.Lines[0].ChargeCents+x.Lines[1].ChargeCents {
		t.Error("a self-pay patient with no coverage owes the charge")
	}
}

func next(t testing.TB, in *payments.Input, o *payments.Output, d ...payments.Decision) *payments.Output {
	in.State, in.PaymentFiles, in.Decisions = o.State, nil, d
	return run(t, in)
}

func TestOnlyAPersonApproves(t *testing.T) {
	in, c := scene(t, "paid-once", "paid-twice", "necessity-appeal", "late-no-proof")
	twice, appeal, late := c[0], c[1], c[2]
	o := run(t, in)
	refund, letter, off := approval(o, twice, "refund"), approval(o, appeal, "appeal"), approval(o, late, "write_off")
	if refund == nil || letter == nil || off == nil {
		t.Fatal("missing proposals")
	}
	good := func(p *payments.Proposal) payments.Decision {
		return payments.Decision{ApprovalID: p.ApprovalID, Decision: "approve", Person: "D. Biller", Date: in.AsOf, AmountCents: p.AmountCents}
	}
	bad := []func(*payments.Decision){
		func(d *payments.Decision) { d.Person = "  " }, func(d *payments.Decision) { d.AmountCents++ }, func(d *payments.Decision) { d.Decision = "yes" },
		func(d *payments.Decision) { d.Date = "2027-01-01" }, func(d *payments.Decision) { d.ApprovalID = "apr-made-up" },
	}
	for i, f := range bad {
		d := good(refund)
		f(&d)
		x := next(t, in, o, d)
		if len(x.State.Actions) != 0 || account(x, twice).PayerCreditCents == 0 {
			t.Errorf("bad decision %d went through", i)
		}
	}
	// Approving something no run has shown yet is refused.
	fresh, _ := scene(t, "paid-once", "paid-twice")
	fresh.Decisions = []payments.Decision{good(refund)}
	if x := run(t, fresh); len(x.State.Actions) != 0 {
		t.Error("approved a refund nobody had been shown")
	}

	x := next(t, in, o, good(refund), good(letter), good(off))
	if len(x.State.Actions) != 3 {
		t.Fatalf("%d actions: %+v", len(x.State.Actions), x.Exceptions)
	}
	if a := account(x, twice); a.PayerCreditCents != 0 || approval(x, twice, "refund") != nil {
		t.Errorf("the refund did not settle the credit: %+v", a)
	}
	if a := account(x, late); a.WrittenOffCents != off.AmountCents || a.OpenDeniedCents != 0 {
		t.Errorf("the write-off did not post: %+v", a)
	}
	sent := false
	for _, a := range x.Appeals {
		sent = sent || a.ClaimID == appeal && a.Status == "approved_to_send"
	}
	if !sent {
		t.Error("the appeal is not approved")
	}
	// Sending the same decisions again changes nothing.
	y := next(t, in, x, good(refund), good(letter), good(off))
	if !reflect.DeepEqual(x.State.Actions, y.State.Actions) || len(y.Claims) != len(x.Claims) || !reflect.DeepEqual(x.Claims, y.Claims) {
		t.Error("a repeated decision changed something")
	}
	// Saying no to the appeal moves the denial to a write-off, which needs its own approval.
	no := good(letter)
	no.Decision = "reject"
	z := next(t, in, o, no)
	if approval(z, appeal, "write_off") == nil || account(z, appeal).WrittenOffCents != 0 {
		t.Error("a rejected appeal should propose, and not post, a write-off")
	}
}

func TestPatientRefundAfterSecondPayer(t *testing.T) {
	in, c := scene(t, "first-of-two", "second-of-two")
	in.PatientPayments = []payments.PatientPayment{{PatientPaymentID: "PP1", ClaimID: c[0], Date: "2026-12-01", AmountCents: 4000}}
	o := run(t, in)
	p := approval(o, c[0], "refund")
	if p == nil || p.Party != "patient" || p.AmountCents != 4000 {
		t.Fatalf("want a 4000 refund to the patient, got %+v", p)
	}
	x := next(t, in, o, payments.Decision{ApprovalID: p.ApprovalID, Decision: "approve", Person: "D. Biller", Date: in.AsOf, AmountCents: 4000})
	if a := account(x, c[0]); a.PatientCreditCents != 0 || a.PatientPaidCents != 0 {
		t.Errorf("%+v", a)
	}
}

func TestSmallPatientPaymentLowersTheBill(t *testing.T) {
	in, c := scene(t, "patient-share")
	full := billed(run(t, in), c[0])
	in.PatientPayments = []payments.PatientPayment{{PatientPaymentID: "PP1", ClaimID: c[0], Date: "2026-12-01", AmountCents: 1}}
	if n := billed(run(t, in), c[0]); n != full-1 {
		t.Errorf("billed %d, want %d", n, full-1)
	}
}

// The end state must not depend on whether files arrive together or one a day.
func TestOneAtATimeEqualsAllAtOnce(t *testing.T) {
	in, _ := load(t)
	all := run(t, in)
	files := in.PaymentFiles
	var o *payments.Output
	for _, f := range files {
		in.PaymentFiles = []payments.PaymentFile{f}
		if o != nil {
			in.State = o.State
		}
		o = run(t, in)
	}
	if !reflect.DeepEqual(all.Claims, o.Claims) {
		for i := range all.Claims {
			if all.Claims[i] != o.Claims[i] {
				t.Fatalf("\nonce  %+v\ndaily %+v", all.Claims[i], o.Claims[i])
			}
		}
	}
	if all.Totals != o.Totals || len(all.State.Postings) != len(o.State.Postings) {
		t.Errorf("totals %+v and %+v", all.Totals, o.Totals)
	}
	// Then every file again: nothing may post twice.
	in.State, in.PaymentFiles = o.State, files
	if again := run(t, in); len(again.State.Postings) != len(o.State.Postings) || again.Totals != o.Totals {
		t.Errorf("sending everything again added %d postings", len(again.State.Postings)-len(o.State.Postings))
	}
}

func TestRunIsRepeatableAndLeavesItsInputAlone(t *testing.T) {
	in, _ := load(t)
	before, _ := json.Marshal(in)
	a, _ := json.Marshal(run(t, in))
	b, _ := json.Marshal(run(t, in))
	after, _ := json.Marshal(in)
	if string(a) != string(b) {
		t.Error("two runs of the same input differ")
	}
	if string(before) != string(after) {
		t.Error("the run changed its input")
	}
}

func TestReversalBeforeItsPayment(t *testing.T) {
	in, c := scene(t, "takeback")
	o := run(t, in)
	held := false
	for _, x := range o.Exceptions {
		held = held || x.Code == "reversal_without_match" && x.ClaimID == c[0]
	}
	if !held {
		t.Error("a reversal of nothing should be held")
	}
}

func TestReversalOfADuplicateSettlesTheCredit(t *testing.T) {
	in, c := scene(t, "paid-once", "paid-twice")
	o := run(t, in)
	f := in.PaymentFiles[1].Content
	paid := account(o, c[0]).PayerPaidCents / 2
	// Turn the second payment into its own reversal, funded by a forwarding balance.
	r := strings.NewReplacer("CLP*"+c[0]+"*1*", "CLP*"+c[0]+"*22*-", "TRN*1*TR", "TRN*1*RV").Replace(f)
	var out []string
	for _, s := range strings.Split(strings.ReplaceAll(r, "\n", ""), "~") {
		e := strings.Split(s, "*")
		switch e[0] {
		case "BPR":
			e[2] = "0"
		case "CLP":
			e[4] = "-" + e[4]
		case "SVC":
			e[2], e[3] = "-"+e[2], "-"+e[3]
		case "CAS":
			for i := 3; i < len(e); i += 3 {
				e[i] = "-" + e[i]
			}
		case "SE":
			out = append(out, fmt.Sprintf("PLB*1999999901*20261231*FB:X*-%d.%02d", paid/100, paid%100))
			e[1] = fmt.Sprint(len(out) + 1 - 2) // ISA and GS sit outside the count
		}
		out = append(out, strings.Join(e, "*"))
	}
	in.State, in.PaymentFiles = o.State, []payments.PaymentFile{{FileName: "back.835", Content: strings.Join(out, "~")}}
	x := run(t, in)
	if a := account(x, c[0]); a.PayerCreditCents != 0 || a.PayerPaidCents != paid {
		t.Errorf("%+v; files %+v; held %+v", a, x.Files, x.Payments[len(x.Payments)-1].Held)
	}
	if len(x.Takebacks) != 1 || x.Takebacks[0].Kind != "duplicate_recovered" {
		t.Errorf("%+v", x.Takebacks)
	}
}

// A copy with a damaged trace looks like a second payment. No refund may go out
// for money the bank never saw.
func TestNoRefundWithoutCash(t *testing.T) {
	in, c := scene(t, "patient-share")
	bad := in.PaymentFiles[0]
	bad.FileName, bad.Content = "bad.835", strings.Replace(bad.Content, "TRN*1*TR", "TRN*1*TX", 1)
	in.PaymentFiles = append(in.PaymentFiles, bad)
	o := run(t, in)
	if approval(o, c[0], "refund") != nil || len(o.Credits) != 1 || o.Credits[0].Status != "waiting_for_deposit" {
		t.Errorf("%+v %+v", o.Credits, o.Approvals)
	}
}

// A copy with a damaged payer claim number, then a clean copy, must post once.
func TestTwoCopiesPostOnce(t *testing.T) {
	in, c := scene(t, "patient-share")
	good := in.PaymentFiles[0]
	bad := good
	bad.FileName, bad.Content = "bad.835", strings.Replace(good.Content, "*ICN", "*IC", 1)
	in.PaymentFiles = []payments.PaymentFile{bad, good}
	o := run(t, in)
	in.PaymentFiles = []payments.PaymentFile{good}
	if a, b := account(o, c[0]), account(run(t, in), c[0]); a != b {
		t.Errorf("\ntwo copies %+v\none copy   %+v", a, b)
	}
}

func TestDepositWithoutTrace(t *testing.T) {
	in, _ := scene(t, "patient-share")
	in.Deposits = in.Deposits[:1]
	in.Deposits[0].Trace = ""
	if o := run(t, in); o.Payments[0].MatchedBy != "amount_and_date" || o.Payments[0].Status != "balanced" {
		t.Errorf("%+v", o.Payments[0])
	}
	twin := in.Deposits[0]
	twin.DepositID = "TWIN"
	in.Deposits = append(in.Deposits, twin)
	if o := run(t, in); o.Payments[0].Status != "waiting_for_deposit" {
		t.Error("two deposits fit, so neither may be picked")
	}
	in.Deposits = append(in.Deposits, payments.Deposit{DepositID: "LONELY", AgencyID: "BAY", Date: "2026-12-01", AmountCents: 777, Trace: "NOFILE"})
	found := false
	for _, m := range run(t, in).Missing {
		found = found || m.Kind == "deposit_without_file" && m.Reference == "NOFILE" && m.AmountCents == 777
	}
	if !found {
		t.Error("money with no file was not reported")
	}
}

func TestInputIsStrict(t *testing.T) {
	for _, s := range []string{
		`{"as_of":"2026-12-30","claims":[{"claim_id":123}]}`, `{"as_of":"2026-12-30","deposits":[{"amount_cents":10.5}]}`,
		`{"as_of":"2026-12-30","patients":[{"patient_id":"P","qmbb":true}]}`, `{"as_of":"2026-12-30"} {}`,
	} {
		if _, err := payments.Decode(strings.NewReader(s)); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	for name, f := range map[string]func(*payments.Input){
		"date": func(in *payments.Input) { in.AsOf = "12/30/2026" }, "claim twice": func(in *payments.Input) { in.Claims = append(in.Claims, in.Claims[0]) },
		"agency": func(in *payments.Input) { in.Trips[0].AgencyID = "X" }, "negative charge": func(in *payments.Input) { in.Claims[0].Lines[0].ChargeCents = -1 },
		"money taken back from nowhere": func(in *payments.Input) { in.Deposits[0].AmountCents, in.Deposits[0].Trace = -1, "" },
		"protection": func(in *payments.Input) {
			in.Patients[0].Protections = []payments.Protection{{Kind: "QMB", From: "2026-01-01"}}
		},
	} {
		in, _ := load(t)
		f(in)
		if _, err := payments.Run(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Random damage: whatever happens to a file, the books must balance, nothing
// may post more than the payer sent for a line, and protected patients stay unbilled.
func TestRandomDamage(t *testing.T) {
	in, want := load(t)
	files := in.PaymentFiles
	clean := run(t, in)
	r := rand.New(rand.NewSource(835))
	safe := map[string]bool{}
	for _, w := range want {
		if w.Scenario == "qmb" || w.Scenario == "medicaid-copay" {
			safe[w.Claims[0].ClaimID] = true
		}
	}
	rounds := 60
	if testing.Short() {
		rounds = 5
	}
	n := 0
	for k := 0; k < rounds; k++ {
		in.PaymentFiles = nil
		for i, f := range files {
			if (i+k)%4 != 0 || f.Content == "" {
				continue
			}
			b := []byte(f.Content)
			for d := 0; d <= r.Intn(3); d++ {
				at := r.Intn(len(b))
				switch r.Intn(6) {
				case 0:
					b[at] = "0123456789*~:-.AZ"[r.Intn(17)]
				case 1:
					b = append(b[:at:at], b[min(len(b), at+1+r.Intn(40)):]...)
				case 2:
					b = b[:at+1]
				case 3: // repeat a stretch
					end := min(len(b), at+r.Intn(200))
					b = append(b[:end:end], b[at:]...)
				case 4: // swap two segments
					s := strings.Split(string(b), "~")
					x, y := r.Intn(len(s)), r.Intn(len(s))
					s[x], s[y] = s[y], s[x]
					b = []byte(strings.Join(s, "~"))
				case 5: // drop a segment
					s := strings.Split(string(b), "~")
					x := r.Intn(len(s))
					b = []byte(strings.Join(append(s[:x:x], s[x+1:]...), "~"))
				}
				if len(b) == 0 {
					break
				}
			}
			in.PaymentFiles = append(in.PaymentFiles, payments.PaymentFile{FileName: f.FileName, Content: string(b)})
			n++
		}
		o := run(t, in)
		for _, s := range o.Statements {
			if safe[s.ClaimID] {
				t.Errorf("round %d billed a protected patient on %s", k, s.ClaimID)
			}
		}
		// Then the undamaged files arrive. The books must still balance.
		in.State, in.PaymentFiles = o.State, files
		o = run(t, in)
		in.State = nil
		// Any claim that ends with more money than the clean files give must be
		// flagged to a person: as a credit, or by a payment the bank does not confirm.
		loud := map[string]bool{}
		for _, x := range o.Credits {
			loud[x.ClaimID] = true
		}
		for _, x := range o.Exceptions {
			loud[x.ClaimID] = true
		}
		off := map[string]bool{}
		for _, p := range o.Payments {
			if p.Status != "balanced" && p.Status != "no_money_expected" {
				off[p.Trace] = true
			}
		}
		for _, p := range o.State.Postings {
			if off[p.Trace] {
				loud[p.ClaimID] = true
			}
		}
		for i, a := range o.Claims {
			if a.PayerPaidCents > clean.Claims[i].PayerPaidCents && !loud[a.ClaimID] {
				t.Errorf("claim %s quietly holds %d, clean files give %d", a.ClaimID, a.PayerPaidCents, clean.Claims[i].PayerPaidCents)
			}
		}
		if t.Failed() {
			t.Fatalf("round %d", k)
		}
	}
	t.Logf("%d damaged files", n)
}
