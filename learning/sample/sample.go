// Package sample makes a made-up billing history. Every agency, crew and payer is invented.
//
// Denials come from causes written below plus things no predictor can see: a
// claim's hidden quality, a payer that changes its rules partway through the
// year, and plain luck. Make also returns the true chance of denial for each
// claim, so tests can say how well a perfect predictor would have done.
package sample

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"

	"loadedmile/learning"
)

const (
	First = "2025-12-01"
	Last  = "2026-12-18"
)

// Policy changes: from this day Gulfstar wants the run report. Nothing in the data announces it.
const gulfstarChange = "2026-08-10"

type world struct {
	r     *rand.Rand
	b     *learning.Book
	truth map[string]float64
	n     int
	crew  map[string]float64 // how sloppy a crew's charts are
}

func (w *world) id(p string) string      { w.n++; return fmt.Sprintf("%s%06d", p, w.n) }
func (w *world) hit(p float64) bool      { return w.r.Float64() < p }
func (w *world) days(lo, hi int) int     { return lo + w.r.IntN(hi-lo+1) }
func ptr(s string) *string               { return &s }
func (w *world) pick(l ...string) string { return l[w.r.IntN(len(l))] }
func (w *world) mostly(a, b string, p float64) string {
	if w.hit(p) {
		return a
	}
	return b
}

// Prices in cents. Made up, and close to nothing real.
var base = map[string]map[string]int64{
	"medicare":           {"A0428": 28000, "A0429": 45000, "A0426": 34000, "A0427": 54000},
	"medicare_advantage": {"A0428": 28000, "A0429": 45000, "A0426": 34000, "A0427": 54000},
	"medicaid":           {"A0428": 22000, "A0429": 36000, "A0426": 27000, "A0427": 43000},
	"commercial":         {"A0428": 54000, "A0429": 71000, "A0426": 68000, "A0427": 102000},
}

func price(kind, code string, tenths int) int64 { return base[kind][code] + int64(tenths)*90 }

// Make builds about `trips` trips over a year. The same seed gives the same history.
func Make(seed uint64, trips int) (*learning.Book, map[string]float64) {
	w := &world{r: rand.New(rand.NewPCG(seed, 77)), truth: map[string]float64{}, crew: map[string]float64{}}
	w.b = &learning.Book{MadeUp: true, AsOf: Last,
		Agencies: []learning.Agency{{AgencyID: "BAY", Name: "Bayline EMS"}, {AgencyID: "CFA", Name: "Cedar Fork Fire & EMS"}, {AgencyID: "NLM", Name: "Northline Medical Transport"}},
		Payers: []learning.Payer{
			{PayerID: "medicare", Name: "Medicare Part B", Kind: "medicare", FilingLimitDays: 365, AppealLimitDays: 120},
			{PayerID: "txmedicaid", Name: "Texas Medicaid", Kind: "medicaid", FilingLimitDays: 95, AppealLimitDays: 120},
			{PayerID: "gulfstar", Name: "Gulfstar Advantage", Kind: "medicare_advantage", FilingLimitDays: 180, AppealLimitDays: 90},
			{PayerID: "meridian", Name: "Meridian Health Plan", Kind: "commercial", FilingLimitDays: 180, AppealLimitDays: 180},
			{PayerID: "harbor", Name: "Harborstone Health", Kind: "commercial", FilingLimitDays: 120, AppealLimitDays: 90}},
		Trips: []learning.Trip{}, Claims: []learning.Claim{}, Denials: []learning.Denial{}, Payments: []learning.Payment{}, Decisions: []learning.Decision{}, Questions: []learning.Question{}}
	for _, a := range w.b.Agencies {
		for i := 1; i <= 8; i++ {
			w.crew[fmt.Sprintf("%s-crew-%d", a.AgencyID, i)] = math.Max(0, w.r.NormFloat64()*0.6)
		}
	}
	span := learning.Days(First, Last)
	dates := make([]int, trips)
	for i := range dates {
		dates[i] = w.r.IntN(span + 1)
	}
	sort.Ints(dates)
	for _, d := range dates {
		w.trip(learning.AddDays(First, d))
	}
	return w.b, w.truth
}

