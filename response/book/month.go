package book

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/response/rule"
)

// Row is one call as the page and the report show it.
type Row struct {
	CallID   string  `json:"call_id"`
	Start    string  `json:"start"` // local time of the contract
	Line     int     `json:"line"`
	State    string  `json:"state"`
	Why      string  `json:"why"`
	Took     string  `json:"took"`
	Limit    string  `json:"limit"`
	LateBy   string  `json:"late_by"`
	Over     bool    `json:"never_over"`
	Category string  `json:"category"`
	Came     string  `json:"category_at_first"`
	Zone     string  `json:"zone"`
	Unit     string  `json:"unit"`
	Fixed    bool    `json:"corrected"`
	Busy     bool    `json:"overload"` // so many calls at once that the contract knows it as an overload
	AskBy    string  `json:"ask_by"`
	Asked    []Asked `json:"asked"`

	took, limit int
}

// Asked is one exemption and what became of it.
type Asked struct {
	ExemptionID string     `json:"exemption_id"`
	CallID      string     `json:"call_id"`
	Cause       string     `json:"cause"`
	Words       string     `json:"words"`
	Pause       int        `json:"pause_seconds"`
	AskedBy     string     `json:"asked_by"`
	AskedAt     time.Time  `json:"asked_at"`
	Granted     *bool      `json:"granted"`
	Who         *string    `json:"who"`
	On          *string    `json:"on"`
	Answer      *string    `json:"answer"`
	AnsweredAt  *time.Time `json:"answered_at"`
}

// Past is one earlier period of the lines.
type Past struct {
	Period string `json:"period"`
	Lines  []struct {
		Calls      int  `json:"calls"`
		Hundredths int  `json:"percent_hundredths"`
		Passed     bool `json:"passed"`
	} `json:"lines"`
}

// Todo is something a person has to do, with the last day for it when there is one.
type Todo struct {
	Kind   string `json:"kind"`
	CallID string `json:"call_id,omitempty"`
	Text   string `json:"text"`
	By     string `json:"by,omitempty"`
	Late   bool   `json:"late"`
}

type Month struct {
	AgencyID   string    `json:"agency_id"`
	ContractID string    `json:"contract_id"`
	Name       string    `json:"name"`
	Percent    int       `json:"percent"`
	Ended      bool      `json:"ended"`
	ReportDue  string    `json:"report_due"`
	Sum        *rule.Sum `json:"sum"`
	IfGranted  *rule.Sum `json:"if_granted"` // when the city grants everything that waits. null: nothing waits
	Broken     []string  `json:"broken"`     // for each line: which rule about missed periods is met
	Past       []Past    `json:"past"`       // newest first
	Todo       []Todo    `json:"todo"`
	Reports    []Report  `json:"reports"`
	Mark       string    `json:"mark"`

	rows []Row
}

// Month works a period out from the calls as they stand.
func (b *Book) Month(ctx context.Context, agency, contract, period string) (m *Month, err error) {
	err = pgx.BeginTxFunc(ctx, b.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		m, err = b.month(ctx, tx, agency, contract, period)
		return err
	})
	return
}

