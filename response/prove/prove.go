// Package prove plays a year in three made-up cities, breaks things on the way, and compares every figure with the truth.
// The truth is worked out here in another way than in the program: with moments and fractions, straight from the contract's words.
package prove

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/response/book"
	"loadedmile/response/pretend"
	"loadedmile/response/rule"
)

type Plan struct {
	Seed uint64
	Days int
	Calm bool
}

type Result struct {
	Seed     uint64         `json:"seed"`
	Days     int            `json:"days"`
	Calm     bool           `json:"calm"`
	Calls    int            `json:"calls"`
	Events   map[string]int `json:"what_happened"`
	States   map[string]int `json:"calls_by_state"`
	Compared int            `json:"figures_compared"`
	Wrong    []string       `json:"wrong"`
}

type player struct {
	*book.Book
	h     http.Handler
	now   time.Time
	r     *rand.Rand
	calm  bool
	crash bool
	out   *Result
}

type crashed struct{}

// send speaks to the program like a page does. Sometimes the program dies in the middle, or its answer is lost, and the same is sent again.
func (p *player) send(method, path, name string, body []byte) (code int, answer []byte) {
	for try := 0; ; try++ {
		p.crash = !p.calm && try < 3 && p.r.IntN(25) == 0
		lost := !p.calm && try < 3 && p.r.IntN(25) == 0
		code, answer = func() (c int, a []byte) {
			defer func() {
				if x := recover(); x != nil {
					if _, ok := x.(crashed); !ok {
						panic(x)
					}
					p.out.Events["crashes"]++
				}
			}()
			r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(body))
			if name != "" {
				r.Header.Set("X-File-Name", name)
			} else {
				r.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			p.h.ServeHTTP(w, r)
			return w.Code, w.Body.Bytes()
		}()
		p.crash = false
		if code == 200 && lost {
			p.out.Events["answers lost"]++
			continue
		}
		if code != 0 {
			return
		}
	}
}

func (p *player) wrong(format string, a ...any) {
	if len(p.out.Wrong) < 40 {
		p.out.Wrong = append(p.out.Wrong, p.now.Format("2006-01-02 ")+fmt.Sprintf(format, a...))
	}
}

func Setup() string {
	return `{"made_up_data": true, "dispatch_url": "", "agencies": [{"agency_id": "BAY", "name": "Bayline EMS", "contracts": ` + pretend.Contracts + `}]}`
}

