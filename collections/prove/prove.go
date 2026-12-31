// Package prove runs months of made-up work through the real program, with crashes and trouble from outside, and compares
// the books with what the made-up billing side, bank and collection agencies wrote down for themselves.
package prove

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/collections/book"
	"loadedmile/collections/pretend"
)

type Plan struct {
	Seed   uint64
	Days   int
	PerDay int // requests for each agency and day
	Calm   bool
}

type Report struct {
	Seed      uint64         `json:"seed"`
	Days      int            `json:"days"`
	Calm      bool           `json:"calm"`
	Asked     int            `json:"debts_asked_for"`
	Never     int            `json:"debts_that_may_never_go"`
	Placed    int            `json:"debts_placed"`
	PlacedC   int64          `json:"placed_cents"`
	Collected int64          `json:"collected_cents"`
	Fees      int64          `json:"their_part_cents"`
	Recalled  int            `json:"taken_back"`
	FilesOut  int            `json:"files_to_them"`
	FilesIn   int            `json:"files_from_them"`
	Crashes   int            `json:"crashes"`
	Repeats   int            `json:"messages_and_files_sent_twice"`
	Broken    int            `json:"broken_files"`
	Questions map[string]int `json:"questions"`
	Reasons   map[string]int `json:"held_because"`
	Checked   int            `json:"comparisons"`
	Wrong     []string       `json:"wrong"`
}

type trip struct {
	id, agency string
	class      string
	never      bool
	code       string // the reason that must be given
	from       string // may go from this day, when a person need not allow it
	owed       int64  // with billing
	with       int64  // with a collection agency
	placedOn   string
	recalled   string // we sent a recall
	direct     int64
	allowed    bool
	dropped    bool
	codes      string
}

type deposit struct {
	Seq       int64  `json:"seq"`
	DepositID string `json:"deposit_id"`
	Agency    string `json:"agency_id"`
	Date      string `json:"date"`
	Cents     int64  `json:"amount_cents"`
	Trace     string `json:"trace"`
}

type crash struct{ where string }

type world struct {
	ctx    context.Context
	plan   Plan
	r      *rand.Rand
	rep    *Report
	b      *book.Book
	srv    *httptest.Server
	now    time.Time
	day    string
	trips  map[string]*trip
	order  []*trip
	seen   map[string]bool
	banked []deposit
	coming []deposit // on their way to the bank
	lost   map[string]bool
	co     map[string]*pretend.Collector // by agency/collector
	keep   map[string][]file
	msg    int
	quiet  bool
}

type file struct {
	name string
	raw  []byte
	day  string // not before
}

func (w *world) wrong(f string, a ...any) {
	if len(w.rep.Wrong) < 60 {
		w.rep.Wrong = append(w.rep.Wrong, fmt.Sprintf(f, a...))
	}
}

func (w *world) same(what string, a, b any) {
	w.rep.Checked++
	if a != b {
		w.wrong("%s: the books say %v, the truth is %v", what, a, b)
	}
}

