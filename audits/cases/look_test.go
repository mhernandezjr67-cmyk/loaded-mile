package cases

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"loadedmile/audits/rules"
)

const late = "2030-01-01"

func medicare(t *testing.T, events ...Event) *Case {
	t.Helper()
	c := &Case{AgencyID: "BAY", CaseID: "A-1", Name: "Repeat rides", Kind: "outside", Reviewer: "rac", Payer: "medicare",
		Claims: []Claim{{ClaimID: "C1", PaidCents: 50000}, {ClaimID: "C2", PaidCents: 40000}, {ClaimID: "C3", PaidCents: 30000}}}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if err := c.Take(e, late); err != nil {
			t.Fatalf("%s %s: %v", e.On, e.Type, err)
		}
	}
	return c
}

func (v *View) day(code string) string {
	for _, d := range v.Due {
		if d.Code == code {
			return d.On + " " + d.State
		}
	}
	return ""
}

func (v *View) has(code string) bool {
	for _, r := range v.Remarks {
		if r.Code == code {
			return true
		}
	}
	return false
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

var bad = []Finding{{ClaimID: "C1", Outcome: "denied", OverCents: 50000, Reason: "No signature"}, {ClaimID: "C2", Outcome: "allowed"}, {ClaimID: "C3", Outcome: "reduced", OverCents: 10000, Reason: "Level"}}

func TestRecords(t *testing.T) {
	c := medicare(t, Event{Type: "requested", On: "2027-01-04"})
	v := c.Look("2027-01-10")
	want(t, "45 days", v.day("records"), "2027-02-18 open")
	want(t, "stage", v.Stage, "records")
	want(t, "next", v.NextDue, "2027-02-18")
	want(t, "late", c.Look("2027-02-19").day("records"), "2027-02-18 missed")
	if !c.Look("2027-02-19").has("records_late") {
		t.Error("nobody was told the records are late")
	}
	if err := c.Take(Event{Type: "sent", On: "2027-02-01", How: "esMD 1", ClaimIDs: []string{"C1", "C2"}}, late); err != nil {
		t.Fatal(err)
	}
	want(t, "part sent", c.Look("2027-02-02").day("records"), "2027-02-18 open")
	c.Take(Event{Type: "sent", On: "2027-02-10", How: "esMD 2", ClaimIDs: []string{"C3"}}, late) //nolint:errcheck // checked by the next line
	v = c.Look("2027-02-20")
	want(t, "all sent", v.day("records"), "2027-02-18 done")
	want(t, "stage", v.Stage, "with_reviewer")

	c = medicare(t, Event{Type: "requested", On: "2027-01-04", DueOn: "2027-01-20"}, Event{Type: "extended", On: "2027-01-15", DueOn: "2027-02-10"})
	v = c.Look("2027-01-21")
	want(t, "more time", v.day("records"), "2027-02-10 open")
	if !v.has("short_notice") {
		t.Error("a letter with fewer days than the rule was not pointed out")
	}
}

func TestDemand(t *testing.T) {
	c := medicare(t, Event{Type: "requested", On: "2026-08-01"}, Event{Type: "sent", On: "2026-08-10", How: "portal"}, Event{Type: "results", On: "2026-10-15", Findings: bad},
		Event{Type: "demanded", On: "2026-11-02", Cents: 60000})
	v := c.Look("2026-11-10")
	want(t, "rebuttal", v.day("rebuttal"), "2026-11-16 open")
	want(t, "no interest", v.day("pay_free"), "2026-12-01 open")
	want(t, "stop", v.day("stop_first"), "2026-12-01 open")
	want(t, "last day", v.day("redetermination"), "2027-03-07 open")
	want(t, "taking", v.Taking.State+" "+v.Taking.From, "not_yet 2026-12-12")
	if v.Money.InterestCents != 0 || v.Money.BalanceCents != 60000 || v.Money.NextInterestOn != "2026-12-02" || v.Money.NextInterest != 594 {
		t.Errorf("%+v", v.Money)
	}
	// Day 31: one period of 11.875 percent a year on $600.00, which is $5.9375.
	if m := c.Look("2026-12-02").Money; m.InterestCents != 594 {
		t.Errorf("day 31: %+v", m)
	}
	want(t, "day 41", c.Look("2026-12-12").Taking.State, "may")

	// An appeal on day 30 stops it, and it stays stopped until day 60 after the decision.
	c.Take(Event{Type: "appealed", On: "2026-12-01", Level: "redetermination"}, late) //nolint:errcheck
	v = c.Look("2026-12-20")
	want(t, "stopped", v.Taking.State, "stopped")
	want(t, "stage", v.Stage, "appeal")
	if err := c.Take(Event{Type: "decided", On: "2027-01-20", Level: "redetermination", Outcome: "partly", RevisedOn: "2027-01-28", Cents: 50000}, late); err != nil {
		t.Fatal(err)
	}
	v = c.Look("2027-02-01")
	want(t, "taking again", v.Taking.State+" "+v.Taking.From, "not_yet 2027-03-29")
	want(t, "stop again", v.day("stop_second"), "2027-03-28 open")
	want(t, "second appeal", v.day("reconsideration"), "2027-07-24 open")
	if v.Money.PrincipalCents != 50000 || v.Money.InterestCents != 495*3 { // days 31, 61 and 91, on the new amount
		t.Errorf("%+v", v.Money)
	}
	c.Take(Event{Type: "appealed", On: "2027-03-10", Level: "reconsideration"}, late)                   //nolint:errcheck
	c.Take(Event{Type: "decided", On: "2027-05-01", Level: "reconsideration", Outcome: "upheld"}, late) //nolint:errcheck
	v = c.Look("2027-05-02")
	want(t, "after the second", v.Taking.State+" "+v.Taking.From, "may 2027-05-01")
	want(t, "judge", v.day("alj_hearing"), "2027-07-05 open")
	if a := v.Appeal; a.Level != "alj_hearing" || a.LowestCents != 20000 || !*a.Enough {
		t.Errorf("%+v", a)
	}
	c.Take(Event{Type: "appealed", On: "2027-06-01", Level: "alj_hearing"}, late) //nolint:errcheck
	want(t, "a judge does not stop it", c.Look("2027-06-02").Taking.State, "may")
	c.Take(Event{Type: "recouped", On: "2027-06-15", Cents: 53500}, late)                             //nolint:errcheck
	c.Take(Event{Type: "decided", On: "2027-09-01", Level: "alj_hearing", Outcome: "reversed"}, late) //nolint:errcheck
	v = c.Look("2027-09-02")
	if v.Money.BalanceCents != -53500 || v.Stage != "money_back" || !v.has("money_back") {
		t.Errorf("%s %+v", v.Stage, v.Money)
	}
}

func TestLateAppeal(t *testing.T) {
	c := medicare(t, Event{Type: "results", On: "2026-10-15", Findings: bad}, Event{Type: "demanded", On: "2026-11-02", Cents: 60000}, Event{Type: "recouped", On: "2026-12-20", Cents: 20000})
	if m := c.Look("2026-12-21").Money; m.BalanceCents != 60000+594-20000 {
		t.Errorf("%+v", m)
	}
	c.Take(Event{Type: "appealed", On: "2027-01-05", Level: "redetermination"}, late) //nolint:errcheck
	v := c.Look("2027-01-06")
	want(t, "stopped", v.Taking.State, "stopped")
	want(t, "missed the best day", v.day("stop_first"), "2026-12-01 missed")
	if !strings.Contains(v.Taking.Why, "after day 30") {
		t.Error(v.Taking.Why)
	}
	// Second period: interest was paid off first, so it counts on 60594-20000 = 40594.
	if m := v.Money; m.InterestCents != 594+402 {
		t.Errorf("%+v", m)
	}
}

func TestRefusals(t *testing.T) {
	c := medicare(t, Event{Type: "results", On: "2026-10-15", Findings: bad})
	n := len(c.Events)
	for what, e := range map[string]Event{
		"unknown type":              {Type: "blown up", On: "2026-10-15"},
		"no date":                   {Type: "requested"},
		"a date that is none":       {Type: "requested", On: "2027-02-30"},
		"an appeal with no level":   {Type: "appealed", On: "2026-11-01"},
		"the second appeal first":   {Type: "appealed", On: "2026-11-01", Level: "reconsideration"},
		"a decision nobody awaits":  {Type: "decided", On: "2026-11-01", Level: "redetermination", Outcome: "upheld"},
		"a claim not in the case":   {Type: "results", On: "2026-11-01", Findings: []Finding{{ClaimID: "X", Outcome: "denied"}}},
		"more than was paid":        {Type: "results", On: "2026-11-01", Findings: []Finding{{ClaimID: "C1", Outcome: "denied", OverCents: 50001}}},
		"allowed and overpaid":      {Type: "results", On: "2026-11-01", Findings: []Finding{{ClaimID: "C1", Outcome: "allowed", OverCents: 5}}},
		"a payment with no demand":  {Type: "paid", On: "2026-11-01", Cents: 5},
		"a demand for nothing":      {Type: "demanded", On: "2026-11-01"},
		"an own step":               {Type: "found", On: "2026-11-01"},
		"zero bytes":                {Type: "note", On: "2026-11-01", Note: "a\x00b"},
		"the future":                {Type: "sent", On: "2031-01-01", How: "x"},
		"a sample of nothing":       {Type: "demanded", On: "2026-11-01", Cents: 5, Sample: &Sample{}},
		"arrived before it was out": {Type: "requested", On: "2026-11-01", ReceivedOn: "2026-10-01"},
	} {
		if err := c.Take(e, late); err == nil {
			t.Errorf("%s was taken", what)
		} else if _, ok := err.(Refused); !ok {
			t.Errorf("%s: %T", what, err)
		}
	}
	if len(c.Events) != n {
		t.Error("something refused was kept")
	}
	c.Take(Event{Type: "closed", On: "2026-12-01"}, late) //nolint:errcheck
	if c.Take(Event{Type: "demanded", On: "2026-12-02", Cents: 5}, late) == nil {
		t.Error("a closed case went on")
	}
}

func TestOwn(t *testing.T) {
	c := &Case{AgencyID: "BAY", CaseID: "O-1", Name: "Mileage", Kind: "own", Payer: "medicare", Claims: []Claim{{ClaimID: "C1", PaidCents: 9000, ReceivedOn: "2026-01-05"}, {ClaimID: "C2", PaidCents: 9000, ReceivedOn: "2020-01-05"}}}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	take := func(e Event) {
		t.Helper()
		if err := c.Take(e, late); err != nil {
			t.Fatal(err)
		}
	}
	take(Event{Type: "found", On: "2027-01-10"})
	want(t, "60 days", c.Look("2027-01-11").day("return"), "2027-03-11 open")
	take(Event{Type: "look_started", On: "2027-01-20"}) // 10 days used
	v := c.Look("2027-02-01")
	want(t, "the look ends", v.day("look_ends"), "2027-07-09 open")
	want(t, "at the latest", v.day("return"), "2027-08-28 open") // 50 days after 2027-07-09
	want(t, "stage", v.Stage, "looking")
	take(Event{Type: "look_ended", On: "2027-04-01"})
	take(Event{Type: "results", On: "2027-04-01", Findings: []Finding{{ClaimID: "C1", Outcome: "reduced", OverCents: 700}, {ClaimID: "C2", Outcome: "reduced", OverCents: 800}}})
	v = c.Look("2027-04-02")
	want(t, "50 days are left", v.day("return"), "2027-05-21 open")
	if v.Own.OverCents != 700 || v.Own.TooOldCents != 800 {
		t.Errorf("%+v", v.Own)
	}
	take(Event{Type: "disclosed", On: "2027-04-11", How: "OIG"})
	if v = c.Look("2027-04-12"); v.Stage != "disclosed" || v.day("return") != "" {
		t.Errorf("%s %s", v.Stage, v.day("return"))
	}
	take(Event{Type: "disclosure_ended", On: "2027-04-21", Outcome: "withdrawn"})
	want(t, "ten days later", c.Look("2027-04-22").day("return"), "2027-05-31 open")
	take(Event{Type: "returned", On: "2027-05-20", Cents: 600, How: "claim adjustment"})
	v = c.Look("2027-05-21")
	want(t, "returned", v.day("return")+" "+v.Stage, "2027-05-31 done returned")
	if !v.has("returned_differs") {
		t.Error("a hundred cents too few were not noticed")
	}
}

func TestTexasAudit(t *testing.T) {
	c := &Case{AgencyID: "BAY", CaseID: "T-1", Name: "Audit", Kind: "outside", Reviewer: "tx_oig_audit", Payer: "texas_medicaid", Claims: []Claim{{ClaimID: "C1", PaidCents: 9000}}}
	for _, e := range []Event{{Type: "results", On: "2027-01-04", ReceivedOn: "2027-01-08", Findings: []Finding{{ClaimID: "C1", Outcome: "denied", OverCents: 9000}}}} {
		if err := c.Take(e, late); err != nil {
			t.Fatal(err)
		}
	}
	want(t, "draft", c.Look("2027-01-09").day("draft_answer"), "2027-02-07 open")
	if err := c.Take(Event{Type: "demanded", On: "2027-04-01", ReceivedOn: "2027-04-05", Cents: 9000}, late); err != nil {
		t.Fatal(err)
	}
	v := c.Look("2027-04-06")
	want(t, "appeal", v.day("appeal_first"), "2027-04-20 open")
	want(t, "pay", v.day("pay"), "2027-06-04 open")
	want(t, "taking", v.Taking.State, "not_yet")
	if v.Money.InterestCents != 0 || v.Money.NextInterestOn != "" {
		t.Error("Medicare's interest was put on a Texas debt")
	}
	c.Take(Event{Type: "appealed", On: "2027-04-19", Level: "first"}, late) //nolint:errcheck
	want(t, "taking", c.Look("2027-08-01").Taking.State, "stopped")
}

func TestTPE(t *testing.T) {
	c := &Case{AgencyID: "BAY", CaseID: "P-1", Name: "TPE", Kind: "outside", Reviewer: "mac", Payer: "medicare", TPE: true, Prepay: true}
	for r := 1; r <= 3; r++ {
		for i := range 4 {
			c.Claims = append(c.Claims, Claim{ClaimID: fmt.Sprintf("R%d-%d", r, i), PaidCents: 10000, Round: r})
		}
	}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	take := func(e Event) {
		t.Helper()
		if err := c.Take(e, late); err != nil {
			t.Fatal(err)
		}
	}
	take(Event{Type: "requested", On: "2027-01-04", Round: 1})
	take(Event{Type: "sent", On: "2027-01-10", How: "portal", ClaimIDs: []string{"R1-0", "R1-1", "R1-2", "R1-3"}})
	want(t, "only this round was asked for", c.Look("2027-01-11").day("records"), "2027-02-18 done")
	take(Event{Type: "results", On: "2027-02-20", Round: 1, Findings: []Finding{{ClaimID: "R1-0", Outcome: "denied", OverCents: 10000}, {ClaimID: "R1-1", Outcome: "allowed"}, {ClaimID: "R1-2", Outcome: "allowed"}, {ClaimID: "R1-3", Outcome: "reduced", OverCents: 2000}}})
	v := c.Look("2027-02-21")
	if r := v.Rounds[0]; r.ClaimErrorPct != 50 || r.MoneyErrorPct != 30 || !v.has("take_the_call") {
		t.Errorf("%+v", r)
	}
	take(Event{Type: "educated", On: "2027-03-01", Round: 1})
	want(t, "next round", c.Look("2027-03-02").day("next_round"), "2027-04-15 open")
}

// The rulebook folder reads the same regulations by itself. The two may not part ways.
func TestAgreesWithTheRulebook(t *testing.T) {
	b, err := os.ReadFile("../../rulebook/data/rules_medicare.json")
	if err != nil {
		t.Skip("the rulebook is not here")
	}
	var x struct {
		Rules []struct {
			ID     string `json:"rule_id"`
			Start  string `json:"start_date"`
			Params struct {
				Days    int   `json:"days"`
				Receipt int   `json:"receipt_days"`
				ALJ     int64 `json:"alj_cents"`
				Court   int64 `json:"court_cents"`
			} `json:"params"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(b, &x); err != nil {
		if err := json.Unmarshal(b, &x.Rules); err != nil {
			t.Skip("the rulebook is written another way now")
		}
	}
	n := 0
	for _, r := range x.Rules {
		id := strings.TrimPrefix(r.ID, "medicare.deadline.")
		for _, l := range levels {
			if id == l {
				n++
				if m := rules.Get("appeal." + l); m.Days != r.Params.Days || m.ReceiptDays != r.Params.Receipt {
					t.Errorf("%s: %d and %d days here, %d and %d in the rulebook", l, m.Days, m.ReceiptDays, r.Params.Days, r.Params.Receipt)
				}
			}
		}
		if id == "minimums" {
			n++
			alj, _, known := rules.Least("alj_hearing", r.Start)
			court, _, _ := rules.Least("court", r.Start)
			if !known || alj != r.Params.ALJ || court != r.Params.Court {
				t.Errorf("%s: %d and %d here, %d and %d in the rulebook", r.Start, alj, court, r.Params.ALJ, r.Params.Court)
			}
		}
	}
	if n < 9 {
		t.Errorf("only %d rules were compared", n)
	}
}

// A decision that changes claims and names no amount must not make a debt vanish.
func TestDecisionWithoutAnAmount(t *testing.T) {
	won := []Finding{{ClaimID: "C1", Outcome: "allowed"}, {ClaimID: "C3", Outcome: "allowed"}}
	steps := func(s *Sample, cents int64) *View {
		return medicare(t, Event{Type: "results", On: "2026-10-15", Findings: bad}, Event{Type: "demanded", On: "2026-11-02", Cents: cents, Sample: s}, Event{Type: "appealed", On: "2026-11-20", Level: "redetermination"},
			Event{Type: "decided", On: "2027-01-10", Level: "redetermination", Outcome: "partly", Findings: won}).Look("2027-01-11")
	}
	v := steps(nil, 60000)
	if m := v.Money; m.PrincipalCents != 0 || !m.Estimated || v.Stage == "settled" || !v.has("new_amount") {
		t.Errorf("%s %+v", v.Stage, m)
	}
	v = steps(&Sample{Strata: []Stratum{{Units: 300, PaidCents: 12000000}}}, 900000)
	if m := v.Money; m.PrincipalCents != 900000 || v.Stage != "demand" || !v.has("new_amount_unknown") {
		t.Errorf("%s %+v", v.Stage, m)
	}
}
