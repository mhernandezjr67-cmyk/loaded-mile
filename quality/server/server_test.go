package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/quality/measure"
	"loadedmile/quality/sample"
	"loadedmile/state/nemsis"
)

type rig struct {
	*testing.T
	s   *Server
	web *httptest.Server
	mu  sync.Mutex
	now time.Time
	who map[string]*http.Client
}

const pin = "135790"

func start(t *testing.T) *rig {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(ctx, `DROP SCHEMA IF EXISTS quality CASCADE`); err != nil {
		t.Fatal(err)
	}
	s, err := New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{T: t, s: s, now: time.Date(2026, 6, 15, 18, 0, 0, 0, time.UTC), who: map[string]*http.Client{}}
	s.Now = func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
	s.Zone = time.FixedZone("", -5*3600)
	s.Log = t.Logf
	if err := s.Files(fstest.MapFS{"index.html": {Data: []byte("<p>")}}); err != nil {
		t.Fatal(err)
	}
	r.ok(s.AddAgency(ctx, "A", "Agency A"))
	r.ok(s.AddAgency(ctx, "B", "Agency B"))
	r.web = httptest.NewServer(s.Handler())
	t.Cleanup(r.web.Close)
	for _, p := range []Person{{UserID: "DOC", Role: "director"}, {UserID: "REV", Role: "reviewer"}, {UserID: "REV2", Role: "reviewer", CrewID: "BAY-102"}, {UserID: "C1", Role: "crew", CrewID: "BAY-101"}, {UserID: "C3", Role: "crew", CrewID: "BAY-103"}} {
		p.AgencyID, p.Name = "A", "Name of "+p.UserID
		if _, err := s.SavePerson(ctx, nil, p, pin); err != nil {
			t.Fatal(err)
		}
		r.signIn("A", p.UserID)
	}
	_, err = s.SavePerson(ctx, nil, Person{AgencyID: "B", UserID: "DOCB", Name: "Other", Role: "director"}, pin)
	r.ok(err)
	r.signIn("B", "DOCB")
	return r
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) signIn(agency, user string) {
	r.Helper()
	jar, _ := cookiejar.New(nil)
	r.who[user] = &http.Client{Jar: jar}
	if code, v := r.call(user, "POST", "/api/sign-in", map[string]string{"agency_id": agency, "user_id": user, "pin": pin}); code != 200 {
		r.Fatalf("%s cannot sign in: %v", user, v)
	}
}

func (r *rig) call(user, method, path string, in any) (int, map[string]any) {
	r.Helper()
	var body io.Reader
	if b, ok := in.([]byte); ok {
		body = bytes.NewReader(b)
	} else if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	q, err := http.NewRequest(method, r.web.URL+path, body)
	r.ok(err)
	c := r.who[user]
	if c == nil {
		c = http.DefaultClient
	}
	res, err := c.Do(q)
	r.ok(err)
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	json.Unmarshal(b, &out) //nolint:errcheck // a table is not JSON
	if res.StatusCode >= 500 {
		r.Errorf("%s %s: %d %s", method, path, res.StatusCode, b)
	}
	return res.StatusCode, out
}

const a = "/api/agencies/A"

func (r *rig) want(user, method, path string, in any, code int, word string) map[string]any {
	r.Helper()
	got, v := r.call(user, method, path, in)
	if got != code || word != "" && v["code"] != word {
		r.Errorf("%s %s %s: got %d %v, wanted %d %s", user, method, path, got, v["code"], code, word)
	}
	return v
}

func (r *rig) count(sql string, args ...any) (n int) {
	r.Helper()
	r.ok(r.s.DB.QueryRow(context.Background(), "SELECT count(*) FROM quality."+sql, args...).Scan(&n))
	return n
}

func (r *rig) same(what string, got, want any) {
	r.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		r.Errorf("%s: got %v, wanted %v", what, got, want)
	}
}

func f64(v float64) *float64 { return &v }

