package books

import (
	"context"
	"errors"
	"log/slog"
)

// TripLine is one trip in a list.
type TripLine struct {
	TripID      string `json:"trip_id"`
	ServiceDate string `json:"service_date"`
	Patient     string `json:"patient"`
	Payer       string `json:"payer"`
	Status      string `json:"status"`
	Reason      string `json:"reason"`
	Charge      int64  `json:"charge_cents"`
	Collected   int64  `json:"collected_cents"`
	Balance     int64  `json:"balance_cents"`
	PaperOpen   bool   `json:"paper_open"`
}

const tripSQL = `SELECT t.trip_id, coalesce(t.service_date::text,''), t.patient, t.payer, t.status, t.reason, coalesce(m.charge,0)::bigint, coalesce(m.got,0)::bigint, coalesce(m.bal,0)::bigint,
	EXISTS (SELECT 1 FROM requests q WHERE q.agency_id=t.agency_id AND q.trip_id=t.trip_id AND q.status='open')
	FROM trips t LEFT JOIN LATERAL (SELECT sum(cents) FILTER (WHERE kind='charge') AS charge, sum(cents) FILTER (WHERE kind IN ('payer_payment','patient_payment')) AS got, sum(` + effect + `) AS bal
		FROM entries e WHERE e.agency_id=t.agency_id AND e.trip_id=t.trip_id) m ON true WHERE t.agency_id=$1 `

// Search is what someone looks for in the trips.
type Search struct {
	Text, Status, From, To string
	Page                   int
}

// PageSize is how many trips a page shows.
const PageSize = 50

// Trips finds trips, newest first. more says there is another page.
func (s *Service) Trips(ctx context.Context, v *Viewer, agency string, q Search) (out []TripLine, total int, err error) {
	if err = v.can(agency, "see"); err != nil {
		return
	}
	if q.Status != "" && StatusWords[q.Status] == "" || q.From != "" && !goodDay(q.From) || q.To != "" && !goodDay(q.To) || len(q.Text) > 100 || q.Page < 0 || q.Page > 100000 {
		return nil, 0, bad("bad_search", "That search does not work. Check the dates.")
	}
	where := `AND ($2='' OR t.status=$2) AND ($3='' OR t.service_date >= nullif($3,'')::date) AND ($4='' OR t.service_date <= nullif($4,'')::date)
		AND ($5='' OR position(lower($5) IN lower(t.patient || ' ' || t.trip_id || ' ' || t.payer)) > 0) `
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		if _, err = t.one("SELECT count(*) FROM trips t WHERE t.agency_id=$1 "+where, []any{agency, q.Status, q.From, q.To, q.Text}, &total); err != nil {
			return
		}
		out, err = rowsOf[TripLine](t, tripSQL+where+"ORDER BY t.service_date DESC NULLS FIRST, t.trip_id DESC LIMIT $6 OFFSET $7", agency, q.Status, q.From, q.To, q.Text, PageSize, q.Page*PageSize)
		return
	})
	return
}

// TripPage is everything an agency may read about one of its trips.
type TripPage struct {
	Trip    TripLine
	Unit    string
	From    string
	To      string
	RunID   string
	Money   []MoneyLine
	Papers  []Paper
	SeeCash bool
}

// MoneyLine is one entry with the balance after it.
type MoneyLine struct {
	Date, Kind, Payer string
	Cents, After      int64
}

