package engine_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

// Things that must not happen: one record spilling over onto another.

func TestAnAuditTouchesOnlyItsOwnClaims(t *testing.T) {
	b := audited(t)
	i := sample.Commercial("5")
	i.Note.Changes = []engine.ChartChange{{Field: "crew", Author: "J. Okafor", Date: sample.Day.Add(3), Labelled: sample.Yes(), Reason: "Fixed a name."}}
	finding(t, check(t, b, i)["C-5"], "chart_changes", "review", "J. Okafor changed the chart")

	in := sample.Input(sample.CrewSigned("1")) // the same claim ID at another agency
	in.Agencies[0].AgencyID, in.Trips[0].AgencyID, in.Claims[0].AgencyID, in.ChartNotes[0].AgencyID = "ELM", "ELM", "ELM", "ELM"
	in.ChartNotes[0].Changes = i.Note.Changes
	finding(t, must[engine.CheckOut](t)(b.Check(in)).Results[0], "chart_changes", "review", "J. Okafor changed the chart")

	must[engine.CaseView](t)(b.LetterClose(engine.LetterCloseIn{Signer: sample.Sign("sam"), CaseID: "AU-1", Outcome: "Nothing owed."}))
	if n := len(must[engine.LettersOut](t)(b.Letters(engine.LettersIn{})).Letters); n != 0 {
		t.Errorf("%d closed cases are still listed", n)
	}
	if n := len(must[engine.LettersOut](t)(b.Letters(engine.LettersIn{All: true})).Letters); n != 1 {
		t.Errorf("asking for all shows %d cases", n)
	}
	_, err := add(t, b, "C-1", "run_report", save(t, "r.txt", []byte("late")), nil)
	refused(t, err, "is closed")
}

func TestLetterMustMakeSense(t *testing.T) {
	b := staffed(t)
	for want, change := range map[string]func(*engine.LetterIn){
		"give agency_id":       func(in *engine.LetterIn) { in.AgencyName = "" },
		"agency_name, sender":  func(in *engine.LetterIn) { in.Sender.Name = "" },
		"is not known":         func(in *engine.LetterIn) { in.Sender.Kind = "neighbor" },
		"on or after":          func(in *engine.LetterIn) { in.Received = "2027-02-28" },
		"not in the future":    func(in *engine.LetterIn) { in.Received = "2027-03-06" },
		"before_payment or":    func(in *engine.LetterIn) { in.Stage = "whenever" },
		"list the claim_ids":   func(in *engine.LetterIn) { in.ClaimIDs = nil },
		"listed twice":         func(in *engine.LetterIn) { in.ClaimIDs = []string{"C-1", "C-1"} },
		"before the letter's":  func(in *engine.LetterIn) { in.PrintedDue = "2027-02-01" },
		"asks_for has \"tea\"": func(in *engine.LetterIn) { in.AsksFor = []string{"tea"} },
	} {
		in := letter("C-1")
		change(&in)
		_, err := b.LetterAdd(in)
		refused(t, err, want)
	}
	in := letter("C-1", "C-2")
	in.AsksFor, in.PrintedDue = []string{"remittance"}, "2027-04-15" // the printed date is the 45th day
	v := must[engine.CaseView](t)(b.LetterAdd(in))
	if v.DueWhy != "the date printed on the letter" {
		t.Errorf("both dates agree, so nothing more needs saying: %q", v.DueWhy)
	}
	if all := strings.Join(v.Missing, "\n"); !strings.Contains(all, "C-1: the claim and its chart are not on file here.") || !strings.Contains(all, "C-2: Payer's remittance. The letter asks for it.") {
		t.Errorf("missing: %s", all)
	}
	for _, in := range []engine.LetterExtendIn{{Due: "2027-05-01"}, {Due: "2027-02-01", Proof: "a call"}} {
		in.Signer, in.CaseID = sample.Sign("sam"), "AU-1"
		_, err := b.LetterExtend(in)
		refused(t, err, "who gave it")
	}
}

