package learning

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
)

// Score says how well one way of picking claims did on claims it had never seen.
type Score struct {
	Flagged   int     `json:"flagged"`
	Caught    int     `json:"denials_caught"`
	Precision float64 `json:"share_of_flags_that_were_right"`
	Recall    float64 `json:"share_of_denials_caught"`
}

// Band compares what was predicted with what happened.
type Band struct {
	From      float64 `json:"from"`
	To        float64 `json:"to"`
	Claims    int     `json:"claims"`
	Predicted float64 `json:"average_predicted"`
	Actual    float64 `json:"actually_denied"`
}

// Slice is the result for one agency or payer.
type Slice struct {
	Name   string `json:"name"`
	Claims int    `json:"claims"`
	Denied int    `json:"denied"`
	Score
}

// Accuracy is the honest report card.
type Accuracy struct {
	TrainedTo    string     `json:"trained_to"`
	TestFrom     string     `json:"test_from"`
	TestTo       string     `json:"test_to"`
	TrainClaims  int        `json:"trained_on_claims"`
	TestClaims   int        `json:"test_claims"`
	TestDenied   int        `json:"test_denied"`
	Unanswered   int        `json:"test_claims_never_answered"`
	Cutoff       float64    `json:"flag_at_or_above"`
	Quiet        string     `json:"no_warnings_because,omitempty"`
	Model        Score      `json:"model"`
	Range        [4]float64 `json:"model_95_percent_range"` // precision low, high, recall low, high
	Checklist    Score      `json:"simple_checklist"`
	AUC          float64    `json:"ranking_score_auc"`
	ChecklistAUC float64    `json:"checklist_ranking_score_auc"`
	Brier        float64    `json:"brier_error"`
	BrierBase    float64    `json:"brier_error_if_always_guessing_the_average"`
	ReasonRight  int        `json:"caught_denials_with_the_right_reason"`
	Bands        []Band     `json:"predicted_against_actual"`
	ByAgency     []Slice    `json:"by_agency"`
	ByPayer      []Slice    `json:"by_payer"`
	Words        string     `json:"words"`
	chances      map[string]float64
}

type tested struct {
	example
	p     float64
	flag  bool
	check bool
	why   string
}

func score(l []tested, flag func(tested) bool) Score {
	var s Score
	all := 0
	for _, t := range l {
		if t.denied {
			all++
		}
		if flag(t) {
			s.Flagged++
			if t.denied {
				s.Caught++
			}
		}
	}
	s.Precision, s.Recall = ratio(s.Caught, s.Flagged), ratio(s.Caught, all)
	return s
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return math.Round(float64(a)/float64(b)*1000) / 1000
}

// checklist is the simple rival: flag any claim with a paper missing or coverage in doubt.
func checklist(f Facts) bool {
	return f.Authorization == "missing" || f.Certification == "missing" || f.Signature == "missing" || f.Eligibility != "active" || f.PickupAddress == "incomplete"
}

func auc(l []tested, by func(tested) float64) float64 {
	s := append([]tested(nil), l...)
	sort.SliceStable(s, func(i, j int) bool { return by(s[i]) < by(s[j]) })
	rank, pos := 0.0, 0
	for i := 0; i < len(s); {
		j := i
		for j < len(s) && by(s[j]) == by(s[i]) {
			j++
		}
		for k := i; k < j; k++ {
			if s[k].denied {
				rank += float64(i+j+1) / 2
				pos++
			}
		}
		i = j
	}
	neg := len(s) - pos
	if pos == 0 || neg == 0 {
		return 0.5
	}
	return (rank - float64(pos*(pos+1))/2) / float64(pos*neg)
}

// Measure trains on what was known at the end of trainTo, then predicts every claim sent after that day.
// The answers to those claims play no part in the training.
func Measure(b *Book, trainTo string) (*Accuracy, error) { return measure(b, trainTo, nil, nil) }

// MeasureNewAgency trains without one agency and tests on that agency alone, as if it had just signed up.
func MeasureNewAgency(b *Book, trainTo, agency string) (*Accuracy, error) {
	return measure(b, trainTo, func(c *Claim) bool { return c.AgencyID != agency }, func(c *Claim) bool { return c.AgencyID == agency })
}

