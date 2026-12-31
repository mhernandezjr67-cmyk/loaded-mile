// Package fetch reads what this part needs from the other parts: calls and hours on duty from dispatch,
// pay from hours, fuel and repairs from fleet, money from the books in app and from facilities. It only reads.
package fetch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/costs/desk"
)

// Part is another part of Loaded Mile, asked with a key both know.
type Part struct {
	Name, URL, Key string
	Bearer         bool // the key goes in a different place there
}

// From is where to read. A part that is not set up is left out.
type From struct {
	S                                  *desk.Service
	Dispatch, Hours, Fleet, Facilities *Part
	App                                string        // the database of the joined program
	Setup                              string        // its setup file, where the insurers have their names
	Zone                               string        // for an agency that has none of its own
	Back                               time.Duration // how far to look back
}

var client = &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *Part) get(ctx context.Context, path string, out any) error {
	q, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(p.URL, "/")+path, nil)
	if err != nil {
		return err
	}
	q.Header.Set("X-User-Id", "costs")
	switch {
	case p.Bearer:
		q.Header.Set("Authorization", "Bearer "+p.Key)
	case p.Key != "":
		q.SetBasicAuth("costs", p.Key)
	}
	r, err := client.Do(q)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return fmt.Errorf("it does not answer: %w", err)
	}
	defer r.Body.Close() //nolint:errcheck // it was only read
	b, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err != nil {
		return err
	}
	if r.StatusCode != 200 {
		return &refused{r.StatusCode, fmt.Sprintf("it answered %d: %.200s", r.StatusCode, b)}
	}
	return json.Unmarshal(b, out)
}

type refused struct {
	code int
	text string
}

func (r *refused) Error() string { return r.text }

