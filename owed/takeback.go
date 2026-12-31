package owed

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Takeback is money a plan wants back, or has already taken out of a later
// payment. Insurance Code 843.350 and 1301.132, and 28 TAC 21.2818.
type Takeback struct {
	AgencyID   string `json:"agency_id"`
	ClaimID    string `json:"claim_id"`
	PayerID    string `json:"payer_id"`
	PayerName  string `json:"payer_name"`
	PlanKind   string `json:"plan_kind"`
	MoneyCame  string `json:"money_came_date"` // when the agency got the payment that is said to be too much
	Cents      int64  `json:"cents"`
	Taken      string `json:"taken_date,omitempty"`
	Notice     string `json:"notice_date,omitempty"` // when the plan's letter arrived
	NoNotice   bool   `json:"no_notice,omitempty"`   // a person looked, and there is none
	Reasons    *bool  `json:"notice_gives_reasons,omitempty"`
	Audit      bool   `json:"after_audit,omitempty"`
	Fraud      bool   `json:"fraud_alleged,omitempty"`
	Because    string `json:"because,omitempty"` // paid_twice, another_plan_first, not_covered, wrong_price or other
	OtherPaid  *bool  `json:"other_plan_paid,omitempty"`
	Appealed   string `json:"appealed_date,omitempty"`
	Decided    string `json:"appeal_decided_date,omitempty"`
	AppealWon  bool   `json:"appeal_won,omitempty"`
	ArrangedOn string `json:"repayment_arranged_date,omitempty"`
}

// TakebackResult says whether the plan may have the money, and until when to answer.
type TakebackResult struct {
	AgencyID      string   `json:"agency_id"`
	ClaimID       string   `json:"claim_id"`
	PayerID       string   `json:"payer_id"`
	AsOf          string   `json:"as_of"`
	Result        string   `json:"result"`
	Basis         string   `json:"basis,omitempty"`
	Cents         int64    `json:"cents"`
	BackCents     int64    `json:"back_cents"`          // what the plan has to give back now
	NoticeBy      string   `json:"notice_by,omitempty"` // the last day for the plan's letter
	AnswerBy      string   `json:"answer_by,omitempty"` // our last day to appeal or arrange repayment
	TakeFrom      string   `json:"take_from,omitempty"` // the first day the plan may take it
	Why           []string `json:"why"`
	Ask           []Ask    `json:"ask"`
	Letter        string   `json:"letter_draft,omitempty"`
	NeedsApproval bool     `json:"needs_approval"`
}

// TakebackRequest is a batch of them.
type TakebackRequest struct {
	AsOf      string     `json:"as_of,omitempty"`
	Takebacks []Takeback `json:"takebacks"`
}

// TakebackResponse has one result or one refusal for each.
type TakebackResponse struct {
	AsOf      string           `json:"as_of"`
	Results   []TakebackResult `json:"results"`
	NotJudged []Refusal        `json:"not_judged"`
}

var because = []string{"", "paid_twice", "another_plan_first", "not_covered", "wrong_price", "other"}

// AnswerTakebacks judges a whole batch.
func AnswerTakebacks(q TakebackRequest, today string) TakebackResponse {
	out := TakebackResponse{AsOf: cmp.Or(q.AsOf, today), Results: []TakebackResult{}, NotJudged: []Refusal{}}
	for _, x := range q.Takebacks {
		if r, err := x.Judge(out.AsOf); err != nil {
			out.NotJudged = append(out.NotJudged, Refusal{x.AgencyID, x.ClaimID, err.Error()})
		} else {
			out.Results = append(out.Results, *r)
		}
	}
	return out
}

