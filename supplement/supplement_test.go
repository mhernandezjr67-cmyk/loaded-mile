package supplement_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	. "loadedmile/supplement"
	"loadedmile/supplement/sample"
)

func ptr(v int64) *int64 { return &v }

func make_(t *testing.T, b *Book) *Report {
	t.Helper()
	r, err := Make(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func get(t *testing.T, l []Amount, key string) int64 {
	t.Helper()
	for _, a := range l {
		if a.Key == key {
			return a.Cents
		}
	}
	t.Fatalf("no line %s", key)
	return 0
}

func has(r *Report, about, check string) *Finding {
	for i := range r.Findings {
		if r.Findings[i].About == about && r.Findings[i].Check == check {
			return &r.Findings[i]
		}
	}
	return nil
}

// small is a clean book whose answer can be worked out on paper.
func small() *Book {
	person := Person{Name: "Dana Example", Trained: []int{2025}, Employee: true}
	trip := func(id, payer string, cents int64) Trip {
		return Trip{TripID: id, RunNumber: "R" + id, PatientRef: "P" + id, ServiceDate: "2026-03-01", Payer: payer, Lines: []Line{{"A0429", "Base", cents}}}
	}
	free := trip("T1", SelfPay, 200000)
	free.Coverage = &Coverage{"2026-03-03", "none"}
	free.Payments = []Payment{{"2026-05-01", 5000, "patient"}}
	free.Charity = &Charity{PolicyID: "CC", ApprovedOn: "2026-04-01", ApprovedBy: "Dana Example", Cents: 200000, WrittenOffOn: "2026-04-05", Document: "a.pdf"}
	return &Book{MadeUp: true, AsOf: "2026-12-30", Agency: Agency{"PIN", "Pinewater", true, true, "2019-11-01"}, Period: Period{"2025-10-01", "2026-09-30"},
		Policies: []Policy{{"CC", "2024-01-01", "", "policy.pdf"}},
		Trips:    []Trip{free, trip("T2", Medicare, 500000), trip("T3", MedicaidMCO, 300000)},
		Staff:    []Staff{{StaffID: "E1", Title: "Paramedic", CostCenter: "EMS", Role: "paramedic", AmbulanceShare: ptr(10000), WagesCents: 400000, BenefitsCents: 60000, RetireCents: 40000, TaxCents: 30600, Document: "p"}},
		Costs:    []Cost{{CostID: "X1", What: "Oxygen", Kind: "medical_supplies", CostCenter: "EMS", Cents: 69400, AmbulanceShare: ptr(10000), Document: "l"}},
		Direct:   &Direct{"cad", 50, 100, "patient contact", "Dana Example", "cad.csv"}, Indirect: Indirect{Method: "actual"},
		Rates: Rates{FMAPBps: ptr(6000), FMAPSource: "test"}, Preparer: person, Certifier: person}
}

func TestByHand(t *testing.T) {
	// Costs 5,306.00 + 694.00 = 6,000.00. Half is direct care: 3,000.00. Charges are 10,000.00, so the ratio is 0.3.
	// Free care 2,000.00 x 0.3 = 600.00, less 50.00 paid = 550.00. The federal share at 60% is 330.00.
	r := make_(t, small())
	for key, want := range map[string]int64{"charity_cost": 60000, "payments": -5000, "net_cost": 55000, "federal": 33000} {
		if got := get(t, r.Results, key); got != want {
			t.Errorf("%s is %d, by hand %d", key, got, want)
		}
	}
	if r.Ratio != "0.300000" || get(t, r.Charges, "total_billed") != 1000000 || get(t, r.Costs, "total_allowable") != 600000 {
		t.Errorf("ratio %s, billed %d, costs %d", r.Ratio, get(t, r.Charges, "total_billed"), get(t, r.Costs, "total_allowable"))
	}
	if r.Status != "ready_for_review" || len(r.Findings) != 0 {
		t.Errorf("a clean report is %s: %s %+v", r.Status, r.StatusText, r.Findings)
	}
}

func TestDepreciationByHand(t *testing.T) {
	b := small()
	b.Assets = []Asset{
		// 73,000 less 0 over 5 years of 1,826 days, 365 of them this year.
		{AssetID: "A1", What: "Monitors", Kind: "equipment", CostCents: 7300000, LifeYears: 5, InService: "2024-10-01", AmbulanceShare: ptr(10000), Document: "d"},
		// A building of 300,000 keeps 30,000. 270,000 over 30 years, 40% of it ours.
		{AssetID: "A2", What: "Station", Kind: "building", CostCents: 30000000, LifeYears: 20, InService: "2020-10-01", AmbulanceShare: ptr(4000), ShareFrom: "floor plan", Document: "d"},
		// Worn out years ago.
		{AssetID: "A3", What: "Old ambulance", Kind: "ambulance", CostCents: 9000000, LifeYears: 7, InService: "2010-10-01", AmbulanceShare: ptr(10000), Document: "d"},
		// Half paid by a federal grant, sold after 92 days of the year.
		{AssetID: "A4", What: "Ambulance", Kind: "ambulance", CostCents: 20000000, FederalCents: 10000000, LifeYears: 7, InService: "2023-10-01", Removed: "2025-12-31", AmbulanceShare: ptr(10000), Document: "d"},
	}
	r := make_(t, b)
	a1 := int64((7300000*365 + 913) / 1826)
	a2 := int64((27000000*365 + 10957/2) / 10957)
	a4 := int64((10000000*92 + 2557/2) / 2557)
	if got, want := get(t, r.Costs, "depreciation"), a1+(a2*4000+5000)/10000+a4; got != want {
		t.Errorf("depreciation %d, by hand %d", got, want)
	}
	if has(r, "A2", "life_too_short") == nil || has(r, "A2", "salvage_too_low") == nil {
		t.Error("the building's life and salvage value were not corrected")
	}
}

func TestEveryPlantedMistakeIsCaught(t *testing.T) {
	for seed := uint64(1); seed <= 12; seed++ {
		b, key := sample.Make(seed, 3000)
		r := make_(t, b)
		for id, check := range key.Planted {
			if has(r, id, check) == nil {
				t.Errorf("seed %d: %s should say %s", seed, id, check)
			}
		}
		for _, f := range r.Findings { // and nothing is said about clean items
			if key.Planted[f.About] == "" {
				t.Errorf("seed %d: %s is clean and got %s", seed, f.About, f.Check)
			}
		}
		if got := get(t, r.Charges, "uninsured_charity"); got != key.Charity || len(r.Charity) != key.Free {
			t.Errorf("seed %d: %d cents of free care on %d trips, the key says %d on %d", seed, got, len(r.Charity), key.Charity, key.Free)
		}
		if got := get(t, r.Charges, "charity_payments"); got != key.Paid {
			t.Errorf("seed %d: payments %d, the key says %d", seed, got, key.Paid)
		}
		if got := get(t, r.Charges, "total_billed"); got != key.Billed {
			t.Errorf("seed %d: billed %d, the key says %d", seed, got, key.Billed)
		}
	}
}

// settlement is the state sending back exactly what was filed.
func settlement(r *Report) *Settlement {
	s := &Settlement{MadeUp: true, Lines: map[string]int64{}}
	for _, l := range [][]Amount{r.Charges, r.Costs, r.Results} {
		for _, a := range l {
			s.Lines[a.Key] = a.Cents
		}
	}
	return s
}

func TestTheSlipTheAuditFound(t *testing.T) {
	// The state meant to add $1,920 and typed $4,137,592 where $41,137,592 belonged.
	b := small()
	b.Trips = append(b.Trips, Trip{TripID: "T9", ServiceDate: "2026-02-02", Payer: OtherPayer, Lines: []Line{{"A0427", "All other insurance", 4113567200}}})
	b.Costs[0].Cents = 2000000000 // a big city's costs
	r := make_(t, b)
	s := settlement(r)
	if c, err := Compare(b, s); err != nil || !c.Same {
		t.Fatalf("the same numbers are not the same: %+v %v", c, err)
	}
	s.Lines[OtherPayer] = 413759200
	s.Lines["total_billed"] += 413759200 - 4113567200
	c, err := Compare(b, s)
	if err != nil {
		t.Fatal(err)
	}
	if c.Same || !strings.Contains(c.Words, "Do not sign") || len(c.Differences) == 0 {
		t.Fatalf("%+v", c)
	}
	found := false
	for _, d := range c.Differences {
		if d.Key == OtherPayer {
			found = strings.Contains(d.Slip, "digit seems to be missing") && d.Effect > 0
		}
	}
	if !found || c.NetTheirs <= c.NetOurs {
		t.Errorf("the slip is not named: %+v", c.Differences)
	}
	for _, x := range []struct {
		theirs int64
		word   string
	}{{4131567200, "swapped"}, {41135672000, "added"}, {41135672, "decimal"}, {4113567300, ""}, {5113567200, ""}} {
		s = settlement(r)
		s.Lines[OtherPayer] = x.theirs
		c, _ = Compare(b, s)
		for _, d := range c.Differences {
			if d.Key == OtherPayer && (x.word == "" && d.Slip != "" || !strings.Contains(d.Slip, x.word)) {
				t.Errorf("%d: it says %q, want %q", x.theirs, d.Slip, x.word)
			}
		}
	}
	// A total that was left alone after a line changed is caught too.
	s = settlement(r)
	s.Lines["staff"] += 100000
	if c, _ = Compare(b, s); len(c.Arithmetic) == 0 {
		t.Error("a total that does not add up went unseen")
	}
	delete(s.Lines, "staff")
	if c, _ = Compare(b, s); c.Same || len(c.NotSent) != 1 {
		t.Errorf("a line that was not sent is not mentioned: %+v", c)
	}
	s.Lines["nonsense"] = 1
	if _, err = Compare(b, s); err == nil {
		t.Error("an unknown line was accepted")
	}
}

func TestDetailAddsUpToTheReport(t *testing.T) {
	b, _ := sample.Make(3, 3000)
	b.Trips[0].Lines[0].Description = "=1+1"
	r := make_(t, b)
	var buf bytes.Buffer
	if err := WriteDetail(&buf, b, r); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	sum := func(col int) (v int64) {
		for _, x := range rows[1:] {
			n, err := strconv.ParseInt(strings.Replace(x[col], ".", "", 1), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			v += n
		}
		return
	}
	if sum(9) != get(t, r.Charges, "uninsured_charity") || sum(10) != get(t, r.Charges, "charity_payments") {
		t.Errorf("the sheet says %d and %d", sum(9), sum(10))
	}
	for _, x := range rows[1:] {
		if x[11] < b.Period.From || x[11] > b.Period.To {
			t.Errorf("write-off date %s is outside the year", x[11])
		}
		for _, cell := range x {
			if cell != "" && strings.ContainsRune("=+@", rune(cell[0])) {
				t.Errorf("a spreadsheet would run %q", cell)
			}
		}
	}
}

func TestAPersonAnswers(t *testing.T) {
	b := small()
	b.Staff = append(b.Staff, Staff{StaffID: "E2", Title: "Hazmat Medic", CostCenter: "Hazmat", Role: "paramedic", AmbulanceShare: ptr(10000), WagesCents: 100000, Document: "p"})
	before := make_(t, b)
	if before.Status != "not_ready" || get(t, before.Costs, "staff") != 530600 {
		t.Fatalf("hazmat pay counted without an answer: %s %d", before.Status, get(t, before.Costs, "staff"))
	}
	b.Answers = []Answer{{About: "E2", Check: "not_patient_care", Accept: false, Why: "Hazmat team only", By: "Dana Example", On: "2026-12-30"}}
	r := make_(t, b)
	if r.Status != "ready_for_review" || get(t, r.Costs, "staff") != 530600 {
		t.Errorf("answered no: %s %d", r.Status, get(t, r.Costs, "staff"))
	}
	b.Answers = append(b.Answers, Answer{About: "E2", Check: "not_patient_care", Accept: true, Why: "Rides the ambulance full time", By: "Dana Example", On: "2026-12-30"})
	r = make_(t, b)
	if get(t, r.Costs, "staff") != 630600 || !strings.Contains(r.Markdown(), "Rides the ambulance full time") {
		t.Errorf("answered yes, last answer counts: %d", get(t, r.Costs, "staff"))
	}
	// No answer can let in what the rule keeps out.
	b = small()
	b.Trips[0].Coverage.Result = "active"
	b.Answers = []Answer{{About: "T1", Check: "insurance_found", Accept: true, Why: "please", By: "Dana Example", On: "2026-12-30"}}
	if r = make_(t, b); len(r.Charity) != 0 {
		t.Error("an insured patient was counted as uninsured because someone said yes")
	}
	b.Answers[0].By = " "
	if _, err := Make(b); err == nil {
		t.Error("an answer without a name was accepted")
	}
}

func TestWhatMustBeThere(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Book)
		status string
		words  string
	}{
		"private company":        {func(b *Book) { b.Agency.OwnEmployees = false }, "not_eligible", "private company"},
		"not approved yet":       {func(b *Book) { b.Agency.EligibleFrom = "" }, "not_eligible", "has not approved"},
		"approved mid-year":      {func(b *Book) { b.Agency.EligibleFrom = "2026-01-01" }, "not_ready", "Report from that day"},
		"no direct share":        {func(b *Book) { b.Direct = nil }, "not_ready", "direct medical care"},
		"no federal share":       {func(b *Book) { b.Rates.FMAPBps = nil }, "not_ready", "does not guess"},
		"untrained preparer":     {func(b *Book) { b.Preparer.Trained = []int{2023} }, "not_ready", "Training for Dana Example"},
		"billing company signs":  {func(b *Book) { b.Certifier.Employee = false }, "not_ready", "cannot certify"},
		"no policy copy":         {func(b *Book) { b.Policies[0].Document = "" }, "not_ready", "charity care policy"},
		"indirect rate, no mail": {func(b *Book) { b.Indirect = Indirect{Method: "approved_rate", RateBps: 1200} }, "not_ready", "approval letter"},
		"flat rate over 10%":     {func(b *Book) { b.Indirect = Indirect{Method: "de_minimis", RateBps: 1500, Document: "x"} }, "not_ready", "above 10%"},
	} {
		b := small()
		c.change(b)
		r := make_(t, b)
		if r.Status != c.status || !strings.Contains(r.Markdown(), c.words) {
			t.Errorf("%s: %s, %s", name, r.Status, r.StatusText)
		}
	}
}

func TestAnIndirectRateIsNotCountedTwice(t *testing.T) {
	b := small()
	b.Staff = append(b.Staff, Staff{StaffID: "E2", Title: "Billing Clerk", CostCenter: "Office", Role: "billing", AmbulanceShare: ptr(10000), WagesCents: 100000, Document: "p"})
	actual := get(t, make_(t, b).Costs, "total_allowable")
	b.Indirect = Indirect{Method: "approved_rate", RateBps: 1000, Document: "letter"}
	r := make_(t, b)
	if actual != 700000 || get(t, r.Costs, "indirect_rate") != 60000 || get(t, r.Costs, "total_allowable") != 660000 {
		t.Errorf("actual %d, rate %d, total %d", actual, get(t, r.Costs, "indirect_rate"), get(t, r.Costs, "total_allowable"))
	}
}

func TestDates(t *testing.T) {
	want := map[string][]string{
		"2026-09-30": {"2027-03-29", "2027-03-30", "2027-03-31"},
		"2028-09-30": {"2029-03-29", "2029-04-01", "2029-04-02"}, // March 31, 2029 is a Saturday
		"2027-09-30": {"2028-03-28", "2028-03-30", "2028-03-31"}, // a leap year
	}
	for end, l := range want {
		for i, d := range Deadlines(end) {
			if d.Date != l[i] {
				t.Errorf("%s: %s, want %s", end, d.Date, l[i])
			}
		}
	}
}

func TestFreeCareNobodyAskedAbout(t *testing.T) {
	b := small()
	b.Trips = append(b.Trips, Trip{TripID: "T4", ServiceDate: "2026-05-05", Payer: SelfPay, Lines: []Line{{"A0429", "Base", 100000}}, Coverage: &Coverage{"2026-05-06", "none"}},
		Trip{TripID: "T5", ServiceDate: "2026-05-05", Payer: SelfPay, Lines: []Line{{"A0429", "Base", 100000}}})
	r := make_(t, b)
	if r.Screen.Trips != 1 || r.Screen.TripIDs[0] != "T4" || r.Screen.NoCheckTrips != 1 || len(r.Charity) != 1 {
		t.Errorf("%+v", r.Screen)
	}
	if !strings.Contains(r.Markdown(), "Do not write anything off without one") {
		t.Error("it must not suggest writing off without an application")
	}
}

func TestMoreFreeCareNeverHurtsAndOrderDoesNotMatter(t *testing.T) {
	b, _ := sample.Make(5, 1500)
	r := make_(t, b)
	one, _ := json.Marshal([]any{r.Charges, r.Costs, r.Results, r.Ratio})
	c := *b
	c.Trips, c.Staff, c.Assets = append([]Trip{}, b.Trips...), append([]Staff{}, b.Staff...), append([]Asset{}, b.Assets...)
	rnd := rand.New(rand.NewPCG(1, 1))
	rnd.Shuffle(len(c.Staff), func(i, j int) { c.Staff[i], c.Staff[j] = c.Staff[j], c.Staff[i] })
	rnd.Shuffle(len(c.Assets), func(i, j int) { c.Assets[i], c.Assets[j] = c.Assets[j], c.Assets[i] })
	x := make_(t, &c)
	two, _ := json.Marshal([]any{x.Charges, x.Costs, x.Results, x.Ratio})
	if !bytes.Equal(one, two) {
		t.Error("the order of staff or assets changed the result")
	}
	if get(t, r.Results, "net_cost") < 0 || get(t, r.Results, "federal") > get(t, r.Results, "net_cost") {
		t.Error("the result makes no sense")
	}
}

func TestInputIsChecked(t *testing.T) {
	for name, change := range map[string]func(*Book){
		"real data":        func(b *Book) { b.MadeUp = false },
		"bad date":         func(b *Book) { b.Trips[0].ServiceDate = "3/1/2026" },
		"wrong year end":   func(b *Book) { b.Period.To = "2026-12-31" },
		"too long":         func(b *Book) { b.Period.From = "2025-09-30" },
		"same ID twice":    func(b *Book) { b.Trips[1].TripID = "T1" },
		"unknown payer":    func(b *Book) { b.Trips[1].Payer = "blue" },
		"negative charge":  func(b *Book) { b.Trips[1].Lines[0].ChargeCents = -1 },
		"share over 100%":  func(b *Book) { b.Staff[0].AmbulanceShare = ptr(10001) },
		"minutes over all": func(b *Book) { b.Direct.DirectMinutes = 101 },
		"answer to nobody": func(b *Book) {
			b.Answers = []Answer{{About: "E99", Check: "x", Why: "y", By: "z", On: "2026-12-30"}}
		},
	} {
		b := small()
		change(b)
		if _, err := Make(b); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSourcesAndReadme(t *testing.T) {
	b, _ := sample.Make(1, 3000)
	for _, f := range make_(t, b).Findings {
		if Sources[f.Source] == "" || f.What == "" || f.Do == "" {
			t.Errorf("%s has no source, words or advice", f.Check)
		}
	}
	raw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	code, err := os.ReadFile("checks.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?:no|c\.add)\((?:[a-z]+\.[A-Za-z]+, )?"([a-z_]+)", (?:Out|Ask|Paper|Note)`).FindAllStringSubmatch(string(code), -1) {
		if !strings.Contains(string(raw), "`"+m[1]+"`") {
			t.Errorf("the README does not list the check %s", m[1])
		}
	}
	for _, f := range []string{"input.json", "settlement.json"} {
		if _, err := os.Stat(filepath.Join("examples", f)); err != nil {
			t.Error(err)
		}
	}
	if x, err := ReadFile("examples/input.json"); err != nil {
		t.Error(err)
	} else {
		make_(t, x)
	}
}