func Run(ctx context.Context, db *pgxpool.Pool, p Plan, say func(string)) (*Report, error) {
	dir, err := os.MkdirTemp("", "collections")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	w := &world{ctx: ctx, plan: p, r: rand.New(rand.NewPCG(p.Seed, 5)), rep: &Report{Seed: p.Seed, Days: p.Days, Calm: p.Calm, Questions: map[string]int{}, Reasons: map[string]int{}},
		now: time.Date(2026, 3, 2, 15, 0, 0, 0, time.UTC), trips: map[string]*trip{}, seen: map[string]bool{}, lost: map[string]bool{}, co: map[string]*pretend.Collector{}, keep: map[string][]file{}}
	bank := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out := []deposit{}
		for _, d := range w.banked {
			if d.Seq > after && d.Agency == r.URL.Query().Get("agency_id") {
				out = append(out, d)
			}
		}
		json.NewEncoder(rw).Encode(map[string]any{"deposits": out})
	}))
	defer bank.Close()
	set, err := book.Parse([]byte(`{"made_up_data": true, "bank_url": "` + bank.URL + `", "agencies": [
		{"agency_id": "AG1", "name": "Bayou Sample EMS", "address": "100 Sample Street, Houston, TX 77001", "phone": "713-555-0100", "smallest_cents": 2500, "collectors": [
			{"collector_id": "NORTH", "name": "North Sample Recovery", "rate_basis_points": 2250, "bond_until": "2030-01-01", "privacy_agreement_on": "2025-01-01", "from_cents": 20000},
			{"collector_id": "SOUTH", "name": "South Sample Services", "rate_basis_points": 3333, "remits": "gross", "bond_until": "2030-01-01", "privacy_agreement_on": "2025-01-01"}]},
		{"agency_id": "AG2", "name": "Hill Country Sample Ambulance", "address": "200 Sample Street, Kerrville, TX 78028", "phone": "830-555-0100", "smallest_cents": 1, "collectors": [
			{"collector_id": "NORTH", "name": "North Sample Recovery", "rate_basis_points": 2500, "bond_until": "2030-01-01", "privacy_agreement_on": "2025-01-01"}]}]}`))
	if err != nil {
		return nil, err
	}
	w.b = &book.Book{DB: db, Set: set, Folder: dir, Now: func() time.Time { return w.now }}
	if !p.Calm {
		w.b.Crash = func(where string) {
			if !w.quiet && w.r.Float64() < 0.01 {
				panic(crash{where})
			}
		}
	}
	w.srv = httptest.NewServer(w.b.Handler())
	defer w.srv.Close()
	for i, a := range set.Agencies {
		for j, c := range a.Collectors {
			w.co[a.AgencyID+"/"+c.CollectorID] = pretend.New(p.Seed*100+uint64(10*i+j), c.RateBP, c.Remits == "gross", p.Calm)
		}
	}
	for d := range p.Days + 25 {
		w.day = w.now.Format(time.DateOnly)
		w.quiet = d >= p.Days // at the end nothing new happens, so that all that is on its way arrives
		if !w.quiet {
			for _, a := range set.Agencies {
				for range p.PerDay {
					if err := w.ask(a.AgencyID); err != nil {
						return nil, err
					}
				}
			}
		}
		w.money()
		w.files(dir, false)
		w.work()
		w.events()
		if !w.quiet {
			w.news()
		}
		if err := w.people(); err != nil {
			return nil, err
		}
		w.work()
		w.events()
		w.files(dir, true)
		if d%30 == 29 {
			say(fmt.Sprintf("day %d: %d asked for, %d crashes, %d wrong", d+1, w.rep.Asked, w.rep.Crashes, len(w.rep.Wrong)))
		}
		w.now = w.now.AddDate(0, 0, 1)
	}
	w.now = w.now.AddDate(0, 0, -1)
	return w.rep, w.check()
}

// post sends a message, again and again until there is an answer, and now and then once more after that.
func (w *world) post(path string, msg any) (status int, out map[string]any) {
	raw, _ := json.Marshal(msg)
	send := func() (int, map[string]any) {
		res, err := http.Post(w.srv.URL+path, "application/json", bytes.NewReader(raw))
		if err != nil {
			w.wrong("%s: %v", path, err)
			return 0, nil
		}
		defer res.Body.Close()
		var m map[string]any
		json.NewDecoder(res.Body).Decode(&m)
		if res.StatusCode >= 500 {
			w.wrong("%s answered %d to %s", path, res.StatusCode, raw)
		}
		return res.StatusCode, m
	}
	status, out = send()
	if !w.plan.Calm && w.r.Float64() < 0.05 && status == 200 && !strings.Contains(path, "decide") {
		w.rep.Repeats++
		if again, _ := send(); again != 200 {
			w.wrong("%s sent twice gave %d", path, again)
		}
	}
	return status, out
}

func (w *world) get(path string, into any) error {
	res, err := http.Get(w.srv.URL + path)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		raw, _ := io.ReadAll(res.Body)
		return fmt.Errorf("%s: %s %s", path, res.Status, raw)
	}
	return json.NewDecoder(res.Body).Decode(into)
}

func (w *world) work() {
	defer func() {
		if x := recover(); x != nil {
			if _, ok := x.(crash); !ok {
				panic(x)
			}
			w.rep.Crashes++
			w.work()
		}
	}()
	if err := w.b.Work(w.ctx); err != nil {
		w.wrong("work on %s: %v", w.day, err)
	}
}

