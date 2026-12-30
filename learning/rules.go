package learning

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
)

// learnable is the only list of things a rule may ever do: topic, action, and the words for it.
// Anything not written here can never become a rule, including topics added later.
// Signatures, medical necessity, level of service, write-offs and refunds are left out on purpose.
var learnable = map[string]map[string]string{
	"authorization": {
		"request_late_authorization": "ask the payer for a late authorization and hold the claim",
		"call_facility":              "call the facility for the authorization number and hold the claim",
		"send_without_authorization": "send the claim without an authorization",
	},
	"coverage": {
		"check_eligibility_again": "run eligibility again",
		"bill_other_payer_first":  "bill the other payer first",
		"send_as_is":              "send the claim to the payer on the chart",
	},
	"document": {
		"attach_run_report":   "attach the run report",
		"send_without_report": "send the claim without the run report",
	},
	"pickup_address": {
		"use_dispatch_address": "copy the pickup address from the dispatch record",
		"ask_crew":             "ask the crew for the pickup address",
		"send_as_is":           "send the claim with the address as it is",
	},
}

var topicWords = map[string]string{"authorization": "a claim has no authorization", "coverage": "coverage is in doubt", "document": "the payer may want the run report", "pickup_address": "the pickup address is incomplete"}

// ruleFields are the only facts a rule on each topic may look at. Signature, certification and level of service are not among them.
var ruleFields = map[string][]string{
	"authorization":  {"payer_id", "emergency", "repetitive"},
	"coverage":       {"payer_id", "emergency", "repetitive", "eligibility"},
	"document":       {"payer_id", "emergency", "repetitive"},
	"pickup_address": {"payer_id", "emergency", "repetitive"},
}

const (
	minSame      = 20   // decisions a habit needs
	minAlike     = 0.90 // share of them that must agree
	minLater     = 5    // of the newest decisions, kept aside to test the habit
	minLaterSame = 0.85
	rulesWindow  = 30 // days a claim gets when judging a rule
	minResults   = 8  // answered claims before a rule can be judged
	badEnough    = 1.0 / 3
	bySearch     = 0.01 // how unlikely a narrower habit must be before it is believed
)

// Rule states.
const (
	Proposed = "proposed"
	On       = "on"
	Off      = "off"
	Rejected = "rejected"
	Withheld = "withheld"
)

// Tally counts claims that got an answer, and how many of them went badly.
type Tally struct {
	Answered int `json:"answered"`
	Bad      int `json:"denied_or_too_late"`
}

func (t Tally) rate() float64 {
	if t.Answered == 0 {
		return 0
	}
	return float64(t.Bad) / float64(t.Answered)
}

// Change is one past trip where the rule would have done something else.
type Change struct {
	TripID    string `json:"trip_id"`
	DecidedOn string `json:"decided_on"`
	Biller    string `json:"biller_did"`
	Rule      string `json:"rule_would"`
	Result    string `json:"what_happened"`
}

// Replay shows the rule against past trips.
type Replay struct {
	Matched     int      `json:"past_decisions_matched"`
	Same        int      `json:"same_answer"`
	Changed     int      `json:"would_have_changed"`
	Followed    Tally    `json:"results_when_billers_did_this"`
	Otherwise   Tally    `json:"results_when_they_did_not"`
	ChangedList []Change `json:"changed_trips"`
	Words       string   `json:"words"`
}

// Rule is a habit written down. Only a person can turn it on.
type Rule struct {
	RuleID     string              `json:"rule_id"`
	AgencyID   string              `json:"agency_id"`
	Status     string              `json:"status"`
	Words      string              `json:"words"`
	Limits     string              `json:"limits"`
	Topic      string              `json:"topic"`
	Action     string              `json:"action"`
	Conditions map[string][]string `json:"conditions"`
	Decisions  int                 `json:"decisions"`
	Agreed     int                 `json:"agreed"`
	Billers    int                 `json:"billers"`
	LaterTest  string              `json:"newest_decisions_test"`
	Replay     Replay              `json:"replay"`
	ProposedOn string              `json:"proposed_on"`
	ApprovedBy string              `json:"approved_by"`
	ApprovedOn string              `json:"approved_on"`
	ClosedBy   string              `json:"closed_by"` // a person's name, or "automatic"
	ClosedOn   string              `json:"closed_on"`
	Why        string              `json:"why"` // why it is off, rejected or withheld
	SinceOn    Tally               `json:"results_since_on"`
	Uses       int                 `json:"uses_since_on"`
	Undone     int                 `json:"undone_since_on"`
}

