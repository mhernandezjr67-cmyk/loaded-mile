package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/claims/engine"
)

// Books is where our claims are: the joined program's own. They are only read.
type Books interface {
	// Claims gives the claims one payer has from an agency: those with these
	// numbers, or those that fit a few words (a number, a name, a day). Not more than 50.
	Claims(ctx context.Context, agency, payer string, numbers []string, words string) ([]Claim, error)
}

type appBooks struct{ dsn string }

// Claims reads each claim as it was last sent to this payer, so that a claim that
// carried a whole day has all of its lines.
func (b *appBooks) Claims(ctx context.Context, agency, payer string, numbers []string, words string) ([]Claim, error) {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	db, err := pgx.Connect(ctx, b.dsn)
	if err != nil {
		return nil, fmt.Errorf("app's books cannot be read now: %w", err)
	}
	defer db.Close(context.Background()) //nolint:errcheck // it only read
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck // it only read
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
		return nil, err
	}
	where, args := "f.filing_id = ANY($3)", []any{agency, payer, numbers}
	if numbers == nil {
		// Every word has to stand somewhere: in a number, the patient's name or member number, or the day.
		where, args = "true", args[:2]
		for _, w := range strings.Fields(strings.ToUpper(strings.ReplaceAll(words, ",", " "))) {
			args = append(args, "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(w)+"%")
			where += fmt.Sprintf(` AND upper(concat_ws(' ', f.filing_id, f.trip_id, t.service_date::text, to_char(t.service_date,'MM/DD/YYYY'), c->'patient'->>'last_name', c->'patient'->>'first_name', c->'payer'->>'member_id', x.theirs)) LIKE $%d`, len(args))
		}
	}
	rows, err := tx.Query(ctx, `SELECT f.filing_id, f.trip_id, f.cover, coalesce(f.sent_on::text,''), f.status, f.flow,
		coalesce((SELECT jsonb_agg(p.body ORDER BY p.seq) FROM app.postings p WHERE p.agency_id=f.agency_id AND p.payer_id=f.payer_id
			AND p.trip_id IN (SELECT f.trip_id UNION SELECT j.trip_id FROM app.filings j WHERE j.agency_id=f.agency_id AND j.joined=f.filing_id)), '[]')
		FROM app.filings f JOIN app.trips t USING (agency_id, trip_id) CROSS JOIN LATERAL (SELECT f.flow->'attempts'->-1->'claim' AS c,
			(SELECT string_agg(DISTINCT p.body->>'payer_claim_number', ' ') FROM app.postings p WHERE p.agency_id=f.agency_id AND p.payer_id=f.payer_id AND p.trip_id=f.trip_id) AS theirs) x
		WHERE f.agency_id=$1 AND f.payer_id=$2 AND f.joined='' AND f.status NOT IN ('queued','in_file','replaced') AND c IS NOT NULL AND jsonb_typeof(c)='object' AND `+where+`
		ORDER BY (f.status='answered'), t.service_date DESC, f.filing_id LIMIT 50`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Claim{}
	for rows.Next() {
		c := Claim{AgencyID: agency, PayerID: payer, Trips: []string{}, Answered: []string{}, Theirs: []string{}}
		var trip, status string
		var rec, posts []byte
		if err := rows.Scan(&c.ID, &trip, &c.Order, &c.Sent, &status, &rec, &posts); err != nil {
			return nil, err
		}
		c.Order++
		var f struct { // the claims part's record of the claim; only what was sent last matters here
			Attempts []struct {
				Claim *engine.Claim `json:"claim"`
			} `json:"attempts"`
		}
		if err := json.Unmarshal(rec, &f); err != nil {
			return nil, fmt.Errorf("claim %s: %w", c.ID, err)
		}
		sent := f.Attempts[len(f.Attempts)-1].Claim
		c.Patient, c.Member, c.Day, c.Cents = sent.Patient.LastName+", "+sent.Patient.FirstName, sent.Payer.MemberID, string(sent.DateOfService), sent.TotalCents
		for i, l := range sent.Lines {
			x := ClaimLine{LineID: fmt.Sprintf("%s-%d", c.ID, i+1), Trip: l.TripID, Code: l.HCPCS, Mods: l.Modifiers, Tenths: int64(l.Units) / 100, Cents: l.ChargeCents, Day: string(sent.DateOfService)}
			if x.Trip == "" {
				x.Trip = trip
			}
			if !slices.Contains(c.Trips, x.Trip) {
				c.Trips = append(c.Trips, x.Trip)
			}
			c.Lines = append(c.Lines, x)
		}
		var list []struct {
			Date string `json:"date"`
			Paid int64  `json:"paid_cents"`
			No   string `json:"payer_claim_number"`
		}
		if err := json.Unmarshal(posts, &list); err != nil {
			return nil, fmt.Errorf("claim %s: %w", c.ID, err)
		}
		for _, p := range list {
			if c.Paid += p.Paid; !slices.Contains(c.Answered, p.Date) {
				c.Answered = append(c.Answered, p.Date)
			}
			if p.No != "" && !slices.Contains(c.Theirs, p.No) {
				c.Theirs = append(c.Theirs, p.No)
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