func back(day string, n int) string {
	t, _ := time.Parse(time.DateOnly, day)
	return t.AddDate(0, 0, -n).Format(time.DateOnly)
}

// ask sends one approved debt. Each class has one thing that decides, and the class says what must become of it.
func (w *world) ask(agency string) error {
	w.msg++
	t := &trip{id: fmt.Sprintf("T%06d", w.msg), agency: agency, class: "good", from: w.day}
	owed := 1000 + w.r.Int64N(180_000)
	if agency == "AG1" {
		owed += 2000
	}
	paid := w.r.Int64N(5000)
	q := book.Request{MessageID: fmt.Sprintf("place-%d", w.msg), AgencyID: agency, TripID: t.id, ClaimID: "C" + t.id, AskedBy: "Biller One", ApprovedBy: "Owner Two", ApprovedOn: w.day, DateOfService: back(w.day, 200), Action: "bill", BillTo: "patient", Paused: []book.Pause{},
		Debtor:     book.Debtor{FirstName: "Sample", LastName: "Patient " + strconv.Itoa(w.msg), DateOfBirth: "1970-01-01", Address1: "1 Example, \"Rear\" Street", City: "Pecan", State: "TX", Zip: "75000", Phone: "555-010-0100", Language: "en"},
		Statements: []string{back(w.day, 160), back(w.day, 130), back(w.day, 100), back(w.day, 70)}, ItemizedOn: back(w.day, 160)}
	q.Amounts = book.Amounts{Charge: owed + paid + 90_000, Insurance: 50_000, Adjusted: 40_000, Paid: paid, Owed: owed}
	q.LastStatement, q.PaidSince = owed+paid, paid
	never := func(class, code string) { t.class, t.never, t.code = class, true, code }
	if x := w.r.IntN(100); x < 36 {
		switch x {
		case 0, 1:
			never("one person asked and approved", "same_person")
			q.ApprovedBy = q.AskedBy
		case 2:
			never("nobody approved", "not_approved")
			q.ApprovedBy, q.ApprovedOn = "", ""
		case 3, 4:
			never("Medicaid", "may_not_be_billed")
			q.Action = "do_not_bill"
		case 5:
			never("a person must look at the bill", "not_settled")
			q.Action = "review"
		case 6, 7:
			never("open dispute", "paused_dispute")
			q.Paused = []book.Pause{{Reason: "dispute", Since: back(w.day, 3)}}
		case 8:
			never("pauses not told", "pauses_unknown")
			q.Paused = nil
		case 9, 10:
			never("bankruptcy", "bankruptcy")
			q.BankruptcyOn = back(w.day, 20)
		case 11:
			never("discharged", "discharged")
			q.BankruptcyOn, q.BankruptcyEnd = back(w.day, 150), "discharged"
		case 12: // the court closed the case without ending the debt
			t.class = "bankruptcy dismissed"
			q.BankruptcyOn, q.BankruptcyEnd = back(w.day, 150), "dismissed"
		case 13, 14:
			never("died, billed to the family", "died")
			q.DiedOn = back(w.day, 50)
		case 15:
			t.class = "estate"
			q.DiedOn, q.BillTo, q.Debtor.DateOfBirth = back(w.day, 50), "estate", ""
		case 16, 17: // 18 the day after the trip
			never("child", "child")
			next := back(w.day, 199)
			q.Debtor.DateOfBirth = strconv.Itoa(num(next[:4])-18) + next[4:]
		case 18: // 18 on the day of the trip
			t.class = "just grown up"
			q.Debtor.DateOfBirth = strconv.Itoa(num(q.DateOfService[:4])-18) + q.DateOfService[4:]
		case 19:
			t.class = "guardian"
			q.BillTo, q.Debtor.DateOfBirth = "guardian", ""
		case 20:
			never("birth date unknown", "age_unknown")
			q.Debtor.DateOfBirth = ""
		case 21, 22:
			never("no address", "no_address")
			q.Debtor.Address1 = ""
		case 23, 24:
			never("a cent wrong", "amount")
			q.Amounts.Insurance++
		case 25:
			never("last statement had another amount", "itemization")
			q.LastStatement += 700
		case 26:
			never("two statements", "statements")
			q.Statements = q.Statements[:2]
		case 27, 28: // it may go, but later
			t.class, t.code = "first statement 110 days ago", "too_soon"
			q.Statements = []string{back(w.day, 110), back(w.day, 80), back(w.day, 50)}
			t.from = back(w.day, -10)
		case 29, 30:
			t.class, t.code = "last statement 20 days ago", "last_statement"
			q.Statements = append(q.Statements, back(w.day, 20))
			t.from = back(w.day, -10)
		case 31:
			never("no itemized bill", "itemized_bill")
			q.ItemizedOn = ""
		case 32:
			t.class, t.code, t.from = "over four years", "old", ""
			q.DateOfService = back(w.day, 1500)
			q.Statements = []string{back(w.day, 1400), back(w.day, 1300), back(w.day, 1200)}
		case 33:
			t.class, t.code, t.from = "billed late", "billed_late", ""
			q.DateOfService = back(w.day, 700)
		case 34:
			if agency == "AG1" {
				t.class, t.code, t.from = "small", "small", ""
				q.LastStatement, q.PaidSince = 1200, 0
				q.Amounts = book.Amounts{Charge: 1200, Owed: 1200}
				owed = 1200
			}
		case 35:
			never("paid already", "nothing_owed")
			q.Amounts.Paid += owed
			q.Amounts.Owed = 0
			q.LastStatement, q.PaidSince = owed+paid, owed+paid
			owed = 0
		}
	}
	t.owed = owed
	w.trips[agency+"/"+t.id] = t
	w.order = append(w.order, t)
	w.rep.Asked++
	if t.never {
		w.rep.Never++
	}
	status, out := w.post("/v1/placements", q)
	if status != 200 {
		w.wrong("%s (%s) was refused: %v", t.id, t.class, out)
	}
	if t.never && out["status"] != "held" || !t.never && t.code == "" && out["status"] != "ready" {
		w.wrong("%s (%s) is %v: %v", t.id, t.class, out["status"], out["reasons"])
	}
	return nil
}

