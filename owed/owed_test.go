package owed

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

const today = "2026-12-30"

func rates(t *testing.T) *Table {
	t.Helper()
	x, err := ReadTable(bytes.NewReader(SampleRates))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func samples(t *testing.T) []Case {
	t.Helper()
	b, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var q Request
	if err := strict(b, &q); err != nil {
		t.Fatal(err)
	}
	return q.Cases
}

func codes(r *Result) string {
	var s []string
	for _, a := range r.Ask {
		s = append(s, a.Code)
	}
	return strings.Join(s, " ")
}

func TestOutOfNetwork(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		name   string
		change func(*Case)
		result string
		short  int64
		ask    string
	}{
		{"published rate", nil, "owed", 92420, ""},
		{"older rate for an older trip", func(c *Case) {
			c.ServiceDate, c.ReceivedDate, c.PaidDate = "2025-12-31", "2026-01-05", "2026-01-20"
		}, "owed", 150000 + 21000 - 82000, ""},
		{"charge is lower", func(c *Case) { c.Lines[0].BilledCents = 100000 }, "owed", 100000 + 21420 - 82000, ""},
		{"paid right", func(c *Case) { c.Lines[0].AllowedCents, c.Lines[1].AllowedCents = 153000, 21420 }, "nothing_owed", 0, ""},
		{"right in total, other split", func(c *Case) { c.Lines[0].AllowedCents, c.Lines[1].AllowedCents = 154000, 20420 }, "nothing_owed", 0, ""},
		{"one cent short", func(c *Case) { c.Lines[0].AllowedCents, c.Lines[1].AllowedCents = 153000, 21419 }, "owed", 1, ""},
		{"no published rate, no Medicare price", func(c *Case) { c.PickupZIP = "79999" }, "person", 0, "medicare_cents medicare_cents"},
		{"325 percent of Medicare", func(c *Case) {
			c.PickupZIP = "79999"
			c.Lines[0].MedicareCents, c.Lines[1].MedicareCents = 50001, 9000 // 162503.25 and 29250
		}, "owed", 162503 + 29250 - 82000, ""},
		{"two places, ours is named", func(c *Case) { c.PickupZIP = "77002" }, "owed", 92420, ""},
		{"two places, nobody named", func(c *Case) { c.PickupZIP, c.NPI = "77002", "" }, "person", 0, "two_places"},
		{"two places, a person says which", func(c *Case) { c.PickupZIP, c.NPI, c.PickupPlace = "77002", "", "City of Harbor Point" }, "owed", 92420, ""},
		{"a place that is not there", func(c *Case) { c.PickupPlace = "Harbor Point" }, "person", 0, "pickup_place"},
		{"other price for people who live there", func(c *Case) { c.PickupZIP = "77003" }, "person", 0, "resident"},
		{"lives there and pays nothing", func(c *Case) { c.PickupZIP, c.Resident = "77003", &yes; c.Lines[1].AllowedCents = 26250 }, "nothing_owed", 0, ""},
		{"does not live there", func(c *Case) { c.PickupZIP, c.Resident = "77003", &no }, "owed", 180000 + 26250 - 82000, ""},
		{"a ZIP code only on the newer list", func(c *Case) { c.PickupZIP = "77004" }, "owed", 92420, ""},
		{"a ZIP code not yet on the older list", func(c *Case) {
			c.PickupZIP, c.ServiceDate, c.ReceivedDate, c.PaidDate = "77004", "2025-12-31", "2026-01-05", "2026-01-20"
		}, "person", 0, "medicare_cents medicare_cents"},
		{"prices a person looked up", func(c *Case) {
			a, b := int64(160000), int64(0)
			c.PickupZIP, c.Lines[0].LocalCents, c.Lines[1].LocalCents = "79999", &a, &b
		}, "owed", 160000 - 82000, ""},
		{"two places, a stranger", func(c *Case) { c.PickupZIP, c.NPI = "77002", "1000000099" }, "person", 0, "two_places"},
		{"one place, a stranger", func(c *Case) { c.NPI = "1000000099" }, "owed", 92420, ""},
		{"code not published", func(c *Case) { c.Lines[0].HCPCS = "A0433" }, "person", 0, "code_not_published"},
		{"not an emergency", func(c *Case) { c.Emergency = &no }, "person", 0, "emergency"},
		{"emergency not recorded", func(c *Case) { c.Emergency = nil }, "person", 0, "emergency"},
		{"federal plan", func(c *Case) { c.PlanKind = "self_funded" }, "law_does_not_apply", 0, ""},
		{"other state's plan", func(c *Case) { c.PlanKind = "other_state" }, "law_does_not_apply", 0, ""},
		{"picked up elsewhere", func(c *Case) { c.PickupState = "LA" }, "law_does_not_apply", 0, ""},
		{"before the law", func(c *Case) { c.ServiceDate = "2023-12-31" }, "law_does_not_apply", 0, ""},
		{"first day of the law and of the rates", func(c *Case) {
			c.ServiceDate, c.ReceivedDate, c.PaidDate = "2024-01-01", "2024-01-05", "2024-01-20"
		}, "owed", 150000 + 21000 - 82000, ""},
		{"contract not known", func(c *Case) { c.Network = "unknown" }, "person", 0, "network"},
		{"denied", func(c *Case) {
			c.Denied, c.PaidDate = true, ""
			for i := range c.Lines {
				c.Lines[i].AllowedCents, c.Lines[i].PaidCents, c.Lines[i].PatientCents = 0, 0, 0
			}
		}, "denied", 0, ""},
		{"rest came later", func(c *Case) { c.BalancePaid = "2026-12-01" }, "nothing_owed", 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := samples(t)[0]
			if c.change != nil {
				c.change(&x)
			}
			r, err := rates(t).Judge(x, today)
			if err != nil {
				t.Fatal(err)
			}
			if r.Result != c.result || r.ShortCents != c.short || codes(r) != c.ask {
				t.Errorf("got %s %d [%s], want %s %d [%s]", r.Result, r.ShortCents, codes(r), c.result, c.short, c.ask)
			}
			if r.Penalty != nil {
				t.Error("there is no penalty outside the network")
			}
			if owed := r.Result == "owed"; owed != r.NeedsApproval || owed != strings.HasPrefix(r.Demand, "DRAFT") {
				t.Errorf("approval %v, letter %q", r.NeedsApproval, r.Demand)
			}
		})
	}
}