func (w *world) trip(day string) {
	agency := []string{"BAY", "BAY", "BAY", "BAY", "CFA", "CFA", "NLM", "NLM", "NLM", "NLM"}[w.r.IntN(10)]
	t := learning.Trip{TripID: w.id("T"), AgencyID: agency, ServiceDate: day, CrewID: fmt.Sprintf("%s-crew-%d", agency, w.days(1, 8)), MilesTenths: 20 + int(w.r.ExpFloat64()*90)}
	if w.hit(map[string]float64{"BAY": 0.7, "CFA": 0.98, "NLM": 0.05}[agency]) {
		t.Emergency, t.Origin, t.Destination = true, w.pick("R", "R", "S", "E", "N"), "H"
		t.BaseCode = w.mostly("A0427", "A0429", 0.55)
	} else {
		t.BaseCode = w.mostly("A0428", "A0426", 0.85)
		if t.Repetitive = agency == "NLM" && w.hit(0.45); t.Repetitive {
			t.BaseCode, t.Origin, t.Destination = "A0428", w.pick("N", "R"), "J"
		} else {
			t.Origin, t.Destination = "H", w.pick("N", "N", "R", "H")
		}
	}
	t.PayerID = w.pick("medicare", "medicare", "medicare", "medicare", "gulfstar", "gulfstar", "txmedicaid", "txmedicaid", "meridian", "harbor")
	kind := w.kind(t.PayerID)
	exp := price(kind, t.BaseCode, t.MilesTenths)
	if !w.hit(0.04) { // a few trips arrive without an expected amount
		t.ExpectedAllowedCents = &exp
	}
	if done := learning.AddDays(day, w.days(0, 2)); done <= Last && !w.hit(0.003) {
		t.ChartDoneOn = ptr(done)
	}
	if w.hit(0.02) {
		t.NotBillableReason = "no transport"
	}
	w.b.Trips = append(w.b.Trips, t)
	if t.NotBillableReason != "" || t.ChartDoneOn == nil || w.hit(0.006) { // forgotten trips never get a claim
		return
	}
	mess := w.crew[t.CrewID]
	f := learning.Facts{Authorization: "not_needed", Certification: "not_needed", Signature: w.mostly("missing", "on_file", 0.03+0.03*mess),
		Eligibility: "active", PickupAddress: w.mostly("incomplete", "complete", 0.05+0.05*mess), RunReport: "not_attached"}
	if !t.Emergency {
		f.Certification = w.mostly("missing", "on_file", 0.04+0.02*mess)
		if kind != "medicare" || t.Repetitive {
			f.Authorization = w.mostly("missing", "on_file", 0.22)
		}
	}
	switch x := w.r.Float64(); {
	case x < 0.05:
		f.Eligibility = "other_payer"
	case x < 0.08:
		f.Eligibility = "unchecked"
	case x < 0.09:
		f.Eligibility = "inactive"
	}
	c := learning.Claim{ClaimID: w.id("C"), TripID: t.TripID, AgencyID: agency, PayerID: t.PayerID, CreatedOn: *t.ChartDoneOn, Facts: f}
	send := learning.AddDays(c.CreatedOn, w.days(0, 3))
	send = w.decide(&t, &c, send)
	if w.hit(0.006) { // stuck claims nobody noticed
		send = ""
	}
	w.send(&t, &c, send, 0)
}

func (w *world) kind(payer string) string {
	for _, p := range w.b.Payers {
		if p.PayerID == payer {
			return p.Kind
		}
	}
	return ""
}