// call makes the facts of one plain call: a man of 60 with chest pain.
func plainCall(number string, day time.Time, crew ...string) *measure.Facts {
	at := day.Add(15 * time.Hour)
	return &measure.Facts{UUID: nemsis.NewUUID(), Number: number, Agency: "000101", Unit: "Medic 1", Start: at, Crew: crew, Service: "2205001", ToScene: []string{"2224015"}, TransportMode: []string{"4218015"}, Contact: "4227001", Eval: "4228001", Transport: "4230001", Injured: "no", Sex: "male", AgeYears: f64(60),
		Complaint: "Chest pain", Impressions: []string{"R07.9"}, Arrest: "3001001", Alert: []string{"4224001"}, Times: map[string]time.Time{"eTimes.03": at, "eTimes.06": at.Add(8 * time.Minute), "eTimes.07": at.Add(9 * time.Minute), "eTimes.09": at.Add(20 * time.Minute), "eTimes.11": at.Add(35 * time.Minute)},
		Vitals: []measure.Vital{{At: at.Add(10 * time.Minute), SBP: f64(130), DBP: f64(80), HR: f64(80), RR: f64(16), SpO2: f64(97), GCS: f64(15), AVPU: "3326001"}, {At: at.Add(25 * time.Minute), SBP: f64(128), DBP: f64(80), HR: f64(80), RR: f64(16), SpO2: f64(97), GCS: f64(15), AVPU: "3326001"}}}
}

func (r *rig) file(f *measure.Facts, story string) []byte {
	r.Helper()
	number := f.Number
	f.Number = "RUN-" + number
	defer func() { f.Number = number }()
	b, wrong, err := sample.File(f, sample.Extra{Narrative: story, First: "Quentin", Last: "Zebrowski"})
	if err != nil || len(wrong) > 0 {
		r.Fatal(err, wrong)
	}
	return b
}

func (r *rig) take(f *measure.Facts) Read {
	r.Helper()
	got, err := r.s.Take(context.Background(), "A", f.Number, r.file(f, "Quentin Zebrowski says it hurts."))
	r.ok(err)
	return got
}

var june = time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)

// quiet turns the chance picks off, so that a test sees only what it asks for.
func (r *rig) quiet() Settings {
	r.Helper()
	set := Usual()
	set.Random, set.Least = 0, 0
	r.want("DOC", "PUT", a+"/settings", map[string]any{"version": 0, "settings": set}, 200, "")
	return set
}

func (r *rig) arrest(n string, crew ...string) {
	r.Helper()
	f := plainCall(n, june, crew...)
	f.Arrest = "3001005"
	if got := r.take(f); got.Reviews != 1 {
		r.Fatalf("no review for an arrest: %+v", got)
	}
}

func (r *rig) answers(as string) []Answer {
	out := []Answer{}
	for _, q := range Usual().Questions {
		out = append(out, Answer{ID: q.ID, Text: q.Text, Answer: as})
	}
	return out
}