func (b *Book) month(ctx context.Context, q querier, agency, contract, period string) (*Month, error) {
	_, c, err := b.Set.contract(agency, contract)
	if err != nil {
		return nil, err
	}
	now := b.Now()
	if period == "" {
		period = c.PeriodOf(now)
	}
	from, to, err := c.Span(period)
	if err != nil {
		return nil, no(400, "bad_period", "%s", sentence(err.Error()))
	}
	calls, err := stand(ctx, q, agency, contract, to.Add(24*time.Hour), "") // one that came in at the last second
	if err != nil {
		return nil, err
	}
	asked, err := asked(ctx, q, agency, contract, "")
	if err != nil {
		return nil, err
	}
	of := map[string][]Asked{}
	for _, a := range asked {
		of[a.CallID] = append(of[a.CallID], a)
	}
	m := &Month{AgencyID: agency, ContractID: contract, Name: c.Name, Percent: c.Percent, Ended: !now.Before(to), ReportDue: c.ReportDay(period), Todo: []Todo{}, Past: []Past{}}
	all, granted := make([]rule.Verdict, len(calls)), make([]rule.Verdict, len(calls))
	refs := make([]*rule.Call, len(calls))
	waiting := false
	for i := range calls {
		x := &calls[i]
		refs[i] = &x.Call
		all[i] = c.Judge(&x.Call, x.Grant, now)
		granted[i] = all[i]
		if n := slices.IndexFunc(of[x.CallID], func(a Asked) bool { return a.Granted == nil }); n >= 0 && all[i].Start.Before(to) && !all[i].Start.Before(from) {
			a := of[x.CallID][n]
			granted[i], waiting = c.Judge(&x.Call, rule.Grant{LeaveOut: a.Pause == 0, Pause: a.Pause}, now), true
		}
	}
	if m.Sum, err = c.Add(period, all); err != nil {
		return nil, err
	}
	if waiting {
		if m.IfGranted, err = c.Add(period, granted); err != nil {
			return nil, err
		}
	}
	missed := make([][]bool, len(c.Limits))
	for i, l := range m.Sum.Lines {
		missed[i] = []bool{!l.Passed}
	}
	first, _ := time.Parse(time.DateOnly, c.From)
	for n := 1; n <= 12; n++ {
		p := c.Before(period, n)
		if _, end, _ := c.Span(p); end.Format(time.DateOnly) <= first.Format(time.DateOnly) {
			break
		}
		s, err := c.Add(p, all)
		if err != nil {
			return nil, err
		}
		x := Past{Period: p}
		for i, l := range s.Lines {
			missed[i] = append(missed[i], !l.Passed)
			x.Lines = append(x.Lines, struct {
				Calls      int  `json:"calls"`
				Hundredths int  `json:"percent_hundredths"`
				Passed     bool `json:"passed"`
			}{l.Calls, l.Hundredths, l.Passed})
		}
		m.Past = append(m.Past, x)
	}
	for i := range missed {
		m.Broken = append(m.Broken, c.Broken(missed[i]))
	}
	busy := c.Busy(refs)
	local := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(c.Zone()).Format("2006-01-02 15:04:05")
	}
	today := now.In(c.Zone()).Format(time.DateOnly)
	for i := range all {
		v := &all[i]
		if v.Start.Before(from) || !v.Start.Before(to) {
			continue
		}
		r := Row{CallID: v.Call.CallID, Start: local(v.Start), Line: v.Line, State: v.State, Why: v.Why, Over: v.Over, Category: v.Category, Came: v.Call.Category, Zone: v.Call.Zone, Unit: v.Call.Unit,
			Fixed: calls[i].Fixed, Busy: busy[v.Call.CallID], Asked: of[v.Call.CallID], took: v.Took, limit: v.Limit}
		if r.Asked == nil {
			r.Asked = []Asked{}
		}
		if v.Limit > 0 && v.State != rule.Unclear {
			r.Took, r.Limit = rule.Length(v.Took), rule.Length(v.Limit)
		}
		if v.State == rule.Late {
			r.LateBy, r.AskBy = rule.Length(v.Took-v.Limit), c.AskBy(v.Start)
		}
		m.rows = append(m.rows, r)
	}
	slices.SortFunc(m.rows, func(a, z Row) int {
		if n := strings.Compare(a.Start, z.Start); n != 0 {
			return n
		}
		return strings.Compare(a.CallID, z.CallID)
	})
	sum := sha256.New()
	fmt.Fprintln(sum, period, string(js(m.Sum)))
	for _, r := range m.rows {
		fmt.Fprintln(sum, r.CallID, r.Start, r.State, r.Line, r.took, r.limit)
	}
	m.Mark = hex.EncodeToString(sum.Sum(nil))
	if m.Reports, err = reports(ctx, q, agency, contract, period, ""); err != nil {
		return nil, err
	}
	m.todo(today)
	return m, nil
}

// todo lists what a person has to do. What has a last day comes first.
func (m *Month) todo(today string) {
	add := func(kind, call, by, format string, a ...any) {
		m.Todo = append(m.Todo, Todo{kind, call, fmt.Sprintf(format, a...), by, by != "" && by < today})
	}
	if m.Ended {
		n := len(m.Reports)
		switch {
		case n == 0:
			add("report", "", m.ReportDue, "The report for the city is not made yet.")
		case m.Reports[n-1].Mark != m.Mark:
			add("changed", "", "", "Calls changed after report %d was made. Make a corrected one.", m.Reports[n-1].Number)
		case m.Reports[n-1].SentAt == nil:
			add("send", "", m.ReportDue, "Report %d is made and nobody has sent it.", m.Reports[n-1].Number)
		}
	}
	for _, r := range m.rows {
		open := slices.ContainsFunc(r.Asked, func(a Asked) bool { return a.Granted == nil })
		switch {
		case r.State == rule.Unclear && r.Line < 0:
			add("no_line", r.CallID, "", "Nobody can say which limit it has. %s Until this is settled it is in no percentage, and no report can be made.", r.Why)
		case r.State == rule.Unclear:
			add("unclear", r.CallID, "", "%s It counts as late until somebody settles it.", r.Why)
		case open:
			add("waiting", r.CallID, "", "The city was asked and has not answered.")
		case r.State == rule.Late && r.Busy && len(r.Asked) == 0 && r.AskBy >= today:
			add("overload", r.CallID, r.AskBy, "It was late by %s while so many calls came at once that the contract knows an overload. Somebody can ask the city to leave it out.", r.LateBy)
		case r.State == rule.Late && r.Over && len(r.Asked) == 0 && r.AskBy >= today:
			add("review", r.CallID, r.AskBy, "It took %s, longer than the contract ever allows. The city will want to know why.", r.Took)
		}
	}
	slices.SortStableFunc(m.Todo, func(a, z Todo) int {
		if (a.By == "") != (z.By == "") {
			if a.By == "" {
				return 1
			}
			return -1
		}
		return strings.Compare(a.By, z.By)
	})
}

