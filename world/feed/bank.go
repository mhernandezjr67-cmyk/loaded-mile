package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"loadedmile/world"
)

// bankScore is how the gateway part read a year of bank files.
type bankScore struct {
	Files        int               `json:"files_handed_over"`
	ByFormat     map[string]int    `json:"files_by_format"`
	Lines        int               `json:"lines_on_the_accounts"`
	Payments     int               `json:"payments_from_payers"`
	Cents        int64             `json:"payments_from_payers_cents"`
	Right        int               `json:"right_day_amount_and_number"`
	WrongNumber  int               `json:"wrong_payment_number"`
	Missing      int               `json:"missing"`
	MissingCents int64             `json:"missing_cents"`
	Extra        int               `json:"money_passed_on_that_no_payer_sent"`
	ExtraCents   int64             `json:"money_passed_on_that_no_payer_sent_cents"`
	Reversals    int               `json:"payments_taken_back"`
	NotTakenBack int               `json:"of_those_still_counted_as_paid"`
	NoNumber     int               `json:"payments_whose_number_the_bank_left_out"`
	Damaged      int               `json:"damaged_files"`
	Swallowed    int               `json:"of_those_not_noticed"`
	RefusedGood  int               `json:"good_files_refused"`
	Stops        int               `json:"times_the_plug_was_pulled"`
	Questions    int               `json:"questions_to_a_person"`
	Needless     int               `json:"of_those_needless"`
	Why          []Count           `json:"questions_by_reason"`
	Delivery     map[string]int    `json:"what_went_wrong_on_the_way"`
	Examples     map[string]string `json:"examples"`
}

type gatewayDeposit struct {
	Seq       int64  `json:"seq"`
	DepositID string `json:"deposit_id"`
	Date      string `json:"date"`
	Cents     int64  `json:"amount_cents"`
	Trace     string `json:"trace"`
}

func getJSON(at string, out any) error {
	p, err := http.Get(at)
	if err != nil {
		return err
	}
	defer p.Body.Close()
	raw, err := io.ReadAll(p.Body)
	if err != nil {
		return err
	}
	if p.StatusCode != 200 {
		return fmt.Errorf("%s answered %d: %.300s", at, p.StatusCode, raw)
	}
	return json.Unmarshal(raw, out)
}

var digit = regexp.MustCompile(`\d`)

