package learning

import (
	"fmt"
	"sort"
	"strings"
)

// Task is one thing worth doing today.
type Task struct {
	Kind        string  `json:"kind"` // deadline, risky_claim, unbilled_trip, underpayment, unworked_denial
	TripID      string  `json:"trip_id"`
	ClaimID     string  `json:"claim_id"`
	AmountCents int64   `json:"amount_cents"`
	DueOn       *string `json:"due_on"`
	What        string  `json:"what"`
	Do          string  `json:"do"`
	likely      float64 // the amount, or for a denial what usually comes back; only used to put jobs in order
}

// Brief is one agency's morning page.
type Brief struct {
	AgencyID       string           `json:"agency_id"`
	Name           string           `json:"name"`
	Date           string           `json:"date"`
	Headline       string           `json:"headline"`
	PaidCents      int64            `json:"paid_yesterday_cents"`
	Paid           int              `json:"claims_paid_yesterday"`
	Denied         int              `json:"claims_denied_yesterday"`
	Waiting        int              `json:"claims_waiting_to_go"`
	Risky          int              `json:"claims_likely_to_be_denied"`
	Quiet          string           `json:"no_warnings_because,omitempty"`
	Collectible    int64            `json:"lost_money_still_collectible_cents"`
	ByKind         map[string]int64 `json:"lost_money_cents_by_kind"`
	Tasks          []Task           `json:"do_first"`
	MoreTasks      int              `json:"more_tasks"`
	PayerChanges   []PayerChange    `json:"payer_changes"`
	Forecast       *Forecast        `json:"money_on_the_way,omitempty"` // filled by AddForecasts
	RulesToApprove []string         `json:"rules_waiting_for_approval"`
	RulesOff       []string         `json:"rules_switched_off"`
}

const (
	soonDays  = 14
	firstJobs = 8
)

var kindWords = map[string]string{Unbilled: "Unbilled trips", MissedDeadline: "Missed deadlines", Underpaid: "Underpayments", UnworkedDenials: "Denials nobody worked"}
var kindOrder = []string{Unbilled, UnworkedDenials, Underpaid, MissedDeadline}

// DailyBriefs writes one brief for each agency. Each holds that agency's own numbers only.
func DailyBriefs(b *Book, lost LostMoney, pred *Predictions, rb *RuleBook) []Brief {
	yesterday := AddDays(b.AsOf, -1)
	var out []Brief
	for i, a := range b.Agencies {
		x := Brief{AgencyID: a.AgencyID, Name: a.Name, Date: b.AsOf, Tasks: []Task{}, RulesToApprove: []string{}, RulesOff: []string{}, ByKind: lost.Agencies[i].ByKind, Collectible: lost.Agencies[i].CollectibleCents}
		for _, p := range b.Payments {
			if p.AgencyID == a.AgencyID && p.PaidOn == yesterday {
				x.PaidCents += p.PaidCents
				x.Paid++
			}
		}
		for _, d := range b.Denials {
			if d.AgencyID == a.AgencyID && d.DeniedOn == yesterday {
				x.Denied++
			}
		}
		var soon, rest []Task
		for _, l := range lost.Agencies[i].Items {
			if !l.Collectible {
				continue
			}
			t := Task{l.Kind, l.TripID, l.ClaimID, l.AmountCents, l.DueOn, l.What, l.Do, float64(l.AmountCents)}
			if l.Share != nil {
				t.likely *= *l.Share
				if *l.Share >= 0.2 {
					t.What += fmt.Sprintf(" When denials like this were worked, %.0f%% of the money came back.", *l.Share*100)
				} else { // a low share means the usual fix is wrong, not that the money is gone
					t.What += " The usual fix has rarely worked for denials like this, so try something else."
				}
			}
			if l.DueOn != nil && Days(b.AsOf, *l.DueOn) <= soonDays && l.Kind != Underpaid {
				t.Kind = "deadline"
				soon = append(soon, t)
			} else {
				rest = append(rest, t)
			}
		}
		if pred != nil {
			x.Quiet = pred.Quiet
			for _, p := range pred.Claims {
				if p.AgencyID != a.AgencyID {
					continue
				}
				x.Waiting++
				if p.Flagged {
					x.Risky++
					why := p.ReasonWords
					if len(p.Because) > 0 {
						why += ". " + strings.Join(p.Because, ". ")
					}
					rest = append(rest, Task{"risky_claim", p.TripID, p.ClaimID, p.ExpectedCents, nil, fmt.Sprintf("%.0f%% chance of denial. %s.", p.DenialChance*100, why), p.Fix, float64(p.ExpectedCents)})
				}
			}
		}
		sort.SliceStable(soon, func(i, j int) bool { return *soon[i].DueOn < *soon[j].DueOn })
		sort.SliceStable(rest, func(i, j int) bool { return rest[i].likely > rest[j].likely })
		all := append(soon, rest...)
		x.Tasks = append(x.Tasks, all[:min(len(all), firstJobs)]...)
		x.MoreTasks = len(all) - len(x.Tasks)
		x.PayerChanges = WatchPayers(b, a.AgencyID).Changes // from this agency's own claims
		for _, r := range rb.Rules {
			if r.AgencyID != a.AgencyID {
				continue
			}
			if r.Status == Proposed {
				x.RulesToApprove = append(x.RulesToApprove, r.Words)
			}
			if r.Status == Off && r.ClosedBy == "automatic" && Days(r.ClosedOn, b.AsOf) <= 1 {
				x.RulesOff = append(x.RulesOff, r.Words+" "+r.Why)
			}
		}
		switch {
		case len(soon) == 1:
			x.Headline = fmt.Sprintf("One deadline falls in the next %d days", soonDays)
		case len(soon) > 1:
			x.Headline = fmt.Sprintf("%d deadlines fall in the next %d days", len(soon), soonDays)
		case x.Collectible > 0:
			x.Headline = dollars(x.Collectible) + " can still be collected"
		default:
			x.Headline = "Nothing is overdue"
		}
		out = append(out, x)
	}
	return out
}