// Habits: how often this agency's billers pick the first action. Near 1 is a habit. Near a half is not.
type habit struct {
	yes, no string
	p       float64
}

var habits = map[string]map[string]habit{
	"authorization":  {"BAY": {"request_late_authorization", "send_without_authorization", 0.98}, "CFA": {"request_late_authorization", "call_facility", 0.6}, "NLM": {"send_without_authorization", "call_facility", 0.98}}, // NLM's habit is a bad one
	"coverage":       {"BAY": {"check_eligibility_again", "send_as_is", 0.65}, "CFA": {"bill_other_payer_first", "send_as_is", 0.98}, "NLM": {"bill_other_payer_first", "check_eligibility_again", 0.99}},
	"document":       {"BAY": {"attach_run_report", "send_without_report", 0.98}, "CFA": {"attach_run_report", "send_without_report", 0.55}, "NLM": {"send_without_report", "attach_run_report", 0.5}},
	"pickup_address": {"BAY": {"use_dispatch_address", "ask_crew", 0.6}, "CFA": {"ask_crew", "send_as_is", 0.7}, "NLM": {"use_dispatch_address", "ask_crew", 0.98}},
}

func (w *world) decide(t *learning.Trip, c *learning.Claim, send string) string {
	ask := func(topic string) bool {
		on := send
		if on > Last {
			return false
		}
		if learning.Days(on, Last) < 2 { // too fresh: still waiting for an answer
			w.b.Questions = append(w.b.Questions, learning.Question{QuestionID: w.id("Q"), TripID: t.TripID, ClaimID: c.ClaimID, AgencyID: t.AgencyID, PayerID: c.PayerID, AskedOn: on, Topic: topic, Facts: c.Facts})
			send = learning.AddDays(Last, 1)
			return false
		}
		return true
	}
	record := func(topic, action string) {
		w.b.Decisions = append(w.b.Decisions, learning.Decision{DecisionID: w.id("D"), TripID: t.TripID, ClaimID: c.ClaimID, AgencyID: t.AgencyID, PayerID: c.PayerID, DecidedOn: send, MadeBy: "person",
			BillerID: fmt.Sprintf("%s-biller-%d", t.AgencyID, w.days(1, 3)), Topic: topic, Action: action, Facts: c.Facts})
	}
	choose := func(topic string) string {
		h := habits[topic][t.AgencyID]
		a := w.mostly(h.yes, h.no, h.p)
		record(topic, a)
		return a
	}
	f := &c.Facts
	// The five things no rule may learn. Billers answer them the same way every time, to prove that does not matter.
	if f.Signature == "missing" && ask("signature") {
		record("signature", "accept_crew_statement")
		f.Signature = "on_file"
	}
	if f.Certification == "missing" && ask("medical_necessity") {
		record("medical_necessity", "chart_supports_it")
	}
	if t.BaseCode == "A0427" && w.hit(0.08) && ask("level_of_service") {
		record("level_of_service", "bill_as_coded")
	}
	if f.Eligibility != "active" && ask("coverage") {
		switch a := "check_eligibility_again"; {
		case f.Eligibility == "other_payer":
			a = choose("coverage")
			if a == "bill_other_payer_first" || (a == "check_eligibility_again" && w.hit(0.8)) {
				if c.PayerID != "meridian" {
					c.PayerID, f.Eligibility = "meridian", "active"
				} else {
					f.Eligibility = "active"
				}
			}
			send = learning.AddDays(send, w.days(0, 2))
		default:
			record("coverage", a)
			if w.hit(0.75) {
				f.Eligibility = "active"
			}
			send = learning.AddDays(send, w.days(0, 2))
		}
	}
	if f.Authorization == "missing" && ask("authorization") {
		switch choose("authorization") {
		case "request_late_authorization":
			send = learning.AddDays(send, w.days(4, 10))
			if w.hit(0.8) {
				f.Authorization = "on_file"
			}
		case "call_facility":
			send = learning.AddDays(send, w.days(1, 5))
			if w.hit(0.6) {
				f.Authorization = "on_file"
			}
		}
	}
	if c.PayerID == "harbor" && ask("document") && choose("document") == "attach_run_report" {
		f.RunReport = "attached"
	}
	if f.PickupAddress == "incomplete" && ask("pickup_address") {
		switch choose("pickup_address") {
		case "use_dispatch_address":
			f.PickupAddress = "complete"
		case "ask_crew":
			send = learning.AddDays(send, w.days(1, 6))
			if w.hit(0.85) {
				f.PickupAddress = "complete"
			}
		}
	}
	return send
}

