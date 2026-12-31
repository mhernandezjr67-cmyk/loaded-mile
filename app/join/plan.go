package join

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	core "loadedmile/core/bridge"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
)

// planTerm is one term of a plan's contract, in the words of the person who read
// it or called. It counts for every ride of the agency's patients in that plan.
type planTerm struct {
	PayerID string      `json:"office_ally_payer_id"`
	What    string      `json:"what"` // the claims rules' name for it
	Yes     *bool       `json:"yes,omitempty"`
	Text    string      `json:"text,omitempty"`
	Days    int         `json:"days,omitempty"`
	From    engine.Date `json:"from,omitempty"` // the first and last day of a ride it is good for
	To      engine.Date `json:"to,omitempty"`
	Basis   string      `json:"basis"`
	By      string      `json:"by"`
	On      string      `json:"on"`
}

// The answers each term can have. A yes or no has none here.
var termWords = map[string][]string{
	engine.AskShared:  {engine.SharedGM, engine.SharedNone},
	engine.AskLetters: {engine.NoLetters, engine.PickupTwice},
	engine.AskForm:    {engine.Professional, engine.Institutional},
}

var termYesNo = []string{engine.AskAuth, engine.AskPCS, engine.AskNoTransport, engine.AskDenialFirst}

// howToSay tells a person how to write the answer.
func howToSay(what string) string {
	switch {
	case slices.Contains(termYesNo, what):
		return "yes or no"
	case termWords[what] != nil:
		return strings.Join(termWords[what], " or ")
	case what == engine.AskDeadline:
		return "the number of days"
	case what == engine.AskFilingCode:
		return "the claim filing code, such as CI for a commercial insurer or BL for Blue Cross"
	}
	return ""
}

func subjectOf(payer, what string) string { return "plan:" + payer + ":" + what }

// planAsk turns a hold about a plan into a question about the plan. Nil when the
// hold is about something else.
func planAsk(h engine.Hold) *ask {
	if h.Ask == nil || h.Ask.PayerID == "" || howToSay(h.Ask.What) == "" {
		return nil
	}
	return &ask{Code: "plan_term", Subject: subjectOf(h.Ask.PayerID, h.Ask.What), Actions: []string{"plan_says", "close"},
		Why:  h.Reason + " Answer in \"value\" with " + howToSay(h.Ask.What) + ", and say in \"words\" where it stands or who said it. It counts for every ride of this plan.",
		Body: map[string]any{"what": h.Ask.What, "office_ally_payer_id": h.Ask.PayerID, "payer_name": h.Ask.PayerName}}
}

// lackedAsk asks which care the first hospital did not have. Texas Medicaid wants
// to know it for a planned move to another hospital, and one of its health plans may
// not ask for an approval then. The crew's reason stands beside the question, but
// that a hospital lacked the care is for a person to say.
func (tr *Trip) lackedAsk(f *Facts, h engine.Hold) *ask {
	if h.Ask == nil || h.Ask.What != engine.AskLacked || slices.Contains(tr.Rec.Asked, "service_lacked") {
		return nil
	}
	why := h.Reason
	if f.MovedFor != "" {
		why += " The chart gives this reason for the move: " + f.MovedFor + "."
	}
	return &ask{Code: "service_lacked", Subject: "lacked", Actions: []string{"lacked", "had_it", "close"}, Body: map[string]any{"chart_says": f.MovedFor},
		Why: why + " Write in \"lacked\" what the first hospital did not have, such as cardiac surgery, and say in \"words\" who said so or which record. Answer had_it if it had the care."}
}

// readTerm checks a person's answer.
func readTerm(what, payer, who, today string, r Reply) (*planTerm, error) {
	f := func(k string) string { return strings.Join(strings.Fields(r.Fields[k]), " ") }
	p := &planTerm{PayerID: payer, What: what, From: engine.Date(f("from")), To: engine.Date(f("to")), Basis: strings.Join(strings.Fields(r.Words), " "), By: who, On: today}
	bad := func() (*planTerm, error) {
		return nil, no("need_value", "Say in \"value\" what the plan wants: %s.", howToSay(what))
	}
	switch v := f("value"); {
	case slices.Contains(termYesNo, what):
		if p.Yes = map[string]*bool{"yes": ptr(true), "no": ptr(false)}[strings.ToLower(v)]; p.Yes == nil {
			return bad()
		}
	case termWords[what] != nil:
		if p.Text = strings.ToLower(v); !slices.Contains(termWords[what], p.Text) {
			return bad()
		}
	case what == engine.AskDeadline:
		n, err := strconv.Atoi(v)
		if p.Days = n; err != nil || n < 1 || n > 1100 {
			return bad()
		}
	case what == engine.AskFilingCode:
		if p.Text = strings.ToUpper(v); !engine.FilingCode(p.Text) {
			return bad()
		}
	}
	for _, d := range []engine.Date{p.From, p.To} {
		if d != "" && !d.Valid() {
			return nil, no("bad_date", "Write from and to like 2026-01-31.")
		}
	}
	if p.From != "" && p.To != "" && p.To < p.From {
		return nil, no("bad_date", "The last day comes before the first.")
	}
	if len(p.Basis) < 4 {
		return nil, no("need_words", "Say in \"words\" what it rests on, such as a page of the contract or a call.")
	}
	return p, nil
}

