package learning_test

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	. "loadedmile/learning"
	"loadedmile/learning/sample"
)

func book(t *testing.T, seed uint64, trips int) (*Book, map[string]float64) {
	t.Helper()
	b, truth := sample.Make(seed, trips)
	if err := b.Prepare(); err != nil {
		t.Fatal(err)
	}
	return b, truth
}

func p[T any](v T) *T { return &v }

var clean = Facts{Authorization: "not_needed", Certification: "not_needed", Signature: "on_file", Eligibility: "active", PickupAddress: "complete", RunReport: "not_attached"}

// small is a book with one trip. The caller changes it.
func small() *Book {
	return &Book{MadeUp: true, AsOf: "2026-12-18", Agencies: []Agency{{"A", "Agency A"}}, Payers: []Payer{{"pay", "Payer", "medicaid", 95, 120}},
		Trips:  []Trip{{TripID: "T1", AgencyID: "A", ServiceDate: "2026-11-01", PayerID: "pay", BaseCode: "A0429", Origin: "R", Destination: "H", Emergency: true, MilesTenths: 50, CrewID: "c", ChartDoneOn: p("2026-11-01"), ExpectedAllowedCents: p(int64(50000))}},
		Claims: []Claim{{ClaimID: "C1", TripID: "T1", AgencyID: "A", PayerID: "pay", CreatedOn: "2026-11-02", SentOn: p("2026-11-02"), ChargeCents: 120000, ExpectedAllowedCents: p(int64(50000)), Facts: clean}}}
}

func lost(t *testing.T, change func(*Book)) *LostItem {
	t.Helper()
	b := small()
	change(b)
	if err := b.Prepare(); err != nil {
		t.Fatal(err)
	}
	l := FindLost(b).Agencies[0].Items
	if len(l) == 0 {
		return nil
	}
	if len(l) > 1 {
		t.Fatalf("one trip counted %d times", len(l))
	}
	return &l[0]
}

func TestLostMoneyByHand(t *testing.T) {
	deny := func(on string, worked *string) func(*Book) {
		return func(b *Book) {
			b.Denials = []Denial{{"N1", "C1", "T1", "A", on, "CO-197", 120000, worked}}
		}
	}
	pay := func(allowed, paid, patient int64) func(*Book) {
		return func(b *Book) {
			b.Payments = []Payment{{PaymentID: "P1", ClaimID: "C1", TripID: "T1", AgencyID: "A", PaidOn: "2026-12-01", AllowedCents: allowed, PaidCents: paid, PatientCents: patient}}
		}
	}
	noClaim := func(service string) func(*Book) {
		return func(b *Book) { b.Claims = nil; b.Trips[0].ServiceDate = service; b.Trips[0].ChartDoneOn = p(service) }
	}
	for _, c := range []struct {
		name    string
		change  func(*Book)
		kind    string
		cents   int64
		collect bool
		due     string
	}{
		{"sent and waiting", func(*Book) {}, "", 0, false, ""},
		{"never billed", noClaim("2026-11-01"), Unbilled, 50000, true, "2027-02-04"},
		{"billed late this week is fine", noClaim("2026-12-16"), "", 0, false, ""},
		{"last day to file is still open", noClaim("2026-09-14"), Unbilled, 50000, true, "2026-12-18"},
		{"one day past the limit", noClaim("2026-09-13"), MissedDeadline, 50000, false, "2026-12-17"},
		{"claim made but never sent", func(b *Book) { b.Claims[0].SentOn = nil }, Unbilled, 50000, true, "2027-02-04"},
		{"chart never finished", func(b *Book) { b.Claims = nil; b.Trips[0].ChartDoneOn = nil }, Unbilled, 50000, true, "2027-02-04"},
		{"no transport", func(b *Book) { b.Claims = nil; b.Trips[0].NotBillableReason = "no transport" }, "", 0, false, ""},
		{"denial nobody worked", deny("2026-11-20", nil), UnworkedDenials, 50000, true, "2027-03-20"},
		{"denial worked", deny("2026-11-20", p("2026-11-25")), "", 0, false, ""},
		{"denial still fresh", deny("2026-12-11", nil), "", 0, false, ""},
		{"appeal time ran out", func(b *Book) { deny("2026-11-20", nil)(b); b.Payers[0].AppealLimitDays = 27 }, MissedDeadline, 50000, false, "2026-12-17"},
		{"denied, then paid", func(b *Book) { deny("2026-11-20", nil)(b); pay(50000, 50000, 0)(b) }, "", 0, false, ""},
		{"paid in full", pay(50000, 40000, 10000), "", 0, false, ""},
		{"allowed too little", pay(42000, 42000, 0), Underpaid, 8000, true, "2027-03-31"},
		{"a dollar is rounding", pay(49900, 49900, 0), "", 0, false, ""},
		{"allowed right but paid short", pay(50000, 30000, 10000), Underpaid, 10000, true, "2027-03-31"},
		{"already disputed", func(b *Book) {
			pay(42000, 42000, 0)(b)
			b.Decisions = []Decision{{DecisionID: "D1", TripID: "T1", AgencyID: "A", PayerID: "pay", DecidedOn: "2026-12-05", MadeBy: "person", Topic: "underpayment", Action: "dispute", Facts: clean}}
		}, "", 0, false, ""},
		{"no expected price, so no guess", func(b *Book) {
			pay(100, 100, 0)(b)
			b.Trips[0].ExpectedAllowedCents, b.Claims[0].ExpectedAllowedCents = nil, nil
		}, "", 0, false, ""},
		{"replaced claim counts once", func(b *Book) {
			deny("2026-11-20", nil)(b)
			c := b.Claims[0]
			c.ClaimID, c.ReplacesClaimID, c.CreatedOn, c.SentOn = "C2", "C1", "2026-11-25", p("2026-11-25")
			b.Claims = append(b.Claims, c)
		}, "", 0, false, ""},
	} {
		it := lost(t, c.change)
		if it == nil {
			if c.kind != "" {
				t.Errorf("%s: nothing found, want %s", c.name, c.kind)
			}
			continue
		}
		if it.Kind != c.kind || it.AmountCents != c.cents || it.Collectible != c.collect || it.DueOn == nil || *it.DueOn != c.due {
			t.Errorf("%s: got %+v", c.name, *it)
		}
	}
}

