package server_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/safety/law"
	"loadedmile/safety/sample"
	"loadedmile/safety/server"
	"loadedmile/state/pass"
)

type j = map[string]any

type rig struct {
	*testing.T
	s   *server.Server
	web *httptest.Server
	now time.Time
}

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
	if _, err := db.Exec(t.Context(), `DROP SCHEMA IF EXISTS safety CASCADE`); err != nil {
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

// start is an agency on Friday, 19 June 2026, at noon, with an EMT, a paramedic and a driver.
func start(t *testing.T) *rig {
	r := &rig{T: t, s: open(t), now: time.Date(2026, 6, 19, 17, 0, 0, 0, time.UTC)}
	r.s.Now = func() time.Time { return r.now }
	r.ok(r.s.AddAgency(t.Context(), "A", "Agency A", ""))
	r.ok(r.s.AddAgency(t.Context(), "B", "Agency B", "America/Denver"))
	r.web = httptest.NewServer(r.s.Handler())
	t.Cleanup(r.web.Close)
	for id, l := range map[string]string{"E1": "EMT", "P1": "PARAMEDIC", "D1": "DRIVER"} {
		r.want("POST", "/people", j{"staff_id": id, "name": "Name " + id, "job": l}, 200, "")
	}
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

func (r *rig) report(facts, form j) (string, []any) {
	r.Helper()
	if form["happened"] == nil {
		form["happened"] = "Something happened"
	}
	if facts["at"] == nil {
		facts["at"] = r.now.Add(-time.Hour)
	}
	v := r.want("POST", "/reports", j{"staff_id": "E1", "facts": facts, "form": form}, 200, "")
	return v["case_id"].(string), v["now"].([]any)
}

func (r *rig) look(id string) j {
	r.Helper()
	return r.want("GET", "/cases/"+id, nil, 200, "")["case"].(j)
}

// change saves a case with some facts changed.
func (r *rig) change(id string, facts j, status int, word string) {
	r.Helper()
	c := r.look(id)
	f := c["facts"].(j)
	for k, v := range facts {
		f[k] = v
	}
	r.want("PUT", "/cases/"+id, j{"staff_id": c["staff_id"], "version": c["version"], "facts": f, "form": c["form"]}, status, word)
}

func steps(c j) (out []string) {
	for _, s := range c["steps"].([]any) {
		out = append(out, s.(j)["step"].(string))
	}
	return out
}

func TestANeedle(t *testing.T) {
	r := start(t)
	id, now := r.report(j{"kind": "sharps", "blood": true, "work": "yes"}, j{"object": "IV needle"})
	if len(now) != 3 || !strings.Contains(fmt.Sprint(now[0]), "doctor") {
		t.Fatal(now)
	}
	c := r.look(id)
	if c["number"] != 1.0 || c["decision"].(j)["record"] != "yes" || c["decision"].(j)["private"] != true || !slices.Equal(steps(c), []string{"doctor", "patient", "officer", "log"}) {
		t.Fatal(c)
	}
	// The first page: the doctor comes first.
	d := r.want("GET", "/today", nil, 200, "")
	if x := d["due"].([]any)[0].(j); x["step"] != "doctor" || x["name"] != "Name E1" {
		t.Fatal(x)
	}
	r.want("POST", "/cases/"+id+"/close", nil, 409, "Get them to a doctor")
	r.want("POST", "/steps/"+id+"/doctor", j{"done_at": r.now.Add(time.Hour), "needed": true}, 400, "still to come")
	r.want("POST", "/steps/"+id+"/nonsense", j{"needed": true}, 404, "no_step")
	r.want("POST", "/steps/"+id+"/patient", j{"needed": false}, 400, "no_why")
	r.want("POST", "/steps/"+id+"/patient", j{"needed": false, "note": "Nobody knows whose it was"}, 200, "")
	r.want("POST", "/steps/"+id+"/doctor", j{"needed": true}, 200, "")
	r.change(id, j{"seen_on": "2026-06-19"}, 200, "")
	if s := steps(r.look(id)); !slices.Contains(s, "opinion") {
		t.Fatal(s)
	}
	for _, s := range []string{"officer", "log", "opinion"} {
		r.want("POST", "/steps/"+id+"/"+s, j{"needed": true}, 200, "")
	}
	r.want("POST", "/cases/"+id+"/close", nil, 200, "")
	r.want("POST", "/steps/"+id+"/log/undo", nil, 200, "")
	r.want("POST", "/steps/"+id+"/log/undo", nil, 404, "")
	r.want("POST", "/cases/"+id+"/reopen", nil, 200, "")
	// The log does not say whose needle it was, and neither does the table.
	if l := r.want("GET", "/log/2026", nil, 200, "Privacy case")["rows"].([]any)[0].(j); l["name"] != "Privacy case" {
		t.Fatal(l)
	}
	res, err := http.Get(r.web.URL + "/api/agencies/A/log/2026?as=csv")
	r.ok(err)
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if strings.Contains(string(b), "Name E1") || !strings.Contains(string(b), "Privacy case") {
		t.Fatal(string(b))
	}
}

func TestALineOnTheLog(t *testing.T) {
	r := start(t)
	// First aid only: not on the log. Then a doctor treats it, and days are lost.
	id, now := r.report(j{"kind": "injury", "care": "first_aid", "work": "yes", "new_case": "yes"}, j{"harm": "=1+1", "where": "Station"})
	if c := r.look(id); len(now) != 0 || c["number"] != nil || len(c["steps"].([]any)) != 0 {
		t.Fatal(c)
	}
	r.change(id, j{"care": "medical"}, 200, "")
	r.now = r.now.AddDate(0, 0, 10)
	r.change(id, j{"absences": []j{{"kind": "away", "from_date": "2026-06-20", "to_date": "2026-06-23"}, {"kind": "limited", "from_date": "2026-06-24", "to_date": ""}}}, 200, "")
	c := r.look(id)
	d := c["decision"].(j)
	if c["number"] != 1.0 || d["column"] != "away" || d["days_away"] != 4.0 || d["days_limited"] != 6.0 {
		t.Fatal(c)
	}
	for _, s := range []string{"log", "insurer"} {
		r.want("POST", "/steps/"+id+"/"+s, j{"needed": true}, 200, "")
	}
	r.want("POST", "/cases/"+id+"/close", nil, 409, "still_off")
	// The days go on by themselves, also when nobody opens the case.
	r.now = r.now.AddDate(0, 0, 5)
	if n := r.look(id)["decision"].(j)["days_limited"]; n != 11.0 {
		t.Fatal(n)
	}
	// A second case gets the next number. The first turns out not to come from work: its line
	// is crossed out, counts no more, and nobody gets its number.
	two, _ := r.report(j{"kind": "injury", "care": "medical", "work": "yes", "new_case": "yes"}, j{})
	r.change(id, j{"work": "no"}, 200, "")
	three, _ := r.report(j{"kind": "injury", "care": "medical", "work": "yes", "new_case": "yes"}, j{})
	if r.look(two)["number"] != 2.0 || r.look(three)["number"] != 3.0 {
		t.Fatal("wrong numbers")
	}
	l := r.want("GET", "/log/2026", nil, 200, "")
	if l["rows"].([]any)[0].(j)["struck"] != true || l["totals"].(j)["other"] != 2.0 || l["totals"].(j)["away"] != 0.0 {
		t.Fatal(l)
	}
	r.change(two, j{"at": "2025-06-01T12:00:00Z"}, 409, "log of 2026")
	// What was said before is kept, and cannot be changed in the database either.
	g := r.want("GET", "/cases/"+id, nil, 200, "")
	if b := g["before"].([]any); len(b) != 3 || b[2].(j)["facts"].(j)["care"] != "first_aid" {
		t.Fatal(b)
	}
	for _, q := range []string{`UPDATE safety.versions SET by_whom='x'`, `DELETE FROM safety.events`, `DELETE FROM safety.cases`, `TRUNCATE safety.events`} {
		if _, err := r.s.DB.Exec(t.Context(), q); err == nil {
			t.Error("it ran:", q)
		}
	}
	// Two people at the same time.
	x := r.look(three)
	r.change(three, j{"care": "first_aid"}, 200, "")
	r.want("PUT", "/cases/"+three, j{"staff_id": "E1", "version": x["version"], "facts": x["facts"], "form": x["form"]}, 409, "Somebody else changed")
	res, err := http.Get(r.web.URL + "/api/agencies/A/log/2026?as=csv")
	r.ok(err)
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); strings.Contains(string(b), "=1+1") || strings.Count(string(b), "\n") != 2 {
		t.Fatal(string(b)) // two lines were crossed out
	}
}

func TestNobodyDecided(t *testing.T) {
	r := start(t)
	id, _ := r.report(j{"kind": "injury", "care": "medical", "new_case": "yes"}, j{})
	r.want("POST", "/steps/"+id+"/log", j{"needed": true}, 409, "undecided")
	if l := r.want("GET", "/log/2026", nil, 200, ""); l["undecided"] != 1.0 || len(l["rows"].([]any)) != 0 {
		t.Fatal(l)
	}
	r.want("GET", "/log/20", nil, 400, "bad_year")
	r.change(id, j{"work": "yes"}, 200, "")
	r.want("PUT", "/log/2026", j{"people": 25, "hours": 50000, "executive": "R", "title": "D", "phone": "5"}, 200, "")
	l := r.want("GET", "/log/2026", nil, 200, "")
	if l["rate_all_tenths"] != 40.0 || len(l["steps"].([]any)) != 3 { // one case, 50,000 hours: 4.0
		t.Fatal(l)
	}
	r.want("POST", "/steps/2026/certify", j{"needed": true}, 200, "")
	r.now = time.Date(2027, 1, 5, 18, 0, 0, 0, time.UTC)
	due := []string{}
	for _, x := range r.want("GET", "/today", nil, 200, "")["due"].([]any) {
		due = append(due, x.(j)["step"].(string))
	}
	if !slices.Equal(due, []string{"log", "post", "send"}) {
		t.Fatal(due)
	}
}

func TestWhatIsRefused(t *testing.T) {
	r := start(t)
	at := r.now.Add(-time.Hour)
	for _, x := range []struct {
		facts j
		word  string
	}{
		{j{"kind": "bite", "at": at}, "kind of case"}, {j{"kind": "injury"}, "when it happened"}, {j{"kind": "injury", "at": r.now.Add(time.Hour)}, "to come"}, {j{"kind": "injury", "at": at, "care": "magic"}, "not in the list"},
		{j{"kind": "injury", "at": at, "known_at": at.Add(-time.Hour)}, "heard of it after"}, {j{"kind": "injury", "at": at, "died_at": at.Add(-time.Hour)}, "death"},
		{j{"kind": "injury", "at": at, "absences": []j{{"kind": "away", "from_date": "2026-06-20", "to_date": "2026-06-19"}}}, "before the first"}, {j{"kind": "injury", "at": at, "absences": []j{{"kind": "away", "from_date": "2026-06-10"}}}, "begin when it happened"},
		{j{"kind": "injury", "at": at, "absences": []j{{"kind": "holiday", "from_date": "2026-06-20"}}}, "limited work"}, {j{"kind": "injury", "at": at, "absences": []j{{"kind": "away", "from_date": "20.6."}}}, "2026-12-31"}, {j{"kind": "injury", "at": at, "seen_on": "2027-01-01"}, "finished the check"},
	} {
		r.want("POST", "/reports", j{"staff_id": "E1", "facts": x.facts, "form": j{"happened": "x"}}, 400, x.word)
	}
	good := j{"kind": "injury", "at": at}
	r.want("POST", "/reports", j{"staff_id": "E1", "facts": good, "form": j{}}, 400, "few words")
	r.want("POST", "/reports", j{"staff_id": "E1", "facts": good, "form": j{"happened": "x", "cause": "bad luck"}}, 400, "not in the list")
	r.want("POST", "/reports", j{"staff_id": "NO", "facts": good, "form": j{"happened": "x"}}, 404, "no_person")
	r.want("GET", "/cases/NO", nil, 404, "no_case")
	r.want("GET", "/cases?year=x", nil, 400, "bad_year")
	r.want("GET", "/causes?from=1&to=2", nil, 400, "bad_date")
	// The same report sent twice, because the first answer got lost.
	one := r.want("POST", "/reports", j{"report_id": "R1", "staff_id": "E1", "facts": good, "form": j{"happened": "x"}}, 200, "")
	two := r.want("POST", "/reports", j{"report_id": "R1", "staff_id": "E1", "facts": good, "form": j{"happened": "x"}}, 200, "")
	if one["case_id"] != two["case_id"] || len(r.want("GET", "/cases?year=2026", nil, 200, "")["cases"].([]any)) != 1 {
		t.Fatal("two cases from one report")
	}
	v := r.want("GET", "/settings", nil, 200, "")
	set := v["settings"].(j)
	set["public"] = true
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 200, "")
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 409, "Somebody else")
	if l := r.want("GET", "/log/2026", nil, 200, ""); l["asked"] != false || len(l["steps"].([]any)) != 0 {
		t.Fatal(l) // a county keeps no OSHA log
	}
}

