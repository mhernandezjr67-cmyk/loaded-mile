package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Agency is what we read of the joined program's setup.json.
type Agency struct {
	AgencyID string `json:"agency_id"`
}

// Books are the books of the joined program (app). We only read them.
type Books struct {
	db    *pgxpool.Pool
	setup string
}

const inBooks = "the books" // who told of a ride that came from there

func openBooks(ctx context.Context, dsn, setup string) (*Books, error) {
	c, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("the address of app's database cannot be read") // the error could show the password
	}
	if h := c.ConnConfig.Host; !strings.HasPrefix(h, "/") && !here(h) {
		return nil, fmt.Errorf("app's database is on %s, and patients' facts may not leave this computer", h)
	}
	c.MaxConns = 2
	c.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	db, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		return nil, err
	}
	return &Books{db, setup}, nil
}

func here(host string) bool {
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// agencies reads the setup file each time, so an agency that was added since is found.
func (b *Books) agencies() ([]Agency, error) {
	raw, err := os.ReadFile(b.setup)
	if err != nil {
		return nil, fmt.Errorf("the setup file of app: %w", err)
	}
	var s struct {
		Agencies []Agency `json:"agencies"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("the setup file of app: %w", err)
	}
	if len(s.Agencies) == 0 {
		return nil, errors.New("the setup file of app names no agency")
	}
	return s.Agencies, nil
}

// A ride counts when the chart is finished, a patient was carried, no insurance is
// known, and something is still owed.
const unpaid = `SELECT t.trip_id, t.person, t.service_date::text, coalesce(t.outcome, ''),
	coalesce(t.record#>'{chart,doc}', 'null'), coalesce(t.record->'lines', '[]'), coalesce(t.record->'emergency', 'false')
	FROM app.trips t LEFT JOIN patients.accounts a USING (agency_id, trip_id)
	WHERE t.agency_id = $1 AND t.service_date > $2::date - interval '3 years 1 month'
	AND t.record->'self_pay' = 'true' -- app has finished looking for an insurance
	AND jsonb_array_length(coalesce(nullif(t.record->'order', 'null'), '[]')) = 0
	AND jsonb_array_length(coalesce(nullif(t.record->'added', 'null'), '[]')) = 0
	AND t.record#>>'{chart,doc,status}' = 'finished'
	AND coalesce(a.status, 'open') NOT IN ('paid', 'closed', 'not_billable')
	ORDER BY t.trip_id`

type word struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

type chart struct {
	Patient struct {
		Last  string `json:"last_name"`
		First string `json:"first_name"`
		Birth string `json:"birth_date"`
		Phone string `json:"phone"`
		City  string `json:"home_city"`
	} `json:"patient"`
	Trip struct {
		Mode *word `json:"response_mode"`
	} `json:"trip"`
	Times struct {
		LeftScene string `json:"left_scene"`
	} `json:"times"`
	Situation struct {
		Complaint  string `json:"complaint"`
		Impression *word  `json:"impression"`
	} `json:"situation"`
	Transport struct {
		Outcome     *word  `json:"outcome"`
		FinalAcuity *word  `json:"final_acuity"`
		FromType    *word  `json:"pickup_type"`
		FromName    string `json:"pickup_name"`
		ToName      string `json:"destination_name"`
		ToAddress   string `json:"destination_address"`
	} `json:"transport"`
}

func (w *word) label() string {
	if w == nil {
		return ""
	}
	return w.Label
}

func both(a, b string) string {
	if b == "" || strings.Contains(strings.ToLower(a), strings.ToLower(b)) {
		return a
	}
	return strings.TrimPrefix(a+"; "+b, "; ")
}

func (b *Books) unpaid(ctx context.Context, agency, today string) ([]Ride, error) {
	tx, err := b.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, unpaid, agency, today)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ride
	for rows.Next() {
		r := Ride{AgencyID: agency}
		var outcome string
		var doc, lines, emergency []byte
		if err := rows.Scan(&r.TripID, &r.PatientID, &r.ServiceDate, &outcome, &doc, &lines, &emergency); err != nil {
			return nil, err
		}
		var c chart
		var ls []struct {
			Charge int64 `json:"charge_cents"`
		}
		if err := errors.Join(json.Unmarshal(doc, &c), json.Unmarshal(lines, &ls), json.Unmarshal(emergency, &r.Emergency)); err != nil {
			return nil, fmt.Errorf("trip %s: %w", r.TripID, err)
		}
		if t := &c.Transport; t.ToName+t.ToAddress == "" || c.Times.LeftScene == "" || outcome == "nobody_transported" {
			continue
		}
		for _, l := range ls {
			r.ChargeCents += l.Charge
		}
		p := &c.Patient
		r.PatientName = strings.TrimSpace(p.First + " " + p.Last)
		if _, ok := day2(p.Birth); ok {
			r.BirthDate = p.Birth
		}
		r.Phone, r.HomeCity = p.Phone, p.City
		r.Emergency = r.Emergency || c.Trip.Mode != nil && c.Trip.Mode.Code == "2223001"
		r.From = both(c.Transport.FromType.label(), c.Transport.FromName)
		r.Reason = both(c.Situation.Complaint, c.Situation.Impression.label())
		r.Died = strings.Contains(strings.ToLower(c.Transport.FinalAcuity.label()+c.Transport.Outcome.label()), "dead")
		out = append(out, r)
	}
	return out, rows.Err()
}

// look reads every agency once.
func (d *Desk) look(ctx context.Context, b *Books) {
	list, err := b.agencies()
	if err != nil {
		d.say("app", err.Error())
		return
	}
	d.say("app", "")
	for _, a := range list {
		c, stop := context.WithTimeout(ctx, 2*time.Minute)
		rides, err := b.unpaid(c, a.AgencyID, d.today())
		stop()
		if err == nil {
			_, err = d.take(inBooks, rides)
		}
		if err == nil {
			listed := map[string]bool{}
			for _, r := range rides {
				listed[r.TripID] = true
			}
			err = d.missing(inBooks, a.AgencyID, listed)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			d.say(a.AgencyID, "its books could not be read: "+err.Error())
		} else {
			d.say(a.AgencyID, "")
		}
	}
}
