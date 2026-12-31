package engine_test

import (
	"slices"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

const agency = sample.AgencyID

func ref(id string) engine.ClaimRef { return engine.ClaimRef{AgencyID: agency, ClaimID: id} }

// staffed is a ready folder that also has people.
func staffed(t *testing.T) *engine.Book {
	t.Helper()
	b := ready(t)
	must[engine.PeopleOut](t)(b.PeopleSet(sample.People()))
	return b
}

func check(t *testing.T, b *engine.Book, items ...sample.Item) map[string]engine.ClaimResult {
	t.Helper()
	out := map[string]engine.ClaimResult{}
	for _, r := range must[engine.CheckOut](t)(b.Check(sample.Input(items...))).Results {
		out[r.ClaimID] = r
	}
	return out
}

func send(t *testing.T, b *engine.Book, items ...sample.Item) map[string]engine.SendResult {
	t.Helper()
	in := engine.SendIn{AsOf: sample.AsOf}
	for _, i := range items {
		in.Claims = append(in.Claims, i.Claim)
	}
	out := map[string]engine.SendResult{}
	for _, r := range must[engine.SendOut](t)(b.Send(in)).Results {
		out[r.ClaimID] = r
	}
	return out
}

func finding(t *testing.T, r engine.ClaimResult, check, result, words string) {
	t.Helper()
	if !slices.ContainsFunc(r.Findings, func(f engine.Finding) bool {
		return f.Check == check && f.Result == result && strings.Contains(f.Why, words)
	}) {
		t.Errorf("claim %s should have %s %s about %q. It has: %s", r.ClaimID, check, result, words, strings.Join(bad(r.Findings), " | "))
	}
}

func TestEveryCheckHasGoodAndBadClaims(t *testing.T) {
	passed, caught := map[string]bool{}, map[string]bool{"duplicate": true, "overlapping_trips": true} // these two need two claims, and have their own tests
	b := ready(t)
	for _, r := range check(t, b, sample.Good()...) {
		for _, f := range r.Findings {
			if f.Result == "pass" {
				passed[f.Check] = true
			}
			if f.Result == "pass" && len(f.Sources) == 0 {
				t.Errorf("%s passed without an official source", f.Check)
			}
		}
	}
	for _, c := range sample.Bad() {
		caught[c.Check] = true
	}
	for _, c := range engine.Checks() {
		if !passed[c] || !caught[c] {
			t.Errorf("%s: a good claim passes it: %v. A bad claim fails it: %v", c, passed[c], caught[c])
		}
	}
}

func TestEveryStopNamesASource(t *testing.T) {
	for _, c := range sample.Bad() {
		for _, r := range check(t, ready(t), c.Make("X")) {
			for _, f := range r.Findings {
				if len(f.Sources)+len(f.Unverified) == 0 || f.Result == "stop" && len(f.Sources) == 0 {
					t.Errorf("%s: %s %q names no official source", c.Name, f.Check, f.Why)
				}
			}
		}
	}
}

func TestOnlyTheClaimThatWasCheckedMayGo(t *testing.T) {
	b := staffed(t)
	good := sample.Emergency("1")
	check(t, b, good)

	never := sample.Dialysis("2")
	if r := send(t, b, never)["C-2"]; r.MayGo || !strings.Contains(r.Why[0], "never checked") {
		t.Errorf("a claim nobody checked got %+v", r)
	}
	changed := good
	changed.Claim.TotalCents++
	if r := send(t, b, changed)["C-1"]; r.MayGo || !strings.Contains(r.Why[0], "changed") {
		t.Errorf("a changed claim got %+v", r)
	}
	if r := send(t, b, good)["C-1"]; !r.MayGo {
		t.Errorf("the checked claim was refused: %v", r.Why)
	}
	if r := send(t, b, good)["C-1"]; r.MayGo {
		t.Error("the same claim went twice")
	}
	finding(t, check(t, b, good)["C-1"], "duplicate", "stop", "already sent")
}

func TestReleaseNeedsAPersonAndCoversOnlyWhatTheySaw(t *testing.T) {
	b := staffed(t)
	held := sample.Discharge("1")
	held.Note.Narrative = "Patient walked to the stretcher."
	check(t, b, held)
	in := engine.ReleaseIn{ClaimRef: ref("C-1"), AsOf: sample.AsOf, Reason: "Crew says two people carried him."}

	_, err := b.Release(in)
	refused(t, err, "a person must do this")
	in.Signer = engine.Signer{By: "maria", Passphrase: "not her passphrase"}
	_, err = b.Release(in)
	refused(t, err, "is wrong")
	in.Signer = sample.Sign("sam")
	_, err = b.Release(in)
	refused(t, err, `does not have the "claims" permission`)
	in.Signer, in.Reason = sample.Sign("maria"), "ok"
	_, err = b.Release(in)
	refused(t, err, "what you looked at")
	if r := send(t, b, held)["C-1"]; r.MayGo {
		t.Error("a held claim went out before anyone released it")
	}
	in.Reason = "Crew says two people carried him."
	must[engine.ReleaseOut](t)(b.Release(in))
	if r := check(t, b, held)["C-1"]; !r.Released {
		t.Error("checking the same claim again lost the release")
	}

	// A new problem after the release still stops it.
	other := held
	other.Note.Narrative += " Family requested an ambulance."
	other.Note.Changes = []engine.ChartChange{{Field: "narrative", Author: "J. Okafor", Date: sample.Day, Labelled: sample.Yes(), Reason: "Added what the family said."}}
	if r := check(t, b, other)["C-1"]; r.Released {
		t.Error("the release carried over to a different chart")
	}
	if r := send(t, b, other)["C-1"]; r.MayGo {
		t.Error("the old release let a new problem through")
	}
}

func TestNobodyCanReleaseAStoppedClaim(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	i.Trip.Signature, i.Claim.AssignsBenefit = nil, false
	check(t, b, i)
	_, err := b.Release(engine.ReleaseIn{Signer: sample.Sign("maria"), ClaimRef: ref("C-1"), Reason: "Send it anyway, we need the money."})
	refused(t, err, "nobody can release it")
}

func TestDuplicates(t *testing.T) {
	first := sample.Emergency("1")
	copied := first
	copied.Claim.ClaimID = "C-1B"
	twin := sample.Emergency("2") // another trip number, same patient, hour and route

	t.Run("same trip and payer, sent before", func(t *testing.T) {
		b := staffed(t)
		check(t, b, first)
		send(t, b, first)
		finding(t, check(t, b, copied)["C-1B"], "duplicate", "stop", "already sent")
	})
	t.Run("same trip and payer, in one batch", func(t *testing.T) {
		r := check(t, staffed(t), first, copied)
		if r["C-1"].Decision != "clear" {
			t.Errorf("the first copy is %s: %v", r["C-1"].Decision, bad(r["C-1"].Findings))
		}
		finding(t, r["C-1B"], "duplicate", "stop", "waiting to go")
	})
	t.Run("one call entered twice", func(t *testing.T) {
		noTimes := twin
		noTimes.Trip.PickupTime = ""
		finding(t, check(t, staffed(t), first, noTimes)["C-2"], "duplicate", "stop", "nothing shows they were two trips")
		r := check(t, staffed(t), first, twin)
		finding(t, r["C-2"], "overlapping_trips", "stop", "same patient on board at the same time")
		finding(t, r["C-1"], "overlapping_trips", "stop", "same patient on board at the same time")
	})
	t.Run("two real trips on one day", func(t *testing.T) {
		later := twin
		later.Trip.PickupTime, later.Trip.DropoffTime = "19:05", "19:40"
		finding(t, check(t, staffed(t), first, later)["C-2"], "duplicate", "review", "two trips")
	})
	t.Run("two payers both billed first", func(t *testing.T) {
		b := staffed(t)
		check(t, b, first)
		plan := first
		plan.Trip.Payers = append(slices.Clone(first.Trip.Payers), engine.Payer{Kind: "commercial", Name: "Lone Prairie Health", MemberID: "LPH-1", Active: sample.Yes()})
		plan.Claim.ClaimID, plan.Claim.Payer = "C-1P", engine.ClaimPayer{Position: "P", Kind: "commercial", Name: "Lone Prairie Health", MemberID: "LPH-1"}
		finding(t, check(t, b, plan)["C-1P"], "duplicate", "stop", "another payer as first")
		plan.Claim.Payer.Position = "S"
		if r := check(t, b, plan)["C-1P"]; r.Decision != "clear" {
			t.Errorf("billing a second payer second is right, but it was %s: %v", r.Decision, bad(r.Findings))
		}
	})
	t.Run("in the history the claims engine sends", func(t *testing.T) {
		in := sample.Input(first)
		h := engine.PriorClaim{ClaimID: "OLD", AgencyID: agency, TripID: first.Trip.TripID, MemberID: first.Claim.Payer.MemberID, DateOfService: sample.Day, HCPCS: "A0427", RouteModifier: "RH", Status: "accepted"}
		in.History = []engine.PriorClaim{h}
		finding(t, must[engine.CheckOut](t)(ready(t).Check(in)).Results[0], "duplicate", "stop", "OLD")
		in.History[0].Status = "rejected"
		if r := must[engine.CheckOut](t)(ready(t).Check(in)).Results[0]; r.Decision != "clear" {
			t.Errorf("a claim that never reached the payer blocked this one: %v", bad(r.Findings))
		}
	})
	t.Run("a correction", func(t *testing.T) {
		b := staffed(t)
		check(t, b, first)
		send(t, b, first)
		in := sample.Input(copied)
		in.Replaces = []engine.Replacement{{AgencyID: agency, ClaimID: "C-1B", Replaces: "C-1"}}
		finding(t, must[engine.CheckOut](t)(b.Check(in)).Results[0], "duplicate", "review", "replaces C-1")
	})
	t.Run("another agency is never compared", func(t *testing.T) {
		b := staffed(t)
		check(t, b, first)
		in := sample.Input(first)
		in.Agencies[0].AgencyID, in.Trips[0].AgencyID, in.Claims[0].AgencyID, in.ChartNotes[0].AgencyID = "ELM", "ELM", "ELM", "ELM"
		for _, f := range must[engine.CheckOut](t)(b.Check(in)).Results[0].Findings {
			if (f.Check == "duplicate" || f.Check == "overlapping_trips") && f.Result != "pass" {
				t.Errorf("one agency's records were used on another's: %s", f.Why)
			}
		}
	})
}

func TestCrewInTwoPlaces(t *testing.T) {
	one, two := sample.Emergency("1"), sample.Commercial("2")
	two.Trip.PickupTime, two.Trip.DropoffTime = "09:30", "10:00"
	r := check(t, staffed(t), one, two)
	finding(t, r["C-1"], "overlapping_trips", "stop", "same crew member")
	finding(t, r["C-2"], "overlapping_trips", "stop", "same crew member")

	// Two patients in one ambulance is allowed when both charts say so.
	one.Trip.PatientsOnBoard, one.Claim.Ambulance.PatientsOnBoard, two.Trip.PatientsOnBoard, two.Claim.Ambulance.PatientsOnBoard = 2, 2, 2, 2
	for id, r := range check(t, staffed(t), one, two) {
		if r.Decision != "clear" {
			t.Errorf("%s is %s: %v", id, r.Decision, bad(r.Findings))
		}
	}

	// Past midnight counts as the same time too.
	late, early := sample.Emergency("3"), sample.Commercial("4")
	late.Trip.PickupTime, late.Trip.DropoffTime = "23:50", "00:20"
	next := sample.Day.Add(1)
	early.Trip.DateOfService, early.Claim.DateOfService, early.Trip.Signature.SignedDate = next, next, next
	early.Trip.PickupTime, early.Trip.DropoffTime = "00:10", "00:40"
	finding(t, check(t, staffed(t), late, early)["C-4"], "overlapping_trips", "stop", "same crew member")
}

func TestCopiedSignatureImage(t *testing.T) {
	one, two := sample.Emergency("1"), sample.Discharge("2")
	one.Note.SignatureImage, two.Note.SignatureImage = "abc123", "abc123"
	finding(t, check(t, staffed(t), one, two)["C-2"], "signature", "stop", "exact copy")
}

func TestQuietChangesToTheChart(t *testing.T) {
	b := staffed(t)
	i := sample.Discharge("1")
	i.Trip.Necessity.Reason = ""
	finding(t, check(t, b, i)["C-1"], "medical_necessity", "stop", "does not say why")

	// Filling in the reason later, without saying so, is what an auditor calls a red flag.
	i.Trip.Necessity.Reason = "new hip replacement, must stay flat"
	finding(t, check(t, b, i)["C-1"], "chart_changes", "stop", "necessity")

	b = staffed(t)
	before := i
	before.Trip.Necessity.Reason = ""
	check(t, b, before)
	i.Note.Changes = []engine.ChartChange{{Field: "necessity", Author: "T. Lindqvist", Date: sample.Day.Add(2), Labelled: sample.Yes(), Reason: "Left the reason out."}}
	r := check(t, b, i)["C-1"]
	finding(t, r, "chart_changes", "review", "T. Lindqvist changed the chart")
	if r.Decision != "review" {
		t.Errorf("a labelled late entry should go to a person, and it is %s", r.Decision)
	}

	// A certification that arrives later is not a change to the chart.
	b = staffed(t)
	late := sample.Discharge("2")
	pcs := late.Trip.PCS
	late.Trip.PCS = nil
	check(t, b, late)
	late.Trip.PCS = pcs
	if r := check(t, b, late)["C-2"]; r.Decision != "clear" {
		t.Errorf("a late certification should be welcome: %v", bad(r.Findings))
	}
}

func TestCrewExcludedAfterTheCheck(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	check(t, b, i)
	s := sample.Staff()
	s.Staff[1].LastName, s.Staff[1].FirstName, s.Staff[1].BirthDate = "Quillfeather", "Ambrose", "1971-03-04"
	must[engine.StaffOut](t)(b.StaffLoad(s))
	if r := send(t, b, i)["C-1"]; r.MayGo {
		t.Error("the crew member's record changed and was never screened, but the claim went")
	}
	screen(t, b, sample.ListDate, sample.AsOf)
	if r := send(t, b, i)["C-1"]; r.MayGo || !strings.Contains(strings.Join(r.Why, " "), "may be on the exclusion list") {
		t.Errorf("a possible match should hold the claim: %+v", r)
	}
}

func TestInputThatCouldBeReadTwoWays(t *testing.T) {
	b := ready(t)
	for want, change := range map[string]func(*engine.CheckIn){
		"given twice":        func(in *engine.CheckIn) { in.Claims = append(in.Claims, in.Claims[0]) },
		"not in agencies":    func(in *engine.CheckIn) { in.Claims[0].AgencyID = "NONE" },
		"payer kind":         func(in *engine.CheckIn) { in.Claims[0].Payer.Kind = "martian" },
		"no claims":          func(in *engine.CheckIn) { in.Claims = nil },
		"no date_of_service": func(in *engine.CheckIn) { in.Trips[0].DateOfService = "" },
		"not in trips":       func(in *engine.CheckIn) { in.ChartNotes[0].TripID = "T-9" },
	} {
		in := sample.Input(sample.Emergency("1"))
		change(&in)
		_, err := b.Check(in)
		refused(t, err, want)
	}
	var in engine.CheckIn
	refused(t, engine.Read(strings.NewReader(`{"claimz": []}`), &in), "claimz")
	refused(t, engine.Read(strings.NewReader(`{"as_of": "2026-02-30"}`), &in), "not a real date")
	refused(t, engine.Read(strings.NewReader(`{"claims": [{"total_cents": 10.5}]}`), &in), "could not be read")
	refused(t, engine.Read(strings.NewReader(`{} {}`), &in), "more than one")
}

// Someone checks a sent claim again with a nicer chart. What was billed must not
// be replaced by it, here or in an audit packet.
func TestWhatWasSentIsNeverReplaced(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	i.Trip.Necessity.Reason = "chest pain and needs a heart monitor"
	check(t, b, i)
	send(t, b, i)
	nicer := i
	nicer.Trip.Necessity.Reason = "crushing chest pain, near collapse, needs a heart monitor"
	check(t, b, nicer)
	if got := must[engine.ClaimShowOut](t)(b.ClaimShow(ref("C-1"))); got.Trip.Necessity.Reason != i.Trip.Necessity.Reason || got.SentOn == "" {
		t.Errorf("the record now shows %q, which is not what was billed", got.Trip.Necessity.Reason)
	}
	v := must[engine.CaseView](t)(b.LetterAdd(letter("C-1")))
	if !strings.Contains(strings.Join(v.Problems, " "), "changed") {
		t.Errorf("the case should point out the later chart: %v", v.Problems)
	}
}

func TestAClaimMadeAgainUnderAnotherNumber(t *testing.T) {
	b := staffed(t)
	first, again := sample.Emergency("1"), sample.Emergency("1")
	again.Claim.ClaimID = "C-1-B"
	if r := check(t, b, first)["C-1"]; r.Decision != "clear" {
		t.Fatalf("the first claim should be clear: %v", bad(r.Findings))
	}
	finding(t, check(t, b, again)["C-1-B"], "duplicate", "stop", "waiting to go")
	in := sample.Input(again)
	in.Dropped = []engine.ClaimRef{ref("C-1"), ref("C-nobody")}
	if r := must[engine.CheckOut](t)(b.Check(in)).Results[0]; r.Decision != "clear" {
		t.Fatalf("the first number was given up: %v", bad(r.Findings))
	}
	out := must[engine.SendOut](t)(b.Send(engine.SendIn{AsOf: in.AsOf, Claims: []engine.Claim{first.Claim, again.Claim}}))
	if out.Results[0].MayGo || !strings.Contains(out.Results[0].Why[0], "given up") {
		t.Errorf("a claim that was given up may not go: %+v", out.Results[0])
	}
	if !out.Results[1].MayGo {
		t.Errorf("its second number should go: %v", out.Results[1].Why)
	}
	in.Claims[0].ClaimID, in.Dropped = "C-1-C", []engine.ClaimRef{ref("C-1-B")}
	if r := must[engine.CheckOut](t)(b.Check(in)).Results[0]; r.Decision != "stop" {
		t.Errorf("a claim that went out was dropped: %v", r.Decision)
	}
	if r := check(t, b, first)["C-1"]; r.Decision != "stop" { // checked again, it is a copy of the one that went
		t.Errorf("the first number came back to life: %v", r.Decision)
	}
}

// The gate said yes, and then no file was made. The claim must be able to go
// later, and the log must keep what happened.
func TestAClaimThatNeverLeft(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	check(t, b, i)
	send(t, b, i)
	finding(t, check(t, b, i)["C-1"], "duplicate", "stop", "already sent")
	in := sample.Input(i)
	in.NeverLeft = []engine.Stayed{{ClaimRef: ref("C-1")}}
	if _, err := b.Check(in); err == nil {
		t.Error("a claim came back without a reason")
	}
	in.NeverLeft[0].Why = "The claims rules held it before the file was made"
	if r := must[engine.CheckOut](t)(b.Check(in)).Results[0]; r.Decision != "clear" {
		t.Fatalf("it never left, so it may go: %v", bad(r.Findings))
	}
	if got := must[engine.ClaimShowOut](t)(b.ClaimShow(ref("C-1"))); got.SentOn != "" {
		t.Errorf("still marked as sent on %s", got.SentOn)
	}
	send(t, b, i)
	if _, err := b.Finish(engine.FinishIn{Claims: []engine.FinishClaim{{ClaimRef: ref("C-1"), FinishedDate: in.AsOf, Outcome: "paid", PaidCents: 100}}}); err != nil {
		t.Fatal(err)
	}
	if r := must[engine.CheckOut](t)(b.Check(in)).Results[0]; r.Decision != "stop" {
		t.Errorf("a payer decided this claim, so it did leave: %v", r.Decision)
	}
}
