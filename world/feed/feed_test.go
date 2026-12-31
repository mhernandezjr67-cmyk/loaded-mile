package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"loadedmile/world"
)

type received struct{ kind, name, body string }

// play runs one agency's year against the real claims and payments parts.
func play(t *testing.T, trips int, agency string) (*office, []received) {
	t.Helper()
	var files []received
	w := world.Make(3, trips)
	o, err := newOffice(w, agency, t.TempDir(), func(kind, name, body string) { files = append(files, received{kind, name, body}) })
	if err != nil {
		t.Fatal(err)
	}
	defer o.close()
	if err := o.year("2027-06-30", 7, 2); err != nil {
		t.Fatal(err)
	}
	return o, files
}

func TestSameYearTwice(t *testing.T) {
	sum := func() string {
		o, files := play(t, 2500, "LNC")
		b, err := json.Marshal([]any{score(o.w, []*office{o}), len(files)})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			b = append(b, f.name+f.body...)
		}
		return string(b)
	}
	if sum() != sum() {
		t.Fatal("one seed gave two different results")
	}
}

func cents(t *testing.T, s string) int64 {
	t.Helper()
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("%q is not money", s)
	}
	return int64(math.Round(f * 100))
}

// Every payment file must add up the way the 835 standard says, unless the
// world broke it on purpose by cutting it off.
func TestPaymentFilesAddUp(t *testing.T) {
	o, files := play(t, 6000, "PRR")
	checked, cut, takebacks := 0, 0, 0
	for _, f := range files {
		if f.kind != "835" {
			continue
		}
		if !strings.Contains(f.body, "IEA*") {
			cut++
			continue
		}
		var total, claims, plb, charge, paid, adjusted int64
		claim := ""
		close := func() {
			if claim != "" && charge-adjusted != paid {
				t.Errorf("%s: claim %s charges %d, adjusts %d and pays %d", f.name, claim, charge, adjusted, paid)
			}
		}
		for _, seg := range strings.Split(f.body, "~") {
			e := strings.Split(strings.TrimSpace(seg), "*")
			switch e[0] {
			case "BPR":
				total = cents(t, e[2])
			case "CLP":
				close()
				claim, charge, paid, adjusted = e[1], cents(t, e[3]), cents(t, e[4]), 0
				claims += paid
				if e[2] == "22" {
					takebacks++
				}
			case "CAS":
				for i := 3; i < len(e); i += 3 {
					adjusted += cents(t, e[i])
				}
			case "PLB":
				for i := 4; i < len(e); i += 2 {
					plb += cents(t, e[i])
				}
			}
		}
		close()
		if claims-plb != total {
			t.Errorf("%s pays %d, but its claims add to %d and its adjustments to %d", f.name, total, claims, plb)
		}
		checked++
	}
	if checked < 50 || takebacks == 0 {
		t.Fatalf("only %d files checked (%d cut off, %d takebacks)", checked, cut, takebacks)
	}
	if o.h.Log["deposits"] == 0 {
		t.Fatal("no money reached the bank")
	}
}

// The software must collect nearly everything here: a fall means it, or the
// world, changed for the worse.
func TestMoneyComesIn(t *testing.T) {
	o, _ := play(t, 4000, "BRC")
	s := score(o.w, []*office{o})
	if s.Total.CollectedBps < 9800 || s.Total.PayableTrips < 300 {
		b, _ := json.MarshalIndent(s.Total, "", " ")
		t.Fatalf("too little came in: %s", b)
	}
}

func TestPlainReason(t *testing.T) {
	for in, want := range map[string]string{
		"claim LMBISFMCNWSIZR is marked sent": "claim # is marked sent",
		"owed $12.00 on 2026-01-02 for it":    "owed # on # for it",
	} {
		if got := plainReason(in); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if got := fmt.Sprint(cash(-1234567), dollars(1234567), share(1, 3)); got != "-$12,345.67$12,345.6733.3%" && got != "-$12,345.67 $12,345.67 33.3%" {
		t.Error(got)
	}
}

// Asking about every claim changes nothing at the payers, and no answer may
// contradict what they then do.
func TestStatusAnswersAreTrue(t *testing.T) {
	w := world.Make(3, 4000)
	o, err := newOffice(w, "HBR", t.TempDir(), func(string, string, string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer o.close()
	if err := o.year("2026-07-15", 7, 2); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, f := range o.trips {
		if f.claimID == "" || f.firstSent == "" || len(f.t.Covers) == 0 {
			continue
		}
		payer := f.t.Covers[0].Payer.PayerID
		r, err := o.askStatus(f, o.payerOf(f.claimID, payer), payer)
		if err != nil {
			t.Fatalf("%s: %v", f.t.TripID, err)
		}
		if r == nil || r.Status == "too_early" {
			continue
		}
		seen[r.Status]++
		got := o.h.Got[f.t.TripID+"|"+payer]
		switch r.Status {
		case "paid":
			if r.Next == "find_payment" && (r.PaidCents == nil || *r.PaidCents <= 0) {
				t.Errorf("%s: paid, and it does not say how much", f.t.TripID)
			}
		case "denied", "pending", "not_found":
			if got > 0 && r.Status != "denied" {
				t.Errorf("%s: %s, and the payer has paid %d", f.t.TripID, r.Status, got)
			}
		case "finished":
		default:
			t.Errorf("%s: %s: %s", f.t.TripID, r.Status, r.Why)
		}
	}
	for _, s := range []string{"paid", "denied", "pending"} {
		if seen[s] == 0 {
			t.Errorf("no claim was %s: %v", s, seen)
		}
	}
}
