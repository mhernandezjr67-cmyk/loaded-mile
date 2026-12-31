// Command ledger hands a month of ambulance billing to an accountant as journal entries.
// It reads the joined program's books (the app folder) and changes nothing there.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/ledger/month"
)

const usage = `ledger <command> [flags]

  close   close the next month and write its files   -agency BAY -month 2026-03 [-daily] [-map accounts.json] [-data data] [-out out]
  files   write the files of a closed month again    -agency BAY -month 2026-03 [-data data] [-out out]
  check   hold the accountant's trial balance against a closed month
                                                     -agency BAY -month 2026-03 -trial trial.csv [-data data]
  list    closed months, and whether anything changed behind them   -agency BAY [-data data]

DATABASE_URL names the joined program's database. close and list need it.
`

func main() {
	if err := do(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func do(ctx context.Context, args []string, say io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	agency, mon := f.String("agency", "", "agency ID"), f.String("month", "", "month, such as 2026-03")
	maps, data, out := f.String("map", "accounts.json", "our accounts and the accountant's"), f.String("data", "data", "where closed months are kept"), f.String("out", "out", "where files go")
	trial, daily := f.String("trial", "", "trial balance, CSV"), f.Bool("daily", false, "one journal for each day")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if *agency == "" || filepath.Base(*agency) != *agency || *agency == "." || *agency == ".." {
		return errors.New("name the agency with -agency")
	}
	dir := filepath.Join(*data, *agency)
	closed, err := month.Load(dir, *agency)
	if err != nil {
		return err
	}
	find := func() (*month.Close, error) {
		for _, c := range closed {
			if c.Month == *mon {
				return c, nil
			}
		}
		return nil, fmt.Errorf("%s has not closed %q", *agency, *mon)
	}
	switch args[0] {
	case "close":
		if _, err := find(); err == nil {
			return fmt.Errorf("%s: %w. Use files to write its files again", *mon, month.ErrClosed)
		}
		end := month.End(*mon)
		if end == "" {
			return fmt.Errorf("month %q should look like 2026-03", *mon)
		}
		m, err := readMap(*maps)
		if err != nil {
			return err
		}
		var before *month.Close
		if len(closed) > 0 {
			before = closed[len(closed)-1]
		}
		db, err := connect(ctx)
		if err != nil {
			return err
		}
		defer db.Close(ctx)
		c, err := closeMonth(ctx, db, *agency, *mon, m, before, *daily)
		if err != nil {
			return err
		}
		if err := month.Save(dir, c); err != nil {
			return err
		}
		fmt.Fprintf(say, "Closed %s for %s: %d lines, %d late events.\n", c.Month, c.AgencyID, len(c.Lines), c.LateCount)
		return write(*out, c, say)
	case "files":
		c, err := find()
		if err != nil {
			return err
		}
		return write(*out, c, say)
	case "check":
		c, err := find()
		if err != nil {
			return err
		}
		t, err := os.Open(*trial)
		if err != nil {
			return err
		}
		defer t.Close()
		l, err := c.Compare(t)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			fmt.Fprintln(say, "Every account agrees.")
			return nil
		}
		for _, d := range l {
			fmt.Fprintf(say, "%s: ours %s, theirs %s. %s\n", d.Account, month.Dollars(d.Ours), month.Dollars(d.Theirs), d.Words)
		}
		return fmt.Errorf("%d accounts do not agree", len(l))
	case "list":
		for _, c := range closed {
			fmt.Fprintf(say, "%s, %s, closed %s, %d late events in it\n", c.Month, c.Basis, c.ClosedAt, c.LateCount)
		}
		if len(closed) == 0 {
			fmt.Fprintln(say, "No month is closed yet.")
			return nil
		}
		db, err := connect(ctx)
		if err != nil {
			return err
		}
		defer db.Close(ctx)
		n, err := waiting(ctx, db, *agency, closed[len(closed)-1])
		if err == nil {
			fmt.Fprintf(say, "%d events dated in closed months are waiting for the next one.\n", n)
		}
		return err
	}
	return fmt.Errorf("there is no command %q\n\n%s", args[0], usage)
}

func connect(ctx context.Context) (*pgx.Conn, error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return nil, errors.New("set DATABASE_URL to the joined program's database")
	}
	return pgx.Connect(ctx, url)
}

func readMap(path string) (*month.Map, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields() // a misspelled setting must not be ignored
	m := &month.Map{}
	if err := d.Decode(m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, m.Check()
}

// settle is how long an event must have been in the books before a month may close over it.
// Numbers are given out before the work is saved, so a slow save can appear behind newer ones.
const settle = 10 * time.Minute

func begin(ctx context.Context, db *pgx.Conn, agency string) (pgx.Tx, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
		tx.Rollback(ctx) //nolint:errcheck // the first error is the one that matters
		return nil, err
	}
	return tx, nil
}

