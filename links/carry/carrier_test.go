package carry

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/links/books"
)

// shelf is app's books in memory.
type shelf struct {
	trips map[string]*books.Trip
}

func (s *shelf) Reload() error { return nil }
func (s *shelf) Agencies() []books.Agency {
	a := books.Agency{AgencyID: "BAY", Timezone: "America/Chicago", Phone: "555-0100"}
	a.Billing.Name = "Bayline EMS"
	return []books.Agency{a}
}
func (s *shelf) Prints(context.Context, string) (map[string]string, error) {
	out := map[string]string{}
	for id, t := range s.trips {
		out[id] = fmt.Sprint(t.Steps)
	}
	return out, nil
}
func (s *shelf) some(ok func(*books.Trip) bool) (out []*books.Trip, err error) {
	for _, id := range slices.Sorted(maps.Keys(s.trips)) {
		if ok(s.trips[id]) {
			out = append(out, s.trips[id])
		}
	}
	return out, nil
}
func (s *shelf) Trips(_ context.Context, _ string, ids []string) ([]*books.Trip, error) {
	return s.some(func(t *books.Trip) bool { return slices.Contains(ids, t.ID) })
}
func (s *shelf) Person(_ context.Context, _ string, people []string) ([]*books.Trip, error) {
	return s.some(func(t *books.Trip) bool { return slices.Contains(people, t.Person) })
}

// town is all four parts, each as simple as it can be.
type town struct {
	mu      sync.Mutex
	calls   []string
	down    map[string]bool
	news    map[string][]string
	stay    map[string]map[string]any
	bodies  map[string]string
	program bool
	answer  string // of members
	bad     string // a trip veterans refuses
}

func (o *town) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, rest, _ := strings.Cut(r.URL.Path, "/")
	part, rest, _ := strings.Cut(rest, "/")
	_, key, _ := r.BasicAuth()
	say := func(code int, body string) { w.WriteHeader(code); fmt.Fprint(w, body) }
	if key != "the key of "+part {
		say(401, `{"code":"sign_in","error":"Sign in first."}`)
		return
	}
	if o.down[part] {
		say(503, `{"error":"starting"}`)
		return
	}
	var b map[string]any
	json.NewDecoder(r.Body).Decode(&b) //nolint:errcheck // a look has no body
	raw, _ := json.Marshal(b)
	if r.Method != "GET" {
		o.calls = append(o.calls, part+" "+r.Method+" "+rest)
		o.bodies[part+" "+r.Method+" "+rest] = string(raw)
	}
	switch at := strings.TrimPrefix(rest, "v1/agencies/BAY"); {
	case at == "v1/hospitals":
		say(200, `{"hospitals":[{"hospital":{"hospital_id":"STB","name":"St. Brendan Medical Center"}}]}`)
	case at == "/news":
		var out []string
		for i, n := range o.news[part] {
			if fmt.Sprint(i+1) > r.URL.Query().Get("after") {
				out = append(out, strings.Replace(n, "{", fmt.Sprintf(`{"seq":%d,`, i+1), 1))
			}
		}
		say(200, `{"news":[`+strings.Join(out, ",")+`]}`)
	case part == Veterans && at == "/trips":
		if o.bad != "" && strings.Contains(string(raw), o.bad) {
			say(400, `{"code":"refused","error":"This trip has no pickup time."}`)
			return
		}
		say(200, `{"trips":[]}`)
	case part == Veterans && strings.HasSuffix(at, "/stay"):
		o.stay[strings.Split(at, "/")[2]] = b
		say(200, `{}`)
	case part == Veterans:
		s, _ := json.Marshal(o.stay[strings.Split(at, "/")[2]])
		say(200, `{"stay":`+string(s)+`}`)
	case part == Members && !o.program:
		say(404, `{"code":"no_program","error":"This agency has no membership program here."}`)
	case part == Members:
		say(200, o.answer)
	case part == Estates && at == "":
		say(200, `{"settings":{"name":""}}`)
	default:
		say(200, `{}`)
	}
}

