package book

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/packets/paper"
	"loadedmile/response/rule"
)

// Report is one report for the city, without its papers.
type Report struct {
	ReportID string     `json:"report_id"`
	Period   string     `json:"period"`
	Number   int        `json:"number"`
	Mark     string     `json:"mark"`
	Note     string     `json:"note"`
	MadeBy   string     `json:"made_by"`
	MadeAt   time.Time  `json:"made_at"`
	How      *string    `json:"sent_how"`
	SentBy   *string    `json:"sent_by"`
	SentAt   *time.Time `json:"sent_at"`
}

func reports(ctx context.Context, q querier, agency, contract, period, id string) ([]Report, error) {
	rows, err := q.Query(ctx, `SELECT r.report_id, period, number, mark, note, made_by, made_at, s.how, s.by, s.at FROM reports r LEFT JOIN sent s USING (report_id)
		WHERE agency_id=$1 AND contract_id=$2 AND ($3='' OR period=$3) AND ($4='' OR r.report_id=$4) ORDER BY period, number`, agency, contract, period, id)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Report])
	if out == nil {
		out = []Report{}
	}
	return out, err
}

// Close makes the report about a period that ended. It never changes afterwards. When calls change later, a corrected one gets
// the next number, and both stay.
func (b *Book) Close(ctx context.Context, message, agency, contract, period, by, note string) (*Report, error) {
	a, c, err := b.Set.contract(agency, contract)
	if err != nil {
		return nil, err
	}
	by, note = strings.TrimSpace(by), strings.TrimSpace(note)
	if by == "" || message == "" {
		return nil, no(400, "missing", "Say who makes the report, and give this request a number (message_id).")
	}
	var out Report
	return &out, b.locked(ctx, agency, contract, func(tx pgx.Tx) error {
		var done string // asked for already, and the answer was lost
		err := tx.QueryRow(ctx, `SELECT report_id FROM reports WHERE agency_id=$1 AND message_id=$2`, agency, message).Scan(&done)
		if err == nil {
			list, err := reports(ctx, tx, agency, contract, period, done)
			if err == nil && len(list) != 1 {
				err = no(409, "used", "This message_id was used for another report.")
			}
			if err == nil {
				out = list[0]
			}
			return err
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		m, err := b.month(ctx, tx, agency, contract, period)
		if err != nil {
			return err
		}
		n := len(m.Reports)
		switch {
		case !m.Ended:
			return no(409, "too_early", "The period has not ended.")
		case m.Sum.Running > 0:
			return no(409, "too_early", "%d calls are still under way.", m.Sum.Running)
		case m.Sum.NoLine > 0:
			return no(409, "not_settled", "For %d calls nobody can say which limit they have. Settle them first, or the percentage is not true.", m.Sum.NoLine)
		case n > 0 && m.Reports[n-1].Mark == m.Mark:
			return no(409, "nothing_changed", "Report %d says exactly this already.", m.Reports[n-1].Number)
		case n > 0 && note == "":
			return no(400, "missing", "Say why the report is corrected. The city will read it.")
		}
		now := b.Now()
		out = Report{ReportID: "RT-" + rand.Text()[:12], Period: period, Number: n + 1, Mark: m.Mark, Note: note, MadeBy: by, MadeAt: now}
		m.Todo, m.Reports = nil, nil
		pdf, err := m.paper(a, c, &out)
		if err != nil {
			return err
		}
		sheet := m.sheet(c)
		_, err = tx.Exec(ctx, `INSERT INTO reports (report_id, message_id, agency_id, contract_id, period, number, body, pdf, csv, mark, note, made_by, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
			out.ReportID, message, agency, contract, period, out.Number, js(map[string]any{"contract": c, "month": m, "calls": m.rows}), pdf, sheet, m.Mark, note, by, now)
		return err
	})
}

// Sent writes down that the city got a report.
func (b *Book) Sent(ctx context.Context, agency, contract, id, by, how string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(how) == "" {
		return no(400, "missing", "Say who sent it, and how.")
	}
	list, err := reports(ctx, b.DB, agency, contract, "", id)
	if err != nil {
		return err
	}
	if len(list) != 1 || id == "" {
		return no(404, "not_found", "There is no such report.")
	}
	_, err = b.DB.Exec(ctx, `INSERT INTO sent (report_id, how, by, at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, id, how, by, b.Now())
	return err
}

// File gives a report's papers exactly as they were made.
func (b *Book) File(ctx context.Context, agency, contract, id, kind string) (raw []byte, name string, err error) {
	var period string
	var number int
	col := map[string]string{"pdf": "pdf", "csv": "csv", "json": "convert_to(body::text,'UTF8')"}[kind]
	if col == "" {
		return nil, "", no(400, "bad_kind", "A report comes as pdf, csv or json.")
	}
	err = b.DB.QueryRow(ctx, `SELECT `+col+`, period, number FROM reports WHERE agency_id=$1 AND contract_id=$2 AND report_id=$3`, agency, contract, id).Scan(&raw, &period, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", no(404, "not_found", "There is no such report.")
	}
	return raw, fmt.Sprintf("response-times_%s_%s_%d.%s", contract, period, number, kind), err
}

// Percent writes 8999 as 89.99%. It never rounds up.
func Percent(hundredths int) string {
	return fmt.Sprintf("%d.%02d%%", hundredths/100, hundredths%100)
}

func dollars(cents int64) string {
	s := strconv.FormatInt(cents/100, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, cents%100)
}

func (m *Month) sheet(c *rule.Contract) []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.Write([]string{"call_id", "clock_starts", "category_at_first", "category_counted", "zone", "limit_of_contract", "took", "limit", "result", "late_by", "longer_than_ever_allowed", "corrected_by_hand", "exemption", "why"})
	for _, r := range m.rows {
		line := ""
		if r.Line >= 0 {
			line = c.Line(r.Line)
		}
		ex := ""
		for _, a := range r.Asked {
			ex = map[bool]string{true: "waiting"}[a.Granted == nil]
			if a.Granted != nil {
				ex = map[bool]string{true: "granted", false: "refused"}[*a.Granted]
			}
			ex += ": " + a.Cause
		}
		row := []string{r.CallID, r.Start, r.Came, r.Category, r.Zone, line, r.Took, r.Limit, r.State, r.LateBy, yes(r.Over), yes(r.Fixed), ex, r.Why}
		for i, s := range row { // a spreadsheet would run these
			if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
				row[i] = "'" + s
			}
		}
		w.Write(row)
	}
	w.Flush()
	return b.Bytes()
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

func (m *Month) paper(a *Agency, c *rule.Contract, r *Report) ([]byte, error) {
	day := r.MadeAt.In(c.Zone())
	title := "Response times, " + m.period(c)
	p := paper.New(title, [2]string{a.Name, c.Name}, "Made-up data", day)
	facts := []paper.Fact{{Name: "Contract", Value: c.Name}, {Name: "Ambulance service", Value: a.Name}, {Name: "Period", Value: m.period(c)}, {Name: "Report", Value: fmt.Sprintf("%d, made on %s", r.Number, day.Format(time.DateOnly))}, {Name: "Asked for", Value: fmt.Sprintf("%d in 100 calls on time, for each line by itself", c.Percent)}}
	if r.Number > 1 {
		facts = append(facts, paper.Fact{Name: "Why it is corrected", Value: r.Note})
	}
	p.Facts(facts)
	var rows [][]string
	for i, l := range m.Sum.Lines {
		result := "Met"
		switch {
		case l.Based == 0:
			result = "No calls"
		case !l.Passed:
			result = "Missed"
		}
		if m.Broken[i] != "" {
			result += ". " + m.Broken[i]
		}
		share := ""
		if l.Based > 0 {
			share = Percent(l.Hundredths)
		}
		rows = append(rows, []string{l.Name, l.Within, fmt.Sprint(l.Calls), fmt.Sprint(l.OnTime), fmt.Sprint(l.Late), fmt.Sprint(l.Unclear), fmt.Sprint(l.LeftOut), share, result})
	}
	p.Heading("Result")
	p.Table([]string{"Line", "Within", "Calls", "On time", "Late", "Not clear", "Left out", "Share", "Result"}, rows)
	for _, l := range m.Sum.Lines {
		if l.Older > 0 {
			p.Text(fmt.Sprintf("%s: %d calls are fewer than the contract judges by themselves. The share is of the last %d calls, %d of them from before this period: %d of %d on time.", l.Name, l.Calls, l.Based, l.Older, l.BasedOnTime, l.Based))
		}
	}
	p.Text("A call whose times are missing or contradict each other is \"not clear\". It counts as late. Shares are never rounded up.")
	p.Heading("What the contract takes for it")
	if len(m.Sum.Costs) == 0 {
		p.Text("Nothing.")
	} else {
		var rows [][]string
		for _, x := range m.Sum.Costs {
			rows = append(rows, []string{c.Line(x.Line), x.What, fmt.Sprint(x.Count), dollars(x.Cents)})
		}
		all := "All together"
		if m.Sum.Most {
			all = "All together, at the most the contract takes"
		}
		p.Table([]string{"Line", "For", "Times", "Amount"}, append(rows, []string{all, "", "", dollars(m.Sum.Cents)}))
		p.Text("Worked out from the contract's figures. Whether it is owed is for the city to say.")
	}
	list := func(title, none string, names []string, is func(Row) []string) {
		var rows [][]string
		for _, r := range m.rows {
			if x := is(r); x != nil {
				rows = append(rows, x)
			}
		}
		p.Heading(title)
		if rows == nil {
			p.Text(none)
			return
		}
		p.Table(names, rows)
	}
	list("Late calls", "None.", []string{"Call", "Clock starts", "Line", "Took", "Limit", "Late by"}, func(r Row) []string {
		if r.State != rule.Late {
			return nil
		}
		late := r.LateBy
		if r.Over {
			late += ", longer than ever allowed"
		}
		return []string{r.CallID, r.Start, c.Line(r.Line), r.Took, r.Limit, late}
	})
	list("Calls that are not clear", "None.", []string{"Call", "Clock starts", "Why"}, func(r Row) []string {
		if r.State != rule.Unclear {
			return nil
		}
		return []string{r.CallID, r.Start, r.Why}
	})
	list("Exemptions", "None asked for.", []string{"Call", "Cause", "What happened", "City's answer"}, func(r Row) []string {
		if len(r.Asked) == 0 {
			return nil
		}
		x := r.Asked[len(r.Asked)-1]
		answer := "Not answered yet"
		if x.Granted != nil {
			answer = map[bool]string{true: "Granted", false: "Refused"}[*x.Granted] + " by " + *x.Who + " on " + *x.On
			if x.Pause > 0 && *x.Granted {
				answer += ", " + rule.Length(x.Pause) + " not counted"
			}
		}
		return []string{r.CallID, x.Cause, x.Words, answer}
	})
	list("Calls whose category changed", "None.", []string{"Call", "Came as", "Counted as", "Took", "Limit"}, func(r Row) []string {
		if r.Came == r.Category {
			return nil
		}
		return []string{r.CallID, r.Came, r.Category, r.Took, r.Limit}
	})
	list("Calls with a time or category corrected by hand", "None.", []string{"Call", "Clock starts", "Result"}, func(r Row) []string {
		if !r.Fixed {
			return nil
		}
		return []string{r.CallID, r.Start, strings.ReplaceAll(r.State, "_", " ")}
	})
	p.Heading("How it was counted")
	clock := map[string]string{"received": "the call came in", "complete": "address and complaint were known", "dispatched": "an ambulance was sent"}[c.Clock]
	how := []string{"The clock starts when " + clock + ", and stops when the first ambulance arrives that can carry a patient."}
	if c.Round == "minutes" {
		how = append(how, "A part of a minute counts as a full one.")
	}
	how = append(how, map[string]string{"judge": "A cancelled call is late only when its limit had passed before it was cancelled.", "leave_out": "A call that was cancelled before arrival is not counted."}[c.Cancel],
		"After an upgrade the shorter of two limits counts: the time so far and the new limit, or the old limit.",
		map[string]string{"lower_unless_late": "After a downgrade the lower standard counts, unless the higher one had passed already.", "lower": "After a downgrade the lower standard counts."}[c.Down])
	p.Text(strings.Join(how, " "))
	raw, _, err := p.Done()
	return raw, err
}

func (m *Month) period(c *rule.Contract) string {
	from, _, _ := c.Span(m.Sum.Period)
	if c.Period == "quarter" {
		return fmt.Sprintf("quarter %d of %d", (int(from.Month())+2)/3, from.Year())
	}
	return from.Format("January 2006")
}