// RuleBook is the rules file. Keep it between runs: it holds the approvals.
type RuleBook struct {
	AsOf  string `json:"as_of"`
	Rules []Rule `json:"rules"`
}

// ReadRules loads the rules file. A missing file is an empty book.
func ReadRules(path string) (*RuleBook, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &RuleBook{Rules: []Rule{}}, nil
	}
	if err != nil {
		return nil, err
	}
	rb, err := ParseRules(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return rb, nil
}

// ParseRules reads a rule book and refuses one that was changed after a person approved it.
func ParseRules(raw []byte) (*RuleBook, error) {
	rb := &RuleBook{Rules: []Rule{}}
	if err := json.Unmarshal(raw, rb); err != nil {
		return nil, fmt.Errorf("this is not a valid rule book: %w", err)
	}
	for _, r := range rb.Rules {
		if err := r.check(); err != nil {
			return nil, err
		}
	}
	return rb, nil
}

// check stops a rules file that was edited by hand from doing more than a person approved.
func (r *Rule) check() error {
	if learnable[r.Topic][r.Action] == "" {
		return fmt.Errorf("rule %s: %s / %s may never be a rule", r.RuleID, r.Topic, r.Action)
	}
	for f, v := range r.Conditions {
		if !oneOf(f, ruleFields[r.Topic]...) || len(v) == 0 {
			return fmt.Errorf("rule %s: it may not look at %q", r.RuleID, f)
		}
	}
	if len(r.Conditions) != len(ruleFields[r.Topic]) {
		return fmt.Errorf("rule %s: a condition is missing", r.RuleID)
	}
	if r.RuleID != r.id() {
		return fmt.Errorf("rule %s: its contents changed after it was proposed", r.RuleID)
	}
	if !oneOf(r.Status, Proposed, On, Off, Rejected, Withheld) {
		return fmt.Errorf("rule %s: status %q is not known", r.RuleID, r.Status)
	}
	if r.Status == On && (!isPerson(r.ApprovedBy) || !validDate(r.ApprovedOn)) {
		return fmt.Errorf("rule %s: it is on, but no person approved it", r.RuleID)
	}
	return nil
}

// id is made from what the rule does, so an approval can never slide onto a different rule.
func (r *Rule) id() string {
	raw, _ := json.Marshal([]any{r.AgencyID, r.Topic, r.Action, r.Conditions})
	h := sha256.Sum256(raw)
	return "rule-" + hex.EncodeToString(h[:6])
}

func isPerson(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return len(n) >= 2 && !oneOf(n, "auto", "automatic", "autopilot", "system", "rule", "software", "claude", "ai", "bot")
}

func (rb *RuleBook) find(id string) (*Rule, error) {
	for i := range rb.Rules {
		if rb.Rules[i].RuleID == id {
			return &rb.Rules[i], nil
		}
	}
	return nil, fmt.Errorf("there is no rule %q", id)
}

// Approve turns a rule on. It needs a person's name. A rule that was switched off needs a new approval.
func (rb *RuleBook) Approve(id, by, on string) error {
	r, err := rb.find(id)
	switch {
	case err != nil:
		return err
	case !isPerson(by):
		return fmt.Errorf("a rule needs a person's name to approve it, not %q", by)
	case !validDate(on):
		return fmt.Errorf("%q is not a YYYY-MM-DD date", on)
	case !oneOf(r.Status, Proposed, Off):
		return fmt.Errorf("rule %s is %s, so it cannot be approved", id, r.Status)
	case r.Status == Off && on < r.ClosedOn:
		return fmt.Errorf("rule %s was switched off on %s, after that date", id, r.ClosedOn)
	}
	if err := r.check(); err != nil {
		return err
	}
	r.Status, r.ApprovedBy, r.ApprovedOn = On, strings.TrimSpace(by), on
	r.ClosedBy, r.ClosedOn, r.Why, r.SinceOn, r.Uses, r.Undone = "", "", "", Tally{}, 0, 0
	return nil
}

// Close rejects a proposed rule or switches off one that is on.
func (rb *RuleBook) Close(id, by, on, why string) error {
	r, err := rb.find(id)
	switch {
	case err != nil:
		return err
	case !isPerson(by):
		return fmt.Errorf("this needs a person's name, not %q", by)
	case !validDate(on):
		return fmt.Errorf("%q is not a YYYY-MM-DD date", on)
	case r.Status == Proposed:
		r.Status = Rejected
	case r.Status == On:
		r.Status = Off
	default:
		return fmt.Errorf("rule %s is already %s", id, r.Status)
	}
	r.ClosedBy, r.ClosedOn, r.Why = strings.TrimSpace(by), on, why
	return nil
}

