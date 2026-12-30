package rulebook

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func shipped(t *testing.T) *Book {
	t.Helper()
	b, err := BuiltIn()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Every worked example must give the answer a person read from the source, and
// every rule version must have at least one.
func TestWorkedExamples(t *testing.T) {
	r := shipped(t).Check("2026-12-30")
	for _, p := range r.Problems {
		t.Error(p)
	}
	if r.Tests < 100 || r.Rules < 80 {
		t.Fatalf("only %d tests and %d rules were loaded", r.Tests, r.Rules)
	}
}

func TestEveryRuleHasSourceAndDates(t *testing.T) {
	b := shipped(t)
	for _, r := range b.Rules("", "", "") {
		for _, c := range r.Sources {
			if !strings.HasPrefix(b.sources[c.SourceID].URL, "https://") {
				t.Errorf("%s: %s has no web address", r.Version(), c.SourceID)
			}
			if n := len(strings.Fields(c.Quote)); n > 14 {
				t.Errorf("%s: the quote is %d words long", r.Version(), n)
			}
		}
	}
}

// The published rates are worked out again from the regulation's own formula:
// conversion factor x RVU x (70% x GPCI + 30%) x 1.02 or 1.03, and 22.6% more
// for super rural. CMS prints the conversion factor rounded to the cent but
// works with the unrounded one, so each result may be off by half a cent times
// its own multiplier, plus one cent for rounding the result.
func TestPublishedRatesFollowTheRegulation(t *testing.T) {
	b := shipped(t)
	rat := func(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }
	near := func(name string, got int64, want *big.Rat, from int64) {
		diff := new(big.Rat).Sub(new(big.Rat).SetInt64(got), want)
		within := new(big.Rat).Add(new(big.Rat).Quo(want, new(big.Rat).SetInt64(2*from)), rat("1"))
		if diff.Abs(diff).Cmp(within) > 0 {
			t.Errorf("%s: published %d, worked out %s", name, got, want.FloatString(2))
		}
	}
	rvu := map[string]string{"A0428": "1.00", "A0429": "1.60", "A0426": "1.20", "A0427": "1.90", "A0433": "2.75", "A0434": "3.25", "A0432": "1.75"}
	rows := 0
	for year := 2024; year <= 2027; year++ {
		for k, r := range b.tables[fmt.Sprintf("medicare_rates_%d", year)].rates {
			name := fmt.Sprintf("%d %s", year, k)
			mul := func(a *big.Rat, s string) *big.Rat { return new(big.Rat).Mul(a, rat(s)) }
			base := new(big.Rat).SetInt64(r.Base)
			if want, ground := rvu[r.HCPCS]; ground {
				if r.RVU != want {
					t.Errorf("%s: RVU %s, regulation %s", name, r.RVU, want)
				}
				gaf := new(big.Rat).Add(mul(rat(r.GPCI), "0.7"), rat("0.3"))
				full := new(big.Rat).Mul(mul(base, r.RVU), gaf)
				near(name+" urban", r.Urban, mul(full, "1.02"), r.Base)
				near(name+" rural", r.Rural, mul(full, "1.03"), r.Base)
				if r.SuperRural != 0 {
					near(name+" super rural", r.SuperRural, mul(mul(full, "1.03"), "1.226"), r.Base)
				}
			} else if r.HCPCS == "A0425" {
				near(name+" urban", r.Urban, mul(base, "1.02"), r.Base)
				near(name+" rural", r.Rural, mul(base, "1.03"), r.Base)
				near(name+" first 17", r.RuralFirst17, mul(new(big.Rat).SetInt64(r.Rural), "1.5"), r.Rural)
			} else {
				continue
			}
			rows++
		}
	}
	if rows != 4*8*8 {
		t.Errorf("checked %d rows", rows)
	}
}

// Each year's base amount is last year's raised by that year's inflation factor.
func TestInflationFactorLinksTheYears(t *testing.T) {
	b := shipped(t)
	for year := 2025; year <= 2027; year++ {
		f := param[int64](b.find("medicare.rates.inflation", Date(fmt.Sprintf("%d-06-01", year))), "tenths_percent")
		was, now := b.tables[fmt.Sprintf("medicare_rates_%d", year-1)], b.tables[fmt.Sprintf("medicare_rates_%d", year)]
		for k, r := range now.rates {
			want := cents(was.rates[k].Base).times(1000+f, 1000).whole()
			if d := r.Base - want; d < -1 || d > 1 {
				t.Errorf("%d %s: base %d, expected %d", year, k, r.Base, want)
			}
		}
	}
}

func TestNeverGuesses(t *testing.T) {
	b := shipped(t)
	full := clone(b.tests[0].Ask)
	for _, q := range []Request{
		{Question: "claim", Payer: Medicare},
		{Question: "claim", Payer: Medicare, TripDate: "2026-03-10"},
		{Question: "claim", Payer: TexasMedicaid, TripDate: "2026-10-05"},
		{Question: "claim", Payer: "aetna", AgencyID: "a1", TripDate: "2026-10-05"},
		{Question: "claim", Payer: "aetna", TripDate: "2026-10-05"},
		{Question: "nonsense", Payer: Medicare, TripDate: "2026-10-05"},
		{Question: "claim", Payer: Medicare, TripDate: "2020-01-01", Trip: full.Trip},
	} {
		if a := b.Ask(q); a.Automatic || a.Status == Answered || len(a.Why) == 0 {
			t.Errorf("%+v was answered: %s", q, a.Status)
		}
	}
	// Taking any one fact away from a complete claim must never leave a
	// different automatic answer behind.
	for _, base := range []Request{medicareClaim(), texasClaim()} {
		whole := b.Ask(base)
		if !whole.Automatic {
			t.Fatalf("the complete %s claim is not automatic: %v", base.Payer, whole.Why)
		}
		facts := plain(base).(map[string]any)["trip"].(map[string]any)
		for _, k := range sortedKeys(facts) {
			less := clone(facts)
			delete(less, k)
			raw, _ := json.Marshal(less)
			q := base
			q.Trip = Trip{}
			if err := strict(raw, &q.Trip); err != nil {
				t.Fatal(err)
			}
			if a := b.Ask(q); a.Automatic && !reflect.DeepEqual(plain(a.Result), plain(whole.Result)) {
				t.Errorf("%s without %s gave a different automatic answer: %v", base.Payer, k, a.Result)
			}
		}
	}
}

func ptr[T any](v T) *T { return &v }

func medicareClaim() Request {
	return Request{Question: "claim", Payer: Medicare, AgencyID: "agency-1", TripID: "trip-1", ClaimID: "claim-1", TripDate: "2026-03-10", Trip: Trip{
		Vehicle: "ground", EmergencyResponse: ptr(true), ALSAssessment: ptr(false), ALSIntervention: ptr(true), IVMedicationDoses: ptr(1), ALS2Procedures: &[]string{},
		SpecialtyCare: ptr(false), Origin: "S", Destination: "H", NearestAppropriate: ptr(true), HospitalInpatient: ptr(false), LoadedMiles: ptr(Miles(12340)),
		PatientsOnBoard: 1, InstitutionBased: ptr(false), CMSDataPenalty: ptr(false), PickupZip: "77002", Signature: &Signature{Signer: "patient"},
		ChargesCents: map[string]int64{"A0427": 120000, "A0425": 30000}}}
}

func texasClaim() Request {
	return Request{Question: "claim", Payer: TexasMedicaid, AgencyID: "agency-1", TripID: "trip-2", ClaimID: "claim-2", TripDate: "2026-10-05", Trip: Trip{
		Vehicle: "ground", EmergencyResponse: ptr(true), EmergencyCondition: ptr(true), ALSAssessment: ptr(false), ALSIntervention: ptr(true), IVMedicationDoses: ptr(0),
		ALS2Procedures: &[]string{}, SpecialtyCare: ptr(false), Origin: "R", Destination: "H", NearestAppropriate: ptr(true), HospitalInpatient: ptr(false),
		LoadedMiles: ptr(Miles(10000)), PatientsOnBoard: 1, QMBOnly: ptr(false), OutOfStateTrip: ptr(false), OutOfStateProvider: ptr(false), PaperClaim: ptr(false),
		ChargesCents: map[string]int64{"A0427": 120000, "A0425": 30000}}}
}

func TestWholeClaim(t *testing.T) {
	a := shipped(t).Ask(medicareClaim())
	want := map[string]any{"hcpcs": "A0427", "miles": "12.4", "modifiers": []any{"SH"}, "file_by": "2027-03-10", "allowed_cents": float64(66446)}
	if got := plain(a.Result); !reflect.DeepEqual(got, any(want)) {
		t.Errorf("got %v", got)
	}
	q := medicareClaim()
	q.Trip.HCPCS = "A0433"
	if a := shipped(t).Ask(q); a.Automatic {
		t.Error("a claim coded higher than the record supports was automatic")
	}
	q = medicareClaim()
	q.Trip.PatientDied = "before_dispatch"
	if a := shipped(t).Ask(q); a.Result["billable"] != false || a.Result["allowed_cents"] != nil {
		t.Errorf("a trip with no patient was priced: %v", a.Result)
	}
}

func TestWrongCodesAreNotPriced(t *testing.T) {
	b := shipped(t)
	for _, base := range []Request{medicareClaim(), texasClaim()} {
		base.Question = "price"
		for _, code := range []string{"A0425", "A0430", "A0422", "99285", "a0427"} {
			q := base
			q.Trip.HCPCS = code
			if a := b.Ask(q); a.Status != Refused {
				t.Errorf("%s priced %s: %v", base.Payer, code, a.Result)
			}
		}
	}
	q := medicareClaim()
	q.Trip.PickupZip = "77002-1234"
	if a := b.Ask(q); a.Result["allowed_cents"] != int64(66446) {
		t.Errorf("a nine-digit ZIP Code gave %v", a.Result)
	}
}

func TestDatesMilesAndMoney(t *testing.T) {
	for _, s := range []string{"2026-13-01", "2026-02-30", "3/10/2026", "2026-3-1", "20260310"} {
		if _, err := ParseDate(s); err == nil {
			t.Errorf("%s was accepted", s)
		}
	}
	for _, s := range []string{"", ".5", "-1", "1.", "1.2345", "1e3", "1,000", "999999", "1.2.3"} {
		if _, err := ParseMiles(s); err == nil {
			t.Errorf("%q miles was accepted", s)
		}
	}
	b := shipped(t)
	for in, want := range map[string]string{"0.05": "0.1", "12.3": "12.3", "12.301": "12.4", "99.91": "100", "99.999": "100", "100": "100", "100.001": "101"} {
		q := medicareClaim()
		m, _ := ParseMiles(in)
		q.Question, q.Trip.LoadedMiles = "mileage", &m
		if a := b.Ask(q); a.Result["units"] != want {
			t.Errorf("%s miles billed as %v, want %s", in, a.Result["units"], want)
		}
	}
	for d, want := range map[Date]Date{"2024-02-29": "2025-02-28", "2026-12-31": "2027-12-31", "2025-08-31": "2026-08-31"} {
		if got := d.addMonths(12); got != want {
			t.Errorf("%s plus a year is %s, want %s", d, got, want)
		}
	}
	if got := Date("2025-08-31").addMonths(18); got != "2027-02-28" {
		t.Errorf("18 months gave %s", got)
	}
	for c, want := range map[int64]int64{1: 1, 3: 2} { // half a cent goes up
		if got := cents(c).times(1, 2).whole(); got != want {
			t.Errorf("half of %d is %d, want %d", c, got, want)
		}
	}
}

func TestFederalHolidays(t *testing.T) {
	r := shipped(t).find("medicare.deadline.holidays", "2027-01-01")
	for d, want := range map[Date]bool{
		"2026-07-03": true, "2027-07-05": true, "2027-07-04": false, "2027-12-24": true, "2027-12-31": true, // New Year 2028 is a Saturday
		"2026-01-19": true, "2026-05-25": true, "2026-05-18": false, "2026-11-26": true, "2026-11-27": false, "2026-10-12": true, "2027-06-18": true} {
		if federalHoliday(r, d) != want {
			t.Errorf("%s: holiday should be %v", d, want)
		}
	}
}

func TestBadBooksAreRefused(t *testing.T) {
	for name, spoil := range map[string]func(*contents){
		"two versions on one day":   func(c *contents) { r := clone(c.Rules[0]); c.Rules = append(c.Rules, r) },
		"no source":                 func(c *contents) { c.Rules[0].Sources = nil },
		"no end date":               func(c *contents) { c.Rules[0].EndDate = "" },
		"no start date":             func(c *contents) { c.Rules[0].StartDate = "" },
		"ends before it starts":     func(c *contents) { c.Rules[0].EndDate = "2001-01-01" },
		"unknown rule":              func(c *contents) { c.Rules[0].RuleID = "medicare.level.made_up" },
		"missing value":             func(c *contents) { delete(c.Rules[0].Params, "codes") },
		"unverified with no reason": func(c *contents) { c.Rules[0].Status = Unverified },
		"unknown source":            func(c *contents) { c.Rules[0].Sources[0].SourceID = "blog" },
	} {
		c, sources, err := builtInContents()
		if err != nil {
			t.Fatal(err)
		}
		spoil(c)
		if _, err := build(c, sources, nil); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// ---- Contracts ----

func open(t *testing.T, get Fetcher) *Store {
	t.Helper()
	if get == nil {
		get = func(a string) ([]byte, error) { return nil, errors.New("no internet in tests") }
	}
	s, err := Open(t.TempDir(), get)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }
	return s
}

func call(t *testing.T, s *Store, action string, in any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(in)
	out, err := s.Call(action, raw)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	var v map[string]any
	json.Unmarshal(out, &v)
	return v
}

func contractEntry(change map[string]any) map[string]any {
	c := map[string]any{"agency_id": "agency-1", "payer_id": "blue-plan", "payer_name": "Made-up Blue Plan", "start_date": "2026-01-01", "end_date": "2026-12-31",
		"document": "Signed agreement, page 4", "entered_by": "Dana Test", "follows_rules_of": "medicare", "filing_days": 180,
		"rates": map[string]any{"method": "fees", "fees_cents": map[string]any{"A0427": 90000, "A0425": 1500}, "never_above_charge": true}}
	for k, v := range change {
		c[k] = v
	}
	return c
}

func TestContracts(t *testing.T) {
	s := open(t, nil)
	c := call(t, s, "contract_add", contractEntry(nil))
	q := medicareClaim()
	q.Payer, q.Question = "blue-plan", "price"
	if a := call(t, s, "ask", q); a["status"] != Refused || a["automatic"] != false {
		t.Errorf("an unconfirmed contract was used: %v", a)
	}
	if _, err := s.Call("contract_confirm", []byte(`{"contract_id":"`+c["contract_id"].(string)+`","agency_id":"agency-2","person":"Dana Test"}`)); err == nil {
		t.Error("another agency confirmed the contract")
	}
	if _, err := s.Call("contract_confirm", []byte(`{"contract_id":"`+c["contract_id"].(string)+`","agency_id":"agency-1","person":"autopilot"}`)); err == nil {
		t.Error("a program confirmed the contract")
	}
	call(t, s, "contract_confirm", map[string]any{"contract_id": c["contract_id"], "agency_id": "agency-1", "person": "Dana Test"})
	a := call(t, s, "ask", q)
	if a["status"] != Answered || a["result"].(map[string]any)["allowed_cents"] != float64(90000+18600) { // 12.4 miles at $15.00
		t.Errorf("got %v", a)
	}
	q.Question = "filing_deadline"
	if a := call(t, s, "ask", q); a["result"].(map[string]any)["due"] != "2026-09-06" {
		t.Errorf("got %v", a["result"])
	}
	q.AgencyID = "agency-2"
	if a := call(t, s, "ask", q); a["status"] != Refused {
		t.Error("one agency was answered from another's contract")
	}
	if _, err := s.Call("contract_add", mustJSON(contractEntry(nil))); err == nil {
		t.Error("an overlapping contract was accepted")
	}
	if got := call(t, s, "contracts", map[string]any{"agency_id": "agency-2"}); len(got["contracts"].([]any)) != 0 {
		t.Error("one agency can see another's contracts")
	}

	// 125 percent of Medicare: 548.77 x 1.25 = 685.96, and 115.69 x 1.25 = 144.61.
	p := call(t, s, "contract_add", contractEntry(map[string]any{"payer_id": "percent-plan", "rates": map[string]any{"method": "percent_of_medicare", "hundredths_percent": 12500, "never_above_charge": true}}))
	call(t, s, "contract_confirm", map[string]any{"contract_id": p["contract_id"], "agency_id": "agency-1", "person": "Dana Test"})
	q = medicareClaim()
	q.Payer = "percent-plan"
	if a := call(t, s, "ask", q); a["status"] != Refused || a["parts"].(map[string]any)["price"].(map[string]any)["result"].(map[string]any)["allowed_cents"] != float64(68596+14461) {
		t.Errorf("got %v", a["parts"].(map[string]any)["price"])
	}
}

func mustJSON(v any) []byte { raw, _ := json.Marshal(v); return raw }

func TestContractEntryIsChecked(t *testing.T) {
	s := open(t, nil)
	for name, change := range map[string]map[string]any{
		"no document":        {"document": " "},
		"official payer":     {"payer_id": "medicare"},
		"marks itself":       {"status": "verified"},
		"typing mistake":     {"filling_days": 90},
		"backwards dates":    {"end_date": "2025-01-01"},
		"dollars not cents":  {"rates": map[string]any{"method": "fees", "fees_cents": map[string]any{"A0427": 900.5}, "never_above_charge": true}},
		"charge rule unsaid": {"rates": map[string]any{"method": "percent_of_charge", "hundredths_percent": 8000}},
	} {
		if _, err := s.Call("contract_add", mustJSON(contractEntry(change))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ---- Watching, drafting and approving ----

// pages is a pretend internet. The sources in it are shortened copies.
type pages map[string]string

func (p pages) get(address string) ([]byte, error) {
	if text, ok := p[address]; ok {
		return []byte(text), nil
	}
	return nil, fmt.Errorf("404 %s", address)
}

const redetermination = `<P>(a) Any request for redetermination must be filed within %s calendar days from the date a party receives the notice of the initial determination.</P>
<P>(1) The date of receipt of the initial determination will be presumed to be 5 calendar days after the date of the notice, unless there is evidence to the contrary.</P>
<P>(2) %s</P>`

func ecfrPages(days, extra string) pages {
	return pages{
		"https://www.ecfr.gov/api/versioner/v1/titles.json":                                           `{"titles":[{"number":42,"up_to_date_as_of":"2026-12-28"}]}`,
		"https://www.ecfr.gov/api/versioner/v1/full/2026-12-28/title-42.xml?part=405&section=405.942": fmt.Sprintf(redetermination, days, extra),
	}
}

const sameWords = "The request is considered as filed on the date it is received by the contractor."

// accept records the pretend page as already dealt with.
func accept(t *testing.T, s *Store, id string) {
	t.Helper()
	b, err := s.Book()
	if err != nil {
		t.Fatal(err)
	}
	p, address, err := b.sources[id].read(s.get)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.save("seen/"+id+".json", snapshot(p, address, "2026-12-01")); err != nil {
		t.Fatal(err)
	}
}

func watch(t *testing.T, s *Store, id string) (WatchResult, *Draft) {
	t.Helper()
	r, err := s.Watch([]string{id})
	if err != nil {
		t.Fatal(err)
	}
	if r[0].DraftID == "" {
		return r[0], nil
	}
	d, err := s.Draft(r[0].DraftID)
	if err != nil {
		t.Fatal(err)
	}
	return r[0], d
}

func TestSourceChangeFromDraftToApproval(t *testing.T) {
	net := ecfrPages("120", sameWords)
	s := open(t, net.get)
	const src, rule = "ecfr-405.942", "medicare.deadline.redetermination"
	accept(t, s, src)
	if r, _ := watch(t, s, src); r.Status != "unchanged" {
		t.Fatalf("an unchanged page was reported as %+v", r)
	}

	for k, v := range ecfrPages("180", sameWords) {
		net[k] = v
	}
	r, d := watch(t, s, src)
	if r.Status != "changed" || len(d.Proposals) != 1 || len(d.NewText) != 1 || len(d.RemovedText) != 1 {
		t.Fatalf("got %+v %+v", r, d)
	}
	p := d.Proposals[0]
	if len(p.Changes) != 1 || p.Changes[0].Param != "days" || fmt.Sprint(p.Changes[0].To) != "180" || p.Rule.Status != Unverified || p.Rule.StartDate != "" {
		t.Fatalf("the draft is %+v, rule %+v", p, p.Rule)
	}
	if again, _ := watch(t, s, src); again.DraftID != r.DraftID {
		t.Error("the same change was drafted twice")
	}

	appeal := medicareClaim()
	appeal.Question, appeal.Trip.AppealLevel, appeal.Trip.NoticeDate = "appeal_deadline", "redetermination", "2027-05-01"
	appeal.TripDate = "2027-03-01"
	due := func() any { return call(t, s, "ask", appeal)["result"].(map[string]any)["due"] }
	if due() != "2027-09-03" {
		t.Fatalf("a draft changed the answer: %v", due())
	}

	must := func(why string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Fatalf("expected a refusal about %q, got %v", why, err)
		}
	}
	_, err := s.Approve(d.DraftID, "Dana Test", "")
	must("which claims", err)
	other := medicareClaim()
	other.ClaimID = "claim-9"
	rep, err := s.Affected(d.DraftID, []Request{appeal, other})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Claims != 2 || len(rep.Affected) != 1 || rep.Affected[0].ClaimID != "claim-1" ||
		rep.Affected[0].Before.Result["due"] != Date("2027-09-03") || rep.Affected[0].After.Result["due"] != Date("2027-11-02") {
		t.Fatalf("got %+v", rep)
	}
	_, err = s.Approve(d.DraftID, "autopilot", "")
	must("a person's name", err)
	_, err = s.Approve(d.DraftID, "Dana Test", "")
	must("still needs", err)

	// A person reads the source and finishes the draft.
	fixed := clone(p.Rule)
	fixed.StartDate, fixed.Statement = "2027-01-01", "180 calendar days from receiving the notice."
	fixed.Sources[0].Quote = "must be filed within 180 calendar days from the date"
	if _, err := s.EditDraft(d.DraftID, "Dana Test", []*Rule{fixed}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Affected(d.DraftID, []Request{appeal, other}); err != nil {
		t.Fatal(err)
	}
	_, err = s.Approve(d.DraftID, "Dana Test", "")
	must("has no test", err)
	wrong := TestCase{Name: "New appeal time", Rules: []string{rule + "@2027-01-01"}, Ask: appeal, Expect: map[string]any{"due": "2027-10-01"}}
	finish := func(tc TestCase) {
		t.Helper()
		if _, err := s.EditDraft(d.DraftID, "Dana Test", nil, []TestCase{tc}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Affected(d.DraftID, []Request{appeal, other}); err != nil {
			t.Fatal(err)
		}
	}
	finish(wrong)
	_, err = s.Approve(d.DraftID, "Dana Test", "")
	must("fails", err)
	right := wrong
	right.Expect = map[string]any{"due": "2027-11-02"}
	finish(right)
	if due() != "2027-09-03" {
		t.Fatal("the change was in force before approval")
	}
	if _, err = s.Approve(d.DraftID, "Dana Test", "Read 42 CFR 405.942"); err != nil {
		t.Fatal(err)
	}
	if due() != "2027-11-02" {
		t.Errorf("after approval the deadline is %v", due())
	}
	appeal.TripDate = "2026-12-31" // the old rule still answers for older trips
	if due() != "2027-09-03" {
		t.Errorf("an older trip now gives %v", due())
	}
	b, _ := s.Book()
	if got := b.find(rule, "2027-01-01"); got.ApprovedBy != "Dana Test" || got.DraftID != d.DraftID || got.Status != Verified {
		t.Errorf("the approval is not recorded: %+v", got)
	}
	if r, _ := watch(t, s, src); r.Status != "unchanged" {
		t.Errorf("the approved text was reported again: %+v", r)
	}
	_, err = s.Approve(d.DraftID, "Dana Test", "")
	must("already approved", err)
	log, _ := os.ReadFile(filepath.Join(s.dir, "log.jsonl"))
	if !strings.Contains(string(log), `"action":"approved"`) || !strings.Contains(string(log), "Dana Test") {
		t.Error("the log does not show who approved")
	}
	if rep := b.Check("2026-12-30"); !rep.OK {
		t.Errorf("after approval: %v", rep.Problems)
	}
}

func TestChangeThatTouchesNoRule(t *testing.T) {
	net := ecfrPages("120", sameWords)
	s := open(t, net.get)
	accept(t, s, "ecfr-405.942")
	for k, v := range ecfrPages("120", "The contractor must also send a receipt.") {
		net[k] = v
	}
	_, d := watch(t, s, "ecfr-405.942")
	if d == nil || len(d.Proposals) != 0 || len(d.ReadAgain) != 1 || len(d.NewText) != 1 {
		t.Fatalf("got %+v", d)
	}
	q := medicareClaim()
	q.Question, q.Trip.AppealLevel, q.Trip.NoticeDate = "appeal_deadline", "redetermination", "2026-05-01"
	if rep, err := s.Affected(d.DraftID, []Request{q, texasClaim()}); err != nil || len(rep.Affected) != 0 || len(rep.MayChange) != 1 {
		t.Errorf("got %+v %v", rep, err)
	}
	if _, err := s.Reject(d.DraftID, "Dana Test", ""); err == nil {
		t.Error("a rejection needs a reason")
	}
	if _, err := s.Reject(d.DraftID, "Dana Test", "No effect on deadlines"); err != nil {
		t.Fatal(err)
	}
	if r, _ := watch(t, s, "ecfr-405.942"); r.Status != "unchanged" {
		t.Errorf("a rejected change came back: %+v", r)
	}
}

func TestNewHolidayListIsDrafted(t *testing.T) {
	list := func(year string, extra string) *passage {
		text := "Only the following holidays extend the deadlines in " + year + ": Date Holiday "
		for _, d := range []string{"January 1", "January 18", "February 15", "May 31", "June 19", "July 4", "September 6", "October 11", "November 11", "November 25", "November 26", "December 24"} {
			text += d + ", " + year + " Made-up name "
		}
		return newPassage(strings.Replace(text, "November 11, "+year+" Made-up name", "November 11, "+year+" Veterans Day", 1) + extra + "*Federal holiday, but not a state holiday.")
	}
	s := open(t, nil)
	b, _ := s.Book()
	d := newDraft("source_changed", b.sources["tmppm-claims"], "x", "")
	if !s.proposeHolidays(b, list("2027", ""), d) || len(d.Proposals) != 1 {
		t.Fatalf("got %+v", d.Proposals)
	}
	p := d.Proposals[0]
	if p.Rule.StartDate != "2027-01-01" || p.Replaces != "" || len(p.Needs) != 0 || len(param[[]Date](p.Rule, "dates")) != 12 {
		t.Fatalf("got %+v", p.Rule)
	}
	if s.proposeHolidays(b, newPassage("The list is on another page."), d) {
		t.Error("a missing list was taken as read")
	}
	// With the list approved, a deadline on a 2027 holiday moves.
	if _, err := s.keepDraft(d); err != nil {
		t.Fatal(err)
	}
	q := texasClaim()
	q.TripDate = "2026-10-15" // 95 days later is Monday, January 18, 2027
	rep, err := s.Affected(d.DraftID, []Request{q})
	if err != nil || len(rep.Affected) != 1 || rep.Affected[0].After.Result["file_by"] != Date("2027-01-19") {
		t.Fatalf("%+v %v", rep, err)
	}
}

func TestWordsThatDisappear(t *testing.T) {
	net := ecfrPages("120", sameWords)
	s := open(t, net.get)
	accept(t, s, "ecfr-405.942")
	for k := range net {
		if strings.Contains(k, "405.942") {
			net[k] = "<P>" + strings.Repeat("This section is reserved and says something else entirely now. ", 5) + "</P>"
		}
	}
	_, d := watch(t, s, "ecfr-405.942")
	if d == nil || len(d.Proposals) != 1 || !has(d.Proposals[0].Needs, "params") {
		t.Fatalf("got %+v", d)
	}
	rep, err := s.Affected(d.DraftID, []Request{func() Request {
		q := medicareClaim()
		q.Question, q.Trip.AppealLevel, q.Trip.NoticeDate = "appeal_deadline", "redetermination", "2026-05-01"
		return q
	}()})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Affected) != 1 || rep.Affected[0].After.Status != Refused {
		t.Errorf("with the value unknown the claim should be refused: %+v", rep)
	}
	if r, _ := s.Watch([]string{"ecfr-424.44"}); r[0].Status != "problem" {
		t.Errorf("a page that cannot be read was reported as %+v", r[0])
	}
}

func zipped(name, text string) string {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, _ := w.Create(name)
	f.Write([]byte(text))
	w.Close()
	return buf.String()
}

func TestNewRateFile(t *testing.T) {
	b := shipped(t)
	file := func(year string, raise int64) string {
		var sb strings.Builder
		sb.WriteString("CONTRACTOR/CARRIER,LOCALITY,HCPCS,RVU,GPCI,BASE RATE,URBAN BASE RATE / URBAN MILEAGE,RURAL BASE RATE / RURAL MILEAGE,RURAL BASE RATE / LOWEST QUARTILE,RURAL GROUND MILES 1-17*\n")
		money := func(c int64) string {
			if c == 0 {
				return "n/a"
			}
			return `"` + show(c+raise) + `"`
		}
		for _, r := range b.tables["medicare_rates_"+year].rates {
			fmt.Fprintf(&sb, "04412,%s,%s,%s,%s,%s,%s,%s,%s,%s\n", r.Locality[5:], r.HCPCS, r.RVU, r.GPCI, show(r.Base), money(r.Urban), money(r.Rural), money(r.SuperRural), money(r.RuralFirst17))
		}
		return zipped("508_PUF.csv", sb.String())
	}
	const page = "https://www.cms.gov/medicare/payment/fee-schedules/ambulance/ambulance-fee-schedule-public-use-files"
	net := pages{page: `<a href="/files/zip/cy-2027-file.zip">CY 2027 File</a> <a href="/files/zip/cy-2023-file.zip">old</a>`, "https://www.cms.gov/files/zip/cy-2027-file.zip": file("2027", 0)}
	s := open(t, net.get)
	if r, _ := watch(t, s, "cms-fee-files"); r.Status != "unchanged" {
		t.Fatalf("got %+v", r)
	}
	net[page] += `<a href="/files/zip/cy-2028-file.zip">CY 2028 File</a>`
	net["https://www.cms.gov/files/zip/cy-2028-file.zip"] = file("2027", 100)
	_, d := watch(t, s, "cms-fee-files")
	if d == nil || len(d.Proposals) != 1 || d.Proposals[0].Rule.StartDate != "2028-01-01" || d.Proposals[0].Rule.EndDate != "2028-12-31" || len(d.Tables) != 1 {
		t.Fatalf("got %+v", d)
	}

	// A corrected file for a year already in force shows the claim's new amount.
	net[page] = `<a href="/files/zip/cy-2026-file.zip">CY 2026 File</a>`
	net["https://www.cms.gov/files/zip/cy-2026-file.zip"] = file("2026", 100)
	_, d = watch(t, s, "cms-fee-files")
	if d == nil || d.Proposals[0].Replaces != "medicare.rates.fee_schedule@2026-01-01" {
		t.Fatalf("got %+v", d)
	}
	rep, err := s.Affected(d.DraftID, []Request{medicareClaim(), texasClaim()})
	if err != nil {
		t.Fatal(err)
	}
	// The base rises $1.00. Mileage rises 12.4 x $1.00.
	if len(rep.Affected) != 1 || *rep.Affected[0].DifferenceCents != 100+1240 || !reflect.DeepEqual(rep.Affected[0].DifferentParts, []string{"price"}) {
		t.Fatalf("got %+v", rep.Affected)
	}
}

func TestZipFile(t *testing.T) {
	b := shipped(t)
	file := func(quarter string, change map[string]string) string {
		var sb strings.Builder
		for z, r := range b.tables["medicare_zips_2027"].zips {
			mark := map[string]string{"urban": " ", "rural": "R", "super_rural": "B"}[r.Area]
			if c, ok := change[z]; ok {
				mark = c
			}
			fmt.Fprintf(&sb, "TX%s%s%sZ9%s  0 A%52s%s\r\n", z, r.Locality, mark, mark, "", quarter)
		}
		return zipped("ZIP5_TEST.txt", sb.String())
	}
	const page = "https://www.cms.gov/medicare/payment/fee-schedules/ambulance"
	const link = "https://www.cms.gov/files/zip/zip-code-carrier-locality-file-updated.zip"
	net := pages{page: `<a href="/files/zip/zip-code-carrier-locality-file-updated.zip">x</a>`, link: file("20271", nil)}
	s := open(t, net.get)
	if r, _ := watch(t, s, "cms-zip-files"); r.Status != "unchanged" {
		t.Fatalf("got %+v", r)
	}
	net[link] = file("20272", map[string]string{"77002": "R"})
	_, d := watch(t, s, "cms-zip-files")
	if d == nil || d.Proposals[0].Rule.StartDate != "2027-04-01" || len(d.Proposals[0].Changes) != 1 || d.Proposals[0].Changes[0].Param != "77002" {
		t.Fatalf("got %+v", d)
	}
}

func TestTexasFeeText(t *testing.T) {
	row := func(code, fee, from string) string {
		return "9 SERVICES " + code + " 0 999 Years 0.00 $0.0000 " + fee + " " + from + " 0.00 " + fee + " 0.00 $0.0000 " + fee + " " + from + " "
	}
	text := ""
	for code, fee := range param[map[string]int64](shipped(t).find("texas_medicaid.rates.transport", "2026-10-01"), "fees_cents") {
		text += row(code, show(fee), "9/1/2026")
	}
	for _, code := range []string{"A0382", "A0398", "A0420", "A0422"} {
		text += row(code, "$18.69", "9/1/2018")
	}
	fees, err := parseTexasFees(newPassage(text))
	if err != nil || fees["A0427"] != (texasFee{43326, "2026-09-01"}) || fees["A0431"].Cents != 374423 {
		t.Fatalf("%v %v", fees, err)
	}
	s := open(t, nil)
	b, _ := s.Book()
	d := newDraft("source_changed", b.sources["tmhp-fees"], "x", "")
	if err := s.proposeTexasFees(b, newPassage(strings.Replace(text, "$433.26 9/1/2026 0.00 $433.26", "$450.00 1/1/2027 0.00 $450.00", 1)), d); err != nil {
		t.Fatal(err)
	}
	if len(d.Proposals) != 1 || d.Proposals[0].Rule.StartDate != "2027-01-01" || len(d.Proposals[0].Changes) != 1 {
		t.Fatalf("got %+v", d.Proposals)
	}
}

func TestReviewComesDue(t *testing.T) {
	s := open(t, nil)
	s.now = func() time.Time { return time.Date(2027, 2, 20, 12, 0, 0, 0, time.UTC) }
	b, _ := s.Book()
	list := s.reviewDrafts(b)
	if len(list) != 1 || !strings.Contains(list[0].Title, TexasMedicaid) {
		t.Fatalf("got %d drafts", len(list))
	}
	d := list[0]
	if _, err := s.keepDraft(d); err != nil {
		t.Fatal(err)
	}
	q := texasClaim()
	q.TripDate = "2027-04-05"
	if a := b.Ask(q); a.Status != Refused {
		t.Fatalf("a rule past its review date was used: %v", a.Status)
	}
	rep, err := s.Affected(d.DraftID, []Request{q})
	if err != nil || len(rep.Affected) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := s.Approve(d.DraftID, "Dana Test", "Read the February 2027 manual"); err != nil {
		t.Fatal(err)
	}
	b, _ = s.Book()
	if a := b.Ask(q); !a.Automatic {
		t.Errorf("after the review: %v", a.Why)
	}
}

func TestSpliceNeverOverlaps(t *testing.T) {
	r := func(a, b Date) *Rule { return &Rule{RuleID: "x", StartDate: a, EndDate: b} }
	for _, add := range []*Rule{r("2026-03-01", "2026-04-30"), r("2025-01-01", "2026-02-01"), r("2026-06-01", "2028-01-01"), r("2025-01-01", "2028-01-01"), r("2026-01-01", "2026-12-31")} {
		list, _ := splice([]*Rule{r("2026-01-01", "2026-06-30"), r("2026-07-01", "2026-12-31")}, add)
		for d := Date("2026-01-01"); d <= "2026-12-31"; d = d.AddDays(1) {
			n, mine := 0, false
			for _, v := range list {
				if v.covers(d) {
					n, mine = n+1, v == add
				}
			}
			if n != 1 || add.covers(d) != mine {
				t.Fatalf("adding %s to %s: %d versions on %s", add.StartDate, add.EndDate, n, d)
			}
		}
	}
}

func TestOnlyOfficialSitesAreRead(t *testing.T) {
	for _, a := range []string{"http://www.cms.gov/x", "https://example.com/", "https://www.cms.gov.example.com/", "file:///etc/passwd"} {
		if _, err := HTTPFetch(a); err == nil || !strings.Contains(err.Error(), "official") {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestInputMistakesAreRefused(t *testing.T) {
	s := open(t, nil)
	for _, in := range []string{`{"question":"level","trip_dat":"2026-01-01"}`, `{"trip_date":"1/2/2026"}`, `{"trip":{"loaded_miles":"far"}}`, `{} {}`, `[`} {
		if _, err := s.Call("ask", []byte(in)); err == nil {
			t.Errorf("%s was accepted", in)
		}
	}
	for _, id := range []string{"../approved", "draft-../../x", ""} {
		if _, err := s.Draft(id); err == nil {
			t.Errorf("draft_id %q was accepted", id)
		}
	}
}

// The README's inputs must work as printed.
func TestReadmeExamples(t *testing.T) {
	raw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	s := open(t, nil)
	ran := 0
	for _, block := range strings.Split(string(raw), "```json")[1:] {
		head, body, _ := strings.Cut(block, "\n")
		body, _, _ = strings.Cut(body, "```")
		if !json.Valid([]byte(body)) {
			t.Errorf("not valid JSON: %.80s", body)
		}
		if head = strings.TrimSpace(head); head == "" {
			continue
		}
		out, err := s.Call(head, []byte(body))
		if err != nil {
			t.Errorf("%s: %v", head, err)
		}
		if head == "ask" && !strings.Contains(string(out), `"allowed_cents": 66446`) {
			t.Error("the ask example no longer gives the printed answer")
		}
		ran++
	}
	if ran != 3 {
		t.Errorf("ran %d examples", ran)
	}
}

// TestLive reads the real official sites. Run it with RULEBOOK_LIVE=1.
func TestLive(t *testing.T) {
	if os.Getenv("RULEBOOK_LIVE") == "" {
		t.Skip("set RULEBOOK_LIVE=1 to read the official sites")
	}
	s := open(t, HTTPFetch)
	r, err := s.Watch(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range r {
		t.Logf("%-26s %-10s %s", x.SourceID, x.Status, x.Detail)
		if x.Status == "problem" {
			t.Errorf("%s could not be read: %s", x.SourceID, x.Detail)
		}
	}
}
