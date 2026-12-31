package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"loadedmile/lastpayer/door"
)

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

// The last day to apply, counted a second way: try every day, and ask whether an
// application on it reaches back to the ride.
func TestApplyBy(t *testing.T) {
	reaches := func(apply, ride time.Time) bool {
		back := 2
		if apply.Year() < 2027 {
			back = 3
		}
		first := time.Date(apply.Year(), apply.Month(), 1, 0, 0, 0, 0, time.UTC)
		for range back {
			first = first.AddDate(0, 0, -1)
			first = first.AddDate(0, 0, 1-first.Day())
		}
		return !ride.Before(first)
	}
	for d := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC); d.Year() < 2029; d = d.AddDate(0, 0, 1) {
		best := d
		for a := d; a.Before(d.AddDate(0, 5, 0)); a = a.AddDate(0, 0, 1) {
			if reaches(a, d) {
				best = a
			}
		}
		if got, want := applyBy(d.Format(time.DateOnly)), best.Format(time.DateOnly); got != want {
			t.Fatalf("ride %s: apply by %s, counted %s", d.Format(time.DateOnly), got, want)
		}
	}
	for ride, want := range map[string]string{"2026-08-15": "2026-11-30", "2026-09-01": "2026-12-31", "2026-10-31": "2026-12-31", "2026-11-01": "2027-01-31", "2026-12-31": "2027-02-28", "2027-12-05": "2028-02-29"} {
		if got := applyBy(ride); got != want {
			t.Errorf("%s: %s, want %s", ride, got, want)
		}
	}
}

func TestDays(t *testing.T) {
	for _, c := range [][3]string{{"2026-12-31", "5", "2027-01-07"}, {"2026-12-28", "5", "2027-01-04"}, {"2027-01-02", "5", "2027-01-08"}, {"2027-01-03", "1", "2027-01-04"}} {
		n, _ := strconv.Atoi(c[1])
		if got := workdays(c[0], n); got != c[2] {
			t.Errorf("%v: %s", c, got)
		}
	}
	if got := plus("2024-02-29", 3, 0); got != "2027-02-28" {
		t.Error(got)
	}
	for _, c := range []struct {
		birth, on string
		want      int
	}{{"1961-12-31", "2026-12-30", 64}, {"1961-12-30", "2026-12-30", 65}, {"2008-02-29", "2027-02-28", 18}, {"", "2026-12-30", -1}, {"2027-01-01", "2026-12-30", -1}} {
		if got := age(c.birth, c.on); got != c.want {
			t.Errorf("%v: %d", c, got)
		}
	}
}

