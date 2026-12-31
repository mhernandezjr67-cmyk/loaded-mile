package x12_test

import (
	"encoding/json"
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

// When a payer has answered exactly what it was billed, the next payer's claim has
// the same lines. Nothing about the first claim may come out differently the second time.
func TestNextClaimMatchesTheLast(t *testing.T) {
	rounds := 20000
	if n, _ := strconv.Atoi(os.Getenv("NEXT_ROUNDS")); n > 0 {
		rounds = n
	}
	raw, _ := json.Marshal(sample.Batch())
	next, held, split := map[string]int{}, map[string]int{}, 0
	for i := range rounds {
		r := rand.New(rand.NewPCG(uint64(i), 23))
		b := &engine.Batch{}
		if err := json.Unmarshal(raw, b); err != nil {
			t.Fatal(err)
		}
		x := b.Trips[r.IntN(len(b.Trips))]
		own := x.Payers[0]
		for code, cents := range map[string]int64{"A0382": 4500, "A0398": 9000, "A0422": 6000, "A0424": 12000, "A0420": 5000, "A0998": 35000, "A0888": 1500} {
			if r.IntN(4) > 0 {
				b.Agencies[0].PricesCents[code] = cents
			}
		}
		yes, no := true, false
		b.Agencies[0].BillsEveryoneForWaiting, b.Agencies[0].BillsEveryoneForCare = &yes, &yes
		for insure(r, &x); len(x.Payers) < 2 && r.IntN(3) > 0; {
			insure(r, &x)
		}
		if len(x.Payers) == 1 { // the sample's own payer, and one that follows it
			more := x
			insure(r, &more)
			last := more.Payers[len(more.Payers)-1]
			x.Payers = []engine.Payer{own, last}
			if r.IntN(2) == 0 {
				x.Payers[1] = engine.Payer{Kind: engine.MedicareSupp, Name: "Pretend Supplement", OfficeAllyID: "T0020", MemberID: "S1", Active: &yes, FilingCode: "CI", Contract: &engine.Contract{Source: "page 4", FilingLimitDays: new(int)}}
				*x.Payers[1].Contract.FilingLimitDays = 365
			}
		}
		for k := range x.Payers {
			x.Payers[k].Adjudication, x.Payers[k].PhoneDenial = nil, nil
			if g := x.Payers[k].GroupPlan; g == nil && x.Payers[k].Kind == engine.Commercial {
				x.Payers[k].GroupPlan = &engine.GroupPlan{CurrentEmployment: &no}
				if r.IntN(2) == 0 {
					size := 500
					x.Payers[k].GroupPlan = &engine.GroupPlan{CurrentEmployment: &yes, EmployerSize: &size, MultiEmployer: &no}
				}
			}
		}
		x.Patient.MedicareBasis, x.PayerOrderProof = "age", "a letter"
		if r.IntN(2) == 0 {
			x.Extras = &engine.Extras{SuppliesUsed: &yes, OxygenGiven: &yes, AttendantReason: "two were needed", WaitingMinutes: 75, WaitingReason: "bridge out"}
		}
		if m := x.Mileage; r.IntN(3) == 0 && m.Charted != nil {
			x.NearestAppropriate, x.TransportReason = &no, "near_family"
			x.NearestFacility = &engine.NearerPlace{Name: "Pretend General", LoadedMiles: *m.Charted / 200 * 100, AnsweredBy: "Pat", Basis: "map", AnsweredOn: b.AsOf}
		}
		if m := x.Mileage; r.IntN(6) == 0 && m.Charted != nil && x.NearestFacility == nil { // a long way
			long := engine.Quantity(98000 + 100*r.IntN(60))
			x.Mileage = engine.Mileage{Charted: &long}
		}
		if r.IntN(4) == 0 {
			x.Answers = append(x.Answers, engine.Answer{Question: engine.BillForDenial, Basis: "asked", AnsweredBy: "Pat", AnsweredOn: b.AsOf})
			if r.IntN(2) == 0 {
				x.Destination.Kind = "physician_office"
			}
		}
		if r.IntN(3) == 0 {
			scramble(r, reflect.ValueOf(&x).Elem(), 0.01)
		}
		x.AgencyID = b.Agencies[0].AgencyID
		b.Trips, b.OnPaper, b.WantEmergencyCodes = []engine.Trip{x}, true, r.IntN(2) == 0
		for range 3 {
			c := b.Check().Results[0].Claim
			if c == nil {
				break
			}
			var a *engine.Adjudication
			for k := range b.Trips[0].Payers {
				p := &b.Trips[0].Payers[k]
				if p.Kind == c.Payer.Kind && p.OfficeAllyID == c.Payer.OfficeAllyID && p.Adjudication == nil {
					a = &engine.Adjudication{Date: b.AsOf}
					p.Adjudication = a
					break
				}
			}
			if a == nil {
				break
			}
			for _, l := range c.Lines {
				a.Lines = append(a.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, Adjustments: []engine.Adjustment{{Group: "PR", Reason: "2", AmountCents: l.ChargeCents}}})
			}
			after := b.Check().Results[0]
			for _, h := range after.Holds { // a person splits the answer for the miles, as told
				if strings.Contains(h.Reason, "as two lines") {
					split++
					near := b.Trips[0].NearestFacility.LoadedMiles
					covered := (b.Agencies[0].PricesCents["A0425"]*int64(engine.MedicareMiles(near)) + 500) / 1000
					for k, l := range a.Lines {
						if l.HCPCS == "A0425" {
							rest := l.Adjustments[0].AmountCents - covered
							a.Lines[k].Adjustments[0].AmountCents = covered
							a.Lines = slices.Insert(a.Lines, k+1, engine.AdjudicatedLine{HCPCS: "A0888", Adjustments: []engine.Adjustment{{Group: "PR", Reason: "2", AmountCents: rest}}})
							break
						}
					}
					after = b.Check().Results[0]
					break
				}
			}
			for _, h := range after.Holds {
				if strings.Contains(h.Reason, "add up to") || strings.Contains(h.Reason, "the same lines as this claim") || strings.Contains(h.Reason, "but this claim bills") || strings.Contains(h.Reason, "as two lines") {
					rec, _ := json.Marshal(b)
					t.Fatalf("round %d, %s first: %s\n%s", i, c.Payer.Kind, h.Reason, rec)
				}
				held[h.Reason]++
			}
			if after.Claim != nil {
				next[c.Payer.Kind+" to "+after.Claim.Payer.Kind]++
			}
		}
	}
	if len(next) < 8 {
		t.Errorf("too few kinds of pairs: %v", next)
	}
	t.Log(split, "split", next)
	if testing.Verbose() {
		for why, n := range held {
			if n > rounds/400 {
				t.Logf("%d %.140s", n, why)
			}
		}
	}
}