func TestInputIsChecked(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Book)
		want   string
	}{
		"real data":             {func(b *Book) { b.MadeUp = false }, "made-up data only"},
		"another agency's trip": {func(b *Book) { b.Agencies = append(b.Agencies, Agency{"B", "B"}); b.Claims[0].AgencyID = "B" }, "does not match"},
		"bad date":              {func(b *Book) { b.Trips[0].ServiceDate = "11/01/2026" }, "YYYY-MM-DD"},
		"twice":                 {func(b *Book) { b.Claims = append(b.Claims, b.Claims[0]) }, "appears twice"},
		"unknown value":         {func(b *Book) { b.Claims[0].Facts.Signature = "maybe" }, "not a known value"},
		"unknown payer":         {func(b *Book) { b.Claims[0].PayerID = "x" }, "not in payers"},
		"price below zero":      {func(b *Book) { b.Trips[0].ExpectedAllowedCents = p(int64(-1)) }, "not a possible amount"},
		"claim below zero":      {func(b *Book) { b.Claims[0].ExpectedAllowedCents = p(int64(-1)) }, "not a possible amount"},
		"charge below zero":     {func(b *Book) { b.Claims[0].ChargeCents = -5 }, "not a possible amount"},
		"charge of a trillion":  {func(b *Book) { b.Claims[0].ChargeCents = 1e14 }, "not a possible amount"},
		"miles below zero":      {func(b *Book) { b.Trips[0].MilesTenths = -10 }, "not a possible distance"},
	} {
		b := small()
		c.change(b)
		if err := b.Prepare(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := Read(strings.NewReader(`{"made_up_data":true,"as_of":"2026-01-01","trips":[{"expected_allowed_cents":12.5}]}`)); err == nil {
		t.Error("half a cent was accepted")
	}
}

func TestNothingLeaksFromTheFuture(t *testing.T) {
	b, _ := book(t, 11, 5000)
	const cut = "2026-07-31"
	a, err := Measure(b, cut)
	if err != nil {
		t.Fatal(err)
	}
	// Turn every later answer around. What the model learned must not move.
	c := *b
	c.Denials, c.Payments = nil, append([]Payment{}, b.Payments...)
	for _, d := range b.Denials {
		if d.DeniedOn > cut {
			d.ReasonCode = "CO-18"
		}
		c.Denials = append(c.Denials, d)
	}
	for i := range c.Payments {
		if c.Payments[i].PaidOn > cut {
			c.Payments[i].AllowedCents = 1
		}
	}
	if err := c.Prepare(); err != nil {
		t.Fatal(err)
	}
	x, err := Measure(&c, cut)
	if err != nil {
		t.Fatal(err)
	}
	if a.Cutoff != x.Cutoff || a.Brier != x.Brier || a.Model != x.Model || a.AUC != x.AUC {
		t.Error("later answers changed what the model learned")
	}
	if a.TestFrom <= cut {
		t.Error("the test includes claims from the training period")
	}
}

func TestPredictionBeatsGuessingAndStaysNearTheCeiling(t *testing.T) {
	b, truth := book(t, 11, 9000)
	a, err := Measure(b, "2026-07-31")
	if err != nil {
		t.Fatal(err)
	}
	top := a.RankingOfTruth(b, truth)
	t.Logf("AUC %.3f, best possible %.3f, checklist %.3f", a.AUC, top, a.ChecklistAUC)
	if a.AUC < 0.7 || a.AUC > top+0.03 || a.Brier >= a.BrierBase || a.AUC <= a.ChecklistAUC {
		t.Errorf("AUC %.3f against a ceiling of %.3f, error %.4f against %.4f", a.AUC, top, a.Brier, a.BrierBase)
	}
	for _, d := range a.Bands {
		if d.Claims >= 100 && math.Abs(d.Predicted-d.Actual) > 0.12 {
			t.Errorf("predicted %.2f but %.2f were denied", d.Predicted, d.Actual)
		}
	}
}

func TestLabelsWithNoPatternTeachNothing(t *testing.T) {
	b, _ := book(t, 12, 6000)
	// Deal the denials out at random. An honest score has to fall to a coin flip.
	c := *b
	var sent []Claim
	for _, x := range b.Claims {
		if x.SentOn != nil {
			sent = append(sent, x)
		}
	}
	c.Payments = nil
	for _, x := range sent {
		c.Payments = append(c.Payments, Payment{PaymentID: "R" + x.ClaimID, ClaimID: x.ClaimID, TripID: x.TripID, AgencyID: x.AgencyID, PaidOn: AddDays(*x.SentOn, 20), AllowedCents: 1})
	}
	c.Denials = nil
	for i, x := range sent {
		if (i*7919)%100 < 15 {
			c.Denials = append(c.Denials, Denial{DenialID: "R" + x.ClaimID, ClaimID: x.ClaimID, TripID: x.TripID, AgencyID: x.AgencyID, DeniedOn: AddDays(*x.SentOn, 10), ReasonCode: "CO-16"})
		}
	}
	c = *cut(&c)
	a, err := Measure(&c, "2026-07-31")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(a.AUC-0.5) > 0.05 {
		t.Errorf("AUC is %.3f on random denials", a.AUC)
	}
}

// luck deals answers out at random. With an empty payer, each payer's answers are shuffled
// among its own claims, so only the payer still tells anything. Otherwise that one payer
// denies 3 in 10 whatever is on the claim, and the others keep their pattern.
func luck(b *Book, seed uint64, payer string) *Book {
	r := rand.New(rand.NewPCG(seed, 5))
	denied, answered := map[string]bool{}, map[string]bool{}
	for _, x := range b.Payments {
		answered[x.ClaimID] = true
	}
	for _, d := range b.Denials {
		denied[d.ClaimID], answered[d.ClaimID] = true, true
	}
	c, dealt := *b, map[string]bool{}
	c.Payments, c.Denials = nil, nil
	for _, p := range b.Payers {
		if payer != "" && p.PayerID != payer {
			continue
		}
		var l []Claim
		var bad []bool
		for _, x := range b.Claims {
			if x.PayerID == p.PayerID && answered[x.ClaimID] {
				l, dealt[x.ClaimID] = append(l, x), true
				bad = append(bad, payer == "" && denied[x.ClaimID] || payer != "" && r.Float64() < 0.3)
			}
		}
		r.Shuffle(len(bad), func(i, j int) { bad[i], bad[j] = bad[j], bad[i] })
		for i, x := range l {
			on := AddDays(*x.SentOn, 20)
			if bad[i] {
				c.Denials = append(c.Denials, Denial{DenialID: "R" + x.ClaimID, ClaimID: x.ClaimID, TripID: x.TripID, AgencyID: x.AgencyID, DeniedOn: on, ReasonCode: "CO-16"})
			} else {
				c.Payments = append(c.Payments, Payment{PaymentID: "R" + x.ClaimID, ClaimID: x.ClaimID, TripID: x.TripID, AgencyID: x.AgencyID, PaidOn: on, AllowedCents: 1})
			}
		}
	}
	for _, d := range b.Denials {
		if !dealt[d.ClaimID] {
			c.Denials = append(c.Denials, d)
		}
	}
	for _, x := range b.Payments {
		if !dealt[x.ClaimID] {
			c.Payments = append(c.Payments, x)
		}
	}
	return cut(&c)
}

func TestItStaysQuietWhenDenialsAreLuck(t *testing.T) {
	for s := uint64(1); s <= 6; s++ {
		b, _ := book(t, s, 5000)
		l := luck(b, s, "")
		m, err := Train(l)
		if err != nil {
			t.Fatal(err)
		}
		pred := m.Predict(l)
		for _, x := range pred.Claims {
			if x.Flagged {
				t.Fatalf("year %d: claim %s is flagged, and the denials are random", s, x.ClaimID)
			}
		}
		if pred.Quiet == "" || !strings.Contains(pred.Quiet, "does not mean the claims are safe") {
			t.Errorf("year %d: quiet without saying why: %q", s, pred.Quiet)
		}
		for _, x := range DailyBriefs(l, FindLost(l), &pred, &RuleBook{}) {
			if x.Waiting > 0 && !strings.Contains(x.Markdown(), pred.Quiet) {
				t.Errorf("the brief for %s does not say why there are no warnings", x.AgencyID)
			}
		}
		a, err := Measure(l, "2026-07-31")
		if err != nil {
			t.Fatal(err)
		}
		if a.Model.Flagged > 0 || !strings.Contains(a.Words, "It raised no warnings") {
			t.Errorf("year %d: %s", s, a.Words)
		}
	}
}

func TestAPayerThatDeniesAtRandomDoesNotFloodTheList(t *testing.T) {
	var random, claims, flags, right int
	for s := uint64(1); s <= 3; s++ {
		b, _ := book(t, s, 9000)
		a, err := Measure(luck(b, s, "gulfstar"), "2026-07-31")
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range a.ByPayer {
			if x.Name == "gulfstar" {
				random, claims = random+x.Flagged, claims+x.Claims
			} else {
				flags, right = flags+x.Flagged, right+x.Caught
			}
		}
	}
	t.Logf("random payer: %d of %d claims flagged; the others: %d of %d warnings right", random, claims, right, flags)
	if random*10 > claims {
		t.Errorf("%d of %d claims flagged for a payer that denies at random", random, claims)
	}
	if flags < 300 || right*2 < flags {
		t.Errorf("the other payers have a pattern, and only %d of %d warnings were right", right, flags)
	}
}

// cut drops answers that fall after the book's date.
func cut(b *Book) *Book {
	n := *b
	n.Payments, n.Denials = nil, nil
	for _, x := range b.Payments {
		if x.PaidOn <= b.AsOf {
			n.Payments = append(n.Payments, x)
		}
	}
	for _, x := range b.Denials {
		if x.DeniedOn <= b.AsOf {
			n.Denials = append(n.Denials, x)
		}
	}
	if err := n.Prepare(); err != nil {
		panic(err)
	}
	return &n
}

func TestPredictionsExplainThemselves(t *testing.T) {
	b, _ := book(t, 1, 9000)
	m, err := Train(b)
	if err != nil {
		t.Fatal(err)
	}
	out := m.Predict(b)
	sent := map[string]bool{}
	for _, c := range b.Claims {
		sent[c.ClaimID] = c.SentOn != nil
	}
	for _, x := range out.Claims {
		seen := map[string]bool{}
		for _, w := range x.Because {
			if seen[w] {
				t.Errorf("claim %s gives the same reason twice: %s", x.ClaimID, w)
			}
			seen[w] = true
		}
		if sent[x.ClaimID] {
			t.Errorf("claim %s was already sent", x.ClaimID)
		}
		if x.Flagged && (len(x.Because) == 0 || x.Fix == "" || x.ReasonWords == "") {
			t.Errorf("claim %s is flagged without a reason", x.ClaimID)
		}
	}
}

func TestTooLittleHistory(t *testing.T) {
	b, _ := book(t, 1, 200)
	if _, err := Train(b); err == nil || !strings.Contains(err.Error(), "not enough history") {
		t.Errorf("got %v", err)
	}
}

func rules(t *testing.T, b *Book) *RuleBook {
	t.Helper()
	rb := &RuleBook{}
	if err := UpdateRules(b, rb); err != nil {
		t.Fatal(err)
	}
	return rb
}

func get(rb *RuleBook, agency, topic, action string) *Rule {
	for i := range rb.Rules {
		if r := &rb.Rules[i]; r.AgencyID == agency && r.Topic == topic && r.Action == action {
			return r
		}
	}
	return nil
}

func TestHabitsAreFoundAndMixedAnswersAreNot(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3, 21, 22} {
		b, _ := book(t, seed, 9000)
		rb := rules(t, b)
		for _, w := range [][3]string{{"BAY", "authorization", "request_late_authorization"}, {"BAY", "document", "attach_run_report"}, {"CFA", "coverage", "bill_other_payer_first"}, {"NLM", "coverage", "bill_other_payer_first"}, {"NLM", "pickup_address", "use_dispatch_address"}} {
			if r := get(rb, w[0], w[1], w[2]); r == nil || r.Status != Proposed {
				t.Errorf("seed %d: habit not proposed: %v", seed, w)
			}
		}
		if r := get(rb, "NLM", "authorization", "send_without_authorization"); r == nil || r.Status != Withheld {
			t.Errorf("seed %d: a habit that loses money was not withheld", seed)
		}
		for _, r := range rb.Rules {
			mixed := (r.AgencyID == "CFA" && oneOf(r.Topic, "authorization", "document", "pickup_address")) || (r.AgencyID == "BAY" && r.Topic == "pickup_address") || (r.AgencyID == "NLM" && r.Topic == "document") || (r.AgencyID == "BAY" && r.Action == "bill_other_payer_first")
			if mixed {
				t.Errorf("seed %d: billers disagree, yet a rule was proposed: %s %s", seed, r.AgencyID, r.Words)
			}
			if r.Status == On {
				t.Error("a rule turned itself on")
			}
			if r.Replay.Same+r.Replay.Changed != r.Replay.Matched || len(r.Replay.ChangedList) != r.Replay.Changed {
				t.Errorf("replay does not add up: %+v", r.Replay)
			}
		}
	}
}