// Trip opens one trip and writes down who opened it.
func (s *Service) Trip(ctx context.Context, v *Viewer, agency, id string) (*TripPage, error) {
	if err := v.can(agency, "see"); err != nil {
		return nil, err
	}
	p := &TripPage{SeeCash: v.Can(agency, "statement")}
	return p, s.In(ctx, agency, func(t *Tx) error {
		l, err := rowsOf[TripLine](t, tripSQL+"AND t.trip_id=$2", agency, id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		p.Trip = l[0]
		if _, err := t.one("SELECT unit, from_name, to_name, coalesce((SELECT run_id FROM runs r WHERE r.agency_id=t.agency_id AND r.trip_id=t.trip_id ORDER BY run_id LIMIT 1),'') FROM trips t WHERE agency_id=$1 AND trip_id=$2",
			[]any{agency, id}, &p.Unit, &p.From, &p.To, &p.RunID); err != nil {
			return err
		}
		if p.SeeCash {
			if p.Money, err = rowsOf[MoneyLine](t, "SELECT on_date::text, kind, payer, cents, (sum("+effect+") OVER (ORDER BY on_date, saved_at, kind, entry_id))::bigint FROM entries WHERE agency_id=$1 AND trip_id=$2 ORDER BY on_date, saved_at, kind, entry_id", agency, id); err != nil {
				return err
			}
		}
		if p.Papers, err = rowsOf[Paper](t, paperSQL+"AND q.trip_id=$3 ORDER BY q.asked_on", agency, t.Today, id); err != nil {
			return err
		}
		return t.log(v.Name, "trip.opened", id, nil)
	})
}

// Overview is where one agency stands.
type Overview struct {
	Agency     *Agency
	Papers     int // open requests
	PapersLate int
	PapersSent int // waiting for us to look
	Missing    int // runs nobody accounted for, however old
	Working    int
	Trips      int
	SoFar      *Statement // the open month, for those who may see money
	Drafts     int        // our invoices waiting for approval
	OwedUs     int64
	LateUs     int64
	NoContract bool
	Uneven     bool // the money does not add up, so no figures are shown
	Today      string
}

// Overview adds up one agency for its first page, or for our list of clients.
func (s *Service) Overview(ctx context.Context, v *Viewer, agency string) (*Overview, error) {
	if err := v.can(agency, "see"); err != nil {
		return nil, err
	}
	o := &Overview{}
	return o, s.In(ctx, agency, func(t *Tx) error {
		*o = Overview{Agency: t.Agency, Today: t.Today}
		if _, err := t.one("SELECT count(*) FILTER (WHERE status='open'), count(*) FILTER (WHERE status='open' AND due_on < $2), count(*) FILTER (WHERE status='sent') FROM requests WHERE agency_id=$1", []any{agency, t.Today}, &o.Papers, &o.PapersLate, &o.PapersSent); err != nil {
			return err
		}
		if _, err := t.one("SELECT count(*) FILTER (WHERE state='missing'), count(*) FILTER (WHERE state='working') FROM ("+runSQL+") x(a,b,c,d,e,f,g,state)", []any{agency, "2000-01-01", t.Today, t.Today}, &o.Missing, &o.Working); err != nil {
			return err
		}
		if _, err := t.one("SELECT count(*) FROM trips WHERE agency_id=$1", []any{agency}, &o.Trips); err != nil {
			return err
		}
		if v.Can(agency, "statement") {
			closed, err := t.lockMonth(false)
			if err != nil {
				return err
			}
			o.SoFar, err = t.build(NextMonth(closed))
			if errors.Is(err, errUneven) { // say so on this agency, and keep every other one on the page
				slog.Error("overview", "error", err)
				o.Uneven, err = true, nil
			}
			if err != nil {
				return err
			}
		}
		if v.Can(agency, "invoice") {
			l, err := t.invoices(v.onlyIssued())
			if err != nil {
				return err
			}
			for i := range l {
				if l[i].Number == 0 {
					o.Drafts++
				}
				o.OwedUs += l[i].Balance()
				if l[i].Late {
					o.LateUs += l[i].Balance()
				}
			}
			con, err := t.contractFor(t.Today[:7])
			if err != nil {
				return err
			}
			o.NoContract = con == nil
		}
		return nil
	})
}

// LogLine is one line of who did what.
type LogLine struct{ At, Who, What, About string }

// Log lists the newest lines for one agency.
func (s *Service) Log(ctx context.Context, v *Viewer, agency string) (out []LogLine, err error) {
	if err = v.can(agency, "money"); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = rowsOf[LogLine](t, "SELECT to_char(at AT TIME ZONE $2,'YYYY-MM-DD HH24:MI'), who, what, about FROM log WHERE agency_id=$1 ORDER BY seq DESC LIMIT 300", agency, t.Agency.Timezone)
		return
	})
	return
}
