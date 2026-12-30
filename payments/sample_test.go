package payments_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/demo/payments"
	"loadedmile/demo/payments/internal/sample"
)

// load reads the files on disk, the way a real run does.
func load(t testing.TB) (*payments.Input, []sample.Expect) {
	t.Helper()
	r, err := os.Open("testdata/input.json")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	in, err := payments.Decode(r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []sample.Expect
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	names, _ := filepath.Glob("testdata/835/*.835")
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		in.PaymentFiles = append(in.PaymentFiles, payments.PaymentFile{FileName: filepath.Base(n), Content: string(b)})
	}
	return in, want
}

func run(t testing.TB, in *payments.Input) *payments.Output {
	t.Helper()
	o, err := payments.Run(in)
	if err != nil {
		t.Fatal(err)
	}
	invariants(t, in, o)
	return o
}

// invariants hold for any input at all.
func invariants(t testing.TB, in *payments.Input, o *payments.Output) {
	t.Helper()
	for _, c := range o.Claims {
		l := c.ChargeCents + c.PayerCreditCents + c.PatientCreditCents
		r := c.PayerPaidCents + c.ContractualCents + c.PatientPaidCents + c.WrittenOffCents + c.OpenPayerCents + c.OpenDeniedCents + c.OpenPatientCents
		if l != r {
			t.Errorf("claim %s does not balance: %d and %d: %+v", c.ClaimID, l, r, c)
		}
	}
	ledger := map[string]int64{}
	for _, p := range o.State.Postings {
		ledger[p.AgencyID+p.PayerID+p.Trace] += p.PaidCents
		n := p.ChargeCents
		for _, a := range p.Adjustments {
			n -= a.AmountCents
		}
		if n != p.PaidCents {
			t.Errorf("posting %s on %s does not balance by %d", p.PostingID, p.ClaimID, n-p.PaidCents)
		}
	}
	for _, p := range o.Payments {
		if p.PostedCents+p.HeldCents-p.ProviderCents+p.FileOffByCents != p.PaymentCents {
			t.Errorf("payment %s does not add up: %+v", p.Trace, p)
		}
		if p.DepositID != "" && p.PaymentCents+p.BankOffByCents != p.DepositCents {
			t.Errorf("payment %s does not reach its deposit", p.Trace)
		}
		ledger[p.AgencyID+p.PayerID+p.Trace] -= p.PostedCents
	}
	for k, n := range ledger {
		if n != 0 {
			t.Errorf("ledger and payment %s differ by %d", k, n)
		}
	}
	var trips, claims int64
	for _, x := range o.Trips {
		trips += x.PayerPaidCents
		if x.ChargeCents < 0 {
			t.Errorf("trip %s has a negative charge", x.TripID)
		}
	}
	for _, p := range o.State.Postings {
		claims += p.PaidCents
	}
	if trips != claims {
		t.Errorf("trips hold %d and the ledger holds %d", trips, claims)
	}
	for _, a := range o.Appeals {
		if a.Status == "approved_to_send" && len(o.State.Actions) == 0 {
			t.Errorf("appeal %s approved by nobody", a.AppealID)
		}
	}
}

func TestSampleFilesAreCurrent(t *testing.T) {
	in, want := load(t)
	made, _ := sample.Build()
	if len(in.PaymentFiles) != len(made.PaymentFiles) || len(want) != len(made.PaymentFiles) {
		t.Fatalf("testdata has %d files and the generator makes %d; run: go run ./cmd/payments sample -out testdata", len(in.PaymentFiles), len(made.PaymentFiles))
	}
	for i, f := range made.PaymentFiles {
		if in.PaymentFiles[i] != f {
			t.Fatalf("%s is out of date; run: go run ./cmd/payments sample -out testdata", f.FileName)
		}
	}
}

func TestEverySampleFile(t *testing.T) {
	in, want := load(t)
	o := run(t, in)
	broken := 0
	files := map[string]payments.FileResult{}
	for _, f := range o.Files {
		files[f.FileName] = f
	}
	pay := map[string]*payments.PaymentRecord{}
	for _, p := range o.Payments {
		pay[p.PaymentID] = p
	}
	posted := map[string]int64{}
	for _, p := range o.State.Postings {
		posted[p.FileName] += p.PaidCents
	}
	claims := map[string]payments.ClaimAccount{}
	for _, c := range o.Claims {
		claims[c.ClaimID] = c
	}
	for _, w := range want {
		if w.Broken {
			broken++
		}
		t.Run(strings.TrimSuffix(w.FileName, ".835"), func(t *testing.T) {
			f := files[w.FileName]
			if f.Status != w.FileStatus {
				t.Errorf("file is %s, want %s: %v", f.Status, w.FileStatus, f.Problems)
			}
			if posted[w.FileName] != w.PostedCents {
				t.Errorf("posted %d, want %d", posted[w.FileName], w.PostedCents)
			}
			var held int64
			for i, id := range f.Payments {
				if len(w.PaymentStatus) > 0 && pay[id].Status != w.PaymentStatus[i] {
					t.Errorf("payment is %s, want %s: %+v", pay[id].Status, w.PaymentStatus[i], pay[id])
				}
				held += pay[id].HeldCents
			}
			if held != w.HeldCents {
				t.Errorf("held %d, want %d", held, w.HeldCents)
			}
			for _, c := range w.Claims {
				check(t, o, claims[c.ClaimID], c)
			}
		})
	}
	if len(want) < 200 || broken < 100 {
		t.Errorf("only %d files, %d broken", len(want), broken)
	}
	t.Logf("%d files, %d of them broken, %d postings", len(want), broken, len(o.State.Postings))
}

func check(t *testing.T, o *payments.Output, got payments.ClaimAccount, w sample.ExpectClaim) {
	if got.PayerPaidCents != w.PayerPaidCents {
		t.Errorf("%s: payer paid %d, want %d", w.ClaimID, got.PayerPaidCents, w.PayerPaidCents)
	}
	var stm, short, refund, back int64
	var next, cause, action, to string
	for _, x := range o.Statements {
		if x.ClaimID == w.ClaimID {
			stm += x.AmountCents
		}
	}
	for _, x := range o.NextPayerClaims {
		if x.ClaimID == w.ClaimID {
			next = x.PayerID
		}
	}
	for _, x := range o.Denials {
		if x.ClaimID == w.ClaimID {
			cause, action = x.Cause, x.Action
		}
	}
	for _, x := range o.Underpayments {
		if x.ClaimID == w.ClaimID {
			short += x.ShortCents
		}
	}
	for _, x := range o.Credits {
		if x.ClaimID == w.ClaimID {
			refund, to = refund+x.AmountCents, x.Owner
		}
	}
	for _, x := range o.Takebacks {
		if x.ClaimID == w.ClaimID {
			back += x.AmountCents
		}
	}
	got2 := sample.ExpectClaim{ClaimID: w.ClaimID, PayerPaidCents: w.PayerPaidCents, StatementCents: stm, NextPayer: next, Cause: cause, Action: action, ShortCents: short, RefundTo: to, RefundCents: refund, TakebackCents: back}
	a, _ := json.Marshal(got2)
	w2 := w
	w2.TripPaid = nil
	b, _ := json.Marshal(w2)
	if string(a) != string(b) {
		t.Errorf("\n got %s\nwant %s", a, b)
	}
	for trip, n := range w.TripPaid {
		var base int64
		for _, p := range o.State.Postings {
			if p.TripID == trip && p.PaidCode != "A0425" {
				base += p.PaidCents
			}
		}
		if base != n {
			t.Errorf("trip %s base paid %d, want %d", trip, base, n)
		}
	}
}