func TestJudge(t *testing.T) {
	adult := Ride{AgencyID: "a", TripID: "t", BirthDate: "1980-05-05", ServiceDate: "2026-12-01", Emergency: true}
	with := func(f func(*Ride)) Ride { r := adult; f(&r); return r }
	poor := Facts{CannotPay: yes(), County: "Travis", CountyOn: "2026-12-28"} // a Monday
	st := func(source, kind, date string) Step { return Step{Source: source, Kind: kind, Date: date, Note: "n"} }
	for name, c := range map[string]struct {
		ride     Ride
		facts    Facts
		steps    []Step
		counties []County
		today    string
		source   string
		state    string
		last     string
		says     string
	}{
		"nothing known":                      {ride: adult, source: "medicaid", state: "ask", last: "2027-02-28", says: "Ask the patient"},
		"nothing known, too late":            {ride: adult, today: "2027-03-01", source: "medicaid", state: "late"},
		"on the last day":                    {ride: adult, today: "2027-02-28", source: "medicaid", state: "ask", last: "2027-02-28"},
		"a child":                            {ride: with(func(r *Ride) { r.BirthDate = "2010-01-01" }), source: "medicaid", state: "do", last: "2027-02-28", says: "two months"},
		"18 counts as a child":               {ride: with(func(r *Ride) { r.BirthDate = "2007-12-02" }), source: "medicaid", state: "do", last: "2027-02-28"},
		"19 does not":                        {ride: with(func(r *Ride) { r.BirthDate = "2007-12-01" }), source: "medicaid", state: "ask", last: "2027-02-28"},
		"65":                                 {ride: with(func(r *Ride) { r.BirthDate = "1961-12-01" }), source: "medicaid", state: "do", last: "2027-02-28"},
		"the law of 2027 takes a month":      {ride: with(func(r *Ride) { r.BirthDate = "2010-01-01"; r.ServiceDate = "2026-10-05" }), source: "medicaid", state: "do", last: "2026-12-31", says: "From January 1, 2027"},
		"died":                               {ride: with(func(r *Ride) { r.BirthDate = "1940-01-01"; r.Died = true }), source: "medicaid", state: "do", last: "2027-02-28", says: "who died"},
		"pregnant":                           {ride: adult, facts: Facts{Pregnant: yes()}, source: "medicaid", state: "do", last: "2027-02-28"},
		"disabled":                           {ride: adult, facts: Facts{Disabled: yes()}, source: "medicaid", state: "do", last: "2027-02-28"},
		"parent":                             {ride: adult, facts: Facts{Parent: yes()}, source: "medicaid", state: "do", last: "2027-02-28"},
		"none of these":                      {ride: adult, facts: Facts{Pregnant: no(), Disabled: no(), Parent: no()}, source: "medicaid", state: "no"},
		"one is not known":                   {ride: adult, facts: Facts{Pregnant: no(), Disabled: no()}, source: "medicaid", state: "ask", last: "2027-02-28"},
		"a prisoner":                         {ride: adult, facts: Facts{Pregnant: yes(), Custody: "county_jail"}, source: "medicaid", state: "unlikely"},
		"applied":                            {ride: adult, facts: Facts{Parent: yes()}, steps: []Step{st("medicaid", "applied", "2026-12-20")}, source: "medicaid", state: "wait"},
		"applied, 45 days":                   {ride: adult, today: "2027-02-03", steps: []Step{st("medicaid", "applied", "2026-12-20")}, source: "medicaid", state: "wait"},
		"applied, 46 days":                   {ride: adult, today: "2027-02-04", steps: []Step{st("medicaid", "applied", "2026-12-20")}, source: "medicaid", state: "do", says: "46 days"},
		"applied too late":                   {ride: with(func(r *Ride) { r.ServiceDate = "2026-08-31" }), steps: []Step{st("medicaid", "applied", "2026-12-01")}, source: "medicaid", state: "late", says: "2026-11-30"},
		"granted":                            {ride: adult, steps: []Step{st("medicaid", "applied", "2026-12-20"), st("medicaid", "granted", "2026-12-30")}, source: "medicaid", state: "granted", says: "95 days"},
		"refused":                            {ride: adult, steps: []Step{st("medicaid", "applied", "2026-12-20"), st("medicaid", "refused", "2026-12-30")}, source: "medicaid", state: "refused"},
		"refused, then granted":              {ride: adult, steps: []Step{st("medicaid", "refused", "2026-12-20"), st("medicaid", "granted", "2026-12-30")}, source: "medicaid", state: "granted"},
		"granted, then refused":              {ride: adult, steps: []Step{st("medicaid", "granted", "2026-12-20"), st("medicaid", "refused", "2026-12-30")}, source: "medicaid", state: "refused"},
		"county not known":                   {ride: adult, source: "county", state: "ask"},
		"county, 30 days":                    {ride: adult, today: "2026-12-31", source: "county", state: "ask"},
		"county, 31 days":                    {ride: adult, today: "2027-01-01", source: "county", state: "unlikely"},
		"county, learned late":               {ride: adult, facts: Facts{CannotPay: yes(), County: "Travis", CountyOn: "2027-02-01"}, today: "2027-02-01", source: "county", state: "do", last: "2027-02-03"},
		"county, can pay":                    {ride: adult, facts: Facts{CannotPay: no()}, source: "county", state: "no"},
		"county, no emergency":               {ride: with(func(r *Ride) { r.Emergency = false }), facts: poor, source: "county", state: "unlikely"},
		"county call":                        {ride: adult, facts: poor, today: "2026-12-29", source: "county", state: "do", last: "2026-12-30", says: "Call Travis County"},
		"county call, third day":             {ride: adult, facts: poor, today: "2026-12-31", source: "county", state: "do", last: "2026-12-30"},
		"county call too late":               {ride: adult, facts: poor, today: "2027-01-01", source: "county", state: "late"},
		"county called in time":              {ride: adult, facts: poor, today: "2027-01-04", steps: []Step{st("county", "phoned", "2026-12-31")}, source: "county", state: "do", last: "2027-01-04", says: "postmark"},
		"county called late":                 {ride: adult, facts: poor, today: "2027-01-02", steps: []Step{st("county", "phoned", "2027-01-01")}, source: "county", state: "late"},
		"county letter late":                 {ride: adult, facts: poor, today: "2027-01-06", steps: []Step{st("county", "phoned", "2026-12-29"), st("county", "written", "2027-01-05")}, source: "county", state: "late"},
		"county letter missing":              {ride: adult, facts: poor, today: "2027-01-05", steps: []Step{st("county", "phoned", "2026-12-29")}, source: "county", state: "late"},
		"county waits":                       {ride: adult, facts: poor, today: "2027-01-18", steps: []Step{st("county", "phoned", "2026-12-29"), st("county", "written", "2026-12-30")}, source: "county", state: "wait"},
		"county silent":                      {ride: adult, facts: poor, today: "2027-01-19", steps: []Step{st("county", "phoned", "2026-12-29"), st("county", "written", "2026-12-30")}, source: "county", state: "do", says: "silence"},
		"county does not pay ambulances":     {ride: adult, facts: poor, counties: []County{{Name: "TRAVIS", PaysEMS: "no"}}, source: "county", state: "no"},
		"county pays, a district":            {ride: adult, facts: poor, today: "2026-12-29", counties: []County{{Name: "Travis", PaysEMS: "yes", District: true, Phone: "512-555-0100"}}, source: "county", state: "do", last: "2026-12-30", says: "Call the hospital district of Travis County (512-555-0100)"},
		"no custody":                         {ride: adult, source: "custody", state: "unlikely"},
		"jail in the chart":                  {ride: with(func(r *Ride) { r.From = "Jail" }), source: "custody", state: "ask"},
		"county jail":                        {ride: adult, facts: Facts{Custody: "county_jail"}, source: "custody", state: "do", says: "sheriff"},
		"state prison":                       {ride: adult, facts: Facts{Custody: "state_prison"}, source: "custody", state: "do", says: "Criminal Justice"},
		"city police":                        {ride: adult, facts: Facts{Custody: "city_police"}, source: "custody", state: "do", says: "police department first"},
		"federal":                            {ride: adult, facts: Facts{Custody: "federal"}, source: "custody", state: "do", says: "federal agency"},
		"not in custody":                     {ride: with(func(r *Ride) { r.From = "Jail" }), facts: Facts{Custody: "none"}, source: "custody", state: "no"},
		"jail billed":                        {ride: adult, facts: Facts{Custody: "county_jail"}, steps: []Step{st("custody", "billed", "2026-12-20")}, source: "custody", state: "wait"},
		"suicidal":                           {ride: with(func(r *Ride) { r.Reason = "Suicidal thoughts" }), source: "emergency_detention", state: "ask"},
		"detained with an agreement":         {ride: adult, facts: Facts{Detained: yes(), Agreement: yes()}, source: "emergency_detention", state: "do", says: "573.005"},
		"detained without one":               {ride: adult, facts: Facts{Detained: yes(), Agreement: no()}, source: "emergency_detention", state: "do", says: "$50"},
		"not detained":                       {ride: with(func(r *Ride) { r.Reason = "Suicidal thoughts" }), facts: Facts{Detained: no()}, source: "emergency_detention", state: "no"},
		"no crime in the chart":              {ride: with(func(r *Ride) { r.Reason = "Shortness of breath" }), source: "crime_victims", state: "unlikely"},
		"a stabbing":                         {ride: with(func(r *Ride) { r.Reason = "Stab wound" }), source: "crime_victims", state: "ask", last: "2029-12-01"},
		"a crash":                            {ride: with(func(r *Ride) { r.Reason = "MVC" }), source: "crime_victims", state: "ask", last: "2029-12-01", says: "police report"},
		"no crime":                           {ride: with(func(r *Ride) { r.Reason = "Stab wound" }), facts: Facts{Crime: "none"}, source: "crime_victims", state: "no"},
		"assault":                            {ride: adult, facts: Facts{Crime: "assault", Police: yes()}, source: "crime_victims", state: "do", last: "2029-12-01", says: "The victim has to apply"},
		"assault, not reported":              {ride: adult, facts: Facts{Crime: "assault", Police: no()}, source: "crime_victims", state: "do", last: "2029-12-01", says: "police first"},
		"three years":                        {ride: adult, facts: Facts{Crime: "assault"}, today: "2029-12-01", source: "crime_victims", state: "do", last: "2029-12-01"},
		"three years and a day":              {ride: adult, facts: Facts{Crime: "assault"}, today: "2029-12-02", source: "crime_victims", state: "late"},
		"a child has longer":                 {ride: with(func(r *Ride) { r.BirthDate = "2015-01-01" }), facts: Facts{Crime: "assault"}, today: "2029-12-02", source: "crime_victims", state: "do", says: "21st birthday"},
		"applied to the fund":                {ride: adult, facts: Facts{Crime: "assault"}, steps: []Step{st("crime_victims", "applied", "2026-12-20")}, source: "crime_victims", state: "do", last: "2029-12-01", says: "Send the bill"},
		"bill to the fund too late":          {ride: adult, facts: Facts{Crime: "assault"}, today: "2029-12-02", steps: []Step{st("crime_victims", "applied", "2026-12-20")}, source: "crime_victims", state: "late"},
		"billed to the fund":                 {ride: adult, facts: Facts{Crime: "assault"}, steps: []Step{st("crime_victims", "applied", "2026-12-20"), st("crime_victims", "billed", "2026-12-21")}, source: "crime_victims", state: "wait"},
		"billed to the fund, 90 days silent": {ride: adult, facts: Facts{Crime: "assault"}, today: "2027-03-22", steps: []Step{st("crime_victims", "applied", "2026-12-20"), st("crime_victims", "billed", "2026-12-21")}, source: "crime_victims", state: "do", says: "800-983-9933"},
	} {
		if c.today == "" {
			c.today = "2026-12-31"
		}
		l := c.ride.Judge(&c.facts, c.steps, c.counties, c.today)
		if len(l) != len(sources) {
			t.Fatal(l)
		}
		for i, o := range l {
			if o.Source != sources[i] || o.Why == "" || (o.State == "do" || o.State == "ask") && o.Do == "" || (o.State == "ask") != (len(o.Ask) > 0) && o.State != "do" {
				t.Errorf("%s: %+v", name, o)
			}
			for _, a := range o.Ask {
				if words[a] == "" && questions[a] == "" {
					t.Errorf("%s: nobody knows the question %s", name, a)
				}
			}
			if o.Source == c.source && (o.State != c.state || o.LastDay != c.last || !strings.Contains(o.Why+" "+o.Do, c.says)) {
				t.Errorf("%s: want %s by %q with %q, got %+v", name, c.state, c.last, c.says, o)
			}
		}
	}
}