func (t *Takeback) validate(asOf string) error {
	var bad []error
	say := func(f string, a ...any) { bad = append(bad, fmt.Errorf(f, a...)) }
	if _, ok := day(asOf); !ok {
		return errors.New("as_of must be a date like 2026-12-30")
	}
	for _, x := range [][2]string{{"agency_id", t.AgencyID}, {"claim_id", t.ClaimID}, {"payer_id", t.PayerID}, {"payer_name", t.PayerName}} {
		if strings.TrimSpace(x[1]) == "" {
			say("%s is empty", x[0])
		}
	}
	if !slices.Contains(planKinds, t.PlanKind) {
		say("plan_kind must be one of %s", strings.Join(planKinds, ", "))
	}
	if !slices.Contains(because, t.Because) {
		say("because must be left out or one of %s", strings.Join(because[1:], ", "))
	}
	if t.Cents <= 0 || t.Cents > 100_000_000 {
		say("cents must be between 1 and 100000000")
	}
	for _, x := range [][4]string{{"money_came_date", t.MoneyCame}, {"taken_date", t.Taken, "money_came_date", t.MoneyCame}, {"notice_date", t.Notice, "money_came_date", t.MoneyCame},
		{"appealed_date", t.Appealed, "notice_date", t.Notice}, {"appeal_decided_date", t.Decided, "appealed_date", t.Appealed}, {"repayment_arranged_date", t.ArrangedOn, "money_came_date", t.MoneyCame}} {
		if x[1] == "" {
			if x[0] == "money_came_date" {
				say("money_came_date is empty")
			}
			continue
		}
		if _, ok := day(x[1]); !ok {
			say("%s must be a date like 2026-12-30", x[0])
		} else if x[1] > asOf {
			say("%s is in the future", x[0])
		} else if x[2] != "" && x[3] == "" {
			say("%s needs %s", x[0], x[2])
		} else if x[2] != "" && x[1] < x[3] {
			say("%s is before %s", x[0], x[2])
		}
	}
	if t.Taken == "" && t.Notice == "" {
		say("there is neither a letter (notice_date) nor money taken (taken_date), so there is nothing to answer")
	}
	if t.NoNotice && t.Notice != "" {
		say("notice_date and no_notice contradict each other")
	}
	if t.AppealWon && t.Decided == "" {
		say("appeal_won needs appeal_decided_date")
	}
	return errors.Join(bad...)
}