func TestWhoThePatientIsStaysOut(t *testing.T) {
	r := start(t)
	r.arrest("T1", "BAY-101")
	rows, err := r.s.DB.Query(context.Background(), `SELECT table_name FROM information_schema.tables WHERE table_schema='quality'`)
	r.ok(err)
	var names []string
	for rows.Next() {
		var n string
		r.ok(rows.Scan(&n))
		names = append(names, n)
	}
	if len(names) < 12 {
		t.Fatalf("only %d tables", len(names))
	}
	for _, n := range names {
		var text string
		r.ok(r.s.DB.QueryRow(context.Background(), `SELECT coalesce(string_agg(x::text,' '),'') FROM quality.`+n+` x`).Scan(&text))
		if strings.Contains(text, "Zebrowski") || strings.Contains(text, "Quentin") {
			t.Errorf("the patient's name is in %s", n)
		}
	}
	node, err := r.s.file(context.Background(), "A", "T1", 0)
	r.ok(err)
	var b bytes.Buffer
	r.ok(nemsis.Write(&b, node, false))
	if strings.Contains(b.String(), "Zebrowski") || !strings.Contains(b.String(), "[patient] says it hurts") {
		t.Error("the name is in the kept file, or the story is not")
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	r.quiet()
	r.arrest("T1", "BAY-101", "BAY-104")
	paths := []struct {
		method, path string
		in           any
		open         string // who gets in
	}{
		{"GET", "/reviews", nil, "DOC REV REV2"}, {"GET", "/reviews/T1", nil, "DOC REV REV2"}, {"GET", "/charts", nil, "DOC REV REV2"}, {"GET", "/months", nil, "DOC REV REV2"},
		{"GET", "/report?month=2026-06", nil, "DOC REV REV2"}, {"GET", "/report?month=2026-06&as=csv", nil, "DOC REV REV2"}, {"GET", "/measures/Stroke-01?month=2026-06", nil, "DOC REV REV2"}, {"GET", "/tasks", nil, "DOC REV REV2"}, {"GET", "/settings", nil, "DOC REV REV2"},
		{"GET", "/people", nil, "DOC"}, {"GET", "/events", nil, "DOC"}, {"GET", "/mine", nil, "DOC REV REV2 C1 C3"},
	}
	for _, p := range paths {
		for _, u := range []string{"DOC", "REV", "REV2", "C1", "C3", "DOCB", ""} {
			code, _ := r.call(u, p.method, a+p.path, p.in)
			want := 403
			if u == "" {
				want = 401
			} else if slices.Contains(strings.Fields(p.open), u) {
				want = 200
			}
			if code != want {
				t.Errorf("%q %s: %d, wanted %d", u, p.path, code, want)
			}
		}
	}
	for _, p := range []string{"/reviews/next", "/reviews/T1/open", "/reviews/T1/finish", "/reviews/T1/notes", "/charts/T1/review", "/tasks", "/files", "/people"} {
		r.want("C1", "POST", a+p, map[string]string{}, 403, "not_allowed")
		r.want("", "POST", a+p, map[string]string{}, 401, "sign_in")
	}
	r.want("REV", "PUT", a+"/settings", map[string]any{}, 403, "not_allowed")
	// Only the director sees people beside each other.
	if v := r.want("REV", "GET", a+"/measures/Safety-01?month=2026-06", nil, 200, ""); v["crew"] != nil {
		t.Error("a reviewer sees the table of crew members")
	}
	if v := r.want("DOC", "GET", a+"/measures/Safety-01?month=2026-06", nil, 200, ""); v["crew"] == nil {
		t.Error("the director does not see it")
	}
	// A crew member sees nothing of a call without a message to its crew.
	r.want("C1", "GET", a+"/mine/T1", nil, 404, "no_chart")
	r.want("REV", "POST", a+"/reviews/T1/notes", map[string]string{"kind": "team", "body": "only for us"}, 200, "")
	r.want("C1", "GET", a+"/mine/T1", nil, 404, "no_chart")
	r.want("REV", "POST", a+"/reviews/T1/notes", map[string]string{"kind": "crew", "body": "for you"}, 200, "")
	v := r.want("C1", "GET", a+"/mine/T1", nil, 200, "")
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "only for us") || strings.Contains(string(b), "Name of REV") || !strings.Contains(string(b), "for you") || !strings.Contains(string(b), "Quality reviewer") {
		t.Errorf("the crew sees %s", b)
	}
	r.want("C3", "GET", a+"/mine/T1", nil, 404, "no_chart")
	r.want("C3", "POST", a+"/mine/T1/reply", map[string]string{"body": "x"}, 404, "no_chart")
	r.want("DOCB", "GET", "/api/agencies/B/reviews/T1", nil, 404, "no_review")
	if r.count(`events WHERE what='looked' AND trip_id='T1'`) != 4 {
		t.Errorf("%d looks are written down", r.count(`events WHERE what='looked' AND trip_id='T1'`))
	}
}

