package desk

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/costs/calc"
)

// Answer settles a question about a month with words.
func (s *Service) Answer(ctx context.Context, w *Who, agency, month, question, answer string) error {
	if err := w.must(agency); err != nil {
		return err
	}
	if !goodMonth(month) || !text(answer, 3, 300) {
		return bad("no_answer", "Write a few words, at most 300 letters.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		l, err := t.load(month, month)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(l[0].Questions, func(q Question) bool { return q.Key == question })
		if i < 0 {
			return clash("settled", "This question is not there anymore. Something was added in the meantime.")
		}
		if l[0].Questions[i].Must {
			return clash("must_fix", "No words help here. Something has to be added first.")
		}
		if err := t.exec("INSERT INTO answers (agency_id, month, question, answer, who, at) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (agency_id, month, question) DO UPDATE SET answer=excluded.answer, who=excluded.who, at=excluded.at",
			agency, month, question, strings.TrimSpace(answer), w.Name, t.Now); err != nil {
			return err
		}
		return t.log(w.Name, "Answered: "+strings.TrimSpace(answer), month+", "+l[0].Questions[i].Text)
	})
}

// Approve says that a month is complete. seen is the fingerprint of what the person looked at.
func (s *Service) Approve(ctx context.Context, w *Who, agency, month, seen string) error {
	if err := w.must(agency); err != nil {
		return err
	}
	if !goodMonth(month) {
		return bad("bad_month", "Write the month as YYYY-MM.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		l, err := t.load(month, month)
		if err != nil {
			return err
		}
		m := l[0]
		switch {
		case m.State == Running:
			return clash("running", "This month is not over yet.")
		case m.State == Good:
			return nil // somebody was faster, or pressed twice
		case m.Open() > 0:
			return clash("questions", "%s still open.", many(m.Open(), "question is", "questions are"))
		case seen != m.hash:
			return clash("changed", "Something changed while you were looking. Look at the month again.")
		}
		n := 1
		if m.Approved != nil {
			n = m.Approved.Number + 1
		}
		if err := t.exec("INSERT INTO approvals (agency_id, month, number, hash, cost_cents, rides, who, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)", agency, month, n, m.hash, m.Done.Total, m.All.Rides, w.Name, t.Now); err != nil {
			return err
		}
		if err := t.log(w.Name, "Approved the month", fmt.Sprintf("%s: %s for %s, %s each", month, Dollars(m.Done.Total), many(m.All.Rides, "ride", "rides"), Dollars(m.PerRide()))); err != nil {
			return err
		}
		return t.queue()
	})
}

// Hash is what Approve wants to see again.
func (m *Month) Hash() string { return m.hash }

// Prices is the lowest price that brings back the cost, as facilities takes it.
type Prices struct {
	AgencyID string           `json:"agency_id"`
	Cost     map[string]int64 `json:"cost_cents"`
	Mile     int64            `json:"cost_mile_cents"`
	Rides    map[string]int   `json:"rides"` // how many each price rests on
	Months   []string         `json:"months"`
}

func (y *Year) prices() *Prices {
	p := &Prices{AgencyID: y.Agency.ID, Cost: map[string]int64{}, Mile: y.Floor.Mile, Rides: map[string]int{}, Months: []string{}}
	for k, v := range y.Floor.Base {
		if k != "A0130" { // a van is no ambulance, and has no place on an ambulance contract
			p.Cost[k], p.Rides[k] = v, y.Floor.Rides[k]
		}
	}
	for _, m := range y.Used {
		p.Months = append(p.Months, m.Month)
	}
	return p
}

// Prices says them from approved months only.
func (s *Service) Prices(ctx context.Context, agency string) (*Prices, error) {
	y, err := s.yearOf(ctx, agency, "")
	if err != nil {
		return nil, err
	}
	if !y.Sure {
		return nil, clash("not_approved", "No month of the last twelve is approved, so there is no cost to rely on.")
	}
	return y.prices(), nil
}

func (t *Tx) queue() error {
	y, err := t.year("")
	if err != nil || !y.Sure {
		return err
	}
	b, err := json.Marshal(y.prices())
	if err != nil {
		return err
	}
	return t.exec("INSERT INTO sends (agency_id, body, next_at) VALUES ($1,$2,$3) ON CONFLICT (agency_id) DO UPDATE SET body=excluded.body, next_at=excluded.next_at, sent_at=NULL, tries=0, trouble=''", t.Agency.ID, b, t.Now)
}

// Sender hands the prices to another part. An error that is a *Problem means it said no for good.
type Sender func(ctx context.Context, body []byte, agency string) error

// Round sends what waits. It says how many it sent.
func (s *Service) Round(ctx context.Context) (n int, err error) {
	if s.Send == nil {
		return 0, nil
	}
	l, err := s.Agencies(ctx)
	if err != nil {
		return 0, err
	}
	for _, a := range l {
		err = errors.Join(err, s.In(ctx, a.ID, func(t *Tx) error {
			var body []byte
			var tries int
			e := t.QueryRow(ctx, "SELECT body, tries FROM sends WHERE agency_id=$1 AND sent_at IS NULL AND next_at <= $2 FOR UPDATE SKIP LOCKED", a.ID, t.Now).Scan(&body, &tries)
			if e == pgx.ErrNoRows {
				return nil
			}
			if e != nil {
				return e
			}
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if e = s.Send(c, body, a.ID); e == nil {
				n++
				return t.exec("UPDATE sends SET sent_at=$2, trouble='' WHERE agency_id=$1", a.ID, t.Now)
			}
			wait := min(6*time.Hour, time.Minute<<min(tries, 9))
			return t.exec("UPDATE sends SET tries=tries+1, next_at=$2, trouble=$3 WHERE agency_id=$1", a.ID, t.Now.Add(wait), cut(e.Error(), 300))
		}))
	}
	return n, err
}

