package books

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"loadedmile/owed"
)

func books() (*Input, *Output, *Plans) {
	in := &Input{AsOf: "2026-12-30",
		Agencies: []Agency{{"BAY", []string{"77", "1000000004"}}},
		Payers: []Payer{
			{PayerID: "COM", Name: "Meridian", Kind: "commercial", Contracts: []Contract{{From: "2026-01-01", Method: "percent_of_charge", PercentBps: 6250}}},
			{PayerID: "MCR", Name: "Medicare", Kind: "medicare"}},
		Trips:  []Trip{{TripID: "T1", AgencyID: "BAY", ServiceDate: "2026-09-01", Origin: "S", Destination: "H", PickupZIP: "77001", Emergency: true, Documents: []Document{{"filing_acceptance", "2026-09-05", "MCR"}, {"filing_acceptance", "2026-09-10", "COM"}, {"run_report", "2026-09-01", ""}}}},
		Claims: []Claim{{ClaimID: "C1", AgencyID: "BAY", Coverages: []Coverage{{PayerID: "COM", Sent: "2026-09-04"}}, Lines: []Line{{"1", "T1", "A0427", 10, 190000}, {"2", "T1", "A0425", 105, 31500}}}}}
	out := &Output{}
	out.State.Postings = []Posting{
		post("a1", "", "1", "2026-10-05", 57600, adj("CO", "45", 118000), adj("PR", "2", 14400)),
		post("a1", "", "2", "2026-10-05", 8000, adj("CO", "45", 21500), adj("PR", "2", 2000))}
	return in, out, &Plans{[]Plan{{PayerID: "COM", PlanKind: "texas_ppo", Network: "out"}}}
}

func adj(group, reason string, cents int64) Adjustment { return Adjustment{group, reason, cents} }

func post(answer, reverses, line, date string, paid int64, a ...Adjustment) Posting {
	return Posting{AnswerID: answer, Reverses: reverses, AgencyID: "BAY", TripID: "T1", ClaimID: "C1", LineID: line, PayerID: "COM", Date: date, PaidCents: paid, Adjustments: a}
}

func one(t *testing.T, change func(*Input, *Output, *Plans)) (owed.Case, LeftOut) {
	t.Helper()
	in, out, p := books()
	if change != nil {
		change(in, out, p)
	}
	q, left, err := Cases(in, out, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Cases) == 0 {
		return owed.Case{}, left
	}
	if err := q.Cases[0].Validate(in.AsOf); err != nil {
		t.Errorf("owed would not take it: %v", err)
	}
	return q.Cases[0], left
}

func money(c owed.Case) (list [][3]int64) {
	for _, l := range c.Lines {
		list = append(list, [3]int64{l.AllowedCents, l.PaidCents, l.PatientCents})
	}
	return list
}

func TestCase(t *testing.T) {
	c, _ := one(t, nil)
	yes := true
	want := owed.Case{AgencyID: "BAY", TripID: "T1", ClaimID: "C1", PayerID: "COM", PayerName: "Meridian", PlanKind: "texas_ppo", Network: "out", Emergency: &yes, ServiceDate: "2026-09-01",
		PickupZIP: "77001", PickupState: "TX", NPI: "1000000004", SentAs: "electronic", ReceivedDate: "2026-09-10", PaidDate: "2026-10-05", Payments: []owed.Payment{{Date: "2026-10-05", Cents: 65600}}, Lines: []owed.Line{
			{LineID: "1", HCPCS: "A0427", Units: "1", BilledCents: 190000, AllowedCents: 72000, PaidCents: 57600, PatientCents: 14400},
			{LineID: "2", HCPCS: "A0425", Units: "10.5", BilledCents: 31500, AllowedCents: 10000, PaidCents: 8000, PatientCents: 2000}}}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}
}