func (o *town) took() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := strings.Join(o.calls, ", ")
	o.calls = nil
	return strings.ReplaceAll(s, "v1/agencies/BAY", "")
}

func start(t *testing.T) (*Carrier, *town, *shelf, *time.Time) {
	dsn := os.Getenv("LINKS_TEST_DB")
	if dsn == "" {
		t.Skip("LINKS_TEST_DB is not set")
	}
	ctx := context.Background()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DROP SCHEMA links CASCADE"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = Open(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	o := &town{down: map[string]bool{}, news: map[string][]string{}, stay: map[string]map[string]any{}, bodies: map[string]string{}, answer: `{"outcome":"bill","waive_cents":0}`}
	h := httptest.NewServer(o)
	t.Cleanup(h.Close)
	s := &shelf{map[string]*books.Trip{"BAY-1": trip()}}
	now := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	c := &Carrier{Books: s, DB: db, Now: func() time.Time { return now }, Parts: map[string]*Part{}}
	for _, n := range Order {
		c.Parts[n] = &Part{Name: n, URL: h.URL + "/" + n, Key: "the key of " + n}
	}
	return c, o, s, &now
}

func waits(t *testing.T, c *Carrier) string {
	t.Helper()
	l, _, err := c.List(context.Background(), "BAY", "", false, 100)
	if err != nil {
		t.Fatal(err)
	}
	var k []string
	for _, i := range l {
		k = append(k, i.TripID+" "+i.Kind)
	}
	return strings.Join(k, ", ")
}