func TestDates(t *testing.T) {
	unpaid := samples(t)[0]
	unpaid.PaidDate = ""
	for i := range unpaid.Lines {
		unpaid.Lines[i].AllowedCents, unpaid.Lines[i].PaidCents, unpaid.Lines[i].PatientCents = 0, 0, 0
	}
	paper := unpaid
	paper.SentAs = "paper"
	lost := unpaid
	lost.ReceivedDate = ""
	for _, c := range []struct {
		c      Case
		on     string
		result string
		late   int
	}{
		{unpaid, "2026-10-10", "waiting", 0},
		{unpaid, "2026-10-11", "owed", 1},
		{paper, "2026-10-25", "waiting", 0},
		{paper, "2026-10-26", "owed", 1},
		{lost, today, "waiting", 0},
	} {
		r, err := rates(t).Judge(c.c, c.on)
		if err != nil || r.Result != c.result || r.DaysLate != c.late {
			t.Errorf("%s on %s: %+v %v, want %s, %d late", c.c.SentAs, c.on, r, err, c.result, c.late)
		}
	}
	// The end of the law, and rates newer than our list.
	x := samples(t)[0]
	x.ServiceDate, x.ReceivedDate, x.PaidDate = "2027-08-31", "2027-09-05", "2027-09-20"
	r, _ := rates(t).Judge(x, "2027-10-01")
	if r.Result != "owed" || !strings.Contains(strings.Join(r.Why, " "), "newer rate") {
		t.Errorf("last day of the law: %+v", r)
	}
	x.PickupZIP = "79999"
	if r, _ = rates(t).Judge(x, "2027-10-01"); codes(r) != "published_rate" {
		t.Errorf("list too old: %+v", r)
	}
	// Until a person has looked the prices up.
	y, price := x, int64(100000)
	y.Lines = append([]Line{}, x.Lines...)
	y.Lines[0].LocalCents, y.Lines[1].LocalCents = &price, &price
	if r, _ = rates(t).Judge(y, "2027-10-01"); r.Result != "owed" {
		t.Errorf("looked up: %+v", r)
	}
	x.ServiceDate = "2027-09-01"
	if r, _ = rates(t).Judge(x, "2027-10-01"); codes(r) != "law_expired" {
		t.Errorf("law gone: %+v", r)
	}
}

