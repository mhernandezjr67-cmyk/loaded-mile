// Package prove runs a made-up bank and a made-up mail and fax service for months, breaks things on purpose,
// and compares what the program told the billing side with what really happened.
// The truth is kept here and never shown to the program.
package prove

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/gateway/bank"
	"loadedmile/gateway/hub"
	"loadedmile/gateway/pretend"
)

type Plan struct {
	Seed    uint64
	Days    int
	Letters int // for each agency and day
	Calm    bool
}

type Report struct {
	Seed           uint64   `json:"seed"`
	Days           int      `json:"days"`
	Crashes        int      `json:"crashes"`
	FilesSent      int      `json:"bank_files_sent"`
	FilesDamaged   int      `json:"of_those_damaged"`
	FilesAgain     int      `json:"of_those_sent_again"`
	FilesLate      int      `json:"of_those_late"`
	BankLines      int      `json:"bank_lines"`
	Deposits       int      `json:"deposits"`
	Cents          int64    `json:"deposited_cents"`
	TakenBack      int      `json:"taken_back"`
	Corrected      int      `json:"corrected"`
	Unclear        int      `json:"unclear_take_backs"`
	Letters        int      `json:"letters"`
	Jobs           int      `json:"jobs_at_the_carrier"`
	Delivered      int      `json:"delivered"`
	ByMail         int      `json:"after_the_fax_failed"`
	Persons        int      `json:"needed_a_person"`
	AnswersLost    int      `json:"letters_handed_over_more_than_once"`
	Wrong          []string `json:"wrong"`
	letterAttempts int
}

type agencyTruth struct {
	id, account, format string
	money               map[string]int64 // by trace: what is really in the bank
	entries             []pretend.Entry
	open                []int // entries that may still be taken back or corrected
	late                []pretend.Entry
	lateDay             string
}

type letterTruth struct {
	hub.Letter
	to      string // where it has to arrive in the end
	person  bool
	reality string
}

type world struct {
	Plan
	r       *rand.Rand
	rep     *Report
	now     atomic.Int64
	db      *pgxpool.Pool
	cur     atomic.Pointer[hub.Hub]
	set     *hub.Setup
	srv     *httptest.Server
	carrier *pretend.Carrier
	agency  []*agencyTruth
	letters []*letterTruth
	stop    bool // no more crashes

	mu   sync.Mutex
	cr   *rand.Rand
	feed map[string]map[string]hub.Deposit
	at   map[string]int64
}

func (w *world) clock() time.Time { return time.Unix(w.now.Load(), 0).UTC() }

// Run needs an empty database.
func Run(ctx context.Context, db *pgxpool.Pool, p Plan, say func(string)) (*Report, error) {
	w := &world{Plan: p, r: rand.New(rand.NewPCG(p.Seed, 1)), cr: rand.New(rand.NewPCG(p.Seed, 2)), rep: &Report{Seed: p.Seed, Days: p.Days, Wrong: []string{}}, db: db, feed: map[string]map[string]hub.Deposit{}, at: map[string]int64{}, stop: p.Calm}
	start := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	w.now.Store(start.Unix())
	w.carrier = pretend.NewCarrier(p.Seed, w.clock)
	if !p.Calm {
		w.carrier.Faults = 0.15
	}
	cs := httptest.NewUnstartedServer(w.carrier)
	cs.Config.ErrorLog = log.New(io.Discard, "", 0)
	cs.Start()
	defer cs.Close()
	w.setup(cs.URL)
	w.restart()
	w.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { w.cur.Load().Handler().ServeHTTP(rw, r) }))
	w.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the crashes on purpose
	w.srv.Start()
	defer w.srv.Close()

	// The billing side reads all the time, also while files are being read.
	readCtx, done := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		for readCtx.Err() == nil {
			for _, a := range w.agency {
				w.read(a.id)
			}
		}
	})
	defer func() { done(); wg.Wait() }()

	for d := range p.Days {
		day := start.AddDate(0, 0, d)
		w.now.Store(day.Unix())
		for i, a := range w.agency {
			w.bankDay(a, day.Format(time.DateOnly), d == p.Days-1)
			w.writeLetters(i, a, d)
		}
		for range 24 * 3 { // the program works every 20 minutes
			w.work(ctx)
			w.now.Add(20 * 60)
		}
		if say != nil && (d+1)%10 == 0 {
			say(fmt.Sprintf("day %d of %d: %d crashes so far", d+1, p.Days, w.rep.Crashes))
		}
	}
	w.persons(ctx)
	for range 40 * 24 { // what is under way arrives
		w.work(ctx)
		w.now.Add(3600)
	}
	w.persons(ctx) // letters that came back in the last days
	for range 40 * 24 {
		w.work(ctx)
		w.now.Add(3600)
	}
	done()
	wg.Wait()
	w.stop = true
	for _, a := range w.agency {
		w.read(a.id)
	}
	return w.rep, w.compare(ctx)
}

