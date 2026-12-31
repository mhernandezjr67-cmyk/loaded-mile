package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/world"
)

// ledgerScore is how the ledger part closed the joined program's months, held
// against the world's own bank and the cards patients paid with.
type ledgerScore struct {
	Months   int     `json:"months_closed"`
	Refused  []Count `json:"refused"`
	Late     int     `json:"events_that_came_after_their_month_was_closed"`
	Banked   int64   `json:"deposits_in_the_bank_cents"`
	Booked   int64   `json:"deposits_in_the_journals_cents"`
	Cards    int64   `json:"card_payments_cents"`
	CardsIn  int64   `json:"card_payments_in_the_journals_cents"`
	Differ   []Count `json:"months_that_differ_from_the_bank"`
	Unequal  int     `json:"journals_that_do_not_balance"`
	Bases    int     `json:"books_where_accrual_and_cash_disagree"`
	Patients int     `json:"files_that_name_a_patient"`
}

// reportScore holds the reports part against what payers and patients really did.
type reportScore struct {
	Numbers int     `json:"numbers_compared"`
	Right   int     `json:"numbers_right"`
	Wrong   []Count `json:"wrong"`
	Past    int     `json:"numbers_of_a_past_day_asked_again_later"`
	Changed []Count `json:"of_those_changed"`
	Check   []Count `json:"its_own_check_failed"`
}

type journal struct {
	Lines []struct {
		No      string `json:"journal_no"`
		Date    string `json:"date"`
		Account string `json:"account"`
		Debit   int64  `json:"debit_cents"`
		Credit  int64  `json:"credit_cents"`
	} `json:"lines"`
	Balances []struct {
		Account string `json:"account"`
		Closing int64  `json:"closing_cents"`
	} `json:"balances"`
	Late     int   `json:"late_events"`
	Deposits int64 `json:"bank_deposits_cents"`
}

// accountant closes months with the ledger part and reads the reports part's
// reports while the joined program is running, as an agency would.
type accountant struct {
	j                          *joined
	ledger, reports, dir, repo string
	env                        []string
	db                         *pgxpool.Pool
	l                          *ledgerScore
	r                          *reportScore
	refused, differ, wrong     moveList
	changed, check             moveList
	cards                      map[string]int64 // agency and month
	closed                     []string
	early                      map[string][]byte // reports made on a day, to be asked for again
	ahead                      map[string]bool   // months that are still to come on the computer's own calendar
}

func newList() moveList { return moveList{map[string]int{}, map[string]string{}} }

func (j *joined) hireAccountant(ctx context.Context, repo, dir, dsn, setup string) (*accountant, error) {
	a := &accountant{j: j, dir: filepath.Join(dir, "accountant"), repo: repo, l: &ledgerScore{}, r: &reportScore{}, refused: newList(), differ: newList(), wrong: newList(), changed: newList(), check: newList(), cards: map[string]int64{}, early: map[string][]byte{}, ahead: map[string]bool{},
		env: []string{"DATABASE_URL=" + dsn + "?sslmode=disable", "APP_DATABASE_URL=" + dsn + "?sslmode=disable", "APP_SETUP=" + setup}}
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return nil, err
	}
	a.ledger, a.reports = filepath.Join(a.dir, "ledger"), filepath.Join(a.dir, "reports")
	for name, bin := range map[string]string{"ledger": a.ledger, "reports": a.reports} {
		if out, err := command(filepath.Join(repo, name), nil, "go", "build", "-o", bin, "."); err != nil {
			return nil, fmt.Errorf("the %s part does not build: %s", name, lastLines(out, 3))
		}
	}
	var err error
	a.db, err = pgxpool.New(ctx, dsn+"?sslmode=disable")
	return a, err
}

// settle makes everything booked so far a day old. The ledger waits ten real
// minutes for slow saves, and here a month passes in seconds.
func (a *accountant) settle(ctx context.Context) error {
	c, err := a.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	_, err = c.Exec(ctx, `BEGIN; SET LOCAL session_replication_role = replica; UPDATE app.txns SET saved_at = saved_at - interval '1 day' WHERE saved_at > now() - interval '12 hours'; COMMIT`)
	return err
}

// day is called every evening. On the third of a month the month before is closed.
func (a *accountant) day(ctx context.Context, day string) error {
	if strings.HasSuffix(day, "-03") {
		if m := world.AddDays(day, -5)[:7]; m >= a.j.r.From[:7] {
			if err := a.close(ctx, m); err != nil {
				return err
			}
		}
	}
	if strings.HasSuffix(day, "-20") {
		for _, id := range a.j.r.Agencies {
			b, err := a.report(ctx, id, world.AddDays(day, -1))
			if err != nil {
				return err
			}
			if b != nil {
				a.early[id+"|"+world.AddDays(day, -1)] = b
			}
		}
	}
	return nil
}

