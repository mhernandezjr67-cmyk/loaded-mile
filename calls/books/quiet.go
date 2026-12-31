package books

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Grace is how long after its usual days an insurer is left alone.
const Grace = 7

const quiet = `SELECT f.filing_id, f.trip_id, t.claim_id, f.payer_id, f.status, f.charge_cents, f.sent_on::text, coalesce(f.accepted_on::text, ''), f.replaces_payer_no,
	coalesce(f.flow->'attempts'->-1->'claim', '{}'), coalesce(f.flow->'attempts'->-1->'answers', '[]')
	FROM app.filings f JOIN app.trips t USING (agency_id, trip_id)
	WHERE f.agency_id = $1 AND f.answer IS NULL AND f.sent_on IS NOT NULL AND f.sent_on < $2::date AND f.status IN ('sent', 'received', 'at_payer', 'accepted') AND t.stage <> 'closed'
	ORDER BY f.sent_on, f.filing_id`

type place struct {
	Name string `json:"name"`
}

type claim struct {
	Lines []struct {
		Code  string  `json:"hcpcs"`
		Units float64 `json:"units"`
		Cents int64   `json:"charge_cents"`
	} `json:"lines"`
	Payer struct {
		Member     string `json:"member_id"`
		Subscriber struct {
			Last  string `json:"last_name"`
			First string `json:"first_name"`
			Born  string `json:"birth_date"`
		} `json:"subscriber"`
	} `json:"payer"`
	Approval string `json:"authorization"`
	Patient  struct {
		Last  string `json:"last_name"`
		First string `json:"first_name"`
		Born  string `json:"birth_date"`
	} `json:"patient"`
	Ambulance struct {
		Origin      place `json:"origin"`
		Destination place `json:"destination"`
	} `json:"ambulance"`
	Diagnoses []string `json:"diagnoses"`
	Day       string   `json:"date_of_service"`
	FileBy    string   `json:"filing_deadline"`
}

// Quiet lists claims without an answer long after they should have one, the oldest first.
func (j *Joined) Quiet(ctx context.Context, agency, today string) (out []Quiet, err error) {
	a := j.agency(agency)
	if a == nil {
		return nil, nil
	}
	now, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return nil, err
	}
	err = j.read(ctx, agency, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, quiet, agency, today)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			q := Quiet{AgencyID: agency}
			var payer string
			var c claim
			var answers []struct {
				From, Kind, Status, Message string
			}
			if err := rows.Scan(&q.FilingID, &q.TripID, &q.ClaimID, &payer, &q.Status, &q.Cents, &q.SentOn, &q.AcceptedOn, &q.Replaces, &c, &answers); err != nil {
				return err
			}
			q.Payer = a.payer(payer)
			sent, err := time.Parse(time.DateOnly, q.SentOn)
			if err != nil {
				return err
			}
			// Nobody said that it arrived: 12 days are enough, as in app. Otherwise the insurer's own days count.
			wait, why := 12, "Nobody has said that this claim arrived."
			if q.AcceptedOn != "" {
				wait, why = q.Payer.PayDays+Grace, "They have this claim and have not answered it."
			}
			if now.Sub(sent) < time.Duration(wait)*24*time.Hour {
				continue
			}
			q.Why = why
			q.Last, q.First, q.Born = c.Patient.Last, c.Patient.First, c.Patient.Born
			q.Member, q.Approval = c.Payer.Member, c.Approval
			q.Day, q.From, q.To, q.FileBy, q.Diagnoses = c.Day, c.Ambulance.Origin.Name, c.Ambulance.Destination.Name, c.FileBy, c.Diagnoses
			for _, l := range c.Lines {
				q.Lines = append(q.Lines, Line{l.Code, int64(l.Units*10 + 0.5), l.Cents})
			}
			for _, x := range answers {
				if x.From == "payer" && x.Status == "accepted" {
					q.Accepted = x.Message
				}
			}
			out = append(out, q)
		}
		return rows.Err()
	})
	return out, err
}

// Answered says which of these claims need no call any more.
func (j *Joined) Answered(ctx context.Context, agency string, filings []string) (map[string]bool, error) {
	out := map[string]bool{}
	err := j.read(ctx, agency, func(tx pgx.Tx) error {
		var id string
		rows, err := tx.Query(ctx, "SELECT filing_id FROM app.filings WHERE agency_id = $1 AND filing_id = ANY($2) AND (answer IS NOT NULL OR status IN ('answered', 'replaced', 'given_up'))", agency, filings)
		return each(rows, err, func() error { out[id] = true; return nil }, &id)
	})
	return out, err
}