func (w *world) setup(carrier string) {
	pay := []string{"NOVITAS", "TMHP", "PLANCO"}
	w.set = &hub.Setup{MadeUp: true, Carrier: carrier}
	for i, f := range []string{"bai2", "ofx", "csv"} {
		id := fmt.Sprintf("AG%d", i+1)
		acc := fmt.Sprintf("00011122%d", i+1)
		a := hub.Agency{AgencyID: id, Name: "Sample EMS " + id, NPI: "1234567893", Address: []string{"1 Sample St", "Houston, TX 77001"}, Phone: "555-0100", Papers: hub.Reach{Fax: "555-01" + id}}
		for _, p := range pay {
			a.Payers = append(a.Payers, hub.Payer{OfficeAllyID: p, Name: "Sample " + p, Reach: hub.Reach{Fax: "555-" + id + p, Mail: []string{p + " Appeals for " + id, "PO Box 1", "Dallas, TX 75001"}}})
		}
		a.Payers = append(a.Payers, hub.Payer{OfficeAllyID: "MAILONLY", Name: "Sample Mail Only", Reach: hub.Reach{Mail: []string{"Mail Only for " + id, "PO Box 2"}}})
		a.Accounts = []hub.Account{{Number: acc, Format: f, NotPayers: []string{"CARD PROCESSOR"}, Rules: bank.Rules{DateColumn: "Posted", CreditColumn: "Deposit", DebitColumn: "Withdrawal", CheckColumn: "Check No", TextColumn: "Details", DateFormat: "MM/DD/YYYY"}}}
		w.set.Agencies = append(w.set.Agencies, a)
		w.agency = append(w.agency, &agencyTruth{id: id, account: acc, format: f, money: map[string]int64{}})
		w.feed[id] = map[string]hub.Deposit{}
	}
}

// restart is a new program on the same database.
func (w *world) restart() {
	w.cur.Store(&hub.Hub{DB: w.db, Set: w.set, Now: w.clock, Crash: func(where string) {
		w.mu.Lock()
		odds := 0.04
		if strings.Contains(where, "bank") {
			odds = 0.01
		}
		die := !w.stop && w.cr.Float64() < odds
		if die {
			w.rep.Crashes++
		}
		w.mu.Unlock()
		if die {
			panic("killed " + where)
		}
	}})
}

func (w *world) work(ctx context.Context) {
	defer func() {
		if recover() != nil {
			w.restart()
		}
	}()
	if _, err := w.cur.Load().Work(ctx); err != nil && ctx.Err() == nil {
		w.wrong("work: %v", err)
	}
}

func (w *world) wrong(f string, a ...any) {
	w.mu.Lock()
	if len(w.rep.Wrong) < 200 {
		w.rep.Wrong = append(w.rep.Wrong, fmt.Sprintf(f, a...))
	}
	w.mu.Unlock()
}