// onPayer lays a term over a payer on a trip. What the setup says, or what a
// trip's own record says with its source, is never overruled.
func (p *planTerm) onPayer(x *engine.Payer, day engine.Date) {
	if x.OfficeAllyID != p.PayerID || p.From != "" && day < p.From || p.To != "" && day > p.To {
		return
	}
	if p.What == engine.AskFilingCode {
		if !engine.FilingCode(x.FilingCode) {
			x.FilingCode = p.Text
		}
		return
	}
	c := engine.Contract{}
	if x.Contract != nil {
		c = *x.Contract
	}
	switch p.What {
	case engine.AskAuth:
		if c.AuthForNonEmergency != nil {
			return
		}
		c.AuthForNonEmergency = p.Yes
	case engine.AskPCS:
		if c.PCSForNonEmergency != nil {
			return
		}
		c.PCSForNonEmergency = p.Yes
	case engine.AskNoTransport:
		if c.PaysNoTransport != nil {
			return
		}
		c.PaysNoTransport = p.Yes
	case engine.AskDenialFirst:
		if c.DenialFirst != nil {
			return
		}
		c.DenialFirst = p.Yes
	case engine.AskShared:
		if c.SharedRide != "" {
			return
		}
		c.SharedRide = p.Text
	case engine.AskLetters:
		if c.LettersNoTransport != "" {
			return
		}
		c.LettersNoTransport = p.Text
	case engine.AskForm:
		if c.ClaimForm != "" {
			return
		}
		c.ClaimForm = p.Text
	case engine.AskDeadline:
		if c.FilingLimitDays != nil {
			return
		}
		c.FilingLimitDays = ptr(p.Days)
	default:
		return
	}
	from := map[string]string{p.What: p.Basis + " (" + p.By + ", " + p.On + ")"}
	for k, v := range c.TermSources {
		from[k] = v
	}
	c.TermSources = from
	x.Contract = &c
}

