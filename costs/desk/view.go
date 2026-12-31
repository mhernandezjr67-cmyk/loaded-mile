package desk

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/costs/calc"
)

// Months counts months: it moves m by n.
func Months(m string, n int) string {
	t, _ := time.Parse("2006-01", m)
	return t.AddDate(0, n, 0).Format("2006-01")
}

func apart(a, b string) int {
	x, _ := time.Parse("2006-01", a)
	y, _ := time.Parse("2006-01", b)
	return (y.Year()-x.Year())*12 + int(y.Month()) - int(x.Month())
}

// Question is something about a month that looks wrong or is missing. A person fixes it or says why it is right.
type Question struct {
	Key    string `json:"question"`
	Text   string `json:"text"`
	Answer string `json:"answer,omitempty"`
	By     string `json:"answered_by,omitempty"`
	// Must says that no answer helps: without it a month cannot be spread.
	Must bool `json:"must_be_fixed"`
}

// The states of a month.
const (
	Running = "running" // it is not over yet
	Asking  = "asking"  // questions are open
	Ready   = "ready"   // a person can approve it
	Good    = "approved"
	Changed = "changed" // something changed after it was approved
)

// Month is one month of an agency, worked out.
type Month struct {
	Month     string
	State     string
	Lines     []Line           // every one with a share in this month, also the ones taken back
	Part      map[string]int64 // of each line that counts: what falls on this month and on ambulances
	In        calc.Month
	Done      *calc.Done
	All       *calc.Sum
	Income    int64
	Questions []Question
	Approved  *Approval
	hash      string
	answers   map[string]Question
}

// Approval is a person's word that a month is complete.
type Approval struct {
	Number int
	Hash   string
	Cost   int64
	Rides  int
	Who    string
	At     time.Time
}

// PerRide is what a ride cost on average.
func (m *Month) PerRide() int64 { return calc.Avg(m.Done.Total, m.All.Rides) }

// Open counts the questions nobody has settled.
func (m *Month) Open() (n int) {
	for _, q := range m.Questions {
		if q.Answer == "" {
			n++
		}
	}
	return n
}