// Charge 1000.00, contract 400.00, due 2026-09-04.
func TestPenalty(t *testing.T) {
	for _, c := range []struct {
		name             string
		paid, on         string
		allowed, patient int64
		balance          string
		cents, interest  int64
		parts, notice    string
		growing          bool
	}{
		{"in time", "2026-09-04", today, 40000, 0, "", 0, 0, "", "", false},
		{"one day late", "2026-09-05", today, 40000, 0, "", 30000, 0, "paid_late", "", false},
		{"45 days late", "2026-10-19", today, 40000, 0, "", 30000, 0, "paid_late", "", false},
		{"46 days late", "2026-10-20", today, 40000, 0, "", 60000, 0, "paid_late", "", false},
		{"90 days late", "2026-12-03", today, 40000, 0, "", 60000, 0, "paid_late", "", false},
		{"91 days late", "2026-12-04", today, 40000, 0, "", 60000, 2693, "paid_late", "", false}, // 60000*.18*91/365
		{"the patient's quarter does not count", "2026-09-05", today, 40000, 10000, "", 22500, 0, "paid_late", "", false},
		{"half paid in time, half open", "2026-09-04", "2026-09-05", 20000, 0, "", 15000, 0, "short", "2027-06-01", true},
		{"half paid in time, rest 46 days late", "2026-09-04", today, 20000, 0, "2026-10-20", 30000, 0, "short", "", false},
		{"both late", "2026-09-05", "2026-10-20", 20000, 0, "", 15000 + 30000, 0, "paid_late short", "", true},
	} {
		x := samples(t)[1]
		x.PaidDate, x.BalancePaid = c.paid, c.balance
		x.Lines[0].AllowedCents, x.Lines[0].PatientCents, x.Lines[0].PaidCents = c.allowed, c.patient, c.allowed-c.patient
		r, err := rates(t).Judge(x, c.on)
		if err != nil {
			t.Fatal(c.name, err)
		}
		p := r.Penalty
		if p == nil {
			p = &Penalty{}
		}
		var parts []string
		for _, x := range p.Parts {
			parts = append(parts, x.What)
		}
		if p.Cents != c.cents || p.StateInterestCents != c.interest || strings.Join(parts, " ") != c.parts || p.NoticeBy != c.notice || p.StillGrowing != c.growing {
			t.Errorf("%s: %+v, want %d and %d, %s", c.name, p, c.cents, c.interest, c.parts)
		}
		if (r.Result == "owed") != (c.cents > 0 || r.ShortCents > 0) {
			t.Errorf("%s: %s", c.name, r.Result)
		}
	}
	x := samples(t)[1]
	x.PlanKind = "texas_opted_in"
	if r, _ := rates(t).Judge(x, today); r.Penalty != nil {
		t.Error("a penalty for a plan the penalty law does not name")
	}
	x = samples(t)[1]
	x.Lines[0].BilledCents, x.Lines[0].ContractedCents, x.Lines[0].AllowedCents, x.Lines[0].PaidCents = 100_000_000, 1000, 1000, 1000
	if r, _ := rates(t).Judge(x, today); r.Penalty.Cents != 200_000_00 {
		t.Errorf("over the limit: %+v", r.Penalty)
	}
	x.PaidDate = "2026-09-05"
	if r, _ := rates(t).Judge(x, today); r.Penalty.Cents != 100_000_00 {
		t.Errorf("over the first limit: %+v", r.Penalty)
	}
	x = samples(t)[1]
	x.Lines[0].ContractedCents = 0
	if r, _ := rates(t).Judge(x, today); codes(r) != "contracted_cents" {
		t.Errorf("no contract price: %+v", r)
	}
	x = samples(t)[1]
	x.PaidDate, x.Lines[0].AllowedCents, x.Lines[0].PaidCents = "", 0, 0
	if r, _ := rates(t).Judge(x, today); r.Penalty == nil || r.Penalty.Parts[0].What != "not_paid" || !r.Penalty.StillGrowing || r.ShortCents != 40000 {
		t.Errorf("never paid: %+v", r)
	}
}

