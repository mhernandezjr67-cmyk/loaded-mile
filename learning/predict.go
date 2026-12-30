package learning

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// AnswerDays is how long a claim gets to be answered before it counts. Every
// claim is judged by the same window, so quick denials cannot look worse than
// slow payments.
const AnswerDays = 60

const (
	minHistory   = 300 // answered claims needed before anything is predicted
	minDenials   = 40
	minOfReason  = 15 // denials for one reason before that reason gets its own model
	minOfFeature = 15 // claims that must share a feature before it is used
)

// outcome says what happened to a sent claim within its first `window` days.
// ok is false when the claim is too new or was never answered.
func (b *Book) outcome(c *Claim, window int) (reason string, denied, ok bool) {
	if c.SentOn == nil {
		return "", false, false
	}
	end := AddDays(*c.SentOn, window)
	if end > b.AsOf {
		return "", false, false
	}
	for _, d := range b.denied[c.ClaimID] {
		if d.DeniedOn <= end {
			return reasonOf(d.ReasonCode).Key, true, true
		}
	}
	for _, p := range b.paid[c.ClaimID] {
		if p.PaidOn <= end {
			return "", false, true
		}
	}
	return "", false, false
}

type feature struct{ field, value string }

// features lists what is known before a claim is sent. Nothing here may come from a denial or a payment.
func (b *Book) features(c *Claim) []feature {
	t, p, f := b.trips[c.TripID], b.payers[c.PayerID], c.Facts
	on := b.AsOf
	if c.SentOn != nil {
		on = *c.SentOn
	}
	wait := Days(t.ServiceDate, on)
	age := "same week"
	switch {
	case p.FilingLimitDays > 0 && wait > p.FilingLimitDays:
		age = "past the limit"
	case p.FilingLimitDays > 0 && wait*10 > p.FilingLimitDays*8:
		age = "near the limit"
	case wait > 30:
		age = "over 30 days"
	case wait > 7:
		age = "8 to 30 days"
	}
	miles := "under 10"
	if t.MilesTenths >= 250 {
		miles = "25 or more"
	} else if t.MilesTenths >= 100 {
		miles = "10 to 25"
	}
	yes := func(v bool) string {
		if v {
			return "yes"
		}
		return "no"
	}
	em, code := yes(t.Emergency), t.BaseCode
	return []feature{
		{"payer", c.PayerID}, {"payer_kind", p.Kind}, {"level", code}, {"emergency", em}, {"repetitive", yes(t.Repetitive)},
		{"route", t.Origin + t.Destination}, {"authorization", f.Authorization}, {"certification", f.Certification}, {"signature", f.Signature},
		{"eligibility", f.Eligibility}, {"pickup_address", f.PickupAddress}, {"run_report", f.RunReport}, {"age", age}, {"miles", miles},
		{"crew", t.CrewID}, {"agency", t.AgencyID}, {"resend", yes(c.ReplacesClaimID != "")},
		// Pairs: a missing paper matters to some payers and not to others.
		{"authorization", f.Authorization + "&" + p.Kind}, {"authorization", f.Authorization + "&" + c.PayerID}, {"eligibility", f.Eligibility + "&" + p.Kind},
		{"run_report", f.RunReport + "&" + c.PayerID}, {"run_report", f.RunReport + "&" + c.PayerID + "&" + em}, {"certification", f.Certification + "&" + p.Kind},
		{"payer", c.PayerID + "&" + em}, {"route", t.Origin + t.Destination + "&" + p.Kind}, {"repetitive", yes(t.Repetitive) + "&" + p.Kind},
	}
}

// Model predicts denials. Train it again whenever new answers arrive.
type Model struct {
	TrainedTo string  // the last day it knows about
	Claims    int     // answered claims it learned from
	Denied    int     // of those, denied
	Cutoff    float64 // flag a claim at or above this chance
	vocab     map[feature]int
	names     []feature
	any       *logit
	why       map[string]*logit
	rate      map[string]float64
}

// ErrNotEnough means there is too little history to predict honestly.
var ErrNotEnough = errors.New("not enough history to predict")

type example struct {
	c      *Claim
	x      []feature
	reason string
	denied bool
}

func (b *Book) examples(use func(*Claim) bool) []example {
	var out []example
	for i := range b.Claims {
		c := &b.Claims[i]
		if use != nil && !use(c) {
			continue
		}
		if r, d, ok := b.outcome(c, AnswerDays); ok {
			out = append(out, example{c, b.features(c), r, d})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if *out[i].c.SentOn != *out[j].c.SentOn {
			return *out[i].c.SentOn < *out[j].c.SentOn
		}
		return out[i].c.ClaimID < out[j].c.ClaimID
	})
	return out
}

// Train learns from every answered claim in the book.
func Train(b *Book) (*Model, error) { return train(b, nil) }