// load works out the months from first to last. It reads six months more, to know what is usual.
func (t *Tx) load(first, last string) ([]*Month, error) {
	from := Months(first, -6)
	var out []*Month
	by := map[string]*Month{}
	for m := from; m <= last; m = Months(m, 1) {
		x := &Month{Month: m, Part: map[string]int64{}, In: calc.Month{Duty: map[string]int64{}}, answers: map[string]Question{}}
		out = append(out, x)
		by[m] = x
	}
	id := t.Agency.ID
	rows, err := t.Query(t.ctx, "SELECT month, pool, sum(minutes)::bigint FROM duties WHERE agency_id=$1 AND month BETWEEN $2 AND $3 AND NOT gone GROUP BY 1, 2", id, from, last)
	if err != nil {
		return nil, err
	}
	var month, pool string
	var minutes int64
	if _, err := pgx.ForEachRow(rows, []any{&month, &pool, &minutes}, func() error { by[month].In.Duty[pool] = minutes; return nil }); err != nil {
		return nil, err
	}
	rows, err = t.Query(t.ctx, `SELECT month, trip_id, pool, level, minutes, miles, empty_miles, payer, contract, charge_cents, paid_cents, open_cents FROM trips
		WHERE agency_id=$1 AND month BETWEEN $2 AND $3 AND NOT gone ORDER BY trip_id`, id, from, last)
	if err != nil {
		return nil, err
	}
	var c calc.Call
	if _, err := pgx.ForEachRow(rows, []any{&month, &c.ID, &c.Pool, &c.Level, &c.Minutes, &c.Miles, &c.Empty, &c.Payer, &c.Contract, &c.Charge, &c.Paid, &c.Open}, func() error {
		by[month].In.Calls = append(by[month].In.Calls, c)
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = t.Query(t.ctx, `SELECT line_id, version, kind, pool, cents, first_month, months, share_bps, note, source, who, at, undone_by, undone_at, undone_why FROM lines
		WHERE agency_id=$1 AND first_month <= $3 AND to_char((first_month || '-01')::date + make_interval(months => months - 1), 'YYYY-MM') >= $2 ORDER BY at, line_id`, id, from, last)
	if err != nil {
		return nil, err
	}
	lines, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (l Line, err error) {
		share := 0
		err = r.Scan(&l.ID, &l.Version, &l.Kind, &l.Pool, &l.Cents, &l.First, &l.Months, &share, &l.Note, &l.Source, &l.Who, &l.At, &l.UndoneBy, &l.UndoneAt, &l.UndoneWhy)
		l.ShareBps, l.At = &share, l.At.In(t.Now.Location())
		return l, err
	})
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		parts := calc.ByMonth(l.Cents, l.Months, l.Share())
		for i, cents := range parts {
			m := by[Months(l.First, i)]
			if m == nil {
				continue
			}
			m.Lines = append(m.Lines, l)
			if l.UndoneBy != nil {
				continue
			}
			m.Part[l.ID] = cents
			if l.Income() {
				m.Income += cents
			} else {
				m.In.Lines = append(m.In.Lines, calc.Line{Kind: l.Kind, Pool: l.Pool, Cents: cents})
			}
		}
	}
	rows, err = t.Query(t.ctx, "SELECT month, question, answer, who FROM answers WHERE agency_id=$1 AND month BETWEEN $2 AND $3", id, from, last)
	if err != nil {
		return nil, err
	}
	var q Question
	if _, err := pgx.ForEachRow(rows, []any{&month, &q.Key, &q.Answer, &q.By}, func() error { by[month].answers[q.Key] = q; return nil }); err != nil {
		return nil, err
	}
	rows, err = t.Query(t.ctx, "SELECT DISTINCT ON (month) month, number, hash, cost_cents, rides, who, at FROM approvals WHERE agency_id=$1 AND month BETWEEN $2 AND $3 ORDER BY month, number DESC", id, from, last)
	if err != nil {
		return nil, err
	}
	var a Approval
	if _, err := pgx.ForEachRow(rows, []any{&month, &a.Number, &a.Hash, &a.Cost, &a.Rides, &a.Who, &a.At}, func() error {
		b := a
		b.At = b.At.In(t.Now.Location())
		by[month].Approved = &b
		return nil
	}); err != nil {
		return nil, err
	}
	var paid *string // the last day of pay that the hours part has sent, when it is read at all
	if err := t.QueryRow(t.ctx, "SELECT max(until) FROM sources WHERE agency_id=$1 AND name='hours'", id).Scan(&paid); err != nil {
		return nil, err
	}
	now := t.Now.Format("2006-01")
	for i, m := range out {
		m.Done = calc.Work(&m.In)
		m.All = &calc.Sum{Name: m.Month}
		for j := range m.In.Calls {
			c := &m.In.Calls[j]
			m.All.Add(c, m.Done.Of[c.ID])
		}
		m.All.Judge()
		m.hash = fingerprint(m)
		m.ask(out[max(0, i-6):i])
		m.unpaid(paid)
		switch {
		case m.Month >= now:
			m.State = Running
		case m.Approved != nil && m.Approved.Hash == m.hash:
			m.State = Good
		case m.Approved != nil:
			m.State = Changed
		case m.Open() > 0:
			m.State = Asking
		default:
			m.State = Ready
		}
	}
	return out[6:], nil
}

