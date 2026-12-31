package cases

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"loadedmile/audits/rules"
)

// Due is a day that counts.
type Due struct {
	Code   string `json:"code"`
	What   string `json:"what"`
	On     string `json:"on"`
	Aim    string `json:"aim,omitempty"`     // a safer day, when the last day rests on the mail or on how somebody counts
	Kind   string `json:"kind"`              // must, may, or watch for what the other side may do
	State  string `json:"state"`             // open, done, or missed; a watched day is open or passed
	DoneOn string `json:"done_on,omitempty"` // a missed day with this was dealt with late
	Rule   string `json:"rule,omitempty"`
	Source string `json:"source,omitempty"`
	URL    string `json:"url,omitempty"`
}

// Money is where a demand stands.
type Money struct {
	DemandCents    int64   `json:"demand_cents"`
	PrincipalCents int64   `json:"principal_cents"` // after decisions
	Estimated      bool    `json:"estimated"`       // the new principal is worked out here; no letter gave it
	InterestCents  int64   `json:"interest_cents"`
	PaidCents      int64   `json:"paid_cents"`     // by the agency
	RecoupedCents  int64   `json:"recouped_cents"` // taken out of payments
	GivenBackCents int64   `json:"given_back_cents"`
	BalanceCents   int64   `json:"balance_cents"` // below zero when money should come back
	RatePct        float64 `json:"rate_pct"`
	RateFrom       string  `json:"rate_from,omitempty"`
	NextInterestOn string  `json:"next_interest_on,omitempty"`
	NextInterest   int64   `json:"next_interest_cents,omitempty"`
}

// Taking says whether the money may be taken out of new payments.
type Taking struct {
	State  string `json:"state"` // nothing, not_yet, stopped, may or plan
	From   string `json:"from,omitempty"`
	Why    string `json:"why"`
	Source string `json:"source,omitempty"`
	URL    string `json:"url,omitempty"`
}

// Appeal is the level the case is at.
type Appeal struct {
	Level         string `json:"level"`
	Name          string `json:"name"`
	State         string `json:"state"` // open to ask, running, or decided
	By            string `json:"by,omitempty"`
	DisputedCents int64  `json:"disputed_cents"`
	LowestCents   int64  `json:"lowest_cents,omitempty"`
	Enough        *bool  `json:"enough,omitempty"`
}

// Round is one round of Targeted Probe and Educate.
type Round struct {
	Round         int     `json:"round"`
	Claims        int     `json:"claims"`
	Wrong         int     `json:"wrong"`
	ClaimErrorPct float64 `json:"claim_error_pct"`
	MoneyErrorPct float64 `json:"money_error_pct"`
	EducatedOn    string  `json:"educated_on,omitempty"`
}

// Remark is something a person should know.
type Remark struct {
	Code   string `json:"code"`
	Text   string `json:"text"`
	Cents  int64  `json:"cents,omitempty"`
	Weight string `json:"weight"` // act, know
	Source string `json:"source,omitempty"`
	URL    string `json:"url,omitempty"`
}

// Now is a claim with the latest finding about it.
type Now struct {
	Claim
	Outcome   string `json:"outcome,omitempty"`
	OverCents int64  `json:"over_cents"`
	Reason    string `json:"reason,omitempty"`
	FirstOver int64  `json:"first_over_cents"` // before any appeal
	Sent      bool   `json:"sent"`
}

// View is everything worked out about a case for one day.
type View struct {
	Today   string   `json:"today"`
	Stage   string   `json:"stage"`
	NextDue string   `json:"next_due,omitempty"` // the first open day that is a must, or a right that would be lost
	Due     []Due    `json:"due"`
	Claims  []Now    `json:"claims"`
	Money   *Money   `json:"money,omitempty"`
	Taking  *Taking  `json:"taking,omitempty"`
	Appeal  *Appeal  `json:"appeal,omitempty"`
	Rounds  []Round  `json:"rounds,omitempty"`
	Check   *Check   `json:"check,omitempty"`
	Own     *Own     `json:"own,omitempty"`
	Remarks []Remark `json:"remarks"`
}

type looker struct {
	c     *Case
	v     *View
	today string
	at    map[string]*Now
	brief bool
}

// Look works out where a case stands on a day. The case must have been checked.
func (c *Case) Look(today string) *View { return c.look(today, false) }

// Brief is Look without what each claim is worth in an appeal, for long lists.
func (c *Case) Brief(today string) *View { return c.look(today, true) }

func (c *Case) look(today string, brief bool) *View {
	l := &looker{brief: brief, c: c, today: today, v: &View{Today: today, Due: []Due{}, Claims: []Now{}, Remarks: []Remark{}}, at: map[string]*Now{}}
	for _, k := range c.Claims {
		l.v.Claims = append(l.v.Claims, Now{Claim: k})
	}
	for i := range l.v.Claims {
		l.at[l.v.Claims[i].ClaimID] = &l.v.Claims[i]
	}
	l.findings()
	if c.Kind == "own" {
		l.own()
	} else {
		l.records()
		l.rounds()
		l.demand()
	}
	l.stage()
	slices.SortStableFunc(l.v.Due, func(a, b Due) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.On, b.On))
	})
	for _, d := range l.v.Due {
		if d.State == "open" && d.Kind != "watch" && (l.v.NextDue == "" || d.On < l.v.NextDue) {
			l.v.NextDue = d.On
		}
	}
	return l.v
}

