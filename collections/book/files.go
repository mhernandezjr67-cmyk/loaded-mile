package book

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/collections/layout"
)

func collect(rows pgx.Rows) ([]*Account, error) { return pgx.CollectRows(rows, scan) }

// makeFile makes the next file for a collection agency when there is something to say. New debts go once a day, with the
// day's first file. Payments and recalls do not wait for that.
func (b *Book) makeFile(ctx context.Context, agency, collector string) error {
	return b.do(ctx, agency, func(t *Tx) error {
		var no int64
		var today bool
		if err := t.QueryRow(t.ctx, `SELECT coalesce(max(file_no),0)+1, coalesce(bool_or(date=$3::date),false) FROM files_out WHERE agency_id=$1 AND collector_id=$2`, agency, collector, t.Today).Scan(&no, &today); err != nil {
			return err
		}
		if !today {
			rows, err := t.Query(t.ctx, accountSQL+`WHERE a.agency_id=$1 AND a.collector_id=$2 AND a.status='ready' ORDER BY a.received_at, a.trip_id`, agency, collector)
			if err != nil {
				return err
			}
			list, err := collect(rows)
			if err != nil {
				return err
			}
			for _, a := range list {
				if err := t.judge(a, false); err != nil { // the facts as they are at this moment
					return err
				}
				if a.Status != "ready" || a.CollectorID != collector {
					continue
				}
				if err := t.place(a); err != nil {
					return err
				}
			}
		}
		rows, err := t.Query(t.ctx, `SELECT line_id, body FROM outbox WHERE agency_id=$1 AND collector_id=$2 AND file_no IS NULL ORDER BY line_id`, agency, collector)
		if err != nil {
			return err
		}
		type line struct {
			ID   int64
			Body layout.Row
		}
		lines, err := pgx.CollectRows(rows, pgx.RowToStructByPos[line])
		if err != nil || len(lines) == 0 {
			return err
		}
		ids, body := make([]int64, len(lines)), make([]layout.Row, len(lines))
		for i, l := range lines {
			ids[i], body[i] = l.ID, l.Body
			body[i]["file_no"] = cents(no)
		}
		raw := layout.Write(layout.Out, body, layout.Row{"file_no": cents(no), "date": t.Today})
		if err := t.exec(`INSERT INTO files_out (agency_id, collector_id, file_no, date, lines, body) VALUES ($1,$2,$3,$4,$5,$6)`, agency, collector, no, t.Today, len(lines), raw); err != nil {
			return err
		}
		b.crash("a file is made and not saved")
		return t.exec(`UPDATE outbox SET file_no=$1 WHERE line_id = ANY($2)`, no, ids)
	})
}

// place hands one debt over. Only what the letter to the debtor needs goes out: nothing about health, no date of birth.
func (t *Tx) place(a *Account) error {
	q, d := &a.req, &a.req.Debtor
	a.Status, a.PlacedOn = "placed", t.Today
	if err := t.save(a); err != nil {
		return err
	}
	if err := t.entry(a, "place:"+a.Ref, t.Today, "placed", q.Amounts.Owed); err != nil {
		return err
	}
	if err := t.line(a, layout.Place, layout.Row{
		"creditor": t.A.Name, "creditor_address": t.A.Address, "creditor_phone": t.A.Phone, "bill_to": q.BillTo, "first_name": d.FirstName, "last_name": d.LastName,
		"address1": d.Address1, "address2": d.Address2, "city": d.City, "state": strings.ToUpper(d.State), "zip": d.Zip, "phone": d.Phone, "language": cmp.Or(d.Language, "en"),
		"date_of_service": q.DateOfService, "itemization_date": slices.Max(q.Statements), "itemization_cents": cents(q.LastStatement), "interest_cents": "0", "fees_cents": "0",
		"payments_since_cents": cents(q.PaidSince), "credits_since_cents": cents(q.CreditsSince), "balance_cents": cents(a.WithThem), "disputed": "no", "credit_reporting": "no",
	}); err != nil {
		return err
	}
	if err := t.step(a, "the program", "placed with "+a.CollectorID, usd(a.WithThem)); err != nil {
		return err
	}
	return t.tell("placement.sent", a, map[string]any{"amount_cents": a.WithThem, "collector_name": t.A.collector(a.CollectorID).Name})
}

