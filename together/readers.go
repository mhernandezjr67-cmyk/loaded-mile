package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The reports and the ledger read app's books with their own eyes. When app
// starts to book something in a new way, they are the first to go wrong, so the
// finished season is given to both.

type reader struct {
	name, good string
	wrong      []string
}

func (r *Run) readers(ctx context.Context) ([]reader, error) {
	dsn, err := r.copyBooks(ctx)
	if err != nil {
		return nil, err
	}
	out := []reader{}
	a, err := r.reports(ctx, dsn)
	if err != nil {
		return nil, err
	}
	b, err := r.ledger(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return append(out, a, b), nil
}

// copyBooks makes a copy that looks an hour older. The ledger rightly refuses a
// month while entries for it are minutes old.
func (r *Run) copyBooks(ctx context.Context) (string, error) {
	c, err := pgx.Connect(ctx, r.DB.Admin)
	if err != nil {
		return "", err
	}
	defer c.Close(ctx)
	for _, q := range []string{"DROP DATABASE IF EXISTS together_copy WITH (FORCE)", "CREATE DATABASE together_copy TEMPLATE together_app OWNER together_app"} {
		if _, err := c.Exec(ctx, q); err != nil {
			return "", fmt.Errorf("copying the books: %w", err)
		}
	}
	at := strings.LastIndex(r.DSN["app"], "/together_app") // the user before it has the same name
	if at < 0 {
		return "", errors.New("the copy has no address")
	}
	dsn := r.DSN["app"][:at] + "/together_copy" + r.DSN["app"][at+len("/together_app"):]
	conf, err := pgx.ParseConfig(r.DB.Admin)
	if err != nil {
		return "", err
	}
	conf.Database = "together_copy"
	d, err := pgx.ConnectConfig(ctx, conf)
	if err != nil {
		return "", err
	}
	defer d.Close(ctx)
	_, err = d.Exec(ctx, "SET session_replication_role = replica; UPDATE app.txns SET saved_at = saved_at - interval '1 hour'")
	return dsn, err
}

func (r *Run) reports(ctx context.Context, dsn string) (reader, error) {
	out := reader{name: "The reports work out the same numbers a second way"}
	bin, err := r.build(ctx, "reports", "reports", ".")
	if err != nil {
		return out, err
	}
	first, _ := time.Parse("2006-01", r.LastMonth)
	for _, day := range []string{first.AddDate(0, -2, -1).Format(time.DateOnly), first.AddDate(0, 1, -1).Format(time.DateOnly)} {
		c := exec.CommandContext(ctx, bin, "check", "-day", day)
		c.Env = append(os.Environ(), "APP_DATABASE_URL="+dsn, "APP_SETUP="+filepath.Join(r.Dir, "setup.json"))
		raw, err := c.CombinedOutput()
		if err != nil {
			out.wrong = append(out.wrong, day+": "+lastLines(string(raw), 6))
		}
	}
	out.good = "as of two days"
	return out, nil
}

func (r *Run) ledger(ctx context.Context, dsn string) (reader, error) {
	out := reader{name: "The accountant's journal ends where the books end, account by account"}
	bin, err := r.build(ctx, "ledger", "ledger", ".")
	if err != nil {
		return out, err
	}
	data, months := filepath.Join(r.Dir, "ledger"), 0
	names := map[string]map[string]string{} // every account under its own name, so both sides can be compared
	for _, k := range []string{"owed", "bank", "card_payments", "payer_cash_due", "collections", "charges", "contractual", "written_off", "payer_adjustments"} {
		names[k] = map[string]string{"name": k}
	}
	chart := filepath.Join(data, "accounts.json")
	if err := write(chart, map[string]any{"basis": "accrual", "accounts": names}); err != nil {
		return out, err
	}
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return out, err
	}
	defer c.Close(ctx)
	for _, a := range r.Office.agencies {
		for m := "2026-03"; m <= r.LastMonth; m = nextMonth(m) {
			c := exec.CommandContext(ctx, bin, "close", "-agency", a, "-month", m, "-map", chart, "-data", data, "-out", filepath.Join(data, "files"))
			c.Env = append(os.Environ(), "DATABASE_URL="+dsn)
			if raw, err := c.CombinedOutput(); err != nil {
				out.wrong = append(out.wrong, a+" "+m+": "+lastLines(string(raw), 3))
				break
			}
			months++
		}
		if len(out.wrong) > 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(data, a, r.LastMonth+".json"))
		if err != nil {
			return out, err
		}
		var month struct {
			Balances []struct {
				Account string `json:"account"`
				Closing int64  `json:"closing_cents"`
			} `json:"balances"`
		}
		if err := json.Unmarshal(raw, &month); err != nil {
			return out, err
		}
		got, want := map[string]int64{}, map[string]int64{}
		for _, b := range month.Balances {
			got[b.Account] += b.Closing
		}
		err = pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", a); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `SELECT e.account, sum(e.cents)::bigint FROM app.entries e JOIN app.txns x USING (agency_id, txn_id)
				WHERE e.agency_id=$1 AND x.date < ($2 || '-01')::date + interval '1 month' GROUP BY 1`, a, r.LastMonth)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var k string
				var v int64
				if err := rows.Scan(&k, &v); err != nil {
					return err
				}
				want[k] = v
			}
			return rows.Err()
		})
		if err != nil {
			return out, err
		}
		for k := range got {
			want[k] += 0
		}
		for k, v := range want {
			if got[k] != v {
				out.wrong = append(out.wrong, fmt.Sprintf("%s %s: the journal says %s, the books %s", a, k, money(got[k]), money(v)))
			}
		}
	}
	out.good = fmt.Sprintf("%d months closed", months)
	return out, nil
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(l[max(0, len(l)-n):], " | ")
}