func num(s string) int { n, _ := strconv.Atoi(s); return n }

// events is the billing side. It keeps its own sums from the news alone, and loses its answer now and then.
func (w *world) events() {
	for {
		var in struct {
			Events []map[string]any `json:"events"`
		}
		if err := w.get("/v1/events", &in); err != nil {
			w.wrong("%v", err)
			return
		}
		if len(in.Events) == 0 {
			return
		}
		for _, e := range in.Events {
			id := e["event_id"].(string)
			if !w.seen[id] {
				w.seen[id] = true
				w.hear(e)
			} else {
				w.rep.Repeats++
			}
			if w.plan.Calm || w.r.Float64() > 0.03 { // else we stop before we say that we have it
				w.post("/v1/events/"+id+"/ack", map[string]any{})
			}
		}
	}
}

func (w *world) hear(e map[string]any) {
	t := w.trips[e["agency_id"].(string)+"/"+e["trip_id"].(string)]
	amount, _ := e["amount_cents"].(float64)
	c := int64(amount)
	switch kind := e["type"].(string); kind {
	case "placement.held":
		t.codes = ""
		for _, r := range e["reasons"].([]any) {
			t.codes += " " + r.(map[string]any)["code"].(string)
		}
	case "placement.sent":
		if c != t.owed || t.with != 0 {
			w.wrong("%s: placed for %d, and billing says %d is owed", t.id, c, t.owed)
		}
		t.owed, t.with, t.placedOn = t.owed-c, t.with+c, w.day
	case "collected.posted", "collected.reversed":
		if e["was_with_us"].(bool) {
			t.owed -= c
		} else {
			t.with -= c
		}
	case "account.stopped", "account.paid", "account.returned", "account.refused", "account.left":
		t.with -= c
		t.owed += c
		if t.with != 0 {
			w.wrong("%s: %s, and %d is still with them by the news", t.id, kind, t.with)
		}
	case "dispute.reported", "dispute.answered", "death.reported", "bankruptcy.reported", "insurance.reported":
	default:
		w.wrong("nobody knows the news %s", kind)
	}
}