func TestNeedsFollowTheClaim(t *testing.T) {
	b := staffed(t)
	i := sample.Discharge("1")
	i.Trip.DateOfService, i.Claim.DateOfService, i.Trip.Signature.SignedDate = "2026-12-01", "2026-12-01", "2026-12-01"
	i.Trip.PCS, i.Trip.PCSAttempts = nil, []engine.PCSAttempt{{Date: "2026-12-05", To: "Dr. Vance", Proof: "signed_return_receipt"}}
	free := sample.Discharge("2")
	free.Trip.PCS, free.Trip.Patient.UnderPhysicianCare = nil, sample.No()
	free.Trip.PickupTime, free.Trip.DropoffTime = "17:00", "17:30"
	check(t, b, i, free)
	kinds := map[string][]string{}
	for _, n := range must[engine.CaseView](t)(b.LetterAdd(letter("C-1", "C-2"))).Needs {
		kinds[n.ClaimID] = append(kinds[n.ClaimID], n.Kind)
	}
	if !slices.Contains(kinds["C-1"], "certification_attempts") || slices.Contains(kinds["C-1"], "physician_certification") || slices.Contains(kinds["C-1"], "dispatch_record") {
		t.Errorf("a trip with proof of asking needs %v", kinds["C-1"])
	}
	if slices.Contains(kinds["C-2"], "certification_attempts") {
		t.Errorf("a patient under no physician's care needs %v", kinds["C-2"])
	}
}

// What is in hand counts for its own claim only.
func TestARecordCountsForItsOwnClaim(t *testing.T) {
	b := audited(t)
	v := must[engine.CaseView](t)(add(t, b, "C-1", "run_report", save(t, "r.txt", []byte("one")), func(in *engine.RecordIn) { in.MadeOn = "2027-03-01" }))
	all := strings.Join(v.Missing, "\n")
	if strings.Contains(all, "C-1: Run report") || !strings.Contains(all, "C-2: Run report") {
		t.Errorf("missing: %s", all)
	}
	if len(v.Problems) != 0 {
		t.Errorf("a record made on the day of the letter is not late: %v", v.Problems)
	}
	must[engine.CaseView](t)(add(t, b, "C-1", "mileage_record", save(t, "m.txt", []byte("two")), nil))
	path := filepath.Join(t.TempDir(), "p.pdf")
	p := must[engine.PacketOut](t)(b.MakePacket(engine.PacketIn{AsOf: "2027-03-10", CaseID: "AU-1", SaveTo: path}))
	approve(t, b, "sam", p.ApprovalID)
	sent := engine.PacketSentIn{Signer: sample.Sign("sam"), AsOf: "2027-03-10", CaseID: "AU-1", Method: "portal", Proof: "receipt 3"}
	early := sent
	early.SentOn = "2027-03-09"
	_, err := b.PacketSent(early)
	refused(t, err, "from the day it was made")
	must[engine.CaseView](t)(b.PacketSent(sent)) // the same day is fine
	for id, want := range map[string]string{"C-1": "claim as billed, run report, mileage record", "C-2": "claim as billed"} {
		d := must[engine.DisclosuresOut](t)(b.Disclosures(engine.DisclosuresIn{AsOf: "2033-03-10", AgencyID: agency, ClaimID: id})).Disclosures
		if len(d) != 1 || d[0].What != want {
			t.Errorf("%s: %+v", id, d)
		}
		if d := must[engine.DisclosuresOut](t)(b.Disclosures(engine.DisclosuresIn{AsOf: "2033-03-11", AgencyID: agency, ClaimID: id})).Disclosures; len(d) != 0 {
			t.Errorf("%s: the list covers six years, and this is older: %+v", id, d)
		}
	}
	if d := must[engine.DisclosuresOut](t)(b.Disclosures(engine.DisclosuresIn{AgencyID: agency})).Disclosures; len(d) != 2 {
		t.Errorf("the agency sent 2 and the list has %d", len(d))
	}
}

// Asking about one refund must not cancel the approval of another.
func TestApprovalsDoNotCancelEachOther(t *testing.T) {
	b := staffed(t)
	ids := []string{}
	for range 2 {
		id := owe(t, b, "medicare").OverpaymentID
		v := step(t, b, id, "draft_refund", day(3), func(in *engine.OverpaymentStepIn) { in.Method = "check" })
		ids = append(ids, v.ApprovalID)
	}
	for _, id := range ids {
		if a := approve(t, b, "sam", id); a.Status != "approved" || len(a.Acknowledge) != 0 {
			t.Errorf("%+v", a)
		}
	}
	for _, a := range must[engine.ApprovalsOut](t)(b.Approvals(engine.ApprovalsIn{All: true})).Approvals {
		if a.Status != "approved" {
			t.Errorf("%s is %s", a.ApprovalID, a.Status)
		}
	}
	id := owe(t, b, "commercial").OverpaymentID
	v := step(t, b, id, "draft_refund", day(3), func(in *engine.OverpaymentStepIn) { in.Method = "check" })
	if a := must[engine.ApprovalsOut](t)(b.Approvals(engine.ApprovalsIn{})).Approvals; len(a) != 1 || a[0].ApprovalID != v.ApprovalID || len(a[0].Acknowledge) != 1 {
		t.Errorf("a private plan's rules were not confirmed, and the person should be told: %+v", a)
	}
	due := must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: day(4), AgencyID: agency})).Due
	if !slices.ContainsFunc(due, func(d engine.Due) bool { return d.Kind == "approval" && d.Ref == v.ApprovalID }) {
		t.Errorf("the waiting approval is not on today's list: %+v", due)
	}
	if other := must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: day(4), AgencyID: "ELM"})).Due; len(other) != 0 {
		t.Errorf("another agency's list shows this one's work: %+v", other)
	}
}

