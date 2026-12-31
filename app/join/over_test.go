package join

import (
	"strings"
	"testing"
	"time"

	"loadedmile/app/parts"
)

// Medicare passed the claim on to an insurer nobody had named. Its answer waits for
// core until that insurer answers, and after 45 days a person asks the patient.
func TestWaitsForTheInsurerMedicareNamed(t *testing.T) {
	ag := &parts.Agency{AgencyID: "BAY", Payers: []parts.Payer{{PayerID: "MCR", Name: "Medicare Part B"}}}
	tr := &Trip{t: &Tx{Agency: ag, Today: "2026-04-10", Now: time.Date(2026, 4, 10, 18, 0, 0, 0, time.UTC)}}
	if wait, _ := tr.waitsForOver("MCR"); wait {
		t.Error("waits although nothing was passed on")
	}
	tr.Rec.Over = &over{From: "MCR", Name: "PELICAN MEDICARE SUPPLEMENT", ID: "30001", On: "2026-04-01"}
	if wait, q := tr.waitsForOver("MCR"); !wait || q != nil || tr.Wake == nil {
		t.Errorf("wait %v, asked %v, wake %v", wait, q, tr.Wake)
	}
	if wait, _ := tr.waitsForOver("SUP"); wait {
		t.Error("another payer's answer waits too")
	}
	tr.t.Today = "2026-05-16"
	if wait, q := tr.waitsForOver("MCR"); !wait || len(q) != 1 || q[0].Code != "second_insurance" || !strings.Contains(q[0].Why, "PELICAN MEDICARE SUPPLEMENT (number 30001) on 2026-04-01") {
		t.Errorf("after 45 days: %v %+v", wait, q)
	}
	tr.Rec.Over.Done = true
	if wait, q := tr.waitsForOver("MCR"); wait || q != nil {
		t.Error("still waits after a person answered")
	}
}

// The balance that core sends before it has heard of the second insurer stays here.
func TestBalanceBeforeTheSecondInsurer(t *testing.T) {
	var none *over
	for _, c := range []struct {
		o      *over
		refile any
		early  bool
	}{
		{none, "", false},
		{&over{}, "", false},
		{&over{Event: "over-1"}, "", true},
		{&over{Event: "over-1"}, nil, true},
		{&over{Event: "over-1"}, "over-1", false},
		{&over{Event: "over-1", Back: true}, "", false},
	} {
		if got := c.o.tooEarly(c.refile); got != c.early {
			t.Errorf("%+v with %v: %v", c.o, c.refile, got)
		}
	}
}
