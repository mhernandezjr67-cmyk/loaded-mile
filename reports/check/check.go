// Package check works out the main numbers a second time, with plain SQL on the books, and compares. It shares nothing with
// the reports but the names of the numbers.
package check

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"loadedmile/reports/facts"
	"loadedmile/reports/sums"
)

// Each query gives rows of cell, trips, cents. $1 is the agency, $2 the day of the report, $3 its time zone.
// Only trips with a day of service up to $2 count.
var queries = []string{
	// What is open, and what was paid too much.
	`WITH o AS (SELECT t.trip_id, sum(e.cents) AS c FROM t JOIN app.entries e ON e.agency_id=$1 AND e.trip_id=t.trip_id AND e.account='owed' JOIN app.txns x ON x.agency_id=$1 AND x.txn_id=e.txn_id AND x.date<=$2 GROUP BY 1)
	 SELECT CASE WHEN c>0 THEN 'open' ELSE 'credit' END, count(*), sum(c) FROM o WHERE c<>0 GROUP BY 1`,
	`WITH o AS (SELECT t.trip_id, t.service_date, sum(e.cents) AS c FROM t JOIN app.entries e ON e.agency_id=$1 AND e.trip_id=t.trip_id AND e.account='owed' JOIN app.txns x ON x.agency_id=$1 AND x.txn_id=e.txn_id AND x.date<=$2 GROUP BY 1,2)
	 SELECT 'age/'||CASE WHEN $2-service_date<31 THEN '0-30' WHEN $2-service_date<61 THEN '31-60' WHEN $2-service_date<91 THEN '61-90' WHEN $2-service_date<121 THEN '91-120' ELSE '121+' END, count(*), sum(c) FROM o WHERE c>0 GROUP BY 1`,
	// Money by kind. What it did to "owed" says what it was; money from payers is all that is left.
	`SELECT 'total/charge', count(DISTINCT t.trip_id), sum(e.cents) FROM t JOIN app.txns x ON x.agency_id=$1 AND x.trip_id=t.trip_id AND x.date<=$2 AND x.kind='charge' JOIN app.entries e ON e.agency_id=$1 AND e.txn_id=x.txn_id AND e.account='owed'`,
	`SELECT 'total/'||a, count(DISTINCT t.trip_id), -sum(e.cents) FROM t JOIN app.entries e ON e.agency_id=$1 AND e.trip_id=t.trip_id JOIN app.txns x ON x.agency_id=$1 AND x.txn_id=e.txn_id AND x.date<=$2
	   CROSS JOIN LATERAL (SELECT CASE e.account WHEN 'card_payments' THEN 'patient' ELSE e.account END) n(a) WHERE e.account IN ('contractual','written_off','collections','card_payments') GROUP BY 1`,
	`SELECT 'month/'||to_char(t.service_date,'YYYY-MM')||'/charge', count(*), sum(e.cents) FROM t JOIN app.txns x ON x.agency_id=$1 AND x.once_key='charge:'||t.claim_id AND x.date<=$2 JOIN app.entries e ON e.agency_id=$1 AND e.txn_id=x.txn_id AND e.account='owed' GROUP BY 1`,
	// Payers' first answers, from the lines of the payment files.
	`WITH l AS (SELECT p.trip_id, p.payer_id, p.body->>'answer_id' AS ans, min(p.seq) AS seq, min(p.body->>'date') AS day, min(p.body->>'claim_status') AS st FROM app.postings p JOIN t USING (trip_id) WHERE p.agency_id=$1 AND (p.body->>'date')::date<=$2 GROUP BY 1,2,3),
	      f AS (SELECT DISTINCT ON (trip_id, payer_id) * FROM l WHERE st<>'22' ORDER BY trip_id, payer_id, day, seq)
	 SELECT k||payer_id, count(*), NULL::bigint FROM f CROSS JOIN LATERAL (VALUES ('answered/',true),('denied/',st='4')) v(k,y) WHERE y GROUP BY 1`,
	// First claims, from the filings and the steps.
	`WITH c AS (SELECT DISTINCT ON (f.trip_id) f.* FROM app.filings f JOIN t USING (trip_id) WHERE f.agency_id=$1 AND f.cover=0 ORDER BY f.trip_id, f.attempt),
	      s AS (SELECT * FROM c WHERE EXISTS (SELECT 1 FROM app.steps z WHERE z.agency_id=$1 AND z.trip_id=c.trip_id AND z.what='claim.sent' AND z.detail->>'claim_id'=c.filing_id AND (z.at AT TIME ZONE $3)::date<=$2))
	 SELECT 'sent', count(*), 0::bigint FROM s UNION ALL
	 SELECT 'sent_back', count(*), 0 FROM s WHERE EXISTS (SELECT 1 FROM app.steps z WHERE z.agency_id=$1 AND z.trip_id=s.trip_id AND z.what='claim.refused' AND z.detail->>'claim_id'=s.filing_id AND (z.at AT TIME ZONE $3)::date<=$2)`,
	// Announced by a payer and not at the bank.
	`SELECT 'announced', count(DISTINCT p.trip_id), coalesce(sum(p.paid_cents),0)::bigint FROM app.postings p JOIN t USING (trip_id) WHERE p.agency_id=$1 AND (p.body->>'date')::date<=$2 AND p.body->>'claim_status'<>'22'
	   AND (SELECT sum(q.paid_cents) FROM app.postings q WHERE q.agency_id=$1 AND q.trip_id=p.trip_id AND q.payer_id=p.payer_id AND q.body->>'answer_id'=p.body->>'answer_id')>0
	   AND NOT EXISTS (SELECT 1 FROM app.deposits d WHERE d.agency_id=$1 AND d.trace=p.trace AND d.amount_cents>0 AND d.date<=$2)`,
	// Questions that wait for a person.
	`SELECT 'asked/'||q.code, count(DISTINCT q.trip_id), NULL::bigint FROM app.asks q JOIN t USING (trip_id) WHERE q.agency_id=$1 AND (q.opened_at AT TIME ZONE $3)::date<=$2 AND (q.closed_at IS NULL OR (q.closed_at AT TIME ZONE $3)::date>$2) GROUP BY 1`,
	`SELECT 'charts', count(*), 0::bigint FROM t WHERE EXISTS (SELECT 1 FROM app.steps z WHERE z.agency_id=$1 AND z.trip_id=t.trip_id AND z.what='chart.finished' AND (z.at AT TIME ZONE $3)::date<=$2) AND NOT (outcome IN ('nobody_transported','cancelled') AND (closed_at AT TIME ZONE $3)::date<=$2)`,
	`SELECT 'charts_missing', count(*), 0::bigint FROM t WHERE EXISTS (SELECT 1 FROM app.steps z WHERE z.agency_id=$1 AND z.trip_id=t.trip_id AND z.what='chart.finished' AND (z.at AT TIME ZONE $3)::date<=$2) AND NOT (outcome IN ('nobody_transported','cancelled') AND (closed_at AT TIME ZONE $3)::date<=$2)
	   AND EXISTS (SELECT 1 FROM app.steps z WHERE z.agency_id=$1 AND z.trip_id=t.trip_id AND z.what='document.needed' AND (z.at AT TIME ZONE $3)::date<=$2)`,
}