func TestOverpaymentStepsMustMakeSense(t *testing.T) {
	b := staffed(t)
	_, err := b.OverpaymentOpen(engine.OverpaymentOpenIn{AgencyID: agency, PayerKind: "medicare", FoundBy: "x"})
	refused(t, err, "found_by and cause")
	zero := int64(0)
	_, err = b.OverpaymentOpen(engine.OverpaymentOpenIn{AgencyID: agency, PayerKind: "medicare", FoundBy: "x", Cause: "y", AmountCents: &zero})
	refused(t, err, "more than zero")

	id := owe(t, b, "medicare").OverpaymentID
	for want, c := range map[string]struct {
		step   string
		change func(*engine.OverpaymentStepIn)
	}{
		"say what happened":     {"investigation_start", func(in *engine.OverpaymentStepIn) { in.What = " " }},
		"to today":              {"investigation_start", func(in *engine.OverpaymentStepIn) { in.On = day(9) }},
		"from the day":          {"investigation_start", func(in *engine.OverpaymentStepIn) { in.On = day(-1) }},
		"is not known":          {"dance", nil},
		"no open investigation": {"investigation_step", nil},
		"no open pause":         {"pause_end", func(in *engine.OverpaymentStepIn) { in.PauseKind = "oig_self_disclosure" }},
		"equal the claims": {"draft_refund", func(in *engine.OverpaymentStepIn) {
			total(500)(in)
			in.Claims = []engine.OwedClaim{{ClaimID: "C-1", AmountCents: 400}}
		}},
		"amount_cents above":     {"draft_refund", func(in *engine.OverpaymentStepIn) { in.Claims = []engine.OwedClaim{{ClaimID: "C-1"}} }},
		"how the amount was":     {"draft_refund", func(in *engine.OverpaymentStepIn) { total(500)(in); in.HowCounted = "" }},
		"there is no overpaymen": {"owed", func(in *engine.OverpaymentStepIn) { in.OverpaymentID = "OP-99" }},
	} {
		_, err := tryStep(b, id, c.step, day(5), c.change)
		refused(t, err, want)
	}
	step(t, b, id, "investigation_start", day(5), nil)
	step(t, b, id, "investigation_step", day(5), nil) // two steps in one day are fine
	_, err = tryStep(b, id, "investigation_start", day(6), nil)
	refused(t, err, "start one investigation")

	// Ending one kind of pause leaves the other running.
	kind := func(k string) func(*engine.OverpaymentStepIn) {
		return func(in *engine.OverpaymentStepIn) { in.PauseKind = k }
	}
	step(t, b, id, "pause_start", day(6), kind("oig_self_disclosure"))
	step(t, b, id, "pause_start", day(7), kind("extended_repayment_request"))
	if c := step(t, b, id, "pause_end", day(8), kind("extended_repayment_request")).Clock; !c.Paused || c.DueDate != "" {
		t.Errorf("OIG still has it, so the clock is still stopped: %+v", c)
	}
}

func TestPaidDateComesFromTheClaim(t *testing.T) {
	b := staffed(t)
	finished(t, b, "A", 1, "2027-01-15")
	v := must[engine.OverpaymentView](t)(b.OverpaymentOpen(engine.OverpaymentOpenIn{AsOf: "2027-02-01", AgencyID: agency, ClaimID: "C-A000", FoundBy: "a biller", Cause: "Paid twice"}))
	if v.PaidOn != "2027-01-15" || v.PayerKind != "medicare" || v.PayerName != "Medicare Part B" || v.TripID != "T-A000" {
		t.Errorf("the claim on file should fill these in: %+v", v)
	}
}