// Judge says how one takeback stands on the day asOf.
func (t Takeback) Judge(asOf string) (*TakebackResult, error) {
	if err := t.validate(asOf); err != nil {
		return nil, err
	}
	r := &TakebackResult{AgencyID: t.AgencyID, ClaimID: t.ClaimID, PayerID: t.PayerID, AsOf: asOf, Cents: t.Cents, Why: []string{}, Ask: []Ask{}}
	why := func(f string, a ...any) { r.Why = append(r.Why, fmt.Sprintf(f, a...)) }
	person := func(code, say string) (*TakebackResult, error) {
		r.Result, r.Ask = "person", append(r.Ask, Ask{code, say})
		return r, nil
	}
	section, known := map[string]string{"texas_hmo": "843.350", "texas_ppo": "1301.132"}[t.PlanKind]
	switch {
	case t.PlanKind == "unknown":
		return person("plan_kind", "Who regulates the plan? A Texas insurance card says TDI or DOI. Otherwise ask the plan whether it is fully insured in Texas.")
	case !known:
		r.Result = "law_does_not_apply"
		why("The 180 days are in the laws for Texas HMOs and insurers, and this plan is neither. The contract decides, and without one the general law.")
		return r, nil
	case t.Fraud:
		return person("fraud", "The plan speaks of fraud or a false statement. Then none of these limits hold (28 TAC 21.2818(f)). Give it to a health care lawyer before anyone answers.")
	}
	r.Basis = "Texas Insurance Code " + section + " and 28 TAC 21.2818"
	taken := func(result string) {
		r.Result = result
		if t.Taken != "" {
			r.BackCents, r.NeedsApproval, r.Letter = t.Cents, true, t.letter(r)
		}
	}
	if t.Because == "paid_twice" {
		why("The plan says it paid twice. When the agency's own books show the same, ask a health care lawyer before keeping money only because the plan was late.")
	}
	if !t.Audit {
		r.NoticeBy = plus(t.MoneyCame, 180)
	}
	if t.Notice == "" {
		if !t.NoNotice {
			why("The plan took the money on %s. It may do that only after a letter that gives its reasons, and 45 days to answer.", t.Taken)
			switch {
			case t.Audit:
			case asOf <= r.NoticeBy:
				why("If none came, the plan has to give %s back. It can still send one until %s, and then ask again.", dollars(t.Cents), r.NoticeBy)
			default:
				why("That letter had to arrive by %s. If none did, the plan has to give %s back for good.", r.NoticeBy, dollars(t.Cents))
			}
			return person("notice", "Did a letter about this money come before it was taken? Look in the mail and on the plan's own page, and enter the day it came, or that there is none.")
		}
		why("The plan took the money on %s, and no letter about it came first.", t.Taken)
		if !t.Audit && asOf <= r.NoticeBy {
			why("It can still send one until %s, and then ask again.", r.NoticeBy)
		} else if !t.Audit {
			why("Its last day for a letter was %s, so it has no right to this money any more.", r.NoticeBy)
		}
		taken("taken_wrongly")
		return r, nil
	}
	if !t.Audit && t.Notice > r.NoticeBy {
		late := between(r.NoticeBy, t.Notice)
		why("The letter came on %s, %d days after the last day the law allows (%s, the 180th day after the money came). The plan has no right to this money any more.", t.Notice, late, r.NoticeBy)
		if late <= 7 {
			why("It is only a few days. Make sure on which day the money really reached the bank, because the 180 days run from that one.")
		}
		if t.Taken != "" {
			taken("taken_wrongly")
		} else {
			r.Result, r.NeedsApproval, r.Letter = "not_owed", true, t.letter(r)
		}
		return r, nil
	}
	if t.Audit {
		why("The plan calls it the end of an audit. Then the 180 days run differently: it had to announce the audit when the claim was due, pay in full, and finish within 180 days of getting the claim (Insurance Code 843.340, 28 TAC 21.2809). Ask it for those three dates.")
	}
	if t.Reasons != nil && !*t.Reasons {
		why("The letter does not name the claim, the amount and the reasons, or does not say that there is a right to appeal. The law asks for that, so this letter does not count.")
		if !t.Audit && asOf <= r.NoticeBy {
			why("The plan can still send a proper one until %s.", r.NoticeBy)
		}
		if t.Taken != "" {
			taken("taken_wrongly")
		} else {
			r.Result, r.NeedsApproval, r.Letter = "not_owed", true, t.letter(r)
		}
		return r, nil
	}
	if t.Because == "another_plan_first" && t.OtherPaid != nil && !*t.OtherPaid {
		return person("other_plan", "The plan says another one had to pay first, and that one has not paid. When the other plan is a Texas HMO or insurer too, this plan has to get its money there and not from the agency (28 TAC 21.2818(e)). Is it? Either way bill the other plan now, before its last day to file.")
	}
	r.AnswerBy = plus(t.Notice, 45)
	wait := 45
	if t.Audit {
		wait = 30
	}
	r.TakeFrom = plus(t.Notice, wait+1)
	open := t.Appealed != "" && t.Decided == ""
	if t.Appealed != "" {
		if t.Appealed > r.AnswerBy {
			why("The appeal went out on %s, after the 45th day (%s). The plan need not look at it.", t.Appealed, r.AnswerBy)
			open = false
		} else if t.Decided != "" {
			r.TakeFrom = max(r.TakeFrom, plus(t.Decided, 1))
		} else {
			r.TakeFrom = ""
		}
	}
	switch {
	case t.AppealWon:
		why("The plan agreed with the appeal on %s.", t.Decided)
		if t.Taken != "" {
			taken("taken_wrongly")
		} else {
			r.Result = "not_owed"
		}
	case t.ArrangedOn != "" && (t.Taken == "" || t.ArrangedOn <= t.Taken):
		r.Result = "lawful"
		why("Repayment was arranged on %s.", t.ArrangedOn)
	case t.Taken != "" && (open || t.Taken < r.TakeFrom):
		if open {
			why("The plan took the money on %s, while the appeal of %s is not decided. It has to wait for the end of every appeal.", t.Taken, t.Appealed)
		} else {
			why("The plan took the money on %s. The first day it could was %s.", t.Taken, r.TakeFrom)
		}
		if !open && asOf >= r.TakeFrom {
			// By now it could take the money lawfully. Asking for it back gains nothing.
			r.Result = "taken_too_early"
			why("That day has passed, so a demand would only move the money back and forth. Keep it in mind if the plan does this often.")
		} else {
			taken("taken_too_early")
		}
	case t.Taken != "":
		r.Result = "lawful"
		why("The letter came in time, and the plan waited long enough.")
	case open:
		r.Result = "appeal_open"
		why("The plan may take nothing until the appeal is decided.")
	case t.Decided != "" && !(t.Appealed > r.AnswerBy) && asOf < r.TakeFrom:
		r.Result = "answer_due"
		why("The appeal was lost on %s. Until %s the agency can still arrange how to pay it back. After that the plan may take it out of its next payments.", t.Decided, max(r.AnswerBy, t.Decided))
	case t.Decided != "":
		r.Result = "plan_may_take"
		why("The appeal was lost on %s. The plan may take the money out of its next payments.", t.Decided)
	case asOf <= r.AnswerBy:
		r.Result = "answer_due"
		why("Until %s the agency can appeal in writing, or arrange how to pay it back. After that the plan may take it out of its next payments.", r.AnswerBy)
	default:
		r.Result = "plan_may_take"
		why("Nobody answered by %s, so the plan may take the money out of its next payments.", r.AnswerBy)
	}
	return r, nil
}