// All reads every agency once. What one part does not say does not keep the others out.
func (f *From) All(ctx context.Context) error {
	var errs []error
	if f.Dispatch != nil {
		errs = append(errs, f.agencies(ctx))
	}
	l, err := f.S.Agencies(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, a := range l {
		loc, err := time.LoadLocation(a.Timezone)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		today := f.S.Clock().In(loc)
		from, to := today.Add(-f.Back).Format("2006-01")+"-01", today.Format(time.DateOnly) // whole months, so that sums are whole
		note := func(name, until string, err error) {
			var no *refused
			if errors.As(err, &no) && no.code == 404 {
				return // that part does not know this agency, and need not
			}
			trouble := ""
			if err != nil {
				trouble = err.Error()
				errs = append(errs, fmt.Errorf("%s, %s: %w", a.ID, name, err))
			}
			errs = append(errs, f.S.Heard(ctx, a.ID, name, until, trouble))
		}
		if f.Dispatch != nil {
			money, err := f.money(ctx, a.ID, from, to)
			if err != nil {
				note("the books", "", err) // calls without their money would look unpaid
			} else {
				if f.App != "" {
					note("the books", "", nil)
				}
				note("dispatch", "", f.calls(ctx, a.ID, from, to, money))
			}
		}
		if f.Hours != nil {
			until, err := f.pay(ctx, a.ID, from)
			note("hours", until, err)
		}
		if f.Fleet != nil {
			note("fleet", "", f.fleet(ctx, a.ID, from, today))
		}
	}
	return errors.Join(errs...)
}

func (f *From) agencies(ctx context.Context) error {
	var all struct {
		Agencies []struct {
			ID   string `json:"agency_id"`
			Name string `json:"name"`
			Zone string `json:"timezone"`
		} `json:"agencies"`
	}
	if err := f.Dispatch.get(ctx, "/api/agencies", &all); err != nil {
		return fmt.Errorf("dispatch: %w", err)
	}
	var errs []error
	for _, a := range all.Agencies {
		if _, err := f.S.Agency(ctx, a.ID); errors.Is(err, desk.ErrNotFound) {
			errs = append(errs, f.S.PutAgency(ctx, desk.Agency{ID: a.ID, Name: a.Name, Timezone: cmp.Or(a.Zone, f.Zone)}))
		} else if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type money struct {
	payer, contract    string
	charge, paid, open int64
	known              bool // false until it was billed to anybody
}

// money reads what each trip was charged, what came in and what is open, from the joined program's
// books, and the same from facilities for the trips that a facility pays.
func (f *From) money(ctx context.Context, agency, from, to string) (map[string]money, error) {
	out := map[string]money{}
	if f.App != "" {
		names, err := f.payers(agency)
		if err != nil {
			return nil, err
		}
		c, err := pgx.Connect(ctx, f.App)
		if err != nil {
			return nil, errors.New("the database of app does not answer")
		}
		defer c.Close(ctx) //nolint:errcheck // it only read
		tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx) //nolint:errcheck // it only read
		if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
			return nil, err
		}
		rows, err := tx.Query(ctx, `SELECT t.trip_id, coalesce(t.record#>>'{booking,payer_name}', ''), coalesce(t.record#>>'{order,0}', ''),
			coalesce(-sum(e.cents) FILTER (WHERE e.account='charges'), 0)::bigint, coalesce(sum(e.cents) FILTER (WHERE e.account IN ('bank','payer_cash_due','card_payments')), 0)::bigint,
			coalesce(sum(e.cents) FILTER (WHERE e.account='owed'), 0)::bigint, count(e.cents) FILTER (WHERE e.account='charges')
			FROM app.trips t LEFT JOIN app.entries e ON e.agency_id=t.agency_id AND e.trip_id=t.trip_id
			WHERE t.agency_id=$1 AND t.service_date BETWEEN $2::date AND $3::date GROUP BY 1, 2, 3`, agency, from, to)
		if err != nil {
			return nil, err
		}
		var id, first string
		var m money
		var n int
		if _, err := pgx.ForEachRow(rows, []any{&id, &m.payer, &first, &m.charge, &m.paid, &m.open, &n}, func() error {
			m.known, m.open = n > 0, max(0, m.open)
			if names[first] != "" {
				m.payer = names[first] // who billing found, not who the caller named
			}
			out[id] = m
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if f.Facilities != nil {
		var in struct {
			Rides []struct {
				Trip     string `json:"trip_id"`
				Facility string `json:"facility"`
				Cents    int64  `json:"cents"`
				Paid     int64  `json:"paid_cents"`
				Open     int64  `json:"open_cents"`
			} `json:"rides"`
		}
		err := f.Facilities.get(ctx, "/v1/agencies/"+url.PathEscape(agency)+"/rides?from="+from+"&to="+to, &in)
		var no *refused
		if errors.As(err, &no) && no.code == 404 {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("facilities: %w", err)
		}
		for _, r := range in.Rides {
			m := out[r.Trip]
			m.payer, m.contract, m.known = "The facility", r.Facility, true
			// Insurance that paid first and was paid back leaves nothing. What is left of it counts on top.
			m.charge, m.paid, m.open = max(m.charge, r.Cents), m.paid+r.Paid, max(0, r.Open)
			out[r.Trip] = m
		}
	}
	return out, nil
}

// payers are the insurers' names at one agency.
func (f *From) payers(agency string) (map[string]string, error) {
	out := map[string]string{}
	if f.Setup == "" {
		return out, nil
	}
	b, err := os.ReadFile(f.Setup)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, errors.New("the setup file of app cannot be read")
	}
	var in struct {
		Agencies []struct {
			ID     string `json:"agency_id"`
			Payers []struct {
				ID   string `json:"payer_id"`
				Name string `json:"name"`
			} `json:"payers"`
		} `json:"agencies"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, errors.New("the setup file of app is not whole")
	}
	for _, a := range in.Agencies {
		for _, p := range a.Payers {
			if a.ID == agency {
				out[p.ID] = p.Name
			}
		}
	}
	return out, nil
}

// poolWords say a group of ambulances by what its crews can do.
var poolWords = map[string]string{"BLS": "BLS", "ALS": "ALS", "CCT": "Specialty care", "WC": "Wheelchair vans"}

func code(level, priority string) string {
	emergency := priority == "emergency"
	switch {
	case level == "CCT":
		return "A0434"
	case level == "WC":
		return "A0130"
	case level == "ALS" && emergency:
		return "A0427"
	case level == "ALS":
		return "A0426"
	case emergency:
		return "A0429"
	}
	return "A0428"
}

// calls reads shifts and trips.
func (f *From) calls(ctx context.Context, agency, from, to string, paid map[string]money) error {
	at := "/api/agencies/" + url.PathEscape(agency)
	first, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return err
	}
	var shifts struct {
		Shifts []struct {
			ID     string    `json:"shift_id"`
			Level  string    `json:"vehicle_level"`
			Day    string    `json:"service_date"`
			Start  time.Time `json:"start_at"`
			End    time.Time `json:"end_at"`
			Status string    `json:"status"`
			Held   string    `json:"held_for"`
		} `json:"shifts"`
	}
	if err := f.Dispatch.get(ctx, at+"/shifts?from="+first.AddDate(0, 0, -2).Format(time.DateOnly)+"&to="+to, &shifts); err != nil {
		return err
	}
	pools, duties := map[string]string{}, []desk.Duty{}
	now := f.S.Clock()
	for _, x := range shifts.Shifts {
		pool := cmp.Or(poolWords[x.Level], x.Level, "All")
		pools[x.ID] = pool
		if x.Day < from || x.End.After(now) { // it is not over
			continue
		}
		if x.Held != "" {
			pool = "Events"
		}
		duties = append(duties, desk.Duty{ID: x.ID, Day: x.Day, Pool: pool, Minutes: min(10000, max(0, int64(x.End.Sub(x.Start).Minutes()))), Gone: x.Status == "dropped"})
	}
	var bill struct {
		Trips []struct {
			ID        string     `json:"trip_id"`
			Day       string     `json:"service_date"`
			Priority  string     `json:"priority"`
			Level     string     `json:"level"`
			Payer     string     `json:"payer_name"`
			Shift     *string    `json:"shift_id"`
			Quote     int64      `json:"quote_cents"`
			Estimated int64      `json:"miles_estimated_tenths"`
			Loaded    *int64     `json:"miles_loaded_tenths"`
			Status    string     `json:"status"`
			Enroute   *time.Time `json:"enroute_at"`
			Loading   *time.Time `json:"transporting_at"`
			Done      *time.Time `json:"completed_at"`
			Cancelled *time.Time `json:"cancelled_at"`
		} `json:"trips"`
	}
	if err := f.Dispatch.get(ctx, at+"/billing?from="+from+"&to="+to, &bill); err != nil {
		return err
	}
	var trips []desk.Trip
	for _, x := range bill.Trips {
		t := desk.Trip{ID: x.ID, Day: x.Day, Pool: cmp.Or(poolWords[x.Level], x.Level, "All")}
		if x.Shift != nil && pools[*x.Shift] != "" {
			t.Pool = pools[*x.Shift] // the ambulance that went counts, not the one that was needed
		}
		end := x.Done
		switch {
		case x.Status == "completed" && x.Done != nil:
			t.Level = code(x.Level, x.Priority)
			t.Miles = x.Estimated
			if x.Loaded != nil {
				t.Miles = *x.Loaded
			}
			m := paid[x.ID]
			t.Payer, t.Contract, t.Charge, t.Paid, t.Open = cmp.Or(m.payer, x.Payer), m.contract, m.charge, m.paid, m.open
			if !m.known { // not billed yet, so its money is still to come
				t.Charge = max(1, x.Quote)
				t.Open = t.Charge
			}
		case x.Status == "cancelled" && x.Enroute != nil && x.Cancelled != nil:
			end = x.Cancelled // an ambulance was on its way
		case x.Status == "cancelled":
			t.Gone = true // nobody went, so it cost nothing
		default:
			continue // it is not over
		}
		if x.Enroute != nil && end != nil {
			t.Minutes = min(10000, max(0, int64(end.Sub(*x.Enroute).Minutes())))
		}
		trips = append(trips, t)
	}
	if _, err := f.S.SyncDuties(ctx, agency, duties); err != nil {
		return err
	}
	_, err = f.S.SyncTrips(ctx, agency, trips)
	return err
}

// pay reads the pay periods that somebody approved, and says up to which day pay is here without a gap.
// A period in two months is cut by its days.
func (f *From) pay(ctx context.Context, agency, from string) (until string, err error) {
	type period struct {
		Start    string `json:"start_date"`
		End      string `json:"end_date"`
		Approved string `json:"approved_by"` // null until somebody did
		Cents    int64  `json:"cents"`
	}
	var in struct {
		Periods []period `json:"periods"`
	}
	if err := f.Hours.get(ctx, "/api/agencies/"+url.PathEscape(agency)+"/periods", &in); err != nil {
		return "", err
	}
	var l []desk.Line
	open := false
	slices.SortFunc(in.Periods, func(a, b period) int { return cmp.Compare(a.Start, b.Start) })
	for _, p := range in.Periods {
		a, e1 := time.Parse(time.DateOnly, p.Start)
		b, e2 := time.Parse(time.DateOnly, p.End)
		if e1 != nil || e2 != nil || b.Before(a) || b.Sub(a) > 100*24*time.Hour {
			return "", fmt.Errorf("a pay period from %q to %q makes no sense", p.Start, p.End)
		}
		if open = open || p.Approved == ""; !open {
			until = p.End
		}
		if p.Approved == "" || p.End < from {
			continue
		}
		days, all := map[string]int64{}, int64(0)
		for d := a; !d.After(b); d = d.AddDate(0, 0, 1) {
			days[d.Format("2006-01")]++
			all++
		}
		left := p.Cents
		months := slices.Sorted(maps.Keys(days))
		for i, m := range months {
			c := p.Cents * days[m] / all
			if i == len(months)-1 {
				c = left
			}
			left -= c
			note := "Pay from " + a.Format("Jan 2") + " to " + b.Format("Jan 2, 2006")
			if len(months) > 1 {
				note += fmt.Sprintf(", %d of its %d days", days[m], all)
			}
			l = append(l, desk.Line{ID: "pay-" + p.Start + "-" + m, Kind: "crew_pay", Cents: c, First: m, Note: note})
		}
	}
	_, err = f.S.SyncLines(ctx, agency, "hours", l)
	return until, err
}

var fleetKinds = map[string]string{"fuel": "fuel", "repair": "repairs", "tires": "repairs", "insurance": "ambulance_insurance", "other": "other"}

// fleet reads fuel, repairs and supplies, month by month.
func (f *From) fleet(ctx context.Context, agency, from string, today time.Time) error {
	var l []desk.Line
	for m := from[:7]; m <= today.Format("2006-01"); m = desk.Months(m, 1) {
		end, _ := time.Parse(time.DateOnly, desk.Months(m, 1)+"-01")
		var in struct {
			Total struct {
				Kinds    map[string]int64 `json:"kinds"`
				Supplies int64            `json:"supplies_cents"`
			} `json:"total"`
		}
		if err := f.Fleet.get(ctx, "/api/agencies/"+url.PathEscape(agency)+"/costs?from="+m+"-01&to="+end.AddDate(0, 0, -1).Format(time.DateOnly), &in); err != nil {
			return err
		}
		sums := map[string]int64{"fuel": 0, "repairs": 0, "ambulance_insurance": 0, "other": 0, "medical_supplies": in.Total.Supplies}
		for k, c := range in.Total.Kinds {
			sums[cmp.Or(fleetKinds[k], "other")] += c
		}
		for _, k := range slices.Sorted(maps.Keys(sums)) {
			l = append(l, desk.Line{ID: "fleet-" + m + "-" + k, Kind: k, Cents: sums[k], First: m, Note: "All vehicles", Gone: sums[k] == 0})
		}
	}
	_, err := f.S.SyncLines(ctx, agency, "fleet", l)
	return err
}