func TestSignIn(t *testing.T) {
	r := start(t)
	for range 5 {
		r.want("", "POST", "/api/sign-in", map[string]string{"agency_id": "A", "user_id": "rev", "pin": "wrong!"}, 401, "wrong")
	}
	r.want("", "POST", "/api/sign-in", map[string]string{"agency_id": "A", "user_id": "rev", "pin": pin}, 429, "wait")
	r.want("", "POST", "/api/sign-in", map[string]string{"agency_id": "A", "user_id": "nobody", "pin": pin}, 401, "wrong")
	r.now = r.now.Add(2 * time.Minute)
	r.signIn("A", "REV")
	v := r.want("DOC", "GET", a+"/people", nil, 200, "")
	var rev map[string]any
	for _, p := range v["people"].([]any) {
		if p.(map[string]any)["user_id"] == "REV" {
			rev = p.(map[string]any)
		}
	}
	in := map[string]any{"user_id": "REV", "name": "R", "role": "reviewer", "crew_id": "", "active": false}
	r.want("DOC", "PUT", a+"/people/"+rev["person_id"].(string), in, 200, "")
	r.want("REV", "GET", a+"/reviews", nil, 401, "sign_in")
	r.want("DOC", "GET", a+"/reviews", nil, 200, "")
	r.now = r.now.Add(13 * time.Hour)
	r.want("DOC", "GET", a+"/reviews", nil, 401, "sign_in")
	r.signIn("A", "DOC")
	var doc string
	r.ok(r.s.DB.QueryRow(context.Background(), `SELECT person_id FROM quality.people WHERE user_id='DOC'`).Scan(&doc))
	r.want("DOC", "PUT", a+"/people/"+doc, map[string]any{"user_id": "DOC", "name": "D", "role": "reviewer"}, 409, "last_director")
	r.want("DOC", "POST", a+"/people", map[string]any{"user_id": "c1", "name": "D", "role": "reviewer", "pin": pin}, 409, "taken")
	r.want("DOC", "POST", a+"/people", map[string]any{"user_id": "N", "name": "D", "role": "crew", "pin": pin}, 400, "no_crew_id")
	r.want("DOC", "POST", a+"/people", map[string]any{"user_id": "N", "name": "D", "role": "reviewer"}, 400, "no_pin")
}

func TestAReviewFromStartToEnd(t *testing.T) {
	r := start(t)
	r.quiet()
	r.arrest("T1", "BAY-101", "BAY-102")
	// REV2 was on the call.
	r.want("REV2", "POST", a+"/reviews/T1/open", nil, 403, "own_call")
	r.want("REV2", "POST", a+"/reviews/next", nil, 404, "none_left")
	r.want("REV2", "POST", a+"/reviews/T1/notes", map[string]string{"kind": "crew", "body": "x"}, 403, "own_call")
	v := r.want("REV", "POST", a+"/reviews/next", nil, 200, "")
	r.same("next", v["trip_id"], "T1")
	w := r.want("REV", "GET", a+"/reviews/T1", nil, 200, "")
	r.same("mine", w["mine"], true)
	r.want("REV", "POST", a+"/reviews/T1/finish", map[string]string{"outcome": "good"}, 400, "not_answered")
	ans := r.answers("yes")
	r.want("REV", "PUT", a+"/reviews/T1/answers", map[string]any{"edits": 0, "answers": ans}, 200, "")
	other := r.want("REV", "PUT", a+"/reviews/T1/answers", map[string]any{"edits": 0, "answers": r.answers("no")}, 409, "changed")
	r.same("nothing is lost", other["answers"].([]any)[0].(map[string]any)["answer"], "yes")
	ans[2].Answer = "no"
	r.want("REV", "PUT", a+"/reviews/T1/answers", map[string]any{"edits": 1, "answers": ans}, 200, "")
	r.want("REV", "POST", a+"/reviews/T1/finish", map[string]string{"outcome": "learn"}, 400, "no_note")
	ans[2].Note = "9 minutes to the first epinephrine"
	r.want("REV", "PUT", a+"/reviews/T1/answers", map[string]any{"edits": 2, "answers": ans}, 200, "")
	r.want("REV", "POST", a+"/reviews/T1/finish", map[string]string{"outcome": "learn"}, 400, "nobody_told")
	r.want("REV", "POST", a+"/reviews/T1/finish", map[string]string{"outcome": "concern"}, 403, "director_only")
	r.want("REV", "POST", a+"/reviews/T1/send-up", map[string]string{"note": " "}, 400, "no_note")
	r.want("REV", "POST", a+"/reviews/T1/send-up", map[string]string{"note": "Please look at the time"}, 200, "")
	r.want("REV", "POST", a+"/reviews/T1/open", nil, 403, "director_only")
	v = r.want("DOC", "POST", a+"/reviews/next", nil, 200, "")
	r.same("the director gets it first", v["trip_id"], "T1")
	r.want("DOC", "POST", a+"/reviews/T1/put-back", nil, 200, "")
	r.same("it stays with the director", r.count(`reviews WHERE status='director'`), 1)
	r.want("DOC", "POST", a+"/reviews/T1/open", nil, 200, "")
	r.want("DOC", "POST", a+"/reviews/T1/notes", map[string]string{"kind": "crew", "body": "Epinephrine earlier next time"}, 200, "")
	r.want("DOC", "POST", a+"/tasks", map[string]string{"trip_id": "T1", "crew_id": "BAY-101", "what": "Go through the arrest steps", "due": "2026-06-20"}, 200, "")
	r.want("DOC", "POST", a+"/reviews/T1/finish", map[string]string{"outcome": "concern"}, 200, "")
	r.want("REV", "POST", a+"/reviews/T1/open", nil, 403, "done")

	m := r.want("C1", "GET", a+"/mine", nil, 200, "")
	l := m["letters"].([]any)[0].(map[string]any)
	r.same("new", l["new"], true)
	r.same("the crew has the task", len(m["tasks"].([]any)), 1)
	r.want("C1", "GET", a+"/mine/T1", nil, 200, "")
	r.want("C1", "POST", a+"/mine/T1/reply", map[string]string{"body": "The line failed twice"}, 200, "")
	m = r.want("C1", "GET", a+"/mine", nil, 200, "")
	r.same("no longer new", m["letters"].([]any)[0].(map[string]any)["new"], false)
	q := r.want("DOC", "GET", a+"/reviews?status=news", nil, 200, "")
	r.same("the answer shows", len(q["reviews"].([]any)), 1)
	r.want("DOC", "GET", a+"/reviews/T1", nil, 200, "")
	q = r.want("DOC", "GET", a+"/reviews?status=news", nil, 200, "")
	r.same("and is seen", len(q["reviews"].([]any)), 0)

	rep := r.want("DOC", "GET", a+"/report?month=2026-06", nil, 200, "")
	rv := rep["reviews"].(map[string]any)
	r.same("report", fmt.Sprint(rv["made"], rv["done"], rv["outcomes"], rv["letters"], rep["open_tasks"]), "1 1 map[concern:1] 1 1")
	r.now = r.now.AddDate(0, 0, 10)
	r.signIn("A", "DOC")
	tk := r.want("DOC", "GET", a+"/tasks", nil, 200, "")["tasks"].([]any)[0].(map[string]any)
	r.same("late", tk["late"], true)
	r.want("DOC", "POST", a+"/tasks/"+tk["task_id"].(string)+"/done", map[string]string{"note": "Done together"}, 200, "")
	r.want("DOC", "POST", a+"/tasks/"+tk["task_id"].(string)+"/done", map[string]string{"note": "again"}, 409, "already")
}