func ruleFacts(t *Trip, payer string, f Facts) map[string]string {
	yes := func(v bool) string {
		if v {
			return "yes"
		}
		return "no"
	}
	return map[string]string{"payer_id": payer, "emergency": yes(t.Emergency), "repetitive": yes(t.Repetitive), "eligibility": f.Eligibility}
}

func (r *Rule) fits(f map[string]string) bool {
	for k, v := range r.Conditions {
		if !oneOf(f[k], v...) {
			return false
		}
	}
	return true
}

type habit struct {
	d *Decision
	f map[string]string
}

// result judges the claim a decision led to: denied, or past the filing limit unsent, is bad.
func (b *Book) result(d *Decision) (bad, answered bool) {
	var c *Claim
	if d.ClaimID != "" {
		c = b.claims[d.ClaimID]
	}
	if c == nil {
		return false, false
	}
	if c.SentOn == nil {
		t, p := b.trips[c.TripID], b.payers[c.PayerID]
		if !b.redone[c.ClaimID] && p.FilingLimitDays > 0 && AddDays(t.ServiceDate, p.FilingLimitDays) < b.AsOf {
			return true, true
		}
		return false, false
	}
	// A claim that waits for an answer longer than the window still counts as not denied: the same for every group compared here.
	if AddDays(*c.SentOn, rulesWindow) > b.AsOf {
		return false, false
	}
	for _, x := range b.denied[c.ClaimID] {
		if x.DeniedOn <= AddDays(*c.SentOn, rulesWindow) {
			return true, true
		}
	}
	return false, true
}

func (t *Tally) add(bad, answered bool) {
	if answered {
		t.Answered++
		if bad {
			t.Bad++
		}
	}
}

// habits collects people's decisions for one agency and topic, oldest first. Decisions made by rules
// are left out, or a rule would keep proving itself right. Only the last answer to each question on a trip counts.
func (b *Book) habits(agency, topic string) []habit {
	last := map[string]*Decision{}
	for i := range b.Decisions {
		d := &b.Decisions[i]
		if d.AgencyID != agency || d.Topic != topic || d.MadeBy != "person" || d.UndoneOn != nil || learnable[topic][d.Action] == "" {
			continue
		}
		if o := last[d.TripID]; o == nil || o.DecidedOn < d.DecidedOn || (o.DecidedOn == d.DecidedOn && o.DecisionID < d.DecisionID) {
			last[d.TripID] = d
		}
	}
	out := make([]habit, 0, len(last))
	for _, d := range last {
		out = append(out, habit{d, ruleFacts(b.trips[d.TripID], d.PayerID, d.Facts)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].d.DecidedOn != out[j].d.DecidedOn {
			return out[i].d.DecidedOn < out[j].d.DecidedOn
		}
		return out[i].d.DecisionID < out[j].d.DecisionID
	})
	return out
}

func agree(l []habit) (action string, n int) {
	by := map[string]int{}
	for _, h := range l {
		by[h.d.Action]++
	}
	for a, k := range by {
		if k > n || (k == n && a < action) {
			action, n = a, k
		}
	}
	return
}

type cond struct{ field, value string }

func pickHabits(l []habit, cs []cond) []habit {
	var out []habit
	for _, h := range l {
		ok := true
		for _, c := range cs {
			ok = ok && h.f[c.field] == c.value
		}
		if ok {
			out = append(out, h)
		}
	}
	return out
}

// steady says whether a group is one habit. It fails if some part of the group does the opposite.
func steady(l []habit, fields []string) (string, bool) {
	a, n := agree(l)
	if len(l) < minSame || float64(n) < minAlike*float64(len(l)) {
		return a, false
	}
	parts := map[cond][]habit{}
	for _, h := range l {
		for _, f := range fields {
			parts[cond{f, h.f[f]}] = append(parts[cond{f, h.f[f]}], h)
		}
	}
	for _, p := range parts {
		if x, _ := agree(p); len(p) >= 3 && x != a {
			return a, false
		}
	}
	return a, true
}

