package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/demo/payments/edi835"
)

// One of the made-up payers sends no files. Its notices come on paper, and a clerk
// types them into the paperpay part, which writes the file the payer did not send.
// app takes that one like any other, and in the end every cent has to be where it
// would have been.
const paperPayer = "T0005" // Harbor Union Plan

// typist is that clerk.
type typist struct {
	at     string            // paperpay
	Typed  int               `json:"notices"`
	Trips  int               `json:"trips"`
	Found  int               `json:"trips_found_by_name_and_day"`
	Whole  int               `json:"trips_with_one_sum"`
	Slips  int               `json:"deposit_slips"`
	Empty  int               `json:"notices_without_money"`
	Total  int64             `json:"cents"`
	Faster int               `json:"files_app_took_before_the_clerk"`
	Alike  int               `json:"notices_that_fit_two_trips_alike"`
	Lost   []string          `json:"could_not_be_entered"`
	checks map[string]string // notices with a check, by agency and check number
	seen   map[string]bool   // envelopes and slips dealt with
	empty  map[string]string // notices without money, by the number the payer gave them
	leave  bool              // only start the notices, and let whoever looks around finish them
}

type paperWhy struct {
	Kind  string `json:"why"`
	Code  string `json:"code,omitempty"`
	Cents int64  `json:"amount_cents"`
}

type paperLine struct {
	LineID string     `json:"line_id"`
	Paid   int64      `json:"paid_cents"`
	Why    []paperWhy `json:"not_paid"`
}

type paperEntry struct {
	ClaimID    string      `json:"claim_id"`
	PayerClaim string      `json:"payer_claim_number"`
	Back       bool        `json:"taken_back,omitempty"`
	Again      bool        `json:"answered_before,omitempty"`
	Lines      []paperLine `json:"lines"`
}

type paperOther struct {
	Kind    string `json:"kind"`
	ClaimID string `json:"claim_id,omitempty"`
	Cents   int64  `json:"amount_cents"`
}

type paperNotice struct {
	ID       string       `json:"notice_id,omitempty"`
	Version  int          `json:"version,omitempty"`
	AgencyID string       `json:"agency_id"`
	PayerID  string       `json:"payer_id"`
	Kind     string       `json:"kind"`
	Number   string       `json:"number"`
	Date     string       `json:"date"`
	Total    int64        `json:"total_cents"`
	Entries  []paperEntry `json:"trips"`
	Others   []paperOther `json:"others"`
	Status   string       `json:"status,omitempty"`
	File     string       `json:"file_name,omitempty"`
}

type paperClaim struct {
	ID       string   `json:"claim_id"`
	Patient  string   `json:"patient_name"`
	Day      string   `json:"service_date"`
	Cents    int64    `json:"charge_cents"`
	Answered []string `json:"answered_on"`
	Lines    []struct {
		LineID string   `json:"line_id"`
		Code   string   `json:"code"`
		Mods   []string `json:"modifiers"`
		Cents  int64    `json:"charge_cents"`
	} `json:"lines"`
}

func (r *Run) startPaper(ctx context.Context, at string) error {
	bin, err := r.build(ctx, "paperpay", "paperpay", ".")
	if err != nil {
		return err
	}
	r.start("paperpay", []string{"LM_TEST=1", "PAPERPAY_CLOCK_FILE=" + r.Clock, "APP_DATABASE_URL=" + r.DSN["app"], "APP_SETUP=" + filepath.Join(r.Dir, "setup.json")}, bin, "serve", "-addr", at, "-data", filepath.Join(r.Dir, "paperpay"))
	r.Paper = &typist{at: "http://" + at, checks: map[string]string{}, seen: map[string]bool{}, empty: map[string]string{}}
	if err := os.MkdirAll(filepath.Join(r.Dir, "drawer", "done"), 0o700); err != nil {
		return err
	}
	go r.snatch(ctx, r.outbound(), filepath.Join(r.Dir, "drawer"))
	return r.healthy(ctx, "paperpay", r.Paper.at+"/healthz")
}

func (r *Run) outbound() string { return filepath.Join(r.Dir, "world", "clearinghouse", "outbound") }