func train(b *Book, use func(*Claim) bool) (*Model, error) {
	ex := b.examples(use)
	denied := 0
	for _, e := range ex {
		if e.denied {
			denied++
		}
	}
	if len(ex) < minHistory || denied < minDenials {
		return nil, fmt.Errorf("%w: %d answered claims and %d denials, and it needs %d and %d", ErrNotEnough, len(ex), denied, minHistory, minDenials)
	}
	// The strength of the penalty and the cutoff are chosen on the newest fifth of the history, which the trial fits have not seen.
	at := len(ex) * 4 / 5
	bestRidge, bestLoss, cutoff := 3.0, math.Inf(1), 0.5
	for _, ridge := range []float64{1, 3, 10, 30} {
		m := fit(ex[:at], ridge)
		loss := 0.0
		p := make([]float64, 0, len(ex)-at)
		for _, e := range ex[at:] {
			c := m.any.chance(m.index(e.x))
			p = append(p, c)
			if !e.denied {
				c = 1 - c
			}
			loss -= math.Log(math.Max(c, 1e-9))
		}
		if loss < bestLoss {
			bestRidge, bestLoss, cutoff = ridge, loss, bestCutoff(p, ex[at:])
		}
	}
	m := fit(ex, bestRidge)
	m.TrainedTo, m.Claims, m.Denied, m.Cutoff = b.AsOf, len(ex), denied, cutoff
	return m, nil
}

// bestCutoff balances denials caught against false alarms (the F1 score).
func bestCutoff(p []float64, ex []example) float64 {
	best, at := -1.0, 0.5
	for c := 0.05; c < 0.9; c += 0.01 {
		var hit, flag, all float64
		for i, e := range ex {
			if e.denied {
				all++
			}
			if p[i] >= c {
				flag++
				if e.denied {
					hit++
				}
			}
		}
		if f := 2 * hit / math.Max(flag+all, 1); f > best {
			best, at = f, c
		}
	}
	return math.Round(at*100) / 100
}

func fit(ex []example, ridge float64) *Model {
	m := &Model{vocab: map[feature]int{}, why: map[string]*logit{}, rate: map[string]float64{}}
	seen := map[feature]int{}
	for _, e := range ex {
		for _, f := range e.x {
			seen[f]++
		}
	}
	for f, n := range seen {
		if n >= minOfFeature && n < len(ex) {
			m.names = append(m.names, f)
		}
	}
	sort.Slice(m.names, func(i, j int) bool {
		if m.names[i].field != m.names[j].field {
			return m.names[i].field < m.names[j].field
		}
		return m.names[i].value < m.names[j].value
	})
	for i, f := range m.names {
		m.vocab[f] = i + 1
	}
	rows, y, by := make([][]int, len(ex)), make([]bool, len(ex)), map[string]int{}
	for i, e := range ex {
		rows[i], y[i] = m.index(e.x), e.denied
		if e.denied {
			by[e.reason]++
		}
	}
	m.any = fitLogit(rows, y, len(m.names), ridge)
	for _, r := range Reasons {
		n := by[r.Key]
		m.rate[r.Key] = float64(n) / float64(len(ex))
		if n < minOfReason {
			continue
		}
		for i, e := range ex {
			y[i] = e.denied && e.reason == r.Key
		}
		m.why[r.Key] = fitLogit(rows, y, len(m.names), ridge)
	}
	return m
}

func (m *Model) index(x []feature) []int {
	var out []int
	for _, f := range x {
		if j := m.vocab[f]; j > 0 {
			out = append(out, j)
		}
	}
	return out
}

func (m *Model) likely(x []int) string {
	best, at := -1.0, "other"
	for _, r := range Reasons {
		p := m.rate[r.Key]
		if w := m.why[r.Key]; w != nil {
			p = w.chance(x)
		}
		if p > best {
			best, at = p, r.Key
		}
	}
	return at
}

// Prediction is what the model says about one claim that has not been sent.
type Prediction struct {
	ClaimID       string   `json:"claim_id"`
	TripID        string   `json:"trip_id"`
	AgencyID      string   `json:"agency_id"`
	PayerID       string   `json:"payer_id"`
	DenialChance  float64  `json:"denial_chance"`
	Flagged       bool     `json:"flagged"`
	LikelyReason  string   `json:"likely_reason"`
	ReasonWords   string   `json:"reason_words"`
	Because       []string `json:"because"`
	Fix           string   `json:"fix"`
	ExpectedCents int64    `json:"expected_allowed_cents"`
	Estimated     bool     `json:"expected_is_estimate"`
}

// Predictions is the file the predictor writes.
type Predictions struct {
	AsOf          string       `json:"as_of"`
	TrainedClaims int          `json:"trained_on_claims"`
	TrainedDenied int          `json:"trained_on_denials"`
	Cutoff        float64      `json:"flag_at_or_above"`
	Note          string       `json:"note"`
	Claims        []Prediction `json:"claims"`
}