// AddForecasts puts each agency's cash forecast in its brief. It is separate because it looks back
// over many past days, which takes a moment on a large book.
func AddForecasts(b *Book, l []Brief) {
	for i := range l {
		l[i].Forecast = ForecastCash(b, l[i].AgencyID)
	}
}

// Markdown is the brief as a page to read.
func (x Brief) Markdown() string {
	var s strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&s, f, a...) }
	p("# %s, %s\n\n**%s.**\n\n", x.Name, toTime(x.Date).Format("January 2, 2006"), x.Headline)
	p("Yesterday %s paid %s and %s denied. ", were(x.Paid, "claim"), dollars(x.PaidCents), were(x.Denied, "claim"))
	if x.Quiet != "" && x.Waiting > 0 {
		p("%s waiting to go. %s\n\n", isAre(x.Waiting, "claim"), x.Quiet)
	} else {
		p("%s waiting to go, and %d of them look likely to be denied.\n\n", isAre(x.Waiting, "claim"), x.Risky)
	}
	if len(x.Tasks) > 0 {
		p("## Do first\n\n")
		for i, t := range x.Tasks {
			due := ""
			if t.Kind == "deadline" {
				due = " Due " + showDate(*t.DueOn) + "."
			}
			p("%d. **Trip %s, %s.**%s %s %s\n", i+1, t.TripID, dollars(t.AmountCents), due, t.What, t.Do)
		}
		if x.MoreTasks > 0 {
			p("\n%d more waiting after these.\n", x.MoreTasks)
		}
		p("\n")
	}
	if len(x.PayerChanges) > 0 {
		p("## Payers doing something different\n\n")
		for _, c := range x.PayerChanges {
			p("- **%s** %s\n", c.What, c.Do)
		}
		p("\n")
	}
	if f := x.Forecast; f != nil && len(f.Weeks) > 0 {
		p("## Money on the way\n\nPayers should send about %s over the next %d weeks", rough(f.TotalCents), len(f.Weeks))
		if f.PastMiss != nil {
			p(", most likely between %s and %s", rough(f.LowCents), rough(f.HighCents))
		}
		p(". It comes to")
		for i, w := range f.Weeks {
			sep := ","
			if i == 0 {
				sep = ""
			} else if i == len(f.Weeks)-1 {
				sep = " and"
			}
			p("%s %s in the week from %s", sep, rough(w.Cents), showDate(w.From))
		}
		p(".\n\n")
	}
	p("## Money not collected\n\n| | Amount |\n|---|---:|\n")
	for _, k := range kindOrder {
		p("| %s | %s |\n", kindWords[k], dollars(x.ByKind[k]))
	}
	p("\n%s of this can still be collected. Amounts include the patient's share.\n", dollars(x.Collectible))
	if len(x.RulesOff) > 0 {
		p("\n## Rules switched off\n\n")
		for _, r := range x.RulesOff {
			p("- %s\n", r)
		}
	}
	if len(x.RulesToApprove) > 0 {
		p("\n## Rules waiting for your approval\n\n")
		for _, r := range x.RulesToApprove {
			p("- %s\n", r)
		}
	}
	return s.String()
}

