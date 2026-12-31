package flow

import (
	"fmt"
	"slices"
	"strings"

	"loadedmile/claims/engine"
)

// Medicare takes no corrected claim from an agency that bills for itself. A claim it
// could not process (remark MA130) goes again as a new one. One it has decided is
// closed, and a second one comes back as a duplicate. A small mistake on such a claim
// is put right by asking Medicare to reopen it (42 CFR 405.980).

// Reopening is a request to Medicare to reopen one claim, ready to sign.
type Reopening struct {
	CorrectedClaimID string      `json:"corrected_claim_id"`
	ClaimID          string      `json:"claim_id"`
	TripID           string      `json:"trip_id"`
	SendBy           engine.Date `json:"send_by,omitempty"` // one year after Medicare decided
	Text             string      `json:"text"`
	File             string      `json:"file,omitempty"` // where the command put it
	ByHand           []string    `json:"by_hand"`
}

// ReopenResult is what Reopen reports.
type ReopenResult struct {
	Requests   []Reopening `json:"requests"`
	NotWritten []NotSent   `json:"not_written"`
}

const askReopen = "Medicare has decided this claim, and a new one would come back as a duplicate. Ask Medicare to reopen it (reopen)."

// decidedByMedicare says whether a correction is one that only a reopening can carry.
func decidedByMedicare(rec *Record) bool {
	c := rec.last().Claim
	return c.Payer.Kind == engine.Medicare && c.Institutional == nil
}

// Reopen writes the requests. The trip record must already show the right facts, as for
// Correct, so that the request asks for what every rule allows. phones are the
// agencies' phone numbers, by agency_id. Nothing is sent. Each correction is written
// once, unless again is set.
func (r *Runner) Reopen(b *engine.Batch, list []Correction, approvedBy string, phones map[string]string, again bool) (*ReopenResult, error) {
	r.index = nil
	approvedBy = strings.TrimSpace(approvedBy)
	if approvedBy == "" {
		return nil, fmt.Errorf("a request to reopen needs the name of the person who approved it")
	}
	res := &ReopenResult{[]Reopening{}, []NotSent{}}
	for _, c := range list {
		no := func(why string) { res.NotWritten = append(res.NotWritten, NotSent{c.ID, c.ClaimID, why}) }
		rec := r.Store.Claims[c.ClaimID]
		switch {
		case rec == nil || len(rec.Attempts) == 0:
			no("This claim is not in the state file.")
			continue
		case !decidedByMedicare(rec):
			no("Only a claim to Medicare from an agency that bills for itself is reopened this way. Use correct.")
			continue
		case c.AppealRights != nil && !*c.AppealRights:
			no("Medicare could not process this claim, so there is nothing to reopen. Send a new one with correct.")
			continue
		case slices.Contains(rec.Reopened, c.ID) && !again:
			no("This request was already written. Add -again to write it once more.")
			continue
		case slices.ContainsFunc(c.Changes, func(x Correctness) bool { return x.Field == "first_payer" }):
			no("Another payer comes first. That is a claim to the other payer, and Medicare's money goes back.")
			continue
		case slices.ContainsFunc(c.Changes, func(x Correctness) bool { return x.Field == "member_id" }):
			no("The claim was under another Medicare number. Medicare does not reopen a claim for another person. Send a new one with correct, once the first is taken back.")
			continue
		}
		try, number, limit := c, strings.TrimSpace(c.Claim.OriginalNumber), engine.Date("")
		try.Submission, try.SendBy, try.reopening = "new_claim", "", true
		if c.DecidedOn != "" {
			limit = yearAfter(c.DecidedOn)
			try.SendBy = b.AsOf // the filing deadline is about new claims
		} else {
			try.SendBy = b.AsOf
		}
		o, _, why := r.corrected(b, &try)
		if why != "" {
			no(why)
			continue
		}
		q := Reopening{CorrectedClaimID: c.ID, ClaimID: c.ClaimID, TripID: rec.TripID, SendBy: limit, ByHand: []string{}}
		q.write(rec.last().Claim, o.claim, number, approvedBy, phones[rec.AgencyID], b.AsOf, c)
		if !slices.Contains(rec.Reopened, c.ID) {
			rec.Reopened = append(rec.Reopened, c.ID)
		}
		r.Store.note(r.now(), c.ClaimID, "a request to reopen was written for correction "+c.ID+", approved by "+approvedBy)
		res.Requests = append(res.Requests, q)
	}
	return res, r.Store.Save()
}