func rank(d Due) int {
	switch {
	case d.State == "missed" && d.Kind == "must":
		return 0
	case d.State == "open":
		return 1
	case d.State == "missed":
		return 2
	}
	return 3
}

func (l *looker) say(weight, code, ruleID, f string, a ...any) *Remark {
	r := Remark{Code: code, Weight: weight, Text: fmt.Sprintf(f, a...)}
	if ruleID != "" {
		x := rules.Get(ruleID)
		r.Source, r.URL = x.Source, x.URL
	}
	l.v.Remarks = append(l.v.Remarks, r)
	return &l.v.Remarks[len(l.v.Remarks)-1]
}

// due adds a day. done is when it was dealt with, or empty.
func (l *looker) due(kind, code, ruleID, what, on, done string) *Due {
	d := Due{Code: code, What: what, On: on, Kind: kind, State: "open", DoneOn: done}
	if ruleID != "" {
		x := rules.Get(ruleID)
		d.Rule, d.Source, d.URL = x.Text, x.Source, x.URL
	}
	switch {
	case kind == "watch":
		if on <= l.today {
			d.State = "passed"
		}
	case done != "" && done <= on:
		d.State = "done"
	case done != "" || on < l.today:
		d.State = "missed"
	}
	l.v.Due = append(l.v.Due, d)
	return &l.v.Due[len(l.v.Due)-1]
}

// findings puts the latest word about each claim beside it.
func (l *looker) findings() {
	for _, e := range l.c.Events {
		if e.Type == "sent" {
			for i := range l.v.Claims {
				if len(e.ClaimIDs) == 0 || slices.Contains(e.ClaimIDs, l.v.Claims[i].ClaimID) {
					l.v.Claims[i].Sent = true
				}
			}
		}
		for _, f := range e.Findings {
			n := l.at[f.ClaimID]
			if e.Type == "results" {
				n.FirstOver = f.OverCents
			}
			n.Outcome, n.OverCents = f.Outcome, f.OverCents
			if f.Reason != "" || f.Outcome == "allowed" {
				n.Reason = f.Reason
			}
		}
		if e.Type == "decided" && e.Outcome == "reversed" {
			for i := range l.v.Claims {
				n := &l.v.Claims[i]
				if n.OverCents > 0 && (len(e.ClaimIDs) == 0 || slices.Contains(e.ClaimIDs, n.ClaimID)) {
					n.Outcome, n.OverCents, n.Reason = "allowed", 0, ""
				}
			}
		}
	}
}

func (l *looker) in(e *Event, id string) bool {
	if len(e.ClaimIDs) > 0 {
		return slices.Contains(e.ClaimIDs, id)
	}
	return e.Round == 0 || l.at[id].Round == e.Round
}

// records follows each letter that asks for records until everything went out.
func (l *looker) records() {
	who := rules.Reviewer(l.c.Reviewer)
	id := "reviewer." + l.c.Reviewer
	for i := range l.c.Events {
		q := &l.c.Events[i]
		if q.Type != "requested" {
			continue
		}
		asked := map[string]bool{}
		for _, k := range l.c.Claims {
			if l.in(q, k.ClaimID) {
				asked[k.ClaimID] = true
			}
		}
		due, all := q.DueOn, len(asked)
		if who.Days > 0 {
			byRule := rules.Add(q.On, who.Days)
			if l.c.Reviewer == "tx_oig_review" {
				byRule = rules.Add(cmp.Or(q.ReceivedOn, q.On), who.Days)
				due = max(due, byRule)
			}
			if due == "" {
				due = byRule
			} else if due < byRule {
				l.say("know", "short_notice", id, "The letter of %s gives until %s. The usual limit would be %s. Keep to the letter, or ask for the usual days.", q.On, due, byRule)
			}
		}
		done := ""
		for _, e := range l.c.Events[i+1:] {
			if e.Type == "requested" && done == "" && len(e.ClaimIDs) == 0 && e.Round == q.Round {
				break // asked again for the same; the newer letter counts
			}
			switch e.Type {
			case "extended":
				if done == "" {
					due = e.DueOn
				}
			case "sent":
				for k := range asked {
					if len(e.ClaimIDs) == 0 || slices.Contains(e.ClaimIDs, k) {
						delete(asked, k)
					}
				}
				if len(asked) == 0 && done == "" {
					done = e.On
				}
			}
		}
		if due == "" {
			l.say("act", "no_due_day", id, "The letter of %s gives no day for the records, and no rule sets one. Ask %s and write the day down.", q.On, who.Name)
			continue
		}
		what := "Send the records " + who.Name + " asked for"
		if n := len(asked); n > 0 && n < all {
			what = fmt.Sprintf("Send the records for the last %d of %d claims", n, all)
		}
		d := l.due("must", "records", id, what, due, done)
		if d.State == "missed" && done == "" {
			l.say("act", "records_late", id, "The records are late. A claim with no records is denied. Send them now, and ask in writing for good cause to be found.")
		}
		if l.c.Reviewer == "cert" && done == "" {
			l.due("watch", "cert_error", id, "Without records the claim counts as an error, and the money is taken back", rules.Add(q.On, 60), "")
		}
	}
}

