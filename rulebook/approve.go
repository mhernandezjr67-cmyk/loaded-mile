package rulebook

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// AffectedReport compares each claim before and after a draft.
type AffectedReport struct {
	DraftID     string          `json:"draft_id"`
	CheckedAt   string          `json:"checked_at"`
	BookVersion string          `json:"book_version"`
	Claims      int             `json:"claims_checked"`
	SameResult  int             `json:"use_a_changed_rule_with_the_same_result"`
	Affected    []AffectedClaim `json:"affected"`
	// MayChange lists claims that rely on rules a person must read again.
	MayChange []ClaimRef `json:"rely_on_rules_to_read_again"`
}

type ClaimRef struct {
	AgencyID string   `json:"agency_id"`
	TripID   string   `json:"trip_id"`
	ClaimID  string   `json:"claim_id"`
	Rules    []string `json:"rules"`
}

type AffectedClaim struct {
	AgencyID       string   `json:"agency_id"`
	TripID         string   `json:"trip_id"`
	ClaimID        string   `json:"claim_id"`
	Payer          string   `json:"payer"`
	TripDate       Date     `json:"trip_date"`
	Rules          []string `json:"changed_rules"`
	Before         Outcome  `json:"before"`
	After          Outcome  `json:"after"`
	DifferentParts []string `json:"different_parts"`
	// DifferenceCents is left out when either side has no amount.
	DifferenceCents *int64 `json:"difference_cents,omitempty"`
}

type Outcome struct {
	Status string         `json:"status"`
	Result map[string]any `json:"result"`
	Why    []string       `json:"why"`
}

// splice puts new versions into a list and cuts older ones back so that no two
// overlap. A version cut in the middle becomes two.
func splice(list []*Rule, add *Rule) ([]*Rule, error) {
	var out []*Rule
	for _, r := range list {
		if r.EndDate < add.StartDate || r.StartDate > add.EndDate {
			out = append(out, r)
			continue
		}
		if r.StartDate < add.StartDate {
			left := clone(r)
			left.EndDate, left.EndBasis = add.StartDate.AddDays(-1), "official"
			out = append(out, left)
		}
		if r.EndDate > add.EndDate {
			right := clone(r)
			right.StartDate, right.StartBasis = add.EndDate.AddDays(1), "official"
			out = append(out, right)
		}
	}
	return append(out, add), nil
}

// with returns the changes that would exist if the draft were approved. In a
// preview, a proposal that still needs something stays unverified, so claims
// that depend on it show as refused.
func (s *Store) with(d *Draft, who string) (*approvedChanges, error) {
	change, err := s.approved()
	if err != nil {
		return nil, err
	}
	c, _, err := merged(change)
	if err != nil {
		return nil, err
	}
	for _, p := range d.Proposals {
		r := clone(p.Rule)
		if r.StartDate == "" {
			// The date is not known yet. For the preview, assume the change is
			// already in force, which shows the most claims.
			r.StartDate = s.today().addMonths(-12)
			if r.EndDate < r.StartDate {
				r.EndDate = s.today().addMonths(12)
			}
		}
		if len(p.Needs) == 0 || who == "" && len(p.Changes) > 0 && !has(p.Needs, "params") {
			r.Status, r.WhyNot = Verified, ""
		}
		if who != "" {
			r.ApprovedBy, r.ApprovedAt, r.DraftID, r.CheckedOn = who, s.stamp(), d.DraftID, s.today()
		}
		list := change.Rules[r.RuleID]
		if list == nil {
			for _, old := range c.Rules {
				if old.RuleID == r.RuleID {
					list = append(list, old)
				}
			}
		}
		if change.Rules[r.RuleID], err = splice(list, r); err != nil {
			return nil, err
		}
	}
	for name, text := range d.Tables {
		change.Tables[name] = text
	}
	return change, nil
}

func (s *Store) bookWith(change *approvedChanges) (*Book, error) {
	c, sources, err := merged(change)
	if err != nil {
		return nil, err
	}
	var contracts []Contract
	if err := s.load("contracts.json", &contracts); err != nil {
		return nil, err
	}
	return build(c, sources, contracts)
}

func (s *Store) pending(id string) (*Draft, error) {
	d, err := s.Draft(id)
	if err == nil && d.Status != "pending" {
		err = fmt.Errorf("draft %s is already %s", id, d.Status)
	}
	return d, err
}