// causes gives the true chance of each denial.
func (w *world) causes(t *learning.Trip, c *learning.Claim, sent string, hidden float64) map[string]float64 {
	f, kind := c.Facts, w.kind(c.PayerID)
	p := map[string]float64{"CO-16": 0.012, "CO-50": 0.006, "CO-27": 0.012, "CO-18": 0.006, "CO-197": 0.002, "CO-252": 0.004, "CO-29": 0.0005, "CO-96": 0.006}
	if f.Authorization == "missing" {
		p["CO-197"] = map[string]float64{"medicaid": 0.85, "commercial": 0.6, "medicare_advantage": 0.5, "medicare": 0.35}[kind]
	} else if t.Emergency && c.PayerID == "gulfstar" {
		p["CO-197"] = 0.05
	}
	switch f.Eligibility {
	case "other_payer":
		p["CO-22"] = 0.6
	case "inactive":
		p["CO-27"] = 0.8
	case "unchecked":
		p["CO-27"] = 0.2
	}
	if f.PickupAddress == "incomplete" {
		p["CO-16"] = 0.5
	}
	if f.RunReport == "not_attached" {
		if c.PayerID == "harbor" {
			p["CO-252"] = 0.4
		} else if c.PayerID == "gulfstar" && sent >= gulfstarChange {
			p["CO-252"] = 0.16
		}
	}
	if !t.Emergency && (kind == "medicare" || kind == "medicare_advantage") {
		p["CO-50"] = 0.04
		if f.Certification == "missing" {
			p["CO-50"] = 0.45
		} else if t.Repetitive && c.PayerID == "gulfstar" {
			p["CO-50"] = 0.16
		}
	}
	for _, x := range w.b.Payers {
		if x.PayerID == c.PayerID && learning.Days(t.ServiceDate, sent) > x.FilingLimitDays {
			p["CO-29"] = 0.97
		}
	}
	// Charts from careless crews, and quality nobody records, shift the odds of the two causes that depend on the chart.
	for _, k := range []string{"CO-16", "CO-50"} {
		o := p[k] / (1 - p[k]) * math.Exp(0.7*w.crew[t.CrewID]+0.8*hidden)
		p[k] = o / (1 + o)
	}
	return p
}