// rough rounds to three figures: a forecast that shows cents looks surer than it is.
func rough(c int64) string {
	step := int64(100)
	for c/step >= 1000 {
		step *= 10
	}
	s := dollars((c + step/2) / step * step)
	return s[:len(s)-3]
}

func were(n int, one string) string {
	if n == 1 {
		return "1 " + one + " was"
	}
	return count(n, one) + " were"
}

func isAre(n int, one string) string {
	if n == 1 {
		return "1 " + one + " is"
	}
	return count(n, one) + " are"
}

// MonthFigures are the numbers for one month.
type MonthFigures struct {
	Trips       int   `json:"trips"`
	Sent        int   `json:"claims_sent"`
	BilledCents int64 `json:"billed_cents"`
	PaidCents   int64 `json:"paid_cents"`
	Answered    int   `json:"claims_answered"`
	Denied      int   `json:"claims_denied"`
	DaysToPay   int   `json:"middle_days_from_trip_to_payment"`
}

// ReasonCount is one cause of denials.
type ReasonCount struct {
	Reason string `json:"reason"`
	Words  string `json:"words"`
	Denied int    `json:"claims_denied"`
}

// RuleLine is one rule in a monthly report.
type RuleLine struct {
	RuleID string `json:"rule_id"`
	Status string `json:"status"`
	Words  string `json:"words"`
	Result string `json:"result"`
}

// Monthly is one agency's month.
type Monthly struct {
	AgencyID  string           `json:"agency_id"`
	Name      string           `json:"name"`
	Month     string           `json:"month"`
	Through   string           `json:"through"`
	Partial   bool             `json:"month_not_over"`
	This      MonthFigures     `json:"this_month"`
	Before    MonthFigures     `json:"month_before"`
	Reasons   []ReasonCount    `json:"denials_by_reason"`
	Lost      map[string]int64 `json:"lost_money_cents_by_kind"`
	LostCount map[string]int   `json:"lost_money_trips_by_kind"`
	Collect   int64            `json:"lost_money_still_collectible_cents"`
	Rules     []RuleLine       `json:"rules"`
}

func (b *Book) month(agency, month string) (MonthFigures, []ReasonCount) {
	var f MonthFigures
	in := func(d string) bool { return strings.HasPrefix(d, month) }
	for _, t := range b.Trips {
		if t.AgencyID == agency && in(t.ServiceDate) {
			f.Trips++
		}
	}
	by := map[string]int{}
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.AgencyID != agency || c.SentOn == nil {
			continue
		}
		if in(*c.SentOn) {
			f.Sent++
			f.BilledCents += c.ChargeCents
		}
		// A claim counts in the month its first answer came.
		d, p := b.denied[c.ClaimID], b.paid[c.ClaimID]
		switch {
		case len(d) > 0 && (len(p) == 0 || d[0].DeniedOn <= p[0].PaidOn):
			if in(d[0].DeniedOn) {
				f.Answered++
				f.Denied++
				by[reasonOf(d[0].ReasonCode).Key]++
			}
		case len(p) > 0 && in(p[0].PaidOn):
			f.Answered++
		}
	}
	var wait []int
	for _, p := range b.Payments {
		if p.AgencyID == agency && in(p.PaidOn) {
			f.PaidCents += p.PaidCents
			wait = append(wait, Days(b.trips[p.TripID].ServiceDate, p.PaidOn))
		}
	}
	if len(wait) > 0 {
		sort.Ints(wait)
		f.DaysToPay = wait[len(wait)/2]
	}
	reasons := []ReasonCount{}
	for _, r := range Reasons {
		if by[r.Key] > 0 {
			reasons = append(reasons, ReasonCount{r.Key, r.Words, by[r.Key]})
		}
	}
	sort.SliceStable(reasons, func(i, j int) bool { return reasons[i].Denied > reasons[j].Denied })
	return f, reasons
}