func TestCarry(t *testing.T) {
	c, o, s, now := start(t)
	ctx := context.Background()
	step := func(name, took, list string) {
		t.Helper()
		if err := c.Run(ctx); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := o.took(); got != took {
			t.Errorf("%s: carried %q, not %q", name, got, took)
		}
		if got := waits(t, c); got != list {
			t.Errorf("%s: %q waits, not %q", name, got, list)
		}
	}
	step("first", "estates PUT /settings, veterans POST /trips, hospital POST v1/trips, members POST /trips", "")
	step("nothing new", "", "")

	// A step in app that no part cares about is looked at and carried nowhere.
	s.trips["BAY-1"].Steps = 0
	s.trips["BAY-1"].Steps = 4
	step("the same", "", "")
	s.trips["BAY-1"].Account.Balance, s.trips["BAY-1"].Steps = 9000, 5
	step("money came", "veterans POST /trips, hospital POST v1/trips, members POST /trips", "")

	// VA may pay: the bill has to stop. Once billing has paused it, the line goes away.
	o.news[Veterans] = []string{`{"trip_id":"BAY-1","stage":"open","may_bill":"wait","why":"VA has the claim."}`}
	step("VA may pay", "", "BAY-1 stop_bill")
	s.trips["BAY-1"].Account.Pauses, s.trips["BAY-1"].Steps = []books.Pause{{Reason: "insurance_added", OpenedOn: "2026-12-30"}}, 6
	step("paused", "veterans POST /trips, hospital POST v1/trips, members POST /trips", "")
	s.trips["BAY-1"].Account.Pauses, s.trips["BAY-1"].Steps = []books.Pause{}, 7
	step("billed again", "veterans POST /trips, hospital POST v1/trips, members POST /trips", "BAY-1 stop_bill")

	// Set aside, until what it says changes.
	if err := c.Aside(ctx, "BAY", "BAY-1", "stop_bill", "Agreed with the patient", "Rosa"); err != nil {
		t.Fatal(err)
	}
	step("set aside", "", "")
	s.trips["BAY-1"].Account.Balance, s.trips["BAY-1"].Steps = 8000, 8
	step("another amount", "veterans POST /trips, hospital POST v1/trips, members POST /trips", "BAY-1 stop_bill")
	if err := c.Aside(ctx, "BAY", "BAY-1", "stop_bill", " ", "Rosa"); err == nil {
		t.Error("set aside without a reason")
	}
	o.news[Veterans] = append(o.news[Veterans], `{"trip_id":"BAY-1","stage":"refused","may_bill":"yes","why":"VA refused."}`)
	step("VA refused", "", "")

	// The hospital: the patient left, and later it says another day. What a person wrote stays.
	left := func(day, died string) {
		o.news[Hospitl] = append(o.news[Hospitl], `{"answer":{"trip_id":"BAY-1","tied":true,"hospital_name":"St. Brendan","left_at":"`+day+`T10:00:00-06:00","patient":{"last_name":"Stroud","died_at":"`+died+`"}}}`)
	}
	left("2026-12-03", "")
	step("left", "veterans PUT /trips/BAY-1/stay", "")
	if x, err := c.One(ctx, "BAY", "BAY-1"); err != nil || strings.Contains(string(x.Said[Hospitl]), "Stroud") || !strings.Contains(string(x.Said[Hospitl]), "2026-12-03") {
		t.Errorf("of the hospital's answer is kept: %s %v", x.Said[Hospitl], err)
	}
	left("2026-12-04", "")
	step("left a day later", "veterans PUT /trips/BAY-1/stay", "")
	if o.stay["BAY-1"]["left_on"] != "2026-12-04" {
		t.Errorf("%v", o.stay)
	}
	o.stay["BAY-1"] = map[string]any{"left_on": "2026-12-02", "told_va": "yes"}
	left("2026-12-05", "")
	step("a person knows better", "", "")

	// The hospital tells of a death: estates gets it with everything the person owes.
	s.trips["BAY-2"] = trip()
	s.trips["BAY-2"].ID = "BAY-2"
	step("another trip", "veterans POST /trips, hospital POST v1/trips, members POST /trips", "")
	left("2026-12-05", "2026-12-05T10:00:00-06:00")
	step("died", "estates POST /matters, estates PUT /patients/p1/debts", "BAY-1 tell_death")
	if b := o.bodies["estates PUT v1/agencies/BAY/patients/p1/debts"]; !strings.Contains(b, "BAY-1") || !strings.Contains(b, "BAY-2") {
		t.Error(b)
	}
	o.news[Estates] = []string{`{"trip_id":"BAY-1","patient_id":"p1","may_bill":"no","why":"The patient has died."}`, `{"trip_id":"BAY-2","patient_id":"p1","may_bill":"no","why":"The patient has died."}`}
	step("estates answers", "", "BAY-2 stop_bill, BAY-1 tell_death")
	left("2026-12-05", "")
	step("it was a slip", "", "BAY-2 stop_bill, BAY-1 stop_bill, BAY-1 not_dead")
	s.trips["BAY-2"].Account.Balance, s.trips["BAY-2"].Steps = 0, 9
	s.trips["BAY-2"].Account.Status = "paid"
	step("a debt is settled", "veterans POST /trips, hospital POST v1/trips, estates PUT /patients/p1/debts", "BAY-1 stop_bill, BAY-1 not_dead")

	// A membership is sold, so every open bill is asked about again, and again after a week.
	o.news[Estates] = append(o.news[Estates], `{"trip_id":"BAY-1","patient_id":"p1","may_bill":"yes","why":"It was a mistake."}`)
	step("a mistake", "", "")
	o.program, o.answer = true, `{"outcome":"wait","waive_cents":0,"why":"The fee has not come."}`
	s.trips["BAY-3"] = trip()
	s.trips["BAY-3"].ID, s.trips["BAY-3"].Person = "BAY-3", "p3"
	step("a program", "veterans POST /trips, hospital POST v1/trips, members POST /trips", "")
	step("every open bill", "members POST /trips", "")
	step("nothing new", "", "")
	*now = now.Add(8 * 24 * time.Hour)
	o.answer = `{"outcome":"waive","waive_cents":7000,"why":"The fee stands in its place."}`
	step("a week later", "members POST /trips, members POST /trips", "BAY-1 membership, BAY-3 membership")
}