func TestFiles(t *testing.T) {
	r := start(t)
	id, _ := r.report(j{"kind": "injury"}, j{})
	post := func(name string, b []byte, want int) j {
		res, err := http.Post(r.web.URL+"/api/agencies/A/cases/"+id+"/files?name="+name, "application/octet-stream", bytes.NewReader(b))
		r.ok(err)
		defer res.Body.Close()
		v := j{}
		json.NewDecoder(res.Body).Decode(&v) //nolint:errcheck // checked by the status
		if res.StatusCode != want {
			t.Fatal(res.StatusCode, v)
		}
		return v
	}
	pdf := []byte("%PDF-1.4\nmade up\n")
	f := post("doctor%22%3Cb%3E.html", pdf, 200)["file_id"].(string)
	post("x.html", []byte("<script>"), 400)
	res, err := http.Get(r.web.URL + "/api/agencies/A/files/" + f)
	r.ok(err)
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); !bytes.Equal(b, pdf) || res.Header.Get("Content-Type") != "application/pdf" || strings.Contains(res.Header.Get("Content-Disposition"), "html") {
		t.Fatal(res.Header)
	}
	res, err = http.Get(r.web.URL + "/api/agencies/B/files/" + f)
	r.ok(err)
	if res.Body.Close(); res.StatusCode != 404 {
		t.Fatal("another agency reads it")
	}
}