// findHabits searches from the widest group to the narrowest, using at most two conditions.
func findHabits(all []habit, fields []string) [][]cond {
	var one []cond
	seen := map[cond]bool{}
	for _, h := range all {
		for _, f := range fields {
			if c := (cond{f, h.f[f]}); !seen[c] {
				seen[c] = true
				one = append(one, c)
			}
		}
	}
	sort.Slice(one, func(i, j int) bool {
		if one[i].field != one[j].field {
			return one[i].field < one[j].field
		}
		return one[i].value < one[j].value
	})
	tries := [][]cond{{}}
	for _, c := range one {
		tries = append(tries, []cond{c})
	}
	for i := range one {
		for j := i + 1; j < len(one); j++ {
			if one[i].field != one[j].field {
				tries = append(tries, []cond{one[i], one[j]})
			}
		}
	}
	size := map[int]int{}
	for i, t := range tries {
		size[i] = len(pickHabits(all, t))
	}
	order := make([]int, len(tries))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		a, b := order[x], order[y]
		if len(tries[a]) != len(tries[b]) {
			return len(tries[a]) < len(tries[b])
		}
		return size[a] > size[b]
	})
	covered := map[*Decision]bool{}
	var out [][]cond
	for _, i := range order {
		g := pickHabits(all, tries[i])
		fresh := 0
		for _, h := range g {
			if !covered[h.d] {
				fresh++
			}
		}
		if fresh < minSame {
			continue
		}
		// Search enough small groups and one will look perfect by luck. A narrower habit counts only if the rest really is different.
		if a, ok := steady(g, fields); ok && (len(tries[i]) == 0 || byLuck(differ(g, nil, a), differ(all, g, a)) < bySearch) {
			out = append(out, tries[i])
			for _, h := range g {
				covered[h.d] = true
			}
		}
	}
	return out
}

// differ counts answers other than a, leaving out the decisions in skip.
func differ(l, skip []habit, a string) Tally {
	not := map[*Decision]bool{}
	for _, h := range skip {
		not[h.d] = true
	}
	var t Tally
	for _, h := range l {
		if !not[h.d] {
			t.add(h.d.Action != a, true)
		}
	}
	return t
}

// propose turns one habit into a rule, or returns nil when the newest decisions do not back it up.
func (b *Book) propose(agency, topic string, all, learn []habit, cs []cond) *Rule {
	g := pickHabits(learn, cs)
	action, n := agree(g)
	r := &Rule{AgencyID: agency, Status: Proposed, Topic: topic, Action: action, Conditions: map[string][]string{}, Decisions: len(g), Agreed: n, ProposedOn: b.AsOf}
	// The rule covers only what billers have actually faced. A new payer, for example, is never covered.
	billers := map[string]bool{}
	for _, f := range ruleFields[topic] {
		have := map[string]bool{}
		for _, h := range g {
			if h.d.Action == action {
				have[h.f[f]] = true
				billers[h.d.BillerID] = true
			}
		}
		for v := range have {
			r.Conditions[f] = append(r.Conditions[f], v)
		}
		sort.Strings(r.Conditions[f])
	}
	r.Billers = len(billers)
	later, same := 0, 0
	for _, h := range all[len(learn):] {
		if r.fits(h.f) {
			later++
			if h.d.Action == action {
				same++
			}
		}
	}
	if later < minLater || float64(same) < minLaterSame*float64(later) {
		return nil
	}
	r.LaterTest = fmt.Sprintf("Billers also gave this answer on %d of the %d newest matching decisions, which were kept aside", same, later)
	r.RuleID = r.id()
	r.Words = b.ruleWords(r, all)
	r.Limits = "It answers only situations this agency's billers have already faced. A new payer, or a trip with a missing signature or certification, still goes to a person."
	r.Replay = b.replay(r, all)
	if f := r.Replay.Followed; f.Answered >= minResults && f.rate() >= badEnough {
		r.Status = Withheld
		r.Why = fmt.Sprintf("Billers nearly always do this, but %d of %d claims were denied or too late. The habit needs a person's look, not a rule.", f.Bad, f.Answered)
	}
	return r
}