type clock struct{ t time.Time }

func desk(t *testing.T) (*Desk, *clock, string) {
	t.Helper()
	c := &clock{time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	d, err := openDesk(dir, func() time.Time { return c.t })
	if err != nil {
		t.Fatal(err)
	}
	return d, c, dir
}

func everybody(string) bool { return true }

var child10 = Ride{AgencyID: "agency-a", TripID: "trip-1", PatientID: "p1", PatientName: "Test Child", BirthDate: "2016-01-01", ServiceDate: "2026-12-29", ChargeCents: 123456, Emergency: true}

func TestDesk(t *testing.T) {
	d, c, dir := desk(t)
	old := Ride{AgencyID: "agency-a", TripID: "trip-2", PatientID: "p1", PatientName: "Test Child", BirthDate: "2016-01-01", ServiceDate: "2026-10-02", ChargeCents: 5}
	for _, bad := range []Ride{{}, {AgencyID: "a", TripID: "t", ServiceDate: "12/30/2026"}, {AgencyID: "a", TripID: "t", ServiceDate: "2026-12-30", BirthDate: "x"}, {AgencyID: "a", TripID: "t", ServiceDate: "2026-12-30", ChargeCents: -1}} {
		if _, err := d.take(inBooks, []Ride{child10, bad}); !errors.Is(err, errStep) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := d.take(inBooks, []Ride{child10, child10}); !errors.Is(err, errStep) {
		t.Error("the same ride twice was taken")
	}
	if len(d.items) != 0 {
		t.Fatal("half a list was kept")
	}
	for i, want := range []int{2, 0} {
		if n, err := d.take(inBooks, []Ride{child10, old}); n != want || err != nil {
			t.Fatal(i, n, err)
		}
	}
	l := d.all(everybody)
	if len(l) != 2 || l[0].TripID != "trip-2" || l[0].LastDay != "2026-12-31" || l[0].Next != "do" || !l[0].Hold {
		t.Fatalf("%+v", l[0])
	}
	if l := d.all(func(a string) bool { return a == "agency-b" }); len(l) != 0 {
		t.Error("another agency sees the rides")
	}
	if v := d.get("agency-a", "trip-1"); len(v.Others) != 1 || v.Others[0].TripID != "trip-2" {
		t.Error("the other ride of the patient is missing")
	}
	try := func(want error, seen int, s Step) {
		t.Helper()
		if err := d.step("Pat Test", "agency-a", "trip-2", seen, s); !errors.Is(err, want) {
			t.Errorf("%+v: %v, want %v", s, err, want)
		}
	}
	ok := Step{Source: "medicaid", Kind: "applied", Date: "2026-12-31", Note: "at the counter"}
	for _, f := range []func(*Step){func(s *Step) { s.Kind = "phoned" }, func(s *Step) { s.Source = "x" }, func(s *Step) { s.Date = "2027-01-01" }, func(s *Step) { s.Date = "2026-10-01" }, func(s *Step) { s.Date = "" }, func(s *Step) { s.Note = "" }, func(s *Step) { s.Cents = 5 }, func(s *Step) { s.Source, s.Kind = "county", "phoned" }, func(s *Step) { s.Source, s.Kind = "crime_victims", "billed" }} {
		s := ok
		f(&s)
		try(errStep, 1, s)
	}
	try(errBusy, 2, ok)
	if err := d.step("", "agency-a", "trip-2", 1, ok); !errors.Is(err, errStep) {
		t.Error("nobody did a step")
	}
	try(nil, 1, ok)
	if v := d.get("agency-a", "trip-2"); v.Next != "ask" && v.Next != "wait" || !v.Hold {
		t.Errorf("%+v", v)
	}
	// What people learned stays when the books tell the ride anew.
	f := Facts{CannotPay: yes(), County: "Travis County", CountyOn: "2026-12-30"}
	if err := d.learn("Pat Test", "agency-a", "trip-1", 1, f); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Facts{{Custody: "x"}, {Crime: "x"}, {County: "Travis"}, {CountyOn: "2026-12-30"}, {County: "Travis", CountyOn: "2027-01-01"}, {County: "Travis", CountyOn: "2026-12-28"}} {
		if err := d.learn("Pat Test", "agency-a", "trip-1", 2, bad); !errors.Is(err, errStep) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	dearer := child10
	dearer.ChargeCents++
	if n, err := d.take(inBooks, []Ride{dearer, old}); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	v := d.get("agency-a", "trip-1")
	if v.Facts.County != "Travis" || v.ChargeCents != 123457 || v.LastDay != "2027-01-01" {
		t.Errorf("%+v", v)
	}
	if err := d.setCounty("Pat Test", "agency-a", County{Name: "travis county", PaysEMS: "no"}); err != nil {
		t.Fatal(err)
	}
	if err := d.setCounty("Pat Test", "agency-a", County{Name: "Travis", PaysEMS: "no", Phone: "1"}); err != nil || len(d.known("agency-a")) != 1 {
		t.Fatal(err, d.known("agency-a"))
	}
	for _, bad := range []County{{}, {Name: "x", PaysEMS: "maybe"}} {
		if err := d.setCounty("Pat Test", "agency-a", bad); !errors.Is(err, errStep) {
			t.Error(bad, err)
		}
	}
	if v := d.get("agency-a", "trip-1"); v.LastDay != "2027-02-28" {
		t.Errorf("a county that does not pay still counts: %+v", v)
	}
	if err := d.shut("Pat Test", "agency-a", "trip-1", 3, "", false); !errors.Is(err, errStep) {
		t.Error("closed without a reason")
	}
	if err := d.shut("Pat Test", "agency-a", "trip-1", 3, "paid in cash", false); err != nil {
		t.Fatal(err)
	}
	if v := d.get("agency-a", "trip-1"); v.Next != "nothing" || v.Hold || v.LastDay != "" {
		t.Errorf("%+v", v)
	}
	if err := d.step("Pat Test", "agency-a", "trip-1", 4, Step{Source: "medicaid", Kind: "applied", Date: "2026-12-31", Note: "x"}); !errors.Is(err, errStep) {
		t.Error("a step on a closed ride")
	}
	if err := d.shut("Pat Test", "agency-a", "trip-1", 4, "again", false); !errors.Is(err, errStep) {
		t.Error("closed twice")
	}
	// The books list only one of the two now, and other agencies do not matter.
	if err := d.missing(inBooks, "agency-b", nil); err != nil || d.get("agency-a", "trip-2").Settled {
		t.Fatal(err)
	}
	if err := d.missing(inBooks, "agency-a", map[string]bool{"trip-1": true}); err != nil {
		t.Fatal(err)
	}
	if v := d.get("agency-a", "trip-2"); !v.Settled || v.Next != "nothing" || v.Hold {
		t.Errorf("%+v", v)
	}
	if err := d.shut("Pat Test", "agency-a", "trip-1", 4, "the money went back", true); err != nil || d.get("agency-a", "trip-1").Closed != "" {
		t.Fatal(err)
	}
	if err := d.shut("Pat Test", "agency-a", "trip-1", 5, "x", true); !errors.Is(err, errStep) {
		t.Error("opened twice")
	}

	// The file tells the same again, also after a crash in the middle of a line.
	file, _ := os.OpenFile(d.file(), os.O_APPEND|os.O_WRONLY, 0)
	file.WriteString(`{"at":"2026`) //nolint:errcheck // checked below
	file.Close()
	for range 2 {
		e, err := openDesk(dir, func() time.Time { return c.t })
		if err != nil {
			t.Fatal(err)
		}
		a, _ := json.Marshal(d.all(everybody))
		b, _ := json.Marshal(e.all(everybody))
		if string(a) != string(b) || !reflect.DeepEqual(d.counties, e.counties) {
			t.Fatalf("after a restart:\n%s\n%s", a, b)
		}
		if n, err := e.take("x", []Ride{child10}); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		if _, err := d.take("x", []Ride{child10}); err != nil { // the same line in the other's memory
			t.Fatal(err)
		}
		if err := os.WriteFile(d.file(), must(os.ReadFile(d.file())), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := d.take("x", []Ride{dearer}); err != nil {
			t.Fatal(err)
		}
	}
	if s, _ := os.Stat(d.file()); s.Mode().Perm() != 0o600 {
		t.Error(s.Mode())
	}
	os.WriteFile(d.file(), []byte("{}\n"), 0o600) //nolint:errcheck // checked below
	if _, err := openDesk(dir, time.Now); err == nil {
		t.Error("a damaged file was read")
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func TestMoney(t *testing.T) {
	for s, want := range map[string]int64{"": 0, "5": 500, "$1,250.00": 125000, "1250.07": 125007, "1,25": -1, "-5": -1, "5.5": -1, "abc": -1, "99999999999999999999": -1} {
		got, err := cents(s)
		if err != nil {
			got = -1
		}
		if got != want {
			t.Errorf("%q: %d", s, got)
		}
	}
}

func TestSite(t *testing.T) {
	d, _, _ := desk(t)
	s := httptest.NewServer(d.site(door.FromEnv("lastpayer", "NO_SUCH_KEY"), ""))
	defer s.Close()
	ask := func(method, path, kind, body, origin string) (int, string) {
		t.Helper()
		q, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		if kind != "" {
			q.Header.Set("Content-Type", kind)
		}
		if origin != "" {
			q.Header.Set("Origin", origin)
		}
		c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		a, err := c.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(b)
	}
	evil := child10
	evil.PatientName = `<script>alert(1)</script>`
	evil.TripID = "trip/ 1"
	raw, _ := json.Marshal(map[string]any{"rides": []Ride{evil}})
	for body, want := range map[string]int{string(raw): 200, `{"rides":[{}]}`: 422, `{"rides":[],"x":1}`: 400, string(raw) + "{}": 400, "": 400} {
		if c, b := ask("POST", "/v1/rides", "application/json", body, ""); c != want {
			t.Errorf("%.40s: %d %s", body, c, b)
		}
	}
	at := "/rides/agency-a/trip%2F%201"
	form := func(path string, v url.Values) (int, string) {
		t.Helper()
		return ask("POST", path, "application/x-www-form-urlencoded", v.Encode(), s.URL)
	}
	if c, b := ask("GET", "/", "", "", ""); c != 200 || strings.Contains(b, "<script>") || !strings.Contains(b, at) || !strings.Contains(b, "$1,234.56") {
		t.Fatal(c, b)
	}
	if c, _ := ask("GET", "/rides/agency-a/none", "", "", ""); c != 404 {
		t.Error(c)
	}
	v := url.Values{"seen": {"1"}, "by": {"Pat Test"}, "source": {"medicaid"}, "kind": {"applied"}, "date": {"2026-12-31"}, "note": {"at the counter"}}
	if c, _ := ask("POST", at+"/steps", "application/x-www-form-urlencoded", v.Encode(), "http://evil.example"); c != 403 {
		t.Error("a form from another page was taken", c)
	}
	if c, b := form(at+"/steps", v); c != 303 {
		t.Fatal(c, b)
	}
	if c, _ := form(at+"/steps", v); c != 409 {
		t.Error(c)
	}
	v.Set("seen", "2")
	v.Set("amount", "x")
	if c, b := form(at+"/steps", v); c != 422 || !strings.Contains(b, "Write the amount like") {
		t.Error(c)
	}
	if c, b := form(at+"/facts", url.Values{"seen": {"2"}, "by": {"Pat Test"}, "pregnant": {"maybe"}}); c != 422 {
		t.Error(c, b)
	}
	if c, b := form(at+"/facts", url.Values{"seen": {"2"}, "by": {"Pat Test"}, "crime": {"assault"}, "reported_to_police": {"yes"}, "custody": {"none"}, "emergency_detention": {"no"}, "detention_agreement": {"no"}, "pregnant": {"no"}, "disabled": {"yes"}, "cares_for_child": {"no"}, "cannot_pay": {"yes"}, "county": {"Bexar"}, "county_known_on": {"2026-12-31"}}); c != 303 {
		t.Error(c, b)
	}
	want := Facts{Pregnant: no(), Disabled: yes(), Parent: no(), CannotPay: yes(), Custody: "none", Detained: no(), Agreement: no(), Crime: "assault", Police: yes(), County: "Bexar", CountyOn: "2026-12-31"}
	if got := d.get("agency-a", "trip/ 1").Facts; !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	// The form shows again what was saved.
	_, b := ask("GET", at, "", "", "")
	if strings.Contains(b, "2026-12-31T") || strings.Index(b, "The jail or the police") < strings.Index(b, "The crime victims") {
		t.Error("what needs somebody does not come first, or a time is written for machines")
	}
	for _, w := range []string{`<option value="assault" selected>`, `value="Bexar"`, `<option value="yes" selected>`, `Hold the patient`} {
		if !strings.Contains(b, w) {
			t.Errorf("the page lacks %s", w)
		}
	}
	if c, b := form("/counties", url.Values{"agency_id": {"agency-a"}, "by": {"Pat Test"}, "county": {"Bexar"}, "pays_ambulances": {"yes"}, "hospital_district": {"yes"}}); c != 303 {
		t.Error(c, b)
	}
	if c, b := ask("GET", "/counties", "", "", ""); c != 200 || !strings.Contains(b, "Bexar") {
		t.Error(c)
	}
	_, b = ask("GET", "/v1/work", "", "", "")
	var w struct {
		Due, Hold []json.RawMessage
	}
	if json.Unmarshal([]byte(b), &w) != nil || len(w.Due) != 1 || len(w.Hold) != 1 {
		t.Error(b)
	}
	if c, b := form(at+"/close", url.Values{"seen": {"3"}, "by": {"Pat Test"}, "why": {"done"}}); c != 303 {
		t.Error(c, b)
	}
	for _, show := range []string{"do", "ask", "wait", "nothing", "x"} {
		if c, b := ask("GET", "/?show="+show, "", "", ""); c != 200 || strings.Contains(b, "Closed: done") != (show == "nothing") {
			t.Error(show, c)
		}
	}
	q, _ := http.NewRequest("GET", s.URL+"/", nil)
	q.Host = "evil.example"
	if a, err := http.DefaultClient.Do(q); err != nil || a.StatusCode != 403 {
		t.Error("another host name was answered")
	}
}

// With the sign-in on, nobody gets in without a pass, and programs only see /v1.
func TestSignIn(t *testing.T) {
	t.Setenv("LM_ACCESS_KEYS", t.TempDir()+"/none")
	t.Setenv("LM_LASTPAYER_KEY", "a-key-that-is-long-enough-1234")
	d, _, _ := desk(t)
	d.take("x", []Ride{child10}) //nolint:errcheck // seen below
	h := d.site(door.FromEnv("lastpayer", "LM_LASTPAYER_KEY"), "")
	get := func(method, path, key string) (int, string) {
		w, r := httptest.NewRecorder(), httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(`{"rides":[]}`))
		if key != "" {
			r.SetBasicAuth("app", key)
		}
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	const key = "a-key-that-is-long-enough-1234"
	for _, c := range []struct {
		method, path, key string
		code              int
		name              bool
	}{{"GET", "/", "", 401, false}, {"GET", "/v1/work", "", 401, false}, {"GET", "/v1/work", "wrong", 401, false}, {"GET", "/healthz", "", 200, false}, {"GET", "/v1/work", key, 200, true}, {"POST", "/v1/rides", key, 200, false}, {"GET", "/", key, 200, false}, {"GET", "/rides/agency-a/trip-1", key, 404, false}, {"POST", "/rides/agency-a/trip-1/close", key, 404, false}} {
		if code, b := get(c.method, c.path, c.key); code != c.code || strings.Contains(b, "Test Child") != c.name {
			t.Errorf("%+v: %d %s", c, code, b)
		}
	}
}

// The README names every field and every word of the JSON, and the gate every address.
func TestPapers(t *testing.T) {
	readme := string(must(os.ReadFile("README.md")))
	var walk func(reflect.Type)
	walk = func(x reflect.Type) {
		for x.Kind() == reflect.Pointer || x.Kind() == reflect.Slice {
			x = x.Elem()
		}
		if x.Kind() != reflect.Struct {
			return
		}
		for f := range x.Fields() {
			n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if n != "" && n != "-" && !strings.Contains(readme, "`"+n+"`") {
				t.Errorf("README does not name %s", n)
			}
			if n != "-" {
				walk(f.Type)
			}
		}
	}
	walk(reflect.TypeFor[View]())
	for s, l := range kinds {
		for _, w := range append(slices.Clone(l), s) {
			if words[w] == "" || !strings.Contains(readme, "`"+w+"`") {
				t.Errorf("the word %s is not explained", w)
			}
		}
	}
	gate, site := string(must(os.ReadFile("gate.json"))), string(must(os.ReadFile("site.go")))
	for _, m := range regexp.MustCompile(`HandleFunc\("([^"]+)"`).FindAllStringSubmatch(site, -1) {
		if m[1] != "POST /v1/rides" && !strings.Contains(gate, `"on": "`+m[1]+`"`) {
			t.Errorf("the gate does not know %s", m[1])
		}
	}
}