// Affected shows which claims a draft would change. It must be run, with the
// agency's real list of claims, before the draft can be approved.
func (s *Store) Affected(id string, claims []Request) (*AffectedReport, error) {
	d, err := s.pending(id)
	if err != nil {
		return nil, err
	}
	before, err := s.Book()
	if err != nil {
		return nil, err
	}
	change, err := s.with(d, "")
	if err != nil {
		return nil, err
	}
	after, err := s.bookWith(change)
	if err != nil {
		return nil, fmt.Errorf("the draft does not make a valid rulebook yet: %w", err)
	}
	changed := map[string]bool{}
	for _, p := range d.Proposals {
		changed[p.Rule.RuleID] = true
	}
	rep := &AffectedReport{DraftID: id, CheckedAt: s.stamp(), BookVersion: before.version, Claims: len(claims), Affected: []AffectedClaim{}, MayChange: []ClaimRef{}}
	for i, q := range claims {
		if q.AgencyID == "" || q.TripID == "" || q.ClaimID == "" || q.TripDate == "" {
			return nil, fmt.Errorf("claim %d needs agency_id, trip_id, claim_id and trip_date", i+1)
		}
		if q.Question == "" {
			q.Question = "claim"
		}
		a, z := before.Ask(q), after.Ask(q)
		again := []string{}
		for _, u := range a.Rules {
			if has(d.ReadAgain, u.Version) {
				again = append(again, u.Version)
			}
		}
		if len(again) > 0 {
			rep.MayChange = append(rep.MayChange, ClaimRef{q.AgencyID, q.TripID, q.ClaimID, again})
		}
		uses := []string{}
		for _, u := range append(slices.Clone(a.Rules), z.Rules...) {
			name, _, _ := strings.Cut(u.Version, "@")
			if changed[name] && !has(uses, name) {
				uses = append(uses, name)
			}
		}
		if len(uses) == 0 {
			continue
		}
		out := func(a *Answer) Outcome { return Outcome{a.Status, a.Result, a.Why} }
		c := AffectedClaim{AgencyID: q.AgencyID, TripID: q.TripID, ClaimID: q.ClaimID, Payer: q.Payer, TripDate: q.TripDate, Rules: uses,
			Before: out(a), After: out(z), DifferentParts: []string{}}
		same := func(a, z *Answer) bool {
			return a.Status == z.Status && reflect.DeepEqual(plain(a.Result), plain(z.Result)) && slices.Equal(a.Why, z.Why)
		}
		for _, part := range claimParts {
			if p, q := a.Parts[part], z.Parts[part]; p != nil && q != nil && !same(p, q) {
				c.DifferentParts = append(c.DifferentParts, part)
			}
		}
		if len(c.DifferentParts) == 0 && same(a, z) {
			rep.SameResult++
			continue
		}
		if x, ok := a.Result["allowed_cents"].(int64); ok {
			if y, ok := z.Result["allowed_cents"].(int64); ok {
				diff := y - x
				c.DifferenceCents = &diff
			}
		}
		rep.Affected = append(rep.Affected, c)
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	// Someone may have edited or decided the draft while the claims were checked.
	if again, err := s.pending(id); err != nil {
		return nil, err
	} else if !reflect.DeepEqual(plain(again.Proposals), plain(d.Proposals)) {
		return nil, errors.New("the draft was edited while the claims were being checked. Check them again")
	} else {
		d = again
	}
	d.Affected = rep
	return rep, s.save("drafts/"+id+".json", d)
}

// EditDraft replaces the proposed rules and worked examples with a person's
// own. The claims must be checked again afterwards.
func (s *Store) EditDraft(id, who string, rules []*Rule, tests []TestCase) (*Draft, error) {
	if err := person(who); err != nil {
		return nil, err
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	d, err := s.pending(id)
	if err != nil {
		return nil, err
	}
	if rules != nil {
		b, err := s.Book()
		if err != nil {
			return nil, err
		}
		d.Proposals = []Proposal{}
		for _, r := range rules {
			d.Proposals = append(d.Proposals, b.byHand(r))
		}
	}
	if tests != nil {
		d.Tests = tests
	}
	d.Affected = nil
	if err := s.tryDraft(d); err != nil {
		return nil, err
	}
	if err := s.save("drafts/"+id+".json", d); err != nil {
		return nil, err
	}
	return d, s.log(who, "edit_draft", id, "")
}

// byHand turns a rule a person wrote into a proposal, and shows what it changes.
func (b *Book) byHand(r *Rule) Proposal {
	next := clone(r)
	next.Status, next.WhyNot = Unverified, "Nobody has approved it."
	next.ApprovedBy, next.ApprovedAt, next.DraftID = "", "", ""
	p := Proposal{Rule: next, Changes: []Change{}, Needs: []string{}}
	if old := b.find(r.RuleID, r.StartDate); old != nil {
		p.Replaces = old.Version()
		for _, k := range sortedKeys(next.Params) {
			if !reflect.DeepEqual(plain(old.Params[k]), plain(next.Params[k])) {
				p.Changes = append(p.Changes, Change{k, old.Params[k], next.Params[k]})
			}
		}
		if old.EndDate != next.EndDate {
			p.Changes = append(p.Changes, Change{"end_date", old.EndDate, next.EndDate})
		}
	}
	return p
}

func (s *Store) tryDraft(d *Draft) error {
	change, err := s.with(d, "")
	if err == nil {
		_, err = s.bookWith(change)
	}
	return err
}

// Propose starts a draft by hand, for example from a printed notice.
func (s *Store) Propose(who, reason string, rules []*Rule, tables map[string]string, tests []TestCase) (*Draft, error) {
	if err := person(who); err != nil {
		return nil, err
	}
	if len(rules) == 0 || strings.TrimSpace(reason) == "" {
		return nil, errors.New("rules and a reason are required")
	}
	b, err := s.Book()
	if err != nil {
		return nil, err
	}
	d := newDraft("by_hand", nil, newID(""), reason)
	d.ProposedBy, d.Title = who, "Change proposed by "+who
	for _, r := range rules {
		d.Proposals = append(d.Proposals, b.byHand(r))
	}
	for name, text := range tables {
		if b.tables[name] != nil {
			return nil, fmt.Errorf("a table called %s already exists. Use a new name", name)
		}
		d.Tables[name] = text
	}
	d.Tests = append(d.Tests, tests...)
	if err := s.tryDraft(d); err != nil {
		return nil, err
	}
	if _, err := s.keepDraft(d); err != nil {
		return nil, err
	}
	return d, s.log(who, "propose", d.DraftID, reason)
}

// Approve puts a draft into force. A person must be named, the claims must have
// been checked against the current rulebook, nothing may be left to fill in,
// and every new rule needs a worked example that gives the right answer.
func (s *Store) Approve(id, who, note string) (*Draft, error) {
	if err := person(who); err != nil {
		return nil, err
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	d, err := s.pending(id)
	if err != nil {
		return nil, err
	}
	now, err := s.Book()
	if err != nil {
		return nil, err
	}
	if d.Affected == nil {
		return nil, errors.New("check which claims this affects first")
	}
	if d.Affected.BookVersion != now.version {
		return nil, errors.New("the rulebook has changed since the claims were checked. Check them again")
	}
	for _, p := range d.Proposals {
		if len(p.Needs) > 0 {
			return nil, fmt.Errorf("%s still needs: %s. Fill them in with edit_draft", p.Rule.RuleID, strings.Join(p.Needs, ", "))
		}
	}
	change, err := s.with(d, who)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, t := range now.tests {
		names[t.Name] = true
	}
	for _, t := range d.Tests {
		if names[t.Name] || t.Name == "" || len(t.Rules) == 0 || len(t.Expect) == 0 {
			return nil, fmt.Errorf("test %q needs a new name, the rules it covers and what to expect", t.Name)
		}
		names[t.Name] = true
	}
	change.Tests = append(change.Tests, d.Tests...)
	next, err := s.bookWith(change)
	if err != nil {
		return nil, err
	}
	// An older example is retired only if this draft changed a rule it covers.
	touched := map[string]bool{}
	for _, p := range d.Proposals {
		touched[p.Rule.RuleID] = true
	}
	for _, t := range now.tests {
		why := next.runTest(t)
		if why == "" {
			continue
		}
		if !slices.ContainsFunc(t.Rules, func(v string) bool { name, _, _ := strings.Cut(v, "@"); return touched[name] }) {
			return nil, fmt.Errorf("this would break the test %q: %s", t.Name, why)
		}
		change.RetiredTests = append(change.RetiredTests, t.Name)
	}
	for _, t := range d.Tests {
		if why := next.runTest(t); why != "" {
			return nil, fmt.Errorf("the test %q fails: %s", t.Name, why)
		}
	}
	if next, err = s.bookWith(change); err != nil {
		return nil, err
	}
	if len(d.Proposals) > 0 {
		if rep := next.Check(s.today()); !rep.OK {
			return nil, fmt.Errorf("not approved: %s", strings.Join(rep.Problems, "; "))
		}
		if err := s.save("approved.json", change); err != nil {
			return nil, err
		}
	}
	return d, s.decide(d, "approved", who, note)
}

// Reject keeps the rules as they are and says why.
func (s *Store) Reject(id, who, note string) (*Draft, error) {
	if err := person(who); err != nil {
		return nil, err
	}
	if strings.TrimSpace(note) == "" {
		return nil, errors.New("a note saying why is required")
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	d, err := s.pending(id)
	if err != nil {
		return nil, err
	}
	return d, s.decide(d, "rejected", who, note)
}

func (s *Store) decide(d *Draft, status, who, note string) error {
	if d.Seen != nil { // this text has now been dealt with
		if err := s.save("seen/"+d.SourceID+".json", d.Seen); err != nil {
			return err
		}
	}
	d.Status, d.DecidedBy, d.DecidedAt, d.Note = status, who, s.stamp(), note
	if err := s.save("drafts/"+d.DraftID+".json", d); err != nil {
		return err
	}
	return s.log(who, status, d.DraftID, note)
}
