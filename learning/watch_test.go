package learning_test

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	. "loadedmile/learning"
	"loadedmile/learning/sample"
)

func shifted(t *testing.T, seed uint64, kind, day string) *Book {
	t.Helper()
	b, _ := book(t, seed, 9000)
	b = sample.Shift(b, kind, "medicare", day, seed)
	if err := b.Prepare(); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAPayerThatChangesIsNoticed(t *testing.T) {
	b, _ := book(t, 3, 9000)
	if l := WatchPayers(b.At("2026-08-09"), "").Changes; len(l) != 0 {
		t.Errorf("before anything changed it says %q", l[0].What)
	}
	for _, day := range []string{"2026-09-20", b.AsOf} { // soon after, and four months later
		l := WatchPayers(b.At(day), "").Changes
		if len(l) != 1 || l[0].PayerID != "gulfstar" || l[0].Kind != MoreDenials || l[0].Reason != "document" {
			t.Fatalf("on %s it found %+v", day, l)
		}
		if off := Days("2026-08-10", l[0].Since); off < -14 || off > 14 {
			t.Errorf("on %s it says the change began %s. It began 2026-08-10", day, l[0].Since)
		}
		if !strings.Contains(l[0].Do, "Attach the run report") {
			t.Errorf("no advice: %q", l[0].Do)
		}
	}
	for kind, want := range map[string]string{"slow": SlowAnswers, "short": PaysShort} {
		l := WatchPayers(shifted(t, 3, kind, "2026-06-01").At("2026-07-15"), "").Changes
		if len(l) != 1 || l[0].PayerID != "medicare" || l[0].Kind != want {
			t.Errorf("%s: found %+v", kind, l)
		}
	}
}

// steady has one payer that pays on day 30, or denies every twentieth claim on day 15. mess changes a claim before it is sent.
func steady(perDay func(day int) int, mess func(day int, c *Claim) (denied string)) *Book {
	b := &Book{MadeUp: true, AsOf: "2026-12-18", Agencies: []Agency{{"A", "Agency A"}}, Payers: []Payer{{"pay", "Payer", "commercial", 365, 120}}}
	const days = 300
	n := 0
	for d := 0; d < days; d++ {
		on := AddDays(b.AsOf, d-days+1)
		for i := 0; i < perDay(d); i++ {
			n++
			id, cents := fmt.Sprintf("%05d", n), int64(50000)
			b.Trips = append(b.Trips, Trip{TripID: "T" + id, AgencyID: "A", ServiceDate: on, PayerID: "pay", BaseCode: "A0429", Origin: "R", Destination: "H", CrewID: "c", ChartDoneOn: p(on), ExpectedAllowedCents: &cents})
			c := Claim{ClaimID: "C" + id, TripID: "T" + id, AgencyID: "A", PayerID: "pay", CreatedOn: on, SentOn: p(on), ChargeCents: 100000, ExpectedAllowedCents: &cents, Facts: clean}
			code := mess(d, &c)
			if code == "" && n%20 == 0 {
				code = "CO-16"
			}
			b.Claims = append(b.Claims, c)
			if code != "" && AddDays(on, 15) <= b.AsOf {
				b.Denials = append(b.Denials, Denial{DenialID: "N" + id, ClaimID: c.ClaimID, TripID: c.TripID, AgencyID: "A", DeniedOn: AddDays(on, 15), ReasonCode: code, AmountCents: 100000})
			} else if code == "" && AddDays(on, 30) <= b.AsOf {
				b.Payments = append(b.Payments, Payment{PaymentID: "P" + id, ClaimID: c.ClaimID, TripID: c.TripID, AgencyID: "A", PaidOn: AddDays(on, 30), AllowedCents: cents, PaidCents: 40000, PatientCents: 10000})
			}
		}
	}
	if err := b.Prepare(); err != nil {
		panic(err)
	}
	return b
}

func nothing(int, *Claim) string { return "" }

func TestABusyMonthIsNotAPayerChange(t *testing.T) {
	// Denials come back before payments, so a burst of new claims shows denials first. That must not look like a new rule.
	b := steady(func(d int) int {
		if d >= 270 {
			return 40
		}
		return 8
	}, nothing)
	for _, day := range []string{"2026-12-05", "2026-12-10", "2026-12-18"} {
		if l := WatchPayers(b.At(day), "").Changes; len(l) != 0 {
			t.Errorf("%s: %s", day, l[0].What)
		}
	}
}

func TestOurOwnMissingPapersAreNotBlamedOnThePayer(t *testing.T) {
	b := steady(func(int) int { return 8 }, func(d int, c *Claim) string {
		if d >= 240 && c.ClaimID[len(c.ClaimID)-1]%3 == 0 { // we start sending claims without the number
			c.Facts.Authorization = "missing"
			return "CO-197"
		}
		return ""
	})
	for _, c := range WatchPayers(b, "").Changes {
		if c.Reason == "authorization" {
			t.Errorf("%s", c.What)
		}
	}
}

func TestForecastByHand(t *testing.T) {
	// Eight claims a day, one in twenty denied and never paid, $400 on day 30: every coming day brings 7.6 x $400.
	f := ForecastCash(steady(func(int) int { return 8 }, nothing), "A")
	if want := 28 * 7.6 * 40000; math.Abs(float64(f.TotalCents)/want-1) > 0.02 {
		t.Errorf("forecast %d cents, by hand %.0f", f.TotalCents, want)
	}
	if f.NewCents != 0 { // nothing sent from tomorrow on can pay within 28 days
		t.Errorf("%d cents are said to come from claims not sent yet", f.NewCents)
	}
	if f.PastMiss == nil || *f.PastMiss > 0.02 || f.LowCents > f.TotalCents || f.HighCents < f.TotalCents {
		t.Errorf("%+v", f)
	}
	sum := int64(0)
	for _, w := range f.Weeks {
		sum += w.Cents
	}
	if d := sum - f.TotalCents; d < -4 || d > 4 {
		t.Errorf("the weeks add up to %d and the total says %d", sum, f.TotalCents)
	}
	few, _ := book(t, 1, 80)
	if f := ForecastCash(few, ""); len(f.Weeks) != 0 || f.TotalCents != 0 || !strings.Contains(f.Note, "too few") {
		t.Errorf("a forecast from almost nothing: %+v", f)
	}
}

func TestForecastBeatsRepeatingLastMonth(t *testing.T) {
	var ours, simple float64
	for s := uint64(21); s <= 24; s++ {
		b, _ := book(t, s, 9000)
		for _, d := range []string{"2026-08-28", "2026-10-09", "2026-11-20"} {
			sum := func(from, to string) (v float64) {
				for _, x := range b.Payments {
					if x.PaidOn > from && x.PaidOn <= to {
						v += float64(x.PaidCents)
					}
				}
				return
			}
			real := sum(d, AddDays(d, 28))
			ours += math.Abs(float64(ForecastCash(b.At(d), "").TotalCents)/real-1) / 12
			simple += math.Abs(sum(AddDays(d, -28), d)/real-1) / 12
		}
	}
	t.Logf("off by %.1f%%, repeating last month %.1f%%", ours*100, simple*100)
	if ours > 0.05 || ours >= simple {
		t.Errorf("off by %.3f, and repeating last month is off by %.3f", ours, simple)
	}
}

func TestWatchAndForecastUseOneAgencyOnly(t *testing.T) {
	b, _ := book(t, 5, 6000)
	say := func(b *Book) string {
		raw, _ := json.Marshal([]any{WatchPayers(b, "BAY"), ForecastCash(b, "BAY")})
		return string(raw)
	}
	c := *b
	c.Payments, c.Denials = nil, nil
	for _, x := range b.Payments {
		if x.AgencyID != "BAY" {
			x.PaidCents, x.PaidOn = x.PaidCents/3, b.AsOf
		}
		c.Payments = append(c.Payments, x)
	}
	for _, x := range b.Denials {
		if x.AgencyID != "BAY" {
			x.ReasonCode = "CO-252"
		}
		c.Denials = append(c.Denials, x)
	}
	before := say(b)
	if err := c.Prepare(); err != nil {
		t.Fatal(err)
	}
	if say(&c) != before {
		t.Error("another agency's answers changed what Bayline sees")
	}
}

func TestEstimatesNeverUseAnotherAgencysPrices(t *testing.T) {
	b, _ := book(t, 5, 6000)
	amounts := func(b *Book) string {
		s := ""
		for _, i := range FindLost(b).Agencies[0].Items {
			s += fmt.Sprintln(i.TripID, i.AmountCents, i.Estimated)
		}
		return s
	}
	c := *b
	c.Payments = nil
	for _, x := range b.Payments {
		if x.AgencyID != b.Agencies[0].AgencyID {
			x.AllowedCents *= 3
		}
		c.Payments = append(c.Payments, x)
	}
	before := amounts(b)
	if !strings.Contains(before, "true") {
		t.Fatal("no estimate to check")
	}
	if err := c.Prepare(); err != nil {
		t.Fatal(err)
	}
	if amounts(&c) != before {
		t.Error("another agency's prices changed this agency's estimates")
	}
}

func TestDenialsAreOrderedByWhatComesBack(t *testing.T) {
	b, _ := book(t, 6, 9000)
	shares := map[string]float64{}
	for _, a := range FindLost(b).Agencies {
		for _, i := range a.Items {
			if (i.Share != nil) != (i.Kind == UnworkedDenials) {
				t.Fatalf("%s has a share: %v", i.Kind, i.Share)
			}
			if i.Share == nil {
				continue
			}
			if *i.Share < 0 || *i.Share > 1 {
				t.Errorf("share %.2f", *i.Share)
			}
			shares[i.TripID] = *i.Share
		}
	}
	if len(shares) < 20 {
		t.Fatalf("only %d denials to order", len(shares))
	}
	briefs := DailyBriefs(b, FindLost(b), nil, &RuleBook{})
	AddForecasts(b, briefs)
	for _, x := range briefs {
		last := math.Inf(1)
		for _, j := range x.Tasks {
			if j.Kind == "deadline" {
				continue
			}
			v := float64(j.AmountCents)
			if s, ok := shares[j.TripID]; ok {
				v *= s
			}
			if v > last+1 {
				t.Errorf("%s: trip %s is out of order", x.AgencyID, j.TripID)
			}
			last = v
		}
		page := x.Markdown()
		if !strings.Contains(page, "## Money on the way") {
			t.Errorf("no forecast in the brief for %s", x.AgencyID)
		}
		for _, word := range []string{"write off", "write it off", "give up", "not worth"} {
			if strings.Contains(strings.ToLower(page), word) {
				t.Errorf("the brief says %q", word)
			}
		}
	}
	// With no worked denials behind it, it says nothing rather than guess.
	for _, a := range FindLost(b.At("2026-02-20")).Agencies {
		for _, i := range a.Items {
			if i.Share != nil {
				t.Errorf("a share of %.2f from almost no history", *i.Share)
			}
		}
	}
}