// letter drafts the answer to the plan. A person reads it and decides.
func (t *Takeback) letter(r *TakebackResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "DRAFT - not to be sent without a person's approval\n\nTo: %s\nClaim: %s\nAmount: %s, received %s\n\n", t.PayerName, t.ClaimID, dollars(t.Cents), t.MoneyCame)
	late := r.NoticeBy != "" && t.Notice > r.NoticeBy
	switch {
	case t.Notice == "":
		fmt.Fprintf(&b, "On %s you took this amount out of a payment to us. We received no written notice of an overpayment before that.\n", t.Taken)
	case late:
		fmt.Fprintf(&b, "Your written notice reached us on %s. The 180th day after we received the payment was %s.\n", t.Notice, r.NoticeBy)
	case t.AppealWon:
		fmt.Fprintf(&b, "You decided our appeal in our favor on %s.\n", t.Decided)
	case t.Reasons != nil && !*t.Reasons:
		fmt.Fprintf(&b, "Your notice of %s does not give the specific claim, amount and reasons, or our right to appeal.\n", t.Notice)
	case t.Appealed != "" && t.Decided == "":
		fmt.Fprintf(&b, "We appealed your request of %s in writing on %s. The appeal is not decided, and you took the money on %s.\n", t.Notice, t.Appealed, t.Taken)
	default:
		fmt.Fprintf(&b, "Your notice reached us on %s, and you took the money on %s, before our 45 days to answer had passed.\n", t.Notice, t.Taken)
	}
	fmt.Fprintf(&b, "\n%s allow a plan to recover an overpayment only after a written notice with specific reasons, received by the 180th day after the payment, and not before the 45th day after that notice and the end of any appeal.\n\n", r.Basis)
	if t.Taken != "" {
		fmt.Fprintf(&b, "Please return %s, and send a corrected remittance.\n", dollars(t.Cents))
	} else {
		b.WriteString("Please withdraw the request, and take nothing out of our payments for it. This letter is also our written notice that we disagree, and our appeal.\n")
	}
	return b.String()
}