func asked(ctx context.Context, q querier, agency, contract, call string) ([]Asked, error) {
	rows, err := q.Query(ctx, `SELECT e.exemption_id, call_id, cause, e.words, pause, asked_by, asked_at, a.granted, a.who, a.on_day::text, a.words, a.at FROM exemptions e
		LEFT JOIN LATERAL (SELECT * FROM answers x WHERE x.exemption_id=e.exemption_id ORDER BY seq DESC LIMIT 1) a ON true
		WHERE agency_id=$1 AND contract_id=$2 AND ($3='' OR call_id=$3) ORDER BY asked_at, e.exemption_id`, agency, contract, call)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Asked])
}

// Calls gives the calls of a period: all, or those of one line or state.
func (b *Book) Calls(ctx context.Context, agency, contract, period, state string, line int) ([]Row, error) {
	m, err := b.Month(ctx, agency, contract, period)
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for _, r := range m.rows {
		if (state == "" || r.State == state) && (line < 0 || r.Line == line) {
			out = append(out, r)
		}
	}
	return out, nil
}

// Life is everything that is known about one call: what each source said, who corrected what, and what the city allowed.
type Life struct {
	Row      Row               `json:"call"`
	Times    map[string]string `json:"times"`
	Changes  []rule.Change     `json:"changes"`
	Doubt    string            `json:"doubt"`
	Shorter  map[string]string `json:"or_shorter,omitempty"`
	Versions []Version         `json:"versions"`
	Fixes    []Fixed           `json:"corrections"`
}
type Version struct {
	Facts  Facts     `json:"facts"`
	Source string    `json:"source"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
}
type Fixed struct {
	Field string    `json:"field"`
	Was   string    `json:"was"`
	Value string    `json:"value"`
	Proof string    `json:"proof"`
	By    string    `json:"by"`
	At    time.Time `json:"at"`
}

func (b *Book) Life(ctx context.Context, agency, contract, call string) (*Life, error) {
	_, c, err := b.Set.contract(agency, contract)
	if err != nil {
		return nil, err
	}
	list, err := stand(ctx, b.DB, agency, contract, forever, call)
	if err != nil {
		return nil, err
	}
	if len(list) != 1 || call == "" {
		return nil, no(404, "not_found", "There is no such call.")
	}
	x := list[0]
	v := c.Judge(&x.Call, x.Grant, b.Now())
	rows, err := b.Calls(ctx, agency, contract, c.PeriodOf(v.Start), "", -1)
	if err != nil {
		return nil, err
	}
	n := slices.IndexFunc(rows, func(r Row) bool { return r.CallID == call })
	if n < 0 {
		return nil, no(404, "not_found", "There is no such call.")
	}
	local := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(c.Zone()).Format(time.RFC3339)
	}
	out := &Life{Row: rows[n], Changes: x.Changes, Doubt: x.Doubt, Times: map[string]string{"received": local(x.Received), "complete": local(x.Complete), "dispatched": local(x.Dispatched), "arrived": local(x.Arrived), "cancelled": local(x.Cancelled)}}
	q, err := b.DB.Query(ctx, `SELECT facts, source, by, at FROM versions WHERE agency_id=$1 AND contract_id=$2 AND call_id=$3 ORDER BY seq`, agency, contract, call)
	if err != nil {
		return nil, err
	}
	if out.Versions, err = pgx.CollectRows(q, pgx.RowToStructByPos[Version]); err != nil {
		return nil, err
	}
	if s := out.Versions[len(out.Versions)-1].Facts.Short; s != nil && x.Doubt != "" {
		out.Shorter = map[string]string{}
		for i, k := range []string{"received", "complete", "dispatched", "arrived", "cancelled"} {
			if s[i] != nil {
				out.Shorter[k] = local(*s[i])
			}
		}
	}
	if q, err = b.DB.Query(ctx, `SELECT field, was, value, proof, by, at FROM fixes WHERE agency_id=$1 AND contract_id=$2 AND call_id=$3 ORDER BY seq`, agency, contract, call); err != nil {
		return nil, err
	}
	out.Fixes, err = pgx.CollectRows(q, pgx.RowToStructByPos[Fixed])
	if out.Fixes == nil {
		out.Fixes = []Fixed{}
	}
	return out, err
}
