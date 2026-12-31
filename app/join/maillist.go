package join

import (
	"context"
	"encoding/json"
	"os"
	"time"
)

// mailTrip is one trip as the mailroom part wants to know it, so that it can tie
// a paper to a trip. The names are its own (mailroom/README.md, trips.json).
type mailTrip struct {
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
	ClaimID  string `json:"claim_id,omitempty"`
	Patient  struct {
		Name string `json:"name"`
		DOB  string `json:"dob"`
	} `json:"patient"`
	ServiceDate string `json:"service_date"`
	Origin      string `json:"origin,omitempty"`
	Destination string `json:"destination,omitempty"`
	Payer       string `json:"payer,omitempty"`
	MemberID    string `json:"member_id,omitempty"`
	PayerNumber string `json:"payer_claim_number,omitempty"`
	AuthNumber  string `json:"auth_number,omitempty"`
	Repetitive  bool   `json:"repetitive,omitempty"`
	ChargeCents int64  `json:"charge_cents,omitempty"`
}

// mailYears is how far back a paper may still be about a trip.
const mailYears = 3

// mailList writes the list of trips the mailroom ties papers to, at most once an
// hour. The mailroom gets a whole new file or none, never half of one. Each trip's
// line is kept, and only trips that were saved since are read again: an agency with
// years of trips would keep the database busy for seconds otherwise.
func (a *App) mailList(ctx context.Context) (int, error) {
	now := a.Clock.Now()
	if a.MailTrips == "" || now.Sub(a.lastList) < time.Hour && !now.Before(a.lastList) {
		return 0, nil
	}
	type named struct {
		AgencyID string `json:"agency_id"`
		Name     string `json:"name"`
	}
	out := struct {
		Agencies []named           `json:"agencies"`
		Trips    []json.RawMessage `json:"trips"`
	}{[]named{}, []json.RawMessage{}}
	for i := range a.Setup.Agencies {
		ag := &a.Setup.Agencies[i]
		out.Agencies = append(out.Agencies, named{ag.AgencyID, ag.Billing.Name})
		var list []json.RawMessage
		if err := a.In(ctx, ag.AgencyID, func(t *Tx) (err error) {
			if err := t.mailLines(); err != nil {
				return err
			}
			list, err = rowsOf[json.RawMessage](t, "SELECT body FROM mail_lines WHERE agency_id=$1 AND service_date > $2::date ORDER BY trip_id", ag.AgencyID, now.AddDate(-mailYears, 0, 0).Format(time.DateOnly))
			return err
		}); err != nil {
			return 0, err
		}
		out.Trips = append(out.Trips, list...)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return 0, err
	}
	if was := sum(string(raw)); was != a.listSum {
		// Names and birth dates: nobody but this account may read it.
		if err := joinErr(os.WriteFile(a.MailTrips+".new", raw, 0o600), os.Rename(a.MailTrips+".new", a.MailTrips)); err != nil {
			return 0, err
		}
		a.listSum = was
	}
	a.lastList = now
	return 0, nil
}

// mailLines writes the line of every trip that was saved since the last time.
func (t *Tx) mailLines() error {
	ag := t.Agency
	names := []string{}
	for _, p := range ag.Payers {
		names = append(names, p.PayerID, p.Name)
	}
	name := "mail_lines:" + sum(names...) // a payer with a new name stands on every line of its own
	since, err := t.cursor(name)
	if err != nil {
		return err
	}
	if since == "" {
		since = "2000-01-01"
	}
	var next string // work that began before now and ends after it is read next time
	if err := t.QueryRow(t.ctx, "SELECT (now() - interval '10 minutes')::text").Scan(&next); err != nil {
		return err
	}
	rows, err := t.Query(t.ctx, `SELECT t.trip_id, coalesce(f.filing_id,''), coalesce(f.payer_id, t.record->'order'->>0, ''), t.service_date::text,
			coalesce(p->'patient'->>'last_name',''), coalesce(p->'patient'->>'first_name',''), coalesce(p->'patient'->>'birth_date',''),
			coalesce(p->'transport'->>'pickup_name', t.record->'booking'->>'origin_name', ''), coalesce(p->'transport'->>'destination_name', t.record->'booking'->>'destination_name', ''),
			coalesce(t.record->'booking'->>'patient_name',''), coalesce(t.record->'booking'->>'repeat_id','') <> '',
			coalesce(c.cover->>'member_id', p->'coverage'->>'member_id', t.record->'booking'->>'member_id', ''), coalesce(c.cover->'authorization'->>'number',''),
			coalesce((SELECT x.body->>'payer_claim_number' FROM postings x WHERE x.agency_id=t.agency_id AND x.claim_id=t.claim_id ORDER BY x.seq DESC LIMIT 1),''),
			coalesce(f.charge_cents,0)
		FROM trips t
		CROSS JOIN LATERAL (SELECT t.record->'chart'->'doc' AS p) d
		LEFT JOIN LATERAL (SELECT filing_id, payer_id, charge_cents FROM filings WHERE agency_id=t.agency_id AND trip_id=t.trip_id ORDER BY cover DESC, attempt DESC LIMIT 1) f ON true
		LEFT JOIN LATERAL (SELECT x AS cover FROM jsonb_array_elements(coalesce(t.record->'coverage'->'covers','[]')) x LIMIT 1) c ON true
		WHERE t.agency_id=$1 AND t.service_date IS NOT NULL AND t.saved_at > $2::timestamptz`, ag.AgencyID, since)
	if err != nil {
		return err
	}
	list := []mailTrip{}
	for rows.Next() {
		x := mailTrip{AgencyID: ag.AgencyID}
		var last, first, booked, payer string
		if err := rows.Scan(&x.TripID, &x.ClaimID, &payer, &x.ServiceDate, &last, &first, &x.Patient.DOB, &x.Origin, &x.Destination, &booked, &x.Repetitive, &x.MemberID, &x.AuthNumber, &x.PayerNumber, &x.ChargeCents); err != nil {
			rows.Close()
			return err
		}
		if p := ag.Payer(payer); p != nil {
			x.Payer = p.Name
		}
		if last != "" {
			x.Patient.Name = last + ", " + first
		} else if x.Patient.Name = booked; booked == "" {
			continue // nobody has a name for this patient yet, so no paper can be theirs
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for start := 0; start < len(list); start += 1000 {
		some := list[start:min(start+1000, len(list))]
		if err := t.exec(`INSERT INTO mail_lines (agency_id, trip_id, service_date, body) SELECT $1, x->>'trip_id', (x->>'service_date')::date, x FROM jsonb_array_elements($2::jsonb) x
			ON CONFLICT (agency_id, trip_id) DO UPDATE SET service_date=excluded.service_date, body=excluded.body`, ag.AgencyID, mustJSON(some)); err != nil {
			return err
		}
	}
	return t.setCursor(name, next)
}