// send files a claim and lets the payer answer it. try counts resends.
func (w *world) send(t *learning.Trip, c *learning.Claim, sent string, try int) {
	kind := w.kind(c.PayerID)
	exp := price(kind, t.BaseCode, t.MilesTenths)
	if t.ExpectedAllowedCents != nil {
		c.ExpectedAllowedCents = &exp
	}
	c.ChargeCents = exp*5/2 + 5000
	if sent == "" || sent > Last {
		w.b.Claims = append(w.b.Claims, *c)
		return
	}
	c.SentOn = ptr(sent)
	w.b.Claims = append(w.b.Claims, *c)
	p := w.causes(t, c, sent, w.r.NormFloat64())
	codes, ok := make([]string, 0, len(p)), 1.0
	for k := range p {
		codes = append(codes, k)
		ok *= 1 - p[k]
	}
	sort.Strings(codes)
	w.truth[c.ClaimID] = 1 - ok
	code := ""
	for _, i := range w.r.Perm(len(codes)) { // the payer gives one reason, whichever it meets first
		if code == "" && w.hit(p[codes[i]]) {
			code = codes[i]
		}
	}
	if w.hit(0.015) {
		return // never answered
	}
	if code == "" {
		on := learning.AddDays(sent, w.days(14, 45))
		if on > Last {
			return
		}
		allowed := exp
		if w.hit(0.025) {
			allowed = exp * int64(w.days(78, 95)) / 100
		}
		pay := learning.Payment{PaymentID: w.id("P"), ClaimID: c.ClaimID, TripID: t.TripID, AgencyID: t.AgencyID, PaidOn: on, AllowedCents: allowed}
		if kind != "medicaid" {
			pay.PatientCents = allowed / 5
		}
		if kind == "medicare" {
			pay.SequestrationCents = (allowed - pay.PatientCents) / 50
		}
		pay.PaidCents = allowed - pay.PatientCents - pay.SequestrationCents
		w.b.Payments = append(w.b.Payments, pay)
		if allowed < exp && w.hit(0.4) && learning.AddDays(on, 5) <= Last {
			w.note(t, c, learning.AddDays(on, 5), "underpayment", "dispute")
		}
		if w.hit(0.01) && learning.AddDays(on, 9) <= Last {
			w.note(t, c, learning.AddDays(on, 9), "refund", "send_refund")
		}
		return
	}
	on := learning.AddDays(sent, w.days(8, 32))
	if on > Last {
		return
	}
	d := learning.Denial{DenialID: w.id("N"), ClaimID: c.ClaimID, TripID: t.TripID, AgencyID: t.AgencyID, DeniedOn: on, ReasonCode: code, AmountCents: c.ChargeCents}
	work := learning.AddDays(on, w.days(2, 20))
	if w.hit(0.85) && work <= Last {
		d.WorkedOn = ptr(work)
	}
	w.b.Denials = append(w.b.Denials, d)
	if d.WorkedOn == nil {
		return
	}
	if try > 0 || code == "CO-29" || w.hit(0.15) {
		w.note(t, c, work, "write_off", "write_off")
		return
	}
	n := *c
	n.ClaimID, n.ReplacesClaimID, n.CreatedOn, n.SentOn = w.id("C"), c.ClaimID, work, nil
	switch code { // the biller fixes what the payer named
	case "CO-197":
		if w.hit(0.6) {
			n.Facts.Authorization = "on_file"
		}
	case "CO-22", "CO-27":
		n.Facts.Eligibility = "active"
	case "CO-16":
		n.Facts.PickupAddress = "complete"
	case "CO-252":
		n.Facts.RunReport = "attached"
	case "CO-50":
		if n.Facts.Certification == "missing" {
			n.Facts.Certification = w.mostly("on_file", "missing", 0.7)
		}
	}
	w.send(t, &n, learning.AddDays(work, w.days(0, 3)), try+1)
}

func (w *world) note(t *learning.Trip, c *learning.Claim, on, topic, action string) {
	w.b.Decisions = append(w.b.Decisions, learning.Decision{DecisionID: w.id("D"), TripID: t.TripID, ClaimID: c.ClaimID, AgencyID: t.AgencyID, PayerID: c.PayerID, DecidedOn: on, MadeBy: "person",
		BillerID: fmt.Sprintf("%s-biller-%d", t.AgencyID, w.days(1, 3)), Topic: topic, Action: action, Facts: c.Facts})
}