// fingerprint changes when anything does that the cost of a ride depends on. Money that comes in later does not count.
func fingerprint(m *Month) string {
	h := sha256.New()
	e := json.NewEncoder(h)
	pools := slices.Sorted(maps.Keys(m.In.Duty))
	for _, p := range pools {
		e.Encode([]any{p, m.In.Duty[p]}) //nolint:errcheck // a hash takes everything
	}
	for _, c := range m.In.Calls {
		e.Encode([]any{c.ID, c.Pool, c.Level, c.Minutes, c.Miles, c.Empty, c.Contract, c.Charge}) //nolint:errcheck // as above
	}
	for _, id := range slices.Sorted(maps.Keys(m.Part)) {
		i := slices.IndexFunc(m.Lines, func(l Line) bool { return l.ID == id })
		e.Encode([]any{id, m.Lines[i].Kind, m.Lines[i].Pool, m.Part[id]}) //nolint:errcheck // as above
	}
	return hex.EncodeToString(h.Sum(nil))
}

func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

// ask finds what looks wrong or is missing, next to the months before.
func (m *Month) ask(before []*Month) {
	put := func(must bool, key, text string, a ...any) {
		q := Question{Key: key, Text: fmt.Sprintf(text, a...), Must: must}
		if x, ok := m.answers[key]; ok && !must {
			q.Answer, q.By = x.Answer, x.By
		}
		m.Questions = append(m.Questions, q)
	}
	if len(m.In.Calls) == 0 && len(m.In.Lines) == 0 {
		put(true, "nothing", "There are no rides and no costs for this month yet.")
		return
	}
	if m.All.Rides == 0 {
		put(true, "no_rides", "No ride with a patient is here for this month, so nothing can carry its cost.")
	}
	byKind := func(x *Month) map[string]int64 {
		out := map[string]int64{}
		for _, l := range x.In.Lines {
			out[l.Kind] += l.Cents
		}
		return out
	}
	have := byKind(m)
	var past []map[string]int64
	for _, b := range before {
		if len(b.In.Lines) > 0 {
			past = append(past, byKind(b))
		}
	}
	for _, k := range calc.Kinds {
		var seen []int64
		for _, p := range past {
			if v, ok := p[k.Key]; ok {
				seen = append(seen, v)
			}
		}
		v, ok := have[k.Key]
		switch {
		case !ok && k.Monthly:
			put(false, "missing "+k.Key, "%s: nothing is written down. Every agency has this every month.", k.Words)
		case !ok && len(seen) >= 2 && len(seen)*2 > len(past):
			put(false, "missing "+k.Key, "%s: nothing is written down, and most months before had it.", k.Words)
		case ok && len(seen) >= 3:
			slices.Sort(seen)
			usual := seen[len(seen)/2]
			if off := v - usual; max(off, -off) > 50000 && (v > usual*2 || v*2 < usual) {
				put(false, "amount "+k.Key, "%s: %s, and a usual month has %s.", k.Words, Dollars(v), Dollars(usual))
			}
		}
	}
	for _, p := range m.Done.Pools {
		switch {
		case p.Duty == 0 && p.Calls > 0:
			put(false, "no duty "+p.Name, "The %s ambulances went to %s, but no hours on duty are here for them.", p.Name, many(p.Calls, "call", "calls"))
		case p.Overrun:
			put(false, "overrun "+p.Name, "The %s ambulances were on calls for %s hours, longer than the %s hours they were on duty.", p.Name, Hours(p.Busy), Hours(p.Duty))
		}
	}
	noTime, noMiles := 0, 0
	for i := range m.In.Calls {
		c := &m.In.Calls[i]
		if c.Minutes == 0 {
			noTime++
		}
		if c.Carried() && c.Miles == 0 {
			noMiles++
		}
	}
	if n := len(m.In.Calls); noTime*20 > n {
		put(false, "no_time", "%s have no time on the call, so others carry their share of the crews.", many(noTime, "call", "calls"))
	}
	if noMiles*20 > m.All.Rides {
		put(false, "no_miles", "%s have no miles, so others carry their fuel.", many(noMiles, "ride", "rides"))
	}
	for _, l := range m.In.Lines {
		if l.Pool != "" && !slices.ContainsFunc(m.In.Calls, func(c calc.Call) bool { return c.Pool == l.Pool }) && m.In.Duty[l.Pool] == 0 {
			key := "pool " + l.Pool
			if !slices.ContainsFunc(m.Questions, func(q Question) bool { return q.Key == key }) {
				put(false, key, "A cost is for the %q ambulances, and there are none of that name this month. All rides carry it.", l.Pool)
			}
		}
	}
}