func measure(b *Book, trainTo string, learnFrom, testOn func(*Claim) bool) (*Accuracy, error) {
	m, err := train(b.At(trainTo), learnFrom)
	if err != nil {
		return nil, err
	}
	a := &Accuracy{TrainedTo: trainTo, TrainClaims: m.Claims, Cutoff: m.Cutoff, Quiet: m.Quiet, chances: map[string]float64{}, Bands: []Band{}, ByAgency: []Slice{}, ByPayer: []Slice{}}
	later := func(c *Claim) bool { return *c.SentOn > trainTo && (testOn == nil || testOn(c)) }
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.SentOn == nil || !later(c) || AddDays(*c.SentOn, AnswerDays) > b.AsOf {
			continue
		}
		if _, _, ok := b.outcome(c, AnswerDays); !ok {
			a.Unanswered++
		}
	}
	var l []tested
	for _, e := range b.examples(func(c *Claim) bool { return c.SentOn != nil && later(c) }) {
		x := m.index(e.x)
		p := m.any.chance(x)
		l = append(l, tested{e, p, m.flag(p, e.c.PayerID), checklist(e.c.Facts), m.likely(x)})
		a.chances[e.c.ClaimID] = p
	}
	if len(l) == 0 {
		return nil, fmt.Errorf("no claim sent after %s has had %d days to be answered", trainTo, AnswerDays)
	}
	a.TestFrom, a.TestTo, a.TestClaims = *l[0].c.SentOn, *l[len(l)-1].c.SentOn, len(l)
	for _, t := range l {
		y := 0.0
		if t.denied {
			y = 1
			a.TestDenied++
			if t.flag && t.why == t.reason {
				a.ReasonRight++
			}
		}
		a.Brier += (t.p - y) * (t.p - y)
	}
	flag := func(t tested) bool { return t.flag }
	a.Model, a.Checklist = score(l, flag), score(l, func(t tested) bool { return t.check })
	n := float64(len(l))
	base := float64(m.Denied) / float64(m.Claims)
	for _, t := range l {
		y := 0.0
		if t.denied {
			y = 1
		}
		a.BrierBase += (base - y) * (base - y) / n
	}
	a.Brier = round4(a.Brier / n)
	a.BrierBase = round4(a.BrierBase)
	a.AUC = round4(auc(l, func(t tested) float64 { return t.p }))
	a.ChecklistAUC = round4(auc(l, func(t tested) float64 {
		if t.check {
			return 1
		}
		return 0
	}))
	// Draw the test claims again many times to see how much luck is in the two shares.
	r := rand.New(rand.NewPCG(1, 2))
	var pr, re []float64
	for i := 0; i < 1000; i++ {
		s := make([]tested, len(l))
		for j := range s {
			s[j] = l[r.IntN(len(l))]
		}
		x := score(s, flag)
		pr, re = append(pr, x.Precision), append(re, x.Recall)
	}
	sort.Float64s(pr)
	sort.Float64s(re)
	a.Range = [4]float64{pr[25], pr[974], re[25], re[974]}
	edges := []float64{0, 0.05, 0.1, 0.2, 0.4, 0.6, 0.8, 1.01}
	for i := 0; i+1 < len(edges); i++ {
		d := Band{From: edges[i], To: math.Min(edges[i+1], 1)}
		bad := 0
		for _, t := range l {
			if t.p >= edges[i] && t.p < edges[i+1] {
				d.Claims++
				d.Predicted += t.p
				if t.denied {
					bad++
				}
			}
		}
		if d.Claims > 0 {
			d.Predicted, d.Actual = math.Round(d.Predicted/float64(d.Claims)*1000)/1000, ratio(bad, d.Claims)
			a.Bands = append(a.Bands, d)
		}
	}
	split := func(key func(*Claim) string) []Slice {
		g := map[string][]tested{}
		for _, t := range l {
			g[key(t.c)] = append(g[key(t.c)], t)
		}
		out := []Slice{}
		for k, v := range g {
			s := Slice{Name: k, Claims: len(v), Score: score(v, flag)}
			for _, t := range v {
				if t.denied {
					s.Denied++
				}
			}
			out = append(out, s)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out
	}
	a.ByAgency = split(func(c *Claim) string { return c.AgencyID })
	a.ByPayer = split(func(c *Claim) string { return c.PayerID })
	did := fmt.Sprintf("It flagged %d claims, was right on %d, and missed %d denials. It named the right reason for %d of the %d it caught.", a.Model.Flagged, a.Model.Caught, a.TestDenied-a.Model.Caught, a.ReasonRight, a.Model.Caught)
	if a.Quiet != "" {
		did = "It raised no warnings, because they could not be trusted. " + a.Quiet
	}
	a.Words = fmt.Sprintf("Trained on %d answered claims known by %s, then tested on %d claims sent later. %d of those were denied. %s A simple checklist of missing papers flags %d and catches %d.",
		a.TrainClaims, trainTo, a.TestClaims, a.TestDenied, did, a.Checklist.Flagged, a.Checklist.Caught)
	return a, nil
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

// RankingOfTruth scores the true chances, which only made-up data has. It is the best any predictor could do on the same test claims.
func (a *Accuracy) RankingOfTruth(b *Book, truth map[string]float64) float64 {
	var l []tested
	for id := range a.chances {
		c := b.claims[id]
		_, d, _ := b.outcome(c, AnswerDays)
		l = append(l, tested{example: example{c: c, denied: d}, p: truth[id]})
	}
	return round4(auc(l, func(t tested) float64 { return t.p }))
}
