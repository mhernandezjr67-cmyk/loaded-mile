package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/hours/sample"
	"loadedmile/hours/server"
)

func open(t *testing.T) *server.Server {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(t.Context(), `DROP SCHEMA IF EXISTS hours CASCADE`); err != nil {
		t.Fatal(err)
	}
	s, err := server.New(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	s.Log = t.Logf
	if s.Zone, err = time.LoadLocation("America/Chicago"); err != nil {
		t.Fatal(err)
	}
	if err := s.Files(fstest.MapFS{"index.html": {Data: []byte("<p>")}}); err != nil {
		t.Fatal(err)
	}
	return s
}

// Ten weeks at a made-up agency, over the end of daylight time. Then each person's money
// is added up a second way, minute by minute.
func TestTenWeeks(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	ctx := context.Background()
	began := time.Now()
	c, err := sample.Fill(ctx, s, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v in %s", c, time.Since(began).Round(time.Millisecond))
	if c.Approved < 3 || c.Fixed < 3 || c.Open < 2 || c.Calls < 500 {
		t.Fatalf("too little happened: %+v", c)
	}
	list, err := s.Periods(ctx, sample.Agency)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, p := range list {
		sh, err := s.PeriodSheet(ctx, s.DB, sample.Agency, p.First)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range sh.Slips {
			var sum, minutes int64
			for _, l := range x.Lines {
				sum += l.Cents
				if l.Code == "regular" {
					minutes += l.Minutes
				}
			}
			if m, c := byTheMinute(t, s, x.StaffID, p.First, p.Last); m != x.Minutes || c-pay(x) > 6 || pay(x)-c > 6 {
				t.Errorf("%s %s: minute by minute it is %d minutes and %d cents, the slip says %d and %d", p.First, x.Name, m, c, x.Minutes, pay(x))
			}
			if sum != x.Cents || minutes != x.Minutes {
				t.Errorf("%s %s: the lines come to %d cents and %d minutes, the slip says %d and %d", p.First, x.Name, sum, minutes, x.Cents, x.Minutes)
			}
			checked++
		}
	}
	if checked < 30 {
		t.Fatalf("only %d slips", checked)
	}
	web := httptest.NewServer(s.Handler())
	defer web.Close()
	for _, p := range []string{"/week", "/week?day=2026-11-01", "/fix", "/time?from=2026-11-01&to=2026-12-02", "/periods", "/periods/" + list[0].First, "/periods/" + list[len(list)-1].First + "?as=csv", "/people", "/settings", "/others?from=2026-11-01&to=2026-12-02", "/events", "/staff-hours?from=2026-01-01&to=2026-12-31"} {
		at := time.Now()
		res, err := http.Get(web.URL + "/api/agencies/" + sample.Agency + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if took := time.Since(at); res.StatusCode != 200 || took > time.Second {
			t.Errorf("%s: %d in %s", p, res.StatusCode, took)
		}
	}
}

// pay is what a slip gives for time on duty.
func pay(x *server.Slip) (c int64) {
	for _, l := range x.Lines {
		if l.Code == "regular" || l.Code == "extra" || l.Code == "overtime" {
			c += l.Cents
		}
	}
	return c
}

// byTheMinute works a period out without the program's own rules package: it walks over
// every minute that a person was on duty and asks what that minute was.
func byTheMinute(t *testing.T, s *server.Server, staff, first, last string) (minutes, cents int64) {
	ctx := context.Background()
	rows, err := s.DB.Query(ctx, `SELECT d.duty_id, d.shift_id, d.kind, d.from_at, coalesce(d.to_at,$2), d.off, coalesce(s.end_at-s.start_at>=interval '24 hours',false) AND coalesce(p.agreed_on IS NOT NULL,false), p.kind, p.exempt
		FROM hours.duties d JOIN hours.people p USING (agency_id, staff_id) LEFT JOIN hours.shifts s USING (agency_id, shift_id, staff_id) WHERE d.staff_id=$1 AND NOT removed AND (to_at IS NOT NULL OR s.end_at>$2-interval '2 hours')`, staff, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	type duty struct {
		id, shift, kind string
		from, to        time.Time
		off             []server.Break
		long            bool
		usual           string
		exempt          bool
	}
	var list []duty
	for rows.Next() {
		var d duty
		if err := rows.Scan(&d.id, &d.shift, &d.kind, &d.from, &d.to, &d.off, &d.long, &d.usual, &d.exempt); err != nil {
			t.Fatal(err)
		}
		list = append(list, d)
	}
	rates := map[string]int64{}
	rows, err = s.DB.Query(ctx, `SELECT kind, cents FROM hours.rates WHERE staff_id=$1`, staff)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		var c int64
		if err := rows.Scan(&k, &c); err != nil {
			t.Fatal(err)
		}
		rates[k] = c
	}
	start, _ := time.ParseInLocation(time.DateOnly, first, s.Zone)
	end, _ := time.ParseInLocation(time.DateOnly, last, s.Zone)
	end = end.AddDate(0, 0, 1)
	type week struct{ minutes, sixtieths int64 }
	weeks := map[string]*week{}
	for _, d := range list {
		d.from, d.to = d.from.Truncate(time.Minute), d.to.Truncate(time.Minute)
		var busy [][2]time.Time
		rows, err := s.DB.Query(ctx, `SELECT from_at, coalesce(to_at,$2) FROM hours.calls WHERE shift_id=$1`, d.shift, s.Now())
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var b [2]time.Time
			if err := rows.Scan(&b[0], &b[1]); err != nil {
				t.Fatal(err)
			}
			b[1] = b[1].Add(30 * time.Minute)
			busy = append(busy, b)
		}
		could := func(m time.Time) bool { // sleep at this minute
			h := m.In(s.Zone).Hour()
			if !d.long || d.to.Sub(d.from) < 24*time.Hour-15*time.Minute || h < 22 && h >= 6 {
				return false
			}
			for _, b := range busy {
				if !m.Before(b[0]) && m.Before(b[1]) {
					return false
				}
			}
			return true
		}
		slept := map[string]int{}
		night := func(m time.Time) string { return m.In(s.Zone).Add(-12 * time.Hour).Format(time.DateOnly) }
		since := map[string]int{} // no more than 8 hours from 22:00, also when the clocks go back
		for m := d.from; m.Before(d.to); m = m.Add(time.Minute) {
			if h := m.In(s.Zone).Hour(); h >= 22 || h < 6 {
				since[night(m)]++
			}
			if could(m) && since[night(m)] <= 480 {
				slept[night(m)]++
			}
		}
		since = map[string]int{}
		for m := d.from; m.Before(d.to); m = m.Add(time.Minute) {
			l := m.In(s.Zone)
			if h := l.Hour(); h >= 22 || h < 6 {
				since[night(m)]++
			}
			if could(m) && since[night(m)] <= 480 && slept[night(m)] >= 300 {
				continue
			}
			away := false
			for _, o := range d.off {
				away = away || !m.Before(o.From) && m.Before(o.To)
			}
			if away || m.Before(start) || !m.Before(end) {
				continue
			}
			k := l.AddDate(0, 0, -int(l.Weekday())).Format(time.DateOnly)
			if weeks[k] == nil {
				weeks[k] = &week{}
			}
			kind := d.kind
			if kind == "" {
				kind = d.usual
			}
			if kind == "" {
				kind = "ambulance"
			}
			weeks[k].minutes++
			weeks[k].sixtieths += rates[kind]
			if l.Hour() >= 19 || l.Hour() < 7 {
				weeks[k].sixtieths += 125
			}
		}
	}
	exempt := len(list) > 0 && list[0].exempt
	for _, w := range weeks {
		minutes += w.minutes
		cents += (w.sixtieths + 30) / 60
		if over := w.minutes - 2400; over > 0 && !exempt {
			cents += (w.sixtieths*over + 60*w.minutes) / (120 * w.minutes)
		}
	}
	return minutes, cents
}