func (b *Book) ruleWords(r *Rule, all []habit) string {
	faced := map[string]map[string]bool{}
	for _, h := range all {
		for f, v := range h.f {
			if faced[f] == nil {
				faced[f] = map[string]bool{}
			}
			faced[f][v] = true
		}
	}
	say := map[string]map[string]string{
		"emergency":   {"yes": "the trip was an emergency", "no": "the trip was not an emergency"},
		"repetitive":  {"yes": "it is a repeating trip", "no": "it is not a repeating trip"},
		"eligibility": {"active": "coverage is active", "inactive": "coverage is inactive", "other_payer": "eligibility names another payer", "unchecked": "eligibility was not checked"},
	}
	s := "When " + topicWords[r.Topic]
	for _, f := range ruleFields[r.Topic] {
		if len(r.Conditions[f]) == len(faced[f]) {
			continue // it covers everything the billers have faced, so there is nothing to say
		}
		l := []string{}
		for _, v := range r.Conditions[f] {
			if f == "payer_id" {
				l = append(l, b.payers[v].Name)
			} else {
				l = append(l, say[f][v])
			}
		}
		if f == "payer_id" {
			s += " and the payer is " + orList(l)
		} else {
			s += " and " + orList(l)
		}
	}
	return s + ", " + learnable[r.Topic][r.Action] + "."
}

func orList(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " or " + l[len(l)-1]
}

