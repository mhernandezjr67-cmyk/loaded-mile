package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/gateway/bank"
)

// Import is what reading one bank file did.
type Import struct {
	FileID   string `json:"file_id"`
	Status   string `json:"status"` // read, refused or seen_before
	Why      string `json:"why,omitempty"`
	Lines    int    `json:"lines"`
	New      int    `json:"new_lines"`
	Deposits int    `json:"deposits"`
	Changed  int    `json:"deposits_changed"`
	Asked    int    `json:"questions"`
}

func (s *Setup) account(number string) (*Agency, *Account) {
	for i := range s.Agencies {
		for j := range s.Agencies[i].Accounts {
			if s.Agencies[i].Accounts[j].Number == number {
				return &s.Agencies[i], &s.Agencies[i].Accounts[j]
			}
		}
	}
	return nil, nil
}

// format guesses only between the three kinds, so that the right rules can be used.
func format(raw []byte) string {
	s := strings.TrimLeft(string(raw[:min(len(raw), 4000)]), "\ufeff \r\n\t")
	switch {
	case strings.HasPrefix(s, "01,"):
		return "bai2"
	case strings.Contains(s, "OFXHEADER") || strings.Contains(strings.ToUpper(s), "<OFX>"):
		return "ofx"
	}
	return "csv"
}

// LoadBank reads one bank file. The whole file counts or none of it, and loading it twice changes nothing.
// account is needed only for spreadsheets, which do not say whose they are.
func (h *Hub) LoadBank(ctx context.Context, name string, raw []byte, account string) (*Import, error) {
	sum := sha256.Sum256(raw)
	rep := &Import{FileID: hex.EncodeToString(sum[:])}
	kind := format(raw)
	rules := bank.Rules{}
	if account != "" {
		if _, acc := h.Set.account(account); acc != nil {
			rules = acc.Rules
		}
	} else { // the file names its accounts; the rules of the first one we know apply
		for i := range h.Set.Agencies {
			for _, x := range h.Set.Agencies[i].Accounts {
				if x.Format == kind && strings.Contains(string(raw), x.Number) {
					rules = x.Rules
				}
			}
		}
	}
	lines, err := bank.Read(raw, account, rules)
	if err == nil {
		for _, l := range lines {
			if _, acc := h.Set.account(l.Account); acc == nil {
				err = fmt.Errorf("account ending in %s is not in the setup", last4(l.Account))
			} else if acc.Format != kind {
				err = fmt.Errorf("account ending in %s sends %s files, and this is a %s file. Two kinds of file would count its money twice", last4(l.Account), acc.Format, kind)
			}
		}
	}
	bad := err
	return rep, h.tx(ctx, func(tx pgx.Tx) error {
		// One file at a time, so numbers appear in order and no line is missed.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(727002)`); err != nil {
			return err
		}
		var was string
		err := tx.QueryRow(ctx, `SELECT status FROM bank_files WHERE file_id=$1`, rep.FileID).Scan(&was)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if was == "read" {
			rep.Status = "seen_before"
			return nil
		}
		if bad != nil { // remembered, so a person can see it, and tried again if it comes back after the setup changed
			rep.Status, rep.Why = "refused", bad.Error()
			if _, err := tx.Exec(ctx, `INSERT INTO bank_files (file_id, name, read_at, status, why) VALUES ($1,$2,$3,'refused',$4) ON CONFLICT (file_id) DO UPDATE SET why=excluded.why, read_at=excluded.read_at`, rep.FileID, name, h.Now(), rep.Why); err != nil {
				return err
			}
			rep.Asked++
			return h.ask(ctx, tx, "", "bank", "file:"+rep.FileID, "", fmt.Sprintf("The bank file %s was not used: %s.", name, strings.TrimSuffix(rep.Why, ".")))
		}
		rep.Status, rep.Lines = "read", len(lines)
		if _, err := tx.Exec(ctx, `INSERT INTO bank_files (file_id, name, read_at, status, lines) VALUES ($1,$2,$3,'read',$4) ON CONFLICT (file_id) DO UPDATE SET status='read', why='', lines=excluded.lines, read_at=excluded.read_at`, rep.FileID, name, h.Now(), len(lines)); err != nil {
			return err
		}
		ids := bank.IDs(lines)
		order := make([]int, len(lines)) // money in before money taken back, or the taking back finds nothing
		for i := range order {
			order[i] = i
		}
		slices.SortStableFunc(order, func(a, b int) int {
			if (lines[a].Cents < 0) != (lines[b].Cents < 0) {
				if lines[a].Cents < 0 {
					return 1
				}
				return -1
			}
			return a - b
		})
		for _, i := range order {
			if err := h.bankLine(ctx, tx, rep, lines[i], ids[i]); err != nil {
				return err
			}
			h.crash("in the middle of a bank file")
		}
		if _, err := tx.Exec(ctx, `UPDATE bank_files SET new_lines=$2 WHERE file_id=$1`, rep.FileID, rep.New); err != nil {
			return err
		}
		return h.settle(ctx, tx, "", "bank", "file:"+rep.FileID, "the program", "The file could be read later.")
	})
}

func last4(s string) string { return s[max(0, len(s)-4):] }