func yearAfter(d engine.Date) engine.Date {
	t := d.Time()
	return engine.Date(t.AddDate(1, 0, 0).Format("2006-01-02"))
}

func usd(n int64) string { return fmt.Sprintf("$%d.%02d", n/100, n%100) }

func (q *Reopening) write(was, now *engine.Claim, number, by, phone string, today engine.Date, c Correction) {
	hand := func(s string) { q.ByHand = append(q.ByHand, s) }
	blank := func(s, what string) string {
		if s == "" {
			hand(what)
			return "______________________"
		}
		return s
	}
	line := func(l engine.ClaimLine) string {
		return strings.TrimSpace(l.HCPCS+" "+strings.Join(l.Modifiers, " ")) + ", " + l.Units.String() + " x, " + usd(l.ChargeCents)
	}
	var t strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&t, f+"\n", a...) }
	a := was.Agency
	p("REQUEST TO REOPEN A CLAIM: CLERICAL ERROR")
	p("42 CFR 405.980(a)(3) and (c)")
	p("")
	p("Date:                    %s", today)
	p("To:                      %s", was.Payer.Name)
	p("From:                    %s", a.Name)
	p("                         %s, %s, %s %s", a.Address.Street, a.Address.City, a.Address.State, a.Address.Zip)
	p("NPI:                     %s", a.NPI)
	p("Provider number (PTAN):  %s", blank("", "The provider number (PTAN) that Medicare gave the agency."))
	p("Tax number, last five:   %s", a.TaxID[max(0, len(a.TaxID)-5):])
	p("Phone:                   %s", blank(phone, "The agency's phone number."))
	p("")
	p("Patient:                 %s %s", was.Patient.FirstName, was.Patient.LastName)
	p("Medicare number:         %s", was.Payer.MemberID)
	p("Date of service:         %s", was.DateOfService)
	p("Claim control number:    %s", blank(number, "Medicare's own number for the claim, from its payment notice (ICN)."))
	p("Our claim number:        %s", was.ClaimID)
	if c.DecidedOn != "" {
		p("Medicare decided on:     %s", c.DecidedOn)
	} else {
		p("Medicare decided on:     %s", blank("", "The day of Medicare's payment notice. The request has to arrive within one year of it."))
	}
	p("")
	p("The claim was sent with a clerical error. Please reopen it and change:")
	p("")
	same := len(was.Lines) == len(now.Lines)
	for i, l := range was.Lines {
		switch {
		case same && line(l) == line(now.Lines[i]):
			continue
		case same:
			p("  Line %d   as sent:  %s", i+1, line(l))
			p("           correct:  %s", line(now.Lines[i]))
		default:
			p("  Line %d   as sent:  %s", i+1, line(l))
		}
	}
	if !same {
		for i, l := range now.Lines {
			p("  Line %d   correct:  %s", i+1, line(l))
		}
	}
	for _, x := range [][3]string{{"Pickup ZIP code", was.Ambulance.Origin.Address.Zip, now.Ambulance.Origin.Address.Zip}, {"Authorization", was.Authorization, now.Authorization}} {
		if x[1] != x[2] {
			p("  %s   as sent: %s   correct: %s", x[0], first(x[1], "none"), first(x[2], "none"))
		}
	}
	if was.TotalCents != now.TotalCents {
		p("  Total charge   as sent: %s   correct: %s", usd(was.TotalCents), usd(now.TotalCents))
	}
	p("")
	p("The trip record shows the correct facts. A copy is attached.")
	p("")
	p("Signed: ______________________    Name: %s", by)
	hand("Sign it, and attach the trip report and Medicare's payment notice.")
	hand("Send it the way the Medicare contractor asks for: its web site, its own form, or mail. Many take simple changes by phone.")
	fields := map[string]bool{}
	for _, x := range c.Changes {
		fields[x.Field] = true
	}
	if fields["level_code"] {
		hand("The level of care changes. Medicare may call that more than a clerical error. If it had denied the level after reading the record, ask for a redetermination (an appeal) in place of this.")
	}
	if now.TotalCents < was.TotalCents {
		hand("The correct charge is lower. If Medicare paid the claim as it was sent, it may have paid too much, and that has to be reported and given back within 60 days (42 CFR 401.305).")
	}
	if q.SendBy != "" && today.After(q.SendBy) {
		hand("More than a year has passed since Medicare decided. Say why the mistake was found so late: after one year Medicare wants a good reason, for up to four years.")
	}
	q.Text = t.String()
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
