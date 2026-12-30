package sample

import (
	"fmt"

	"loadedmile/workspace/records"
)

// firstWords is the start of the crew's own story, always quoted exactly.
func firstWords(s string) string {
	for i := range s {
		if s[i] == '.' {
			return s[:i]
		}
	}
	return s
}

// code writes what the software worked out before the claim could go.
func (b *build) coded(on string) {
	t, c := b.t, b.call
	care := b.section("chart-care").Text
	how, why := "a non-emergency", "Dispatch booked it ahead of time"
	if c.emergency {
		how, why = "an emergency", "Dispatch took it as a 911 call"
	}
	level := "No paramedic-level care is charted"
	quote := firstWords(care)
	if c.als {
		level, quote = "The chart shows paramedic-level care", "IV access"
	}
	b.check("level", "Level of service", "pass", fmt.Sprintf("%s, %s. %s, and %s.", b.code, serviceText[b.code], level, lower(why)))
	b.did(on, "coded", "Coded it "+b.code+", "+serviceText[b.code], level+". "+why+", so it bills as "+how+".", p("chart-care", "Care given", quote), p("chart-dispatch", "Dispatch", firstWords(b.section("chart-dispatch").Text)))
	b.check("miles", "Loaded miles", "pass", tenths(b.miles)+" miles, the same as the odometer.")
	b.did(on, "coded", "Billed "+tenths(b.miles)+" loaded miles", "The two odometer readings give "+tenths(b.miles)+", and the chart says the same.", p("chart-miles", "Miles and times", tenths(b.miles)+" loaded miles"))
	b.check("places", "Origin and destination", "pass", fmt.Sprintf("%s: from %s to %s.", t.Claim.Lines[0].Modifiers[0], t.Chart.From, t.Chart.To))
	if b.pay.id == "self" {
		return
	}
	b.check("coverage", "Coverage", "pass", t.Payer+" was active on the day of the trip.")
	b.did(on, "coverage", "Put "+t.Payer+" first", t.Payer+" says the patient was covered that day, and reports no other plan.", p("paper-eligibility", "Eligibility answer", "No other coverage reported"))
	b.check("signature", "Signature", "pass", "The patient's signature is on file.")
	for _, x := range t.Papers {
		switch x.Kind {
		case "pcs":
			b.check("pcs", "Physician certification", "pass", "The attending physician signed on "+x.On+".")
		case "auth":
			b.check("auth", "Prior authorization", "pass", "The approval covers "+t.DateOfService+".")
		}
	}
}

func lower(s string) string { return string(s[0]|32) + s[1:] }

func (b *build) sent(on string) {
	t := b.t
	t.Claim.SentOn = on
	b.did(on, "sent", "Sent the claim to "+t.Payer, "Every check passed, so nothing needed a person.", p("check-level", "Level of service check", ""), p("check-signature", "Signature check", ""))
	id := b.reply(on, "the clearinghouse", "The clearinghouse accepted claim "+t.ClaimID+" and passed it on.")
	b.did(on, "sent", "Noted that the clearinghouse accepted the claim", "Its reply names this claim.", p(id, "Clearinghouse reply", "accepted claim "+t.ClaimID))
}

func (b *build) accepted(on string) {
	t := b.t
	t.Claim.PayerNumber = fmt.Sprintf("SAMPLE%09d", b.r.IntN(1000000000))
	id := b.reply(on, t.Payer, t.Payer+" accepted the claim for processing as number "+t.Claim.PayerNumber+".")
	b.did(on, "sent", "Noted that "+t.Payer+" has the claim", "The payer's own reply gives its claim number.", p(id, "Payer reply", t.Claim.PayerNumber))
}

// paid posts the payer's payment and works out what is left.
func (b *build) paid(on string) (share int64) {
	t := b.t
	plan, share := b.expect()
	id := b.money(on, "payment", t.Payer, plan, "", fmt.Sprintf("%s allowed %s and paid %s.", t.Payer, records.Money(plan+share), records.Money(plan)))
	adj := t.ChargeCents - plan - share
	aid := b.money(on, "adjustment", t.Payer, adj, "CO-45", "The charge is higher than the allowed amount. The patient does not owe this part.")
	b.did(on, "posted", "Posted "+records.Money(plan)+" from "+t.Payer, "The payment matches what "+t.Payer+" should pay, to the penny.", p(id, "Payment", "paid "+records.Money(plan)), p(aid, "Adjustment", "The patient does not owe this part"))
	t.BalanceCents = share
	b.owes = share
	return share
}

func (b *build) statement(on string, n int, owes int64) {
	id := b.money(on, "statement", "us", owes, "", fmt.Sprintf("Statement %d of 3 for %s mailed to the patient.", n, records.Money(owes)))
	why := "The payer has answered, and this is the part it left to the patient."
	proof := p(id, "Statement", records.Money(owes))
	if b.pay.id == "self" {
		why = "No coverage was found, so the bill goes to the patient while the software keeps looking."
		b.did(on, "billed", fmt.Sprintf("Mailed statement %d of 3 for %s", n, records.Money(owes)), why, p("paper-eligibility", "Eligibility answer", "No active coverage found"), proof)
		return
	}
	b.did(on, "billed", fmt.Sprintf("Mailed statement %d of 3 for %s", n, records.Money(owes)), why, p("pay-1", "Payment", ""), proof)
}