// unpaid asks when the hours part has not sent the pay of the whole month.
func (m *Month) unpaid(until *string) {
	last, err := time.Parse(time.DateOnly, Months(m.Month, 1)+"-01")
	if until == nil || err != nil || *until >= last.AddDate(0, 0, -1).Format(time.DateOnly) || len(m.In.Calls) == 0 {
		return
	}
	q := Question{Key: "pay until " + *until, Text: "No pay period of this month is approved yet, so its pay is missing."}
	if d, err := time.Parse(time.DateOnly, *until); err == nil && *until >= m.Month+"-01" {
		q.Text = "Pay is here only up to " + d.Format("January 2") + ". The next pay period is not approved yet."
	}
	if x, ok := m.answers[q.Key]; ok {
		q.Answer, q.By = x.Answer, x.By
	}
	m.Questions = append(m.Questions, q)
}

// Hours writes minutes as hours.
func Hours(m int64) string {
	s := fmt.Sprintf("%.1f", float64(m)/60)
	s = strings.TrimSuffix(s, ".0")
	if i := strings.IndexByte(s+".", '.'); i > 3 {
		s = s[:i-3] + "," + s[i-3:]
	}
	return s
}

// Year is up to twelve months together.
type Year struct {
	Agency *Agency
	Months []*Month // every month shown, oldest first
	Used   []*Month // the ones the answers rest on
	// Sure says that all of them are approved. Otherwise no approved month is there, and all that are over count.
	Sure      bool
	All       *calc.Sum
	Cost      int64
	Income    int64
	Even      calc.Even
	Pools     []Pool
	Contracts []*calc.Sum
	Payers    []*calc.Sum
	Levels    []*calc.Sum
	Floor     *calc.Floor
	calls     []calc.Call
	of        map[string]*calc.Cost
}

// Pool is a group of ambulances over the months.
type Pool struct {
	calc.Pool
	BusyBps int64 `json:"busy_bps"`
	BestBps int64 `json:"busiest_month_bps"`
	terms   calc.Terms
}

// PerRide is what a ride cost on average.
func (y *Year) PerRide() int64 { return calc.Avg(y.Cost, y.All.Rides) }

// year loads the twelve months up to last, which is the newest one that is over when it is empty.
func (t *Tx) year(last string) (*Year, error) {
	if last == "" {
		last = Months(t.Now.Format("2006-01"), -1)
	}
	months, err := t.load(Months(last, -11), last)
	if err != nil {
		return nil, err
	}
	y := &Year{Agency: t.Agency, Months: months, All: &calc.Sum{Name: "all"}, of: map[string]*calc.Cost{}}
	for _, m := range months {
		if m.State == Good {
			y.Used = append(y.Used, m)
		}
	}
	y.Sure = len(y.Used) > 0
	if !y.Sure {
		for _, m := range months {
			if m.State != Running && m.All.Rides > 0 && len(m.In.Lines) > 0 {
				y.Used = append(y.Used, m)
			}
		}
	}
	y.sum()
	return y, nil
}