func TestSamplesStayInsideOneAgency(t *testing.T) {
	b := staffed(t)
	finished(t, b, "A", 3, "2027-01-15")
	in := sample.Input(sample.Emergency("E1"))
	in.Agencies[0].AgencyID, in.Trips[0].AgencyID, in.Claims[0].AgencyID, in.ChartNotes[0].AgencyID = "ELM", "ELM", "ELM", "ELM"
	must[engine.HistoryOut](t)(b.HistoryLoad(in))
	must[engine.FinishOut](t)(b.Finish(engine.FinishIn{Claims: []engine.FinishClaim{{ClaimRef: engine.ClaimRef{AgencyID: "ELM", ClaimID: "C-E1"}, FinishedDate: "2027-01-15", Outcome: "paid", PaidCents: 5}}}))
	s := draw(t, b, "2027-01")
	if s.Pool != 3 || slices.Contains(s.Claims, "C-E1") {
		t.Errorf("another agency's claim was drawn: %+v", s.Claims)
	}
	_, err := b.Sample(engine.SampleIn{Month: "2027-01"})
	refused(t, err, "give agency_id")
	due := must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: "2027-02-02"})).Due
	if !slices.ContainsFunc(due, func(d engine.Due) bool { return d.Kind == "sample" && d.AgencyID == "ELM" && d.Ref == "2027-01" }) ||
		!slices.ContainsFunc(due, func(d engine.Due) bool { return d.Ref == s.SampleID && strings.Contains(d.What, "3 sampled claims") }) {
		t.Errorf("one sample to draw and one to review should be listed: %+v", due)
	}
	in2 := engine.ReviewIn{Signer: sample.Sign("ines"), SampleID: s.SampleID, ClaimID: s.Claims[0], Errors: []engine.ReviewError{{Kind: "vibes", Note: "bad"}}}
	_, err = b.ReviewClaim(in2)
	refused(t, err, "a note and a kind")
	in2.Errors[0] = engine.ReviewError{Kind: "level"}
	_, err = b.ReviewClaim(in2)
	refused(t, err, "a note and a kind")
}

func TestReleaserMayNotReviewTheClaim(t *testing.T) {
	b := staffed(t)
	p := sample.People()
	p.Signer, p.People = sample.Sign("maria"), []engine.PersonIn{{PersonID: "ines", Name: "Ines Obando", May: []string{"samples", "claims"}}}
	must[engine.PeopleOut](t)(b.PeopleSet(p))
	i := sample.Discharge("1")
	i.Note.Narrative = "Patient walked to the stretcher."
	other := sample.Emergency("2")
	check(t, b, i, other)
	must[engine.ReleaseOut](t)(b.Release(engine.ReleaseIn{Signer: sample.Sign("ines"), ClaimRef: ref("C-1"), Reason: "Two people carried his weight."}))
	send(t, b, i, other)
	must[engine.FinishOut](t)(b.Finish(engine.FinishIn{Claims: []engine.FinishClaim{{ClaimRef: ref("C-1"), FinishedDate: "2027-01-05", Outcome: "paid", PaidCents: 9}, {ClaimRef: ref("C-2"), FinishedDate: "2027-01-05", Outcome: "paid", PaidCents: 9}}}))
	s := draw(t, b, "2027-01")
	_, err := b.ReviewClaim(engine.ReviewIn{Signer: sample.Sign("ines"), SampleID: s.SampleID, ClaimID: "C-1"})
	refused(t, err, "someone else must review it")
	must[engine.SampleOut](t)(b.ReviewClaim(engine.ReviewIn{Signer: sample.Sign("ines"), SampleID: s.SampleID, ClaimID: "C-2"}))
}

