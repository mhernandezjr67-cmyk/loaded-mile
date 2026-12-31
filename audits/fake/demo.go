// Package fake makes up cases to look at. Every agency, claim and letter in it is
// invented.
package fake

import (
	"context"
	"fmt"
	"math/rand/v2"

	"loadedmile/audits/cases"
	"loadedmile/audits/rules"
	"loadedmile/audits/stat"
	"loadedmile/audits/store"
)

var reasons = []string{"No physician certification", "Signature missing", "Level of service not supported", "Medical need not shown", "Mileage not supported"}

type maker struct {
	s     *store.Store
	r     *rand.Rand
	today string
	n     int
}

func (m *maker) claims(agency string, n int, from int) []cases.Claim {
	out := make([]cases.Claim, n)
	for i := range out {
		m.n++
		day := rules.Add(m.today, -from-m.r.IntN(120))
		out[i] = cases.Claim{ClaimID: fmt.Sprintf("CLM-%06d", 100000+m.n), TripID: fmt.Sprintf("%s-26-%05d", agency, 10000+m.n), ServiceDate: day, ReceivedOn: rules.Add(day, 20+m.r.IntN(12)), PaidCents: 24000 + m.r.Int64N(42000)}
	}
	return out
}

func (m *maker) findings(cl []cases.Claim, wrong float64) []cases.Finding {
	out := make([]cases.Finding, len(cl))
	for i, k := range cl {
		out[i] = cases.Finding{ClaimID: k.ClaimID, Outcome: "allowed"}
		switch x := m.r.Float64(); {
		case x < wrong*0.8:
			out[i].Outcome, out[i].OverCents, out[i].Reason = "denied", k.PaidCents, reasons[m.r.IntN(4)]
		case x < wrong:
			out[i].Outcome, out[i].OverCents, out[i].Reason = "reduced", k.PaidCents/5, reasons[4]
		case x > .97:
			out[i].OverCents = -1500
		}
	}
	return out
}

func (m *maker) add(ctx context.Context, c *cases.Case, events ...cases.Event) error {
	if _, err := m.s.Make(ctx, c, nil, "demo"); err != nil {
		return err
	}
	for _, e := range events {
		if _, err := m.s.Add(ctx, c.AgencyID, c.CaseID, "", "demo", e); err != nil {
			return fmt.Errorf("%s, %s on %s: %w", c.Name, e.Type, e.On, err)
		}
	}
	return nil
}