func (a *accountant) close(ctx context.Context, month string) error {
	if err := a.settle(ctx); err != nil {
		return err
	}
	a.closed = append(a.closed, month)
	for _, id := range a.j.r.Agencies {
		for basis, m := range map[string]string{"accrual": "accounts.json", "cash": "accounts-cash.json"} {
			at := filepath.Join(a.dir, basis)
			out, err := commandContext(ctx, a.dir, a.env, a.ledger, "close", "-agency", id, "-month", month, "-map", filepath.Join(a.repo, "ledger", "examples", m), "-data", filepath.Join(at, "data"), "-out", filepath.Join(at, "out"))
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil && strings.Contains(out, "is not over yet") { // it goes by the computer's own calendar, and this one runs ahead
				a.ahead[id+" "+month] = true
			} else if err != nil && !strings.Contains(out, "hold nothing for") {
				a.refused.add(basis+": "+lastLines(out, 1), id+" "+month)
			}
		}
	}
	return nil
}

// report reads one report through the part's own page, started for a moment.
func (a *accountant) report(ctx context.Context, id, day string) ([]byte, error) {
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	end, err := launch(ctx, "reports", a.dir, addr, a.env, a.reports, "serve", "-addr", addr)
	if err != nil {
		return nil, err
	}
	defer end(false)
	var raw json.RawMessage
	for limit := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) { // it reads the books when it starts
		at := "http://" + addr + "/v1/report?agency_id=" + id + "&from=" + a.j.r.From
		if day != "" {
			at += "&as_of=" + day + "&to=" + day
		}
		err := getJSON(at, &raw)
		if err == nil {
			return raw, nil
		}
		if strings.Contains(err.Error(), "too_late") { // nothing was booked since
			return nil, nil
		}
		if time.Now().After(limit) {
			a.wrong.add("no report", id+" "+day+": "+err.Error())
			return nil, nil
		}
	}
}

type tile struct {
	Trips int   `json:"trips"`
	Cents int64 `json:"cents"`
}

// finish closes what is left and holds everything against the truth.
func (a *accountant) finish(ctx context.Context) error {
	j := a.j
	for m := j.r.From[:7]; m < j.day[:7]; m = world.AddDays(m+"-28", 5)[:7] {
		if len(a.closed) == 0 || m > a.closed[len(a.closed)-1] {
			if err := a.close(ctx, m); err != nil {
				return err
			}
		}
	}
	for _, id := range j.r.Agencies {
		bank, seen := map[string]int64{}, map[any]bool{}
		for _, d := range j.deposits[id] {
			if seen[d["deposit_id"]] || d["date"].(string)[:7] > a.closed[len(a.closed)-1] || a.ahead[id+" "+d["date"].(string)[:7]] { // told again, with its number
				continue
			}
			seen[d["deposit_id"]] = true
			bank[d["date"].(string)[:7]] += d["amount_cents"].(int64)
			a.l.Banked += d["amount_cents"].(int64)
		}
		end := map[string][2]int64{}
		for _, basis := range []string{"accrual", "cash"} {
			var last journal
			for _, m := range a.closed {
				b, err := os.ReadFile(filepath.Join(a.dir, basis, "data", id, m+".json"))
				if err != nil {
					if bank[m] != 0 && !a.ahead[id+" "+m] {
						a.differ.add(basis+": the bank has deposits and the month is not there", id+" "+m)
					}
					continue
				}
				var x journal
				if err := json.Unmarshal(b, &x); err != nil {
					return err
				}
				last = x
				sum, cards := int64(0), int64(0)
				for _, l := range x.Lines {
					sum += l.Debit - l.Credit
					if l.Account == "Card Clearing" {
						cards += l.Debit
					}
				}
				if sum != 0 {
					a.l.Unequal++
				}
				if basis == "accrual" {
					a.l.Months++
					a.l.Late += x.Late
					a.l.Booked += x.Deposits
					a.l.CardsIn += cards
				}
				if x.Deposits != bank[m] {
					a.differ.add(basis+": deposits", fmt.Sprintf("%s %s: journal %s, bank %s, %d late events", id, m, dollars(x.Deposits), dollars(bank[m]), x.Late))
				}
				if cards != a.cards[id+"|"+m] {
					a.differ.add(basis+": card payments", fmt.Sprintf("%s %s: journal %s, paid %s, %d late events", id, m, dollars(cards), dollars(a.cards[id+"|"+m]), x.Late))
				}
			}
			for _, b := range last.Balances {
				v := end[b.Account]
				v[map[string]int{"accrual": 0, "cash": 1}[basis]] = b.Closing
				end[b.Account] = v
			}
		}
		for _, name := range []string{"Operating Bank", "Card Clearing"} {
			if v := end[name]; v[0] != v[1] {
				a.l.Bases++
				a.differ.add("accrual and cash end with another balance", fmt.Sprintf("%s %s: %s and %s", id, name, dollars(v[0]), dollars(v[1])))
			}
		}
		if err := a.hold(ctx, id); err != nil {
			return err
		}
	}
	for k, v := range a.cards {
		if id, m, _ := strings.Cut(k, "|"); m <= a.closed[len(a.closed)-1] && !a.ahead[id+" "+m] {
			a.l.Cards += v
		}
	}
	if err := a.names(); err != nil {
		return err
	}
	a.l.Refused, a.l.Differ = a.refused.list(), a.differ.list()
	a.r.Wrong, a.r.Changed, a.r.Check = a.wrong.list(), a.changed.list(), a.check.list()
	return nil
}

