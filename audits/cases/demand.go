package cases

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"loadedmile/audits/rules"
)

// demand follows the money: what is owed, what stops it from being taken, and the
// days for each appeal.
func (l *looker) demand() {
	d := l.first("demanded")
	if d == nil {
		l.beforeDemand()
		return
	}
	l.v.Check = l.checkSample(d.Sample, d.Cents)
	l.money(d)
	switch l.c.Payer {
	case "medicare":
		l.medicare(d)
	case "texas_medicaid":
		l.texas(d)
	default:
		l.plan(d)
	}
	l.papers(d)
}

// beforeDemand gives the appeal days when claims were denied and no demand came: for
// claims reviewed before payment, and for Texas reviews.
func (l *looker) beforeDemand() {
	r := l.c.last("results")
	if r == nil || l.overNow(nil) == 0 && !l.denied() {
		return
	}
	switch l.c.Payer {
	case "medicare":
		if !l.c.Prepay {
			l.say("know", "await_demand", "", "The findings are not a demand yet. The days for an appeal and for paying count from the demand letter.")
			return
		}
		l.say("know", "count_from_remittance", "appeal.redetermination", "These claims were denied before payment. The appeal counts from the remittance that shows the denial; until that day is written down as the results letter's arrival, the letter's own date is used.")
		l.appeals(r, r)
	case "texas_medicaid":
		if l.c.Reviewer == "tx_oig_audit" {
			on := rules.Add(cmp.Or(r.ReceivedOn, r.On), rules.Get("texas.audit_draft").Days)
			if r.DueOn != "" {
				on = min(on, r.DueOn)
			}
			done := ""
			if e := l.c.last("rebutted"); e != nil {
				done = e.On
			}
			l.due("may", "draft_answer", "texas.audit_draft", "Answer the draft report, or ask for an informal appeal", on, done)
			return
		}
		l.simpleAppeals(r, "texas.review_appeal", []string{"first", "second"})
	default:
		l.simpleAppeals(r, "", []string{"first", "second"})
	}
}

func (l *looker) denied() bool {
	return slices.ContainsFunc(l.v.Claims, func(n Now) bool { return n.Outcome != "" && n.Outcome != "allowed" })
}

// principal is what the demand is worth after the decisions so far.
// known is false when a decision changed claims and nobody can tell yet by how much.
func (l *looker) principal(d *Event) (cents int64, estimated, known bool) {
	known = true
	cents = d.Cents
	for _, e := range l.c.Events {
		if e.Type != "decided" {
			continue
		}
		switch e.Outcome {
		case "reversed":
			if len(e.ClaimIDs) == 0 {
				cents, estimated, known = 0, false, true
				continue
			}
			fallthrough
		case "partly":
			if e.Cents > 0 {
				cents, estimated, known = min(cents, e.Cents), false, true
				continue
			}
			// The decision changed claims and gave no new amount, so it is worked out.
			switch {
			case d.Sample == nil:
				cents, estimated = max(0, min(cents, l.overNow(nil))), true
			case l.v.Check.Found:
				cents, estimated = max(0, min(cents, l.v.Check.NowCents)), true
			default: // how the reviewer projects is not known, so nor is the new amount
				known = false
			}
		}
	}
	return cents, estimated, known
}

