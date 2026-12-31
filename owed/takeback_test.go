package owed

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func back() Takeback {
	return Takeback{AgencyID: "BAY", ClaimID: "LM1", PayerID: "GMH", PayerName: "Gulf Made-up Health", PlanKind: "texas_ppo", MoneyCame: "2026-03-02", Cents: 65600}
}

func TestTakebacks(t *testing.T) {
	yes, no := true, false
	// 180 days after March 2 is August 29. 45 days after June 1 is July 16.
	for _, x := range []struct {
		name   string
		on     string
		change func(*Takeback)
		result string
		back   int64
		say    string // in why, ask or the letter
		answer string
	}{
		{"asked in time", "2026-07-16", func(x *Takeback) { x.Notice = "2026-06-01" }, "answer_due", 0, "Until 2026-07-16", "2026-07-16"},
		{"nobody answered", "2026-07-17", func(x *Takeback) { x.Notice = "2026-06-01" }, "plan_may_take", 0, "Nobody answered", "2026-07-16"},
		{"the last day for a letter", "2026-08-29", func(x *Takeback) { x.Notice = "2026-08-29" }, "answer_due", 0, "", "2026-10-13"},
		{"one day too late", "2026-08-30", func(x *Takeback) { x.Notice = "2026-08-30" }, "not_owed", 0, "Make sure on which day", ""},
		{"much too late, and taken", today, func(x *Takeback) { x.Notice, x.Taken = "2026-10-01", "2026-12-01" }, "taken_wrongly", 65600, "Please return $656.00", ""},
		{"no letter, still time for one", "2026-08-01", func(x *Takeback) { x.Taken, x.NoNotice = "2026-07-20", true }, "taken_wrongly", 65600, "can still send one until 2026-08-29", ""},
		{"no letter, and no time left", today, func(x *Takeback) { x.Taken, x.NoNotice = "2026-07-20", true }, "taken_wrongly", 65600, "no right to this money any more", ""},
		{"nobody looked for a letter", today, func(x *Takeback) { x.Taken = "2026-07-20" }, "person", 0, "had to arrive by 2026-08-29", ""},
		{"nobody looked, and there is still time", "2026-08-29", func(x *Takeback) { x.Taken = "2026-07-20" }, "person", 0, "can still send one until 2026-08-29", ""},
		{"a letter without reasons", "2026-07-01", func(x *Takeback) { x.Notice, x.Reasons = "2026-06-01", &no }, "not_owed", 0, "proper one until 2026-08-29", ""},
		{"a letter with reasons", "2026-07-01", func(x *Takeback) { x.Notice, x.Reasons = "2026-06-01", &yes }, "answer_due", 0, "", "2026-07-16"},
		{"taken on the 45th day", "2026-07-16", func(x *Takeback) { x.Notice, x.Taken = "2026-06-01", "2026-07-16" }, "taken_too_early", 65600, "before our 45 days", "2026-07-16"},
		{"taken too early, a while ago", today, func(x *Takeback) { x.Notice, x.Taken = "2026-06-01", "2026-06-20" }, "taken_too_early", 0, "That day has passed", "2026-07-16"},
		{"taken on the 46th day", today, func(x *Takeback) { x.Notice, x.Taken = "2026-06-01", "2026-07-17" }, "lawful", 0, "", "2026-07-16"},
		{"appealed", today, func(x *Takeback) { x.Notice, x.Appealed = "2026-06-01", "2026-07-16" }, "appeal_open", 0, "take nothing", "2026-07-16"},
		{"taken during the appeal", today, func(x *Takeback) { x.Notice, x.Appealed, x.Taken = "2026-06-01", "2026-07-01", "2026-08-01" }, "taken_too_early", 65600, "The appeal is not decided", "2026-07-16"},
		{"appealed too late", today, func(x *Takeback) { x.Notice, x.Appealed, x.Taken = "2026-06-01", "2026-07-17", "2026-08-01" }, "lawful", 0, "after the 45th day", "2026-07-16"},
		{"appeal lost", today, func(x *Takeback) { x.Notice, x.Appealed, x.Decided = "2026-06-01", "2026-07-01", "2026-08-01" }, "plan_may_take", 0, "", "2026-07-16"},
		{"appeal lost at once", "2026-07-16", func(x *Takeback) { x.Notice, x.Appealed, x.Decided = "2026-06-01", "2026-06-05", "2026-06-10" }, "answer_due", 0, "still arrange", "2026-07-16"},
		{"appeal lost, taken the same day", "2026-08-01", func(x *Takeback) {
			x.Notice, x.Appealed, x.Decided, x.Taken = "2026-06-01", "2026-07-01", "2026-08-01", "2026-08-01"
		}, "taken_too_early", 65600, "", "2026-07-16"},
		{"appeal won, and taken", today, func(x *Takeback) {
			x.Notice, x.Appealed, x.Decided, x.AppealWon, x.Taken = "2026-06-01", "2026-07-01", "2026-08-01", true, "2026-09-01"
		}, "taken_wrongly", 65600, "in our favor", "2026-07-16"},
		{"appeal won", today, func(x *Takeback) {
			x.Notice, x.Appealed, x.Decided, x.AppealWon = "2026-06-01", "2026-07-01", "2026-08-01", true
		}, "not_owed", 0, "", "2026-07-16"},
		{"arranged, then taken", today, func(x *Takeback) { x.Notice, x.ArrangedOn, x.Taken = "2026-06-01", "2026-06-10", "2026-06-20" }, "lawful", 0, "arranged", "2026-07-16"},
		{"arranged only after it was taken", "2026-06-25", func(x *Takeback) { x.Notice, x.Taken, x.ArrangedOn = "2026-06-01", "2026-06-20", "2026-06-24" }, "taken_too_early", 65600, "", "2026-07-16"},
		{"after an audit", today, func(x *Takeback) { x.Notice, x.Audit, x.Taken = "2026-11-01", true, "2026-12-02" }, "lawful", 0, "those three dates", "2026-12-16"},
		{"after an audit, too early", "2026-12-01", func(x *Takeback) { x.Notice, x.Audit, x.Taken = "2026-11-01", true, "2026-12-01" }, "taken_too_early", 65600, "", "2026-12-16"},
		{"fraud", today, func(x *Takeback) { x.Notice, x.Fraud = "2026-12-01", true }, "person", 0, "lawyer", ""},
		{"another plan first, unpaid", "2026-06-02", func(x *Takeback) { x.Notice, x.Because, x.OtherPaid = "2026-06-01", "another_plan_first", &no }, "person", 0, "bill the other plan now", ""},
		{"another plan first, paid", "2026-06-02", func(x *Takeback) { x.Notice, x.Because, x.OtherPaid = "2026-06-01", "another_plan_first", &yes }, "answer_due", 0, "", "2026-07-16"},
		{"paid twice, asked too late", today, func(x *Takeback) { x.Notice, x.Because = "2026-12-01", "paid_twice" }, "not_owed", 0, "before keeping money", ""},
		{"employer's own plan", today, func(x *Takeback) { x.Notice, x.PlanKind = "2026-12-01", "self_funded" }, "law_does_not_apply", 0, "contract", ""},
		{"teachers", today, func(x *Takeback) { x.Notice, x.PlanKind = "2026-12-01", "texas_active_teachers" }, "law_does_not_apply", 0, "", ""},
		{"nobody knows the plan", today, func(x *Takeback) { x.Notice, x.PlanKind = "2026-12-01", "unknown" }, "person", 0, "TDI or DOI", ""},
	} {
		c := back()
		x.change(&c)
		r, err := c.Judge(x.on)
		if err != nil {
			t.Errorf("%s: %v", x.name, err)
			continue
		}
		all := strings.Join(r.Why, " ") + r.Letter
		for _, a := range r.Ask {
			all += a.Say
		}
		if r.Result != x.result || r.BackCents != x.back || !strings.Contains(all, x.say) || r.AnswerBy != x.answer {
			t.Errorf("%s: %+v", x.name, r)
		}
		if (r.Letter != "") != r.NeedsApproval || r.BackCents > 0 && !strings.Contains(r.Letter, "Please return") {
			t.Errorf("%s: letter %q", x.name, r.Letter)
		}
	}
	hmo := back()
	hmo.PlanKind, hmo.Notice = "texas_hmo", "2026-12-01"
	if r, _ := hmo.Judge(today); !strings.Contains(r.Letter, "843.350") {
		t.Error(r.Letter)
	}
}

