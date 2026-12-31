package join

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
)

// This file puts compliance's own work in front of people: sampled claims to
// read, months that look unusual, names on the exclusion list, and money to give
// back before its deadline. None of it holds up a claim or a trip.

const (
	dutyCode = "compliance_"
	duty     = "duty:" // starts the subject of every such question
	dutyRest = 7       // days before a reminder that changed nothing comes back
)

var dutyActions = map[string][]string{"sample": {"claim_is_right", "claim_is_wrong"}, "pattern": {"explained"}, "refund": {"return_it"}, "exclusion": {"different_person", "same_person"}}

// duties runs once a day for each agency.
func (a *App) duties(ctx context.Context, agency string) (did int, err error) {
	today := ""
	if err := a.In(ctx, agency, func(t *Tx) error {
		last, err := t.cursor("duties")
		if last != t.Today {
			today = t.Today
		}
		return err
	}); err != nil || today == "" {
		return 0, err
	}
	list, err := a.Guard.Duties(agency, today)
	if err != nil {
		return 0, err
	}
	return 1, a.In(ctx, agency, func(t *Tx) error {
		keep := []string{}
		for _, d := range list {
			q := ask{Code: dutyCode + d.Kind, Subject: duty + d.Ref, Why: d.Why, Cents: d.Cents, Actions: dutyActions[d.Kind], Body: map[string]any{"ref": d.Ref, "claim_id": d.ClaimID, "due_date": d.Due}}
			keep = append(keep, q.Code+"|"+q.Subject)
			var lately bool
			if err := t.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM asks WHERE agency_id=$1 AND code=$2 AND subject=$3 AND closed_at > $4 AND closed_by <> 'the program')", agency, q.Code, q.Subject, t.Now.AddDate(0, 0, -dutyRest)).Scan(&lately); err != nil {
				return err
			}
			if lately {
				continue
			}
			if err := joinErr(t.ask(d.TripID, q), // the days left change, so the words do too
				t.exec("UPDATE asks SET why=$4 WHERE agency_id=$1 AND code=$2 AND subject=$3 AND closed_at IS NULL AND why<>$4", agency, q.Code, q.Subject, q.Why)); err != nil {
				return err
			}
		}
		return joinErr(t.exec("UPDATE asks SET closed_at=$3, closed_by='the program', action='settled itself' WHERE agency_id=$1 AND closed_at IS NULL AND subject LIKE $2 || '%' AND NOT (code || '|' || subject) = ANY($4)", agency, duty, t.Now, keep),
			t.setCursor("duties", today))
	})
}

// answerDuty carries out an answer to one of these questions. The person's own
// name goes into compliance's log.
func (t *Tx) answerDuty(tr *Trip, kind, ref, claim string, cents int64, who *parts.Person, r Reply) error {
	agency := t.Agency.AgencyID
	if kind != "refund" {
		if err := t.a.Guard.Settle(&parts.DutyAnswer{Today: t.Today, AgencyID: agency, Kind: kind, Ref: ref, Person: who.Name, Action: r.Action, Words: r.Words, Fields: r.Fields}); err != nil {
			return err
		}
		if err := t.setCursor("duties", ""); err != nil { // what follows, such as money to return, is asked today
			return err
		}
	}
	if tr == nil {
		return nil
	}
	if kind == "refund" {
		if !who.Can("refund") {
			return &parts.Refused{Status: 403, Code: "not_approver", Text: "You may not decide this."}
		}
		var payer string
		if ok, err := t.one("SELECT payer_id FROM filings WHERE agency_id=$1 AND filing_id=$2", []any{agency, claim}, &payer); err != nil || !ok {
			return joinErr(err, errors.New("no such claim"))
		}
		no, err := tr.payerNumber(payer)
		if err != nil {
			return err
		}
		ours, err := t.knownAs(tr.ID, payer)
		if err != nil {
			return err
		}
		ride, err := tr.whichRide(payer)
		if err != nil {
			return err
		}
		// Nobody else owes money that was billed by mistake, so it is written off as it leaves.
		if _, err := t.book("refund:"+ref, tr.ID, "refund_after_review", t.Today, payer+" "+ref, entry{"written_off", cents}, entry{"bank", -cents}); err != nil {
			return err
		}
		id := "refund-" + ref
		if err := joinErr(t.send("letter", id, tr.ID, parts.Letter{LetterID: id, Kind: "refund", AgencyID: agency, NPI: t.Agency.Billing.NPI, ClaimNumber: ours, PayerID: t.Agency.Payer(payer).OfficeAllyID, PayerClaim: no, AmountCents: cents, Text: "We found an error in our own review of this claim. " + r.Words + ride}),
			t.send("compliance_extra", id+"-done", tr.ID, parts.Extra{Today: t.Today, AgencyID: agency, TripID: tr.ID, ClaimID: claim, Ref: ref, Cents: cents, Decision: "returned", ID: ref, Person: who.Name, Words: r.Words})); err != nil {
			return err
		}
	}
	return joinErr(tr.step(who.Name, dutyCode+kind+"."+r.Action, map[string]any{"about": ref, "words": r.Words, "cents": cents}), tr.save())
}

// extra tells compliance about money a payer seems to have paid too much, or
// what a person decided about it. Its 60-day clock runs from what it hears here.
func (tr *Trip) extra(payer, id, why, decision, person, words string, cents int64) error {
	t := tr.t
	p := t.Agency.Payer(payer)
	if p == nil {
		return fmt.Errorf("no payer %q", payer)
	}
	claim, err := t.knownAs(tr.ID, payer)
	if err != nil {
		return err
	}
	if tr.Rec.Extra == nil {
		tr.Rec.Extra = map[string]string{}
	}
	if tr.Rec.Extra[payer] = id; decision != "" {
		delete(tr.Rec.Extra, payer)
	}
	return t.send("compliance_extra", "extra-"+id+"-"+decision, tr.ID, parts.Extra{Today: t.Today, AgencyID: t.Agency.AgencyID, TripID: tr.ID, ClaimID: claim, Payer: p.Name, PayerKind: p.Kind, Why: why, Cents: cents, Decision: decision, ID: id, Person: person, Words: words})
}

// extraGone asks for a person's word when money we wanted to give back is no
// longer extra, usually because the payer took it back itself. Compliance closes
// nothing on a program's word alone.
func (tr *Trip) extraGone(still map[string]bool) (out []ask) {
	payers := []string{}
	for p := range tr.Rec.Extra {
		if !still[p] {
			payers = append(payers, p)
		}
	}
	slices.Sort(payers)
	for _, p := range payers {
		out = append(out, ask{Code: "refund_gone", Subject: p, Why: tr.t.Agency.Payer(p).Name + " seemed to have paid too much, and after its latest answer the books show nothing extra. Confirm that nothing is left to return.", Actions: []string{"nothing_to_return"}, Body: map[string]any{"payer_id": p}})
	}
	return
}

func refundWarning(p *parts.Payer) string {
	out := " If this money is owed, it must go back within 60 days of the day you know it."
	if p.Kind != engine.Medicare {
		out = " " + parts.NotConfirmed
	}
	return out
}

func trimDuty(code string) (string, bool) {
	if code == "compliance_question" {
		return "", false
	}
	return strings.CutPrefix(code, dutyCode)
}