func (l *looker) money(d *Event) {
	m := &Money{DemandCents: d.Cents}
	l.v.Money = m
	known := false
	m.PrincipalCents, m.Estimated, known = l.principal(d)
	if !known {
		l.say("act", "new_amount_unknown", "sample.papers", "The decision changed claims, and no letter with the new amount is written down yet. How the reviewer projects is not known either, so the old amount stands here until the letter comes. Ask for it.")
	} else if m.Estimated {
		l.say("act", "new_amount", "", "The decision changed claims, and no letter with the new amount is written down yet. %s is worked out here. Hold the letter against it when it comes.", Dollars(m.PrincipalCents)).Cents = m.PrincipalCents
	}
	type move struct {
		on    string
		cents int64
	}
	var moves []move
	for _, e := range l.c.Events {
		if e.On > l.today {
			continue
		}
		switch e.Type {
		case "paid":
			m.PaidCents += e.Cents
			moves = append(moves, move{e.On, e.Cents})
		case "recouped":
			m.RecoupedCents += e.Cents
			moves = append(moves, move{e.On, e.Cents})
		case "given_back":
			m.GivenBackCents += e.Cents
			moves = append(moves, move{e.On, -e.Cents})
		}
	}
	principal, interest := m.PrincipalCents, int64(0)
	take := func(c int64) { // to interest first, then to principal
		if c > 0 {
			n := min(c, interest)
			interest -= n
			c -= n
		}
		principal -= c
	}
	i := 0
	if l.c.Payer == "medicare" {
		rate, known := rules.InterestOn(d.On)
		m.RatePct, m.RateFrom = rate.Rate, rate.Source
		if d.RatePct > 0 {
			if known && math.Abs(d.RatePct-rate.Rate) > 0.0005 {
				l.say("act", "rate_differs", "demand.interest", "The letter names %.3f percent interest. The rate in force on %s was %.3f percent (%s).", d.RatePct, d.On, rate.Rate, rate.Source)
			}
			m.RatePct, m.RateFrom = d.RatePct, "the demand letter"
		} else if !known {
			l.say("know", "rate_unsure", "demand.interest", "The interest rate changes each quarter, and the one for %s is not in the table. %.3f percent is used until the letter's own rate is written down.", d.On, m.RatePct)
		}
		for day := rules.Add(d.On, 30); ; day = rules.Add(day, 30) {
			for ; i < len(moves) && moves[i].on < day; i++ {
				take(moves[i].cents)
			}
			period := int64(math.Round(float64(max(principal, 0)) * m.RatePct / 100 / 12))
			if day > l.today {
				if m.NextInterestOn = day; period == 0 {
					m.NextInterestOn = ""
				}
				m.NextInterest = period
				break
			}
			interest += period
			m.InterestCents += period
		}
	}
	for ; i < len(moves); i++ {
		take(moves[i].cents)
	}
	m.BalanceCents = principal + interest
	if m.BalanceCents < 0 {
		m.NextInterestOn, m.NextInterest = "", 0
		r := l.say("act", "money_back", "demand.interest", "%s more was collected than is owed. Ask for it back.", Dollars(-m.BalanceCents))
		r.Cents = -m.BalanceCents
		if m.RecoupedCents > 0 && l.c.Payer == "medicare" {
			r.Text += " Medicare also owes interest on money it took against the agency's will and has to give back after a judge or a later level decides for the agency (42 CFR 405.378)."
		}
	}
}

func (l *looker) decision(level string) (asked, decided *Event) {
	for i := range l.c.Events {
		e := &l.c.Events[i]
		if e.Level != level {
			continue
		}
		if e.Type == "appealed" {
			asked, decided = e, nil
		} else if e.Type == "decided" {
			decided = e
		}
	}
	return asked, decided
}

