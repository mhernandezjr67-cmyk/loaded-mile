package flow

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Terms is what the agency's contract with a plan says. It never overrules
// Medicare or Texas Medicaid, whose terms are law. A term counts only when it says
// where it was read: in Source, or for that one term in Sources.
type Terms struct {
	Source          string            `json:"source"`
	Sources         map[string]string `json:"term_sources,omitempty"`
	FilingLimitDays *int              `json:"filing_limit_days,omitempty"`
	AppealLimitDays *int              `json:"appeal_limit_days,omitempty"` // counted from the plan's answer
	AuthNonEmerg    *bool             `json:"authorization_for_non_emergency,omitempty"`
	PCSNonEmerg     *bool             `json:"pcs_for_non_emergency,omitempty"`
}

// Plan is a contract the agency keeps here once, for all charts that name the plan.
type Plan struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Names   []string `json:"names"`              // as the charts write it
	PayerID string   `json:"payer_id,omitempty"` // Office Ally's number for it
	Terms
}

func (p *Plan) covers(q *Payer) bool {
	return p.Kind == q.Kind && (p.PayerID != "" && strings.EqualFold(p.PayerID, strings.TrimSpace(q.PayerID)) ||
		slices.ContainsFunc(p.Names, func(n string) bool { return skill(n) == skill(q.Name) }))
}

// agree gives every payer on the chart the terms the agency has on file for it. They
// are looked up each time and never saved with the trip, so a change counts at once.
func (tr *Trip) agree() {
	for i := range tr.Chart.Payers {
		q := &tr.Chart.Payers[i]
		if at := slices.IndexFunc(tr.plans, func(p Plan) bool { return p.covers(q) }); at >= 0 {
			q.agreed = &tr.plans[at].Terms
		}
	}
}

// terms gives what is agreed with a payer. What the chart itself says comes first.
func (p *Payer) terms() (out Terms) {
	if oneOf(p.Kind, Medicare, TexasMedicaid) {
		return
	}
	if p.agreed != nil {
		out = *p.agreed
	}
	c := p.Contract
	if c == nil {
		return
	}
	read := func(term string) bool { return strings.TrimSpace(c.Source+c.Sources[term]) != "" }
	if c.FilingLimitDays != nil && read("filing_limit_days") {
		out.FilingLimitDays = c.FilingLimitDays
	}
	if c.AppealLimitDays != nil && read("appeal_limit_days") {
		out.AppealLimitDays = c.AppealLimitDays
	}
	if c.AuthNonEmerg != nil && read("authorization_for_non_emergency") {
		out.AuthNonEmerg = c.AuthNonEmerg
	}
	if c.PCSNonEmerg != nil && read("pcs_for_non_emergency") {
		out.PCSNonEmerg = c.PCSNonEmerg
	}
	return
}

// appealBy is the last day for an appeal by the contract, if one names it.
func (tr *Trip) appealBy(c *Claim) *time.Time {
	at := slices.IndexFunc(tr.Chart.Payers, func(p Payer) bool { return p.key() == c.PayerKey })
	if at < 0 || c.AnsweredOn == nil {
		return nil
	}
	if n := tr.Chart.Payers[at].terms().AppealLimitDays; n != nil && *n > 0 {
		return ptr(c.AnsweredOn.AddDate(0, 0, *n))
	}
	return nil
}

func (p *Plan) say() string {
	days := func(n *int) string {
		if n == nil {
			return "not said"
		}
		return fmt.Sprint(*n, " days")
	}
	yes := func(b *bool) string {
		if b == nil {
			return "not said"
		}
		return map[bool]string{true: "yes", false: "no"}[*b]
	}
	return fmt.Sprintf("%s: claims %s, appeals %s, authorization %s, certification %s, from %s", strings.Join(p.Names, " or "),
		days(p.FilingLimitDays), days(p.AppealLimitDays), yes(p.AuthNonEmerg), yes(p.PCSNonEmerg), p.Source)
}

// PlanKinds are the payers whose terms a contract can set.
var PlanKinds = []string{Commercial, Advantage, OtherMedicaid, Supplement, WorkersComp, VA, Auto, Liability}

