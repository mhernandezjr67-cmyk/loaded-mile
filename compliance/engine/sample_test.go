package engine_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

// finished files n old claims and marks them paid on one day.
func finished(t *testing.T, b *engine.Book, prefix string, n int, on engine.Date) {
	t.Helper()
	var items []sample.Item
	var done []engine.FinishClaim
	for i := range n {
		it := sample.Emergency(fmt.Sprintf("%s%03d", prefix, i))
		it.Note.CodedBy = "nadia"
		items = append(items, it)
		done = append(done, engine.FinishClaim{ClaimRef: ref(it.Claim.ClaimID), FinishedDate: on, Outcome: "paid", PaidCents: 100000})
	}
	must[engine.HistoryOut](t)(b.HistoryLoad(sample.Input(items...)))
	must[engine.FinishOut](t)(b.Finish(engine.FinishIn{Claims: done}))
}

func draw(t *testing.T, b *engine.Book, month string) engine.SampleOut {
	t.Helper()
	return must[engine.SampleOut](t)(b.Sample(engine.SampleIn{AsOf: "2027-06-01", AgencyID: agency, Month: month}))
}

func TestSampleIsRandomAndCanBeProved(t *testing.T) {
	b := staffed(t)
	finished(t, b, "A", 200, "2027-01-15")
	_, err := b.Sample(engine.SampleIn{AsOf: "2027-01-20", AgencyID: agency, Month: "2027-01"})
	refused(t, err, "not over yet")
	s := draw(t, b, "2027-01")
	if len(s.Claims) != 30 || s.Pool != 200 {
		t.Fatalf("30 of 200 should be drawn: %d of %d", len(s.Claims), s.Pool)
	}
	if again := draw(t, b, "2027-01"); !slices.Equal(again.Claims, s.Claims) || again.SampleID != s.SampleID {
		t.Error("asking again drew a different sample")
	}

	// Anyone with the seed can repeat the draw: sort by SHA-256 of "seed|claim_id".
	hash := func(id string) string { h := sha256.Sum256([]byte(s.Seed + "|" + id)); return hex.EncodeToString(h[:]) }
	var pool []string
	for i := range 200 {
		pool = append(pool, fmt.Sprintf("C-A%03d", i))
	}
	slices.SortFunc(pool, func(x, y string) int { return map[bool]int{true: -1, false: 1}[hash(x) < hash(y)] })
	if !slices.Equal(pool[:30], s.Claims) {
		t.Error("the sample cannot be repeated from its seed")
	}
	if other := func() []string {
		b := staffed(t)
		finished(t, b, "A", 200, "2027-01-15")
		return draw(t, b, "2027-01").Claims
	}(); slices.Equal(other, s.Claims) {
		t.Error("two separate draws picked the same 30 claims, so they are not random")
	}
}

func TestLateClaimsStillGetTheirChance(t *testing.T) {
	b := staffed(t)
	finished(t, b, "A", 5, "2027-01-15")
	draw(t, b, "2027-01")
	finished(t, b, "B", 4, "2027-01-28") // recorded after January was drawn
	finished(t, b, "C", 3, "2027-02-10")
	if s := draw(t, b, "2027-02"); s.Pool != 7 {
		t.Errorf("February should hold its 3 and the 4 late ones, and it holds %d", s.Pool)
	}
	_, err := b.Sample(engine.SampleIn{AsOf: "2027-06-01", AgencyID: agency, Month: "2027-03"})
	refused(t, err, "no claims were finished")
}