const trips = `WITH t AS (SELECT trip_id, claim_id, outcome, closed_at, service_date FROM app.trips WHERE agency_id=$1 AND service_date<=$2) `

// Agency compares one agency's numbers for one day. It returns how many were compared and what differs.
func Agency(ctx context.Context, db *pgx.Conn, zone string, a *facts.Agency, day facts.Day) (compared int, wrong []string, err error) {
	f := sums.Filter{AsOf: day, From: 1, To: day}
	have := sums.Count(a, f)
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", a.AgencyID); err != nil {
		return 0, nil, err
	}
	seen := map[string]bool{}
	for _, q := range queries {
		q = strings.TrimSpace(q)
		if rest, ok := strings.CutPrefix(q, "WITH "); ok {
			q = strings.TrimSpace(trips) + ", " + rest
		} else {
			q = trips + q
		}
		q = strings.NewReplacer("$1", "$1::text", "$2", "$2::date", "$3", "coalesce($3::text,'UTC')").Replace(q)
		if !strings.Contains(q, "$3") { // every query gets the same three values
			q = strings.Replace(q, "service_date<=$2::date)", "service_date<=$2::date AND $3::text IS NOT NULL)", 1)
		}
		rows, err := tx.Query(ctx, q, a.AgencyID, day.Time(), zone)
		if err != nil {
			return compared, wrong, err
		}
		for rows.Next() {
			var cell string
			var n int
			var cents *int64
			if err := rows.Scan(&cell, &n, &cents); err != nil {
				return compared, wrong, fmt.Errorf("%w in %s", err, q)
			}
			if n == 0 {
				continue
			}
			seen[cell] = true
			compared++
			if x := have[cell]; x.Trips != n || cents != nil && x.Cents != *cents {
				c := "not compared"
				if cents != nil {
					c = fmt.Sprint(*cents)
				}
				wrong = append(wrong, fmt.Sprintf("%s %s: the report has %d trips and %d cents, the books %d and %s", a.AgencyID, cell, x.Trips, x.Cents, n, c))
			}
		}
		if err := rows.Err(); err != nil {
			return compared, wrong, fmt.Errorf("%w in %s", err, q)
		}
	}
	for cell, x := range have { // a number that the books do not know
		for _, p := range []string{"open", "credit", "age/", "total/charge", "total/patient", "total/contractual", "total/written_off", "total/collections", "answered/", "denied/", "asked/"} {
			if x.Trips > 0 && !seen[cell] && (cell == p || strings.HasSuffix(p, "/") && strings.HasPrefix(cell, p)) {
				wrong = append(wrong, fmt.Sprintf("%s %s: the report has %d trips, and the books none", a.AgencyID, cell, x.Trips))
			}
		}
	}
	return compared, wrong, nil
}