func TestTheChartChanges(t *testing.T) {
	r := start(t)
	r.quiet()
	f := plainCall("T1", june, "BAY-101")
	if got := r.take(f); got.New != 1 || got.Reviews != 0 {
		t.Fatalf("a plain call: %+v", got)
	}
	if got := r.take(f); got.Same != 1 {
		t.Fatalf("the same again: %+v", got)
	}
	f.Arrest = "3001005"
	if got := r.take(f); got.Changed != 1 || got.Reviews != 1 {
		t.Fatalf("now an arrest: %+v", got)
	}
	r.want("REV", "POST", a+"/reviews/T1/open", nil, 200, "")
	f.Meds = []measure.Med{{At: f.Start.Add(12 * time.Minute), Code: "317361", Route: "9927023", Dose: f64(1), Units: "3706021", By: "BAY-101"}}
	r.take(f)
	w := r.want("REV", "GET", a+"/reviews/T1", nil, 200, "")
	c := fmt.Sprint(w["changes"])
	if w["changed"] != true || !strings.Contains(c, "Epinephrine") {
		t.Errorf("the change is not shown: %s", c)
	}
	r.same("every version is kept", r.count(`files`), 3)
	if _, err := r.s.DB.Exec(context.Background(), `DELETE FROM quality.files`); err == nil {
		t.Error("a kept version could be deleted")
	}
	for _, q := range []string{`UPDATE quality.events SET what='x'`, `TRUNCATE quality.events`, `UPDATE quality.notes SET body='x'`} {
		if _, err := r.s.DB.Exec(context.Background(), q); err == nil && !strings.Contains(q, "notes") {
			t.Errorf("%s worked", q)
		}
	}
}

