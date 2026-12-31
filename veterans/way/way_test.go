package way

import (
	"strings"
	"testing"
	"time"
)

func num(n int) *int { return &n }

func when(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// ride is an emergency on March 10, 2026 to an ordinary hospital.
func ride() *Trip {
	return &Trip{AgencyID: "BAY", TripID: "T1", PatientID: "P1", LastName: "Quintero", FirstName: "Inez", BirthDate: "1950-03-14", Sex: "F", Veteran: "yes", VANumber: "1012345678V123456",
		PickedUpAt: "2026-03-10T22:30:00-05:00", From: Place{Kind: "home", Street: "10 Quail Ave", City: "Elmer", State: "TX", ZIP: "77001"}, To: Place{Name: "Bayshore", Kind: "hospital", NPI: "1234567893", Street: "1 Bay Rd", City: "Elmer", State: "TX", ZIP: "77002"},
		Emergency: true, Reason: "Chest pain", RequestedBy: "Her daughter", WhyNotVA: "VA is 48 miles away", Report: true, ChargeCents: 120_000, MedicareCents: 60_000}
}

func by(ws []Way, n string) Way {
	for _, w := range ws {
		if w.Way == n {
			return w
		}
	}
	return Way{}
}

func codes(a Answer) string {
	var s []string
	for _, t := range a.Tasks {
		s = append(s, t.Code)
	}
	return strings.Join(s, " ")
}

const soon = "2026-03-11T09:00:00-05:00"

func TestLastDays(t *testing.T) {
	r, now := ride(), when(soon)
	for _, x := range []struct {
		what, way, want string
		change          func(*Trip, *Veteran, *Stay)
	}{
		{"the travel benefit", Travel, "2026-04-09", nil},
		{"two years", Service, "2028-03-10", nil},
		{"an award of service connection after the trip", Service, "2028-09-01", func(_ *Trip, v *Veteran, _ *Stay) { v.AwardOn = "2026-09-01" }},
		{"an award before the trip changes nothing", Service, "2028-03-10", func(_ *Trip, v *Veteran, _ *Stay) { v.AwardOn = "2020-09-01" }},
		{"90 days from the trip while nobody knows more", Other, "2026-06-08", nil},
		{"90 days from the hospital", Other, "2026-06-18", func(_ *Trip, _ *Veteran, s *Stay) { s.LeftOn = "2026-03-20" }},
		{"a death in the hospital", Other, "2026-06-13", func(t *Trip, _ *Veteran, _ *Stay) { t.DiedOn = "2026-03-15" }},
		{"a death at home later counts from the hospital", Other, "2026-06-18", func(t *Trip, _ *Veteran, s *Stay) { t.DiedOn, s.LeftOn = "2026-05-01", "2026-03-20" }},
		{"the last try with somebody else", Other, "2026-10-29", func(_ *Trip, _ *Veteran, s *Stay) { s.LeftOn, s.OthersDone = "2026-03-20", "2026-07-31" }},
		{"a crisis", Crisis, "2026-09-06", nil},
	} {
		c, v, s := *r, Veteran{}, Stay{}
		if x.change != nil {
			x.change(&c, &v, &s)
		}
		if got := by(Ways(&c, &v, &s, nil, now), x.way).LastDay; got != x.want {
			t.Errorf("%s: %s, want %s", x.what, got, x.want)
		}
	}
	if got := years("2028-02-29", 2); got != "2030-02-28" {
		t.Error(got)
	}
	if got := monthsBack("2026-03-31", 1); got != "2026-02-28" {
		t.Error(got)
	}
	r.PickedUpAt = "2026-03-10T23:59:00-05:00" // March 11 in London, March 10 here
	if r.Day() != "2026-03-10" {
		t.Error(r.Day())
	}
}

func TestWhichWay(t *testing.T) {
	now := when("2026-03-20T09:00:00-05:00")
	for _, x := range []struct {
		what   string
		change func(*Trip, *Veteran, *Stay)
		want   map[string]string
		first  string
	}{
		{"nothing is known", func(*Trip, *Veteran, *Stay) {}, map[string]string{Approved: "no", Crisis: "no", Travel: "open", Service: "open", Other: "open"}, "va"},
		{"rated 70 percent, and VA approved the hospital", func(_ *Trip, v *Veteran, s *Stay) { v.Rating, s.VADecision = num(70), "approved" }, map[string]string{Travel: "fits", Service: "open", Other: "open"}, "va"},
		{"rated 70 percent, and nobody told VA in time, for something else", func(_ *Trip, v *Veteran, s *Stay) {
			v.Rating, v.Permanent, s.ServiceConnected, s.HospitalTold = num(70), "no", "no", "no"
		}, map[string]string{Travel: "no", Service: "no", Other: "open"}, "va"},
		{"nobody knows whether the hospital told VA", func(_ *Trip, v *Veteran, s *Stay) { v.Rating, s.ServiceConnected = num(70), "no" }, map[string]string{Travel: "open", Service: "open"}, "va"},
		{"the hospital told VA in time", func(_ *Trip, v *Veteran, s *Stay) {
			v.Rating, s.ServiceConnected, s.HospitalTold = num(70), "no", "yes"
		}, map[string]string{Travel: "open"}, "va"},
		{"rated 10 percent and no income test", func(_ *Trip, v *Veteran, s *Stay) {
			v.Rating, v.Pension, v.LowIncome, s.ServiceConnected, s.VADecision = num(10), "no", "no", "no", "approved"
		}, map[string]string{Travel: "no", Service: "no", Other: "open"}, "va"},
		{"service-connected", func(_ *Trip, _ *Veteran, s *Stay) { s.ServiceConnected, s.VADecision = "yes", "service" }, map[string]string{Travel: "fits", Service: "fits", Other: "no"}, "va"},
		{"totally and permanently disabled, for something else", func(_ *Trip, v *Veteran, s *Stay) { v.Permanent, s.ServiceConnected = "yes", "no" }, map[string]string{Service: "fits"}, "va"},
		{"an ordinary emergency VA pays", func(_ *Trip, v *Veteran, s *Stay) {
			v.Enrolled, v.SeenOn, v.Rating, s.ServiceConnected, s.VADecision = "yes", "2025-06-01", num(0), "no", "other"
		}, map[string]string{Travel: "no", Service: "no", Other: "fits"}, "va"},
		{"not seen for 25 months", func(_ *Trip, v *Veteran, _ *Stay) { v.Enrolled, v.SeenOn = "yes", "2024-02-10" }, map[string]string{Other: "no"}, "va"},
		{"seen 24 months ago to the day", func(_ *Trip, v *Veteran, s *Stay) { v.Enrolled, v.SeenOn, s.VADecision = "yes", "2024-03-10", "other" }, map[string]string{Other: "fits"}, "va"},
		{"not enrolled", func(_ *Trip, v *Veteran, _ *Stay) { v.Enrolled = "no" }, map[string]string{Other: "no", Service: "open"}, "va"},
		{"not enrolled, in a crisis", func(_ *Trip, v *Veteran, s *Stay) { v.Enrolled, s.Crisis = "no", "yes" }, map[string]string{Crisis: "fits"}, "va"},
		{"Medicare paid, not service-connected", func(c *Trip, v *Veteran, s *Stay) {
			c.Payers, v.Rating, v.Pension, v.LowIncome, s.ServiceConnected = []Payer{{Name: "Medicare", Kind: "medicare", State: "paid", PaidCents: 48_000}}, num(0), "no", "no", "no"
		}, map[string]string{Travel: "no", Service: "no", Other: "no"}, ""},
		{"Medicare is asked, not service-connected", func(c *Trip, v *Veteran, s *Stay) {
			c.Payers, v.Rating, v.Pension, v.LowIncome, s.ServiceConnected = []Payer{{Name: "Medicare", Kind: "medicare", State: "open"}}, num(0), "no", "no", "no"
		}, map[string]string{Other: "open"}, "others"},
		{"Medicare is asked, nothing is known", func(c *Trip, _ *Veteran, _ *Stay) {
			c.Payers = []Payer{{Name: "Medicare", Kind: "medicare", State: "open"}}
		}, map[string]string{Other: "open"}, "ask"},
		{"Medicare is asked, service-connected", func(c *Trip, _ *Veteran, s *Stay) {
			c.Payers, s.ServiceConnected = []Payer{{Name: "Medicare", Kind: "medicare", State: "open"}}, "yes"
		}, map[string]string{Service: "fits"}, "va"},
		{"a plan refused because we were late", func(c *Trip, v *Veteran, s *Stay) {
			c.Payers, v.Enrolled, v.SeenOn, s.VADecision = []Payer{{Name: "Plan", Kind: "plan", State: "refused", RefusedWhy: "our_mistake"}}, "yes", "2026-01-01", "other"
		}, map[string]string{Other: "no"}, "ask-or-va"},
		{"a plan does not cover ambulances", func(c *Trip, v *Veteran, s *Stay) {
			c.Payers, v.Enrolled, v.SeenOn, s.OthersPaid = []Payer{{Name: "Plan", Kind: "plan", State: "refused", RefusedWhy: "not_covered"}}, "yes", "2026-01-01", "yes"
		}, map[string]string{Other: "fits"}, "va"},
		{"a car crash", func(c *Trip, v *Veteran, s *Stay) {
			c.Injury, v.Enrolled, v.SeenOn, s.VADecision = "auto", "yes", "2026-01-01", "other"
		}, map[string]string{Other: "open"}, "va"},
		{"no emergency, no approval", func(c *Trip, _ *Veteran, _ *Stay) { c.Emergency = false }, map[string]string{Approved: "no", Travel: "no", Service: "no", Other: "no"}, ""},
		{"approved before", func(c *Trip, _ *Veteran, _ *Stay) {
			c.Emergency, c.Approval = false, &Approval{"VA1", "2026-03-01", "2026-03-31"}
		}, map[string]string{Approved: "fits"}, "va"},
		{"approved for another month", func(c *Trip, _ *Veteran, _ *Stay) {
			c.Emergency, c.Approval = false, &Approval{"VA1", "2026-04-01", "2026-04-30"}
		}, map[string]string{Approved: "no"}, ""},
		{"to VA itself, with a pension", func(c *Trip, v *Veteran, _ *Stay) { c.To.Kind, v.Pension = "va", "yes" }, map[string]string{Travel: "fits", Service: "no", Other: "no"}, "va"},
		{"died on the way", func(c *Trip, v *Veteran, _ *Stay) { c.DiedOn, v.Enrolled, v.SeenOn = "2026-03-10", "yes", "2026-01-01" }, map[string]string{Other: "fits"}, "va"},
	} {
		c, v, s := *ride(), Veteran{}, Stay{}
		x.change(&c, &v, &s)
		if err := first(c.Check(), v.Check(), s.Check()); err != nil {
			t.Fatal(x.what, err)
		}
		a := Look(&c, &v, &s, nil, now)
		for w, want := range x.want {
			if got := by(a.Ways, w); got.Verdict != want {
				t.Errorf("%s: %s is %q, want %q: %v", x.what, w, got.Verdict, want, got.Why)
			}
		}
		if x.first != "ask-or-va" && a.Order.First != x.first {
			t.Errorf("%s: first is %q, want %q (%s)", x.what, a.Order.First, x.first, a.Order.Why)
		}
	}
}

func TestSeventyTwoHours(t *testing.T) {
	v := &Veteran{Rating: num(40)}
	look := func(now string, s Stay, es ...Event) Answer { return Look(ride(), v, &s, es, when(now)) }
	a := look(soon, Stay{})
	if a.Tasks[0].Code != "ask_hospital" || a.Tasks[0].By != "2026-03-12T22:30:00-05:00" {
		t.Errorf("first: %+v", a.Tasks[0])
	}
	a = look(soon, Stay{HospitalTold: "no"})
	if a.Tasks[0].Code != "tell_va" || a.Tasks[0].By != "2026-03-13T22:30:00-05:00" {
		t.Errorf("the hospital did not: %+v", a.Tasks[0])
	}
	if a = look("2026-03-13T08:00:00-05:00", Stay{}); a.Tasks[0].Code != "tell_va" || a.Tasks[0].Late {
		t.Errorf("the last day: %+v", a.Tasks[0])
	}
	if a = look("2026-03-14T08:00:00-05:00", Stay{}); strings.Contains(codes(a), "tell_va") || !strings.Contains(codes(a), "find_out") {
		t.Errorf("after 72 hours: %s %v", codes(a), a.Notes)
	}
	in := Event{Kind: "told", On: "2026-03-13T22:29:00-05:00"}
	out := Event{Kind: "told", On: "2026-03-13T22:31:00-05:00"}
	later := "2026-03-20T08:00:00-05:00"
	if w := by(look(later, Stay{ServiceConnected: "no"}, in).Ways, Travel); w.Verdict != "open" {
		t.Errorf("told one minute before the end: %+v", w)
	}
	if w := by(look(later, Stay{ServiceConnected: "no"}, out).Ways, Travel); w.Verdict != "no" {
		t.Errorf("told one minute after the end: %+v", w)
	}
	// The same moment written in another zone is the same moment.
	in.On = "2026-03-14T03:29:00Z"
	if w := by(look(later, Stay{ServiceConnected: "no"}, in).Ways, Travel); w.Verdict != "open" {
		t.Errorf("told in time, written in another zone: %+v", w)
	}
	r := ride()
	r.To.Kind = "va"
	if a := Look(r, v, &Stay{}, nil, when(soon)); strings.Contains(codes(a), "tell") || strings.Contains(codes(a), "hospital") {
		t.Errorf("VA has the patient itself: %s", codes(a))
	}
}

func TestStory(t *testing.T) {
	r, v := ride(), &Veteran{Enrolled: "yes", SeenOn: "2025-12-01", Rating: num(0), Pension: "no", LowIncome: "no"}
	s := &Stay{ServiceConnected: "no", HospitalTold: "yes", LeftOn: "2026-03-12", VADecision: "other"}
	var es []Event
	look := func(now string) Answer { return Look(r, v, s, es, when(now+"T09:00:00-05:00")) }
	a := look("2026-03-20")
	if a.Stage != "open" || codes(a) != "send_claim" || a.By != "2026-06-10" || a.Bill.May != "no" || a.Expect != 42_000 {
		t.Fatalf("before the claim: %s %s %s %+v %d", a.Stage, codes(a), a.By, a.Bill, a.Expect)
	}
	es = append(es, Event{Kind: "claim", On: "2026-03-21", Cents: 120_000})
	if a = look("2026-03-25"); a.Stage != "wait" || len(a.Tasks) > 0 || a.Bill.May != "no" {
		t.Fatalf("after the claim: %+v", a)
	}
	if a = look("2026-05-05"); codes(a) != "chase" {
		t.Fatalf("VA is silent for 45 days: %s", codes(a))
	}
	es = append(es, Event{Kind: "asked", On: "2026-05-06", Text: "the trip report."})
	if a = look("2026-05-07"); codes(a) != "answer_va" || a.By != "2026-06-05" {
		t.Fatalf("VA asked: %s %s", codes(a), a.By)
	}
	es = append(es, Event{Kind: "answered", On: "2026-05-08"}, Event{Kind: "refused", On: "2026-06-20", Why: "no_hospital", Way: Other})
	if a = look("2026-06-21"); a.Stage != "refused" || codes(a) != "review" || a.By != "2027-06-20" || a.Bill.May != "no" {
		t.Fatalf("refused: %s %s %s %+v", a.Stage, codes(a), a.By, a.Bill)
	}
	es = append(es, Event{Kind: "review", On: "2026-07-01", Review: "higher"})
	if a = look("2026-07-02"); a.Stage != "review" || a.Bill.May != "no" {
		t.Fatalf("in review: %+v", a)
	}
	again := append(es[:len(es):len(es)], Event{Kind: "refused", On: "2026-08-01", Why: "other", Way: Other})
	if a := Look(r, v, s, again, when("2026-08-02T09:00:00-05:00")); strings.Contains(a.Tasks[0].Text, "20-0996") {
		t.Errorf("a second higher-level review is offered: %s", a.Tasks[0].Text)
	}
	es = append(es, Event{Kind: "paid", On: "2026-08-20", Cents: 42_000, Way: Other})
	if a = look("2026-08-21"); a.Stage != "paid" || a.Bill.May != "never" || len(a.Tasks) > 0 || len(a.Notes) != 1 {
		t.Fatalf("paid: %+v", a)
	}
	low := append(es[:len(es)-1:len(es)-1], Event{Kind: "paid", On: "2026-08-20", Cents: 30_000, Way: Other})
	if a := Look(r, v, s, low, when("2026-08-21T09:00:00-05:00")); codes(a) != "paid_low" {
		t.Errorf("a low payment is not seen: %s", codes(a))
	}
	back := append(es[:len(es):len(es)], Event{Kind: "refunded", On: "2026-09-19"})
	if a := Look(r, v, s, back, when("2026-10-01T09:00:00-05:00")); a.Bill.May != "yes" {
		t.Errorf("sent back on the 30th day: %+v", a.Bill)
	}
	back[len(back)-1].On = "2026-09-20"
	if a := Look(r, v, s, back, when("2026-10-01T09:00:00-05:00")); a.Bill.May != "never" {
		t.Errorf("sent back on the 31st day: %+v", a.Bill)
	}
}

func TestNobodyIsBilledTooEarly(t *testing.T) {
	r := ride()
	r.Veteran, r.VANumber = "", ""
	if a := Look(r, &Veteran{}, &Stay{}, nil, when(soon)); a.Stage != "find" || codes(a) != "ask_veteran" || a.Bill.May != "no" {
		t.Errorf("no insurance, nobody asked: %+v", a)
	}
	if a := Look(r, &Veteran{}, &Stay{}, nil, when("2028-03-11T09:00:00-05:00")); a.Stage != "unasked" || len(a.Tasks) > 0 {
		t.Errorf("a trip of two years ago still asks: %+v", a)
	}
	r.Payers = []Payer{{Name: "Medicare", Kind: "medicare", State: "open"}}
	if a := Look(r, &Veteran{}, &Stay{}, nil, when(soon)); a.Stage != "unasked" || a.Bill.May != "yes" {
		t.Errorf("Medicare pays: %+v", a)
	}
	if a := Look(r, &Veteran{Veteran: "no"}, &Stay{}, nil, when(soon)); a.Stage != "none" || a.Order.First != "" {
		t.Errorf("no veteran: %+v", a)
	}
	r = ride()
	late := Look(r, &Veteran{Rating: num(0), Pension: "no", LowIncome: "no", Enrolled: "yes", SeenOn: "2026-01-01"}, &Stay{ServiceConnected: "no", VADecision: "other"}, nil, when("2026-08-01T09:00:00-05:00"))
	if late.Bill.May != "ask" || codes(late) != "decide_late" {
		t.Errorf("we were late, and the veteran would be billed: %+v", late)
	}
	stop := []Event{{Kind: "stop", On: "2026-08-02", Why: "Written off, we were late"}}
	if a := Look(r, &Veteran{}, &Stay{}, stop, when("2026-08-03T09:00:00-05:00")); a.Stage != "finished" || a.Bill.May != "no" {
		t.Errorf("closed: %+v", a)
	}
}

func TestPapers(t *testing.T) {
	r := ride()
	if s := Statement(r); !strings.Contains(s, "Who asked for the ambulance: Her daughter\n") || strings.Contains(s, "NOT KNOWN") {
		t.Error(s)
	}
	r.RequestedBy, r.VANumber = "", ""
	if s := Statement(r); !strings.Contains(s, "[NOT KNOWN: fill in]") {
		t.Error(s)
	}
	if n := Notice(r, &Veteran{}); !strings.Contains(n, "last 4 digits") || !strings.Contains(n, "2026-03-10 22:30") {
		t.Error(n)
	}
	for _, bad := range []func(*Trip){func(t *Trip) { t.PickedUpAt = "2026-03-10" }, func(t *Trip) { t.VANumber = "123-45-6789" }, func(t *Trip) { t.LastName = "" }, func(t *Trip) { t.To.Kind = "moon" }, func(t *Trip) { t.ChargeCents = -1 }, func(t *Trip) { t.DiedOn = "2026-03-09" }} {
		r := ride()
		bad(r)
		if r.Check() == nil {
			t.Errorf("taken: %+v", r)
		}
	}
	r = ride()
	r.Veteran, r.VANumber, r.Payers = "", "", []Payer{{Name: "VA", Kind: "va", State: "open"}}
	if err := r.Check(); err != nil {
		t.Error(err)
	}
	if Is(r, &Veteran{}) != "yes" || len(r.Payers) != 0 {
		t.Errorf("a payer VA is not understood: %+v", r)
	}
}