// FileIn is a file from a collection agency.
type FileIn struct {
	AgencyID    string `json:"agency_id"`
	CollectorID string `json:"collector_id"`
	No          int64  `json:"file_no"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Why         string `json:"why"`
	Lines       int    `json:"lines"`
	Date        string `json:"date"`
	Gross       int64  `json:"gross_cents"`
	Fee         int64  `json:"fee_cents"`
	Net         int64  `json:"net_cents"`
	Trace       string `json:"trace"`
	BankedOn    string `json:"banked_on"`
	Again       bool   `json:"seen_before"`
}

const fileInSQL = `SELECT agency_id, collector_id, coalesce(file_no,0), name, status, why, lines, coalesce(date::text,''), gross_cents, fee_cents, net_cents, trace, coalesce(banked_on::text,''), false FROM files_in `

// Load reads a file from a collection agency, all of it or nothing. The same file twice changes nothing.
func (b *Book) Load(ctx context.Context, agency, collector, name string, raw []byte) (out FileIn, err error) {
	err = b.do(ctx, agency, func(t *Tx) error {
		c := t.A.collector(collector)
		if c == nil {
			return no(404, "no_collector", "There is no collection agency %q in the setup.", collector)
		}
		id := sum([]byte(agency + "|" + collector + "|" + sum(raw)))
		one := func() error {
			rows, err := t.Query(t.ctx, fileInSQL+`WHERE file_id=$1`, id)
			if err != nil {
				return err
			}
			out, err = pgx.CollectOneRow(rows, pgx.RowToStructByPos[FileIn])
			return err
		}
		if err := one(); err == nil {
			out.Again = true
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		f, bad := layout.Read(raw)
		if bad == nil {
			var other string
			err := t.QueryRow(t.ctx, `SELECT name FROM files_in WHERE agency_id=$1 AND collector_id=$2 AND file_no=$3 AND status='read'`, agency, collector, f.No).Scan(&other)
			if err == nil {
				bad = fmt.Errorf("file number %d came before, with other lines, as %s", f.No, other)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if bad == nil && f.Date > daysAfter(t.Today, 1) {
				bad = fmt.Errorf("the file has the date %s, which is still to come", f.Date)
			}
		}
		if bad != nil {
			if err := t.exec(`INSERT INTO files_in (file_id, agency_id, collector_id, name, read_at, status, why) VALUES ($1,$2,$3,$4,$5,'refused',$6)`, id, agency, collector, name, t.Now, bad.Error()); err != nil {
				return err
			}
			if err := t.ask("file", collector+" "+name, "", fmt.Sprintf("The file %s from %s was not used: %s. Ask them for a right one.", name, c.Name, bad)); err != nil {
				return err
			}
			return one()
		}
		if err := t.exec(`INSERT INTO files_in (file_id, agency_id, collector_id, file_no, name, read_at, status, lines, date, gross_cents, fee_cents, net_cents, trace) VALUES ($1,$2,$3,$4,$5,$6,'read',$7,$8,$9,$10,$11,$12)`,
			id, agency, collector, f.No, name, t.Now, len(f.Rows), f.Date, f.Gross, f.Fee, f.Net, f.Trace); err != nil {
			return err
		}
		if err := t.apply(c, id, f); err != nil {
			return err
		}
		b.crash("a file is read and not saved")
		return one()
	})
	return out, err
}

func (t *Tx) apply(c *Collector, id string, f *layout.File) error {
	subject := fmt.Sprintf("%s %d", c.CollectorID, f.No)
	var odd []string // payment lines that a person has to look at
	var wrong, gap int64
	for _, r := range f.Rows {
		a, err := t.byRef(r["account_ref"])
		if err != nil {
			return err
		}
		if a != nil && (a.CollectorID != c.CollectorID || a.PlacedOn == "") {
			a = nil
		}
		if r["type"] == layout.Payment || r["type"] == layout.Reversal {
			amount, _ := strconv.ParseInt(r["amount_cents"], 10, 64)
			fee, _ := strconv.ParseInt(r["fee_cents"], 10, 64)
			said, err := t.money(c, id, a, r, amount, fee)
			if err != nil {
				return err
			}
			if said != "" {
				odd = append(odd, said)
			}
			if d := fee - Fee(amount, c.RateBP); d > 1 || d < -1 { // a cent is how they round
				wrong, gap = wrong+1, gap+d
			}
			continue
		}
		if a == nil {
			odd = append(odd, fmt.Sprintf("%s for %s, which is no account of ours with them.", r["type"], r["account_ref"]))
			continue
		}
		if err := t.word(c, a, r); err != nil {
			return err
		}
	}
	if len(odd) > 0 {
		n := len(odd)
		if n > 20 {
			odd = append(odd[:20], fmt.Sprintf("And %d more.", n-20))
		}
		if err := t.ask("lines", subject, "", fmt.Sprintf("File %d from %s: %s", f.No, c.Name, strings.Join(odd, " "))); err != nil {
			return err
		}
	}
	if wrong > 0 {
		word := "too much"
		if gap < 0 {
			word = "too little"
		}
		if err := t.ask("fee", subject, "", fmt.Sprintf("File %d from %s: its part is not %.4g%% on %d payments, together %s %s.", f.No, c.Name, float64(c.RateBP)/100, wrong, usd(max(gap, -gap)), word)); err != nil {
			return err
		}
	}
	if err := t.nets(c, f.No); err != nil {
		return err
	}
	// A number that was left out is a file that got lost.
	if err := t.settle("missing", subject, "the program", "the file came"); err != nil {
		return err
	}
	return t.exec(`INSERT INTO questions (agency_id, kind, subject, text, opened_at)
		SELECT $1,'missing',$2 || ' ' || n, 'File ' || n || ' from ' || $3 || ' has not come, and file ' || $4::bigint || ' has. Ask them for it.',$5::timestamptz FROM generate_series(greatest(1,$4::bigint-50),$4::bigint-1) n
		WHERE NOT EXISTS (SELECT 1 FROM files_in WHERE agency_id=$1 AND collector_id=$2 AND file_no=n AND status='read')
		ON CONFLICT (agency_id, kind, subject) WHERE closed_at IS NULL DO NOTHING`, t.A.AgencyID, c.CollectorID, c.Name, f.No, t.Now)
}

// nets looks whether each file sent the money its lines make. When more came undone than came in, they send nothing and
// may keep the rest from the next money, so a file can only be judged when the ones before it are here.
func (t *Tx) nets(c *Collector, from int64) error {
	type file struct {
		ID              string
		No              int64
		Gross, Fee, Net int64
		Carry           int64
		Asked, Whole    bool // Whole: the ten files before it are here
	}
	rows, err := t.Query(t.ctx, `SELECT f.file_id, f.file_no, f.gross_cents, f.fee_cents, f.net_cents, f.carry_cents, EXISTS (SELECT 1 FROM questions q WHERE q.agency_id=$1 AND q.kind='net' AND q.subject=$2 || ' ' || f.file_no),
			(SELECT count(*) FROM files_in b WHERE b.agency_id=$1 AND b.collector_id=$2 AND b.status='read' AND b.file_no BETWEEN f.file_no-10 AND f.file_no-1) = least(10, f.file_no-1)
		FROM files_in f WHERE agency_id=$1 AND collector_id=$2 AND status='read' AND file_no >= coalesce((SELECT max(file_no) FROM files_in WHERE agency_id=$1 AND collector_id=$2 AND status='read' AND file_no<$3),$3) ORDER BY file_no`, t.A.AgencyID, c.CollectorID, from)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[file])
	if err != nil {
		return err
	}
	last := file{}
	for _, f := range list {
		if f.No < from {
			last = f
			continue
		}
		due := f.Gross
		if c.Remits == "net" {
			due -= f.Fee
		}
		less := due + last.Carry
		left := min(less, 0)
		if last.Carry < 0 && f.Net == max(due, 0) && f.Net != max(less, 0) { // they did not keep it yet
			less, left = due, last.Carry+min(due, 0)
		}
		if left != f.Carry {
			if err := t.exec(`UPDATE files_in SET carry_cents=$2 WHERE file_id=$1`, f.ID, left); err != nil {
				return err
			}
		}
		subject := fmt.Sprintf("%s %d", c.CollectorID, f.No)
		switch {
		case f.Net == max(less, 0):
			if f.Asked {
				if err := t.settle("net", subject, "the program", "a file that came late explains it"); err != nil {
					return err
				}
			}
		case f.Whole && !f.Asked:
			if err := t.ask("net", subject, "", fmt.Sprintf("File %d from %s says %s was sent. The lines make it %s.", f.No, c.Name, usd(f.Net), usd(max(less, 0)))); err != nil {
				return err
			}
		}
		last = f
		last.Carry = left
	}
	return nil
}

// money books one payment, or one that came undone. It gives back words when a person has to look.
func (t *Tx) money(c *Collector, file string, a *Account, r layout.Row, amount, fee int64) (string, error) {
	said, err := t.count(c, file, a, r, amount, fee)
	if err != nil || r["type"] != layout.Payment {
		return said, err
	}
	// Files can come in the wrong order: perhaps it came undone in one that we have read already.
	var undone layout.Row
	var from string
	err = t.QueryRow(t.ctx, `DELETE FROM early WHERE agency_id=$1 AND collector_id=$2 AND payment_ref=$3 RETURNING line, file_id`, t.A.AgencyID, c.CollectorID, r["payment_ref"]).Scan(&undone, &from)
	if errors.Is(err, pgx.ErrNoRows) {
		return said, nil
	}
	if err != nil {
		return "", err
	}
	if undone["account_ref"] != r["account_ref"] {
		return said + fmt.Sprintf(" PAYMENT and REVERSAL %s name different accounts. The REVERSAL was not counted.", r["payment_ref"]), nil
	}
	amount, _ = strconv.ParseInt(undone["amount_cents"], 10, 64)
	fee, _ = strconv.ParseInt(undone["fee_cents"], 10, 64)
	more, err := t.count(c, from, a, undone, amount, fee)
	return strings.TrimSpace(said + " " + more), err
}

func (t *Tx) count(c *Collector, file string, a *Account, r layout.Row, amount, fee int64) (string, error) {
	pay, kind := r["payment_ref"], r["type"]
	var before int64
	var ref string
	err := t.QueryRow(t.ctx, `SELECT cents, account_ref FROM payments WHERE agency_id=$1 AND collector_id=$2 AND payment_ref=$3 AND kind=$4`, t.A.AgencyID, c.CollectorID, pay, kind).Scan(&before, &ref)
	if err == nil {
		same := "the same"
		if before != amount || ref != r["account_ref"] {
			same = "another"
		}
		return fmt.Sprintf("%s %s of %s came before, with %s amount and account. It was not counted again.", kind, pay, usd(amount), same), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	said := ""
	if kind == layout.Reversal {
		var was int64
		err := t.QueryRow(t.ctx, `SELECT cents FROM payments WHERE agency_id=$1 AND collector_id=$2 AND payment_ref=$3 AND kind='PAYMENT' AND account_ref=$4`, t.A.AgencyID, c.CollectorID, pay, r["account_ref"]).Scan(&was)
		switch {
		case errors.Is(err, pgx.ErrNoRows): // counting it now would raise somebody's debt for a payment we never saw
			if err := t.exec(`INSERT INTO early (agency_id, collector_id, payment_ref, line, file_id) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, t.A.AgencyID, c.CollectorID, pay, r, file); err != nil {
				return "", err
			}
			return fmt.Sprintf("REVERSAL %s of %s undoes a payment that has not come. It counts when the payment comes.", pay, usd(amount)), nil
		case err != nil:
			return "", err
		case was != -amount:
			return fmt.Sprintf("REVERSAL %s of %s undoes a payment of %s. It was not counted.", pay, usd(amount), usd(was)), nil
		}
	}
	if err := t.exec(`INSERT INTO payments (agency_id, collector_id, payment_ref, kind, account_ref, date, cents, fee_cents, right_fee, file_id, known) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		t.A.AgencyID, c.CollectorID, pay, kind, r["account_ref"], r["date"], amount, fee, Fee(amount, c.RateBP), file, a != nil); err != nil {
		return "", err
	}
	if a == nil {
		return fmt.Sprintf("%s %s of %s is for %s, which is no account of ours with them. Somebody paid it: find out whose it is.", kind, pay, usd(amount), r["account_ref"]), nil
	}
	key := "money:" + t.A.AgencyID + ":" + c.CollectorID + ":" + kind + ":" + pay
	if err := t.entry(a, key, r["date"], "collected", -amount); err != nil {
		return "", err
	}
	event, news := "collected.posted", map[string]any{"date": r["date"], "amount_cents": amount, "fee_cents": fee, "payment_ref": pay, "was_with_us": a.Status != "placed"}
	if amount < 0 {
		event = "collected.reversed"
	}
	if a.Status == "placed" {
		if err := t.tell(event, a, news); err != nil {
			return "", err
		}
		if a.WithThem <= 0 {
			return said, t.closing(a, c.Name, "paid", "paid", "account.paid")
		}
		return said, nil
	}
	// The debt is the billing side's again. The money counts for the patient all the same.
	if err := t.entry(a, key+":back", r["date"], "taken_back", amount); err != nil {
		return "", err
	}
	if err := t.tell(event, a, news); err != nil {
		return "", err
	}
	if last := cmp.Or(a.StoppedOn, a.ClosedOn); amount > 0 && last != "" && r["date"] > daysAfter(last, 5) {
		said = fmt.Sprintf("They took %s on %s for trip %s, which they were to leave alone since %s.", usd(amount), r["date"], a.TripID, last)
	}
	return said, nil
}

// word takes what they say about an account.
func (t *Tx) word(c *Collector, a *Account, r layout.Row) error {
	if err := t.step(a, c.Name, "said "+r["type"], strings.TrimSpace(r["reason"]+" "+r["words"])); err != nil {
		return err
	}
	detail := strings.TrimSpace(cmp.Or(r["words"], r["reason"]))
	out := a.Status == "placed"
	switch r["type"] {
	case layout.Got:
		if a.AcceptedOn == "" {
			a.AcceptedOn = r["date"]
		}
		if err := t.settle("no_answer", a.Ref, "the program", "they have it"); err != nil {
			return err
		}
		return t.save(a)
	case layout.Refused, layout.Return:
		outcome := map[string]string{layout.Refused: "refused", layout.Return: "returned"}[r["type"]]
		if out {
			return t.closing(a, c.Name, outcome, cmp.Or(detail, "no reason given"), "account."+outcome)
		}
		if a.Status == "stopping" {
			return t.stopped(a, c)
		}
	case layout.Recalled:
		if out {
			return t.closing(a, c.Name, "returned", "they stopped without being asked", "account.returned")
		}
		if a.Status == "stopping" {
			return t.stopped(a, c)
		}
	case layout.Dispute:
		if err := t.tell("dispute.reported", a, map[string]any{"date": r["date"], "detail": detail}); err != nil {
			return err
		}
		if !out || a.DisputedOn != "" {
			return nil
		}
		a.DisputedOn, a.Dispute = r["date"], detail
		if err := t.ask("dispute", a.Ref, daysAfter(r["date"], disputeDays-5), fmt.Sprintf("Trip %s: the patient told %s that the bill is wrong: %q. %s has stopped until we answer. After %s the debt comes back by itself.", a.TripID, c.Name, detail, c.Name, daysAfter(r["date"], disputeDays))); err != nil {
			return err
		}
		return t.save(a)
	case layout.Died, layout.Bankrupt, layout.Insurance:
		event := map[string]string{layout.Died: "death.reported", layout.Bankrupt: "bankruptcy.reported", layout.Insurance: "insurance.reported"}[r["type"]]
		if err := t.tell(event, a, map[string]any{"date": r["date"], "detail": detail}); err != nil {
			return err
		}
		if out {
			return t.stop(a, c.Name, map[string]string{layout.Died: "death", layout.Bankrupt: "bankruptcy", layout.Insurance: "insurance_added"}[r["type"]])
		}
	}
	return nil
}

func (t *Tx) stopped(a *Account, c *Collector) error {
	outcome := "recalled"
	if a.StopReason == "paid" {
		outcome = "paid"
	}
	return t.closing(a, c.Name, outcome, "", "account.left")
}

// exchange puts files into the folder for a collection agency and reads what lies there from it.
func (b *Book) exchange(ctx context.Context, a Agency) error {
	if b.Folder == "" || b.Quiet {
		return nil
	}
	rows, err := b.DB.Query(ctx, `SELECT collector_id, file_no, body FROM files_out WHERE agency_id=$1 AND put_at IS NULL ORDER BY collector_id, file_no`, a.AgencyID)
	if err != nil {
		return err
	}
	type file struct {
		Collector string
		No        int64
		Body      []byte
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[file])
	if err != nil {
		return err
	}
	for _, f := range list {
		dir := filepath.Join(b.Folder, a.AgencyID, f.Collector, "to_them")
		name := filepath.Join(dir, OutName(a.AgencyID, f.Collector, f.No))
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(name+".part", f.Body, 0o600)); err != nil {
			return err
		}
		if err := os.Rename(name+".part", name); err != nil {
			return err
		}
		b.crash("a file lies in the folder and we do not know it")
		if _, err := b.DB.Exec(ctx, `UPDATE files_out SET put_at=$4 WHERE agency_id=$1 AND collector_id=$2 AND file_no=$3`, a.AgencyID, f.Collector, f.No, b.Now()); err != nil {
			return err
		}
	}
	for _, c := range a.Collectors {
		dir := filepath.Join(b.Folder, a.AgencyID, c.CollectorID)
		names, err := filepath.Glob(filepath.Join(dir, "from_them", "*.csv"))
		if err != nil {
			return err
		}
		slices.Sort(names)
		for _, name := range names {
			at, err := os.Lstat(name)
			if err != nil || !at.Mode().IsRegular() || at.Size() > 32<<20 {
				slog.Warn("left a file alone", "name", filepath.Base(name))
				continue
			}
			raw, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			if _, err := layout.Read(raw); err != nil && time.Since(at.ModTime()) < 10*time.Minute {
				continue // perhaps they are still writing it
			}
			f, err := b.Load(ctx, a.AgencyID, c.CollectorID, filepath.Base(name), raw)
			if err != nil {
				return err
			}
			b.crash("a file is read and still lies there")
			to := filepath.Join(dir, f.Status)
			if err := os.MkdirAll(to, 0o700); err != nil {
				return err
			}
			if err := os.Rename(name, filepath.Join(to, sum(raw)[:8]+"-"+filepath.Base(name))); err != nil {
				return err
			}
		}
	}
	return nil
}

func OutName(agency, collector string, no int64) string {
	return fmt.Sprintf("%s_%s_%06d.csv", agency, collector, no)
}

// bank asks the gateway part what reached the bank, and looks for the money that the collection agencies say they sent.
func (b *Book) bank(ctx context.Context, agency string) error {
	if b.Set.Bank == "" {
		return nil
	}
	var after int64
	if err := b.DB.QueryRow(ctx, `SELECT coalesce(max(seq),0) FROM deposits WHERE agency_id=$1`, agency).Scan(&after); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(b.Set.Bank, "/")+"/bank/deposits?agency_id="+url.QueryEscape(agency)+"&after="+cents(after), nil)
	if err != nil {
		return err
	}
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("the bank part does not answer: %w", err.(*url.Error).Err) // without the address, which can hold a key
	}
	defer res.Body.Close()
	var in struct {
		Deposits []struct {
			Seq       int64  `json:"seq"`
			DepositID string `json:"deposit_id"`
			Date      string `json:"date"`
			Cents     int64  `json:"amount_cents"`
			Trace     string `json:"trace"`
		} `json:"deposits"`
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("the bank part answered %s", res.Status)
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("the bank part: %w", err)
	}
	if len(in.Deposits) == 0 {
		return nil
	}
	return b.do(ctx, agency, func(t *Tx) error {
		for _, d := range in.Deposits {
			if err := t.exec(`INSERT INTO deposits (agency_id, deposit_id, seq, date, cents, trace) VALUES ($1,$2,$3,$4,$5,$6)
				ON CONFLICT (agency_id, deposit_id) DO UPDATE SET seq=excluded.seq, date=excluded.date, cents=excluded.cents, trace=excluded.trace WHERE deposits.seq < excluded.seq`,
				agency, d.DepositID, d.Seq, d.Date, d.Cents, d.Trace); err != nil {
				return err
			}
		}
		// The bank changed its mind about a deposit that we had matched.
		if err := t.exec(`UPDATE files_in f SET deposit_id=NULL, banked_on=NULL FROM deposits d WHERE f.agency_id=$1 AND d.agency_id=$1 AND d.deposit_id=f.deposit_id AND d.cents<>f.net_cents`, agency); err != nil {
			return err
		}
		if err := t.exec(`WITH maybe AS (SELECT DISTINCT ON (f.file_id) f.file_id, d.deposit_id, d.date FROM files_in f JOIN deposits d ON d.agency_id=f.agency_id AND d.trace=f.trace AND d.cents=f.net_cents
				WHERE f.agency_id=$1 AND f.status='read' AND f.net_cents>0 AND f.deposit_id IS NULL AND NOT EXISTS (SELECT 1 FROM files_in x WHERE x.deposit_id=d.deposit_id) ORDER BY f.file_id, d.seq),
				pair AS (SELECT DISTINCT ON (deposit_id) * FROM maybe ORDER BY deposit_id, file_id)
			UPDATE files_in f SET deposit_id=p.deposit_id, banked_on=p.date FROM pair p WHERE f.file_id=p.file_id`, agency); err != nil {
			return err
		}
		if err := t.exec(`UPDATE questions q SET closed_at=$2, closed_by='the program', note='the bank shows it' FROM files_in f
			WHERE q.agency_id=$1 AND q.kind IN ('not_banked','bank_amount') AND q.closed_at IS NULL AND f.agency_id=$1 AND q.subject=f.collector_id || ' ' || f.file_no AND f.deposit_id IS NOT NULL`, agency, t.Now); err != nil {
			return err
		}
		return t.exec(`INSERT INTO questions (agency_id, kind, subject, text, opened_at)
			SELECT $1,'bank_amount', f.collector_id || ' ' || f.file_no, f.collector_id || ' says it sent ' || to_char(f.net_cents/100.0,'FM$999,999,990.00') || ' (trace ' || f.trace || '). The bank shows ' || to_char(d.cents/100.0,'FM$999,999,990.00') || '.', $2::timestamptz
			FROM files_in f JOIN deposits d ON d.agency_id=f.agency_id AND d.trace=f.trace WHERE f.agency_id=$1 AND f.status='read' AND f.net_cents>0 AND f.deposit_id IS NULL AND d.cents<>f.net_cents
				AND NOT EXISTS (SELECT 1 FROM files_in x WHERE x.deposit_id=d.deposit_id)
			ON CONFLICT (agency_id, kind, subject) WHERE closed_at IS NULL DO UPDATE SET text=excluded.text`, agency, t.Now)
	})
}