// Predict looks at every claim that has not been sent, the riskiest first.
func (m *Model) Predict(b *Book) Predictions {
	out := Predictions{AsOf: b.AsOf, TrainedClaims: m.Claims, TrainedDenied: m.Denied, Cutoff: m.Cutoff, Claims: []Prediction{},
		Note: "A chance, not a verdict. It never holds, sends or changes a claim."}
	value := b.values()
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.SentOn != nil || b.redone[c.ClaimID] || b.trips[c.TripID].NotBillableReason != "" {
			continue
		}
		f := b.features(c)
		x := m.index(f)
		p := m.any.chance(x)
		r := reasonByKey(m.likely(x))
		cents, est := value(b.trips[c.TripID], c)
		out.Claims = append(out.Claims, Prediction{ClaimID: c.ClaimID, TripID: c.TripID, AgencyID: c.AgencyID, PayerID: c.PayerID, DenialChance: math.Round(p*1000) / 1000,
			Flagged: p >= m.Cutoff, LikelyReason: r.Key, ReasonWords: r.Words, Because: m.because(b, c, x, r.Key), Fix: r.Fix, ExpectedCents: cents, Estimated: est})
	}
	sort.SliceStable(out.Claims, func(i, j int) bool { return out.Claims[i].DenialChance > out.Claims[j].DenialChance })
	return out
}

// because turns the largest weights into words. It compares the claim with an average one.
func (m *Model) because(b *Book, c *Claim, x []int, reason string) []string {
	w := m.why[reason]
	if w == nil {
		w = m.any
	}
	on := map[int]bool{}
	for _, j := range x {
		on[j] = true
	}
	push := map[string]float64{}
	for i, f := range m.names {
		v := 0.0
		if on[i+1] {
			v = 1
		}
		push[f.field] += w.w[i+1] * (v - w.mean[i+1])
	}
	fields := make([]string, 0, len(push))
	for f, v := range push {
		if v > 0.25 {
			fields = append(fields, f)
		}
	}
	sort.Slice(fields, func(i, j int) bool {
		if push[fields[i]] != push[fields[j]] {
			return push[fields[i]] > push[fields[j]]
		}
		return fields[i] < fields[j]
	})
	out := []string{}
	for _, f := range fields {
		if s := b.words(f, c); s != "" && len(out) < 3 && !oneOf(s, out...) {
			out = append(out, s)
		}
	}
	return out
}

func (b *Book) words(field string, c *Claim) string {
	t, p, f := b.trips[c.TripID], b.payers[c.PayerID], c.Facts
	paper := func(name, v string) string {
		return map[string]string{"missing": name + " is missing", "on_file": name + " is on file, but these claims are still denied more than most", "not_needed": ""}[v]
	}
	switch field {
	case "authorization":
		return paper("The authorization", f.Authorization)
	case "certification":
		return paper("The physician certification", f.Certification)
	case "signature":
		return paper("The signature", f.Signature)
	case "eligibility":
		return map[string]string{"inactive": "Coverage shows as inactive", "other_payer": "Eligibility names another payer", "unchecked": "Eligibility was not checked"}[f.Eligibility]
	case "pickup_address":
		if f.PickupAddress == "incomplete" {
			return "The pickup address is incomplete"
		}
	case "run_report":
		if f.RunReport == "not_attached" {
			return "The run report is not attached"
		}
	case "payer", "payer_kind":
		return p.Name + " denies this more often than most"
	case "route":
		return fmt.Sprintf("Trips coded %s%s are denied more often for this", t.Origin, t.Destination)
	case "crew":
		return "Charts from crew " + t.CrewID + " are denied more often for this"
	case "level":
		return t.BaseCode + " claims are denied more often for this"
	case "age":
		return fmt.Sprintf("It has been %d days since the trip", Days(t.ServiceDate, b.AsOf))
	case "repetitive":
		if t.Repetitive {
			return "It is a repeating, scheduled trip"
		}
	case "emergency":
		if t.Emergency {
			return "Emergency trips are denied more often for this"
		}
		return "Non-emergency trips are denied more often for this"
	case "miles":
		return "Trips of this length are denied more often for this"
	case "resend":
		if c.ReplacesClaimID != "" {
			return "It replaces a claim that was already denied"
		}
	}
	return ""
}

// values returns what a trip should bring in. When the book does not say, it uses the
// middle amount this payer allowed for the same level of service, and says it is an estimate.
func (b *Book) values() func(*Trip, *Claim) (int64, bool) {
	past := map[string][]int64{}
	for _, p := range b.Payments {
		if p.AllowedCents > 0 {
			k := b.claims[p.ClaimID].PayerID + " " + b.trips[p.TripID].BaseCode
			past[k] = append(past[k], p.AllowedCents)
		}
	}
	for _, l := range past {
		sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
	}
	return func(t *Trip, c *Claim) (int64, bool) {
		payer := t.PayerID
		if c != nil {
			payer = c.PayerID
			if c.ExpectedAllowedCents != nil {
				return *c.ExpectedAllowedCents, false
			}
		}
		if t.ExpectedAllowedCents != nil && payer == t.PayerID {
			return *t.ExpectedAllowedCents, false
		}
		if l := past[payer+" "+t.BaseCode]; len(l) >= 5 {
			return l[len(l)/2], true
		}
		return 0, true
	}
}