func Run(ctx context.Context, db *pgxpool.Pool, plan Plan, say func(string)) (*Result, error) {
	set, err := book.Parse([]byte(Setup()))
	if err != nil {
		return nil, err
	}
	out := &Result{Seed: plan.Seed, Days: plan.Days, Calm: plan.Calm, Events: map[string]int{}, States: map[string]int{}, Wrong: []string{}}
	p := &player{Book: &book.Book{DB: db, Set: set}, r: rand.New(rand.NewPCG(plan.Seed, 99)), calm: plan.Calm, out: out}
	p.Now = func() time.Time { return p.now }
	p.Crash = func(string) {
		if p.crash {
			panic(crashed{})
		}
	}
	p.h = p.Handler()
	for style, c := range set.Agencies[0].Contracts {
		if err := p.year(style, c, plan, say); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type later struct {
	on time.Time
	do func()
}

func (p *player) year(style int, c *rule.Contract, plan Plan, say func(string)) error {
	city := pretend.New(style, plan.Seed, c.Zone())
	at := "?agency_id=BAY&contract_id=" + c.ContractID
	base := map[string]any{"agency_id": "BAY", "contract_id": c.ContractID, "by": "Pat"}
	post := func(path string, x map[string]any) []byte {
		for k, v := range base {
			x[k] = v
		}
		raw, _ := json.Marshal(x)
		code, answer := p.send("POST", path, "", raw)
		if code != 200 {
			p.wrong("%s: %d %s %s", path, code, answer, raw)
		}
		return answer
	}
	file := func(calls []*pretend.Truth, why string) {
		if len(calls) == 0 {
			return
		}
		p.out.Events[why]++
		code, answer := p.send("POST", "/v1/calls"+at+"&by=Pat", url.PathEscape(why+".csv"), city.File(calls))
		var t book.Taken
		json.Unmarshal(answer, &t)
		if code != 200 || t.Calls != len(calls) || len(t.Refused) > 0 {
			p.wrong("a file with %d calls: %d %s", len(calls), code, answer)
		}
	}
	var plans []later
	in := func(days float64, do func()) {
		plans = append(plans, later{p.now.Add(time.Duration(days * 24 * float64(time.Hour))), do})
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, c.Zone())
	sent := map[string]string{}
	msg := 0
	id := func() string { msg++; return fmt.Sprintf("%s-%d", c.ContractID, msg) }
	for d := range plan.Days {
		day := start.AddDate(0, 0, d)
		calls := city.Day(day)
		p.now = day.AddDate(0, 0, 1).Add(6*time.Hour + time.Duration(p.r.IntN(3600))*time.Second)
		p.out.Calls += len(calls)
		for _, x := range calls {
			if x.Cancelled.IsZero() && !p.calm && p.r.IntN(50) == 0 {
				x.Lost = "arrived"
				switch p.r.IntN(4) {
				case 0: // the city sends the call again, whole
					in(1+4*p.r.Float64(), func() { x.Lost = ""; file([]*pretend.Truth{x}, "calls sent again, now whole") })
				case 1:
					x.NeverKnown = true
				default: // a person looks it up in the vehicle's position record
					in(1+30*p.r.Float64(), func() {
						if x.Lost != "" {
							x.Lost = ""
							p.out.Events["arrivals put in by hand"]++
							post("/v1/corrections", map[string]any{"message_id": id(), "call_id": x.ID, "field": "arrived", "value": x.Arrived.Format(time.RFC3339), "proof": "The vehicle's position record"})
						}
					})
				}
			}
			if style == 1 && !p.calm && p.r.IntN(80) == 0 {
				x.LostZone = true
				in(1+20*p.r.Float64(), func() {
					x.LostZone = false
					p.out.Events["zones put in by hand"]++
					post("/v1/corrections", map[string]any{"message_id": id(), "call_id": x.ID, "field": "zone", "value": x.Zone, "proof": "The address on the map"})
				})
			}
			x.Twisted = twisted(style, x, c.Zone())
			if x.Twisted {
				p.out.Events["calls in the hour that comes twice"]++
				in(2, func() {
					code, answer := p.send("GET", "/v1/calls/"+x.ID+at, "", nil)
					var l struct {
						Times, Or_shorter map[string]string
					}
					json.Unmarshal(answer, &l)
					end, begin, began := "arrived", "received", x.Received
					if style == 0 {
						begin, began = "complete", x.Complete
					}
					if !x.Cancelled.IsZero() {
						end = "cancelled"
					}
					span := func(m map[string]string) time.Duration {
						a, _ := time.Parse(time.RFC3339, m[begin])
						b, _ := time.Parse(time.RFC3339, m[end])
						return b.Sub(a)
					}
					real := x.Arrived
					if real.IsZero() {
						real = x.Cancelled
					}
					which := ""
					for k, m := range map[string]map[string]string{"long": l.Times, "short": l.Or_shorter} {
						if span(m) == real.Sub(began) {
							which = k
						}
					}
					if code != 200 || which == "" {
						p.wrong("call %s: neither reading is what happened: %s", x.ID, answer)
						return
					}
					x.Twisted = false
					post("/v1/corrections", map[string]any{"message_id": id(), "call_id": x.ID, "field": "times", "value": which, "proof": "The radio record"})
				})
			}
			// The agency asks the city to forgive some of the late ones.
			if v := judge(style, x); v.state == rule.Late && p.r.IntN(4) == 0 && x.Lost == "" && !x.LostZone && !x.Twisted {
				in(0.1, func() {
					pause := ""
					if style == 0 && p.r.IntN(4) == 0 {
						pause = fmt.Sprintf("%d:%02d", 1+p.r.IntN(9), p.r.IntN(60))
					}
					var got struct{ Exemption_id string }
					json.Unmarshal(post("/v1/exemptions", map[string]any{"message_id": id(), "call_id": x.ID, "cause": c.Exempt.Causes[p.r.IntN(len(c.Exempt.Causes))], "words": "What the crew told us", "pause": pause}), &got)
					p.out.Events["exemptions asked for"]++
					say := func(granted bool) {
						post("/v1/exemptions/"+got.Exemption_id+"/answer", map[string]any{"granted": granted, "who": "Contract officer", "on": p.now.In(c.Zone()).Format(time.DateOnly), "words": ""})
						x.Exempt, x.Pause = granted && pause == "", 0
						if granted && pause != "" {
							x.Pause, _ = rule.ReadLength(pause)
						}
					}
					in(1+25*p.r.Float64(), func() {
						yes := p.r.IntN(5) < 3
						say(yes)
						p.out.Events[map[bool]string{true: "exemptions granted", false: "exemptions refused"}[yes]]++
						if p.r.IntN(8) == 0 {
							in(3, func() { say(!yes); p.out.Events["the city changed its mind"]++ })
						}
					})
				})
			}
		}
		file(calls, "daily files")
		if !p.calm && p.r.IntN(6) == 0 && len(city.Calls) > 30 { // an old export once more
			var old []*pretend.Truth
			for _, x := range city.Calls[len(city.Calls)-30:] {
				old = append(old, x)
			}
			file(old, "old calls sent again")
		}
		for n := 0; n < len(plans); n++ {
			if q := plans[n]; !q.on.After(p.now) {
				plans = slices.Delete(plans, n, n+1)
				n = -1
				q.do()
			}
		}
		// Every Sunday and on the first days of a month everything is compared.
		if p.now.Weekday() == time.Sunday || p.now.In(c.Zone()).Day() == 1 || d == plan.Days-1 {
			p.compare(style, c, city, at, c.PeriodOf(p.now.AddDate(0, 0, -1)))
			before := c.Before(c.PeriodOf(p.now), 1)
			if before >= c.PeriodOf(start) {
				p.compare(style, c, city, at, before)
				p.report(c, at, before, sent, post)
			}
		}
		if d%30 == 29 {
			say(fmt.Sprintf("%s: %d days, %d calls, %d figures compared, %d wrong", c.ContractID, d+1, len(city.Calls), p.out.Compared, len(p.out.Wrong)))
		}
	}
	return p.rebuild(c)
}

func (p *player) report(c *rule.Contract, at, period string, sent map[string]string, post func(string, map[string]any) []byte) {
	m, err := p.Month(context.Background(), "BAY", c.ContractID, period)
	if err != nil {
		p.wrong("%s: %s", period, err)
		return
	}
	if n := len(m.Reports); m.Sum.NoLine > 0 || n > 0 && m.Reports[n-1].Mark == m.Mark || p.now.In(c.Zone()).Format(time.DateOnly) < m.ReportDue && n == 0 {
		return
	}
	raw := post("/v1/reports", map[string]any{"message_id": "report-" + p.now.Format(time.RFC3339) + c.ContractID + period, "period": period, "note": "Calls were settled after the last report"})
	var r book.Report
	json.Unmarshal(raw, &r)
	p.out.Events["reports"]++
	if r.Number > 1 {
		p.out.Events["corrected reports"]++
	}
	for _, kind := range []string{"pdf", "csv", "json"} {
		code, raw := p.send("GET", "/v1/reports/"+r.ReportID+"/"+kind+at, "", nil)
		if code != 200 || len(raw) < 200 {
			p.wrong("report %s as %s: %d", r.ReportID, kind, code)
		}
		if kind == "csv" { // what the city reads adds up to the figures
			late := strings.Count(string(raw), ",late,")
			for _, l := range m.Sum.Lines {
				late -= l.Late
			}
			if late != 0 {
				p.wrong("the spreadsheet of %s has %d late calls more than the report", period, late)
			}
		}
	}
	post("/v1/reports/"+r.ReportID+"/sent", map[string]any{"how": "By mail"})
}

type truth struct {
	state    string
	line     int
	took     int
	category string
}

type limits struct {
	seconds map[string]int
	line    map[string]int
	rank    map[string]int
}

func rules(style int, zone string) limits {
	switch {
	case style == 0:
		return limits{map[string]int{"P1": 539, "P2": 779, "P3": 1199}, map[string]int{"P1": 0, "P2": 1, "P3": 2}, map[string]int{"P1": 1, "P2": 2, "P3": 3}}
	case style == 1 && zone == "Z1":
		return limits{map[string]int{"P1": 600, "P2": 1800}, map[string]int{"P1": 0, "P2": 2}, map[string]int{"P1": 1, "P2": 2}}
	case style == 1:
		return limits{map[string]int{"P1": 900, "P2": 1800}, map[string]int{"P1": 1, "P2": 2}, map[string]int{"P1": 1, "P2": 2}}
	}
	return limits{map[string]int{"C3": 600, "C2": 900}, map[string]int{"C3": 0, "C2": 1}, map[string]int{"C3": 1, "C2": 2}}
}

// judge reads the contract's words once more: by when must somebody be there?
func judge(style int, x *pretend.Truth) truth {
	r := rules(style, x.Zone)
	start := x.Received
	if style == 0 {
		start = x.Complete
	}
	end := x.Arrived
	if end.IsZero() {
		end = x.Cancelled
	}
	now := x.Category
	t := truth{line: r.line[now], category: now}
	minutes := func(d time.Duration) int { return int(-(-d/time.Second/1)+59) / 60 } // begun minutes
	by := start.Add(time.Duration(r.seconds[now]) * time.Second)
	allowed := r.seconds[now] / 60
	moves := slices.Clone(x.Moves)
	slices.SortFunc(moves, func(a, b pretend.Move) int { return a.At.Compare(b.At) })
	for _, m := range moves {
		if !m.At.Before(end) {
			break
		}
		whole := time.Duration(r.seconds[m.To]) * time.Second
		if r.rank[m.To] < r.rank[now] { // more urgent
			if u := m.At.Add(whole); u.Before(by) {
				by = u
			}
			allowed = min(allowed, minutes(m.At.Sub(start))+r.seconds[m.To]/60)
		} else {
			if style != 2 && m.At.After(by) {
				continue // late already as what it was
			}
			by, allowed = start.Add(whole), r.seconds[m.To]/60
		}
		now, t.category, t.line = m.To, m.To, r.line[m.To]
	}
	end = end.Add(-time.Duration(x.Pause) * time.Second)
	t.took = int(max(end.Sub(start), 0) / time.Second)
	late := end.After(by)
	if style == 2 {
		t.took = minutes(end.Sub(start)) * 60
		late = minutes(end.Sub(start)) > allowed
	}
	switch {
	case x.Exempt:
		t.state = rule.LeftOut
	case x.LostZone:
		t.state, t.line = "nowhere", -1
	case x.Lost != "" || x.Twisted:
		t.state, t.line = rule.Unclear, r.line[x.Category]
	case late:
		t.state = rule.Late
	default:
		t.state = rule.OnTime
	}
	if x.Exempt && (x.Lost != "" || x.Twisted) {
		t.line = r.line[x.Category]
	}
	return t
}

// twisted: do the clock times of this call fit more than one length?
func twisted(style int, x *pretend.Truth, zone *time.Location) bool {
	if x.Lost != "" {
		return false
	}
	end := x.Arrived
	if end.IsZero() {
		end = x.Cancelled
	}
	start := x.Received
	if style == 0 {
		start = x.Complete
	}
	wall := func(t time.Time) time.Time {
		w, _ := time.Parse(time.DateTime, t.In(zone).Format(time.DateTime))
		return w
	}
	twice := func(t time.Time) bool { return len(rule.Local(wall(t), zone)) == 2 }
	if !twice(start) && !twice(end) {
		return false
	}
	lengths := map[time.Duration]bool{}
	for _, a := range rule.Local(wall(start), zone) {
		for _, b := range rule.Local(wall(end), zone) {
			if !b.Before(a) {
				lengths[b.Sub(a)] = true
			}
		}
	}
	return len(lengths) > 1
}

func (p *player) compare(style int, c *rule.Contract, city *pretend.City, at, period string) {
	code, raw := p.send("GET", "/v1/period"+at+"&period="+period, "", nil)
	var m book.Month
	if err := json.Unmarshal(raw, &m); err != nil || code != 200 {
		p.wrong("%s: %d %s", period, code, raw)
		return
	}
	_, raw = p.send("GET", "/v1/calls"+at+"&period="+period, "", nil)
	var got struct{ Calls []book.Row }
	json.Unmarshal(raw, &got)
	rows := map[string]book.Row{}
	for _, r := range got.Calls {
		rows[r.CallID] = r
	}
	same := func(what string, got, want any) {
		p.out.Compared++
		if fmt.Sprint(got) != fmt.Sprint(want) {
			p.wrong("%s %s, %s: %v, and the truth is %v", c.ContractID, period, what, got, want)
		}
	}
	from, to, _ := c.Span(period)
	lines := len(c.Limits)
	calls, ontime, late, over, left := make([]int, lines), make([]int, lines), make([]int, lines), make([]int, lines), make([]int, lines)
	lateMinutes := make([]int64, lines)
	before := make([][]bool, lines)
	inside, nowhere := 0, 0
	order := slices.Clone(city.Calls)
	begin := func(x *pretend.Truth) time.Time {
		if style == 0 {
			return x.Complete
		}
		return x.Received
	}
	slices.SortStableFunc(order, func(a, b *pretend.Truth) int { return begin(a).Compare(begin(b)) })
	for _, x := range order {
		s := begin(x)
		if !s.Before(to) {
			continue
		}
		t := judge(style, x)
		if t.state == rule.Unclear && p.now.Sub(s) < 6*time.Hour {
			t.state = rule.Running
			if x.Twisted {
				t.state = rule.Unclear
			}
		}
		if s.Before(from) {
			if t.line >= 0 && t.state != rule.LeftOut && t.state != rule.Running {
				before[t.line] = append(before[t.line], t.state == rule.OnTime)
			}
			continue
		}
		inside++
		r := rows[x.ID]
		state := t.state
		if state == "nowhere" {
			nowhere++
			state = rule.Unclear
		}
		same("call "+x.ID, r.State+fmt.Sprint(r.Line), state+fmt.Sprint(t.line))
		if t.state == rule.Late || t.state == rule.OnTime {
			same("length of "+x.ID, r.Took, rule.Length(t.took))
		}
		if t.line < 0 || t.state == rule.Running {
			continue
		}
		if t.state == rule.LeftOut {
			left[t.line]++
			continue
		}
		calls[t.line]++
		switch t.state {
		case rule.OnTime:
			ontime[t.line]++
		case rule.Late:
			late[t.line]++
			limit, _ := rule.ReadLength(r.Limit)
			lateMinutes[t.line] += int64((t.took - limit + 59) / 60)
			if style == 0 && x.Cancelled.IsZero() && t.took > []int{899, 1079, 1499}[t.line] {
				over[t.line]++
			}
		}
	}
	same("calls", len(rows), inside)
	same("calls without a line", m.Sum.NoLine, nowhere)
	cents := int64(0)
	for i, l := range m.Sum.Lines {
		n, ok := int64(calls[i]), int64(ontime[i])
		if style == 1 && n < 100 {
			for j := len(before[i]) - 1; j >= 0 && n < 100; j-- {
				n++
				if before[i][j] {
					ok++
				}
			}
		}
		share := big.NewRat(1, 1)
		if n > 0 {
			share = big.NewRat(ok, n)
		}
		met := share.Cmp(big.NewRat(9, 10)) >= 0
		same("line "+l.Name, []int{l.Calls, l.OnTime, l.Late, l.Over, l.LeftOut, l.Based, l.BasedOnTime}, []int{calls[i], ontime[i], late[i], over[i], left[i], int(n), int(ok)})
		same("whether it is met: "+l.Name, l.Passed, met)
		if n > 0 {
			h := new(big.Int).Quo(new(big.Int).Mul(share.Num(), big.NewInt(10000)), share.Denom())
			same("share of "+l.Name, l.Hundredths, h)
		}
		if met {
			continue
		}
		switch style {
		case 0:
			cents += 200000
		case 1: // a thousand dollars for each point, also a begun one
			short := new(big.Rat).Mul(new(big.Rat).Sub(big.NewRat(9, 10), share), big.NewRat(100, 1))
			q, r := new(big.Int).QuoRem(short.Num(), short.Denom(), new(big.Int))
			if r.Sign() > 0 {
				q.Add(q, big.NewInt(1))
			}
			cents += q.Int64() * 100000
		case 2:
			f, _ := share.Float64()
			switch {
			case f < 0.8:
				cents += 300000
			case f < 0.85:
				cents += 200000
			default:
				cents += 100000
			}
			cents += int64(late[i])*2500 + lateMinutes[i]*500
		}
	}
	if style == 1 {
		cents = min(cents, 1000000)
	}
	same("damages", m.Sum.Cents, cents)
	if p.now.In(c.Zone()).Day() == 1 {
		for _, r := range rows {
			p.out.States[r.State]++
		}
	}
}

// rebuild makes every call again out of the rows that are only added, and looks whether it is the same.
func (p *player) rebuild(c *rule.Contract) error {
	ctx := context.Background()
	mark := func() (s string, err error) {
		err = p.DB.QueryRow(ctx, `SELECT md5(string_agg(x::text, '|' ORDER BY call_id)) FROM calls x WHERE contract_id=$1`, c.ContractID).Scan(&s)
		return
	}
	was, err := mark()
	if err != nil {
		return err
	}
	if _, err := p.DB.Exec(ctx, `DELETE FROM calls WHERE contract_id=$1`, c.ContractID); err != nil {
		return err
	}
	if err := p.Rebuild(ctx, "BAY", c.ContractID); err != nil {
		return err
	}
	is, err := mark()
	p.out.Compared++
	if is != was {
		p.wrong("%s: the calls are not the same when they are made again", c.ContractID)
	}
	return err
}