func (y *Year) sum() {
	pools := map[string]*Pool{}
	var mileCents, tenths, things, billing, charge, hours, overhead int64
	for _, m := range y.Used {
		y.Cost += m.Done.Total
		y.Income += m.Income
		for i := range m.In.Calls {
			c := &m.In.Calls[i]
			y.All.Add(c, m.Done.Of[c.ID])
			y.calls = append(y.calls, *c)
			if x := m.Done.Of[c.ID]; x != nil {
				y.of[c.ID] = x
			}
			tenths += c.Miles + c.Empty
			charge += c.Charge
		}
		for _, p := range m.Done.Pools {
			q := pools[p.Name]
			if q == nil {
				q = &Pool{Pool: calc.Pool{Name: p.Name}}
				pools[p.Name] = q
			}
			q.Hourly += p.Hourly * p.Duty // an average by hours, below
			q.Duty += p.Duty
			q.Busy += p.Busy
			q.Calls += p.Calls
			q.Rides += p.Rides
			q.Hours += p.Hours
			hours += p.Hours
			q.Overrun = q.Overrun || p.Overrun
			if p.Duty > 0 {
				q.BestBps = max(q.BestBps, min(10000, p.Busy*10000/p.Duty))
			}
		}
		for _, l := range m.In.Lines {
			k, _ := calc.KindOf(l.Kind)
			switch {
			case k.By == calc.ByMiles && k.Goes == calc.WithRide:
				mileCents += l.Cents
			case k.By == calc.ByRides:
				things += l.Cents
			case k.By == calc.ByCharge:
				billing += l.Cents
			case k.By != calc.ByHours:
				overhead += l.Cents
			}
		}
	}
	y.All.Judge()
	y.Even = calc.EvenOf(y.All, y.Income, len(y.Used))
	y.Contracts = slices.DeleteFunc(calc.By(y.calls, y.of, func(c *calc.Call) string { return c.Contract }), func(s *calc.Sum) bool { return s.Name == "" })
	y.Payers = slices.DeleteFunc(calc.By(y.calls, y.of, func(c *calc.Call) string { return cmp.Or(c.Payer, "Not known") }), func(s *calc.Sum) bool { return s.Rides == 0 })
	y.Levels = slices.DeleteFunc(calc.By(y.calls, y.of, func(c *calc.Call) string { return c.Level }), func(s *calc.Sum) bool { return s.Name == "" })
	y.Floor = calc.FloorOf(y.calls, y.of)
	months := int64(max(1, len(y.Used)))
	for _, n := range slices.Sorted(maps.Keys(pools)) {
		p := pools[n]
		if p.Duty > 0 {
			p.Hourly = calc.Avg(p.Hourly, int(p.Duty))
			p.BusyBps = min(10000, p.Busy*10000/p.Duty)
		}
		p.terms = calc.Terms{Duty: p.Duty / months, Busy: min(p.Busy, p.Duty) / months, Best: p.BestBps, Hourly: p.Hourly}
		div := func(a, mul, b int64) int64 {
			if b == 0 {
				return 0
			}
			return calc.Avg(max(0, a)*mul, int(b))
		}
		p.terms.MileTenths = div(mileCents, 1000, tenths)
		p.terms.Things = div(things, 1, int64(y.All.Rides))
		p.terms.ChargeBps = min(5000, div(billing, 10000, charge))
		p.terms.EmptyCalls = div(int64(p.Calls-p.Rides), 1000, int64(p.Rides))
		p.terms.PerMinute = div(p.Hours, 1000, p.Busy)
		p.terms.OverheadBps = div(overhead, 10000, mileCents+things+billing+hours)
		y.Pools = append(y.Pools, *p)
	}
}

// Year answers for the twelve months up to last.
func (s *Service) Year(ctx context.Context, w *Who, agency, last string) (y *Year, err error) {
	if err := w.must(agency); err != nil {
		return nil, err
	}
	return s.yearOf(ctx, agency, last)
}

func (s *Service) yearOf(ctx context.Context, agency, last string) (y *Year, err error) {
	if last != "" && !goodMonth(last) {
		return nil, bad("bad_month", "Write the month as YYYY-MM.")
	}
	err = s.In(ctx, agency, func(t *Tx) error { y, err = t.year(last); return err })
	return y, err
}

// Of finds one month of an agency.
func (s *Service) Of(ctx context.Context, w *Who, agency, month string) (m *Month, a *Agency, err error) {
	if err := w.must(agency); err != nil {
		return nil, nil, err
	}
	return s.monthOf(ctx, agency, month)
}