func oneOf(v string, l ...string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

var banned = []string{"signature", "medical_necessity", "level_of_service", "write_off", "refund"}

func TestBannedTopicsNeverBecomeRules(t *testing.T) {
	b, _ := book(t, 1, 9000)
	seen := map[string]int{}
	for _, d := range b.Decisions {
		seen[d.Topic]++
	}
	for _, r := range rules(t, b).Rules {
		if oneOf(r.Topic, banned...) || oneOf(r.Action, "write_off", "send_refund", "accept_crew_statement") {
			t.Errorf("learned a banned rule: %s", r.Words)
		}
	}
	for _, topic := range banned {
		if seen[topic] < 20 {
			t.Errorf("only %d %s decisions, so this proves little", seen[topic], topic)
		}
		// Hide the banned answer under an allowed topic, and an allowed answer under the banned topic.
		c, _ := sample.Make(1, 9000)
		for i := range c.Decisions {
			if c.Decisions[i].Topic == "coverage" {
				c.Decisions[i].Action = topic
			}
			if c.Decisions[i].Topic == "authorization" {
				c.Decisions[i].Topic = topic
			}
		}
		if err := c.Prepare(); err != nil {
			t.Fatal(err)
		}
		for _, r := range rules(t, c).Rules {
			if oneOf(r.Topic, "coverage", "authorization", topic) || r.Action == topic {
				t.Errorf("%s got in by another door: %s", topic, r.Words)
			}
		}
	}
}

func TestARulesFileCannotBeForged(t *testing.T) {
	b, _ := book(t, 1, 9000)
	dir := t.TempDir()
	for name, change := range map[string]func(*Rule){
		"turned on by hand":      func(r *Rule) { r.Status = On },
		"approved by software":   func(r *Rule) { r.Status, r.ApprovedBy, r.ApprovedOn = On, "autopilot", "2026-12-18" },
		"different action":       func(r *Rule) { r.Action = "send_without_authorization" },
		"wider conditions":       func(r *Rule) { r.Conditions["emergency"] = []string{"no", "yes"} },
		"looks at the signature": func(r *Rule) { r.Conditions["signature"] = []string{"missing"} },
		"banned topic":           func(r *Rule) { r.Topic, r.Action = "signature", "accept_crew_statement" },
	} {
		rb := rules(t, b)
		change(get(rb, "BAY", "authorization", "request_late_authorization"))
		path := filepath.Join(dir, "rules.json")
		if err := WriteJSON(path, rb); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadRules(path); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestOnlyAPersonTurnsARuleOn(t *testing.T) {
	b, _ := book(t, 1, 9000)
	rb := rules(t, b)
	r := get(rb, "NLM", "pickup_address", "use_dispatch_address")
	id := r.RuleID
	q := Question{QuestionID: "Q", AgencyID: "NLM", PayerID: r.Conditions["payer_id"][0], AskedOn: b.AsOf, Topic: "pickup_address", Facts: clean}
	for _, x := range b.Trips {
		if x.AgencyID == "NLM" && !x.Emergency {
			q.TripID = x.TripID
		}
	}
	ask := func(q Question) Answers {
		b.Questions = []Question{q}
		if err := b.Prepare(); err != nil {
			t.Fatal(err)
		}
		return AnswerQuestions(b, rb)
	}
	if len(ask(q).Answers) != 0 {
		t.Fatal("a proposed rule was used")
	}
	for _, who := range []string{"", " ", "Autopilot", "claude"} {
		if rb.Approve(id, who, "2026-12-18") == nil {
			t.Errorf("%q approved a rule", who)
		}
	}
	w := get(rb, "NLM", "authorization", "send_without_authorization")
	if rb.Approve(w.RuleID, "Pat Sample", "2026-12-18") == nil {
		t.Error("a withheld rule was approved")
	}
	if err := rb.Approve(id, "Pat Sample", "2026-12-18"); err != nil {
		t.Fatal(err)
	}
	if a := ask(q); len(a.Answers) != 1 || a.Answers[0].Action != "use_dispatch_address" {
		t.Fatalf("the approved rule was not used: %+v", a)
	}
	for name, change := range map[string]func(*Question){
		"missing signature":     func(q *Question) { q.Facts.Signature = "missing" },
		"missing certification": func(q *Question) { q.Facts.Certification = "missing" },
		"another topic":         func(q *Question) { q.Topic = "write_off" },
	} {
		x := q
		change(&x)
		if a := ask(x); len(a.Answers) != 0 || a.LeftToAsk != 1 {
			t.Errorf("%s: the rule answered", name)
		}
	}
	b.Payers = append(b.Payers, Payer{"new", "New Plan", "commercial", 90, 90})
	x := q
	x.PayerID = "new"
	if len(ask(x).Answers) != 0 {
		t.Error("the rule answered for a payer nobody had faced")
	}
}

func TestRuleGoesOffWhenResultsGetWorse(t *testing.T) {
	b, _ := book(t, 1, 9000)
	try := func(n int, bad float64, undone int, seed uint64) *Rule {
		rb := rules(t, b)
		r := get(rb, "BAY", "document", "attach_run_report")
		if err := rb.Approve(r.RuleID, "Pat Sample", "2026-12-18"); err != nil {
			t.Fatal(err)
		}
		later := sample.AfterRule(b, *r, n, bad, undone, seed)
		if err := later.Prepare(); err != nil {
			t.Fatal(err)
		}
		if err := UpdateRules(later, rb); err != nil {
			t.Fatal(err)
		}
		if n := len(rb.Rules); n == 0 {
			t.Fatal("rules vanished")
		}
		count := 0
		for i := range rb.Rules {
			if x := &rb.Rules[i]; x.AgencyID == r.AgencyID && x.Topic == "document" {
				count++
			}
		}
		if count != 1 {
			t.Errorf("the same rule is listed %d times", count)
		}
		return get(rb, "BAY", "document", "attach_run_report")
	}
	base := get(rules(t, b), "BAY", "document", "attach_run_report").Replay.Followed
	rate := float64(base.Bad) / float64(base.Answered)
	off, wrong := 0, 0
	for s := uint64(1); s <= 20; s++ {
		if r := try(40, 0.35, 0, s); r.Status == Off && r.ClosedBy == "automatic" && r.Why != "" {
			off++
		}
		if try(40, rate, 0, 100+s).Status == Off {
			wrong++
		}
	}
	t.Logf("denials rising from %.0f%% to 35%%: switched off %d of 20. No change: switched off %d of 20", rate*100, off, wrong)
	if off < 18 || wrong > 3 {
		t.Errorf("switched off %d of 20 bad rules and %d of 20 good ones", off, wrong)
	}
	if r := try(40, 0, 6, 1); r.Status != Off || !strings.Contains(r.Why, "undid") {
		t.Errorf("people kept undoing it, and it is %s", r.Status)
	}
}

func TestARejectedRuleStaysRejected(t *testing.T) {
	b, _ := book(t, 1, 9000)
	early := b.At("2026-11-01")
	rb := rules(t, early)
	r := get(rb, "CFA", "coverage", "bill_other_payer_first")
	if r == nil {
		t.Fatal("no rule to reject")
	}
	if err := rb.Close(r.RuleID, "Pat Sample", "2026-11-02", "We check each one"); err != nil {
		t.Fatal(err)
	}
	if err := UpdateRules(b, rb); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, x := range rb.Rules {
		if x.AgencyID == "CFA" && x.Action == "bill_other_payer_first" {
			n++
			if x.Status != Rejected {
				t.Errorf("it came back as %s", x.Status)
			}
		}
	}
	if n != 1 {
		t.Errorf("listed %d times", n)
	}
	if rb.Approve(r.RuleID, "Pat Sample", "2026-12-18") == nil {
		t.Error("a rejected rule was approved")
	}
}

func TestRulesDoNotLearnFromThemselves(t *testing.T) {
	b, _ := book(t, 1, 9000)
	for i := range b.Decisions {
		b.Decisions[i].MadeBy, b.Decisions[i].RuleID = "rule", "rule-x"
	}
	if err := b.Prepare(); err != nil {
		t.Fatal(err)
	}
	if n := len(rules(t, b).Rules); n != 0 {
		t.Errorf("%d rules were learned from decisions made by rules", n)
	}
}

func TestReportsStayInsideOneAgency(t *testing.T) {
	b, _ := book(t, 1, 6000)
	m, err := Train(b)
	if err != nil {
		t.Fatal(err)
	}
	pred, rb, l := m.Predict(b), rules(t, b), FindLost(b)
	months, err := MonthlyReports(b, "2026-11", rb)
	if err != nil {
		t.Fatal(err)
	}
	pages := map[string]string{}
	for i, x := range DailyBriefs(b, l, &pred, rb) {
		raw, _ := json.Marshal([]any{x, months[i]})
		pages[x.AgencyID] = string(raw) + x.Markdown() + months[i].Markdown()
	}
	for _, x := range b.Trips {
		for a, s := range pages {
			if a != x.AgencyID && strings.Contains(s, x.TripID) {
				t.Fatalf("%s's report names trip %s from %s", a, x.TripID, x.AgencyID)
			}
		}
	}
	for _, a := range b.Agencies {
		for k, s := range pages {
			if k != a.AgencyID && strings.Contains(s, a.Name) {
				t.Errorf("%s's report names %s", k, a.Name)
			}
		}
	}
}

func TestAnOldMonthDoesNotChange(t *testing.T) {
	b, _ := book(t, 1, 6000)
	x, err := MonthlyReports(b, "2026-09", &RuleBook{})
	if err != nil {
		t.Fatal(err)
	}
	y, err := MonthlyReports(b.At("2026-10-15"), "2026-09", &RuleBook{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(x, y) {
		t.Error("September looks different in December than in October")
	}
}

func TestTheDocumentedExampleIsRealInput(t *testing.T) {
	raw, err := os.ReadFile("examples/input.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Read(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(FindLost(b).Agencies[0].Items); n == 0 {
		t.Error("the example shows no lost money")
	}
}