func TestCopiesAreFoundByNameOrByNumber(t *testing.T) {
	first := sample.Emergency("1")
	for name, change := range map[string]func(*sample.Item){
		"another member number": func(i *sample.Item) { i.Trip.Payers[0].MemberID, i.Claim.Payer.MemberID = "0Z99", "0Z99" },
		"another name":          func(i *sample.Item) { i.Trip.Patient.FirstName, i.Claim.Patient.FirstName = "Dalton", "Dalton" },
	} {
		twin := sample.Emergency("2")
		change(&twin)
		r := check(t, staffed(t), first, twin)["C-2"]
		if !strings.Contains(strings.Join(bad(r.Findings), " "), "same patient on board at the same time") {
			t.Errorf("%s hid the copy: %v", name, bad(r.Findings))
		}
	}

	// A claim that was stopped and never sent does not block its replacement.
	b := staffed(t)
	broken := first
	broken.Claim.TotalCents++
	check(t, b, broken)
	fixed := first
	fixed.Claim.ClaimID = "C-1B"
	if r := check(t, b, fixed)["C-1B"]; r.Decision != "clear" {
		t.Errorf("the fixed claim is %s: %v", r.Decision, bad(r.Findings))
	}

	// The same patient on another day is not a copy.
	in := sample.Input(first)
	in.History = []engine.PriorClaim{{ClaimID: "OLD", AgencyID: agency, TripID: "T-0", MemberID: first.Claim.Payer.MemberID, DateOfService: sample.Day.Add(-1), HCPCS: "A0427", RouteModifier: "RH", Status: "accepted"}}
	if r := must[engine.CheckOut](t)(ready(t).Check(in)).Results[0]; r.Decision != "clear" {
		t.Errorf("yesterday's trip was taken for a copy: %v", bad(r.Findings))
	}
	in.History[0].DateOfService = sample.Day
	finding(t, must[engine.CheckOut](t)(ready(t).Check(in)).Results[0], "duplicate", "stop", "T-0")
}

func TestNewStaffListKeepsOldSearches(t *testing.T) {
	b := staffed(t)
	s := sample.Staff()
	s.Staff = append(s.Staff, engine.Staff{StaffID: "S9", LastName: "Newhire", FirstName: "Kit"})
	must[engine.StaffOut](t)(b.StaffLoad(s))
	if r := check(t, b, sample.Emergency("1"))["C-1"]; r.Decision != "clear" {
		t.Errorf("adding one person lost everyone's search: %v", bad(r.Findings))
	}
	due := must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: sample.AsOf})).Due
	if !slices.ContainsFunc(due, func(d engine.Due) bool { return d.Kind == "screening" && strings.Contains(d.What, "never checked") }) {
		t.Errorf("the new person still needs a search: %+v", due)
	}
	for _, x := range []engine.Staff{{LastName: "A", FirstName: "B"}, {StaffID: "S1", LastName: "A", FirstName: "B"}, {StaffID: "S8", LastName: "A"}} {
		_, err := b.StaffLoad(engine.StaffIn{AgencyID: agency, Staff: append(sample.Staff().Staff, x)})
		if err == nil {
			t.Errorf("this staff record was taken: %+v", x)
		}
	}
}

func TestBillsMustMakeSense(t *testing.T) {
	b := empty(t)
	trip, good := goodBill()
	for name, change := range map[string]func(*engine.PatientBill){
		"no bill_id":       func(p *engine.PatientBill) { p.BillID = "" },
		"no date":          func(p *engine.PatientBill) { p.BillDate = "" },
		"unknown payer":    func(p *engine.PatientBill) { p.Coverage[0].Kind = "martian" },
		"unknown decision": func(p *engine.PatientBill) { p.Coverage[0].Decision = "maybe" },
		"no denial cause":  func(p *engine.PatientBill) { p.Coverage[0].Decision = "denied" },
	} {
		p := good
		p.Coverage = slices.Clone(good.Coverage)
		change(&p)
		if _, err := b.BillCheck(engine.BillCheckIn{Trips: []engine.Trip{trip}, Bills: []engine.PatientBill{p}}); err == nil {
			t.Errorf("%s: it was taken", name)
		}
	}
	_, err := b.BillCheck(engine.BillCheckIn{Trips: []engine.Trip{trip}, Bills: []engine.PatientBill{good, good}})
	refused(t, err, "its own bill_id")

	// Medicare that was not active that day sets no limit, so its law is not cited.
	p := good
	p.Coverage = []engine.CoverageFact{{Kind: "medicare", Decision: "denied", DenialCause: "not_active"}, {Kind: "commercial", Decision: "paid", PatientOwesCents: 9000}}
	r := must[engine.BillCheckOut](t)(b.BillCheck(engine.BillCheckIn{AsOf: "2027-02-01", Trips: []engine.Trip{trip}, Bills: []engine.PatientBill{p}})).Results[0]
	i := slices.IndexFunc(r.Findings, func(f engine.Finding) bool { return f.Check == "patient_owes" })
	if r.Decision != "clear" || slices.Contains(r.Findings[i].Sources, "assignment") || !slices.Contains(r.Findings[i].Unverified, "U-balance-bill") {
		t.Errorf("%+v", r)
	}
}

