package join

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"loadedmile/app/parts"
)

// pullNotices takes in what the paperpay part made of payment notices on paper:
// payment files, read like any other from here on, and the slips that say which
// checks went to the bank together.
func (a *App) pullNotices(ctx context.Context, agency string) (did int, err error) {
	if a.Notices == nil {
		return 0, nil
	}
	if last, ok := a.noticed.Load(agency); ok && a.Clock.Now().Sub(last.(time.Time)) < time.Hour {
		return 0, nil
	}
	files, err := a.Notices.Files(ctx, agency)
	if err != nil {
		return 0, err
	}
	for _, f := range files {
		name := "paper-" + f.FileName
		var had bool
		if err := a.DB.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM seen WHERE name=$1)", name).Scan(&had); err != nil {
			return did, err
		}
		if had {
			continue
		}
		body, err := a.Notices.File(ctx, f.FileName)
		if err != nil {
			return did, err
		}
		if !isPayment(body) {
			slog.Error("paperpay gave something that is not a payment file", "file", f.FileName)
			continue
		}
		if err := a.sortIn(ctx, name, body); err != nil {
			return did, err
		}
		did++
	}
	slips, err := a.Notices.Slips(ctx, agency)
	if err != nil {
		return did, err
	}
	if err := a.In(ctx, agency, func(t *Tx) error {
		for _, s := range slips {
			if len(s.Traces) < 2 {
				continue
			}
			if err := t.exec("INSERT INTO slips (agency_id, slip_id, date, amount_cents, traces) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING", agency, s.DepositID, s.Date, s.AmountCents, s.Traces); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return did, err
	}
	a.noticed.Store(agency, a.Clock.Now())
	return did, nil
}

// daysToTheBank is how long a stack of checks may take to show up as one deposit.
const daysToTheBank = 14

// splitStacks finds the deposits that are a whole stack of checks. The bank shows
// one sum, and the slip names the checks. It waits until every check has its file.
func (t *Tx) splitStacks() error {
	raws, err := rowsOf[[]byte](t, `SELECT jsonb_build_object('slip', s.slip_id, 'traces', to_jsonb(s.traces), 'deposits',
			(SELECT coalesce(jsonb_agg(d.deposit_id), '[]') FROM deposits d WHERE d.agency_id=s.agency_id AND d.amount_cents=s.amount_cents AND d.date BETWEEN s.date AND s.date+$2::int
				AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.agency_id=d.agency_id AND p.trace=d.trace)))
		FROM slips s WHERE s.agency_id=$1 AND s.deposit_id=''`, t.Agency.AgencyID, daysToTheBank)
	if err != nil {
		return err
	}
	for _, raw := range raws {
		var s struct {
			Slip     string   `json:"slip"`
			Traces   []string `json:"traces"`
			Deposits []string `json:"deposits"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		if len(s.Deposits) != 1 {
			continue // not there yet, or two of the same amount, which a person tells apart
		}
		why, err := t.splitDeposit(s.Deposits[0], s.Traces)
		if err != nil {
			return err
		}
		if why != "" {
			continue // a payment file is still on its way
		}
		if err := t.exec("UPDATE slips SET deposit_id=$3 WHERE agency_id=$1 AND slip_id=$2", t.Agency.AgencyID, s.Slip, s.Deposits[0]); err != nil {
			return err
		}
	}
	return nil
}

// splitDeposit gives each check of a stack its own part of the deposit. The books
// stay as they are: the bank has the same money. A reason comes back when the
// checks do not make up the deposit, and then nothing changes.
func (t *Tx) splitDeposit(deposit string, traces []string) (why string, err error) {
	agency := t.Agency.AgencyID
	var date string
	var cents int64
	if ok, err := t.one("SELECT date::text, amount_cents FROM deposits WHERE agency_id=$1 AND deposit_id=$2 FOR UPDATE", []any{agency, deposit}, &date, &cents); err != nil || !ok {
		return "There is no such deposit.", err
	}
	parts, sum := make([]int64, len(traces)), int64(0)
	for i, trace := range traces {
		if slices.Contains(traces[:i], trace) {
			return "Check " + trace + " is named twice.", nil
		}
		var n, there int64
		if err := t.QueryRow(t.ctx, "SELECT count(*), coalesce(sum(amount_cents),0)::bigint FROM payments WHERE agency_id=$1 AND trace=$2", agency, trace).Scan(&n, &parts[i]); err != nil {
			return "", err
		}
		if n == 0 {
			return "No payment file for check " + trace + " has come.", nil
		}
		if err := t.QueryRow(t.ctx, "SELECT count(*) FROM deposits WHERE agency_id=$1 AND trace=$2", agency, trace).Scan(&there); err != nil {
			return "", err
		}
		if there > 0 {
			return "Check " + trace + " is in the bank already.", nil
		}
		sum += parts[i]
	}
	if sum != cents {
		return fmt.Sprintf("These checks are %s together, and the deposit is %s.", Dollars(sum), Dollars(cents)), nil
	}
	for i, trace := range traces {
		if i == 0 {
			err = t.exec("UPDATE deposits SET trace=$3, amount_cents=$4 WHERE agency_id=$1 AND deposit_id=$2", agency, deposit, trace, parts[0])
		} else {
			err = t.exec("INSERT INTO deposits (agency_id, deposit_id, date, amount_cents, trace) VALUES ($1,$2,$3,$4,$5)", agency, deposit+"/"+trace, date, parts[i], trace)
		}
		if err != nil {
			return "", err
		}
		if err := t.wakeTrace(trace); err != nil {
			return "", err
		}
	}
	return "", nil
}

// theseChecks is a person's word on which checks a deposit holds.
func (t *Tx) theseChecks(trace string, r Reply) error {
	checks := strings.FieldsFunc(r.Fields["checks"], func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\n' })
	if len(checks) < 2 {
		return no("need_checks", "Name the numbers of the checks in \"checks\", with a comma between them.")
	}
	ids, err := rowsOf[string](t, "SELECT deposit_id FROM deposits WHERE agency_id=$1 AND trace=$2 ORDER BY deposit_id", t.Agency.AgencyID, trace)
	if err != nil {
		return err
	}
	if len(ids) != 1 {
		return no("several_deposits", "%d deposits came under this number, so the checks cannot be told apart. Ask the bank.", len(ids))
	}
	why, err := t.splitDeposit(ids[0], checks)
	if err != nil {
		return err
	}
	if why != "" {
		return no("does_not_fit", "%s", why)
	}
	return nil
}

var _ parts.Notices = (*parts.PaperPay)(nil)
