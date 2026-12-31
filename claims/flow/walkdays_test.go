package flow

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

// The same bad luck for Texas Medicaid, which wants every ride of a day on one claim.
// Charts come in late, the payer decides, rides are added, facts are corrected, and
// files get lost in between. In the end every ride is on one claim and no more, the
// payer has the right facts, and no claim was asked for twice.
func TestBadLuckWithWholeDays(t *testing.T) {
	seeds := 60
	if n, err := strconv.Atoi(os.Getenv("BAD_LUCK")); err == nil {
		seeds = n
	}
	added, corrected := 0, 0
	for seed := range seeds {
		r := rand.New(rand.NewPCG(uint64(seed), 2))
		clock := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
		now := func() time.Time { return clock }
		house := &pretend.House{User: "pretend", Members: sample.Members(), Refuse: map[string]*pretend.Refusal{}, SilentOn: map[string]bool{}, Decided: map[string]string{}, Now: now}
		box := &badDay{r: r, house: house, inbox: map[string][]byte{}, lost: map[string]bool{}, seen: map[string]int{}, taken: map[string]string{}}
		path := filepath.Join(t.TempDir(), "state.json")
		var run *Runner
		open := func() {
			st, err := OpenStore(path)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			run = &Runner{Store: st, Box: box, Test: true, Now: now, Sender: x12.Sender{ID: "PRETENDBILL", Name: "Pretend Billing", ContactName: "Pat Example", ContactPhone: "5555550100"}}
		}
		open()
		log := []string{}
		say := func(f string, a ...any) { log = append(log, clock.Format("02 15h ")+fmt.Sprintf(f, a...)) }
		bad := func(f string, a ...any) {
			t.Helper()
			t.Fatalf("seed %d: %s\n%s", seed, fmt.Sprintf(f, a...), strings.Join(log, "\n"))
		}
		do := func(what string, f func() error) (err error) {
			defer func() {
				if e := recover(); e != nil {
					if e != errCrash {
						panic(e)
					}
					say("%s: crash", what)
					run.Store.Close()
					open()
					err = errCrash
				}
			}()
			err = f()
			say("%s: %v", what, err)
			return err
		}

		right := twoRides()
		one := right.Trips[0]
		right.Trips = nil
		if seed%2 == 1 { // a job's plan goes first, and answers each ride when it likes
			no, yes, year := false, true, 365
			plan := engine.Payer{Kind: engine.Commercial, Name: "Meridian Health Plan", OfficeAllyID: "T0010", MemberID: "MER1", Active: &yes, FilingCode: "CI",
				Contract: &engine.Contract{Source: "made up", FilingLimitDays: &year, AuthForNonEmergency: &no, PCSForNonEmergency: &no}}
			one.Payers = append([]engine.Payer{plan}, one.Payers...)
			p := one.Patient
			house.Members = append(house.Members, pretend.Member{PayerID: plan.OfficeAllyID, MemberID: plan.MemberID, LastName: p.LastName, FirstName: p.FirstName, BirthDate: string(p.BirthDate), Sex: p.Sex})
		}
		for d := range 3 {
			for ride := range 1 + r.IntN(3) {
				x := one
				x.TripID = fmt.Sprintf("D%d-%d", d+1, ride+1)
				x.DateOfService = one.DateOfService.Add(-d)
				x.PickupTime = []string{"07:10", "13:20", "21:40"}[ride]
				x.Origin.Kind = []string{one.Origin.Kind, "scene", "physician_office"}[ride]
				x.Payers = slices.Clone(one.Payers)
				right.Trips = append(right.Trips, x)
			}
		}
		known := map[string]bool{}
		today := func(clean bool) *engine.Batch {
			raw, _ := json.Marshal(right)
			b := &engine.Batch{}
			_ = json.Unmarshal(raw, b)
			b.AsOf = engine.Date(clock.Format("2006-01-02"))
			b.Trips = slices.DeleteFunc(b.Trips, func(x engine.Trip) bool { return !known[x.TripID] })
			r.Shuffle(len(b.Trips), func(i, j int) { b.Trips[i], b.Trips[j] = b.Trips[j], b.Trips[i] })
			for i := range b.Trips {
				if !clean && r.IntN(8) == 0 {
					if r.IntN(2) == 0 {
						b.Trips[i].Patient.FirstName = "Wrong"
					} else {
						b.Trips[i].Necessity.Reason = ""
					}
				}
			}
			return b
		}
		pick := func(from map[string]*Record) string {
			ids := []string{}
			for id := range from {
				ids = append(ids, id)
			}
			if len(ids) == 0 {
				return ""
			}
			slices.Sort(ids)
			return ids[r.IntN(len(ids))]
		}
		pending := map[string]Correction{} // by ride
		numbers := 0
		person := func(b *engine.Batch) {
			ids := []string{}
			for id := range run.Store.Claims {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			for _, id := range ids {
				rec := run.Store.Claims[id]
				if rec == nil || len(rec.Attempts) == 0 {
					continue
				}
				if name := rec.last().FileName; box.lost[name] {
					do("file never came "+name, func() error { _, err := run.ReleaseFile(b, name); return err })
				}
				if rec = run.Store.Claims[id]; rec != nil && rec.Status == NeedsPerson {
					do("release "+id, func() error { _, err := run.Release(b, id, box.lost[rec.last().FileName]); return err })
				}
			}
		}
		add := func(b *engine.Batch, id string) {
			if number := house.Decided[id]; number != "" {
				if do("add rides to "+id, func() error { _, err := run.AddTrips(b, id, number, "", "Pat"); return err }) == nil {
					added++
				}
			}
		}
		correct := func(b *engine.Batch) {
			rides := []string{}
			for ride := range pending {
				rides = append(rides, ride)
			}
			slices.Sort(rides)
			for _, ride := range rides {
				c := pending[ride]
				c.Claim.OriginalNumber = house.Decided[c.ClaimID] // from the newest payment statement
				do("correct "+ride+" on "+c.ClaimID, func() error {
					res, err := run.Correct(b, []Correction{c}, "Pat")
					if err == nil && len(res.NotSent) > 0 {
						say("  not sent: %s", res.NotSent[0].Reason)
						if s := res.NotSent[0].Reason; strings.Contains(s, "is the same as") || strings.Contains(s, "already sent") {
							delete(pending, ride)
						}
					} else if err == nil {
						corrected++
						delete(pending, ride)
					}
					return err
				})
			}
		}
		decide := func(all bool) {
			for i := range right.Trips {
				p := right.Trips[i].Payers
				id := engine.ClaimID(right.Trips[i].AgencyID, right.Trips[i].TripID, p[0].Kind+"/"+p[0].OfficeAllyID+"/0")
				if len(p) == 1 || p[0].Adjudication != nil || box.taken[id] == "" || !all && r.IntN(2) == 0 {
					continue
				}
				a := &engine.Adjudication{Date: engine.Date(clock.Format("2006-01-02"))}
				for _, l := range run.Store.Claims[id].last().Claim.Lines {
					a.Lines = append(a.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: l.ChargeCents / 2, Adjustments: []engine.Adjustment{{Group: "PR", Reason: "2", AmountCents: l.ChargeCents - l.ChargeCents/2}}})
				}
				p[0].Adjudication = a
				say("the plan answered ride %s", right.Trips[i].TripID)
			}
			for id, claim := range box.taken {
				if rec := run.Store.Claims[id]; rec == nil || rec.last().Claim.Payer.Kind != engine.TexasMedicaid {
					continue
				}
				if number := house.Decided[id]; number == "" || strings.Contains(claim, "~REF*F8*"+number+"~") { // a replaced claim has a new number
					numbers++
					house.Decided[id] = fmt.Sprintf("ICN%d", numbers)
				}
			}
		}
		for range 30 + r.IntN(40) {
			switch r.IntN(12) {
			case 0, 1:
				do("send", func() error { _, err := run.Send(today(false)); return err })
			case 2, 3:
				box.work()
				do("poll", func() error { _, err := run.Poll(today(false)); return err })
			case 4:
				clock = clock.Add(time.Duration(1+r.IntN(60)) * time.Hour)
			case 5:
				box.fault = 1 + r.IntN(5)
			case 6:
				person(today(false))
			case 7:
				run.Store.Close()
				open()
			case 8:
				ride := right.Trips[r.IntN(len(right.Trips))].TripID
				say("the chart of %s is there", ride)
				known[ride] = true
			case 9:
				decide(false)
			case 10:
				add(today(false), pick(run.Store.Claims))
			case 11:
				if id := pick(run.Store.Claims); house.Decided[id] != "" && len(pending) == 0 {
					ride := run.Store.Claims[id].last().Claim.TripIDs()[0]
					for i := range right.Trips {
						if x := &right.Trips[i]; x.TripID == ride {
							to := map[string]string{"77089": "77034"}[x.Origin.Address.Zip[:5]]
							if to == "" {
								to = "77089"
							}
							c := Correction{ID: fmt.Sprintf("fix-%d", len(log)), AgencyID: x.AgencyID, ClaimID: id, Submission: "replacement", Changes: []Correctness{{"pickup_zip", x.Origin.Address.Zip, to, ride}}}
							c.Claim.OriginalNumber = house.Decided[id]
							x.Origin.Address.Zip = to
							pending[ride] = c
							say("the ZIP code of %s should be %s", ride, to)
						}
					}
				}
				correct(today(false))
			}
		}
		// The weather clears, every chart is there and the records are right.
		box.fault = 0
		for _, x := range right.Trips {
			known[x.TripID] = true
		}
		for range 16 {
			clock = clock.Add(30 * time.Hour)
			do("send", func() error { _, err := run.Send(today(true)); return err })
			box.work()
			do("poll", func() error { _, err := run.Poll(today(true)); return err })
			person(today(true))
			decide(true)
			correct(today(true))
			for _, id := range slices.Sorted(maps.Keys(run.Store.Claims)) {
				add(today(true), id)
			}
		}
		for range 6 {
			clock = clock.Add(30 * time.Hour)
			box.work()
			do("poll", func() error { _, err := run.Poll(today(true)); return err })
		}
		if len(box.seen) > 0 {
			bad("a payer was asked twice: %v", box.seen)
		}
		on := map[string]string{}
		for id, rec := range run.Store.Claims {
			c := rec.last().Claim
			if c.Payer.Kind != engine.TexasMedicaid && rec.Status == PayerTook {
				continue
			}
			if rec.Status != PayerTook {
				bad("claim %s for %v ended as %s: %s", id, c.TripIDs(), rec.Status, rec.Reason)
			}
			for _, ride := range c.TripIDs() {
				if on[ride] != "" {
					bad("ride %s is on %s and on %s", ride, on[ride], id)
				}
				on[ride] = id
				i := slices.IndexFunc(right.Trips, func(x engine.Trip) bool { return x.TripID == ride })
				if got, want := onClaim(c, map[bool]string{true: ride}[len(c.Trips) > 1], "pickup_zip"), right.Trips[i].Origin.Address.Zip[:5]; got != want {
					bad("the payer has ZIP code %s for ride %s, and it is %s", got, ride, want)
				}
			}
			for i, l := range rec.Attempts[0].Claim.Lines { // payments already posted name the lines by number
				trip := l.TripID
				if trip == "" {
					trip = rec.Attempts[0].Claim.TripID
				}
				is := c.Lines[i].TripID
				if is == "" {
					is = c.TripID
				}
				if is != trip || c.Lines[i].HCPCS != l.HCPCS {
					bad("line %d of %s was %s for %s and is %s for %s", i+1, id, l.HCPCS, trip, c.Lines[i].HCPCS, is)
				}
			}
		}
		for _, x := range right.Trips {
			if on[x.TripID] == "" {
				bad("ride %s was never billed", x.TripID)
			}
		}
		if len(pending) > 0 {
			bad("corrections never left: %v", pending)
		}
		run.Store.Close()
	}
	if seeds >= 60 && (added == 0 || corrected == 0) {
		t.Errorf("%d rides added, %d corrections", added, corrected)
	}
	t.Logf("%d times rides added, %d corrections", added, corrected)
}