func (l *looker) medicare(d *Event) {
	m := l.v.Money
	paidOff := func() string {
		if m.BalanceCents > 0 {
			return ""
		}
		if e := l.c.last("paid", "recouped"); e != nil {
			return e.On
		}
		return ""
	}()
	mark := func(kind, code, id, what, done string) *Due {
		return l.due(kind, code, id, what, rules.Add(d.On, rules.Get(id).Days-1), done) // day 1 is the date on the letter
	}
	a1, d1 := l.decision("redetermination")
	a2, d2 := l.decision("reconsideration")
	rebut := ""
	if e := l.c.last("rebutted"); e != nil {
		rebut = e.On
	}
	first := ""
	if a1 != nil {
		first = a1.On
	}
	if !l.c.NoStop {
		mark("may", "stop_first", "demand.stop_first", "Have the first appeal there, so that no money is taken", first)
	}
	if m.PrincipalCents > 0 || a1 == nil {
		if rebut != "" || a1 == nil {
			mark("may", "rebuttal", "demand.rebuttal", "Send a rebuttal, if there is a reason the money should not be taken yet", rebut)
		}
		if a1 == nil || paidOff != "" {
			mark("may", "pay_free", "demand.no_interest", "Pay in full without interest", paidOff)
		}
	}
	l.appeals(d, l.first("demanded"))

	// What stops the money from being taken.
	t := &Taking{State: "not_yet"}
	l.v.Taking = t
	set := func(state, from, why, id string) {
		t.State, t.From, t.Why = state, from, why
		if id != "" {
			t.Source, t.URL = rules.Get(id).Source, rules.Get(id).URL
		}
		if state == "may" && from > l.today {
			t.State = "not_yet"
		}
	}
	id := "demand.recoup"
	if l.c.NoStop {
		id = "demand.recoup_other"
	}
	start := rules.Add(d.On, rules.Get(id).Days-1)
	set("may", start, rules.Get(id).Text, id)
	if l.c.NoStop {
		l.plans(t)
		return
	}
	if a1 != nil {
		why := "The first appeal runs."
		if a1.On > rules.Add(d.On, rules.Get("demand.stop_first").Days-1) {
			why += " It arrived after day 30, so money may have been taken before it. That stays taken until the decision."
		}
		set("stopped", a1.On, why, "demand.stop_first")
	}
	if d1 != nil {
		switch d1.Outcome {
		case "reversed":
			set("nothing", d1.On, "The first appeal was won.", "demand.stop_first")
		case "withdrawn":
			set("may", d1.On, "The first appeal was withdrawn, so the money may be taken at once.", "demand.stop_second")
		case "dismissed":
			set("may", d1.On, "The first appeal was dismissed, so the money may be taken again.", "demand.stop_second")
		case "remanded":
			set("stopped", d1.On, "The first appeal goes on.", "demand.stop_first")
		default:
			from := cmp.Or(d1.RevisedOn, d1.On)
			again := rules.Add(from, rules.Get("demand.stop_second").Days)
			set("may", again, "The first decision left something to pay. "+rules.Get("demand.stop_second").Text, "demand.stop_second")
			done := ""
			if a2 != nil {
				done = a2.On
			}
			l.due("may", "stop_second", "demand.stop_second", "Have the second appeal there, so that no money is taken", rules.Add(again, -1), done)
		}
	}
	if a2 != nil {
		set("stopped", a2.On, "The second appeal runs.", "demand.stop_second")
	}
	if d2 != nil {
		switch d2.Outcome {
		case "reversed":
			set("nothing", d2.On, "The second appeal was won.", "demand.after_second")
		case "remanded":
			set("stopped", d2.On, "The case went back to the first level, and the appeal goes on.", "demand.stop_first")
		default:
			set("may", d2.On, rules.Get("demand.after_second").Text, "demand.after_second")
		}
	}
	if m.PrincipalCents > 0 && a1 == nil && m.BalanceCents > 0 && l.c.last("plan_asked") == nil {
		l.due("watch", "treasury", "demand.treasury", "The debt may go to the Treasury for collection", rules.Add(d.On, rules.Get("demand.treasury").Days-1), "")
	}
	l.plans(t)
}

// plans lets a payment plan, or nothing left to pay, come before everything else.
func (l *looker) plans(t *Taking) {
	if m := l.v.Money; m.BalanceCents <= 0 {
		*t = Taking{State: "nothing", Why: "Nothing is owed."}
		return
	}
	switch p := l.c.last("plan_asked", "plan_approved", "plan_refused"); {
	case p == nil:
	case p.Type == "plan_approved":
		*t = Taking{State: "plan", From: p.On, Why: "A payment plan runs. As long as every payment is on time, nothing else is taken.", Source: t.Source, URL: t.URL}
	case p.Type == "plan_asked":
		*t = Taking{State: "plan", From: p.On, Why: "A payment plan was asked for. Collection mostly waits while it is decided.", Source: t.Source, URL: t.URL}
	}
}