func TestChanceIsFairAndTheSameEachTime(t *testing.T) {
	r := start(t)
	set := Usual()
	set.Random, set.Least = 10, 0
	n := 0
	for i := range 20000 {
		p, _ := choose(set, "S-1", fmt.Sprint("trip", i), nil, nil)
		q, _ := choose(set, "S-1", fmt.Sprint("trip", i), nil, nil)
		if len(p) != len(q) {
			t.Fatal("two draws differ")
		}
		n += len(p)
	}
	if n < 1850 || n > 2150 {
		t.Errorf("%d of 20000 at 10 percent", n)
	}
	// The monthly number: 40 plain calls, two each, in May.
	set.Random, set.Least = 0, 3
	r.want("DOC", "PUT", a+"/settings", map[string]any{"version": 0, "settings": set}, 200, "")
	crew := []string{"BAY-101", "BAY-102", "BAY-103", "BAY-104", "BAY-105"}
	for i := range 40 {
		r.take(plainCall(fmt.Sprint("M", i), time.Date(2026, 5, 1+i%28, 0, 0, 0, 0, time.UTC), crew[i%5], crew[(i+1+i/5%4)%5]))
	}
	r.take(plainCall("ALONE", time.Date(2026, 5, 3, 0, 0, 0, 0, time.UTC), "BAY-199"))
	r.ok(r.s.Work(context.Background()))
	for _, c := range append(crew, "BAY-199") {
		n := r.count(`reviews JOIN quality.charts c USING (agency_id, trip_id) WHERE c.crew @> ARRAY[$1]`, c)
		if c == "BAY-199" && n != 1 || c != "BAY-199" && n < 3 {
			t.Errorf("%s has %d reviews", c, n)
		}
	}
	before := r.count(`reviews`)
	if before > 15 {
		t.Errorf("%d reviews, more than needed", before)
	}
	r.ok(r.s.Work(context.Background()))
	r.same("a second time adds none", r.count(`reviews`), before)
}