func cut(s string, n int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Sent says how the prices got on, in words. Empty when nothing was ever sent.
func (s *Service) Sent(ctx context.Context, agency string) (say string, err error) {
	if s.Send == nil {
		return "", nil
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		var at *time.Time
		var trouble string
		e := t.QueryRow(ctx, "SELECT sent_at, trouble FROM sends WHERE agency_id=$1", agency).Scan(&at, &trouble)
		switch {
		case e == pgx.ErrNoRows:
			return nil
		case e != nil:
			return e
		case at != nil:
			say = "The facilities part has these prices since " + at.In(t.Now.Location()).Format("Jan 2, 3:04 PM") + "."
		case trouble != "":
			say = "The facilities part did not take these prices yet: " + trouble
		default:
			say = "These prices go to the facilities part within a minute."
		}
		return nil
	})
	return say, err
}

// ReadFile reads costs from a spreadsheet file with a first row of names: month, kind, amount, and if you like
// ambulances, months, share and note. It says everything that is wrong at once, by row.
func ReadFile(r io.Reader) ([]Line, error) {
	c := csv.NewReader(r)
	c.FieldsPerRecord, c.TrimLeadingSpace = -1, true
	rows, err := c.ReadAll()
	if err != nil {
		return nil, bad("bad_file", "The file cannot be read: %s. Save it as CSV and try again.", cut(err.Error(), 200))
	}
	if len(rows) < 2 {
		return nil, bad("bad_file", "The file has no costs. The first row holds the names of the columns.")
	}
	if len(rows) > 5001 {
		return nil, bad("bad_file", "The file has more than 5,000 rows. Send it in parts.")
	}
	at := map[string]int{}
	for i, h := range rows[0] {
		at[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, need := range []string{"month", "kind", "amount"} {
		if _, ok := at[need]; !ok {
			return nil, bad("bad_file", "There is no column called %s.", need)
		}
	}
	byWords := map[string]string{}
	for _, k := range slices.Concat(calc.Kinds, calc.Incomes) {
		byWords[strings.ToLower(k.Key)], byWords[strings.ToLower(k.Words)] = k.Key, k.Key
	}
	var out []Line
	var faults []string
	for n, row := range rows[1:] {
		get := func(k string) string {
			if i, ok := at[k]; ok && i < len(row) {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		if strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		l, why := Line{ID: "x", First: get("month"), Pool: get("ambulances"), Note: get("note"), Months: 1}, ""
		if t, e := time.Parse("1/2006", l.First); e == nil {
			l.First = t.Format("2006-01")
		}
		var ok bool
		if l.Kind, ok = byWords[strings.ToLower(get("kind"))]; !ok {
			why = fmt.Sprintf("we do not know the kind %q", cut(get("kind"), 60))
		}
		var e error
		if l.Cents, e = Cents(get("amount")); e != nil && why == "" {
			why = e.Error()
		}
		if v := get("months"); v != "" && why == "" {
			if l.Months, e = strconv.Atoi(v); e != nil || l.Months < 1 {
				why = "months must be a whole number"
			}
		}
		if v := strings.TrimSuffix(get("share"), "%"); v != "" && why == "" {
			f, e := Cents(v)
			if e != nil || f < 0 || f > 10000 {
				why = "share must be 0 to 100 percent"
			}
			l.ShareBps = new(int(f))
		}
		if why == "" {
			why = checkLine(&l)
		}
		if why != "" {
			faults = append(faults, fmt.Sprintf("Row %d: %s.", n+2, why))
			continue
		}
		out = append(out, l)
	}
	if len(faults) > 0 {
		more := ""
		if len(faults) > 10 {
			more = fmt.Sprintf(" And %d more rows.", len(faults)-10)
			faults = faults[:10]
		}
		return nil, bad("bad_file", "Nothing was taken in. %s%s", strings.Join(faults, " "), more)
	}
	if len(out) == 0 {
		return nil, bad("bad_file", "The file has no costs.")
	}
	return out, nil
}

// Cents reads dollars as people write them, such as $1,250.50 or (300).
func Cents(s string) (int64, error) {
	x := strings.NewReplacer("$", "", ",", "", " ", "").Replace(s)
	sign := int64(1)
	if strings.HasPrefix(x, "(") && strings.HasSuffix(x, ")") {
		sign, x = -1, x[1:len(x)-1]
	}
	if strings.HasPrefix(x, "-") {
		sign, x = -sign, x[1:]
	}
	whole, part, dot := strings.Cut(x, ".")
	fault := fmt.Errorf("%q is not an amount in dollars", cut(s, 40))
	digits := func(s string) bool {
		return !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	}
	if whole == "" && part == "" || !digits(whole) || !digits(part) || len(whole) > 12 || dot && len(part) > 2 {
		return 0, fault
	}
	n, _ := strconv.ParseInt("0"+whole, 10, 64)
	c, _ := strconv.ParseInt((part + "00")[:2], 10, 64)
	return sign * (n*100 + c), nil
}