// SavePlan adds a contract, or changes the one with this ID.
func (s *Service) SavePlan(ctx context.Context, agencyID string, who User, seen, id string, f Form) error {
	return s.change(ctx, agencyID, who, seen, "settings.plan", func(t *Tx, a *Agency) (any, any, error) {
		p := Plan{ID: id, Kind: f["kind"], PayerID: strings.TrimSpace(f["payer_id"])}
		p.Source = strings.TrimSpace(f["source"])
		for line := range strings.Lines(f["names"]) {
			if n := strings.TrimSpace(line); n != "" {
				p.Names = append(p.Names, n)
			}
		}
		switch {
		case !oneOf(p.Kind, PlanKinds...):
			return nil, nil, bad("bad_value", "Choose what kind of insurance it is. What Medicare and Texas Medicaid want is law, and is here already.")
		case len(p.Names) == 0 || len(p.Names) > 20 || slices.ContainsFunc(p.Names, func(n string) bool { return skill(n) == "" || utf8.RuneCountInString(n) > 100 }):
			return nil, nil, bad("bad_name", "Write the plan's name as your charts write it, one to a line, 20 at most.")
		case p.Source == "" || utf8.RuneCountInString(p.Source) > 200:
			return nil, nil, bad("need_source", "Say where this is written, such as the contract's date and page.")
		case len(p.PayerID) > 40:
			return nil, nil, bad("bad_value", "That payer number is too long.")
		}
		for _, x := range []struct {
			field, what string
			to          **int
		}{{"filing", "Days to file a claim", &p.FilingLimitDays}, {"appeal", "Days to appeal", &p.AppealLimitDays}} {
			if v := strings.TrimSpace(f[x.field]); v != "" {
				n, err := strconv.Atoi(v)
				if err != nil || n < 15 || n > 1500 {
					return nil, nil, bad("bad_value", "%s: enter a whole number from 15 to 1500, or leave it empty when the contract does not say.", x.what)
				}
				*x.to = &n
			}
		}
		for field, to := range map[string]**bool{"authorization": &p.AuthNonEmerg, "certification": &p.PCSNonEmerg} {
			switch f[field] {
			case "yes", "no":
				*to = ptr(f[field] == "yes")
			case "":
			default:
				return nil, nil, bad("bad_value", "Answer yes, no, or not said.")
			}
		}
		if p.FilingLimitDays == nil && p.AppealLimitDays == nil && p.AuthNonEmerg == nil && p.PCSNonEmerg == nil {
			return nil, nil, bad("says_nothing", "Fill in at least one thing that the contract says.")
		}
		plans := slices.Clone(a.Plans)
		for _, o := range plans {
			if o.ID == id || o.Kind != p.Kind {
				continue
			}
			for _, n := range p.Names {
				if o.covers(&Payer{Kind: p.Kind, Name: n, PayerID: p.PayerID}) {
					return nil, nil, bad("listed_twice", "%s is on file already, with %s.", n, strings.Join(o.Names, " or "))
				}
			}
		}
		from := "nothing"
		if id == "" {
			if len(plans) >= 200 {
				return nil, nil, bad("too_many", "That is more than 200 contracts.")
			}
			p.ID = NewID("plan")
			plans = append(plans, p)
		} else {
			at := slices.IndexFunc(plans, func(o Plan) bool { return o.ID == id })
			if at < 0 {
				return nil, nil, notFound("contract")
			}
			from, plans[at] = plans[at].say(), p
		}
		a.Plans = plans
		return from, p.say(), t.newDates(plans)
	})
}

// EndPlan takes a contract away.
func (s *Service) EndPlan(ctx context.Context, agencyID string, who User, seen, id string) error {
	return s.change(ctx, agencyID, who, seen, "settings.plan", func(t *Tx, a *Agency) (any, any, error) {
		at := slices.IndexFunc(a.Plans, func(o Plan) bool { return o.ID == id })
		if at < 0 {
			return nil, nil, notFound("contract")
		}
		from := a.Plans[at].say()
		a.Plans = slices.Delete(slices.Clone(a.Plans), at, at+1)
		return from, "nothing", t.newDates(a.Plans)
	})
}

// newDates works out again until when each waiting trip can be acted on.
func (t *Tx) newDates(plans []Plan) error {
	t.Agency.Plans = plans
	var waiting []struct{ Task, Trip, Reason string }
	if err := collect(t, &waiting, `SELECT k.task_id, k.trip_id, k.reason FROM tasks k JOIN trips USING (agency_id, trip_id)
		WHERE k.agency_id=$1 AND k.closed_at IS NULL AND coalesce(fixes->'payers', chart->'payers') @? '$[*].kind ? (@ != "medicare" && @ != "texas_medicaid")' ORDER BY k.trip_id`, t.Agency.ID); err != nil {
		return err
	}
	for _, k := range waiting {
		tr, err := t.Trip(k.Trip)
		if err != nil {
			return err
		}
		last, err := t.actBy(tr, k.Reason)
		if err != nil {
			return err
		}
		if err := t.exec("UPDATE tasks SET act_by=$2, aside_until=least(aside_until, $2::date) WHERE task_id=$1 AND act_by IS DISTINCT FROM $2::date", k.Task, last); err != nil {
			return err
		}
	}
	return nil
}