func (b *build) status(s, text string) { b.t.Status, b.t.StatusText = s, text }

func (b *build) closeIt(text string) {
	b.t.BalanceCents = 0
	b.status("closed", text)
}

// live plays the trip forward from the day it happened to today.
func (b *build) live() {
	t, dos := b.t, b.t.DateOfService
	next := after(dos, 1)
	if b.age == 0 {
		next = dos
	}
	if b.hold != nil && b.hold.stage == beforeClaim {
		b.hold.do(b, next)
		return
	}
	b.coded(next)
	if b.pay.id == "self" {
		b.selfPay(next)
		return
	}
	b.sent(next)
	if b.hold != nil && b.hold.stage == sentBack {
		b.hold.do(b, after(next, 1))
		return
	}
	if b.age <= 2 {
		b.status("sending", "Sent to "+t.Payer)
		return
	}
	b.accepted(after(next, 1))
	if b.hold != nil && b.hold.stage == quiet {
		b.hold.do(b, AsOf)
		return
	}
	wait := b.pay.days + b.r.IntN(9) - 4
	if b.hold != nil && b.hold.stage == answered {
		wait = max(6, b.age-b.hold.back(b))
		b.hold.do(b, after(dos, wait))
		return
	}
	if b.age <= wait+1 {
		b.status("with_payer", fmt.Sprintf("With %s, day %d", b.pay.short, b.age-1))
		return
	}
	on := after(dos, wait)
	if b.chance(.06) && b.age > wait+30 { // a denial the software could answer alone
		id := b.money(on, "denial", t.Payer, 0, "CO-252", "An attachment is needed to finish this claim. Send the run report.")
		b.did(after(on, 1), "corrected", "Sent the run report to "+t.Payer, "The payer asked for the run report, and the finished chart is on file.", p(id, "Denial", "Send the run report"), p("chart-story", "What the crew wrote", firstWords(b.section("chart-story").Text)))
		on = after(on, 24)
	}
	share := b.paid(on)
	b.patientSide(on, share)
}

func (b *build) patientSide(on string, share int64) {
	t := b.t
	since := int(asOf.Sub(mustDay(on)).Hours() / 24)
	if share == 0 {
		b.closeIt("Paid in full by " + b.pay.short)
		return
	}
	if b.hold != nil && b.hold.stage == withPatient {
		b.hold.do(b, on)
		return
	}
	switch x := b.r.Float64(); {
	case b.pay.id == "medicare" && x < .55: // a supplement pays the rest
		if since < 15 {
			b.status("with_payer", "With the supplement plan")
			return
		}
		id := b.money(after(on, 14), "payment", "Medicare supplement", share, "", "The supplement paid the patient's share of "+records.Money(share)+".")
		b.did(after(on, 14), "posted", "Posted "+records.Money(share)+" from the Medicare supplement", "It covers exactly what Medicare left.", p(id, "Payment", records.Money(share)))
		b.closeIt("Paid in full")
	default:
		n := min(3, 1+since/30)
		for i := range n {
			b.statement(after(on, 2+i*30), i+1, share)
			if mustDay(after(on, 2+i*30)).After(asOf) {
				// Too soon: it goes out in the next two days.
				t.Payments = t.Payments[:len(t.Payments)-1]
				t.History = t.History[:len(t.History)-1]
				b.status("with_patient", "First statement goes out soon")
				return
			}
		}
		if b.chance(.5) && since > 20 {
			day := after(on, 2+(n-1)*30+min(9, since%30))
			if !mustDay(day).After(asOf) {
				id := b.money(day, "patient_payment", "the patient", share, "", "The patient paid "+records.Money(share)+" online.")
				b.did(day, "posted", "Posted "+records.Money(share)+" from the patient", "It clears the whole balance.", p(id, "Patient payment", "paid "+records.Money(share)))
				b.closeIt("Paid in full")
				return
			}
		}
		if since > 95 {
			b.status("with_agency", "The agency decides what to do with the balance")
			b.did(after(on, 93), "handed", "Put the balance on the agency's monthly list", "Three statements went out and nothing came back. Only the agency may write it off.", p(t.Payments[len(t.Payments)-1].RecordID, "Last statement", "Statement 3 of 3"))
			return
		}
		b.status("with_patient", fmt.Sprintf("Statement %d of 3 sent", n))
	}
}

func (b *build) selfPay(on string) {
	b.owes = b.t.ChargeCents
	if b.hold != nil && b.hold.stage == withPatient {
		b.hold.do(b, on)
		return
	}
	n := min(3, 1+b.age/30)
	for i := range n {
		day := after(on, 1+i*30)
		if mustDay(day).After(asOf) {
			break
		}
		b.statement(day, i+1, b.t.ChargeCents)
	}
	if b.age > 120 {
		b.status("with_agency", "The agency decides what to do with the balance")
		return
	}
	b.status("with_patient", "Billed to the patient")
}