func (s *Service) monthOf(ctx context.Context, agency, month string) (m *Month, a *Agency, err error) {
	if !goodMonth(month) {
		return nil, nil, bad("bad_month", "Write the month as YYYY-MM.")
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		l, err := t.load(month, month)
		if err != nil {
			return err
		}
		m, a = l[0], t.Agency
		return nil
	})
	return m, a, err
}

// YearFor is Year for another program.
func (s *Service) YearFor(ctx context.Context, agency, last string) (*Year, error) {
	return s.yearOf(ctx, agency, last)
}

// MonthFor is Of for another program.
func (s *Service) MonthFor(ctx context.Context, agency, month string) (*Month, error) {
	m, _, err := s.monthOf(ctx, agency, month)
	return m, err
}

// Ride is one call with its cost.
type Ride struct {
	Trip  calc.Call
	Month string
	Day   string
	Cost  *calc.Cost // nil when nobody was carried
	State string
}

// Ride explains one ride.
func (s *Service) Ride(ctx context.Context, w *Who, agency, trip string) (r *Ride, a *Agency, err error) {
	if err := w.must(agency); err != nil {
		return nil, nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		var month, day string
		err := t.QueryRow(ctx, "SELECT month, day::text FROM trips WHERE agency_id=$1 AND trip_id=$2 AND NOT gone", agency, trip).Scan(&month, &day)
		if err == pgx.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		l, err := t.load(month, month)
		if err != nil {
			return err
		}
		m := l[0]
		i := slices.IndexFunc(m.In.Calls, func(c calc.Call) bool { return c.ID == trip })
		r, a = &Ride{Trip: m.In.Calls[i], Month: month, Day: day, Cost: m.Done.Of[trip], State: m.State}, t.Agency
		return nil
	})
	return r, a, err
}

// Rides lists the rides behind a number, the ones that lost most first.
func (y *Year) Rides(what, name string) []Ride {
	var out []Ride
	for _, m := range y.Used {
		for _, c := range m.In.Calls {
			if c.Carried() && (what == "contract" && c.Contract == name || what == "payer" && cmp.Or(c.Payer, "Not known") == name || what == "level" && c.Level == name) {
				out = append(out, Ride{Trip: c, Month: m.Month, Cost: m.Done.Of[c.ID], State: m.State})
			}
		}
	}
	slices.SortFunc(out, func(a, b Ride) int {
		return cmp.Or(cmp.Compare(b2(b.Trip.Open == 0), b2(a.Trip.Open == 0)), cmp.Compare(a.Trip.Paid-a.Cost.All, b.Trip.Paid-b.Cost.All), cmp.Compare(a.Trip.ID, b.Trip.ID))
	})
	return out
}

func b2(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// Weigh says what a contract would do.
func (y *Year) Weigh(o *calc.Offer) (*calc.Answer, error) {
	switch {
	case len(y.Used) == 0:
		return nil, clash("no_months", "No month with rides and costs is here yet, so there is nothing to work it out from.")
	case !slices.Contains(calc.Levels, o.Level):
		return nil, bad("bad_level", "level must be %s.", strings.Join(calc.Levels, ", "))
	case o.Rides < 1 || o.Rides > 100000 || o.Miles < 0 || o.Miles > 100000 || o.Empty < 0 || o.Empty > 100000 || o.Minutes < 1 || o.Minutes > 10000 || o.Base < 0 || o.Base > 100_000_00 || o.Mile < 0 || o.Mile > 10_000_00:
		return nil, bad("bad_offer", "Rides must be 1 to 100,000 a month, miles up to 10,000, minutes 1 to 10,000, and the prices up to $100,000 a ride and $10,000 a mile.")
	}
	i := slices.IndexFunc(y.Pools, func(p Pool) bool { return p.Name == o.Pool })
	if i < 0 {
		return nil, bad("bad_pool", "There are no ambulances called %q in these months.", o.Pool)
	}
	return calc.Weigh(o, &y.Pools[i].terms), nil
}
