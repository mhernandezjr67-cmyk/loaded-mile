package flow

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

// Proof shows when a claim was filed, for a payer that says it came too late.
type Proof struct {
	ClaimID     string      `json:"claim_id"`
	FileBy      engine.Date `json:"file_by,omitempty"` // the last day, as this program counts it
	FirstSent   string      `json:"first_sent,omitempty"`
	HouseTook   engine.Date `json:"clearinghouse_took_it,omitempty"`
	PayerTook   engine.Date `json:"payer_took_it,omitempty"`
	PayerNumber string      `json:"payer_claim_number,omitempty"`
	Verdict     string      `json:"verdict"` // in_time, too_late, not_from_payer or none
	Text        string      `json:"text"`
	File        string      `json:"file,omitempty"`
}

// Verdicts of a proof.
const (
	InTime       = "in_time"
	TooLate      = "too_late"
	NotFromPayer = "not_from_payer" // only the clearinghouse confirmed it
	NoProof      = "none"
)

// Proof collects every sending of a claim and every answer to it. A claim that was
// refused does not count as filed, so the day that counts is the first one on which a
// sending was accepted.
func (r *Runner) Proof(claimID string) (*Proof, error) {
	rec := r.Store.Claims[claimID]
	if rec == nil || len(rec.Attempts) == 0 {
		return nil, fmt.Errorf("claim %s is not in the state file", claimID)
	}
	p := &Proof{ClaimID: claimID, Verdict: NoProof}
	c := rec.Attempts[0].Claim
	p.FileBy = c.FilingDeadline
	var t strings.Builder
	say := func(f string, a ...any) { fmt.Fprintf(&t, f+"\n", a...) }
	say("WHEN THIS CLAIM WAS FILED")
	say("")
	say("Claim:            %s (trip %s)", rec.ClaimID, strings.Join(append([]string{rec.TripID}, others(rec)...), ", "))
	say("Agency:           %s, NPI %s", c.Agency.Name, c.Agency.NPI)
	say("Patient:          %s %s, member number %s", c.Patient.FirstName, c.Patient.LastName, c.Payer.MemberID)
	say("Date of service:  %s", c.DateOfService)
	say("Payer:            %s (%s)", c.Payer.Name, c.Payer.OfficeAllyID)
	say("Charge:           %s", usd(c.TotalCents))
	if p.FileBy != "" {
		say("Last day to file: %s, as this program counts it", p.FileBy)
	}
	mailed := false
	for i, a := range rec.Attempts {
		say("")
		at, err := time.Parse(time.RFC3339, a.SentAt)
		switch when := at.In(r.now().Location()).Format("2006-01-02 15:04 MST"); {
		case err != nil:
			say("%d. Never sent: %s", i+1, first(a.Why, "the upload failed"))
			continue
		case a.FileName == "":
			mailed = true
			say("%d. Mailed on paper on %s by %s", i+1, when[:10], a.ApprovedBy)
		default:
			say("%d. Sent on %s to Office Ally in file %s, claim %s of it", i+1, when, a.FileName, strings.TrimLeft(a.SetControl, "0"))
			if s := r.Store.Files[a.FileName]; s != nil && s.FileID != "" {
				say("   Office Ally's number for the file: %s", s.FileID)
			}
			if p.FirstSent == "" {
				p.FirstSent = a.SentAt
			}
		}
		refused := false
		for _, n := range a.Answers {
			refused = refused || n.Status == x12.Rejected
		}
		for _, n := range a.Answers {
			who := map[string]string{x12.FromPayer: "The payer", x12.FromClearinghouse: "Office Ally"}[n.From]
			if n.By != "" {
				who += " (" + n.By + ")"
			}
			day := string(n.On)
			if day == "" {
				day = "no day given"
			}
			said := map[string]string{x12.Accepted: "accepted it", x12.Received: "received it", x12.Rejected: "refused it", x12.Unclear: "answered"}[n.Status]
			say("   %s: %s %s. %s, file %s", day, first(who, "Somebody"), said, n.Kind, n.Reply)
			if n.PayerNumber != "" {
				say("      its number for the claim: %s", n.PayerNumber)
			}
			if n.AsReceived != "" {
				say("      as received: %s", n.AsReceived)
			}
			if refused || n.Status != x12.Accepted {
				continue
			}
			if n.From == x12.FromPayer {
				if n.On != "" && (p.PayerTook == "" || n.On.Before(p.PayerTook)) {
					p.PayerTook = n.On
				}
				p.PayerNumber = first(p.PayerNumber, n.PayerNumber)
			} else if n.On != "" && (p.HouseTook == "" || n.On.Before(p.HouseTook)) {
				p.HouseTook = n.On
			}
		}
	}
	say("")
	left := func(on engine.Date) string {
		switch n := engine.Days(on, p.FileBy); {
		case p.FileBy == "":
			return ""
		case n < 0:
			return fmt.Sprintf(", %d days after the last day to file", -n)
		default:
			return fmt.Sprintf(", %d days before the last day to file", n)
		}
	}
	switch {
	case p.PayerTook != "":
		p.Verdict = InTime
		if p.FileBy != "" && p.PayerTook.After(p.FileBy) {
			p.Verdict = TooLate
		}
		say("The payer itself accepted this claim on %s%s.", p.PayerTook, left(p.PayerTook))
		if p.Verdict == InTime {
			say("Send this page with the payer's own acceptance report, named above.")
		}
	case p.HouseTook != "":
		p.Verdict = NotFromPayer
		say("Office Ally accepted this claim on %s%s. No acceptance by the payer is on file.", p.HouseTook, left(p.HouseTook))
		say("Many payers want their own acceptance report. Ask Office Ally for the payer's answer to the file.")
	case mailed:
		say("The claim went by mail. The proof is the post office's receipt.")
	default:
		say("Nobody confirmed this claim. That it was sent does not prove that it arrived.")
	}
	p.Text = t.String()
	return p, nil
}

func others(rec *Record) []string {
	if len(rec.TripIDs) < 2 {
		return nil
	}
	out := []string{}
	for _, id := range rec.TripIDs {
		if id != rec.TripID {
			out = append(out, id)
		}
	}
	return out
}