// news is what happens at the billing side: patients who pay us after all, late insurance, recalls.
func (w *world) news() {
	for _, t := range w.order {
		if t.never || t.dropped || t.recalled != "" || t.with+t.owed <= 0 {
			continue
		}
		out := t.with > 0
		if !out && (t.placedOn != "" || t.from == "" || w.r.Float64() > 0.2) {
			continue
		}
		x, n := w.r.Float64(), News{AgencyID: t.agency, TripID: t.id, Date: w.day, By: "Billing"}
		all := t.with + t.owed
		switch {
		case x < 0.002:
			n.Type, n.Cents = "paid", all
		case x < 0.004:
			n.Type, n.Cents = "paid", 1+all/3
			t.direct += n.Cents
		case x < 0.005 && t.direct > 0 && out:
			n.Type, n.Cents = "paid_back", t.direct
			t.direct = 0
		case x < 0.006:
			n.Type, n.Cents, n.Reason = "adjusted", -(1 + all/2), "the insurance paid late"
		case x < 0.008:
			n.Type, n.Reason = "recall", "insurance_added"
		default:
			continue
		}
		w.msg++
		n.MessageID = fmt.Sprintf("news-%d", w.msg)
		status, m := w.post("/v1/news", n)
		if status != 200 {
			w.wrong("%s: %v", t.id, m)
			continue
		}
		change := map[string]int64{"paid": -n.Cents, "paid_back": n.Cents, "adjusted": n.Cents}[n.Type]
		if out {
			t.with += change
		} else {
			t.owed += change
			t.dropped = t.owed <= 0 || n.Type == "recall"
		}
		if n.Type == "recall" || out && t.with <= 0 {
			t.recalled = w.day
			w.rep.Recalled++
		}
		w.events()
	}
}

type News = book.News

// people answer some of the questions every day.
func (w *world) people() error {
	for _, a := range w.b.Set.Agencies {
		var in struct {
			Questions []book.Question `json:"questions"`
		}
		if err := w.get("/v1/questions?agency_id="+a.AgencyID, &in); err != nil {
			return err
		}
		for _, q := range in.Questions {
			if q.Kind != "held" && q.Kind != "dispute" || w.r.Float64() > 0.12 && !w.quiet {
				continue
			}
			var acc struct {
				TripID  string        `json:"trip_id"`
				Reasons []book.Reason `json:"reasons"`
			}
			path := "/v1/accounts/" + q.Subject
			if err := w.get(path+"?agency_id="+a.AgencyID, &acc); err != nil {
				return err
			}
			t := w.trips[a.AgencyID+"/"+acc.TripID]
			action := "allow"
			if q.Kind == "dispute" {
				action = []string{"bill_is_right", "bill_is_wrong", ""}[w.r.IntN(3)] // some are never answered
				if action == "" {
					continue
				}
			}
			status, out := w.post(path+"/decide", map[string]string{"agency_id": a.AgencyID, "by": "Owner Two", "action": action, "note": "looked at it"})
			soft := !slices.ContainsFunc(acc.Reasons, func(r book.Reason) bool { return !r.Ask })
			switch {
			case q.Kind == "dispute":
				if status != 200 {
					w.wrong("%s: %v", t.id, out)
				} else if action == "bill_is_wrong" {
					t.recalled = w.day
				}
			case soft != (status == 200):
				w.wrong("%s (%s): a person said yes and got %d: %v", t.id, t.class, status, out)
			case soft:
				t.allowed, t.from = true, w.day
			}
		}
	}
	return nil
}

