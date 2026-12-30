package sample

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"loadedmile/compliance/engine"
)

// Demo runs the whole loop on made-up data in an empty folder: claims, a sign
// off, a refund, a screening, a monthly sample, an audit letter and its packet.
func Demo(dir string, out io.Writer) error {
	if _, err := os.Stat(filepath.Join(dir, "log.jsonl")); err == nil {
		return errors.New("the demo needs an empty data folder, and this one is in use")
	}
	b, err := engine.Open(dir)
	if err != nil {
		return err
	}
	d := &demo{b: b, dir: dir, out: out}
	d.run()
	return errors.Join(d.err, b.Close())
}

type demo struct {
	b   *engine.Book
	dir string
	out io.Writer
	err error
}

func (d *demo) say(format string, a ...any) {
	if d.err == nil {
		_, d.err = fmt.Fprintf(d.out, format+"\n", a...)
	}
}

// step runs one action, unless an earlier one failed.
func step[I, O any](d *demo, f func(I) (O, error), in I) O {
	var o O
	if d.err == nil {
		o, d.err = f(in)
	}
	return o
}

func (d *demo) file(name, text string) string {
	path := filepath.Join(d.dir, name)
	if d.err == nil {
		d.err = os.WriteFile(path, []byte(text), 0o600)
	}
	return path
}