func (l *looker) rounds() {
	if !l.c.TPE {
		return
	}
	by := map[int]*Round{}
	over, paid := map[int]int64{}, map[int]int64{}
	for _, k := range l.v.Claims {
		n := max(k.Round, 1)
		if k.Outcome == "" {
			continue
		}
		r := by[n]
		if r == nil {
			r = &Round{Round: n}
			by[n] = r
		}
		r.Claims++
		paid[n] += k.PaidCents
		// What the reviewer found is what counts for the round, and an appeal that is
		// won is taken into account in the next ones.
		if k.OverCents > 0 || k.Outcome == "no_records" || k.Outcome == "denied" || k.Outcome == "reduced" {
			r.Wrong++
			over[n] += k.OverCents
		}
	}
	top := 0
	for n, r := range by {
		r.ClaimErrorPct = pct(int64(r.Wrong), int64(r.Claims))
		r.MoneyErrorPct = pct(over[n], paid[n])
		top = max(top, n)
	}
	for _, e := range l.c.Events {
		if r := by[max(e.Round, 1)]; e.Type == "educated" && r != nil {
			r.EducatedOn = e.On
		}
	}
	for n := 1; n <= top; n++ {
		if by[n] != nil {
			l.v.Rounds = append(l.v.Rounds, *by[n])
		}
	}
	if top == 0 {
		return
	}
	last := by[top]
	count := rules.Get("tpe.rounds").Count
	switch {
	case last.Wrong == 0:
		l.say("know", "round_clean", "tpe.rounds", "Round %d found nothing wrong. When a contractor lets an agency out of the program, it leaves that subject alone for at least a year.", top)
	case l.c.last("referred") != nil:
		l.say("act", "referred", "tpe.rounds", "The case is with CMS. %s", rules.Get("tpe.rounds").Text)
	case top >= count:
		l.say("act", "last_round", "tpe.rounds", "Round %d still found mistakes in %d of %d claims. %s", top, last.Wrong, last.Claims, rules.Get("tpe.rounds").Text)
	case last.EducatedOn == "":
		l.say("act", "take_the_call", "tpe.rounds", "Round %d found mistakes in %d of %d claims. Take the education call: the days until the next round only start after it.", top, last.Wrong, last.Claims)
	default:
		r := rules.Get("tpe.next")
		l.due("watch", "next_round", "tpe.next", fmt.Sprintf("Round %d may start, between this day and %s", top+1, rules.Add(last.EducatedOn, r.ToDays)), rules.Add(last.EducatedOn, r.Days), "")
	}
}

func pct(a, b int64) float64 {
	if b == 0 {
		return 0
	}
	return math.Round(float64(a)*1000/float64(b)) / 10
}

func (l *looker) overNow(ids []string) (sum int64) {
	for _, k := range l.v.Claims {
		if k.OverCents > 0 && (len(ids) == 0 || slices.Contains(ids, k.ClaimID)) {
			sum += k.OverCents
		}
	}
	return sum
}

func (l *looker) stage() {
	c := l.c
	last := func(types ...string) *Event { return c.last(types...) }
	s := "new"
	switch {
	case last("closed") != nil:
		s = "closed"
	case c.Kind == "own":
		s = l.v.Own.State
	case l.v.Money != nil && l.v.Money.BalanceCents < 0:
		s = "money_back"
	case l.v.Money != nil && l.v.Money.PrincipalCents == 0 && !l.v.Money.Estimated, l.v.Money != nil && l.v.Money.BalanceCents == 0 && !l.v.Money.Estimated && (l.v.Appeal == nil || l.v.Appeal.State != "running"):
		s = "settled"
	case l.v.Appeal != nil && l.v.Appeal.State == "running":
		s = "appeal"
	case last("demanded") != nil:
		s = "demand"
	case last("results") != nil:
		if s = "findings"; l.overNow(nil) == 0 {
			s = "nothing_found"
		}
		if q, r := last("requested"), last("results"); q != nil && q.On > r.On {
			s = "records"
		}
	case last("requested") != nil:
		s = "records"
	}
	if s == "records" {
		s = "with_reviewer"
		for _, d := range l.v.Due {
			if d.Code == "records" && d.DoneOn == "" {
				s = "records"
			}
		}
	}
	l.v.Stage = s
}