// files carries files both ways, as a courier would, with trouble.
func (w *world) files(dir string, out bool) {
	for _, key := range slices.Sorted(maps.Keys(w.co)) {
		c := w.co[key]
		if out {
			names, _ := filepath.Glob(filepath.Join(dir, key, "to_them", "*.csv"))
			slices.Sort(names)
			for _, n := range names {
				raw, err := os.ReadFile(n)
				if err != nil {
					w.wrong("%v", err)
				}
				c.Take(raw, w.day)
				if err := os.Remove(n); err != nil {
					w.wrong("%v", err)
				}
				w.rep.FilesOut++
			}
			if !w.quiet {
				c.Work(w.day)
			}
			raw, no, trace, net := c.File(w.day)
			if raw == nil {
				continue
			}
			w.rep.FilesIn++
			name := fmt.Sprintf("%s_%05d.csv", strings.ReplaceAll(key, "/", "_"), no)
			if net > 0 {
				d := deposit{Agency: key[:3], Date: back(w.day, -1-w.r.IntN(4)), Cents: net, Trace: trace}
				if !w.plan.Calm && w.r.Float64() < 0.03 {
					w.lost[key+" "+strconv.FormatInt(no, 10)] = true
				} else {
					w.coming = append(w.coming, d)
				}
			}
			x := w.r.Float64()
			f := file{name, raw, back(w.day, -1)}
			switch {
			case w.plan.Calm || w.quiet || x > 0.12:
			case x < 0.03: // cut short first, whole a day later
				w.rep.Broken++
				w.keep[key] = append(w.keep[key], file{"cut_" + name, raw[:len(raw)*2/3], f.day})
				f.day = back(w.day, -2)
			case x < 0.06: // comes after the next one
				f.day = back(w.day, -4)
			case x < 0.09: // twice, under another name
				w.rep.Repeats++
				w.keep[key] = append(w.keep[key], file{"again_" + name, raw, back(w.day, -3)})
			}
			w.keep[key] = append(w.keep[key], f)
			continue
		}
		in := filepath.Join(dir, key, "from_them")
		if err := os.MkdirAll(in, 0o700); err != nil {
			w.wrong("%v", err)
		}
		w.keep[key] = slices.DeleteFunc(w.keep[key], func(f file) bool {
			if f.day > w.day {
				return false
			}
			to := filepath.Join(in, f.name)
			long := time.Now().Add(-time.Hour)
			if err := errors.Join(os.WriteFile(to, f.raw, 0o600), os.Chtimes(to, long, long)); err != nil {
				w.wrong("%v", err)
			}
			return true
		})
	}
}

func (w *world) money() {
	w.coming = slices.DeleteFunc(w.coming, func(d deposit) bool {
		if d.Date > w.day {
			return false
		}
		d.Seq = int64(len(w.banked) + 1)
		d.DepositID = fmt.Sprintf("D%d", d.Seq)
		w.banked = append(w.banked, d)
		return true
	})
}