// bankFiles hands a year of bank files to the gateway part's own program and
// compares the deposits it passes on with what moved on the accounts.
func bankFiles(ctx context.Context, repo, work string, db *database, w *world.World) (*bankScore, error) {
	dir := filepath.Join(work, "gateway")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "gateway")
	if out, err := command(filepath.Join(repo, "gateway"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the gateway part does not build: %s", lastLines(out, 3))
	}
	base, err := db.create(ctx, "gateway")
	if err != nil {
		return nil, err
	}
	r := &bankScore{ByFormat: map[string]int{}, Delivery: map[string]int{}, Examples: map[string]string{}}
	example := func(what, words string) {
		if r.Examples[what] == "" {
			r.Examples[what] = words
		}
	}
	type account struct {
		a      *world.Agency
		s      world.BankStyle
		number string
		moves  []world.Move
	}
	var accounts []*account
	agencies := []world.M{}
	from, to := fmt.Sprintf("%d-01-01", w.Year), fmt.Sprintf("%d-12-31", w.Year)
	for i, a := range w.Agencies {
		x := &account{a: a, s: world.BankStyles[i%len(world.BankStyles)], number: fmt.Sprintf("000%d%s", 4471+i, a.NPI[5:]), moves: w.Statement(a, from, to)}
		accounts = append(accounts, x)
		rules := world.M{}
		switch x.s.Layout {
		case "split":
			rules = world.M{"date_column": "Date", "date_format": "MM/DD/YYYY", "credit_column": "Credit", "debit_column": "Debit", "text_column": "Description", "reference_column": "Bank Reference", "check_column": "Check Number"}
		case "columns":
			rules = world.M{"date_column": "Posting Date", "date_format": "MM/DD/YYYY", "amount_column": "Amount", "text_column": "Description", "reference_column": "Reference", "check_column": "Check or Slip #"}
		}
		if x.s.Zero {
			rules["skip_control_sums"] = true
		}
		agencies = append(agencies, world.M{"agency_id": a.AgencyID, "name": a.Name, "npi": a.NPI, "phone": "", "address": []string{a.Street}, "payers": []world.M{},
			"accounts": []world.M{{"number": x.number, "format": x.s.Format, "rules": rules, "not_from_payers": []string{"MERCHANT BANKCD", "SAMPLE COUNTY AP", "INTEREST PAID"}}}})
	}
	if err := put(filepath.Join(dir, "setup.json"), world.M{"made_up_data": true, "agencies": agencies}); err != nil {
		return nil, err
	}
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	start := func() (func(bool), error) {
		return launch(ctx, "gateway", dir, addr, []string{"DATABASE_URL=" + base, "DATA_DIR=" + dir}, bin, "serve", "-addr", addr, "-data", dir)
	}
	end, err := start()
	if err != nil {
		return nil, err
	}
	defer func() { end(false) }()

	type answer struct {
		Status string `json:"status"`
		Why    string `json:"why"`
	}
	send := func(x *account, name, body string) (*answer, error) {
		at := "http://" + addr + "/bank/files"
		if x.s.Format == "csv" {
			at += "?account=" + url.QueryEscape(x.number)
		}
		q, err := http.NewRequestWithContext(ctx, "POST", at, bytes.NewReader([]byte(body)))
		if err != nil {
			return nil, err
		}
		q.Header.Set("X-File-Name", name)
		q.Header.Set("Content-Type", "application/octet-stream")
		p, err := http.DefaultClient.Do(q)
		if err != nil {
			return nil, err
		}
		defer p.Body.Close()
		raw, err := io.ReadAll(p.Body)
		if err != nil {
			return nil, err
		}
		if p.StatusCode != 200 {
			return nil, fmt.Errorf("%s: the gateway answered %d: %.300s", name, p.StatusCode, raw)
		}
		var out answer
		return &out, json.Unmarshal(raw, &out)
	}
	good := func(x *account, name, body string) error {
		r.Files++
		r.ByFormat[x.s.Format]++
		out, err := send(x, name, body)
		if err != nil {
			return err
		}
		if out.Status == "refused" {
			r.RefusedGood++
			example("good file refused", x.s.Name+", "+name+": "+out.Why)
		}
		return nil
	}

	have := map[string]map[string]gatewayDeposit{}
	after := map[string]int64{}
	collect := func() error { // as app does: only what is new
		for _, x := range accounts {
			id := x.a.AgencyID
			for {
				var got struct {
					Deposits []gatewayDeposit `json:"deposits"`
				}
				if err := getJSON(fmt.Sprintf("http://%s/bank/deposits?agency_id=%s&after=%d", addr, id, after[id]), &got); err != nil {
					return err
				}
				if len(got.Deposits) == 0 {
					break
				}
				for _, d := range got.Deposits {
					if have[id] == nil {
						have[id] = map[string]gatewayDeposit{}
					}
					have[id][d.DepositID], after[id] = d, d.Seq
				}
			}
		}
		return nil
	}

	type waiting struct {
		x          *account
		name, body string
	}
	later := map[string][]waiting{}
	last := world.AddDays(to, 12)
	for day := from; day <= last; day = world.AddDays(day, 1) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, l := range later[day] {
			if err := good(l.x, l.name, l.body); err != nil {
				return nil, err
			}
		}
		if day > to || world.BankDay(day) != day {
			continue
		}
		for _, x := range accounts {
			d := world.Roll(w.Seed, "bank file", x.a.AgencyID, day)
			since := day
			if x.s.Format != "bai2" { // somebody downloads the last two weeks, twice a week and on the last day
				if wd := world.DaysBetween("2024-01-01", day) % 7; wd != 0 && wd != 3 && day != world.BankDay("2026-12-31") {
					continue
				}
				since = world.AddDays(day, -14)
			}
			lo := sort.Search(len(x.moves), func(i int) bool { return x.moves[i].Day >= since })
			hi := sort.Search(len(x.moves), func(i int) bool { return x.moves[i].Day > day })
			name := fmt.Sprintf("%s_%s.%s", x.a.AgencyID, day, x.s.Format)
			body := x.s.Write(x.number, day, x.moves[lo:hi])
			damaged := func(what, bad string) error {
				r.Damaged++
				r.Delivery[what]++
				out, err := send(x, name, bad)
				if err != nil {
					return err
				}
				if out.Status != "refused" {
					r.Swallowed++
					example("damaged file not noticed", x.s.Name+", "+name+": "+what)
				}
				next := world.AddDays(day, 1)
				later[next] = append(later[next], waiting{x, name, body})
				return nil
			}
			switch n := d.N(1000); {
			case n < 20:
				if err := damaged("cut off", body[:len(body)*d.Between(35, 97)/100]); err != nil {
					return nil, err
				}
			case n < 30 && x.s.Format == "bai2" && !x.s.Zero && strings.Contains(body, "\r\n16,"):
				at := strings.Index(body, "\r\n16,") + 9 // the first digit of an amount
				at += digit.FindStringIndex(body[at:])[0]
				if err := damaged("one digit changed", body[:at]+string('0'+(body[at]-'0'+1)%10)+body[at+1:]); err != nil {
					return nil, err
				}
			case n < 60:
				r.Delivery["late, after newer files"]++
				next := world.AddDays(day, d.Between(2, 8))
				later[next] = append(later[next], waiting{x, name, body})
			case n < 90:
				r.Delivery["sent twice"]++
				for range 2 {
					if err := good(x, name, body); err != nil {
						return nil, err
					}
				}
			case n < 100: // the plug is pulled while the file is read
				r.Stops++
				sent := make(chan struct{})
				go func() { send(x, name, body); close(sent) }()
				end(true)
				<-sent
				if end, err = start(); err != nil {
					return nil, err
				}
				if err := good(x, name, body); err != nil {
					return nil, err
				}
			default:
				if err := good(x, name, body); err != nil {
					return nil, err
				}
			}
		}
		if err := collect(); err != nil {
			return nil, err
		}
	}
	if err := collect(); err != nil {
		return nil, err
	}

	why := map[string]int{}
	var open []bankQuestion
	for i := range len(accounts) + 1 { // the last are the billing company's own
		id := ""
		if i < len(accounts) {
			id = accounts[i].a.AgencyID
		}
		var ask struct {
			Questions []bankQuestion `json:"questions"`
		}
		if err := getJSON("http://"+addr+"/questions?agency_id="+id, &ask); err != nil {
			return nil, err
		}
		for _, q := range ask.Questions {
			q.AgencyID = id
			open = append(open, q)
		}
	}
	for _, x := range accounts {
		undone, day := map[string]bool{}, map[string]world.Move{}
		type sum struct {
			day   string
			cents int64
		}
		loose := map[sum][]string{} // deposits passed on, by day and amount
		got := map[string]gatewayDeposit{}
		for id, d := range have[x.a.AgencyID] {
			got[id] = d
		}
		var ids []string
		for id := range got {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		first := map[string]string{} // by payment number
		for _, id := range ids {
			d := got[id]
			loose[sum{d.Date, d.Cents}] = append(loose[sum{d.Date, d.Cents}], id)
			first[d.Trace] = id
		}
		for _, m := range x.moves {
			r.Lines++
			if m.Kind == "payer_reversal" {
				undone[m.Undoes] = true
				r.Reversals++
			}
			if m.Cents < 0 {
				day[plainDollars(-m.Cents)+" on "+m.Day] = m
			}
		}
		used := map[string]bool{}
		for _, m := range x.moves {
			if !m.FromPayer() || m.Cents < 0 {
				continue
			}
			r.Payments++
			r.Cents += m.Cents
			if !m.Shown {
				r.NoNumber++
			}
			want := m.Cents
			if undone[m.Ref] {
				want = 0
			}
			if m.Shown {
				if id := first[m.Trace]; id != "" && !used[id] {
					used[id] = true
					switch d := got[id]; {
					case d.Cents == want && d.Date == m.Day:
						r.Right++
					case undone[m.Ref] && d.Cents == m.Cents && askedAbout(open, x.a.AgencyID, m.Cents):
						r.Right++ // a person was told to take it off
					case undone[m.Ref] && d.Cents == m.Cents:
						r.NotTakenBack++
						example("payment still counted after the bank took it back", x.a.AgencyID+" "+m.Trace)
					default:
						r.Missing++
						r.MissingCents += want - d.Cents
						example("wrong amount or day", fmt.Sprintf("%s %s: %s %s, passed on as %s %s", x.a.AgencyID, m.Trace, m.Day, dollars(want), d.Date, dollars(d.Cents)))
					}
					continue
				}
			}
			found := ""
			for _, id := range loose[sum{m.Day, m.Cents}] {
				if !used[id] {
					found = id
					break
				}
			}
			switch {
			case found == "":
				r.Missing++
				r.MissingCents += want
				example("missing", fmt.Sprintf("%s %s, %s, %q", x.a.AgencyID, m.Day, dollars(m.Cents), m.Words))
			case m.Shown:
				used[found] = true
				r.WrongNumber++
				example("wrong payment number", fmt.Sprintf("%s: %q was read as %q", x.a.AgencyID, m.Words, got[found].Trace))
			case undone[m.Ref] && askedAbout(open, x.a.AgencyID, m.Cents):
				used[found] = true
				r.Right++
			case undone[m.Ref]:
				used[found] = true
				r.NotTakenBack++
			default:
				used[found] = true
				r.Right++
			}
		}
		for _, id := range ids {
			if !used[id] && got[id].Cents != 0 {
				r.Extra++
				r.ExtraCents += got[id].Cents
				example("money no payer sent", fmt.Sprintf("%s %s, %s, %s", x.a.AgencyID, got[id].Date, dollars(got[id].Cents), got[id].Trace))
			}
		}
		for _, q := range open {
			if q.AgencyID != x.a.AgencyID {
				continue
			}
			what, needless := "another question", false
			for k, m := range day {
				if strings.Contains(q.Text, k) {
					what = "the bank took money back: " + strings.ReplaceAll(m.Kind, "_", " ")
					needless = m.Kind != "payer_reversal" && m.Kind != "patient_check_returned"
					if needless {
						example("needless question", q.Text+" It was: "+m.Words)
					}
				}
			}
			why[what]++
			r.Questions++
			if needless {
				r.Needless++
			}
		}
	}
	for _, q := range open {
		if q.AgencyID == "" {
			r.Questions++
			why["a file could not be read"]++
		}
	}
	r.Why = counts(why, nil)
	return r, nil
}

// plainDollars writes money as the gateway does, without commas.
func plainDollars(cents int64) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) }

type bankQuestion struct {
	AgencyID string `json:"agency_id"`
	Text     string `json:"text"`
}

// askedAbout says whether a person was asked about money of this size.
func askedAbout(open []bankQuestion, agency string, cents int64) bool {
	return slices.ContainsFunc(open, func(q bankQuestion) bool {
		return q.AgencyID == agency && strings.Contains(q.Text, plainDollars(cents)+" ")
	})
}