func TestPartsAway(t *testing.T) {
	c, o, s, now := start(t)
	ctx := context.Background()
	o.down[Veterans] = true
	if err := c.Run(ctx); err == nil || !strings.Contains(err.Error(), "veterans answered 503") {
		t.Errorf("%v", err)
	}
	if got := o.took(); !strings.Contains(got, "hospital POST v1/trips") {
		t.Errorf("one part being away held up the others: %s", got)
	}
	o.down[Veterans] = false
	if err := c.Run(ctx); err != nil {
		t.Error(err)
	}
	if got := o.took(); got != "veterans POST /trips, members POST /trips" {
		t.Errorf("after it came back: %s", got)
	}

	// One trip the part does not take does not hold up the others, and is tried again after a day.
	for i := 2; i < 6; i++ {
		x := trip()
		x.ID = fmt.Sprint("BAY-", i)
		x.Account = nil
		s.trips[x.ID] = x
	}
	o.bad = "BAY-4"
	if err := c.Run(ctx); err != nil {
		t.Error(err)
	}
	b, err := c.Board(ctx, "BAY")
	if err != nil || b.RefusedTotal != 1 || b.Refused[0].About != "BAY-4" || b.Refused[0].Why != "This trip has no pickup time." || b.Carried[Veterans] != 4 {
		t.Errorf("%+v %v", b, err)
	}
	o.took()
	if err := c.Run(ctx); err != nil || o.took() != "" {
		t.Error("a refused trip was sent again at once")
	}
	o.bad = ""
	*now = now.Add(25 * time.Hour)
	if err := c.Run(ctx); err != nil {
		t.Error(err)
	}
	if b, _ = c.Board(ctx, "BAY"); b.RefusedTotal != 0 || b.Carried[Veterans] != 5 {
		t.Errorf("%+v", b)
	}

	// A wrong key is trouble, not an answer.
	c.Parts[Estates].Key = "wrong"
	if err := c.Run(ctx); err == nil || !strings.Contains(err.Error(), "Sign in first") {
		t.Errorf("%v", err)
	}
	if p := c.Parts[Estates].State(); p.Trouble == "" {
		t.Errorf("%+v", p)
	}

	// A part that is connected later gets every trip.
	if _, err := c.DB.Exec(ctx, "DELETE FROM links.cursor WHERE part = 'hospital'; DELETE FROM links.sent WHERE part = 'hospital'"); err != nil {
		t.Fatal(err)
	}
	c.Parts[Estates].Key = "the key of estates"
	o.took()
	if err := c.Run(ctx); err != nil {
		t.Error(err)
	}
	if got := o.took(); got != "hospital POST v1/trips, members POST /trips" { // members has no program, so it never took one
		t.Errorf("a new part got %q", got)
	}
}

// With LINKS_TEST_BIG naming a number of trips, the first round and a quiet one are timed.
func TestBig(t *testing.T) {
	n := 0
	fmt.Sscan(os.Getenv("LINKS_TEST_BIG"), &n) //nolint:errcheck // then it is skipped
	if n == 0 {
		t.Skip("LINKS_TEST_BIG is not set")
	}
	c, o, s, _ := start(t)
	clear(s.trips)
	for i := range n {
		x := trip()
		x.ID, x.Person = fmt.Sprint("BAY-", i), fmt.Sprint("p", i/3)
		if i%10 > 0 {
			x.Account = nil
		}
		s.trips[x.ID] = x
	}
	for range 2 {
		at := time.Now()
		if err := c.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d trips, %d messages, %s", n, len(strings.Split(o.took(), ", ")), time.Since(at).Round(time.Millisecond))
	}
}
