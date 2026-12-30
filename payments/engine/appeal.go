package engine

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Appeal is a letter ready for a person to read, sign and send.
type Appeal struct {
	AppealID     string     `json:"appeal_id"`
	Kind         string     `json:"kind"` // denial or underpayment
	ClaimID      string     `json:"claim_id"`
	AgencyID     string     `json:"agency_id"`
	PayerID      string     `json:"payer_id"`
	PayerClaimNo string     `json:"payer_claim_number,omitempty"`
	Amount       Cents      `json:"amount_cents"`
	SendBy       string     `json:"send_by"`
	Evidence     []Evidence `json:"evidence"`
	Attachments  []string   `json:"attachments"`
	Letter       string     `json:"letter"`
	ApprovalID   string     `json:"approval_id"`
	Status       string     `json:"status"` // waiting_for_approval, approved_to_send, rejected
}

// appeal drafts a letter for a denial, when the payer still takes one.
func (e *engine) appeal(d *Denial, list []Evidence, argument string) {
	by := addDays(d.DeniedOn, d.payer.AppealDays)
	switch {
	case slices.Contains(d.Remarks, "MA130"):
		d.person("The payer rejected the claim without deciding it, so there is nothing to appeal. " + argument)
		return
	case slices.Contains(d.Remarks, "N211"):
		d.person("The payer says this decision cannot be appealed. " + argument)
		return
	case by < e.in.AsOf:
		e.writeOff(d, "The records support an appeal, but the deadline of "+by+" has passed.")
		return
	}
	amount := d.Expected
	if amount == 0 {
		amount = d.Charge
	}
	var no string
	for _, a := range d.answers {
		no = a.payerClaimNo
	}
	reason := strings.Join(d.Codes, ", ")
	if len(d.Remarks) > 0 {
		reason += " with remark " + strings.Join(d.Remarks, ", ")
	}
	a := e.draft(d.c, d.payer, "denial", no, amount, by, d.lines, list,
		fmt.Sprintf("We ask you to review your denial dated %s (%s).", long(d.DeniedOn), reason), argument, "Please pay the lines listed above as billed.", d.DenialID)
	d.NextStep, d.Why, d.Deadline, d.ApprovalID = StepAppeal, argument, by, a.ApprovalID
	if a.Status == "rejected" {
		e.writeOff(d, "A person decided not to appeal.")
	}
}

// draft writes the letter. Everything in it comes from the claim, the payment
// file or a quoted document.
func (e *engine) draft(c *claim, p *Payer, kind, payerNo string, amount Cents, by string, lines []*line, list []Evidence, ask, argument, please, ref string) *Appeal {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("%s, Appeals", p.Name)
	w("")
	w("Our claim: %s", c.ClaimID)
	if payerNo != "" {
		w("Your claim: %s", payerNo)
	}
	w("Patient: %s %s, member ID %s", c.Patient.FirstName, c.Patient.LastName, c.coverage(p.PayerID).MemberID)
	w("Agency: %s, NPI %s", e.agency[c.AgencyID].Name, e.agency[c.AgencyID].NPI)
	for _, l := range lines {
		t := c.trip(l.TripID)
		w("Trip %s, %s, %s to %s: %s %s, charge %s", l.TripID, long(t.ServiceDate), placeName(t.Origin), placeName(t.Destination), l.Code, strings.Join(l.Modifiers, " "), l.Charge)
	}
	w("")
	w("%s", ask)
	w("")
	w("%s", argument)
	var attach []string
	if len(list) > 0 {
		w("")
		w("The records say:")
		for i, ev := range list {
			w("%d. %s %s: \"%s\"", i+1, sentence(docWords[ev.Kind]), ev.DocID, ev.Quote)
			if !slices.Contains(attach, ev.DocID) {
				attach = append(attach, ev.DocID)
			}
		}
	}
	w("")
	w("%s", please)
	if len(attach) > 0 {
		w("")
		w("Enclosed: %s", strings.Join(attach, ", "))
	}
	w("")
	w("Signature: ______________________   Date: ______________")
	letter := b.String()
	a := &Appeal{AppealID: e.hash("al", ref), Kind: kind, ClaimID: c.ClaimID, AgencyID: c.AgencyID, PayerID: p.PayerID, PayerClaimNo: payerNo, Amount: amount, SendBy: by,
		Evidence: append([]Evidence{}, list...), Attachments: append([]string{}, attach...), Letter: letter, Status: "waiting_for_approval"}
	why := argument
	ap := e.ask(Request{Kind: ApproveAppeal, ClaimID: c.ClaimID, AgencyID: c.AgencyID, Amount: amount, Why: why, Basis: digest(letter)}, a.AppealID, by)
	a.ApprovalID = ap.ApprovalID
	switch ap.Status {
	case "approved":
		a.Status = "approved_to_send"
	case "rejected":
		a.Status = "rejected"
	}
	e.out.Appeals = append(e.out.Appeals, a)
	return a
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func long(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	return t.Format("January 2, 2006")
}