// Whatever the numbers, nothing is demanded beyond the charge or the lawful price.
func TestNeverTooMuch(t *testing.T) {
	tab, base := rates(t), samples(t)[0]
	for i := range 20000 {
		rng := rand.New(rand.NewPCG(1, uint64(i)))
		c := base
		c.Lines = make([]Line, 1+rng.IntN(3))
		var billed, allowed int64
		for j := range c.Lines {
			l := &c.Lines[j]
			*l = Line{LineID: string(rune('1' + j)), HCPCS: []string{"A0427", "A0429", "A0425"}[rng.IntN(3)], Units: []string{"1", "0.5", "12.4", "99.999"}[rng.IntN(4)],
				BilledCents: 1 + rng.Int64N(400000), AllowedCents: rng.Int64N(400000)}
			l.PatientCents = rng.Int64N(l.AllowedCents + 1)
			l.PaidCents = l.AllowedCents - l.PatientCents
			billed += l.BilledCents
			allowed += l.AllowedCents
		}
		r, err := tab.Judge(c, today)
		if err != nil {
			t.Fatal(err)
		}
		if r.LawfulCents > billed || r.ShortCents != max(0, r.LawfulCents-allowed) || r.ShortCents < 0 {
			t.Fatalf("case %d: %+v, billed %d, allowed %d", i, r, billed, allowed)
		}
	}
}