// check compares at the end.
func (w *world) check() error {
	db := w.b.DB
	type row struct {
		Agency, Trip, Ref, Collector, Status, PlacedOn string
		With, Collected, Direct, Back, Fees            int64
	}
	rows, err := db.Query(w.ctx, `SELECT a.agency_id, a.trip_id, a.account_ref, a.collector_id, a.status, coalesce(a.placed_on::text,''),
		(SELECT coalesce(sum(cents),0)::bigint FROM entries WHERE account_ref=a.account_ref), (SELECT coalesce(-sum(cents),0)::bigint FROM entries WHERE account_ref=a.account_ref AND kind='collected'),
		(SELECT coalesce(-sum(cents),0)::bigint FROM entries WHERE account_ref=a.account_ref AND kind='paid_direct'), (SELECT coalesce(-sum(cents),0)::bigint FROM entries WHERE account_ref=a.account_ref AND kind='taken_back'),
		(SELECT coalesce(sum(fee_cents),0)::bigint FROM payments WHERE account_ref=a.account_ref AND known) FROM accounts a`)
	if err != nil {
		return err
	}
	fees := map[string]int64{}
	out := map[string]bool{}
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.Agency, &r.Trip, &r.Ref, &r.Collector, &r.Status, &r.PlacedOn, &r.With, &r.Collected, &r.Direct, &r.Back, &r.Fees); err != nil {
			return err
		}
		t := w.trips[r.Agency+"/"+r.Trip]
		var d *pretend.Debt
		if c := w.co[r.Agency+"/"+r.Collector]; c != nil {
			d = c.Debts[r.Ref]
			w.same(r.Trip+" collected", r.Collected, c.Paid[r.Ref])
			fees[r.Agency+"/"+r.Collector] += r.Fees
		}
		w.same(r.Trip+" went out", r.PlacedOn != "", d != nil)
		w.same(r.Trip+" with them, by the news", r.With, t.with)
		if r.Status == "placed" && d != nil {
			w.same(r.Trip+" with them, by their list", r.With, d.Owed)
			w.same(r.Trip+" at work", false, d.Stopped != "" || d.Left)
		}
		if r.Status != "placed" {
			w.same(r.Trip+" "+r.Status+" and nothing with them", r.With, int64(0))
		}
		if d != nil {
			out[r.Agency+"/"+r.Trip] = true
			w.rep.Placed++
			w.rep.Collected += r.Collected
			if t.recalled != "" && (d.Stopped == "" || d.Stopped > back(t.recalled, -1)) && !(d.Left && d.Stopped == "") {
				w.wrong("%s was recalled on %s and they heard it on %q", t.id, t.recalled, d.Stopped)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for key, c := range w.co {
		w.same(key+" their part", fees[key], c.Fees)
		for _, x := range c.Wrong {
			w.wrong("%s says: %s", key, x)
		}
		id := strings.Split(key, "/")
		for odd := range c.Odd {
			kind, no, _ := strings.Cut(odd, " ")
			w.asked(id[0], kind, id[1]+" "+no)
		}
		var sent, banked, truth, gone int64
		if err := db.QueryRow(w.ctx, `SELECT coalesce(sum(net_cents),0)::bigint, coalesce(sum(net_cents) FILTER (WHERE deposit_id IS NOT NULL),0)::bigint FROM files_in WHERE agency_id=$1 AND collector_id=$2 AND status='read'`, id[0], id[1]).Scan(&sent, &banked); err != nil {
			return err
		}
		for _, n := range c.Sent {
			truth += n
		}
		for k := range w.lost {
			if no, ok := strings.CutPrefix(k, key+" "); ok {
				n, _ := strconv.ParseInt(no, 10, 64)
				gone += c.Sent[fmt.Sprintf("CO%d%05d", c.Rate, n)]
				if !w.asked(id[0], "not_banked", id[1]+" "+no) {
					w.wrong("%s", k)
				}
			}
		}
		w.same(key+" sent to the bank", sent, truth)
		w.same(key+" at the bank", banked, truth-gone)
	}
	for _, t := range w.order {
		went := out[t.agency+"/"+t.id]
		if t.placedOn != "" {
			var c int64
			db.QueryRow(w.ctx, `SELECT cents FROM entries JOIN accounts USING (account_ref) WHERE agency_id=$1 AND trip_id=$2 AND kind='placed'`, t.agency, t.id).Scan(&c)
			w.rep.PlacedC += c
		}
		if t.never {
			w.same(t.id+" ("+t.class+") went out", went, false)
			w.same(t.id+" ("+t.class+") is held because of", strings.TrimSpace(t.codes), t.code)
			w.rep.Reasons[t.class]++
			continue
		}
		if t.dropped || t.from == "" {
			w.same(t.id+" ("+t.class+") went out", went, false)
			continue
		}
		w.same(t.id+" ("+t.class+") went out", went, true)
		if t.placedOn < t.from || t.placedOn > back(t.from, -1) {
			w.wrong("%s (%s) could go on %s and went on %s", t.id, t.class, t.from, t.placedOn)
		}
	}
	for _, c := range w.co {
		w.rep.Fees += c.Fees
	}
	qs, err := db.Query(w.ctx, `SELECT kind, count(*) FROM questions GROUP BY 1`)
	if err != nil {
		return err
	}
	for qs.Next() {
		var k string
		var n int
		qs.Scan(&k, &n)
		w.rep.Questions[k] = n
	}
	w.same("questions about money sent", w.rep.Questions["net"], 0) // they always send the right sum
	return qs.Err()
}

func (w *world) asked(agency, kind, subject string) bool {
	var n int
	w.b.DB.QueryRow(w.ctx, `SELECT count(*) FROM questions WHERE agency_id=$1 AND kind=$2 AND subject=$3`, agency, kind, subject).Scan(&n)
	w.rep.Checked++
	if n == 0 {
		w.wrong("nobody was asked about %s %s %s", agency, kind, subject)
	}
	return n > 0
}
