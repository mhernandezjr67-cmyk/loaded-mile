package server_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/hiring/sample"
	"loadedmile/hiring/server"
	"loadedmile/state/pass"
)

type j = map[string]any

type rig struct {
	*testing.T
	s   *server.Server
	web *httptest.Server
	now time.Time
}

func empty(t *testing.T) *server.Server {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(t.Context(), `DROP SCHEMA IF EXISTS hiring CASCADE`); err != nil {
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

// start is an agency on Friday, 19 June 2026, at noon.
func start(t *testing.T) *rig {
	r := &rig{T: t, s: empty(t), now: time.Date(2026, 6, 19, 17, 0, 0, 0, time.UTC)}
	r.s.Now = func() time.Time { return r.now }
	r.ok(r.s.AddAgency(t.Context(), "A", "Agency A", ""))
	r.ok(r.s.AddAgency(t.Context(), "B", "Agency B", "America/Denver"))
	r.web = httptest.NewServer(r.s.Handler())
	t.Cleanup(r.web.Close)
	return r
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) want(method, path string, in any, status int, word string) j {
	r.Helper()
	b, _ := json.Marshal(in)
	if in == nil {
		b = nil
	}
	q, _ := http.NewRequest(method, r.web.URL+"/api/agencies/A"+path, bytes.NewReader(b))
	res, err := http.DefaultClient.Do(q)
	r.ok(err)
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != status || !strings.Contains(string(out), word) {
		r.Fatalf("%s %s: %d %.600s, wanted %d with %q", method, path, res.StatusCode, out, status, word)
	}
	v := j{}
	json.Unmarshal(out, &v) //nolint:errcheck // a file is not JSON
	return v
}

func (r *rig) add(name string, facts, form j) string {
	r.Helper()
	if facts["job"] == nil {
		facts["job"] = "emt"
	}
	return r.want("POST", "/people", j{"name": name, "facts": facts, "form": form}, 200, "")["person_id"].(string)
}

func (r *rig) look(id string) j {
	r.Helper()
	return r.want("GET", "/people/"+id, nil, 200, "")["person"].(j)
}

func (r *rig) change(id string, facts, form j, status int, word string) {
	r.Helper()
	p := r.look(id)
	for part, more := range map[string]j{"facts": facts, "form": form} {
		for k, v := range more {
			p[part].(j)[k] = v
		}
	}
	r.want("PUT", "/people/"+id, j{"version": p["version"], "name": p["name"], "opening_id": p["opening_id"], "facts": p["facts"], "form": p["form"]}, status, word)
}

func open(p j) (out []string) {
	for _, s := range p["steps"].([]any) {
		if s.(j)["done_on"] == "" {
			out = append(out, s.(j)["step"].(string))
		}
	}
	return out
}

// The rig's clock stands on Friday, June 19 or later; day counts from its today.
func (r *rig) day(n int) string { return r.now.In(r.s.Zone).AddDate(0, 0, n).Format(time.DateOnly) }

func TestFromAnApplicationToTheLastDay(t *testing.T) {
	r := start(t)
	opening := r.want("POST", "/openings", j{"title": "EMTs", "job": "emt", "wanted": 2}, 200, "")["opening_id"]
	id := r.add("Pat Example", j{}, j{"phone": "555-0101"})
	p := r.look(id)
	if p["stage"] != "applied" || fmt.Sprint(open(p)) != "[answer]" || p["facts"].(j)["applied_on"] != r.day(0) {
		t.Fatal(p)
	}
	r.want("PUT", "/people/"+id, j{"version": 0, "name": "Pat Example", "opening_id": "NO", "facts": p["facts"], "form": p["form"]}, 404, "no such opening")
	r.want("PUT", "/people/"+id, j{"version": 0, "name": "Pat Example", "opening_id": opening, "facts": p["facts"], "form": p["form"]}, 200, "")
	r.want("PUT", "/people/"+id, j{"version": 0, "name": "Pat", "facts": p["facts"], "form": p["form"]}, 409, "Somebody else")
	r.change(id, j{"offered_on": r.day(0), "start_on": r.day(3)}, nil, 200, "")
	if p = r.look(id); p["stage"] != "starting" || len(p["wrong"].([]any)) != 0 || slices.Contains(open(p), "answer") {
		t.Fatal(p)
	}
	r.now = r.now.AddDate(0, 0, 3)
	p = r.look(id)
	if p["stage"] != "here" || !strings.Contains(fmt.Sprint(p["wrong"]), "exclusion list") {
		t.Fatal(p["wrong"])
	}
	for _, s := range p["steps"].([]any) {
		if s.(j)["stops"] == true {
			r.want("POST", "/people/"+id+"/steps/"+s.(j)["step"].(string), j{"needed": true}, 200, "")
		}
	}
	if p = r.look(id); len(p["wrong"].([]any)) != 0 {
		t.Fatal(p["wrong"])
	}
	r.want("POST", "/people/"+id+"/steps/w4", j{"needed": false}, 400, "Say why")
	r.want("POST", "/people/"+id+"/steps/w4", j{"needed": true, "done_on": r.day(1)}, 400, "still to come")
	r.want("POST", "/people/"+id+"/steps/nothing", j{"needed": true}, 404, "no_step")
	r.want("POST", "/people/"+id+"/steps/mask/undo", nil, 200, "")
	r.want("POST", "/people/"+id+"/steps/mask/undo", nil, 404, "")
	r.want("POST", "/people/"+id+"/notes", j{"words": " "}, 400, "empty")
	r.want("POST", "/people/"+id+"/notes", j{"words": "A secret note"}, 200, "")
	r.change(id, j{"left_on": r.day(10)}, nil, 400, "let go")
	r.change(id, j{"left_on": r.day(10), "left_how": "quit"}, nil, 200, "")
	if p = r.look(id); p["stage"] != "here" || !slices.Contains(open(p), "last_pay") || p["keep_until"] == "" {
		t.Fatal(p)
	}
	r.want("POST", "/people/"+id+"/erase", nil, 409, "have to be kept until")
	r.now = r.now.AddDate(3, 0, 1)
	b := []byte("%PDF-1.4 made up")
	res, err := http.Post(r.web.URL+"/api/agencies/A/people/"+id+"/files?name=x", "application/octet-stream", bytes.NewReader(b))
	r.ok(err)
	res.Body.Close()
	r.want("POST", "/people/"+id+"/erase", nil, 200, "")
	r.want("POST", "/people/"+id+"/erase", nil, 409, "erased already")
	r.want("POST", "/people/"+id+"/notes", j{"words": "x"}, 409, "erased")
	all := r.want("GET", "/people/"+id, nil, 200, "")
	if s := fmt.Sprint(all); strings.Contains(s, "Pat") || strings.Contains(s, "secret") || strings.Contains(s, "555") || len(all["files"].([]any)) != 0 {
		t.Error("something is left", s)
	}
	var n int
	r.ok(r.s.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM hiring.files)+(SELECT count(*) FROM hiring.notes)+(SELECT count(*) FROM hiring.versions)+(SELECT count(*) FROM hiring.events WHERE detail LIKE '%Pat%')`).Scan(&n))
	if n != 0 {
		t.Error(n, "rows are left")
	}
	id = r.add("Sam Example", j{}, j{})
	r.change(id, j{"talked_on": r.day(0)}, nil, 200, "")
	for _, q := range []string{`UPDATE hiring.versions SET by_whom='x'`, `DELETE FROM hiring.versions`, `DELETE FROM hiring.events`, `DELETE FROM hiring.people`, `TRUNCATE hiring.events`} {
		if _, err := r.s.DB.Exec(t.Context(), q); err == nil {
			t.Error("it ran:", q)
		}
	}
}

func TestWhatIsRefused(t *testing.T) {
	r := start(t)
	for _, x := range []struct {
		facts j
		word  string
	}{
		{j{"job": "king"}, "Choose the job"}, {j{"job": "emt", "applied_on": r.day(1)}, "to come"}, {j{"job": "emt", "applied_on": "soon"}, "2026-12-31"}, {j{"job": "emt", "start_on": r.day(-1)}, "after the application"},
		{j{"job": "emt", "end": "not_hired"}, "on which day"}, {j{"job": "emt", "end": "vanished", "ended_on": r.day(0)}, "not in the list"}, {j{"job": "emt", "left_on": r.day(0), "left_how": "quit"}, "never began"},
		{j{"job": "emt", "applied_on": r.day(-9), "start_on": r.day(-5), "end": "declined", "ended_on": r.day(0)}, "They began"}, {j{"job": "emt", "start_on": r.day(5), "left_on": r.day(2), "left_how": "quit"}, "after the first"},
		{j{"job": "emt", "start_on": r.day(0), "left_on": r.day(9), "left_how": "quit", "next_payday": r.day(3)}, "payday"},
	} {
		r.want("POST", "/people", j{"name": "X", "facts": x.facts, "form": j{}}, 400, x.word)
	}
	r.want("POST", "/people", j{"name": " ", "facts": j{"job": "emt"}, "form": j{}}, 400, "needs a name")
	r.want("GET", "/people/NO", nil, 404, "no_person")
	r.want("POST", "/openings", j{"title": "", "job": "emt", "wanted": 1}, 400, "bad_opening")
	r.want("POST", "/openings", j{"opening_id": "NO", "title": "x", "job": "emt", "wanted": 1}, 404, "no_opening")
	v := r.want("GET", "/settings", nil, 200, "")
	set := v["settings"].(j)
	set["own"] = []j{{"title": "Uniform", "part": "elsewhere", "days": 1}}
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 400, "bad_step")
	set["own"] = []j{{"title": "Uniform", "part": "first", "days": 1}}
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 200, "")
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 409, "changed")
	p := r.look(r.add("Y", j{"offered_on": r.day(0), "start_on": r.day(1)}, j{}))
	if s := strings.Join(open(p), " "); !strings.Contains(s, "own:OWN-") {
		t.Error(s)
	}
}

func TestDispatch(t *testing.T) {
	r := start(t)
	down := false
	shift := func(id string, n int, status, who string) string {
		return fmt.Sprintf(`{"shift_id":%q,"service_date":%q,"start_at":"2026-06-01T12:00:00Z","vehicle_name":"M1","status":%q,"crew":[%q]}`, id, r.day(n), status, who)
	}
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case down:
			w.WriteHeader(503)
		case q.URL.Path == "/api/agencies":
			io.WriteString(w, `{"agencies":[{"agency_id":"A","name":"Agency A","timezone":"America/Chicago"}]}`)
		case strings.HasSuffix(q.URL.Path, "/staff"):
			io.WriteString(w, `{"staff":[{"staff_id":"E1","name":"Gone","role":"crew"},{"staff_id":"E2","name":"Early","role":"crew"}]}`)
		default:
			io.WriteString(w, `{"shifts":[`+shift("S1", 4, "ready", "E1")+`,`+shift("S2", 6, "ready", "E1")+`,`+shift("S3", 8, "dropped", "E1")+`,`+shift("S4", 2, "ready", "E2")+`,`+shift("S5", 9, "ready", "E2")+`]}`)
		}
	}))
	defer d.Close()
	gone := r.add("Gone", j{"applied_on": r.day(-90), "start_on": r.day(-60), "left_on": r.day(5), "left_how": "quit"}, j{"staff_id": "E1"})
	early := r.add("Early", j{"applied_on": r.day(-9), "offered_on": r.day(-1), "start_on": r.day(7)}, j{"staff_id": "E2"})
	never := r.add("Never", j{"applied_on": r.day(-9), "end": "declined", "ended_on": r.day(0)}, j{"staff_id": "E2"})
	if w := fmt.Sprint(r.look(gone)["wrong"]); strings.Contains(w, "Dispatch") {
		t.Fatal("dispatch never said anything", w)
	}
	r.s.Dispatch = &server.Part{Name: "Dispatch", URL: d.URL}
	r.ok(r.s.Work(t.Context(), true))
	for id, want := range map[string]string{gone: "on a shift after the last day, from " + r.day(6), early: "on a shift before the first day, from " + r.day(2), never: "on shifts after the last day, from " + r.day(2)} {
		if w := fmt.Sprint(r.look(id)["wrong"]); !strings.Contains(w, want) {
			t.Errorf("%s: want %s", w, want)
		}
	}
	r.now = r.now.AddDate(0, 0, 6)
	if w := fmt.Sprint(r.look(gone)["wrong"]); !strings.Contains(w, "still lists them") {
		t.Error(w)
	}
	down = true
	if r.s.Work(t.Context(), false) == nil || !strings.Contains(fmt.Sprint(r.want("GET", "/people", nil, 200, "")["trouble"]), "503") {
		t.Fatal("a silence went unseen")
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	id := r.add("Secret Person", j{}, j{})
	pub, key, err := ed25519.GenerateKey(nil)
	r.ok(err)
	file := filepath.Join(t.TempDir(), "keys")
	r.ok(os.WriteFile(file, []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	r.s.Gated = true
	web := httptest.NewServer(r.s.Handler())
	defer web.Close()
	call := func(user string, may []string, method, path, body string, want int) string {
		t.Helper()
		q, _ := http.NewRequest(method, web.URL+path, strings.NewReader(body))
		if may != nil {
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "hiring", UserID: user, Name: user, May: map[string][]string{"A": may}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
		}
		res, err := http.DefaultClient.Do(q)
		r.ok(err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Errorf("%s %s %s: %d, wanted %d: %s", user, method, path, res.StatusCode, want, b)
		}
		return string(b)
	}
	const a = "/api/agencies/A"
	boss := []string{"people.manage"}
	gets := []string{"/people", "/people/" + id, "/due", "/numbers?from=2026-01-01&to=2026-12-31", "/settings", "/events", "/files/F"}
	for _, p := range gets {
		want := 200
		if p == "/files/F" {
			want = 404
		}
		call("", nil, "GET", a+p, "", 401)
		if b := call("E1", []string{"dispatch.look", "dispatch.work"}, "GET", a+p, "", 403); strings.Contains(b, "Secret") {
			t.Error(p, "tells it")
		}
		call("HR", boss, "GET", a+p, "", want)
		call("HR", boss, "GET", "/api/agencies/B"+p, "", 403)
	}
	call("E1", []string{"dispatch.work"}, "POST", a+"/people", `{"name":"x","facts":{"job":"emt"},"form":{}}`, 403)
	call("HR", boss, "POST", a+"/people", `{"name":"x","facts":{"job":"emt"},"form":{}}`, 200)
	for _, p := range []string{"/notes", "/erase", "/steps/answer", "/steps/answer/undo"} {
		call("E1", []string{"dispatch.work"}, "POST", a+"/people/"+id+p, `{}`, 403)
	}
	if _, err := r.s.DB.Exec(t.Context(), `INSERT INTO hiring.agencies (agency_id, name, settings) VALUES ('Z','Z','{}') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	// Somebody of one agency cannot reach a person of another by the ID.
	r.want("GET", "/people/"+id, nil, 200, "")
	res, err := http.Get(r.web.URL + "/api/agencies/Z/people/" + id)
	r.ok(err)
	if res.Body.Close(); res.StatusCode == 200 {
		t.Error("another agency's person")
	}
}

// Two years at a made-up agency, and a second way to count them: plain SQL.
func TestTheSampleAndSQLAgree(t *testing.T) {
	s := empty(t)
	now := time.Date(2026, 10, 14, 15, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	c, err := sample.Fill(t.Context(), s, 3)
	if err != nil || c.People < 40 || c.Here < 5 {
		t.Fatal(c, err)
	}
	n, err := s.Numbers(t.Context(), sample.Agency, "2025-01-15", "2026-09-20")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(n)
	var v struct {
		Jobs []struct {
			Key                                     string
			Applied, Offered, Began, Declined, Left int
		}
		Began, A_year_ago, Stayed_a_year         int
		Middle_days_to_begin, Middle_days_stayed int
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	got := map[string][5]int{}
	for _, x := range v.Jobs {
		got[x.Key] = [5]int{x.Applied, x.Offered, x.Began, x.Declined, x.Left}
	}
	const cte = `WITH p AS (SELECT facts->>'job' AS job, nullif(facts->>'applied_on','')::date AS applied, facts->>'offered_on'<>'' OR facts->>'start_on'<>'' AS offered, facts->>'end' AS ending, nullif(facts->>'start_on','')::date AS began, nullif(facts->>'left_on','')::date AS gone FROM hiring.people), d AS (SELECT DATE '2025-01-15' AS a, DATE '2026-09-20' AS z, DATE '2026-10-14' AS t) `
	rows, err := s.DB.Query(t.Context(), cte+`SELECT job, count(*) FILTER (WHERE applied BETWEEN a AND z), count(*) FILTER (WHERE applied BETWEEN a AND z AND offered), count(*) FILTER (WHERE began BETWEEN a AND z AND began<=t), count(*) FILTER (WHERE applied BETWEEN a AND z AND ending='declined'), count(*) FILTER (WHERE gone BETWEEN a AND z AND gone<t) FROM p, d GROUP BY job`)
	if err != nil {
		t.Fatal(err)
	}
	var job string
	var x [5]int
	seen := 0
	if _, err := pgx.ForEachRow(rows, []any{&job, &x[0], &x[1], &x[2], &x[3], &x[4]}, func() error {
		if seen++; got[job] != x {
			t.Errorf("%s: %v, SQL says %v", job, got[job], x)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var w [5]int
	if err := s.DB.QueryRow(t.Context(), cte+`SELECT count(*), count(*) FILTER (WHERE t-began>=365), count(*) FILTER (WHERE t-began>=365 AND coalesce(gone,t)-began>=365), (array_agg(began-applied ORDER BY began-applied))[count(*)/2+1], (SELECT (array_agg(gone-began ORDER BY gone-began))[count(*)/2+1] FROM p, d WHERE began BETWEEN a AND z AND gone<t) FROM p, d WHERE began BETWEEN a AND z AND began<=t`).Scan(&w[0], &w[1], &w[2], &w[3], &w[4]); err != nil {
		t.Fatal(err)
	}
	if g := [5]int{v.Began, v.A_year_ago, v.Stayed_a_year, v.Middle_days_to_begin, v.Middle_days_stayed}; g != w || seen < 5 || w[1] < 5 {
		t.Errorf("%v, SQL says %v", g, w)
	}
}
