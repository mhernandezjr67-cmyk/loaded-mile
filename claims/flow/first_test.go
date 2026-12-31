package flow

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

// many is a batch of like rides for one payer, each for another day.
func many(n int) *engine.Batch {
	b := only(sample.Batch(), "2001")
	like := b.Trips[0]
	b.Trips = nil
	for i := range n {
		x := like
		x.TripID = fmt.Sprintf("M%02d", i)
		x.DateOfService = like.DateOfService.Add(-3 * i)
		s := *like.Signature
		s.SignedDate = x.DateOfService
		x.Signature = &s
		b.Trips = append(b.Trips, x)
	}
	return b
}

func TestAFewFirst(t *testing.T) {
	w := start(t)
	w.FirstClaims = 3
	b := many(12)
	if n := b.Check().Counts.Ready; n != 12 {
		t.Fatalf("%d of 12 ready: %+v", n, b.Check().Results[0].Holds)
	}
	sent := func(res *SendResult) (n int) {
		for _, f := range res.Files {
			n += len(f.Claims)
		}
		return
	}
	res := w.send(b)
	if sent(res) != 3 || len(res.HeldBack) != 1 || res.HeldBack[0].Claims != 9 || !strings.Contains(res.HeldBack[0].Why, "no answer yet") {
		t.Fatalf("%d sent, %+v", sent(res), res.HeldBack)
	}
	if w.rec("M11").Status == "" {
		t.Error("the oldest trip did not go first")
	}
	if res = w.send(b); sent(res) != 0 || res.HeldBack[0].Claims != 9 {
		t.Errorf("%d more before any answer", sent(res))
	}
	b.Trips[0].TripID = "M00"
	w.poll(b)
	if res = w.send(b); sent(res) != 9 || len(res.HeldBack) != 0 {
		t.Errorf("%d after the payer took one, %+v", sent(res), res.HeldBack)
	}
}

// When the first ones all come back, the rest stays home until somebody has looked.
func TestTheFirstOnesAreRefused(t *testing.T) {
	w := start(t)
	w.FirstClaims = 2
	b := many(6)
	for _, r := range b.Check().Results {
		w.house.Refuse[r.ClaimID] = &pretend.Refusal{By: "payer", Status: "A3:24:85", Times: 9}
	}
	w.send(b)
	w.poll(b)
	w.poll(b)
	res := w.send(b)
	if len(res.Files) != 0 || len(res.HeldBack) != 1 || res.HeldBack[0].Claims != 4 || !strings.Contains(res.HeldBack[0].Why, "came back refused (2 so far)") {
		t.Fatalf("%+v", res.HeldBack)
	}
	// One that must be filed soon goes all the same.
	w.clock = time.Date(2027, 12, 2, 15, 0, 0, 0, time.UTC)
	b.AsOf = "2027-12-02"
	if res = w.send(b); len(res.Files) != 1 || len(res.Files[0].Claims)+res.HeldBack[0].Claims != 4 || len(res.Files[0].Claims) == 0 {
		t.Errorf("%+v %+v", res.Files, res.HeldBack)
	}
}

// A payer that never answers is taken to be content after five days.
func TestASilentPayer(t *testing.T) {
	w := start(t)
	w.FirstClaims = 2
	b := many(4)
	w.send(b)
	w.poll(b)
	for _, rec := range w.Store.Claims { // only Office Ally has said something
		rec.last().Answers = slices.DeleteFunc(rec.last().Answers, func(a Answer) bool { return a.From == x12.FromPayer })
	}
	if res := w.send(b); len(res.Files) != 0 {
		t.Fatal("the payer has said nothing")
	}
	w.clock = w.clock.Add(6 * 24 * time.Hour)
	if res := w.send(b); len(res.Files) != 1 || len(res.HeldBack) != 0 {
		t.Errorf("%+v", res.HeldBack)
	}
	// What a test showed does not count for real claims.
	w.Test = false
	if s := w.standings(); len(s) != 0 {
		t.Errorf("%+v", s)
	}
}

// A payer that took claims and now refuses every one gets one a day.
func TestAPayerThatStopsTakingClaims(t *testing.T) {
	w := start(t)
	w.FirstClaims = 2
	b := many(16)
	all := b.Trips
	b.Trips = all[:4]
	w.send(b)
	w.poll(b)
	w.send(b)
	w.poll(b)
	if w.Summary().Counts[PayerTook] != 4 {
		t.Fatal(w.Summary().Counts)
	}
	day := func(n int) (sent int, back []HeldBack) {
		w.clock = w.clock.Add(24 * time.Hour)
		b.Trips = all[:n]
		res := w.send(b)
		for _, f := range res.Files {
			sent += len(f.Claims)
		}
		w.poll(b)
		return sent, res.HeldBack
	}
	b.Trips = all
	for _, r := range b.Check().Results {
		w.house.Refuse[r.ClaimID] = &pretend.Refusal{By: "payer", Status: "A3:24:85", Times: 1}
	}
	if n, back := day(9); n != 5 || len(back) != 0 { // nobody knows yet
		t.Fatal(n, back)
	}
	if n, back := day(16); n != 1 || back[0].Claims != 6 || !strings.Contains(back[0].Why, "has refused the last 5") {
		t.Fatal(n, back)
	}
	if n, _ := day(16); n != 1 {
		t.Error(n)
	}
	// Somebody renews the enrollment and sends the refused ones again.
	w.house.Refuse = map[string]*pretend.Refusal{}
	if _, err := w.ReleaseAlike(b, w.Summary().Alike[0].Example); err != nil {
		t.Fatal(err)
	}
	w.poll(b)
	if n, back := day(16); n != 5 || len(back) != 0 {
		t.Error(n, back)
	}
	if s := w.Summary(); s.Counts[PayerTook] != 16 {
		t.Errorf("%+v", s.Counts)
	}
}