func TestTakebackMistakes(t *testing.T) {
	for want, change := range map[string]func(*Takeback){
		"money_came_date is empty":        func(x *Takeback) { x.MoneyCame = "" },
		"neither a letter":                func(x *Takeback) { x.Notice = "" },
		"contradict":                      func(x *Takeback) { x.NoNotice = true },
		"cents must be":                   func(x *Takeback) { x.Cents = 0 },
		"notice_date is before":           func(x *Takeback) { x.Notice = "2026-03-01" },
		"in the future":                   func(x *Takeback) { x.Taken = "2027-01-01" },
		"appealed_date needs notice_date": func(x *Takeback) { x.Notice, x.Taken, x.Appealed = "", "2026-06-01", "2026-06-02" },
		"appeal_decided_date needs":       func(x *Takeback) { x.Decided = "2026-06-02" },
		"appeal_won needs":                func(x *Takeback) { x.AppealWon = true },
		"plan_kind must be":               func(x *Takeback) { x.PlanKind = "medicare" },
		"because must be":                 func(x *Takeback) { x.Because = "whim" },
		"claim_id is empty":               func(x *Takeback) { x.ClaimID = " " },
		"taken_date must be a date":       func(x *Takeback) { x.Taken = "June 1" },
	} {
		x := back()
		x.Notice = "2026-06-01"
		change(&x)
		if _, err := x.Judge(today); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// The same rules once more, day by day and written another way.
func TestTakebacksAgainstASecondCount(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	date := func(n int) string {
		if n < 0 {
			return ""
		}
		return start.AddDate(0, 0, n).Format(time.DateOnly)
	}
	seen := map[string]int{}
	for i := range 200000 {
		g := rand.New(rand.NewPCG(7, uint64(i)))
		maybe := func(from, to int, p float64) int {
			if from > to || g.Float64() > p {
				return -1
			}
			return from + g.IntN(to-from+1)
		}
		now := 100 + g.IntN(260)
		paid := g.IntN(60)
		notice := maybe(paid, min(now, paid+230), .85)
		taken := maybe(max(paid, notice), now, .6)
		appealed, decided := -1, -1
		if notice >= 0 {
			if appealed = maybe(notice, min(now, notice+60), .5); appealed >= 0 {
				decided = maybe(appealed, now, .5)
			}
		}
		if notice < 0 && taken < 0 {
			continue
		}
		x := back()
		x.MoneyCame, x.Notice, x.Taken, x.Appealed, x.Decided, x.NoNotice = date(paid), date(notice), date(taken), date(appealed), date(decided), notice < 0
		x.AppealWon = decided >= 0 && g.IntN(2) == 0
		r, err := x.Judge(date(now))
		if err != nil {
			t.Fatal(i, err)
		}
		// may the plan have the money in its hands on this day?
		allowed := func(d int) bool {
			if notice < 0 || notice-paid > 180 || x.AppealWon && decided <= d {
				return false
			}
			if appealed >= 0 && appealed-notice <= 45 && (decided < 0 || d <= decided) {
				return false
			}
			return d-notice > 45
		}
		wantBack := taken >= 0 && !allowed(taken) && !allowed(now)
		if x.AppealWon && taken >= 0 {
			wantBack = true
		}
		if (r.BackCents > 0) != wantBack {
			t.Fatalf("%d: %+v on %s: %+v", i, x, date(now), r)
		}
		if taken < 0 && (r.Result == "plan_may_take") != allowed(now) {
			t.Fatalf("%d: %+v on %s: %+v", i, x, date(now), r)
		}
		seen[r.Result]++
	}
	for _, k := range []string{"taken_wrongly", "taken_too_early", "lawful", "not_owed", "answer_due", "appeal_open", "plan_may_take"} {
		if seen[k] < 500 {
			t.Errorf("%s came only %d times", k, seen[k])
		}
	}
}

func TestTakebackHTTP(t *testing.T) {
	h := Handler(rates(t), func() time.Time { return time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC) })
	ask := func(body string) (int, TakebackResponse) {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8985/v1/takebacks", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var a TakebackResponse
		json.Unmarshal(w.Body.Bytes(), &a)
		return w.Code, a
	}
	b, err := os.ReadFile("testdata/takebacks.json")
	if err != nil {
		t.Fatal(err)
	}
	code, a := ask(string(b))
	if code != http.StatusOK || a.AsOf != today || len(a.Results) != 2 || len(a.NotJudged) != 1 || a.Results[0].Result != "taken_wrongly" || a.Results[1].Result != "answer_due" {
		t.Errorf("%d %+v", code, a)
	}
	for body, want := range map[string]int{`{"takebacks":[]}`: 422, `{"takeback":[]}`: 400, `x`: 400} {
		if code, _ := ask(body); code != want {
			t.Errorf("%s: %d", body, code)
		}
	}
}