// Shift makes one payer behave differently from a day on, so a test can see whether anyone notices.
// "slow" pays 21 days later. "short" pays one claim in four 10% under the price.
func Shift(b *learning.Book, kind, payer, from string, seed uint64) *learning.Book {
	r, out, of := rand.New(rand.NewPCG(seed, 4)), *b, map[string]string{}
	for _, c := range b.Claims {
		of[c.ClaimID] = c.PayerID
	}
	out.Payments = nil
	for _, p := range b.Payments {
		if of[p.ClaimID] == payer && p.PaidOn >= from {
			if kind == "slow" {
				p.PaidOn = learning.AddDays(p.PaidOn, 21)
			} else if r.Float64() < 0.25 {
				p.AllowedCents, p.PaidCents, p.PatientCents, p.SequestrationCents = p.AllowedCents*9/10, p.PaidCents*9/10, p.PatientCents*9/10, p.SequestrationCents*9/10
			}
		}
		if p.PaidOn <= b.AsOf {
			out.Payments = append(out.Payments, p)
		}
	}
	return &out
}

// AfterRule adds what happened once a rule was turned on: n trips it answered, sent over the next days,
// of which about badRate were denied, and undone of which a person reversed. The book's date moves forward so they have answers.
func AfterRule(b *learning.Book, r learning.Rule, n int, badRate float64, undone int, seed uint64) *learning.Book {
	w := &world{r: rand.New(rand.NewPCG(seed, 99))}
	out := *b
	out.AsOf = learning.AddDays(b.AsOf, 75)
	out.Trips, out.Claims, out.Denials = append([]learning.Trip{}, b.Trips...), append([]learning.Claim{}, b.Claims...), append([]learning.Denial{}, b.Denials...)
	out.Payments, out.Decisions, out.Questions = append([]learning.Payment{}, b.Payments...), append([]learning.Decision{}, b.Decisions...), nil
	id := func(p string, i int) string { return fmt.Sprintf("%s-after%d-%04d", p, seed, i) }
	for i := 0; i < n; i++ {
		on := learning.AddDays(b.AsOf, 1+i*30/n)
		payer := r.Conditions["payer_id"][w.r.IntN(len(r.Conditions["payer_id"]))]
		exp := int64(40000)
		t := learning.Trip{TripID: id("T", i), AgencyID: r.AgencyID, ServiceDate: learning.AddDays(on, -1), PayerID: payer, BaseCode: "A0428", Origin: "H", Destination: "N", MilesTenths: 80,
			CrewID: r.AgencyID + "-crew-1", ChartDoneOn: ptr(on), ExpectedAllowedCents: &exp, Emergency: r.Conditions["emergency"][0] == "yes"}
		f := learning.Facts{Authorization: "on_file", Certification: "on_file", Signature: "on_file", Eligibility: "active", PickupAddress: "complete", RunReport: "attached"}
		c := learning.Claim{ClaimID: id("C", i), TripID: t.TripID, AgencyID: r.AgencyID, PayerID: payer, CreatedOn: on, SentOn: ptr(on), ChargeCents: 100000, ExpectedAllowedCents: &exp, Facts: f}
		d := learning.Decision{DecisionID: id("D", i), TripID: t.TripID, ClaimID: c.ClaimID, AgencyID: r.AgencyID, PayerID: payer, DecidedOn: on, MadeBy: "rule", RuleID: r.RuleID, Topic: r.Topic, Action: r.Action, Facts: f}
		if i < undone {
			d.UndoneOn = ptr(on)
		}
		if w.hit(badRate) {
			out.Denials = append(out.Denials, learning.Denial{DenialID: id("N", i), ClaimID: c.ClaimID, TripID: t.TripID, AgencyID: r.AgencyID, DeniedOn: learning.AddDays(on, 12), ReasonCode: "CO-197", AmountCents: 100000})
		} else {
			out.Payments = append(out.Payments, learning.Payment{PaymentID: id("P", i), ClaimID: c.ClaimID, TripID: t.TripID, AgencyID: r.AgencyID, PaidOn: learning.AddDays(on, 20), AllowedCents: exp, PaidCents: exp * 4 / 5, PatientCents: exp / 5})
		}
		out.Trips, out.Claims, out.Decisions = append(out.Trips, t), append(out.Claims, c), append(out.Decisions, d)
	}
	return &out
}