func TestTwoPeopleTakeCharts(t *testing.T) {
	r := start(t)
	r.quiet()
	for i := range 30 {
		r.arrest(fmt.Sprint("T", i), "BAY-101")
	}
	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	for _, u := range []string{"REV", "REV2", "DOC"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				code, v := r.call(u, "POST", a+"/reviews/next", nil)
				if code != 200 {
					return
				}
				mu.Lock()
				got[v["trip_id"].(string)]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	r.same("each is given once", len(got), 30)
	for trip, n := range got {
		if n != 1 {
			t.Errorf("%s was given %d times", trip, n)
		}
	}
	r.want("DOC", "POST", a+"/reviews/T0/open", nil, 200, "") // the director may take over
	who := "REV"
	r.want(who, "PUT", a+"/reviews/T0/answers", map[string]any{"edits": 0, "answers": []Answer{}}, 409, "taken")
}

// The report has to say the same as counting the charts by hand.
func TestTheReportAddsUp(t *testing.T) {
	r := start(t)
	rnd := rand.New(rand.NewPCG(9, 9))
	type key struct{ id, month string }
	met, of := map[key]int{}, map[key]int{}
	crewOf := map[string][2]int{}
	charts := map[string]int{}
	for i := range 700 {
		f, x := sample.Wild(rnd, i)
		f.Start = time.Date(2026, 6, 14, 12, 0, 0, 0, time.UTC).AddDate(0, 0, -rnd.IntN(420))
		shift := f.Start.Sub(f.Times["eTimes.03"])
		f.Times["eTimes.03"] = f.Start
		for i := range f.Vitals {
			f.Vitals[i].At = f.Vitals[i].At.Add(shift)
		}
		for i := range f.Procs {
			f.Procs[i].At = f.Procs[i].At.Add(shift)
		}
		for i := range f.Airways {
			f.Airways[i].At = f.Airways[i].At.Add(shift)
		}
		for i := range f.Meds {
			f.Meds[i].At = f.Meds[i].At.Add(shift)
		}
		f.Crew = []string{fmt.Sprint("BAY-10", rnd.IntN(4))}
		b, wrong, err := sample.File(f, x)
		if err != nil || len(wrong) > 0 {
			t.Fatal(err, wrong)
		}
		_, err = r.s.Take(context.Background(), "A", "", b)
		r.ok(err)
		m := f.Start.Format("2006-01")
		charts[m]++
		top, _ := nemsis.Read(bytes.NewReader(b))
		for _, x := range measure.Look(measure.Read(top)[0]) {
			of[key{x.ID, m}]++
			if x.Met {
				met[key{x.ID, m}]++
			}
			if x.ID == "Safety-01" && m > "2025-06" {
				c := crewOf[f.Crew[0]]
				c[1]++
				if x.Met {
					c[0]++
				}
				crewOf[f.Crew[0]] = c
			}
		}
	}
	rep, err := r.s.Report(context.Background(), "A", "2026-06")
	r.ok(err)
	seen := 0
	for i, m := range rep.Months {
		r.same("charts in "+m, rep.Charts[i], charts[m])
		for _, l := range rep.Lines {
			k := key{l.ID, m}
			seen += l.Months[i].Of
			if l.Months[i].Met != met[k] || l.Months[i].Of != of[k] {
				t.Errorf("%s in %s: %v, by hand %d of %d", l.ID, m, l.Months[i], met[k], of[k])
			}
		}
	}
	if seen < 1000 {
		t.Errorf("only %d results were compared", seen)
	}
	c, err := r.s.byCrew(context.Background(), "A", "Safety-01", "2025-07-01", "2026-07-01")
	r.ok(err)
	for _, x := range c {
		r.same("Safety-01 of "+x.CrewID, [2]int{x.Met, x.Of}, crewOf[x.CrewID])
	}
	if n := bytes.Count(rep.CSV(), []byte("\n")); n != 1+21*13 {
		t.Errorf("the table has %d lines", n)
	}
}

func TestOddRequests(t *testing.T) {
	r := start(t)
	r.quiet()
	r.arrest("T1", "BAY-101")
	r.want("REV", "POST", a+"/reviews/T1/open", nil, 200, "")
	r.want("REV", "POST", a+"/files", []byte("<html/>"), 400, "wrong_file")
	r.want("REV", "POST", a+"/files", []byte("not xml"), 400, "")
	r.want("REV", "POST", a+"/files", []byte{0, 1, 2, 255}, 400, "")
	r.want("REV", "GET", a+"/report?month=soon", nil, 400, "bad_month")
	r.want("REV", "GET", a+"/measures/Nothing?month=2026-06", nil, 404, "no_measure")
	r.want("REV", "GET", a+"/reviews?status=x'--", nil, 400, "bad_status")
	r.want("REV", "GET", a+"/reviews?q=%25%27%22&reason=%22%5D&from=-5", nil, 200, "")
	r.want("REV", "GET", a+"/reviews?q=%ff%00", nil, 400, "bad_letters")
	r.want("REV", "POST", a+"/reviews/T1/notes", []byte(`{"kind":"team","body":"zero \u0000 byte \ud800 half"}`), 200, "")
	r.want("REV", "POST", a+"/reviews/T1/notes", map[string]string{"kind": "answer", "body": "x"}, 400, "bad_kind")
	r.want("REV", "PUT", a+"/reviews/T1/answers", map[string]any{"edits": 0, "answers": []Answer{{ID: "x", Answer: "maybe"}}}, 400, "bad_answer")
	r.want("REV", "PUT", a+"/reviews/T1/answers", []byte(`{"edits":0,"extra":1}`), 400, "bad_request")
	r.want("REV", "POST", a+"/tasks", map[string]string{"what": "x", "due": "tomorrow"}, 400, "bad_date")
	r.want("REV", "POST", a+"/tasks", map[string]string{"what": "x", "due": "2026-07-01", "trip_id": "NONE"}, 404, "no_chart")
	r.want("REV", "POST", a+"/charts/T1/review", map[string]string{"why": "again"}, 409, "already")
	set := Usual()
	set.Rules["nothing"] = Rule{true, 5, false}
	r.want("DOC", "PUT", a+"/settings", map[string]any{"version": 1, "settings": set}, 400, "bad_reason")
	r.want("DOC", "PUT", a+"/settings", map[string]any{"version": 0, "settings": Usual()}, 409, "changed")
	r.want("REV", "GET", a+"/reviews/"+strings.Repeat("x", 3000), nil, 404, "")
	r.want("REV", "GET", "/api/agencies/Z/reviews", nil, 403, "not_allowed")
	q, _ := http.NewRequest("POST", r.web.URL+a+"/reviews/next", strings.NewReader("{}"))
	q.Header.Set("Origin", "https://other.example")
	res, err := r.who["REV"].Do(q)
	r.ok(err)
	res.Body.Close()
	r.same("another web page", res.StatusCode, 403)
}