// snatch takes the files of that payer out of the clearinghouse the moment they
// are there, because app looks often.
func (r *Run) snatch(ctx context.Context, from, to string) {
	for ctx.Err() == nil {
		list, _ := filepath.Glob(filepath.Join(from, "835_*"+paperPayer+"_*"))
		for _, path := range list {
			raw, err := os.ReadFile(path)
			if err == nil && strings.Contains(string(raw), "\nIEA*") || strings.Contains(string(raw), "~IEA*") { // written to the end
				os.Rename(path, filepath.Join(to, filepath.Base(path))) //nolint:errcheck // the next round tries again
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// mail has the notices of that payer typed in from paper. app fetches the files
// from paperpay by itself.
func (r *Run) mail(ctx context.Context) error {
	if r.Paper == nil {
		return nil
	}
	time.Sleep(20 * time.Millisecond) // for the last ones of the day
	list, err := filepath.Glob(filepath.Join(r.Dir, "drawer", "835_*"))
	if err != nil {
		return err
	}
	for _, path := range list {
		name, to := filepath.Base(path), filepath.Join(r.Dir, "drawer", "done", filepath.Base(path))
		if err := os.Rename(path, to); err != nil {
			return err
		}
		if strings.HasPrefix(name, "835_COPY_") { // a file comes twice, a letter does not
			continue
		}
		raw, err := os.ReadFile(to)
		if err != nil {
			return err
		}
		if had, err := r.has(ctx, name); err != nil {
			return err
		} else if had { // app looked in the moment between; this one came the usual way
			r.Paper.Faster++
			continue
		}
		if err := r.typeIn(ctx, name, raw); err != nil {
			return err
		}
	}
	// One agency gets this payer's checks by mail in app/world too. What is in the
	// envelopes lies there.
	for _, a := range r.World.Set.Agencies {
		var got struct {
			Files []struct {
				Name string `json:"file_name"`
			} `json:"files"`
		}
		if err := get(r.Front.world+"/v1/files?agency_id="+a.AgencyID, &got); err != nil {
			return err
		}
		for _, f := range got.Files {
			if r.Paper.seen[f.Name] {
				continue
			}
			raw, err := fetch(r.Front.world + "/v1/files/" + url.PathEscape(f.Name))
			if err != nil {
				return err
			}
			if err := r.typeIn(ctx, f.Name, raw); err != nil {
				return err
			}
			r.Paper.seen[f.Name] = true
		}
	}
	return nil
}

func (r *Run) typeIn(ctx context.Context, name string, raw []byte) error {
	agency := strings.Split(name, "_")[2]
	for _, x := range edi835.Parse(string(raw)).Transactions {
		var stop *unclear
		err := again(ctx, func() error {
			stop = nil
			err := r.Paper.enter(r, agency, x)
			if errors.As(err, &stop) {
				return nil
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("typing in %s: %w", name, err)
		}
		if stop == nil {
			continue
		}
		if stop.nobody {
			r.Paper.Alike++
		} else {
			r.Paper.Lost = append(r.Paper.Lost, fmt.Sprintf("%s: %v", name, stop))
		}
		// Nobody can enter it, so the file goes the usual way, as money a person places.
		to := filepath.Join(r.outbound(), strings.Replace(name, paperPayer, "HELD", 1))
		if err := os.WriteFile(to+".part", raw, 0o600); err != nil {
			return err
		}
		if err := os.Rename(to+".part", to); err != nil {
			return err
		}
	}
	return nil
}

// has says whether app has a file already. It may be reading it this very moment.
func (r *Run) has(ctx context.Context, name string) (had bool, err error) {
	time.Sleep(50 * time.Millisecond)
	c, err := pgx.Connect(ctx, r.DSN["app"])
	if err != nil {
		return false, err
	}
	defer c.Close(ctx) //nolint:errcheck // it only read
	return had, c.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM app.seen WHERE name=$1)", name).Scan(&had)
}

// unclear is what a clerk cannot enter at all.
type unclear struct {
	why    string
	nobody bool // and nobody else could either: the paper fits two trips alike
}

func (u *unclear) Error() string { return u.why }

// kinds are the words of the form for the codes this payer uses.
var paperKinds = map[string]string{"CO-45": "contract", "PR-1": "deductible", "PR-2": "coinsurance", "PR-3": "copay", "OA-23": "other_insurance", "CO-197": "no_approval", "CO-50": "not_needed", "CO-29": "too_late", "CO-109": "not_theirs", "CO-16": "facts_missing", "CO-18": "twice"}

func whys(list []edi835.Adj, sign int64) (out []paperWhy) {
	out = []paperWhy{}
	for _, a := range list {
		code := a.Group + "-" + a.Reason
		w := paperWhy{Kind: paperKinds[code], Cents: sign * a.Cents}
		if w.Kind == "" {
			w.Kind, w.Code = "code", code
		}
		out = append(out, w)
	}
	return out
}

// enter types one notice in, as it would stand on paper.
// Started again after a crash, it goes on where it was.
func (p *typist) enter(r *Run, agency string, x *edi835.Transaction) error {
	var all struct {
		Notices []paperNotice `json:"notices"`
	}
	if err := get(p.at+"/v1/notices", &all); err != nil {
		return err
	}
	type reply struct {
		Notice   paperNotice `json:"notice"`
		Problems []string    `json:"problems"`
	}
	n := reply{}
	if i := slices.IndexFunc(all.Notices, func(y paperNotice) bool {
		return y.AgencyID == agency && y.Number == x.Trace && y.Status != "cancelled"
	}); i >= 0 {
		n.Notice = all.Notices[i]
	} else {
		pay := ""
		if q := r.Front.payer(agency, paperPayer); q != nil {
			pay = q.PayerID
		}
		head := paperNotice{AgencyID: agency, PayerID: pay, Kind: "check", Number: x.Trace, Date: x.Date, Total: x.Payment, Entries: []paperEntry{}, Others: []paperOther{}}
		if x.Payment == 0 { // a letter that says no; it has no number
			head.Kind, head.Number = "no_money", ""
		}
		if err := post(p.at+"/v1/notices", map[string]any{"by": "D. Clerk", "notice": head}, &n); err != nil {
			return err
		}
		if x.Payment == 0 {
			p.empty[agency+x.Trace] = n.Notice.ID
		}
	}
	if p.leave {
		return nil
	}
	if n.Notice.Status == "draft" {
		w := n.Notice
		w.Entries, w.Others = []paperEntry{}, []paperOther{}
		found, whole := 0, 0
		for _, c := range x.Claims {
			e, byName, sums, err := p.entry(agency, w.PayerID, c)
			if err != nil {
				return p.give(n.Notice, err)
			}
			w.Entries = append(w.Entries, *e)
			found, whole = found+byName, whole+sums
		}
		for _, a := range x.PLB {
			o := paperOther{Kind: "interest", Cents: -a.Cents}
			if a.Code == "WO" { // the paper has the payer's own number for the claim
				o = paperOther{Kind: "kept_back", Cents: max(a.Cents, -a.Cents)}
				if a.Cents < 0 {
					o.Kind = "given_back"
				}
				list, err := p.ask(agency, w.PayerID, a.Ref)
				if err != nil {
					return err
				}
				if len(list) != 1 {
					return p.give(n.Notice, &unclear{why: fmt.Sprintf("%d claims have the payer's number %s", len(list), a.Ref)})
				}
				o.ClaimID = list[0].ID
			}
			w.Others = append(w.Others, o)
		}
		if err := request("PUT", p.at+"/v1/notices/"+w.ID, w, &n); err != nil {
			return err
		}
		if len(n.Problems) > 0 {
			return p.give(n.Notice, &unclear{why: strings.Join(n.Problems, " ")})
		}
		if err := post(p.at+"/v1/notices/"+w.ID+"/finish", map[string]any{"by": "D. Clerk", "version": n.Notice.Version}, &n); err != nil {
			return err
		}
		p.Found, p.Whole = p.Found+found, p.Whole+whole
	}
	p.Typed, p.Trips, p.Total = p.Typed+1, p.Trips+len(x.Claims), p.Total+x.Payment
	if x.Payment > 0 {
		p.checks[agency+x.Trace] = n.Notice.ID
	} else {
		p.Empty++
	}
	return nil
}

// give drops a notice that cannot be entered.
func (p *typist) give(n paperNotice, why error) error {
	var no *unclear
	if !errors.As(why, &no) {
		return why
	}
	if err := post(p.at+"/v1/notices/"+n.ID+"/cancel", map[string]any{"by": "D. Clerk", "version": n.Version}, nil); err != nil {
		return err
	}
	return why
}

func (p *typist) ask(agency, payer, q string) ([]paperClaim, error) {
	var got struct {
		Claims []paperClaim `json:"claims"`
	}
	err := get(p.at+"/v1/claims?"+url.Values{"agency_id": {agency}, "payer_id": {payer}, "q": {q}}.Encode(), &got)
	return got.Claims, err
}

// entry finds the trip a part of the notice is about and lays the amounts on its lines.
func (p *typist) entry(agency, payer string, c *edi835.Claim) (e *paperEntry, byName, whole int, err error) {
	list, err := p.ask(agency, payer, c.ID)
	if err != nil {
		return nil, 0, 0, err
	}
	list = slices.DeleteFunc(list, func(x paperClaim) bool { return x.ID != c.ID })
	if len(list) == 0 { // the payer lost our number; the name and the day are on the paper too
		day := c.Date
		for _, l := range c.Lines {
			day = l.Date
		}
		if list, err = p.ask(agency, payer, c.Last+" "+c.First+" "+day); err != nil {
			return nil, 0, 0, err
		}
		if len(list) > 1 { // there and back on one day: the charge tells them apart, mostly
			list = slices.DeleteFunc(list, func(x paperClaim) bool { return x.Cents != max(c.Charge, -c.Charge) })
		}
		if len(list) > 1 && len(c.Lines) > 0 { // or the letters for where from and where to
			list = slices.DeleteFunc(list, func(x paperClaim) bool { return !slices.Equal(x.Lines[0].Mods, c.Lines[0].Mods) })
		}
		if len(list) > 1 { // or one of them has its answer
			list = slices.DeleteFunc(list, func(x paperClaim) bool { return len(x.Answered) > 0 })
		}
		if len(list) > 1 {
			return nil, 0, 0, &unclear{why: fmt.Sprintf("%d trips fit %s, %s on %s", len(list), c.Last, c.First, day), nobody: true}
		}
		if len(list) == 0 {
			return nil, 0, 0, &unclear{why: fmt.Sprintf("%d trips fit %s, %s on %s", len(list), c.Last, c.First, day)}
		}
		byName = 1
	}
	b, sign := list[0], int64(1)
	if c.Status == "22" {
		sign = -1
	}
	e = &paperEntry{ClaimID: b.ID, PayerClaim: c.PayerControl, Back: sign < 0, Again: sign > 0 && len(b.Answered) > 0}
	if len(c.Lines) == 0 { // one sum for the trip: nothing paid, for one reason
		if c.Paid != 0 || len(c.Adjs) != 1 {
			return nil, 0, 0, &unclear{why: "one sum for " + b.ID + ", and part of it was paid"}
		}
		for _, l := range b.Lines {
			w := whys(c.Adjs, sign)
			w[0].Cents = l.Cents
			e.Lines = append(e.Lines, paperLine{LineID: l.LineID, Why: w})
		}
		return e, byName, 1, nil
	}
	used := map[int]bool{}
	for _, l := range b.Lines {
		k := slices.IndexFunc(c.Lines, func(x *edi835.Line) bool { return x.ControlNo == l.LineID })
		if k < 0 {
			for j, x := range c.Lines {
				if !used[j] && x.Code == l.Code && sign*x.Charge == l.Cents {
					k = j
					break
				}
			}
		}
		if k < 0 || used[k] {
			return nil, 0, 0, &unclear{why: "the lines of " + b.ID + " are not the ones we billed"}
		}
		used[k] = true
		e.Lines = append(e.Lines, paperLine{LineID: l.LineID, Paid: sign * c.Lines[k].Paid, Why: whys(c.Lines[k].Adjs, sign)})
	}
	return e, byName, 0, nil
}

// slips writes down which checks went to the bank together, when somebody at the
// agency did so. The bank shows such a stack as one sum. Without a slip a person
// has to say it later.
func (r *Run) slips(ctx context.Context) error {
	for _, a := range r.World.Set.Agencies {
		var got struct {
			Deposits []struct {
				ID     string   `json:"deposit_id"`
				Date   string   `json:"date"`
				Traces []string `json:"traces"`
			} `json:"deposits"`
		}
		if err := get(r.Front.world+"/v1/deposits?agency_id="+a.AgencyID, &got); err != nil {
			return err
		}
		for _, d := range got.Deposits {
			if r.Paper.seen[d.ID] {
				continue
			}
			ids := []string{}
			for _, t := range d.Traces {
				if id := r.Paper.checks[a.AgencyID+t]; id != "" {
					ids = append(ids, id)
				}
			}
			if len(ids) != len(d.Traces) {
				continue // one of them is not typed in yet, or nobody could
			}
			err := again(ctx, func() error {
				err := post(r.Paper.at+"/v1/deposits", map[string]any{"by": "D. Clerk", "agency_id": a.AgencyID, "date": d.Date, "notice_ids": ids}, nil)
				if err != nil && strings.Contains(err.Error(), "went to the bank already") { // it was heard, and the answer was lost
					return nil
				}
				return err
			})
			if err != nil {
				return err
			}
			r.Paper.seen[d.ID] = true
			r.Paper.Slips++
		}
	}
	return nil
}

func fetch(at string) ([]byte, error) {
	resp, err := http.Get(at)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode != 200 {
		err = fmt.Errorf("%d: %s", resp.StatusCode, raw)
	}
	return raw, err
}

// paperAgrees says that nothing of what that payer sent was left out.
func (r *Run) paperAgrees() (out reader) {
	p := r.Paper
	out.name = "Every payment notice that came on paper was typed in, balanced to the check"
	out.wrong = p.Lost
	out.good = fmt.Sprintf("%d notices about %d trips, %s, %d deposit slips", p.Typed, p.Trips, money(p.Total), p.Slips)
	return
}