// planTerms are the terms people have given at this agency, the newest first, so
// a later answer for the same days goes before an earlier one.
func (t *Tx) planTerms() ([]planTerm, error) {
	if t.terms != nil {
		return *t.terms, nil
	}
	raws, err := rowsOf[[]byte](t, "SELECT body FROM plan_terms WHERE agency_id=$1 ORDER BY term_id DESC", t.Agency.AgencyID)
	if err != nil {
		return nil, err
	}
	out := []planTerm{}
	for _, raw := range raws {
		var p planTerm
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	t.terms = &out
	return out, nil
}

// planSays keeps a person's answer about a plan.
func (tr *Trip) planSays(who string, what, payer string, r Reply) error {
	t := tr.t
	p, err := readTerm(what, payer, who, t.Today, r)
	if err != nil {
		return err
	}
	t.terms = nil
	tr.Rec.Changed = true
	// Two trips may have asked at the same moment. They wake by themselves.
	if err := t.exec("UPDATE asks SET closed_at=$4, closed_by=$3, action='settled itself' WHERE agency_id=$1 AND code='plan_term' AND subject='prepare:' || $2 AND closed_at IS NULL", t.Agency.AgencyID, subjectOf(payer, what), who, t.Now); err != nil {
		return err
	}
	return t.exec("INSERT INTO plan_terms (agency_id, payer_id, what, body, at) VALUES ($1,$2,$3,$4,$5)", t.Agency.AgencyID, payer, what, mustJSON(p), t.Now)
}

// askedAbout gives the trip on which a question about a plan is open now. Every
// other trip waits for that answer and asks nobody.
func (t *Tx) askedAbout(subject string) (trip string, err error) {
	_, err = t.one("SELECT trip_id FROM asks WHERE agency_id=$1 AND code='plan_term' AND subject='prepare:' || $2 AND closed_at IS NULL ORDER BY opened_at LIMIT 1", []any{t.Agency.AgencyID, subject}, &trip)
	return
}

// askPlans sorts the questions about plans into the ones to ask and the ones
// that somebody is being asked already.
func (tr *Trip) askPlans(plans []ask) (need []ask, err error) {
	tr.Rec.WaitsFor = nil
	for _, q := range plans {
		if q.Code != "plan_term" { // about this ride alone
			need = append(need, q)
			continue
		}
		on, err := tr.t.askedAbout(q.Subject)
		if err != nil {
			return nil, err
		}
		if tr.Rec.WaitsFor = append(tr.Rec.WaitsFor, q.Subject); on == "" || on == tr.ID {
			need = append(need, q)
		}
	}
	if len(tr.Rec.WaitsFor) > 0 {
		tr.wake(tr.t.Now.Add(time.Hour))
	}
	return need, nil
}

// waitForPlan looks at the trip again once every question it waits for is settled.
func (tr *Trip) waitForPlan() error {
	for _, s := range tr.Rec.WaitsFor {
		on, err := tr.t.askedAbout(s)
		if err != nil {
			return err
		}
		if on != "" {
			tr.wake(tr.t.Now.Add(time.Hour))
			return nil
		}
	}
	if tr.Rec.WaitsFor == nil {
		return nil
	}
	if tr.Stage != InCore {
		tr.Rec.WaitsFor, tr.Rec.Changed = nil, true
		return nil
	}
	// Core has the trip and stopped at a later payer's claim. It may send that again.
	by := ""
	terms, err := tr.t.planTerms()
	if err != nil {
		return err
	}
	for i := range terms {
		if by == "" && slices.Contains(tr.Rec.WaitsFor, subjectOf(terms[i].PayerID, terms[i].What)) {
			by = terms[i].By
		}
	}
	tr.Rec.WaitsFor, tr.Rec.SendAgain = nil, by
	return tr.keepFromCore()
}

// keepFromCore notes that what is new in the trip, such as a plan's term, is
// nothing core has to hear. Otherwise core would start over at the next change.
func (tr *Trip) keepFromCore() error {
	f, err := tr.facts()
	if err != nil {
		return err
	}
	body, err := tr.forCore(f)
	if err != nil {
		return err
	}
	tr.Rec.GivenSum = sum(string(body))
	return nil
}

// askLaterPlan asks what a later payer's plan wants when only that stops its
// claim. Core asks about the refused claim meanwhile, and nobody sees that
// question: it goes on by itself when the answer is there.
func (tr *Trip) askLaterPlan() error {
	if len(tr.plans) == 0 {
		return nil
	}
	need, err := tr.askPlans(tr.plans)
	if err != nil {
		return err
	}
	for _, q := range need {
		q.Subject = "prepare:" + q.Subject
		if err := tr.t.ask(tr.ID, q); err != nil {
			return err
		}
	}
	return tr.save()
}

// sendAgain lets core send the claims whose plan has been settled, in the name of
// the person who settled it.
func (a *App) sendAgain(ctx context.Context, agency string, tasks []core.Task) (did int, err error) {
	for _, k := range tasks {
		if k.Reason != "claim_rejected" {
			continue
		}
		by := ""
		if err := a.In(ctx, agency, func(t *Tx) error {
			_, err := t.one("SELECT coalesce(record->>'send_again','') FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{agency, k.TripID}, &by)
			return err
		}); err != nil {
			return did, err
		}
		if by == "" {
			continue
		}
		if err := a.In(ctx, agency, func(t *Tx) error { // whatever happens, only once: after that a person looks
			tr, err := t.trip(k.TripID)
			if err != nil || tr == nil {
				return err
			}
			tr.Rec.SendAgain = ""
			return tr.save()
		}); err != nil {
			return did, err
		}
		people := a.agency(agency).People
		i := slices.IndexFunc(people, func(p parts.Person) bool { return p.Name == by })
		if i < 0 {
			continue
		}
		if err := a.answerCore(ctx, agency, k.ID, &people[i], Reply{Action: "resend", Words: "The plan's terms are on file now."}); err != nil {
			if _, ok := parts.IsRefused(err); !ok {
				return did, err
			}
			continue
		}
		did++
	}
	return did, nil
}
