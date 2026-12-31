package flow

import (
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
)

func paperOne(t *testing.T, w *world, trip string, notReceived bool) (*engine.Claim, string) {
	t.Helper()
	got, no := w.Paper(sample.Batch(), []string{claimID(trip)}, notReceived)
	if len(got)+len(no) != 1 {
		t.Fatalf("one claim gave %d and %d", len(got), len(no))
	}
	if len(got) == 1 {
		return got[0], ""
	}
	return nil, no[0].Reason
}

func refuses(t *testing.T, why, part string) {
	t.Helper()
	if !strings.Contains(why, part) {
		t.Errorf("the reason is %q, want %q in it", why, part)
	}
}

// A mailed claim is never sent again by itself, and never mailed twice by mistake.
func TestMailedOnce(t *testing.T) {
	w := start(t)
	c, why := paperOne(t, w, "2001", false)
	if c == nil {
		t.Fatal(why)
	}
	if len(w.Store.Claims) != 0 {
		t.Error("printing alone wrote something down")
	}
	if err := w.Mailed(c, " ", false); err == nil {
		t.Error("nobody mailed it")
	}
	if err := w.Mailed(&engine.Claim{ClaimID: "X"}, "Pat", false); err == nil {
		t.Error("took an empty claim")
	}
	if err := w.Mailed(c, "Pat Example", false); err != nil {
		t.Fatal(err)
	}
	w.want("2001", Mailed, "", 1)
	if a := w.rec("2001").last(); a.ApprovedBy != "Pat Example" || a.FileName != "" || a.Claim.TotalCents != c.TotalCents {
		t.Errorf("%+v", a)
	}
	for _, f := range w.send(sample.Batch()).Files {
		for _, x := range f.Claims {
			if x.ClaimID == c.ClaimID {
				t.Error("sent by wire after it was mailed")
			}
		}
	}
	w.poll(sample.Batch())
	w.want("2001", Mailed, "", 1)
	if err := w.Mailed(c, "Pat Example", false); err == nil {
		t.Error("mailed twice")
	}
	_, why = paperOne(t, w, "2001", false)
	refuses(t, why, "it was mailed on")
	if _, err := w.Release(sample.Batch(), c.ClaimID, true); err == nil {
		t.Error("released a mailed claim to the clearinghouse")
	}
	if c, why = paperOne(t, w, "2001", true); c == nil {
		t.Fatal(why)
	}
	if err := w.Mailed(c, "Pat Example", true); err != nil {
		t.Fatal(err)
	}
	w.want("2001", Mailed, "", 2)
	if n := w.Summary().Counts[Mailed]; n != 1 {
		t.Errorf("%d mailed", n)
	}
}

func TestPaperAfterTheWire(t *testing.T) {
	w := start(t)
	good := w.Box
	w.Box = &losingBox{Mailbox: good}
	w.send(sample.Batch())
	_, why := paperOne(t, w, "2001", false)
	refuses(t, why, "has no answer yet")
	_, why = paperOne(t, w, "2001", true)
	refuses(t, why, "less than a day ago")
	w.clock = w.clock.Add(25 * time.Hour)
	c, why := paperOne(t, w, "2001", true)
	if c == nil {
		t.Fatal(why)
	}
	if err := w.Mailed(c, "Pat", true); err != nil {
		t.Fatal(err)
	}
	w.want("2001", Mailed, "", 2)

	w = start(t)
	w.house.Members = sample.Members() // the payer refuses 2002
	w.send(sample.Batch())
	w.poll(sample.Batch())
	w.want("2001", PayerTook, "", 1)
	for _, lost := range []bool{false, true} {
		_, why = paperOne(t, w, "2001", lost)
		refuses(t, why, "already on its way")
	}
	refused := ""
	for _, r := range w.Store.Claims {
		if r.Status == NeedsPerson {
			refused = r.TripID
		}
	}
	if refused == "" {
		t.Fatal("the sample has no refused claim")
	}
	if c, why = paperOne(t, w, refused, false); c == nil {
		t.Fatal(why)
	}
	if err := w.Mailed(c, "Pat", false); err != nil {
		t.Fatal(err)
	}
	w.poll(sample.Batch())
	w.want(refused, Mailed, "", 2)
}

func TestNotForPaper(t *testing.T) {
	w := start(t)
	_, no := w.Paper(sample.Batch(), []string{"LMNOPE"}, false)
	refuses(t, no[0].Reason, "No trip in the batch")
	for _, r := range sample.Batch().Check().Results {
		if r.Status == engine.Held {
			_, why := paperOne(t, w, r.TripID, false)
			refuses(t, why, "The trip is held: ")
		}
	}
	// Printed, and then the trip goes out on another claim.
	c, _ := paperOne(t, w, "2001", false)
	w.send(only(sample.Batch(), "2001"))
	if err := w.Mailed(c, "Pat", false); err == nil {
		t.Error("mailed after it was sent")
	}
	other := *c
	other.ClaimID = "LMOTHER"
	if err := w.Mailed(&other, "Pat", false); err == nil || !strings.Contains(err.Error(), "already on claim") {
		t.Error(err)
	}
}

// Medicare did not pass the claim on to Texas Medicaid, so it goes by mail, once.
func TestPaperOnlyList(t *testing.T) {
	w := start(t)
	b := sample.Batch()
	first := w.check(b, claimID("2001")).Results[0].Claim
	paid := &engine.Adjudication{Date: b.AsOf}
	for _, l := range first.Lines {
		paid.Lines = append(paid.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: l.ChargeCents})
	}
	var next engine.Payer
	for _, x := range b.Trips {
		for _, p := range x.Payers {
			if p.Kind == engine.TexasMedicaid {
				next = p
			}
		}
	}
	for i := range b.Trips {
		if x := &b.Trips[i]; x.TripID == "2001" {
			x.Payers = []engine.Payer{x.Payers[0], next}
			x.Payers[0].Adjudication = paid
			b.Trips = []engine.Trip{*x}
			break
		}
	}
	ids := w.PaperOnly(b)
	if len(ids) != 1 || ids[0] == first.ClaimID {
		t.Fatalf("%v %+v", ids, b.Check().Results[0].Holds)
	}
	if sent := w.send(b).Files; len(sent) != 0 {
		t.Fatalf("sent by wire: %+v", sent)
	}
	got, no := w.Paper(b, ids, false)
	if len(got) != 1 || got[0].Payer.Kind != engine.TexasMedicaid {
		t.Fatalf("%+v", no)
	}
	if err := w.Mailed(got[0], "Pat Example", false); err != nil {
		t.Fatal(err)
	}
	if ids = w.PaperOnly(b); len(ids) != 0 {
		t.Errorf("%v would be printed again", ids)
	}
}