// MonthlyReports writes one report for each agency for a month such as 2026-11.
func MonthlyReports(b *Book, month string, rb *RuleBook) ([]Monthly, error) {
	if !validDate(month + "-01") {
		return nil, fmt.Errorf("month %q should look like 2026-11", month)
	}
	first := month + "-01"
	last := toTime(first).AddDate(0, 1, -1).Format("2006-01-02")
	if first > b.AsOf {
		return nil, fmt.Errorf("month %s has not started: the book ends on %s", month, b.AsOf)
	}
	partial := last > b.AsOf
	if partial {
		last = b.AsOf
	}
	then := b.At(last) // later news must not change an old report
	lost := FindLost(then)
	before := toTime(first).AddDate(0, -1, 0).Format("2006-01")
	var out []Monthly
	for i, a := range b.Agencies {
		m := Monthly{AgencyID: a.AgencyID, Name: a.Name, Month: month, Through: last, Partial: partial, Lost: lost.Agencies[i].ByKind, LostCount: lost.Agencies[i].CountByKind, Collect: lost.Agencies[i].CollectibleCents, Rules: []RuleLine{}}
		m.This, m.Reasons = then.month(a.AgencyID, month)
		m.Before, _ = then.month(a.AgencyID, before)
		for _, r := range rb.Rules {
			if r.AgencyID != a.AgencyID || r.ApprovedOn == "" || r.ApprovedOn > last || (r.ClosedOn != "" && r.ClosedOn < first) {
				continue
			}
			x := r
			if x.Status == Off && x.ClosedOn > last {
				x.Status, x.Why = On, ""
			}
			k := x
			k.Replay = r.Replay
			then.tallyOnly(&k)
			line := RuleLine{r.RuleID, x.Status, r.Words, fmt.Sprintf("Used %s, undone %s. Of %s answered since it was turned on, %d denied or too late.", times(k.Uses), times(k.Undone), count(k.SinceOn.Answered, "claim"), k.SinceOn.Bad)}
			if x.Why != "" {
				line.Result += " " + x.Why
			}
			m.Rules = append(m.Rules, line)
		}
		out = append(out, m)
	}
	return out, nil
}

// Markdown is the report as a page to read.
func (m Monthly) Markdown() string {
	var s strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&s, f, a...) }
	p("# %s, %s\n\n", m.Name, toTime(m.Month+"-01").Format("January 2006"))
	if m.Partial {
		p("The month is not over. These numbers run through %s.\n\n", showDate(m.Through))
	}
	t, b := m.This, m.Before
	p("%s came in from payers. Payers answered %s and denied %s of them, against %s the month before.\n\n", dollars(t.PaidCents), count(t.Answered, "claim"), share(t.Denied, t.Answered), share(b.Denied, b.Answered))
	p("| | This month | Month before |\n|---|---:|---:|\n")
	p("| Trips | %d | %d |\n| Claims sent | %d | %d |\n| Billed | %s | %s |\n| Paid by payers | %s | %s |\n| Claims answered | %d | %d |\n| Denied | %d | %d |\n| Days from trip to payment, middle claim | %d | %d |\n",
		t.Trips, b.Trips, t.Sent, b.Sent, dollars(t.BilledCents), dollars(b.BilledCents), dollars(t.PaidCents), dollars(b.PaidCents), t.Answered, b.Answered, t.Denied, b.Denied, t.DaysToPay, b.DaysToPay)
	if len(m.Reasons) > 0 {
		p("\n## Why claims were denied\n\n| Reason | Claims |\n|---|---:|\n")
		for _, r := range m.Reasons {
			p("| %s | %d |\n", r.Words, r.Denied)
		}
	}
	p("\n## Money not collected, as of %s\n\n| | Trips | Amount |\n|---|---:|---:|\n", showDate(m.Through))
	for _, k := range kindOrder {
		p("| %s | %d | %s |\n", kindWords[k], m.LostCount[k], dollars(m.Lost[k]))
	}
	p("\n%s of this can still be collected. The list covers every trip still open, not only this month's. Amounts include the patient's share.\n", dollars(m.Collect))
	if len(m.Rules) > 0 {
		p("\n## Rules\n\n")
		for _, r := range m.Rules {
			p("- **%s** %s %s\n", map[string]string{On: "On.", Off: "Switched off."}[r.Status], r.Words, r.Result)
		}
	}
	return s.String()
}