func (b *Book) replay(r *Rule, all []habit) Replay {
	p := Replay{ChangedList: []Change{}}
	for _, h := range all {
		if !r.fits(h.f) {
			continue
		}
		p.Matched++
		bad, ok := b.result(h.d)
		if h.d.Action == r.Action {
			p.Same++
			p.Followed.add(bad, ok)
			continue
		}
		p.Changed++
		p.Otherwise.add(bad, ok)
		res := "Not answered yet"
		if ok && bad {
			res = "Denied or too late"
		} else if ok {
			res = "Not denied"
		}
		p.ChangedList = append(p.ChangedList, Change{h.d.TripID, h.d.DecidedOn, learnable[r.Topic][h.d.Action], learnable[r.Topic][r.Action], res})
	}
	p.Words = fmt.Sprintf("On %d past decisions it gives the billers' answer %s and a different one %s.", p.Matched, times(p.Same), times(p.Changed))
	if f := p.Followed; f.Answered > 0 {
		p.Words += fmt.Sprintf(" When billers did this, %d of %d claims were denied or too late.", f.Bad, f.Answered)
	}
	if o := p.Otherwise; o.Answered > 0 {
		p.Words += fmt.Sprintf(" When they did something else, it was %d of %d.", o.Bad, o.Answered)
	}
	if p.Changed > 0 {
		p.Words += " Nobody can know how those trips would have ended with the other answer."
	}
	return p
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// UpdateRules judges the rules that are on, then looks for new habits. It can switch a rule off. It can never switch one on.
func UpdateRules(b *Book, rb *RuleBook) error {
	if rb.AsOf > b.AsOf {
		return fmt.Errorf("the rules file is from %s, later than the book (%s)", rb.AsOf, b.AsOf)
	}
	for i := range rb.Rules {
		if err := rb.Rules[i].check(); err != nil {
			return err
		}
		if rb.Rules[i].Status == On {
			b.judge(&rb.Rules[i])
		}
	}
	keep := []Rule{}
	for _, r := range rb.Rules {
		if r.Status != Proposed && r.Status != Withheld { // these two are worked out again from today's evidence
			keep = append(keep, r)
		}
	}
	old := map[string]string{}
	for _, r := range rb.Rules {
		old[r.RuleID] = r.ProposedOn
	}
	topics := make([]string, 0, len(learnable))
	for t := range learnable {
		topics = append(topics, t)
	}
	sort.Strings(topics)
	for _, a := range b.Agencies {
		for _, topic := range topics {
			all := b.habits(a.AgencyID, topic)
			learn := all[:len(all)*3/4]
			for _, cs := range findHabits(learn, ruleFields[topic]) {
				r := b.propose(a.AgencyID, topic, all, learn, cs)
				if r == nil || b.answeredBefore(r, keep, all) {
					continue
				}
				if d := old[r.RuleID]; d != "" {
					r.ProposedOn = d
				}
				keep = append(keep, *r)
			}
		}
	}
	rb.Rules, rb.AsOf = keep, b.AsOf
	return nil
}

// answeredBefore is true when a person has already dealt with nearly the same rule, so a small
// change in wording cannot bring back a rule that was rejected or switched off.
func (b *Book) answeredBefore(r *Rule, rules []Rule, all []habit) bool {
	for i := range rules {
		o := &rules[i]
		if o.AgencyID != r.AgencyID || o.Topic != r.Topic || o.Action != r.Action || !oneOf(o.Status, On, Off, Rejected) {
			continue
		}
		mine, both := 0, 0
		for _, h := range all {
			if r.fits(h.f) {
				mine++
				if o.fits(h.f) {
					both++
				}
			}
		}
		if both*2 >= mine {
			return true
		}
	}
	return false
}

// judge compares a rule's results since approval with the results billers had before it.
func (b *Book) judge(r *Rule) {
	b.tallyOnly(r)
	before, now := r.Replay.Followed, r.SinceOn
	why := ""
	switch {
	case r.Undone >= 3 && r.Undone*10 >= r.Uses:
		why = fmt.Sprintf("People undid it %d of %d times.", r.Undone, r.Uses)
	case now.Answered >= minResults && before.Answered >= minResults && now.rate() > before.rate() && byLuck(before, now) < 0.05:
		why = fmt.Sprintf("Results got worse. Before the rule, %d of %d claims were denied or too late. Since then, %d of %d.", before.Bad, before.Answered, now.Bad, now.Answered)
	case now.Answered >= minResults && before.Answered < minResults && now.rate() >= badEnough:
		why = fmt.Sprintf("%d of %d claims since it was turned on were denied or too late.", now.Bad, now.Answered)
	}
	if why != "" {
		r.Status, r.ClosedBy, r.ClosedOn, r.Why = Off, "automatic", b.AsOf, why
	}
}

// tallyOnly counts what a rule has done since it was approved.
func (b *Book) tallyOnly(r *Rule) {
	r.SinceOn, r.Uses, r.Undone = Tally{}, 0, 0
	for i := range b.Decisions {
		d := &b.Decisions[i]
		if d.MadeBy != "rule" || d.RuleID != r.RuleID || d.DecidedOn < r.ApprovedOn {
			continue
		}
		r.Uses++
		if d.UndoneOn != nil {
			r.Undone++
			continue
		}
		r.SinceOn.add(b.result(d))
	}
}

// byLuck is the chance of seeing results at least this much worse if nothing had changed (Fisher's exact test, one side).
func byLuck(before, now Tally) float64 {
	choose := func(n, k int) float64 {
		a, _ := math.Lgamma(float64(n + 1))
		b, _ := math.Lgamma(float64(k + 1))
		c, _ := math.Lgamma(float64(n - k + 1))
		return a - b - c
	}
	bad, n := before.Bad+now.Bad, before.Answered+now.Answered
	p := 0.0
	for k := now.Bad; k <= now.Answered && k <= bad; k++ {
		if bad-k <= before.Answered {
			p += math.Exp(choose(now.Answered, k) + choose(before.Answered, bad-k) - choose(n, bad))
		}
	}
	return math.Min(p, 1)
}

// Answer is a rule's reply to an open question. The billing software carries it out and
// records it as a decision with made_by "rule".
type Answer struct {
	QuestionID string `json:"question_id"`
	TripID     string `json:"trip_id"`
	ClaimID    string `json:"claim_id"`
	AgencyID   string `json:"agency_id"`
	RuleID     string `json:"rule_id"`
	Topic      string `json:"topic"`
	Action     string `json:"action"`
	Words      string `json:"words"`
}

// Answers is the file of replies.
type Answers struct {
	AsOf        string   `json:"as_of"`
	Answers     []Answer `json:"answers"`
	LeftToAsk   int      `json:"questions_left_for_people"`
	Disagreeing int      `json:"questions_where_rules_disagree"`
}

// AnswerQuestions uses only rules that are on. A trip with a missing signature or certification
// always goes to a person, and so does one where two rules disagree.
func AnswerQuestions(b *Book, rb *RuleBook) Answers {
	out := Answers{AsOf: b.AsOf, Answers: []Answer{}}
	for _, q := range b.Questions {
		var hit *Rule
		clash := false
		f := ruleFacts(b.trips[q.TripID], q.PayerID, q.Facts)
		for i := range rb.Rules {
			r := &rb.Rules[i]
			if r.Status != On || r.check() != nil || r.AgencyID != q.AgencyID || r.Topic != q.Topic || !r.fits(f) {
				continue
			}
			if hit != nil && hit.Action != r.Action {
				clash = true
			}
			hit = r
		}
		if clash {
			out.Disagreeing++
		}
		if hit == nil || clash || q.Facts.Signature == "missing" || q.Facts.Certification == "missing" {
			out.LeftToAsk++
			continue
		}
		out.Answers = append(out.Answers, Answer{q.QuestionID, q.TripID, q.ClaimID, q.AgencyID, hit.RuleID, q.Topic, hit.Action, hit.Words})
	}
	return out
}
