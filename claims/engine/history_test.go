package engine

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// The short way through the history finds what reading it all finds, in the same order.
func TestEarlierClaims(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	for range 2000 {
		b := &Batch{}
		for range r.IntN(12) {
			b.History = append(b.History, PriorClaim{ClaimID: fmt.Sprint("C", r.IntN(4)), MemberID: []string{"1-a", "1A ", "2b", ""}[r.IntN(4)], TripID: fmt.Sprint(r.IntN(9))})
		}
		x := &run{b: b, h: b.history(), payer: &Payer{MemberID: []string{"1a", "2B", ""}[r.IntN(3)]}, r: &Result{ClaimID: fmt.Sprint("C", r.IntN(5))}}
		want := []PriorClaim{}
		for _, h := range b.History {
			if h.ClaimID == x.r.ClaimID || MemberKey(h.MemberID) == MemberKey(x.payer.MemberID) {
				want = append(want, h)
			}
		}
		got := []PriorClaim{}
		for _, h := range x.earlier() {
			got = append(got, *h)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%v, want %v", got, want)
		}
	}
}

// A large company's day against years of earlier claims takes a second, not minutes.
func TestLongHistory(t *testing.T) {
	const trips = 4000
	b := &Batch{AsOf: "2026-12-18", TestData: true, JoinTexasDays: true, Agencies: []Agency{sampleAgency()}}
	for i := range trips {
		x := emergency()
		x.TripID = fmt.Sprint("T", i)
		x.Payers = slices.Clone(x.Payers)
		x.Payers[0].MemberID = fmt.Sprintf("M%08d", i)
		b.Trips = append(b.Trips, x)
		for k := range 50 {
			b.History = append(b.History, PriorClaim{ClaimID: fmt.Sprint("H", i, "-", k), AgencyID: x.AgencyID, TripID: fmt.Sprint("O", i, "-", k), MemberID: x.Payers[0].MemberID, DateOfService: x.DateOfService.Add(-60 - k), HCPCS: "A0429", RouteModifier: "RH", Status: "accepted"})
		}
	}
	start := time.Now()
	if r := b.Check(); len(r.Results) != trips {
		t.Errorf("%+v", r.Counts)
	}
	if took := time.Since(start); took > 20*time.Second { // the old way took ten times that
		t.Errorf("%d trips against %d earlier claims took %s", trips, len(b.History), took)
	} else {
		t.Log(took)
	}
}