func (w *world) post(path, kind, name string, body []byte, out any) (int, error) {
	req, _ := http.NewRequest("POST", w.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", kind)
	if name != "" {
		req.Header.Set("X-File-Name", name)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	if out != nil && resp.StatusCode == 200 {
		err = json.Unmarshal(raw, out)
	}
	return resp.StatusCode, err
}

// read follows the deposit list the way the billing program does.
func (w *world) read(agency string) {
	for {
		w.mu.Lock()
		after := w.at[agency]
		w.mu.Unlock()
		resp, err := http.Get(fmt.Sprintf("%s/bank/deposits?agency_id=%s&after=%d", w.srv.URL, agency, after))
		if err != nil {
			return
		}
		var out struct{ Deposits []hub.Deposit }
		err = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if err != nil || len(out.Deposits) == 0 {
			return
		}
		w.mu.Lock()
		for _, d := range out.Deposits {
			w.feed[agency][d.DepositID] = d
			w.at[agency] = d.Seq
		}
		w.mu.Unlock()
	}
}

// ---- the bank ----

func (w *world) bankDay(a *agencyTruth, day string, last bool) {
	var today []pretend.Entry
	id := func() string {
		return fmt.Sprintf("%s%05d", strings.ReplaceAll(day, "-", ""), len(a.entries)+len(today))
	}
	r := w.r
	for range 4 + r.IntN(12) {
		c := int64(100 + r.IntN(400000))
		switch k := r.IntN(20); {
		case k < 11: // the numbers are the same at every agency on purpose
			tr := fmt.Sprintf("8%s%03d", strings.ReplaceAll(day[2:], "-", ""), len(today))
			today = append(today, pretend.Entry{Day: day, Cents: c, Type: "142", Trace: tr, Words: "HCCLAIMPMT SAMPLE PAYER, INC", ID: id()})
			a.money[tr] += c
			w.rep.Deposits++
			w.rep.Cents += c
		case k == 11: // a paper check
			ck := fmt.Sprintf("%d", 40000+len(a.entries)+len(today))
			today = append(today, pretend.Entry{Day: day, Cents: c, Type: "301", Check: ck, Words: "DEPOSIT", ID: id()})
			a.money[ck] += c
			w.rep.Deposits++
			w.rep.Cents += c
		case k == 12: // two that look exactly alike, without any number
			for range 2 {
				today = append(today, pretend.Entry{Day: day, Cents: c, Type: "165", Words: "COUNTY SUBSIDY", ID: id()})
				a.money["no number"] += c
				w.rep.Deposits++
				w.rep.Cents += c
			}
		case k == 13:
			today = append(today, pretend.Entry{Day: day, Cents: c, Type: "165", Words: "Card Processor batch 77", ID: id()})
		case k < 16:
			today = append(today, pretend.Entry{Day: day, Cents: -c, Type: "455", Words: "PAYROLL", ID: id()})
		case len(a.open) > 0: // something about an earlier deposit
			i := r.IntN(len(a.open))
			old := a.entries[a.open[i]]
			a.open = append(a.open[:i:i], a.open[i+1:]...)
			switch {
			case a.format == "ofx" && r.IntN(2) == 0:
				drop := r.IntN(3) == 0
				today = append(today, pretend.Entry{Day: day, Cents: c, Type: "CREDIT", Trace: old.Trace, Words: "HCCLAIMPMT CORRECTED", ID: id(), Fixes: old.ID, Drop: drop})
				a.money[old.Trace] -= old.Cents
				if !drop {
					a.money[old.Trace] += c
				}
				w.rep.Corrected++
			case r.IntN(8) == 0: // it looks like two deposits: nobody can tell which was meant
				tr := "7" + id()
				for range 2 {
					today = append(today, pretend.Entry{Day: day, Cents: c, Type: "142", Trace: tr, Words: "HCCLAIMPMT SAMPLE PAYER, INC", ID: id()})
				}
				today = append(today, pretend.Entry{Day: day, Cents: -c, Type: "455", Trace: tr, Words: "REVERSAL", ID: id()})
				a.money[tr] += 2 * c // a person takes the money off
				w.rep.Unclear++
			default:
				back := old.Cents
				if r.IntN(3) == 0 && back > 1 {
					back = 1 + r.Int64N(back-1)
				}
				today = append(today, pretend.Entry{Day: day, Cents: -back, Type: "455", Trace: old.Trace, Words: "REVERSAL", ID: id()})
				a.money[old.Trace] -= back
				w.rep.TakenBack++
			}
		}
	}
	for _, e := range today {
		if e.Trace != "" && e.Trace[0] == '8' && e.Cents > 0 && e.Fixes == "" {
			a.open = append(a.open, len(a.entries))
		}
		a.entries = append(a.entries, e)
	}
	w.rep.BankLines += len(today)
	name := a.id + "-" + day
	if a.format == "bai2" { // one file a day; now and then one comes days later
		if a.late != nil && (last || w.r.IntN(3) == 0) {
			w.file(a, a.id+"-"+a.lateDay, pretend.BAI2(a.account, a.lateDay, a.late))
			a.late = nil
		}
		if a.late == nil && !last && !w.Calm && w.r.IntN(12) == 0 {
			a.late, a.lateDay = today, day
			w.rep.FilesLate++
			return
		}
		raw := pretend.BAI2(a.account, day, today)
		w.file(a, name, raw)
		if !w.Calm && w.r.IntN(10) == 0 { // sent again with a new time in the header, which is another file with the same lines
			w.rep.FilesAgain++
			w.file(a, name+"-again", bytes.Replace(raw, []byte(",0600,"), []byte(",0930,"), 1))
		}
		return
	}
	from, _ := time.Parse(time.DateOnly, day) // downloads overlap
	var list []pretend.Entry
	for _, e := range a.entries {
		if e.Day > from.AddDate(0, 0, -4).Format(time.DateOnly) {
			list = append(list, e)
		}
	}
	if a.format == "ofx" {
		w.file(a, name, pretend.OFX(a.account, list))
	} else {
		w.file(a, name, pretend.CSV(list))
	}
}

func (w *world) file(a *agencyTruth, name string, raw []byte) {
	path := "/bank/files"
	if a.format == "csv" {
		path += "?account=" + a.account
	}
	send := func(raw []byte, good bool) {
		w.rep.FilesSent++
		for try := 0; ; try++ {
			var out hub.Import
			code, err := w.post(path, "application/octet-stream", name, raw, &out)
			if err != nil && try < 100 { // the program died; a person sends the file again
				w.restart()
				continue
			}
			if err != nil || code != 200 || good != (out.Status != "refused") {
				w.wrong("file %s: %d %v %+v", name, code, err, out)
			}
			return
		}
	}
	if !w.Calm && w.r.IntN(8) == 0 {
		w.rep.FilesDamaged++
		bad := bytes.Clone(raw)
		if i := bytes.Index(raw, []byte("\n16,")); a.format == "bai2" && i > 0 && w.r.IntN(2) == 0 { // one digit of an amount
			i += 8
			bad[i] = '0' + (bad[i]-'0'+1+byte(w.r.IntN(8)))%10
		} else { // cut off, never at the end of a row, where a spreadsheet looks whole
			n := len(raw)/2 + w.r.IntN(len(raw)/2-12)
			for raw[n-1] == '\n' {
				n--
			}
			bad = bad[:n]
		}
		send(bad, false)
	}
	send(raw, true)
	if !w.Calm && w.r.IntN(10) == 0 {
		w.rep.FilesAgain++
		send(raw, true)
	}
}

// ---- letters ----

func (w *world) writeLetters(i int, a *agencyTruth, day int) {
	r := w.r
	for n := range w.Letters {
		l := &letterTruth{Letter: hub.Letter{LetterID: fmt.Sprintf("%s-%03d-%03d", a.id, day, n), Kind: []string{"appeal", "records", "question", "refund"}[r.IntN(4)], AgencyID: a.id, NPI: "1234567893", ClaimNumber: fmt.Sprintf("C%d", r.IntN(1e6)), AmountCents: int64(r.IntN(200000)), Text: strings.Repeat("This is a made-up letter about a made-up trip. ", 1+r.IntN(200))}}
		p := w.set.Agencies[i].Payers[r.IntN(4)]
		l.PayerID = p.OfficeAllyID
		fax, mail := p.Fax, strings.Join(p.Mail, "\n")
		switch r.IntN(12) {
		case 0:
			l.PayerID, l.person, fax, mail = "NOBODY", true, "", ""
		case 1:
			l.Kind, l.PayerID, l.Text, l.ClaimNumber, fax, mail = "paper_request", "", []string{"signature", "physician_certification"}[r.IntN(2)], "T-1", w.set.Agencies[i].Papers.Fax, ""
		}
		l.to = fax
		if fax == "" {
			l.to = mail
		}
		if !w.Calm && !l.person {
			fate := r.IntN(12)
			key := l.LetterID + "|" + fax
			post, _, _ := strings.Cut(mail, "\n")
			switch {
			case fax != "" && fate < 2:
				w.carrier.Plan(key, "busy", "no_answer", "delivered")
			case fax != "" && fate == 2:
				w.carrier.Plan(key, "partial", "delivered")
			case fax != "" && fate == 3:
				w.carrier.Plan(key, "wrong_number")
				l.to, l.person = mail, mail == ""
			case fax != "" && fate == 4:
				w.carrier.Plan(key, "busy")
				l.to, l.person = mail, mail == ""
			case fax == "" && fate < 3:
				w.carrier.Plan(l.LetterID+"|"+post, "returned")
				l.person = true
			}
			if fax != "" && l.to == mail && mail != "" {
				w.rep.ByMail++
			}
		}
		if l.person {
			l.to = "555-FOUND"
			w.rep.Persons++
		}
		w.letters = append(w.letters, l)
		w.rep.Letters++
		raw, _ := json.Marshal(l.Letter)
		times := 1
		if !w.Calm && r.IntN(10) == 0 { // the billing side did not hear the answer and hands it over again
			times = 2 + r.IntN(2)
			w.rep.AnswersLost++
		}
		for range times {
			if code, err := w.post("/letters", "application/json", "", raw, nil); code != 200 {
				w.wrong("letter %s: %d %v", l.LetterID, code, err)
			}
		}
	}
}

// persons does what the page asks a person to do.
func (w *world) persons(ctx context.Context) {
	h := w.cur.Load()
	for _, a := range w.agency {
		qs, err := h.Questions(ctx, a.id)
		if err != nil {
			w.wrong("questions: %v", err)
		}
		for _, q := range qs {
			if q.Kind != "letter" {
				continue
			}
			body, _ := json.Marshal(map[string]any{"agency_id": a.id, "by": "Pat", "action": "send", "note": "called and asked", "fax": "555-FOUND", "mail": nil})
			if code, err := w.post("/letters/"+strings.TrimPrefix(q.Subject, "letter:")+"/resolve", "application/json", "", body, nil); code != 200 {
				w.wrong("resolve %s: %d %v", q.Subject, code, err)
			}
		}
	}
}

// ---- the comparison ----

func (w *world) compare(ctx context.Context) error {
	for _, a := range w.agency {
		got := map[string]int64{}
		for _, d := range w.feed[a.id] {
			tr := d.Trace
			if strings.HasPrefix(tr, "BANK-") {
				tr = "no number"
			}
			if d.AgencyID != a.id {
				w.wrong("%s was shown a deposit of %s", a.id, d.AgencyID)
			}
			got[tr] += d.AmountCents
		}
		for tr, c := range a.money {
			if got[tr] != c {
				w.wrong("%s trace %s: %d cents told, %d cents true", a.id, tr, got[tr], c)
			}
			delete(got, tr)
		}
		for tr, c := range got {
			w.wrong("%s trace %s: %d cents told that never came", a.id, tr, c)
		}
	}
	h, unclear := w.cur.Load(), 0
	for _, a := range w.agency {
		qs, err := h.Questions(ctx, a.id)
		if err != nil {
			return err
		}
		for _, q := range qs {
			if q.Kind == "bank" {
				unclear++
			} else {
				w.wrong("still open: %s", q.Text)
			}
		}
	}
	if unclear != w.rep.Unclear {
		w.wrong("%d questions about take-backs, and %d were unclear", unclear, w.rep.Unclear)
	}
	if qs, err := h.Questions(ctx, ""); err != nil || len(qs) != 0 && w.Calm {
		w.wrong("the billing company has %d questions left (%v)", len(qs), err)
	} else {
		if len(qs) != w.rep.FilesDamaged {
			w.wrong("%d damaged files are shown to a person, and %d were damaged", len(qs), w.rep.FilesDamaged)
		}
	}
	arrived := map[string][]*pretend.Job{}
	for key, j := range w.carrier.Jobs {
		w.rep.Jobs++
		id, _, _ := strings.Cut(key, "/")
		if j.State == "delivered" && j.Arrived == j.Pages {
			arrived[id] = append(arrived[id], j)
		}
	}
	for _, l := range w.letters {
		got := arrived[l.LetterID]
		if len(got) != 1 {
			w.wrong("letter %s arrived %d times", l.LetterID, len(got))
			continue
		}
		w.rep.Delivered++
		v, _, err := h.OneLetter(ctx, l.AgencyID, l.LetterID)
		if err != nil {
			return err
		}
		if got[0].To != l.to {
			w.wrong("letter %s went to %q, not %q", l.LetterID, got[0].To, l.to)
		}
		if v.Status != "delivered" || v.SHA256 != got[0].SHA || v.CarrierRef != got[0].Ref || v.DeliveredAt == nil || !v.DeliveredAt.Equal(got[0].At) {
			w.wrong("letter %s: what we say about it is not what the carrier did: %+v", l.LetterID, v)
		}
	}
	return nil
}