func TestWhatThePlanDid(t *testing.T) {
	for _, x := range []struct {
		name   string
		list   []Posting
		want   [][3]int64
		paid   string
		denied bool
	}{
		{"no answer", nil, [][3]int64{{}, {}}, "", false},
		{"the rest is pushed onto the patient", []Posting{post("a", "", "1", "2026-10-05", 50000, adj("PR", "1", 10000), adj("PR", "45", 130000)), post("a", "", "2", "2026-10-05", 5000, adj("PR", "45", 26500))},
			[][3]int64{{60000, 50000, 10000}, {5000, 5000, 0}}, "2026-10-05", false},
		{"taken back and paid again", []Posting{
			post("a", "", "1", "2026-10-05", 57600), post("a", "", "2", "2026-10-05", 8000),
			post("b", "a", "1", "2026-11-05", -57600), post("b", "a", "2", "2026-11-05", -8000),
			post("c", "", "1", "2026-11-05", 60000), post("c", "", "2", "2026-11-05", 9000)},
			[][3]int64{{60000, 60000, 0}, {9000, 9000, 0}}, "2026-10-05", false},
		{"taken back for good", []Posting{post("a", "", "1", "2026-10-05", 57600), post("b", "a", "1", "2026-11-05", -57600)}, [][3]int64{{}, {}}, "", false},
		{"refused", []Posting{post("a", "", "1", "2026-10-05", 0, adj("CO", "197", 190000)), post("a", "", "2", "2026-10-05", 0, adj("PR", "96", 31500))}, [][3]int64{{}, {}}, "", true},
		{"miles refused", []Posting{post("a", "", "1", "2026-10-05", 57600), post("a", "", "2", "2026-10-05", 0, adj("CO", "97", 31500))}, [][3]int64{{57600, 57600, 0}}, "2026-10-05", false},
		{"more came later", []Posting{post("a", "", "1", "2026-10-05", 50000), post("a", "", "2", "2026-10-05", 8000), post("b", "", "1", "2026-11-20", 7600)}, [][3]int64{{57600, 57600, 0}, {8000, 8000, 0}}, "2026-10-05", false},
	} {
		c, left := one(t, func(_ *Input, o *Output, _ *Plans) { o.State.Postings = x.list })
		if got := money(c); !reflect.DeepEqual(got, x.want) || c.PaidDate != x.paid || c.Denied != x.denied {
			t.Errorf("%s: %v, paid %q, denied %v", x.name, got, c.PaidDate, c.Denied)
		}
		if (x.name == "miles refused") != (left["lines the plan refused, on claims it paid"] == 1) {
			t.Errorf("%s: %v", x.name, left)
		}
	}
	// Another payer's money is not this plan's.
	c, _ := one(t, func(_ *Input, o *Output, _ *Plans) {
		x := post("z", "", "1", "2026-11-20", 9999)
		x.PayerID = "SUP"
		o.State.Postings = append(o.State.Postings, x)
	})
	if c.Lines[0].PaidCents != 57600 {
		t.Errorf("%+v", c.Lines[0])
	}
}

func TestPlans(t *testing.T) {
	for name, x := range map[string]struct {
		change        func(*Input, *Output, *Plans)
		kind, network string
		contracted    int64
	}{
		"nobody said": {func(_ *Input, _ *Output, p *Plans) { p.Plans = nil }, "unknown", "unknown", 0},
		"contract":    {func(_ *Input, _ *Output, p *Plans) { p.Plans[0].Network = "in" }, "texas_ppo", "in", 118750},
		"contract for this agency only": {func(_ *Input, _ *Output, p *Plans) {
			p.Plans[0].Agencies = map[string]string{"BAY": "in"}
		}, "texas_ppo", "in", 118750},
		"exact price": {func(in *Input, _ *Output, p *Plans) {
			p.Plans[0].Network, in.Claims[0].Coverages[0].Allowed = "in", map[string]int64{"1": 777}
		}, "texas_ppo", "in", 777},
		"price list": {func(in *Input, _ *Output, p *Plans) {
			p.Plans[0].Network, in.Payers[0].Contracts = "in", []Contract{{AgencyID: "OTHER", From: "2026-01-01", Method: "percent_of_charge", PercentBps: 1}, {From: "2026-01-01", Method: "fee_schedule", Rates: map[string]int64{"A0427": 90001}}}
		}, "texas_ppo", "in", 90001},
		"price list by area": {func(in *Input, _ *Output, p *Plans) {
			p.Plans[0].Network, in.Payers[0].Contracts[0].Areas = "in", []any{1}
		}, "texas_ppo", "in", 0},
		"last day of the contract": {func(in *Input, _ *Output, p *Plans) {
			p.Plans[0].Network, in.Payers[0].Contracts[0].To = "in", "2026-09-01"
		}, "texas_ppo", "in", 118750},
		"contract is over": {func(in *Input, _ *Output, p *Plans) {
			p.Plans[0].Network, in.Payers[0].Contracts[0].To = "in", "2026-08-31"
		}, "texas_ppo", "in", 0},
	} {
		if c, _ := one(t, x.change); c.PlanKind != x.kind || c.Network != x.network || c.Lines[0].ContractedCents != x.contracted {
			t.Errorf("%s: %s %s %d", name, c.PlanKind, c.Network, c.Lines[0].ContractedCents)
		}
	}
}