func TestExcludedOnTheFirstDay(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	check(t, b, i)
	send(t, b, i)
	for excluded, want := range map[string]int{"20261214": 1, "20261215": 0} {
		m := must[engine.ScreenOut](t)(b.Screen(engine.ScreenIn{AsOf: "2027-01-12", Path: list(t, row("OKAFOR", "JONAH", "", "", "19880402", excluded, "00000000")), ListDate: "2027-01-08"})).Results[0].Matches[0]
		out := must[engine.ScreenAnswerOut](t)(b.ScreenAnswer(engine.ScreenAnswerIn{Signer: sample.Sign("ines"), AsOf: "2027-01-12", AgencyID: agency, StaffID: "S1", Row: m.Row, Answer: "same_person", Proof: "Online search."}))
		if len(out.Claims) != want {
			t.Errorf("excluded from %s: %v should be %d claims", excluded, out.Claims, want)
		}
	}
}

func TestSampleLimits(t *testing.T) {
	b := staffed(t)
	finished(t, b, "A", 1, "2027-01-15")
	s := draw(t, b, "2027-01")
	in := engine.ReviewIn{Signer: sample.Sign("ines"), SampleID: s.SampleID, ClaimID: "C-A000", Errors: []engine.ReviewError{{Kind: "mileage", Note: "A mile over."}}, OverpaidCents: 5000}
	if out := must[engine.SampleOut](t)(b.ReviewClaim(in)); !out.LookWider || out.MoneyPercent != 5 || !strings.Contains(out.Words, "Every claim that month was read") {
		t.Errorf("exactly 5%% is at the limit: %+v", out)
	}
}

// Checking a sent claim again marks it stopped. It is still out there, so a copy
// under a new number must still be caught.
func TestSentClaimStillCountsAfterAnotherCheck(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	check(t, b, i)
	send(t, b, i)
	check(t, b, i)
	i.Claim.ClaimID = "C-1B"
	finding(t, check(t, b, i)["C-1B"], "duplicate", "stop", "already sent")
}

func TestOnlySentClaimsMakeAPattern(t *testing.T) {
	b := staffed(t)
	one, two := sample.Emergency("1"), sample.Dialysis("2")
	check(t, b, one, two)
	send(t, b, one)
	if p := pattern(t, b, agency, "2026-12"); p.Trips != 1 {
		t.Errorf("one claim was sent, and %d were measured", p.Trips)
	}
}

func TestManagerCanResetAPassphrase(t *testing.T) {
	b := staffed(t)
	in := engine.PeopleSetIn{Signer: sample.Sign("maria"), People: []engine.PersonIn{{PersonID: "sam", Name: "Sam Whitlock", May: []string{"refunds"}, Passphrase: "twelve chars"}}}
	must[engine.PeopleOut](t)(b.PeopleSet(in))
	_, err := b.PassphraseChange(engine.PassphraseIn{Signer: sample.Sign("sam"), New: "a brand new one"})
	refused(t, err, "is wrong")
	must[engine.PersonView](t)(b.PassphraseChange(engine.PassphraseIn{Signer: engine.Signer{By: "sam", Passphrase: "twelve chars"}, New: "a brand new one"}))
}

func TestWhatIsUrgent(t *testing.T) {
	b := staffed(t)
	must[engine.CaseView](t)(b.LetterAdd(letter("C-1"))) // due in 41 days
	in := letter("C-2")
	in.Sender.Kind = "plan"
	must[engine.CaseView](t)(b.LetterAdd(in)) // no due date
	owe(t, b, "medicare")
	must[engine.OverpaymentView](t)(b.OverpaymentOpen(engine.OverpaymentOpenIn{AsOf: day(0), AgencyID: agency, PayerKind: "medicare", PayerName: "Medicare", FoundBy: "a biller", Cause: "Looks high"}))
	got := map[string]bool{}
	for _, d := range must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: day(10)})).Due {
		got[d.Ref] = d.Urgent
	}
	if got["AU-1"] || !got["AU-2"] || got["OP-1"] || !got["OP-2"] {
		t.Errorf("urgent means close, or that nobody knows the date yet: %v", got)
	}
	if v := must[engine.LettersOut](t)(b.Letters(engine.LettersIn{CaseID: "AU-2"})).Letters; len(v) != 1 || v[0].CaseID != "AU-2" {
		t.Errorf("asking for one case gave %d", len(v))
	}
}