func TestDispatch(t *testing.T) {
	r := start(t)
	down := false
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case down:
			w.WriteHeader(503)
		case q.URL.Path == "/api/agencies":
			io.WriteString(w, `{"agencies":[{"agency_id":"C","name":"Agency C","timezone":"America/Los_Angeles"}]}`)
		default:
			io.WriteString(w, `{"staff":[{"id":"E1","name":"Name E1","kind":"EMT"},{"id":"X1","name":"Desk","kind":"dispatcher"}]}`)
		}
	}))
	defer d.Close()
	r.s.Dispatch = &server.Part{Name: "Dispatch", URL: d.URL}
	r.ok(r.s.Work(t.Context(), true))
	c := strings.NewReader(`{"staff_id":"X1","facts":{"kind":"injury","at":"2026-06-19T05:30:00Z","care":"medical","work":"yes","new_case":"yes"},"form":{"happened":"The chair broke"}}`)
	res, err := http.Post(r.web.URL+"/api/agencies/C/reports", "application/json", c)
	r.ok(err)
	res.Body.Close()
	res, err = http.Get(r.web.URL + "/api/agencies/C/log/2026")
	r.ok(err)
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), `"happened_on":"2026-06-18"`) || !strings.Contains(string(b), `"job":"dispatcher"`) {
		t.Fatal(string(b)) // half past ten at night in Los Angeles
	}
	down = true
	if r.s.Work(t.Context(), false) == nil {
		t.Fatal("a silence went unseen")
	}
	res, err = http.Get(r.web.URL + "/api/agencies/C/today")
	r.ok(err)
	b, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), "Dispatch answered with status 503") {
		t.Fatal(string(b))
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	id, _ := r.report(j{"kind": "sharps", "blood": true, "work": "yes"}, j{"happened": "A secret needle"})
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
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "safety", UserID: user, Name: user, May: map[string][]string{"A": may}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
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
	looks, boss := []string{"dispatch.look"}, []string{"people.manage"}
	body := `{"staff_id":"E1","facts":{"kind":"near","at":"2026-06-19T15:00:00Z"},"form":{"happened":"Almost"}}`
	call("", nil, "POST", a+"/reports", body, 401)
	call("X", []string{"bills.work"}, "POST", a+"/reports", body, 403)
	call("D", looks, "POST", a+"/reports", body, 200)
	call("D", looks, "POST", "/api/agencies/B/reports", body, 403)
	call("D", looks, "GET", a+"/people", "", 200)
	// Everything else is about somebody's health, or for the managers.
	for _, p := range []string{"/today", "/cases?year=2026", "/cases/" + id, "/log/2026", "/log/2026?as=csv", "/causes?from=2026-01-01&to=2026-12-31", "/settings", "/events", "/files/F"} {
		if b := call("D", looks, "GET", a+p, "", 403); strings.Contains(b, "secret") {
			t.Error(p, "tells it")
		}
		if p != "/files/F" {
			call("HR", boss, "GET", a+p, "", 200)
		}
		call("HR", boss, "GET", "/api/agencies/B"+p, "", 403)
	}
	for _, p := range []string{"/cases/" + id + "/close", "/cases/" + id + "/reopen", "/cases/" + id + "/files", "/steps/" + id + "/log", "/steps/" + id + "/log/undo", "/people"} {
		call("D", looks, "POST", a+p, `{}`, 403)
	}
	for _, p := range []string{"/cases/" + id, "/log/2026", "/settings"} {
		call("D", looks, "PUT", a+p, `{}`, 403)
	}
}