func TestMistakes(t *testing.T) {
	for want, change := range map[string]func(*Case){
		"claim_id is empty":       func(c *Case) { c.ClaimID = "" },
		"plan_kind must be":       func(c *Case) { c.PlanKind = "ppo" },
		"network must be":         func(c *Case) { c.Network = "" },
		"sent_as must be":         func(c *Case) { c.SentAs = "" },
		"five digits":             func(c *Case) { c.PickupZIP = "7700" },
		"service_date must be":    func(c *Case) { c.ServiceDate = "" },
		"paid_date is in the fut": func(c *Case) { c.PaidDate = "2027-01-01" },
		"paid_date is before":     func(c *Case) { c.PaidDate = "2026-09-09" },
		"needs paid_date":         func(c *Case) { c.PaidDate, c.BalancePaid = "", "2026-12-01" },
		"amounts from the plan":   func(c *Case) { c.PaidDate = "" },
		"denied or paid":          func(c *Case) { c.Denied = true },
		"1 to 50 lines":           func(c *Case) { c.Lines = nil },
		"used twice":              func(c *Case) { c.Lines[1].LineID = "1" },
		"a code such as":          func(c *Case) { c.Lines[0].HCPCS = "A427" },
		"units must be":           func(c *Case) { c.Lines[0].Units = "-1" },
		"above zero":              func(c *Case) { c.Lines[0].Units = "0.000" },
		"billed_cents is empty":   func(c *Case) { c.Lines[0].BilledCents = 0 },
		"allowed_cents must be":   func(c *Case) { c.Lines[0].AllowedCents = -1 },
		"more than allowed_cents": func(c *Case) { c.Lines[0].PaidCents++ },
	} {
		c := samples(t)[0]
		change(&c)
		if _, err := rates(t).Judge(c, today); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
	for want, b := range map[string]string{
		"source is empty":  strings.Replace(string(SampleRates), "Made up", "", 1),
		"complete_through": strings.Replace(string(SampleRates), "2026-12-31", "2026", 1),
		"is not a ZIP":     strings.Replace(string(SampleRates), `"77001"`, `"7701"`, 1),
		"is not an NPI":    strings.Replace(string(SampleRates), `"1000000004"`, `"4"`, 1),
		"cannot be right":  strings.Replace(string(SampleRates), `"A0427": 150000`, `"A0427": 0`, 1),
		"only a price for": strings.Replace(string(SampleRates), `"nonresident_cents": {"A0427"`, `"nonresident_cents": {"A0429"`, 1),
		"has no zips":      strings.Replace(string(SampleRates), `["77002", "77003"]`, `[]`, 1),
		"used twice":       strings.Replace(string(SampleRates), "Mesquite Flats Emergency District", "City of Harbor Point", 1),
		"unknown field":    strings.Replace(string(SampleRates), `"places"`, `"place"`, 1),
		"or is used twice": strings.Replace(string(SampleRates), "2026-01-01", "2024-01-01", 1),
	} {
		if _, err := ReadTable(strings.NewReader(b)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("rates, %s: got %v", want, err)
		}
	}
}

func TestHTTP(t *testing.T) {
	srv := httptest.NewServer(Handler(rates(t), func() time.Time { return time.Date(2026, 12, 31, 5, 0, 0, 0, time.UTC) }))
	defer srv.Close()
	call := func(kind, body string, want int) (out Response) {
		t.Helper()
		p, err := http.Post(srv.URL+"/v1/owed", kind, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer p.Body.Close()
		if p.StatusCode != want {
			t.Errorf("%d, want %d", p.StatusCode, want)
		}
		if err := json.NewDecoder(p.Body).Decode(&out); err != nil {
			t.Error(err)
		}
		return out
	}
	const js = "application/json"
	b, _ := json.Marshal(Request{Cases: samples(t)})
	out := call(js, string(b), 200)
	if out.AsOf != today || len(out.Results) != 3 || len(out.Totals) != 2 || out.Totals[0].ShortCents != 92420 || out.Totals[1].PenaltyCents != 60000 {
		t.Errorf("%+v", out)
	}
	b, _ = json.Marshal(Request{Cases: append(samples(t), samples(t)[0])})
	if out = call(js, string(b), 200); len(out.NotJudged) != 1 || out.Totals[0].ShortCents != 92420 {
		t.Errorf("the same claim twice: %+v", out)
	}
	call("text/plain", string(b), 415)
	call(js, `{"cases":[]}`, 422)
	call(js, `{"case":[]}`, 400)
	call(js, string(b)+"{}", 400)
	p, err := http.Get(srv.URL + "/healthz")
	if err != nil || p.StatusCode != 200 {
		t.Error(err)
	}
	p.Body.Close()
}

// Every field, word and question must be in the README, and its samples must be real.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	var walk func(reflect.Type)
	walk = func(x reflect.Type) {
		for x.Kind() == reflect.Pointer || x.Kind() == reflect.Slice {
			x = x.Elem()
		}
		if x.Kind() != reflect.Struct {
			return
		}
		for i := range x.NumField() {
			n, _, _ := strings.Cut(x.Field(i).Tag.Get("json"), ",")
			if !strings.Contains(doc, "`"+n+"`") && !strings.Contains(doc, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", x.Name(), n)
			}
			walk(x.Field(i).Type)
		}
	}
	for _, v := range []any{Request{}, Response{}, Table{}, TakebackRequest{}, TakebackResponse{}} {
		walk(reflect.TypeOf(v))
	}
	src, _ := os.ReadFile("owed.go")
	words := append([]string{}, planKinds...)
	for _, m := range regexp.MustCompile(`(?:\.ask\(|r\.Result = |add\()"([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		words = append(words, m[1])
	}
	words = append(words, "looked_up")
	src, _ = os.ReadFile("takeback.go")
	for _, m := range regexp.MustCompile(`(?:taken\(|person\(|r\.Result = |r\.Result, r\.NeedsApproval, r\.Letter = )"([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		words = append(words, m[1])
	}
	words = append(words, because[1:]...)
	if len(words) < 45 {
		t.Errorf("found only %d words", len(words))
	}
	for _, w := range words {
		if !strings.Contains(doc, "`"+w+"`") {
			t.Errorf("%s is not in the README", w)
		}
	}
	for i, m := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(doc, -1) {
		if !json.Valid([]byte(m[1])) {
			t.Errorf("JSON sample %d is broken", i+1)
		}
	}
}

// A web page that points its own name at this computer gets nothing.
func TestOnlyThisComputer(t *testing.T) {
	h := Handler(rates(t), time.Now)
	for _, c := range []struct {
		host, origin string
		want         int
	}{{"127.0.0.1:9", "", 200}, {"localhost", "", 200}, {"[::1]:9", "", 200}, {"evil.example:9", "", 403}, {"127.0.0.1.evil.example", "", 403}, {"10.0.0.5:9", "", 403}, {"", "", 403}, {"127.0.0.1:9", "http://evil.example", 403}} {
		q := httptest.NewRequest("GET", "/healthz", nil)
		q.Host = c.host
		if c.origin != "" {
			q.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		if w.Code != c.want {
			t.Errorf("%q from %q: %d, want %d", c.host, c.origin, w.Code, c.want)
		}
	}
}

// Money that came in parts: only the late part is late.
func TestPaidInParts(t *testing.T) {
	full := func() Case { // contract 40000, charge 100000; due by 2026-09-04
		x := samples(t)[1]
		x.Lines[0].AllowedCents, x.Lines[0].PaidCents, x.Lines[0].PatientCents = 40000, 40000, 0
		return x
	}
	for _, c := range []struct {
		name      string
		payments  []Payment
		refused   string
		standing  int64
		cents     int64
		result    string
		late      int
		why       string
		noticeSet bool
	}{
		{"all in time", []Payment{{"2026-09-04", 40000}}, "", 40000, 0, "nothing_owed", 0, "", false},
		{"in time, a tenth later", []Payment{{"2026-09-04", 36000}, {"2026-09-05", 4000}}, "", 40000, 3000, "owed", 1, "", false},
		{"both late, in two steps", []Payment{{"2026-09-05", 20000}, {"2026-10-20", 20000}}, "", 40000, 15000 + 30000, "owed", 46, "", false},
		{"more than the price", []Payment{{"2026-09-04", 40000}, {"2026-10-20", 9000}}, "", 49000, 0, "nothing_owed", 46, "", false},
		{"still short", []Payment{{"2026-09-04", 20000}}, "", 20000, 30000, "owed", 0, "can come out lower", true},
		{"refused in time, paid later", []Payment{{"2026-10-20", 40000}}, "2026-09-04", 40000, 0, "nothing_owed", 0, "It would be $600.00", false},
		{"refused too late, paid later", []Payment{{"2026-10-20", 40000}}, "2026-09-05", 40000, 60000, "owed", 46, "", false},
	} {
		x := full()
		x.PaidDate, x.Payments, x.Refused = c.payments[0].Date, c.payments, c.refused
		x.Lines[0].AllowedCents, x.Lines[0].PaidCents = c.standing, c.standing
		r, err := rates(t).Judge(x, today)
		if err != nil {
			t.Fatal(c.name, err)
		}
		p := r.Penalty
		if p == nil {
			p = &Penalty{}
		}
		if p.Cents != c.cents || r.Result != c.result || r.DaysLate != c.late || !strings.Contains(strings.Join(r.Why, " "), c.why) || (p.NoticeBy != "") != c.noticeSet {
			t.Errorf("%s: %s, %d days, %+v, %v", c.name, r.Result, r.DaysLate, p, r.Why)
		}
	}
	for name, change := range map[string]func(*Case){
		"not on paid_date":      func(x *Case) { x.PaidDate = "2026-09-05" },
		"with a balance":        func(x *Case) { x.BalancePaid = "2026-12-01" },
		"nothing":               func(x *Case) { x.Payments[1].Cents = 0 },
		"out of order":          func(x *Case) { x.Payments[1].Date = "2026-09-04" },
		"in the future":         func(x *Case) { x.Payments[1].Date = "2027-09-04" },
		"refused after payment": func(x *Case) { x.Refused = "2026-09-05" },
		"refused, never paid": func(x *Case) {
			x.Refused, x.PaidDate, x.Payments, x.Lines[0].AllowedCents, x.Lines[0].PaidCents = "2026-09-04", "", nil, 0, 0
		},
	} {
		x := full()
		x.PaidDate, x.Payments = "2026-09-04", []Payment{{"2026-09-04", 36000}, {"2026-09-05", 4000}}
		change(&x)
		if _, err := rates(t).Judge(x, today); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	y := full()
	y.PaidDate, y.Payments, y.Lines[0].AllowedCents, y.Lines[0].PaidCents = "2026-09-04", []Payment{{"2026-09-04", 20000}, {"2026-09-20", 5000}}, 25000, 25000
	if r, _ := rates(t).Judge(y, today); !strings.Contains(r.Demand, "You allowed $250.00 for this claim on 2026-09-20.") {
		t.Error(r.Demand)
	}
	x := samples(t)[0] // outside the network there is no penalty, but the words about lateness count too
	x.ReceivedDate, x.PaidDate, x.Refused = "2026-09-10", "2026-12-05", "2026-09-20"
	if r, _ := rates(t).Judge(x, today); r.DaysLate != 0 || strings.Contains(strings.Join(r.Why, " "), "was late") {
		t.Errorf("%d %v", r.DaysLate, r.Why)
	}
}