func (h *Hub) bankLine(ctx context.Context, tx pgx.Tx, rep *Import, l bank.Line, id string) error {
	ag, acc := h.Set.account(l.Account)
	trace := l.Trace()
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM bank_lines WHERE line_id=$1`, id).Scan(&n); err != nil || n > 0 {
		return err
	}
	rep.New++
	use, dep := "deposit", id
	text := strings.ToUpper(l.Text)
	notPayer := slices.ContainsFunc(acc.NotPayers, func(w string) bool { return w != "" && strings.Contains(text, strings.ToUpper(w)) })
	takesBack := l.Cents < 0 && (strings.Contains(text, "REVERS") || strings.Contains(text, "RETURN") || strings.Contains(strings.ToUpper(l.Text), "TRN*1*"))
	put := func(amount int64, date, tr string) error {
		_, err := tx.Exec(ctx, `INSERT INTO deposits (deposit_id, agency_id, date, amount_cents, trace, made_by) VALUES ($1,$2,$3,$4,$5,$6)`, dep, ag.AgencyID, date, amount, tr, id)
		return err
	}
	ask := func(format string, a ...any) error {
		rep.Asked++
		return h.ask(ctx, tx, ag.AgencyID, "bank", "line:"+id, "", fmt.Sprintf(format, a...))
	}
	money := fmt.Sprintf("$%d.%02d", abs(l.Cents)/100, abs(l.Cents)%100)
	switch {
	case l.Fixes != "":
		old := bank.RefID(l.Account, l.Fixes)
		var d, date, tr string
		err := tx.QueryRow(ctx, `SELECT coalesce(b.deposit_id,''), b.date::text, b.trace FROM bank_lines b WHERE b.line_id=$1`, old).Scan(&d, &date, &tr)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && d == "" || l.Cents < 0 && !l.Removes {
			use, dep = "question", ""
			if err := ask("The bank corrects a line of %s, and the line it corrects is not among this agency's deposits. Look at the bank's site.", l.Date); err != nil {
				return err
			}
			break
		} else if err != nil {
			return err
		}
		dep = d
		amount := l.Cents
		if l.Removes {
			amount = 0
		}
		if trace == "" {
			trace = tr
		}
		if _, err := tx.Exec(ctx, `UPDATE bank_lines SET use='replaced' WHERE line_id=$1`, old); err != nil {
			return err
		}
		if err := put(amount, date, trace); err != nil {
			return err
		}
		rep.Changed++
	case l.Cents == 0:
		use, dep = "not_from_payer", ""
	case l.Cents > 0 && notPayer:
		use, dep = "not_from_payer", ""
	case l.Cents > 0:
		if trace == "" { // it still goes on, under a name of its own, so nobody can overlook it
			trace = "BANK-" + id[4:]
		}
		if err := put(l.Cents, l.Date, trace); err != nil {
			return err
		}
		rep.Deposits++
	case takesBack:
		// The deposit it undoes has the same trace and at least that much money left.
		use, dep = "takes_back", ""
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (deposit_id) deposit_id, date::text, amount_cents FROM deposits WHERE agency_id=$1 AND trace=$2 AND $2 <> '' ORDER BY deposit_id, seq DESC`, ag.AgencyID, trace)
		if err != nil {
			return err
		}
		type had struct {
			ID, Date string
			Cents    int64
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[had])
		if err != nil {
			return err
		}
		fits := slices.DeleteFunc(slices.Clone(list), func(d had) bool { return d.Cents != -l.Cents })
		if len(fits) == 0 {
			fits = slices.DeleteFunc(list, func(d had) bool { return d.Cents < -l.Cents })
		}
		if len(fits) != 1 {
			use = "question"
			if err := ask("The bank took back %s on %s, and it is not clear which deposit that was.", money, l.Date); err != nil {
				return err
			}
			break
		}
		dep = fits[0].ID
		if err := put(fits[0].Cents+l.Cents, fits[0].Date, trace); err != nil {
			return err
		}
		rep.Changed++
	default:
		use, dep = "money_out", ""
	}
	var d *string
	if dep != "" {
		d = &dep
	}
	_, err := tx.Exec(ctx, `INSERT INTO bank_lines VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, id, ag.AgencyID, rep.FileID, last4(l.Account), l.Date, l.Cents, l.Type, trace, l.Text, use, d)
	return err
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// Deposit is one line of the list the billing program reads.
type Deposit struct {
	Seq         int64  `json:"seq"`
	DepositID   string `json:"deposit_id"`
	AgencyID    string `json:"agency_id"`
	Date        string `json:"date"`
	AmountCents int64  `json:"amount_cents"`
	Trace       string `json:"trace"`
}

func (h *Hub) Deposits(ctx context.Context, agency string, after int64) ([]Deposit, error) {
	rows, err := h.DB.Query(ctx, `SELECT seq, deposit_id, agency_id, date::text, amount_cents, trace FROM deposits WHERE agency_id=$1 AND seq>$2 ORDER BY seq LIMIT 2000`, agency, after)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Deposit])
	if out == nil {
		out = []Deposit{}
	}
	return out, err
}

type BankFile struct {
	FileID string    `json:"file_id"`
	Name   string    `json:"name"`
	ReadAt time.Time `json:"read_at"`
	Status string    `json:"status"`
	Why    string    `json:"why"`
	Lines  int       `json:"lines"`
	New    int       `json:"new_lines"`
}

func (h *Hub) BankFiles(ctx context.Context) ([]BankFile, error) {
	rows, err := h.DB.Query(ctx, `SELECT file_id, name, read_at, status, why, lines, new_lines FROM bank_files ORDER BY read_at DESC, file_id LIMIT 200`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[BankFile])
	if out == nil {
		out = []BankFile{}
	}
	return out, err
}