func TestLeftOut(t *testing.T) {
	for want, change := range map[string]func(*Input, *Output, *Plans){
		"first payer is medicare": func(in *Input, _ *Output, _ *Plans) { in.Claims[0].Coverages[0].PayerID = "MCR" },
		"no insurance":            func(in *Input, _ *Output, _ *Plans) { in.Claims[0].Coverages = nil },
		"not sent yet":            func(in *Input, _ *Output, _ *Plans) { in.Claims[0].Coverages[0].Sent = "" },
	} {
		if c, left := one(t, change); c.ClaimID != "" || left[want] != 1 {
			t.Errorf("%s: %+v %v", want, c, left)
		}
	}
	for want, change := range map[string]func(*Input, *Output, *Plans){
		`payer "X"`:  func(in *Input, _ *Output, _ *Plans) { in.Claims[0].Coverages[0].PayerID = "X" },
		`trip "X"`:   func(in *Input, _ *Output, _ *Plans) { in.Claims[0].Lines[0].TripID = "X" },
		"used twice": func(_ *Input, _ *Output, p *Plans) { p.Plans = append(p.Plans, p.Plans[0]) },
	} {
		in, out, p := books()
		change(in, out, p)
		if _, _, err := Cases(in, out, p, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// Both legs on one claim are two trips, each judged by its own ZIP code and date.
func TestRoundTrip(t *testing.T) {
	in, out, p := books()
	back := in.Trips[0]
	back.TripID, back.PickupZIP, back.ServiceDate = "T2", "70112", "2026-09-02"
	in.Trips = append(in.Trips, back)
	in.Claims[0].Lines = append(in.Claims[0].Lines, Line{"3", "T2", "A0429", 10, 100000})
	q, _, err := Cases(in, out, p, nil)
	if err != nil || len(q.Cases) != 2 || q.Cases[1].PickupState != "--" || len(q.Cases[1].Lines) != 1 {
		t.Fatalf("%+v %v", q, err)
	}
	table, err := owed.ReadTable(bytes.NewReader(owed.SampleRates))
	if err != nil {
		t.Fatal(err)
	}
	a := table.Answer(*q, "2026-12-30")
	if len(a.NotJudged) != 0 || a.Results[0].Result != "owed" || a.Results[0].ShortCents != 92420 || a.Results[1].Result != "law_does_not_apply" {
		t.Errorf("%+v", a)
	}
}

func TestTexas(t *testing.T) {
	for zip, want := range map[string]string{"75001": "TX", "79999": "TX", "73301": "TX", "88510": "TX", "74999": "--", "80000": "--", "73401": "--", "": "--"} {
		if got := state(zip); got != want {
			t.Errorf("%s: %s", zip, got)
		}
	}
}

// Medicare's real rates of 2026 for Houston, straight from the rulebook.
func TestRulebook(t *testing.T) {
	ask, err := Rulebook(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in, _, _ := books()
	got, err := ask(in.Trips[0], "", in.Claims[0].Lines)
	if err != nil || !reflect.DeepEqual(got, map[string]int64{"1": 54877, "2": 9797}) {
		t.Errorf("%v %v", got, err)
	}
	in.Trips[0].PickupZIP = "00000"
	if got, err = ask(in.Trips[0], "", in.Claims[0].Lines); err != nil || len(got) != 0 {
		t.Errorf("no such ZIP code: %v %v", got, err)
	}
	// Two lines of one code: the rulebook gives one sum, so nobody guesses a split.
	l := append(in.Claims[0].Lines[:2:2], Line{"9", "T1", "A0427", 10, 1})
	in.Trips[0].PickupZIP = "77001"
	if got, err = ask(in.Trips[0], "", l); err != nil || !reflect.DeepEqual(got, map[string]int64{"2": 9797}) {
		t.Errorf("two base lines: %v %v", got, err)
	}
}

// The real sample books of the payments part still have the fields read here.
func TestRealBooks(t *testing.T) {
	f, err := os.Open("../../payments/testdata/input.json")
	if err != nil {
		t.Skip("the payments folder is not here")
	}
	defer f.Close()
	var in Input
	if err := Read(f, &in, true); err != nil {
		t.Fatal(err)
	}
	q, left, err := Cases(&in, &Output{}, &Plans{[]Plan{{PayerID: "COM", PlanKind: "texas_ppo", Network: "in"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, v := range left {
		n += v
	}
	if len(q.Cases) < 200 || n < 100 || q.Cases[0].Lines[0].ContractedCents == 0 || q.Cases[0].NPI == "" {
		t.Errorf("%d cases, %v, first %+v", len(q.Cases), left, q.Cases[0])
	}
}

func TestRead(t *testing.T) {
	var p Plans
	for s, ok := range map[string]bool{`{"plans":[]}`: true, `{"plan":[]}`: false, `{"plans":[]} x`: false, ``: false} {
		if err := Read(strings.NewReader(s), &p, false); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
	b, _ := json.Marshal(LeftOut{"b": 1, "a": 2}.Say())
	if string(b) != `["2: a","1: b"]` {
		t.Error(string(b))
	}
}

// Every dollar counts on the first day it came (world/BUGS.md 84, 85 and 86).
func TestWhenItWasPaid(t *testing.T) {
	pay := func(answer, date string, one, two int64) []Posting {
		return []Posting{post(answer, "", "1", date, one), post(answer, "", "2", date, two)}
	}
	back := func(answer, of, date string, one, two int64) []Posting {
		return []Posting{post(answer, of, "1", date, -one), post(answer, of, "2", date, -two)}
	}
	no := pay("n", "2026-09-20", 0, 0)
	other := post("s", "", "1", "2026-09-20", 0)
	other.PayerID = "ELSE"
	com := func(days ...string) (list []Document) {
		for _, d := range days {
			list = append(list, Document{"filing_acceptance", d, "COM"})
		}
		return
	}
	join := slices.Concat[[]Posting]
	for _, x := range []struct {
		name              string
		docs              []Document
		list              []Posting
		payments          string // day and cents
		received, refused string
		allowed           int64
	}{
		{"short, and made good by a new answer", com("2026-09-10"), join(pay("a", "2026-10-05", 50000, 8000), back("b", "a", "2026-11-20", 50000, 8000), pay("c", "2026-11-20", 57600, 8000)), "2026-10-05 58000, 2026-11-20 7600", "2026-09-10", "", 65600},
		{"in time, taken back, paid again", com("2026-09-10"), join(pay("a", "2026-10-05", 57600, 8000), back("b", "a", "2026-11-05", 57600, 8000), pay("c", "2026-12-20", 57600, 8000)), "2026-10-05 65600", "2026-09-10", "", 65600},
		{"paid twice by mistake", com("2026-09-10"), join(pay("a", "2026-10-05", 57600, 8000), pay("c", "2026-12-20", 57600, 8000)), "2026-10-05 65600", "2026-09-10", "", 65600},
		{"the same amount again, for another reason", com("2026-09-10"), []Posting{post("a", "", "1", "2026-10-05", 20000, adj("PR", "1", 100)), post("c", "", "1", "2026-12-20", 20000)}, "2026-10-05 20000, 2026-12-20 20000", "2026-09-10", "", 40100},
		{"refused, then paid", com("2026-09-10"), join(no, pay("c", "2026-12-20", 57600, 8000)), "2026-12-20 65600", "2026-09-10", "2026-09-20", 65600},
		{"refused, sent anew, then paid", com("2026-09-10", "2026-10-01"), join(no, pay("c", "2026-10-20", 57600, 8000)), "2026-10-20 65600", "2026-10-01", "", 65600},
		{"the same, papers in another order", com("2026-10-01", "2026-09-10"), join(no, pay("c", "2026-10-20", 57600, 8000)), "2026-10-20 65600", "2026-10-01", "", 65600},
		{"another plan answered in between", com("2026-09-10", "2026-10-01"), join([]Posting{other}, pay("c", "2026-10-20", 57600, 8000)), "2026-10-20 65600", "2026-10-01", "", 65600},
		{"confirmed twice, one claim", com("2026-09-12", "2026-09-10"), pay("c", "2026-10-20", 57600, 8000), "2026-10-20 65600", "2026-09-10", "", 65600},
		{"confirmed only after it paid", com("2026-10-25"), pay("c", "2026-10-20", 57600, 8000), "2026-10-20 65600", "", "", 65600},
	} {
		c, _ := one(t, func(in *Input, o *Output, _ *Plans) { in.Trips[0].Documents, o.State.Postings = x.docs, x.list })
		var got []string
		for _, p := range c.Payments {
			got = append(got, fmt.Sprint(p.Date, " ", p.Cents))
		}
		if s := strings.Join(got, ", "); s != x.payments || c.ReceivedDate != x.received || c.Refused != x.refused || c.Lines[0].AllowedCents+c.Lines[1].AllowedCents != x.allowed {
			t.Errorf("%s: %q, received %s, refused %s, lines %v", x.name, s, c.ReceivedDate, c.Refused, money(c))
		}
	}
}

func TestTakenBack(t *testing.T) {
	pay := func(answer, date string, cents int64) Posting { return post(answer, "", "1", date, cents) }
	back := func(answer, of, date string, cents int64) Posting { return post(answer, of, "1", date, -cents) }
	for name, x := range map[string]struct {
		list []Posting
		want string // came, taken, cents
	}{
		"for good":              {[]Posting{pay("a", "2026-03-02", 50000), back("b", "a", "2026-11-05", 50000)}, "2026-03-02 2026-11-05 50000"},
		"corrected downwards":   {[]Posting{pay("a", "2026-03-02", 50000), back("b", "a", "2026-11-05", 50000), pay("c", "2026-11-05", 45000)}, "2026-03-02 2026-11-05 5000"},
		"corrected upwards":     {[]Posting{pay("a", "2026-03-02", 50000), back("b", "a", "2026-11-05", 50000), pay("c", "2026-11-05", 55000)}, ""},
		"paid again later":      {[]Posting{pay("a", "2026-03-02", 50000), back("b", "a", "2026-11-05", 50000), pay("c", "2026-12-05", 50000)}, ""},
		"partly paid again":     {[]Posting{pay("a", "2026-03-02", 50000), back("b", "a", "2026-11-05", 50000), pay("c", "2026-12-05", 20000)}, "2026-03-02 2026-11-05 30000"},
		"twice":                 {[]Posting{pay("a", "2026-03-02", 50000), back("b", "a", "2026-06-05", 50000), pay("c", "2026-06-05", 45000), back("d", "c", "2026-11-05", 45000)}, "2026-03-02 2026-06-05 5000, 2026-06-05 2026-11-05 45000"},
		"a refusal taken back":  {[]Posting{pay("a", "2026-03-02", 0), back("b", "a", "2026-06-05", 0), pay("c", "2026-06-05", 45000)}, ""},
		"two payments, one day": {[]Posting{pay("a", "2026-03-02", 50000), pay("b", "2026-05-02", 1000), back("c", "a", "2026-11-05", 50000), back("d", "b", "2026-11-05", 1000)}, "2026-05-02 2026-11-05 51000"},
		"nothing":               {[]Posting{pay("a", "2026-03-02", 50000)}, ""},
	} {
		in, out, p := books()
		out.State.Postings = x.list
		var got []string
		q := Takebacks(in, out, p)
		for _, b := range q.Takebacks {
			got = append(got, fmt.Sprint(b.MoneyCame, " ", b.Taken, " ", b.Cents))
			if b.PlanKind != "texas_ppo" || b.PayerName != "Meridian" || b.ClaimID != "C1" {
				t.Errorf("%s: %+v", name, b)
			}
		}
		if s := strings.Join(got, ", "); s != x.want {
			t.Errorf("%s: %q, want %q", name, s, x.want)
		}
		if a := owed.AnswerTakebacks(q, "2026-12-30"); len(a.NotJudged) != 0 || len(a.Results) != len(got) {
			t.Errorf("%s: %+v", name, a)
		}
	}
	in, out, p := books()
	out.State.Postings = []Posting{pay("a", "2026-03-02", 50000), back("b", "a", "2026-11-05", 50000)}
	for i := range out.State.Postings {
		out.State.Postings[i].PayerID = "MCR"
	}
	if q := Takebacks(in, out, p); len(q.Takebacks) != 0 {
		t.Error("Medicare has its own rules")
	}
}