func TestReview(t *testing.T) {
	b := staffed(t)
	finished(t, b, "A", 40, "2027-01-15")
	s := draw(t, b, "2027-01")
	in := engine.ReviewIn{Signer: sample.Sign("ines"), AsOf: "2027-02-05", SampleID: s.SampleID, ClaimID: s.Claims[0]}

	wrong := in
	wrong.OverpaidCents = 5000
	_, err := b.ReviewClaim(wrong)
	refused(t, err, "list the error")
	wrong.Errors, wrong.OverpaidCents = []engine.ReviewError{{Kind: "level", Note: "BLS care."}}, 100001
	_, err = b.ReviewClaim(wrong)
	refused(t, err, "between 0 and")
	wrong.ClaimID = "C-ZZZ"
	_, err = b.ReviewClaim(wrong)
	refused(t, err, "not in sample")

	in.Errors, in.OverpaidCents = []engine.ReviewError{{Kind: "level", Note: "BLS care billed as ALS."}}, 60000
	out := must[engine.SampleOut](t)(b.ReviewClaim(in))
	if out.Errors != 1 || out.MoneyPercent != 60 || !out.LookWider || out.Reviews[0].OverpaymentID == "" {
		t.Errorf("after one bad claim: %+v", out)
	}
	op := must[engine.OverpaymentsOut](t)(b.Overpayments(engine.OverpaymentsIn{AsOf: "2027-02-05"})).Overpayments[0]
	if op.Status != "owed" || op.IdentifiedOn != "2027-02-05" || op.Clock.DueDate != "2027-04-06" || op.PayerKind != "medicare" {
		t.Errorf("the reviewer found it, so the 60 days start that day: %+v", op)
	}
	_, err = b.ReviewClaim(in)
	refused(t, err, "already reviewed")

	for _, id := range s.Claims[1:] {
		in.ClaimID, in.Errors, in.OverpaidCents = id, nil, 0
		out = must[engine.SampleOut](t)(b.ReviewClaim(in))
	}
	if out.Reviewed != 30 || out.LookWider || out.ErrorPercent != 3.3 || out.MoneyPercent != 2 || out.RangeLow != 0.6 || out.RangeHigh != 16.7 {
		t.Errorf("one bad claim in 30: %+v", out)
	}
}

func TestNobodyReviewsTheirOwnWork(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	i.Note.CodedBy = "ines"
	must[engine.HistoryOut](t)(b.HistoryLoad(sample.Input(i)))
	must[engine.FinishOut](t)(b.Finish(engine.FinishIn{Claims: []engine.FinishClaim{{ClaimRef: ref("C-1"), FinishedDate: "2027-01-05", Outcome: "paid", PaidCents: 1}}}))
	s := draw(t, b, "2027-01")
	_, err := b.ReviewClaim(engine.ReviewIn{Signer: sample.Sign("ines"), SampleID: s.SampleID, ClaimID: "C-1"})
	refused(t, err, "someone else must review it")
}

func TestOnlySentClaimsFinish(t *testing.T) {
	b := staffed(t)
	check(t, b, sample.Emergency("1"))
	in := engine.FinishIn{Claims: []engine.FinishClaim{{ClaimRef: ref("C-1"), FinishedDate: "2027-01-05", Outcome: "paid", PaidCents: 1}}}
	_, err := b.Finish(in)
	refused(t, err, "never marked as sent")
	in.Claims[0].ClaimID = "C-9"
	_, err = b.Finish(in)
	refused(t, err, "not on file")
}

func TestAMonthNobodySampledStaysOnTheList(t *testing.T) {
	b := staffed(t)
	finished(t, b, "A", 3, "2027-01-15")
	finished(t, b, "B", 2, "2027-02-15")
	months := func() (out []string) {
		for _, d := range must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: "2027-05-02", AgencyID: agency})).Due {
			if d.Kind == "sample" && len(d.Ref) == 7 {
				out = append(out, d.Ref)
			}
		}
		return
	}
	if got := months(); !slices.Equal(got, []string{"2027-01", "2027-02"}) {
		t.Fatalf("months to draw: %v", got)
	}
	left := func(all bool) int {
		return len(must[engine.SamplesOut](t)(b.Samples(engine.SamplesIn{AgencyID: agency, All: all})).Samples)
	}
	if left(true) != 0 {
		t.Error("listing samples drew one")
	}
	jan := draw(t, b, "2027-01")
	if got := months(); !slices.Equal(got, []string{"2027-02"}) {
		t.Fatalf("after January: %v", got)
	}
	finished(t, b, "C", 1, "2027-01-20") // late, and January is drawn: it joins the next draw
	if got := months(); !slices.Equal(got, []string{"2027-02"}) {
		t.Fatalf("after a late claim: %v", got)
	}
	if feb := draw(t, b, "2027-02"); feb.Pool != 3 {
		t.Errorf("February should hold 2 claims and the late one: %d", feb.Pool)
	}
	if len(months()) != 0 || left(false) != 2 {
		t.Errorf("months %v, samples %d", months(), left(false))
	}
	for _, c := range jan.Claims {
		must[engine.SampleOut](t)(b.ReviewClaim(engine.ReviewIn{Signer: sample.Sign("ines"), AsOf: "2027-06-01", SampleID: jan.SampleID, ClaimID: c}))
	}
	if left(false) != 1 || left(true) != 2 {
		t.Errorf("a finished sample is still listed: %d of %d", left(false), left(true))
	}
}