// Demo fills a store with cases at every stage, around today.
func Demo(ctx context.Context, s *store.Store) error {
	m := &maker{s: s, r: rand.New(rand.NewPCG(8, 8)), today: s.Today()}
	ago := func(n int) string { return rules.Add(m.today, -n) }

	// A letter that has to be answered soon.
	c := &cases.Case{AgencyID: "BAY", CaseID: "DEMO-1", Name: "Dialysis rides, records asked for", Kind: "outside", Reviewer: "upic", Payer: "medicare", Ref: "UPIC-SW-0147", Claims: m.claims("BAY", 12, 150)}
	some := []string{}
	for _, k := range c.Claims[:7] {
		some = append(some, k.ClaimID)
	}
	if err := m.add(ctx, c, cases.Event{Type: "requested", On: ago(24), ReceivedOn: ago(20)}, cases.Event{Type: "sent", On: ago(6), How: "esMD, receipt 5531-A", ClaimIDs: some}); err != nil {
		return err
	}

	// A projected demand whose amount is the middle estimate.
	c = &cases.Case{AgencyID: "BAY", CaseID: "DEMO-2", Name: "Repeat rides, projected demand", Kind: "outside", Reviewer: "rac", Payer: "medicare", Ref: "RAC-4-20931", Claims: m.claims("BAY", 60, 300)}
	f := m.findings(c.Claims, .42)
	part := stat.Stratum{Units: 1840}
	sum := int64(0)
	for i, x := range f {
		part.Sample = append(part.Sample, stat.Unit{ID: x.ClaimID, PaidCents: c.Claims[i].PaidCents, OverCents: x.OverCents})
		part.PaidCents += c.Claims[i].PaidCents
		sum += x.OverCents
	}
	part.PaidCents = part.PaidCents / 60 * 1840
	e, err := stat.Work([]stat.Stratum{part}, stat.Manual)
	if err != nil {
		return err
	}
	if err := m.add(ctx, c, cases.Event{Type: "requested", On: ago(170)}, cases.Event{Type: "sent", On: ago(140), How: "portal, confirmation 88213"},
		cases.Event{Type: "results", On: ago(26), Findings: f},
		cases.Event{Type: "demanded", On: ago(19), Cents: e.PointCents, Sample: &cases.Sample{Unit: "claim", Strata: []cases.Stratum{{Units: 1840, PaidCents: part.PaidCents}}, OverCents: sum, PointCents: e.PointCents, LowerCents: e.LowerCents, Given: []string{"method", "findings"}}}); err != nil {
		return err
	}

	// The first appeal was partly won, and the day that keeps the money safe is near.
	c = &cases.Case{AgencyID: "CDR", CaseID: "DEMO-3", Name: "Certification forms, first appeal decided", Kind: "outside", Reviewer: "smrc", Payer: "medicare", Ref: "SMRC-77120", Claims: m.claims("CDR", 18, 400)}
	f = m.findings(c.Claims, .7)
	sum = 0
	for i := range f {
		if f[i].OverCents < 0 {
			f[i].OverCents = 0
		}
		sum += f[i].OverCents
	}
	won := []cases.Finding{}
	left := sum
	for _, x := range f {
		if x.OverCents > 0 && len(won) < 4 {
			won = append(won, cases.Finding{ClaimID: x.ClaimID, Outcome: "allowed"})
			left -= x.OverCents
		}
	}
	if err := m.add(ctx, c, cases.Event{Type: "requested", On: ago(260)}, cases.Event{Type: "sent", On: ago(230), How: "mail, 9407 1118 9956 0000 0000 12"}, cases.Event{Type: "results", On: ago(160), Findings: f},
		cases.Event{Type: "demanded", On: ago(150), Cents: sum}, cases.Event{Type: "appealed", On: ago(125), Level: "redetermination"},
		cases.Event{Type: "decided", On: ago(52), Level: "redetermination", Outcome: "partly", Findings: won, Cents: left, RevisedOn: ago(50)}); err != nil {
		return err
	}

	// Targeted Probe and Educate, between rounds.
	c = &cases.Case{AgencyID: "NLM", CaseID: "DEMO-4", Name: "Targeted Probe and Educate, basic life support", Kind: "outside", Reviewer: "mac", Payer: "medicare", TPE: true, Prepay: true, Ref: "TPE-A0428", Claims: m.claims("NLM", 25, 90)}
	for i := range c.Claims {
		c.Claims[i].Round, c.Claims[i].ReceivedOn = 1, ""
	}
	f = m.findings(c.Claims, .3)
	for i := range f {
		f[i].OverCents = max(0, f[i].OverCents)
	}
	if err := m.add(ctx, c, cases.Event{Type: "requested", On: ago(110), Round: 1}, cases.Event{Type: "sent", On: ago(80), How: "portal", Round: 1}, cases.Event{Type: "results", On: ago(45), Round: 1, Findings: f}, cases.Event{Type: "educated", On: ago(30), Round: 1}); err != nil {
		return err
	}

	// A Texas Medicaid audit with its final report.
	c = &cases.Case{AgencyID: "CDR", CaseID: "DEMO-5", Name: "Texas Medicaid audit, final report", Kind: "outside", Reviewer: "tx_oig_audit", Payer: "texas_medicaid", Ref: "OIG-26-0310", Claims: m.claims("CDR", 15, 500)}
	f = m.findings(c.Claims, .5)
	sum = 0
	for i := range f {
		f[i].OverCents = max(0, f[i].OverCents)
		sum += f[i].OverCents
	}
	if err := m.add(ctx, c, cases.Event{Type: "requested", On: ago(300), DueOn: ago(270)}, cases.Event{Type: "sent", On: ago(275), How: "portal"}, cases.Event{Type: "results", On: ago(90), ReceivedOn: ago(86), Findings: f}, cases.Event{Type: "rebutted", On: ago(60)},
		cases.Event{Type: "demanded", On: ago(9), ReceivedOn: ago(5), Cents: sum}); err != nil {
		return err
	}

	// The agency's own look, with a sample drawn here.
	list := m.claims("BAY", 640, 200)
	full, err := s.Draw(ctx, "BAY", store.Drawing{CaseID: "DEMO-6", Name: "Mileage on repeat rides, our own look", Payer: "medicare", Seed: m.today + " BAY mileage", Parts: []store.Part{{Take: 50, Claims: list}}}, "demo")
	if err != nil {
		return err
	}
	f = m.findings(full.Case.Claims, .22)
	for _, e := range []cases.Event{{Type: "found", On: ago(40), Note: "A biller saw loaded miles rounded up."}, {Type: "look_started", On: ago(33)}, {Type: "results", On: ago(4), Findings: f}, {Type: "look_ended", On: ago(3)}} {
		if _, err := s.Add(ctx, "BAY", "DEMO-6", "", "demo", e); err != nil {
			return err
		}
	}
	return nil
}