func (d *demo) run() {
	b := d.b
	d.say("MADE-UP DATA. Every person, agency and number here is invented.\n\n1. People, staff and the exclusion list")
	step(d, b.PeopleSet, People())
	step(d, b.StaffLoad, Staff())
	list := d.file("made-up-exclusion-list.csv", ExclusionList)
	s := step(d, b.Screen, engine.ScreenIn{AsOf: "2026-12-12", Path: list, ListDate: ListDate})
	d.say("   %d staff checked against %d lines. Possible matches: %d", s.Clear+len(s.Results), s.List.Rows, len(s.Results))

	d.say("\n2. Nine claims, checked against their charts")
	in := Batch()
	checked := step(d, b.Check, in)
	for _, r := range checked.Results {
		d.say("   %s  %s", r.ClaimID, r.Decision)
		for _, f := range r.Findings {
			if f.Result == stop || f.Result == review {
				d.say("        %s", f.Why)
			}
		}
	}
	step(d, b.Release, engine.ReleaseIn{Signer: Sign("maria"), ClaimRef: engine.ClaimRef{AgencyID: AgencyID, ClaimID: "C-9"}, AsOf: AsOf, Reason: "Crew confirmed two staff carried the patient's weight."})
	d.say("   Maria released C-9 with a reason.")
	sent := step(d, b.Send, engine.SendIn{AsOf: AsOf, Claims: in.Claims})
	may := 0
	for _, r := range sent.Results {
		if r.MayGo {
			may++
		}
	}
	d.say("   The last gate let %d of %d go.", may, len(sent.Results))

	d.say("\n3. Payers finish the claims, and a random sample is reviewed")
	var done []engine.FinishClaim
	for i, r := range sent.Results {
		if r.MayGo {
			done = append(done, engine.FinishClaim{ClaimRef: engine.ClaimRef{AgencyID: r.AgencyID, ClaimID: r.ClaimID}, FinishedDate: "2027-01-20", Outcome: "paid", PaidCents: in.Claims[i].TotalCents / 2})
		}
	}
	step(d, b.Finish, engine.FinishIn{Claims: done})
	sm := step(d, b.Sample, engine.SampleIn{AsOf: "2027-02-02", AgencyID: AgencyID, Month: "2027-01"})
	for _, id := range sm.Claims {
		r := engine.ReviewIn{Signer: Sign("ines"), AsOf: "2027-02-03", SampleID: sm.SampleID, ClaimID: id, Notes: "Read the chart."}
		if id == "C-1" { // the draw is random, so name the claim
			r.Errors, r.OverpaidCents = []engine.ReviewError{{Kind: "mileage", Note: "The odometer photo shows two miles less."}}, 4400
		}
		sm = step(d, b.ReviewClaim, r)
	}
	d.say("   %s", sm.Words)

	d.say("\n4. The error becomes an overpayment with a deadline")
	op := engine.OverpaymentStepIn{Signer: Sign("sam"), OverpaymentID: "OP-1"}
	op.AsOf, op.Step, op.What = "2027-02-13", "investigation_start", "Pulled every trip by that crew since August."
	v := step(d, b.OverpaymentStep, op)
	d.say("   Investigating. Latest due date %s. If the pause does not hold, %s.", v.Clock.DueDate, v.Clock.IfNoPause)
	total := int64(8800)
	op.AsOf, op.Step, op.What, op.AmountCents, op.HowCounted = "2027-03-15", "investigation_end", "Two claims in all.", &total, "Two miles too many on each of two claims."
	v = step(d, b.OverpaymentStep, op)
	d.say("   Finished. Due %s, %s", v.Clock.DueDate, v.Clock.Words)
	op.AsOf, op.Step, op.What, op.AmountCents, op.HowCounted, op.Method = "2027-03-16", "draft_refund", "Ready to go back.", nil, "", "voluntary refund to the contractor"
	v = step(d, b.OverpaymentStep, op)
	d.approve(v.ApprovalID, "2027-03-16")
	op.AsOf, op.Step, op.What = "2027-03-17", "returned", "Check 1001, tracking 9400-MADE-UP"
	v = step(d, b.OverpaymentStep, op)
	d.say("   Sam approved the refund and recorded that it was returned on %s.", v.ReturnedOn)

	d.say("\n5. An audit letter arrives")
	c := step(d, b.LetterAdd, engine.LetterIn{AsOf: "2027-04-10", AgencyID: AgencyID, AgencyName: Agency().Name, Sender: engine.Contact{Kind: "mac", Name: "Made-Up Medicare Contractor", Address: "PO Box 1, Nowhere, TX 00000"}, Reference: "ADR-0001", LetterDate: "2027-04-05", Received: "2027-04-10", Stage: "after_payment", ClaimIDs: []string{"C-1", "C-2"}})
	d.say("   %s is due %s, from %s. %s", c.CaseID, c.Due, c.DueWhy, c.Words)
	report := d.file("made-up-run-report.txt", "RUN REPORT (made up)\n\nPatient: Dale Pickering\nTrip T-1\nChest pain since 08:30. IV and heart monitor by J. Okafor.")
	c = step(d, b.RecordAdd, engine.RecordIn{AsOf: "2027-04-12", CaseID: "AU-1", ClaimID: "C-1", Kind: "run_report", Title: "Run report for T-1", Path: report, MadeOn: Day, Shows: &engine.Shows{LastName: "Pickering", FirstName: "Dale"}})
	d.say("   Still missing:")
	for _, m := range c.Missing {
		d.say("        %s", m)
	}
	packet := filepath.Join(d.dir, "made-up-packet.pdf")
	p := step(d, b.MakePacket, engine.PacketIn{AsOf: "2027-04-20", CaseID: "AU-1", SaveTo: packet})
	d.say("   The packet has %d pages: %s", p.Pages, packet)
	d.approve(p.ApprovalID, "2027-04-20")
	step(d, b.PacketSent, engine.PacketSentIn{Signer: Sign("sam"), AsOf: "2027-04-21", CaseID: "AU-1", Method: "certified mail", Proof: "9407-MADE-UP"})
	d.say("   Sam approved it, sent it, and recorded the proof.")

	d.say("\n6. The record of all of it")
	if d.err == nil {
		var got engine.VerifyOut
		got, d.err = engine.Verify(d.dir, engine.VerifyIn{})
		d.say("   %d log lines. Nothing changed: %v", got.Entries, got.OK)
	}
}

func (d *demo) approve(id string, on engine.Date) {
	for _, a := range step(d, d.b.Approvals, engine.ApprovalsIn{}).Approvals {
		if a.ApprovalID == id {
			step(d, d.b.Approve, engine.ApproveIn{Signer: Sign("sam"), AsOf: on, ApprovalID: id, SHA256: a.SHA256, Acknowledge: a.Acknowledge})
		}
	}
}
