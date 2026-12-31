package x12_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
)

// A batch of trips, some of them rides home and some entered twice, comes out the
// same in whatever order it is written, and no trip is judged by a stranger's.
func TestOrderDoesNotMatter(t *testing.T) {
	rounds := 3000
	if n, _ := strconv.Atoi(os.Getenv("ORDER_ROUNDS")); n > 0 {
		rounds = n
	}
	if testing.Short() {
		rounds = 300
	}
	raw, _ := json.Marshal(sample.Batch())
	joined, held := 0, 0
	for i := range rounds {
		r := rand.New(rand.NewPCG(uint64(i), 11))
		b := &engine.Batch{}
		if err := json.Unmarshal(raw, b); err != nil {
			t.Fatal(err)
		}
		from := b.Trips
		b.Trips, b.JoinTexasDays, b.OnPaper = nil, r.IntN(3) > 0, r.IntN(4) == 0
		sure := r.IntN(3) == 0
		for n := range 2 + r.IntN(7) {
			var x engine.Trip
			if n > 0 && r.IntN(2) == 0 {
				x = b.Trips[r.IntN(n)]
				if r.IntN(3) > 0 {
					x.Origin, x.Destination, x.TransportReason = x.Destination, x.Origin, "nearest_facility"
				}
			} else {
				x = from[r.IntN(len(from))]
				for insure(r, &x); r.IntN(3) == 0 && x.Payers[len(x.Payers)-1].Kind != engine.TexasMedicaid; {
					insure(r, &x)
				}
			}
			copied, _ := json.Marshal(x)
			x = engine.Trip{}
			if err := json.Unmarshal(copied, &x); err != nil {
				t.Fatal(err)
			}
			x.TripID, x.PickupTime, x.Answers = fmt.Sprintf("T%d", n), fmt.Sprintf("%02d:15", 6+r.IntN(9)), nil
			if sure {
				x.Answers = []engine.Answer{{Question: engine.SeparateTrips, TripIDs: strings.Fields("T0 T1 T2 T3 T4 T5 T6 T7"), Basis: "run reports", AnsweredBy: "Pat", AnsweredOn: b.AsOf}}
			}
			scramble(r, reflect.ValueOf(&x).Elem(), 0.002)
			x.TripID, x.AgencyID = fmt.Sprintf("T%d", n), "BAY"
			b.Trips = append(b.Trips, x)
		}
		say := func(rep *engine.Report) map[string]string {
			out := map[string]string{}
			for _, x := range rep.Results {
				c, _ := json.Marshal(x.Claim)
				out[x.TripID] = x.Status + " " + x.ClaimID + " " + x.BilledWith + " " + string(c)
				if x.BilledWith != "" {
					joined++
				}
				if x.Status == engine.Held {
					held++
				}
			}
			return out
		}
		want := say(b.Check())
		turned := *b
		turned.Trips = slices.Clone(b.Trips)
		r.Shuffle(len(turned.Trips), func(i, j int) { turned.Trips[i], turned.Trips[j] = turned.Trips[j], turned.Trips[i] })
		for id, got := range say(turned.Check()) {
			if got != want[id] {
				rec, _ := json.Marshal(b)
				t.Errorf("round %d, trip %s: %.300s\nin another order: %.300s\n%s", i, id, want[id], got, rec)
			}
		}
		// Alone, a trip fares no worse than among others.
		all := b.Check()
		for k, x := range all.Results {
			one := *b
			one.Trips = b.Trips[k : k+1]
			alone := one.Check().Results[0]
			if x.Status == engine.Ready && alone.Status != engine.Ready || (x.Status == engine.NotBillable) != (alone.Status == engine.NotBillable) {
				t.Errorf("round %d, trip %s: %s among others, %s alone", i, x.TripID, x.Status, alone.Status)
			}
			if x.Claim != nil && len(x.Claim.Trips) < 2 {
				p, _ := json.Marshal(x.Claim)
				if q, _ := json.Marshal(alone.Claim); string(p) != string(q) {
					t.Errorf("round %d, trip %s: the claim differs alone\n%s\n%s", i, x.TripID, p, q)
				}
			}
		}
		if t.Failed() {
			return
		}
	}
	if joined < rounds/50 || held < rounds/10 {
		t.Errorf("too little happened: %d joined, %d held", joined, held)
	}
	t.Logf("%d joined, %d held", joined, held)
}
