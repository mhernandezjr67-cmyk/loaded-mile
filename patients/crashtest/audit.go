package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// audit checks every bill from the tables alone. It uses none of the program's own
// code, so a mistake there cannot hide itself here.
func audit(ctx context.Context, dsn string, agencies []string, t *town) int {
	var db *pgx.Conn
	check(again(func() (err error) { db, err = pgx.Connect(ctx, dsn); return }))
	defer db.Close(ctx)
	wrong := 0
	bad := func(what string, n int, example string) {
		if n > 0 {
			wrong++
			fmt.Printf("WRONG: %s: %d, such as %s\n", what, n, example)
		}
	}
	ends, tally := map[string]int{}, map[string]int{}
	must(db.Exec(ctx, "SET search_path = patients; SET timezone = 'America/Chicago'"))
	must(db.Exec(ctx, "SELECT set_config('app.today', $1, false)", t.today()))
	for _, agency := range agencies {
		must(db.Exec(ctx, "SELECT set_config('app.agency_id', $1, false)", agency))
		// Each question lists trips where something is wrong.
		ask := func(what, sql string) {
			rows, err := db.Query(ctx, sql, agency)
			check(err)
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				fmt.Fprintln(os.Stderr, what, err)
				os.Exit(1)
			}
			if len(ids) > 0 {
				bad(agency+": "+what, len(ids), ids[0])
			}
		}
		ask("money left on a bill that is over", `SELECT a.trip_id FROM accounts a WHERE a.agency_id=$1 AND a.status IN ('paid','closed','not_billable')
			AND (SELECT coalesce(sum(amount_cents),0) FROM ledger l WHERE l.agency_id=a.agency_id AND l.trip_id=a.trip_id) <> 0`)
		ask("nothing owed on a bill that is open or in collections", `SELECT a.trip_id FROM accounts a WHERE a.agency_id=$1 AND a.status IN ('open','collections')
			AND (SELECT coalesce(sum(amount_cents),0) FROM ledger l WHERE l.agency_id=a.agency_id AND l.trip_id=a.trip_id) <= 0`)
		ask("a bill nobody will ever touch again: open, not paused, no plan, no next statement, nothing waiting", `SELECT a.trip_id FROM accounts a WHERE a.agency_id=$1 AND a.status='open' AND a.next_statement_on IS NULL
			AND NOT EXISTS (SELECT 1 FROM pauses p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.closed_on IS NULL)
			AND NOT EXISTS (SELECT 1 FROM plans p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.status='active')
			AND NOT EXISTS (SELECT 1 FROM approvals p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.status='waiting')
			AND NOT (a.due_on >= current_setting('app.today')::date OR a.first_statement_on + 120 > current_setting('app.today')::date)`)
		ask("two statements in one day", `SELECT trip_id FROM messages WHERE agency_id=$1 AND kind='statement' AND channel='mail' AND status='test_sent' GROUP BY trip_id, created_on HAVING count(*) > 1`)
		ask("statements closer than 30 days in one round", `SELECT DISTINCT trip_id FROM (SELECT trip_id, created_on, split_part(once_key,':',3) AS cycle,
			lag(created_on) OVER (PARTITION BY trip_id, split_part(once_key,':',3) ORDER BY created_on) AS before FROM messages WHERE agency_id=$1 AND kind='statement' AND channel='mail') m WHERE created_on < before + 30`)
		ask("more than four statements in one round", `SELECT DISTINCT trip_id FROM messages WHERE agency_id=$1 AND kind='statement' AND channel='mail' GROUP BY trip_id, split_part(once_key,':',3) HAVING count(*) > 4`)
		ask("a gap in the statement numbers", `SELECT DISTINCT trip_id FROM messages WHERE agency_id=$1 AND kind='statement' AND channel='mail' GROUP BY trip_id, split_part(once_key,':',3)
			HAVING max(split_part(once_key,':',4)::int) <> count(*)`)
		// The log has the moment a pause began and ended; the pauses table has only the day.
		ask("a bill or reminder went out during a pause", `WITH moves AS (SELECT trip_id, at, audit_id, CASE action WHEN 'pause.opened' THEN 1 ELSE -1 END AS n FROM audit_log WHERE agency_id=$1 AND action IN ('pause.opened','pause.closed')),
			open AS (SELECT trip_id, at, sum(n) OVER (PARTITION BY trip_id ORDER BY audit_id) AS depth, lead(at) OVER (PARTITION BY trip_id ORDER BY audit_id) AS until FROM moves)
			SELECT DISTINCT m.trip_id FROM messages m JOIN open o ON o.trip_id=m.trip_id AND o.depth > 0 AND m.created_at > o.at AND (o.until IS NULL OR m.created_at < o.until)
			WHERE m.agency_id=$1 AND m.kind IN ('statement','reminder','plan_due','plan_late') AND m.status='test_sent'`)
		ask("a notice that was made before a pause and sent during it", `WITH moves AS (SELECT trip_id, at, audit_id, CASE action WHEN 'pause.opened' THEN 1 ELSE -1 END AS n FROM audit_log WHERE agency_id=$1 AND action IN ('pause.opened','pause.closed')),
			open AS (SELECT trip_id, at, sum(n) OVER (PARTITION BY trip_id ORDER BY audit_id) AS depth, lead(at) OVER (PARTITION BY trip_id ORDER BY audit_id) AS until FROM moves)
			SELECT DISTINCT m.trip_id FROM messages m JOIN open o ON o.trip_id=m.trip_id AND o.depth > 0 AND m.sent_at > o.at AND (o.until IS NULL OR m.sent_at < o.until)
			WHERE m.agency_id=$1 AND m.kind IN ('statement','reminder','plan_due','plan_late') AND m.status='test_sent'`)
		ask("a write-off, refund or collections with no approval by a second person", `SELECT l.trip_id FROM ledger l LEFT JOIN approvals p ON p.approval_id=l.approval_id AND p.status='approved' AND p.decided_by <> p.asked_by AND p.amount_cents=abs(l.amount_cents)
			WHERE l.agency_id=$1 AND l.kind IN ('write_off','refund') AND p.approval_id IS NULL
			UNION SELECT a.trip_id FROM accounts a WHERE a.agency_id=$1 AND a.status='collections' AND NOT EXISTS (SELECT 1 FROM approvals p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.kind='collections' AND p.status='approved')`)
		ask("collections before 120 days or four statements", `SELECT p.trip_id FROM approvals p JOIN accounts a USING (agency_id, trip_id) WHERE p.agency_id=$1 AND p.kind='collections' AND p.status='approved'
			AND (p.asked_at::date < a.first_statement_on + 120 OR a.statements_sent < 4)`)
		ask("payments and events that do not match", `SELECT l.trip_id FROM ledger l WHERE l.agency_id=$1 AND l.kind='payment' GROUP BY l.agency_id, l.trip_id
			HAVING count(*) <> (SELECT count(*) FROM outbox o WHERE o.agency_id=l.agency_id AND o.trip_id=l.trip_id AND o.type='payment.posted')`)
		ask("a plan whose payments do not match the money taken", `SELECT p.trip_id FROM plans p WHERE p.agency_id=$1 AND p.status='done'
			AND (SELECT sum(paid_cents) FROM installments i WHERE i.plan_id=p.plan_id) <> p.total_cents`)
		ask("an envelope whose first page does not list what is in it", `SELECT envelope_id FROM envelopes e WHERE e.agency_id=$1 AND (e.bills <> (SELECT count(*) FROM messages m WHERE m.envelope_id=e.envelope_id)
			OR EXISTS (SELECT 1 FROM messages m WHERE m.envelope_id=e.envelope_id AND (m.kind NOT IN ('statement','answer') OR m.channel <> 'mail' OR m.status <> 'test_sent' OR position(m.trip_id IN e.cover) = 0)))`)
		ask("bills of two people or two addresses in one envelope", `SELECT m.envelope_id FROM messages m JOIN accounts a USING (agency_id, trip_id) WHERE m.agency_id=$1 AND m.envelope_id IS NOT NULL GROUP BY 1 HAVING count(DISTINCT a.person_key) > 1 OR count(DISTINCT m.send_to) > 1`)
		ask("an email left out that nobody sent", `SELECT m.trip_id FROM messages m JOIN accounts a USING (agency_id, trip_id) WHERE m.agency_id=$1 AND m.status='merged' AND NOT EXISTS (SELECT 1 FROM messages o JOIN accounts b USING (agency_id, trip_id)
			WHERE o.agency_id=$1 AND b.person_key=a.person_key AND o.status='test_sent' AND o.sent_at=m.sent_at AND o.kind=m.kind AND o.channel=m.channel AND o.send_to=m.send_to)`)
		ask("a first statement that waited too long", `SELECT trip_id FROM accounts a WHERE agency_id=$1 AND cycle=1 AND first_statement_on > created_at::date + 32 AND NOT EXISTS (SELECT 1 FROM pauses p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id)`)
		ask("something still waiting to go out", `SELECT DISTINCT trip_id FROM messages WHERE agency_id=$1 AND status='queued' AND channel <> 'text'`)

		type row struct {
			status    string
			paid      int64
			bills, ev int
		}
		got := map[string]row{}
		rows, _ := db.Query(ctx, `SELECT a.trip_id, a.status, (SELECT coalesce(-sum(amount_cents),0)::bigint FROM ledger l WHERE l.agency_id=a.agency_id AND l.trip_id=a.trip_id AND kind='payment'),
			(SELECT count(*)::int FROM messages m WHERE m.agency_id=a.agency_id AND m.trip_id=a.trip_id AND m.kind IN ('statement','reminder') AND m.status='test_sent'),
			(SELECT count(*)::int FROM outbox o WHERE o.agency_id=a.agency_id AND o.trip_id=a.trip_id AND o.type='claim.refile_requested') FROM accounts a WHERE a.agency_id=$1`, agency)
		var id string
		var r row
		_, err := pgx.ForEachRow(rows, []any{&id, &r.status, &r.paid, &r.bills, &r.ev}, func() error { got[id] = r; return nil })
		check(err)
		for _, p := range t.order {
			if p.agency != agency {
				continue
			}
			r, here := got[p.trip]
			switch {
			case !here:
				bad("a balance was lost", 1, p.trip)
			case r.status != p.kind.ends:
				ends[fmt.Sprintf("%q ended as %s, not %s", p.kind.name, r.status, p.kind.ends)]++
			case r.paid != p.paid:
				bad(fmt.Sprintf("%s paid %s and the books say", agency, money(p.paid)), 1, p.trip+" "+money(r.paid))
			}
			if !p.kind.bills && r.bills > 0 {
				bad("billed someone who may not be billed", r.bills, p.trip)
			}
			tally[p.kind.name]++
			tally["~bills and reminders"] += r.bills
			tally["~cents paid"] += int(r.paid)
		}
	}
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range ends {
			if !yield(k) {
				return
			}
		}
	}) {
		bad(k, ends[k], "see the accounts table")
	}
	names := []string{}
	for k := range tally {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		fmt.Printf("%9d %s\n", tally[k], strings.TrimPrefix(k, "~"))
	}
	if wrong > 0 {
		fmt.Printf("FAILED: %d things are wrong.\n", wrong)
		return 1
	}
	fmt.Println("PASSED: every bill ended where it should, every cent is where it belongs, and nobody was billed during a pause.")
	return 0
}