// appeals works out the days of the five Medicare levels from the letters that
// start them.
func (l *looker) appeals(start, demand *Event) {
	from := start
	for i, level := range levels {
		r := rules.Get("appeal." + level)
		got := from.ReceivedOn
		if got == "" {
			got = rules.Add(from.On, r.ReceiptDays)
		}
		by := rules.Add(got, r.Days)
		asked, decided := l.decision(level)
		done := ""
		if asked != nil {
			done = asked.On
		}
		disputed := l.disputed(asked)
		a := &Appeal{Level: level, Name: r.Name, State: "open", By: by, DisputedCents: disputed}
		l.v.Appeal = a
		d := l.due("may", level, "", r.Name+": the last day it can arrive", by, done)
		d.Source, d.URL = r.Source, r.URL
		if from.ReceivedOn == "" {
			d.Aim = rules.Add(from.On, r.Days)
			d.Rule = fmt.Sprintf("%d days from the day the letter arrives, which is taken to be %d days after its date. Aim for %s, which counts from the letter's own date.", r.Days, r.ReceiptDays, d.Aim)
		} else {
			d.Rule = fmt.Sprintf("%d days from the day the letter arrived. Keep the envelope or the fax line that proves the day.", r.Days)
		}
		if level == "alj_hearing" || level == "court" {
			least, src, known := rules.Least(level, max(l.today, from.On))
			if asked != nil {
				least, src, known = rules.Least(level, asked.On)
			}
			ok := disputed >= least
			a.LowestCents, a.Enough = least, &ok
			if !known {
				l.say("know", "lowest_unsure", "", "The smallest amount for this level is not in the table for that year. %s is the latest known (%s).", Dollars(least), src)
			}
			if !ok && asked == nil {
				l.say("act", "too_small", "", "%s is in dispute, and this level takes %s or more. Claims of the same kind may be joined to reach it.", Dollars(disputed), Dollars(least)).Source = src
			}
		}
		if asked == nil {
			if by < l.today {
				l.say("act", "appeal_late", "", "The last day for this appeal was %s. A late one is taken only for good cause, which must be shown in the request.", by)
			}
			return
		}
		if decided == nil {
			a.State = "running"
			if r.DecideDays > 0 {
				w := l.due("watch", "decision_"+level, "", "A decision should be out", rules.Add(asked.On, r.DecideDays), "")
				w.Source, w.URL = r.Source, r.URL
				w.Rule = fmt.Sprintf("%d days from the day the appeal arrived.", r.DecideDays)
				if i > 0 {
					w.Rule += " After that the agency may ask for the case to go up to the next level without a decision."
				}
			}
			return
		}
		a.State = "decided"
		if decided.Outcome == "reversed" && l.overNow(nil) == 0 || decided.Outcome == "withdrawn" || decided.Outcome == "remanded" || l.v.Money != nil && l.v.Money.PrincipalCents == 0 {
			if decided.Outcome == "remanded" {
				a.State = "running"
				l.say("know", "remanded", "", "The case was sent back to a lower level. Write down the new decision when it comes.")
			}
			return
		}
		from = decided
	}
}

// disputed is the money an appeal is about.
func (l *looker) disputed(asked *Event) int64 {
	if asked != nil && asked.Cents > 0 {
		return asked.Cents
	}
	if m := l.v.Money; m != nil && (asked == nil || len(asked.ClaimIDs) == 0 || l.v.Check != nil && l.v.Check.Stated > 0) {
		return m.PrincipalCents
	}
	if asked != nil && len(asked.ClaimIDs) > 0 {
		return l.overNow(asked.ClaimIDs)
	}
	sum := l.overNow(nil)
	if sum == 0 { // reviewed before payment, so nothing was paid too much; what was refused counts
		for _, k := range l.v.Claims {
			if k.Outcome != "" && k.Outcome != "allowed" {
				sum += k.PaidCents
			}
		}
	}
	return sum
}

