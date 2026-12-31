package flow

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

// NotPrinted is a claim that must not go out on paper, and why.
type NotPrinted struct {
	ClaimID string `json:"claim_id"`
	Reason  string `json:"reason"`
}

// Paper finds the claims to print. A claim already on its way is refused, so the
// payer does not get it twice. notReceived says that a mailed claim never came,
// or that the clearinghouse never got the file. Nothing is written down: Mailed
// does that, once the paper is in the mail.
func (r *Runner) Paper(b *engine.Batch, ids []string, notReceived bool) ([]*engine.Claim, []NotPrinted) {
	r.index = nil
	out, no := []*engine.Claim{}, []NotPrinted{}
	paper := *b
	paper.OnPaper = true
	b = &paper
	var rep *engine.Report
	for _, id := range ids {
		var now *engine.Result
		if rec := r.Store.Claims[id]; rec != nil {
			if err := r.mayMail(rec, notReceived); err != nil {
				no = append(no, NotPrinted{id, err.Error()})
				continue
			}
			now = r.fresh(b, rec)
		} else {
			if rep == nil {
				rep = r.check(b, "")
			}
			for i := range rep.Results {
				x := &rep.Results[i]
				if x.ClaimID == id && (now == nil || x.Claim != nil) {
					now = x
				}
			}
		}
		switch {
		case now == nil:
			no = append(no, NotPrinted{id, "No trip in the batch makes this claim."})
		case now.Claim == nil && len(now.Holds) > 0:
			no = append(no, NotPrinted{id, "The trip is held: " + now.Holds[0].Reason})
		case now.Claim == nil:
			no = append(no, NotPrinted{id, "The trip is not ready. It is marked " + now.Status + "."})
		case now.Claim.ClaimID != id:
			no = append(no, NotPrinted{id, "The records now bill a different payer, so this is a new claim."})
		default:
			out = append(out, now.Claim)
		}
	}
	return out, no
}

// PaperOnly lists the claims that wait for nothing but a printer.
func (r *Runner) PaperOnly(b *engine.Batch) []string {
	r.index = nil
	ids := []string{}
	for _, x := range r.check(b, "").Results {
		if rec := r.Store.Claims[x.ClaimID]; x.PaperOnly && (rec == nil || r.mayMail(rec, false) == nil) {
			ids = append(ids, x.ClaimID)
		}
	}
	return ids
}

func (r *Runner) mayMail(rec *Record, notReceived bool) error {
	switch rec.Status {
	case Mailed:
		if !notReceived {
			return fmt.Errorf("it was mailed on %s. Print it again only if the payer says it never came", rec.last().SentAt[:10])
		}
		return nil
	case NeedsPerson, WasRejected:
	case Sent:
		if !notReceived {
			return fmt.Errorf("it was sent in %s and has no answer yet", rec.last().FileName)
		}
	default:
		return fmt.Errorf("it is marked %s, so it is already on its way", rec.Status)
	}
	_, err := r.goAgain(rec, notReceived)
	return err
}

// Mailed writes down that a printed claim went out, so that it is not sent again.
// c is the claim as printed.
func (r *Runner) Mailed(c *engine.Claim, by string, notReceived bool) error {
	by = strings.TrimSpace(by)
	if by == "" {
		return fmt.Errorf("it needs the name of the person who mailed it")
	}
	if c == nil || c.ClaimID == "" || c.TripID == "" || len(c.Lines) == 0 {
		return fmt.Errorf("this file does not hold a printed claim")
	}
	a := &Attempt{SentAt: r.now().UTC().Format(time.RFC3339), Why: "mailed on paper", ApprovedBy: by, Answers: []Answer{}, Claim: c}
	if rec := r.Store.Claims[c.ClaimID]; rec != nil {
		if err := r.mayMail(rec, notReceived); err != nil {
			return fmt.Errorf("claim %s: %w", c.ClaimID, err)
		}
		a.Changes, a.Correction = Compare(rec.last().Claim, c), rec.last().Correction
	} else {
		for _, h := range r.Store.History() { // the trip may have gone out on another claim since it was printed
			if h.AgencyID == c.AgencyID && engine.MemberKey(h.MemberID) == engine.MemberKey(c.Payer.MemberID) {
				for _, id := range c.TripIDs() {
					if h.TripID == id {
						return fmt.Errorf("claim %s: trip %s is already on claim %s", c.ClaimID, id, h.ClaimID)
					}
				}
			}
		}
	}
	r.index = nil
	rec := r.record(c)
	rec.Attempts = append(rec.Attempts, a)
	rec.Status, rec.Reason, rec.Sources = Mailed, "", nil
	r.Store.note(r.now(), c.ClaimID, "mailed on paper by "+by)
	return r.Store.Save()
}

// goAgain says whether a claim that was sent before may go again, and whether
// that is because it was refused.
func (r *Runner) goAgain(rec *Record, notReceived bool) (refused bool, err error) {
	last := rec.last()
	if notReceived && len(last.Answers) == 0 && last.SentAt != "never" {
		if err := r.lost(last.FileName, rec.Status == Sent); err != nil {
			return false, err
		}
	}
	refused = last.SentAt == "never"
	if len(last.Answers) > 0 {
		status, _, _ := judge(last)
		refused = status == WasRejected
		notReceived = false // it was answered, so it did arrive
	}
	for _, a := range rec.round() {
		for _, n := range a.Answers {
			if n.Status == x12.Accepted && n.From == x12.FromPayer {
				return false, fmt.Errorf("the payer accepted claim %s at some point, so sending it again could bill twice", rec.ClaimID)
			}
		}
	}
	if !refused && !notReceived {
		return false, fmt.Errorf("claim %s was not refused. Send it again only if Office Ally says the file never came", rec.ClaimID)
	}
	return refused, nil
}