// names looks for patients and trips in the files that go to the accountant.
func (a *accountant) names() error {
	for _, basis := range []string{"accrual", "cash"} {
		at := filepath.Join(a.dir, basis, "out")
		files, _ := os.ReadDir(at)
		for _, f := range files {
			b, err := os.ReadFile(filepath.Join(at, f.Name()))
			if err != nil {
				return err
			}
			for _, t := range a.j.trips {
				if s := string(b); strings.Contains(s, t.TripID) || strings.Contains(s, t.Patient.First+" "+t.Patient.Last) {
					a.l.Patients++
					break
				}
			}
		}
	}
	return nil
}

// hold compares the last report with the payers, and asks for old ones again.
func (a *accountant) hold(ctx context.Context, id string) error {
	j := a.j
	b, err := a.report(ctx, id, "") // as it stands now
	if err != nil || b == nil {
		return err
	}
	var r struct {
		Rides    int  `json:"rides"`
		Payers   tile `json:"paid_by_payers"`
		Patients tile `json:"paid_by_patients"`
		Months   []struct {
			Month    string `json:"month"`
			Rides    tile   `json:"rides"`
			Payers   tile   `json:"paid_by_payers"`
			Patients tile   `json:"paid_by_patients"`
		} `json:"months"`
		By []struct {
			ID   string `json:"payer_id"`
			Paid tile   `json:"paid"`
		} `json:"payers"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	number := func(what string, got, want int64) {
		a.r.Numbers++
		if got == want {
			a.r.Right++
		} else {
			a.wrong.add(what, fmt.Sprintf("%s: report %s, truth %s", id, dollars(got), dollars(want)))
		}
	}
	h, payer, payers, patients, rides := j.houses[id], map[string]int64{}, map[string]int64{}, map[string]int64{}, map[string]int64{}
	var all, mine int64
	for _, t := range j.trips {
		if t.Agency.AgencyID != id {
			continue
		}
		m := t.Date[:7]
		if t.Kind != world.Refusal && t.Kind != world.Cancelled {
			rides[m]++
		}
		for _, c := range t.Covers {
			got := h.Got[t.TripID+"|"+c.Payer.PayerID]
			payer[c.Payer.PayerID], payers[m], all = payer[c.Payer.PayerID]+got, payers[m]+got, all+got
		}
		got := j.paid[t.TripID] + j.back[t.TripID] - j.refunded(t)
		patients[m], mine = patients[m]+got, mine+got
	}
	number("paid by payers", r.Payers.Cents, all)
	number("paid by patients", r.Patients.Cents, mine)
	for _, m := range r.Months {
		number("rides of a month, in cents", int64(m.Rides.Trips), rides[m.Month])
		number("paid by payers for a month's rides", m.Payers.Cents, payers[m.Month])
		number("paid by patients for a month's rides", m.Patients.Cents, patients[m.Month])
	}
	for _, p := range r.By {
		number("paid by one payer", p.Paid.Cents, payer[p.ID])
	}
	for _, k := range sortedKeys(a.early) {
		who, day, _ := strings.Cut(k, "|")
		if who != id {
			continue
		}
		b, err := a.report(ctx, id, day)
		if err != nil {
			return err
		}
		if b == nil {
			continue
		}
		var was, is any
		if err := json.Unmarshal(a.early[k], &was); err != nil {
			return err
		}
		if err := json.Unmarshal(b, &is); err != nil {
			return err
		}
		x, y := map[string]string{}, map[string]string{}
		flatten("", was, x)
		flatten("", is, y)
		delete(x, ".read_on")
		delete(y, ".read_on")
		for _, f := range sortedKeys(x) {
			a.r.Past++
			if y[f] != x[f] {
				a.changed.add(strings.Trim(strings.Map(func(r rune) rune {
					if r >= '0' && r <= '9' {
						return -1
					}
					return r
				}, f), "."), fmt.Sprintf("%s on %s: %s was %s and is %s", id, day, f, x[f], y[f]))
			}
		}
	}
	for _, day := range []string{world.AddDays(j.r.From, 40), world.AddDays(j.r.From, 130)} {
		out, err := commandContext(ctx, a.dir, a.env, a.reports, "check", "-day", day)
		if err != nil {
			a.check.add(lastLines(out, 1), id+" "+day)
		}
	}
	return nil
}

func flatten(at string, v any, into map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			flatten(at+"."+k, v, into)
		}
	case []any:
		for i, v := range x {
			name := fmt.Sprint(i)
			if m, ok := v.(map[string]any); ok { // by what it is about, not by its place in the list
				for _, k := range []string{"who", "payer_id", "month", "code"} {
					if m[k] != nil {
						name = fmt.Sprint(m[k])
						break
					}
				}
			}
			flatten(at+"."+name, v, into)
		}
	default:
		into[at] = fmt.Sprint(x)
	}
}