func (l *looker) texas(d *Event) {
	t := &Taking{State: "not_yet"}
	l.v.Taking = t
	got := cmp.Or(d.ReceivedOn, d.On)
	payRule := "texas.audit_pay"
	if l.c.Reviewer == "tx_oig_review" {
		payRule = "texas.review_pay"
	}
	pr := rules.Get(payRule)
	paid := ""
	if e := l.c.last("paid", "plan_approved"); e != nil && (e.Type == "plan_approved" || l.v.Money.BalanceCents <= 0) {
		paid = e.On
	}
	pay := rules.Add(got, pr.Days)
	t.Source, t.URL = pr.Source, pr.URL
	if l.c.Reviewer == "tx_oig_audit" {
		l.simpleAppeals(d, "texas.audit_appeal", []string{"first"})
		if a, dec := l.decision("first"); a != nil {
			if dec == nil {
				t.State, t.From, t.Why = "stopped", a.On, "The appeal runs, and the money it is about is not taken until it is finally decided."
				return
			}
			if dec.Outcome == "reversed" {
				t.State, t.From, t.Why = "nothing", dec.On, "The appeal was won."
				return
			}
			pay = rules.Add(cmp.Or(dec.ReceivedOn, dec.On), pr.Days)
		} else if d.Sample != nil {
			w := l.due("may", "waive_projection", "", "Ask for the projection over all claims to be waived", rules.Add(got, 15), "")
			w.Source, w.URL = "1 Tex. Admin. Code 371.230", "https://regulations.justia.com/states/texas/title-1/part-15/chapter-371/subchapter-c/section-371-230/"
			w.Rule = "In writing, by the 15th calendar day after the final notice arrives."
		}
	}
	l.due("must", "pay", payRule, "Pay, or have a payment plan signed", pay, paid)
	t.State, t.From, t.Why = "may", pay, "After this day the state may hold back payments until the debt is settled."
	if pay > l.today {
		t.State = "not_yet"
	}
	l.plans(t)
}

// simpleAppeals is for payers whose letter or rule gives each appeal its day.
func (l *looker) simpleAppeals(start *Event, ruleID string, steps []string) {
	from := start
	for _, level := range steps {
		asked, decided := l.decision(level)
		done, name := "", "First appeal"
		if level == "second" {
			name = "Second appeal"
		}
		if asked != nil {
			done = asked.On
		}
		a := &Appeal{Level: level, Name: name, State: "open", DisputedCents: l.disputed(asked)}
		l.v.Appeal = a
		by := from.DueOn
		if ruleID != "" {
			r := rules.Get(ruleID)
			if len(steps) == 1 {
				a.Name = r.Name
			}
			if by == "" {
				by = rules.Add(cmp.Or(from.ReceivedOn, from.On), r.Days)
			}
		}
		if by == "" {
			l.say("act", "no_appeal_day", "", "The letter of %s gives no last day for an appeal, and no rule here sets one. Look in the contract, ask the plan, and write the day down.", from.On)
		} else {
			a.By = by
			l.due("may", "appeal_"+level, ruleID, a.Name+": the last day it can arrive", by, done)
		}
		if asked == nil {
			return
		}
		if decided == nil {
			a.State = "running"
			return
		}
		a.State = "decided"
		if decided.Outcome == "reversed" || decided.Outcome == "withdrawn" {
			return
		}
		from = decided
	}
}

func (l *looker) plan(d *Event) {
	l.simpleAppeals(d, "", []string{"first", "second"})
	l.v.Taking = &Taking{State: "may", From: cmp.Or(d.DueOn, d.On), Why: "What a plan may take, and when, is in the contract with it. State law may limit how far back a plan may reach.", Source: "The contract with the plan"}
	if a := l.v.Appeal; a != nil && a.State == "running" {
		l.v.Taking.State, l.v.Taking.Why = "stopped", "An appeal runs. Whether the plan must wait for it is in the contract."
	}
	l.plans(l.v.Taking)
}

// papers names what the reviewer still has to give so that the sample can be checked.
func (l *looker) papers(d *Event) {
	if d.Sample == nil {
		return
	}
	missing := ""
	for _, k := range []string{"frame", "random_numbers", "method", "worksheet", "findings"} {
		if !slices.Contains(d.Sample.Given, k) {
			if missing != "" {
				missing += "; "
			}
			missing += Papers[k]
		}
	}
	if missing != "" {
		l.say("act", "ask_for_papers", "sample.papers", "Ask the reviewer for what is still missing: %s.", missing)
	}
}