// Two years at a made-up agency, and a second way to add up the log: plain SQL.
func TestTheSampleAndSQLAgree(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 10, 14, 15, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	c, err := sample.Fill(t.Context(), s, 3)
	if err != nil || c.Cases < 18 || c.Open != 3 {
		t.Fatal(c, err)
	}
	// Then some hundred random cases.
	r := rand.New(rand.NewPCG(4, 4))
	pick := func(l ...string) string { return l[r.IntN(len(l))] }
	for range 300 {
		at := now.AddDate(0, 0, -10-r.IntN(400))
		f := law.Facts{Kind: pick("injury", "sharps", "splash", "illness", "near"), At: at, Known: at, Care: pick("none", "first_aid", "medical"), Work: pick("yes", "yes", "no", ""), New: pick("yes", "yes", "no"), Blood: r.IntN(2) == 0, Fainted: r.IntN(9) == 0, Private: r.IntN(9) == 0}
		for range r.IntN(3) {
			from := at.AddDate(0, 0, r.IntN(200))
			a := law.Absence{Kind: pick("away", "limited"), From: from.Format(time.DateOnly), To: from.AddDate(0, 0, r.IntN(120)).Format(time.DateOnly)}
			if r.IntN(5) == 0 {
				a.To = ""
			}
			f.Absences = append(f.Absences, a)
		}
		if _, err := s.Report(t.Context(), sample.Agency, "HR", "", fmt.Sprintf("CRW-CEDAR-%02d", 1+r.IntN(12)), f, server.Form{Happened: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, year := range []int{2025, 2026} {
		l, err := s.YearLog(t.Context(), s.DB, sample.Agency, year)
		if err != nil {
			t.Fatal(err)
		}
		var n, away, limited, daysAway, daysLimited int
		if err := s.DB.QueryRow(t.Context(), `
			WITH c AS (SELECT *, (facts->>'at')::timestamptz AT TIME ZONE 'America/Chicago' AS at_day FROM safety.cases WHERE agency_id=$1 AND extract(year FROM happened_on)=$2),
			d AS (SELECT case_id, day::date AS day, bool_or(x->>'kind'='away') AS away FROM c, jsonb_array_elements(facts->'absences') x,
				LATERAL generate_series((x->>'from_date')::date, least(coalesce(nullif(x->>'to_date','')::date,'2026-10-14'),'2026-10-14'), '1 day') day WHERE day::date>happened_on GROUP BY 1,2),
			k AS (SELECT case_id, day, away, row_number() OVER (PARTITION BY case_id ORDER BY day) AS nth FROM d),
			t AS (SELECT case_id, count(*) FILTER (WHERE away) AS a, count(*) FILTER (WHERE NOT away) AS l FROM k WHERE nth<=180 GROUP BY 1),
			w AS (SELECT case_id, coalesce(bool_or(x->>'kind'='away'),false) AS away, coalesce(bool_or(x->>'kind'='limited'),false) AS less FROM c LEFT JOIN LATERAL (SELECT * FROM jsonb_array_elements(facts->'absences') y WHERE y->>'to_date'='' OR (y->>'to_date')::date>happened_on) z(x) ON true GROUP BY 1),
			o AS (SELECT c.case_id, coalesce(a,0) AS a, coalesce(l,0) AS l, away, less FROM c JOIN w USING (case_id) LEFT JOIN t USING (case_id)
				WHERE facts->>'kind'<>'near' AND facts->>'work'='yes' AND ((facts->>'kind'='sharps' AND (facts->>'blood')::boolean) OR facts->>'new_case'='yes'
				AND (away OR less OR facts->>'care'='medical' OR (facts->>'fainted')::boolean OR (facts->>'serious')::boolean)))
			SELECT count(*), count(*) FILTER (WHERE away), count(*) FILTER (WHERE less AND NOT away), coalesce(sum(a),0), coalesce(sum(l),0) FROM o`, sample.Agency, year).Scan(&n, &away, &limited, &daysAway, &daysLimited); err != nil {
			t.Fatal(err)
		}
		got := []int{l.Totals["away"] + l.Totals["limited"] + l.Totals["other"], l.Totals["away"], l.Totals["limited"], l.Totals["days_away"], l.Totals["days_limited"]}
		if want := []int{n, away, limited, daysAway, daysLimited}; !slices.Equal(got, want) || n < 10 {
			t.Errorf("%d: %v, SQL says %v", year, got, want)
		}
		t.Log(year, got)
		for i, row := range l.Rows {
			if row.Number != i+1 {
				t.Fatal("a number is missing")
			}
		}
	}
}

// The crew program reports for a phone, with its key.
func TestFromAPhone(t *testing.T) {
	r := start(t)
	ask := func(method, path, key, body string, status int, words string) string {
		t.Helper()
		q, err := http.NewRequest(method, r.web.URL+path, strings.NewReader(body))
		r.ok(err)
		if key != "" {
			q.SetBasicAuth("crew", key)
		}
		res, err := http.DefaultClient.Do(q)
		r.ok(err)
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		r.ok(err)
		if res.StatusCode != status || !strings.Contains(string(b), words) {
			t.Errorf("%s %s: %d %s", method, path, res.StatusCode, b)
		}
		return string(b)
	}
	r.s.Key = "k"
	ask("GET", "/api/v1/care?agency_id=A", "k", "", 200, `"clinic"`)
	rep := `{"report_id":"a1","staff_id":"E1","facts":{"kind":"sharps","at":"2026-06-19T15:00:00Z","blood":true},"form":{"happened":"The needle slipped"}}`
	ask("POST", "/api/v1/reports?agency_id=A", "", rep, 401, "program_key")
	ask("POST", "/api/v1/reports?agency_id=A", "wrong", rep, 401, "program_key")
	one := ask("POST", "/api/v1/reports?agency_id=A", "k", rep, 200, "case_id")
	if two := ask("POST", "/api/v1/reports?agency_id=A", "k", rep, 200, "case_id"); one != two {
		t.Error("two cases from one report", one, two)
	}
	ask("POST", "/api/v1/reports?agency_id=NO", "k", rep, 404, "no_agency")
	ask("POST", "/api/v1/reports?agency_id=A", "k", strings.Replace(rep, `"staff_id":"E1"`, `"staff_id":"NOBODY"`, 1), 404, "no_")
	r.s.Key, r.s.Gated = "", true
	ask("POST", "/api/v1/reports?agency_id=A", "", rep, 401, "program_key")
}
