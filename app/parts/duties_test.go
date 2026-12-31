package parts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/claims/engine"
	compliance "loadedmile/compliance/engine"
)

func office() *Setup {
	return &Setup{MadeUp: true, Agencies: []Agency{{AgencyID: "BAY",
		Billing: engine.Agency{AgencyID: "BAY", Name: "Bay EMS (made up)", Address: engine.Address{State: "TX"}},
		Crew: []Crew{{UserID: "BAY-101", Name: "Jude Okafor", Level: "paramedic", BirthDate: "1980-05-05", CertNumber: "P1", CertFrom: "2024-01-01", CertTo: "2029-01-01"},
			{UserID: "BAY-102", Name: "Tilda Amador", Level: "emt", BirthDate: "1985-05-05", CertNumber: "E1", CertFrom: "2024-01-01", CertTo: "2029-01-01"}},
		People: []Person{{Name: "Bea Biller", May: []string{"answer", "appeal"}}, {Name: "Avery Approver", May: []string{"answer", "appeal", "refund", "write_off"}}}}}}
}

func opened(t *testing.T) (*Compliance, func() *Compliance) {
	t.Helper()
	dir, lists := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(lists, "exclusions-2026-03-01.csv"), []byte("LASTNAME,FIRSTNAME,MIDNAME,BUSNAME,NPI,DOB,EXCLDATE,REINDATE,WVRSTATE\nOkafor,Jude,,,,,20240601,,\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var c *Compliance
	again := func() *Compliance { // as after a crash
		if c != nil {
			c.Close() //nolint:errcheck // every entry is on disk
		}
		var err error
		if c, err = OpenCompliance(dir, lists, office()); err != nil {
			t.Fatal(err)
		}
		return c
	}
	t.Cleanup(func() { c.Close() }) //nolint:errcheck // the test is over
	return again(), again
}

func kinds(t *testing.T, c *Compliance, today string) (out []string, all []Duty) {
	t.Helper()
	all, err := c.Duties("BAY", today)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		out = append(out, d.Kind)
	}
	return
}

func refusedWith(t *testing.T, err error, part string) {
	t.Helper()
	if r, ok := IsRefused(err); !ok || !strings.Contains(r.Text, part) {
		t.Errorf("wanted a refusal with %q, got %v", part, err)
	}
}

func TestANameOnTheExclusionList(t *testing.T) {
	c, again := opened(t)
	got, all := kinds(t, c, "2026-03-02")
	if len(got) != 1 || got[0] != "exclusion" || !strings.Contains(all[0].Why, "Jude Okafor") {
		t.Fatalf("%v %+v", got, all)
	}
	a := &DutyAnswer{Today: "2026-03-02", AgencyID: "BAY", Kind: "exclusion", Ref: all[0].Ref, Person: "Bea Biller", Action: "different_person", Words: "Searched online with the full number."}
	refusedWith(t, c.Settle(a), "permission")
	a.Person, a.Words = "Avery Approver", ""
	refusedWith(t, c.Settle(a), "proof")
	a.Words = "Searched online with the full number."
	if err := c.Settle(a); err != nil {
		t.Fatal(err)
	}
	c = again()
	if got, _ := kinds(t, c, "2026-03-20"); len(got) != 0 {
		t.Errorf("a settled name came back: %v", got)
	}
	if got, _ := kinds(t, c, "2026-04-20"); len(got) != 1 || got[0] != "screening" {
		t.Errorf("a list more than a month old should be noticed: %v", got)
	}
}

// Money that went back is written down once, whatever dies in between.
func TestExtraMoneyThroughCrashes(t *testing.T) {
	c, again := opened(t)
	found := &Extra{Today: "2026-03-10", AgencyID: "BAY", TripID: "T1", ClaimID: "C1", Payer: "Medicare Part B", PayerKind: "medicare", Why: "paid twice", Cents: 5000, ID: "apr-1"}
	for range 2 {
		if err := c.Extra(found); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []compliance.OverpaymentView {
		out, err := c.book.Overpayments(compliance.OverpaymentsIn{AsOf: "2026-04-01", AgencyID: "BAY", All: true})
		if err != nil {
			t.Fatal(err)
		}
		return out.Overpayments
	}
	if l := list(); len(l) != 1 || l[0].Status != "looking" {
		t.Fatalf("%+v", l)
	}
	back := *found
	back.Today, back.Decision, back.Person, back.Words, back.Cents = "2026-03-12", "returned", "Avery Approver", "Agreed.", 4500 // the amount had changed

	// The program dies after the first step of four.
	id, pass, err := c.signer("BAY", "Avery Approver")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.book.OverpaymentStep(compliance.OverpaymentStepIn{Signer: compliance.Signer{By: id, Passphrase: pass}, AsOf: "2026-03-12", OverpaymentID: "OP-1", Step: "owed", What: "Agreed.", AmountCents: &back.Cents, HowCounted: "counted"}); err != nil {
		t.Fatal(err)
	}
	c = again()
	for range 3 {
		if err := c.Extra(&back); err != nil {
			t.Fatal(err)
		}
		c = again()
	}
	l := list()
	if len(l) != 1 || l[0].Status != "returned" || *l[0].AmountCents != 4500 || l[0].ReturnedOn != "2026-03-12" {
		t.Fatalf("%+v", l)
	}

	// Later the same payer pays too much on the same trip again, and it is kept.
	next := *found
	next.Today, next.ID = "2026-03-20", "apr-2"
	keep := next
	keep.Decision, keep.Person, keep.Words = "kept", "Avery Approver", "The payer is right this time."
	for _, x := range []*Extra{&next, &keep, &keep} {
		if err := c.Extra(x); err != nil {
			t.Fatal(err)
		}
	}
	if l := list(); len(l) != 2 || l[0].Status != "returned" && l[1].Status != "returned" || l[0].Status != "not_owed" && l[1].Status != "not_owed" {
		t.Errorf("%+v", l)
	}
	keep.Person, keep.ID = "Bea Biller", "apr-3"
	refusedWith(t, c.Extra(&keep), "permission")
}

// Everyone gets a sign-in once, and a crash at the first one locks nobody out.
func TestSignInsSurviveACrash(t *testing.T) {
	c, again := opened(t)
	if err := os.WriteFile(filepath.Join(c.dir, "people.json"), []byte(`{"bay-avery-approver":"a passphrase saved just before the crash"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		id, pass, err := c.signer("BAY", "Avery Approver")
		if err != nil || id != "bay-avery-approver" || pass != "a passphrase saved just before the crash" {
			t.Fatalf("%s %v", id, err)
		}
		if _, _, err := c.signer("BAY", "Bea Biller"); err != nil {
			t.Fatal(err)
		}
		c = again()
	}
}
