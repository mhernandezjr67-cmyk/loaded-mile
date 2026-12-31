package join

import (
	"context"
	"encoding/base64"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/claims/paper"
)

// Some claims a payer takes only on paper, such as what Medicare did not pass on
// to Texas Medicaid. The program fills in the form. A person prints it, signs what
// must be signed, adds the papers and mails it, and says so here. From then on the
// claim is like any other that a payer has.

// toMail puts a claim in a person's hands instead of the next file.
func (tr *Trip) toMail(f *filing, c *engine.Claim, why string) error {
	f.Status, f.Rec, f.Refusals, f.Joined = "needs_person", nil, []string{}, ""
	if f.Frequency == "7" {
		why += " It takes the place of the payer's claim " + f.PayerNo + "."
	}
	why = strings.TrimSuffix(why, " Print it (claims print).") + " The form is ready to print. Mail it, then say so here."
	return joinErr(tr.t.saveFiling(f), tr.step("claims", "claim.on_paper", map[string]any{"claim_id": f.ID}),
		tr.t.ask(tr.ID, ask{Code: "mail_claim", Subject: "filing:" + f.ID, Why: why, Cents: c.TotalCents, Actions: []string{"mailed", "give_up"},
			Body: map[string]any{"claim_id": f.ID, "payer_id": f.Payer, "form": "/v1/agencies/" + tr.t.Agency.AgencyID + "/claims/" + f.ID + "/paper"}}))
}

// mailed is a person's word that the form is in the mail.
func (tr *Trip) mailed(who, claim, words string) error {
	t := tr.t
	list, err := t.filings("filing_id=$2 AND status='needs_person'", claim)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return no("not_waiting", "Claim %s is not waiting to be mailed.", claim)
	}
	f := list[0]
	group, trips, err := t.withRiders(f, tr)
	if err != nil {
		return err
	}
	c, why, err := tr.onForm(f, group, trips)
	if err != nil {
		return err
	}
	if c == nil {
		return no("held", "The claims rules hold it now, so it should not be mailed: %s", why)
	}
	f.Status, f.SentOn = "accepted", t.Today // nobody at the payer's front door says that a letter came
	f.Rec = &flow.Record{ClaimID: f.Engine, AgencyID: t.Agency.AgencyID, TripID: tr.ID, Status: flow.Mailed, Attempts: []*flow.Attempt{{SentAt: t.Now.UTC().Format(time.RFC3339), Why: "mailed on paper", ApprovedBy: who, Answers: []flow.Answer{}, Claim: c}}}
	tr.Rec.Money = true
	tr.wake(t.Now.AddDate(0, 0, t.Agency.Payer(f.Payer).PayDays+30))
	if err := joinErr(t.saveFiling(f), tr.step(who, "claim.mailed", map[string]any{"claim_id": f.ID, "words": words})); err != nil {
		return err
	}
	return t.follow(f, trips)
}

// onForm is the claim that a form in the mail carries: one ride, or a whole day.
func (tr *Trip) onForm(f *filing, group []*filing, trips map[string]*Trip) (*engine.Claim, string, error) {
	if len(group) == 1 && (f.Frequency != "7" || tr.t.Agency.Payer(f.Payer).AcceptsReplacement) {
		return tr.claimNow(f.Cover)
	}
	lead, c, why, err := tr.t.dayClaim(group, trips)
	if err != nil || c == nil {
		return nil, why, err
	}
	if lead != f {
		return nil, "The order of the day's rides has changed.", nil
	}
	return c, "", nil
}

// PaperClaim is a filled form.
type PaperClaim struct {
	ClaimID string   `json:"claim_id"`
	TripID  string   `json:"trip_id"`
	Payer   string   `json:"payer"`
	Sheets  int      `json:"sheets"`
	ByHand  []string `json:"by_hand"` // what a person must still write, sign or attach
	PDF     string   `json:"pdf_base64"`

	Claim *engine.Claim `json:"claim"` // what stands on it
}

// Paper fills in the form for one claim that waits to be mailed.
func (a *App) Paper(ctx context.Context, agency, claim string) (out *PaperClaim, err error) {
	err = a.In(ctx, agency, func(t *Tx) error {
		list, err := t.filings("filing_id=$2 AND status='needs_person'", claim)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return &parts.Refused{Status: 404, Code: "not_found", Text: "No such claim waits to be mailed."}
		}
		f := list[0]
		tr, err := t.trip(f.Trip)
		if err != nil {
			return err
		}
		p := t.Agency.Payer(f.Payer)
		group, trips, err := t.withRiders(f, tr)
		if err != nil {
			return err
		}
		c, why, err := tr.onForm(f, group, trips)
		if err != nil {
			return err
		}
		if c == nil {
			return no("held", "The claims rules hold it: %s", why)
		}
		if tr.onPaper[c.ClaimID] == "" && (f.Frequency != "7" || p.AcceptsReplacement) {
			return no("not_paper", "This claim goes in a file, not on paper.")
		}
		if p.PaperAddress == nil {
			return no("no_address", "Enter where %s takes paper claims: paper_address of that payer in the setup.", p.Name)
		}
		x := *c
		x.ClaimID = f.ID // the number every payer sees
		if f.Frequency == "7" {
			x.Frequency, x.OriginalNumber = "7", f.PayerNo
		}
		o := &paper.Office{Payers: map[string]paper.Address{p.OfficeAllyID: *p.PaperAddress}, Agencies: map[string]paper.Signer{t.Agency.AgencyID: t.Agency.PaperSigner}}
		if s := o.Agencies[t.Agency.AgencyID]; s.Phone == "" {
			s.Phone = t.Agency.Phone
			o.Agencies[t.Agency.AgencyID] = s
		}
		form := paper.Fill(&x, o, engine.Date(t.Today))
		if len(form.Errors) > 0 {
			return no("does_not_fit", "The form cannot be filled in: %s", strings.Join(form.Errors, " "))
		}
		out = &PaperClaim{ClaimID: f.ID, TripID: f.Trip, Payer: p.Name, Sheets: len(form.Pages), ByHand: form.ByHand, PDF: base64.StdEncoding.EncodeToString(paper.PDF(form.Pages, o.Offset)), Claim: &x}
		return nil
	})
	return
}
