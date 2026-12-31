package flow

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

func TestProof(t *testing.T) {
	w := start(t)
	w.house.Members = sample.Members() // one claim is refused first, and goes again
	w.send(sample.Batch())
	w.poll(sample.WithEligibility())
	w.poll(sample.WithEligibility())
	show := func(trip string) *Proof {
		t.Helper()
		p, err := w.Proof(w.rec(trip).ClaimID)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(p.Text, "%!") {
			t.Error(p.Text)
		}
		return p
	}
	p := show("2001")
	if p.Verdict != InTime || p.PayerTook != "2026-12-30" || p.HouseTook == "" || p.PayerNumber == "" || p.FileBy != "2027-12-21" {
		t.Errorf("%+v\n%s", p, p.Text)
	}
	for _, x := range []string{"The payer itself accepted this claim on 2026-12-30, 356 days before the last day to file.", "as received: TRN*2*" + p.ClaimID + "~STC*A2:20", "Office Ally's number for the file: 7000000", "2026-12-30 15:00 UTC", "Pickering"} {
		if !strings.Contains(p.Text, x) {
			t.Errorf("no %q in\n%s", x, p.Text)
		}
	}
	t.Log("\n" + p.Text)

	// The first sending of this one was refused, so it proves nothing.
	p = show("2002")
	if p.Verdict != InTime || strings.Count(p.Text, "refused it") == 0 || !strings.Contains(p.Text, "2. Sent on") {
		t.Errorf("%+v\n%s", p, p.Text)
	}

	// Without the payer's word there is no proof, and after the last day there is another.
	rec := w.rec("2001")
	keep := rec.last().Answers
	rec.last().Answers = nil
	if p = show("2001"); p.Verdict != NoProof || !strings.Contains(p.Text, "Nobody confirmed") {
		t.Errorf("%+v", p)
	}
	for _, a := range keep {
		if a.From != x12.FromPayer {
			rec.last().Answers = append(rec.last().Answers, a)
		}
	}
	if p = show("2001"); p.Verdict != NotFromPayer || !strings.Contains(p.Text, "No acceptance by the payer") {
		t.Errorf("%+v", p)
	}
	rec.last().Answers = keep
	rec.Attempts[0].Claim.FilingDeadline = "2026-12-28"
	if p = show("2001"); p.Verdict != TooLate || !strings.Contains(p.Text, "2 days after the last day") {
		t.Errorf("%+v", p)
	}
	rec.last().FileName, rec.last().ApprovedBy, rec.last().Answers = "", "R. Quill", nil
	if p = show("2001"); !strings.Contains(p.Text, "Mailed on paper on 2026-12-30 by R. Quill") || !strings.Contains(p.Text, "receipt") {
		t.Error(p.Text)
	}
	if _, err := w.Proof("LMX"); err == nil {
		t.Error("proof of a claim nobody knows")
	}
}

// A payer that writes a day that does not exist must not lock the state file.
func TestAReplyWithAnImpossibleDay(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	for name, raw := range map[string]string{"2026": "20261399", "none": "", "letters": "2026AB01"} {
		o := x12.Outcome{ClaimID: "X", Status: x12.Accepted}
		if len(raw) == 8 {
			o.On = raw[:4] + "-" + raw[4:6] + "-" + raw[6:]
		}
		a := answer(&x12.Reply{FileName: name, Kind: "277CA", From: x12.FromPayer}, o)
		if a.On != "" {
			t.Errorf("%s: kept %q", name, a.On)
		}
		w.rec("2001").last().Answers = append(w.rec("2001").last().Answers, a)
	}
	if err := w.Store.Save(); err != nil {
		t.Fatal(err)
	}
	w.Store.Close()
	if _, err := OpenStore(w.path); err != nil {
		t.Fatal(err)
	}
	_, _ = engine.Date(""), pretend.File{}
}