// same checks that every event a close took is still there, and that none slipped in behind it.
func same(ctx context.Context, tx pgx.Tx, agency string, c *month.Close) error {
	var n int64
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM app.txns WHERE agency_id=$1 AND txn_id<=$2 AND date<=$3", agency, c.Through, month.End(c.Month)).Scan(&n); err != nil {
		return err
	}
	if n != c.Known {
		return fmt.Errorf("the books behind %s changed: %d events, and %d when it was closed. Find out why before going on", c.Month, n, c.Known)
	}
	return nil
}

func waiting(ctx context.Context, db *pgx.Conn, agency string, c *month.Close) (n int64, err error) {
	tx, err := begin(ctx, db, agency)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nothing was written
	if err := same(ctx, tx, agency, c); err != nil {
		return 0, err
	}
	err = tx.QueryRow(ctx, "SELECT count(*) FROM app.txns WHERE agency_id=$1 AND txn_id>$2 AND date<=$3", agency, c.Through, month.End(c.Month)).Scan(&n)
	return n, err
}

func closeMonth(ctx context.Context, db *pgx.Conn, agency, mon string, m *month.Map, before *month.Close, daily bool) (*month.Close, error) {
	tx, err := begin(ctx, db, agency)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nothing was written
	end := month.End(mon)
	var now, last, newest time.Time
	var through, unsettled, fresh int64
	if err := tx.QueryRow(ctx, `SELECT now(), coalesce(max(saved_at),'epoch'), coalesce(max(date),'epoch')::timestamptz, coalesce(max(txn_id),0), count(*) FILTER (WHERE saved_at > now() - $2::interval), count(*) FILTER (WHERE saved_at > now() - $2::interval AND date <= $3)
		FROM app.txns WHERE agency_id=$1`, agency, settle, end).Scan(&now, &last, &newest, &through, &unsettled, &fresh); err != nil {
		return nil, err
	}
	if through == 0 {
		return nil, fmt.Errorf("the books hold nothing for %s", agency)
	}
	if newest.Format(time.DateOnly) <= end && now.Format(time.DateOnly) <= end {
		return nil, fmt.Errorf("%s is not over yet", mon)
	}
	if fresh > 0 {
		return nil, fmt.Errorf("%d events for %s or earlier were saved in the last %d minutes, the newest at %s. Try again in %d minutes, so none is left out", fresh, mon, int(settle.Minutes()), last.Format(time.TimeOnly), int(settle.Minutes()))
	}
	if unsettled > 0 { // newer months are being worked on: stop just before that work
		if err := tx.QueryRow(ctx, `SELECT coalesce(min(txn_id),1)-1 FROM app.txns WHERE agency_id=$1 AND saved_at > now() - $2::interval`, agency, settle).Scan(&through); err != nil {
			return nil, err
		}
	}
	past, took := "0001-01-01", int64(0)
	if before != nil {
		if err := same(ctx, tx, agency, before); err != nil {
			return nil, err
		}
		past, took = month.End(before.Month), before.Through
		if through < took {
			through = took
		}
	}
	// An event belongs here when it is dated by the end of this month and no earlier close took it.
	rows, err := tx.Query(ctx, `SELECT x.date::text, x.kind, e.account, sum(e.cents)::bigint, count(*) FROM app.txns x JOIN app.entries e USING (agency_id, txn_id)
		WHERE x.agency_id=$1 AND x.date<=$2 AND x.txn_id<=$3 AND NOT (x.date<=$4 AND x.txn_id<=$5) GROUP BY 1,2,3 ORDER BY 1,2,3`, agency, end, through, past, took)
	if err != nil {
		return nil, err
	}
	sums, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (s month.Sum, err error) {
		err = r.Scan(&s.Date, &s.Kind, &s.Account, &s.Cents, &s.Entries)
		return
	})
	if err != nil {
		return nil, err
	}
	c, err := month.Build(agency, mon, m, sums, before, daily)
	if err != nil {
		return nil, err
	}
	c.ClosedAt, c.Through = now.UTC().Format(time.RFC3339), through
	return c, tx.QueryRow(ctx, "SELECT count(*) FROM app.txns WHERE agency_id=$1 AND txn_id<=$2 AND date<=$3", agency, through, end).Scan(&c.Known)
}

func write(out string, c *month.Close, say io.Writer) error {
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	base := filepath.Join(out, c.AgencyID+"-"+c.Month)
	for _, x := range []struct {
		name string
		make func(io.Writer) error
	}{{base + "-quickbooks.csv", c.QuickBooks}, {base + "-journal.csv", c.Plain}, {base + ".md", func(w io.Writer) error { _, err := io.WriteString(w, c.Markdown(c.AgencyID)); return err }}} {
		f, err := os.OpenFile(x.name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if err := errors.Join(x.make(f), f.Close()); err != nil {
			return err
		}
		fmt.Fprintln(say, x.name)
	}
	return nil
}
