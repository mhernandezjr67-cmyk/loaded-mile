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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/incidents/law"
	"loadedmile/incidents/sample"
	"loadedmile/incidents/server"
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
	if _, err := db.Exec(t.Context(), `DROP SCHEMA IF EXISTS incidents CASCADE`); err != nil {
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
	v := r.want("POST", "/reports", j{"facts": facts, "form": form}, 200, "")
	return v["case_id"].(string), v["now"].([]any)
}

func (r *rig) look(id string) j {
	r.Helper()
	return r.want("GET", "/cases/"+id, nil, 200, "")["case"].(j)
}

// change saves a case with some of it changed.
func (r *rig) change(id string, facts, form, review j, status int, word string) {
	r.Helper()
	c := r.look(id)
	for part, more := range map[string]j{"facts": facts, "form": form, "review": review} {
		for k, v := range more {
			c[part].(j)[k] = v
		}
	}
	r.want("PUT", "/cases/"+id, j{"version": c["version"], "facts": c["facts"], "form": c["form"], "review": c["review"]}, status, word)
}

func steps(c j) (out []string) {
	for _, s := range c["steps"].([]any) {
		out = append(out, s.(j)["step"].(string))
	}
	return out
}

func TestAComplaint(t *testing.T) {
	r := start(t)
	id, now := r.report(j{"kind": "complaint", "wants_answer": true}, j{"from": j{"role": "family", "name": "Jordan", "contact": "555-0101"}})
	c := r.look(id)
	if len(now) != 0 || c["number"] != 1.0 || !slices.Equal(steps(c), []string{"thank", "review", "answer"}) {
		t.Fatal(now, c)
	}
	for _, s := range []string{"thank", "review", "answer"} {
		r.want("POST", "/cases/"+id+"/close", nil, 409, "still to do")
		r.want("POST", "/steps/"+id+"/"+s, j{"needed": true}, 200, "")
	}
	r.want("POST", "/cases/"+id+"/close", nil, 409, "what was found")
	r.change(id, nil, nil, j{"findings": "It was so", "outcome": "yes", "causes": []string{"manner"}, "actions": []j{{"what": "Say the name of the hospital", "who": "Pat", "by_date": "2026-07-10"}}}, 200, "")
	// What is to be changed becomes a step of its own.
	c = r.look(id)
	act := c["steps"].([]any)[2].(j)
	if act["title"] != "Say the name of the hospital" || act["who"] != "Pat" || act["done_at"] != nil {
		t.Fatal(c["steps"])
	}
	r.want("POST", "/cases/"+id+"/close", nil, 409, "Say the name")
	r.want("POST", "/steps/"+id+"/"+act["step"].(string), j{"needed": false}, 400, "no_why")
	r.want("POST", "/steps/"+id+"/"+act["step"].(string), j{"needed": true}, 200, "")
	r.want("POST", "/steps/"+id+"/action:NO", j{"needed": true}, 404, "no_step")
	r.want("POST", "/cases/"+id+"/close", nil, 200, "")
	r.change(id, nil, j{"where": "x"}, nil, 409, "closed")
	r.want("POST", "/cases/"+id+"/reopen", nil, 200, "")
	r.want("POST", "/steps/"+id+"/thank/undo", nil, 200, "")
	r.want("POST", "/steps/"+id+"/thank/undo", nil, 404, "")
	g := r.want("GET", "/cases/"+id, nil, 200, "")
	if b := g["before"].([]any); len(b) != 1 || b[0].(j)["review"].(j)["findings"] != "" {
		t.Fatal(b)
	}
	d := r.want("GET", "/trends?from=2026-06-01&to=2026-06-30", nil, 200, "")
	if d["answered"] != 1.0 || d["answered_in_time"] != 1.0 || d["causes"].([]any)[0].(j)["key"] != "manner" || len(d["months"].([]any)) != 1 {
		t.Fatal(d)
	}
	x := r.look(id)
	r.change(id, nil, j{"where": "Station"}, nil, 200, "")
	r.want("PUT", "/cases/"+id, j{"version": x["version"], "facts": x["facts"], "form": x["form"], "review": x["review"]}, 409, "Somebody else changed")
	for _, q := range []string{`UPDATE incidents.versions SET by_whom='x'`, `DELETE FROM incidents.events`, `DELETE FROM incidents.cases`, `TRUNCATE incidents.events`} {
		if _, err := r.s.DB.Exec(t.Context(), q); err == nil {
			t.Error("it ran:", q)
		}
	}
}

func TestADeviceAndTheYear(t *testing.T) {
	r := start(t)
	id, now := r.report(j{"kind": "device", "harm": "serious"}, j{"device": j{"name": "Suction"}})
	if len(now) != 3 || !strings.Contains(fmt.Sprint(now[0]), "keep it as it is") {
		t.Fatal(now)
	}
	if c := r.look(id); c["facts"].(j)["device"] != true || !slices.Contains(steps(c), "fda") {
		t.Fatal(c)
	}
	has := func(step string) bool {
		for _, x := range r.want("GET", "/today", nil, 200, "")["due"].([]any) {
			if x.(j)["step"] == step {
				return true
			}
		}
		return false
	}
	if has("fda_year") {
		t.Fatal("the year's report is far away")
	}
	r.now = time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	if !has("fda_year") {
		t.Fatal("the year's report is missing")
	}
	r.want("POST", "/steps/2025/fda_year", j{"needed": true}, 404, "no_step")
	r.want("POST", "/steps/2026/fda_year", j{"needed": true}, 200, "")
	if has("fda_year") {
		t.Fatal("it was sent")
	}
	r.change(id, j{"harm": "minor"}, nil, nil, 200, "")
	if c := r.look(id); slices.Contains(steps(c), "fda") {
		t.Fatal(c)
	}
}

func TestWhatIsRefused(t *testing.T) {
	r := start(t)
	at := r.now.Add(-time.Hour)
	for _, x := range []struct {
		facts, form j
		word        string
	}{
		{j{"kind": "gossip", "at": at}, j{}, "what it is about"}, {j{"kind": "patient"}, j{}, "when it happened"}, {j{"kind": "patient", "at": r.now.Add(time.Hour)}, j{}, "to come"}, {j{"kind": "patient", "at": at, "harm": "huge"}, j{}, "not in the list"},
		{j{"kind": "abuse", "at": at}, j{}, "about a child"}, {j{"kind": "patient", "at": at, "known_at": at.Add(-time.Hour)}, j{}, "heard of it after"}, {j{"kind": "patient", "at": at, "state_by": "soon"}, j{}, "2026-12-31"},
		{j{"kind": "complaint", "at": at}, j{"from": j{"role": "neighbor"}}, "not in the list"}, {j{"kind": "patient", "at": at}, j{"happened": "  "}, "few words"},
	} {
		if x.form["happened"] == nil {
			x.form["happened"] = "x"
		}
		r.want("POST", "/reports", j{"facts": x.facts, "form": x.form}, 400, x.word)
	}
	r.want("GET", "/cases/NO", nil, 404, "no_case")
	r.want("GET", "/cases?year=x", nil, 400, "bad_year")
	r.want("GET", "/trends?from=2026-02-01&to=2026-01-01", nil, 400, "bad_span")
	good := j{"report_id": "R1", "facts": j{"kind": "praise", "at": at}, "form": j{"happened": "Thank you"}}
	one, two := r.want("POST", "/reports", good, 200, ""), r.want("POST", "/reports", good, 200, "")
	if one["case_id"] != two["case_id"] {
		t.Fatal("two cases from one report")
	}
	r.want("POST", "/cases/"+one["case_id"].(string)+"/close", nil, 200, "") // thanks need no findings
	id, _ := r.report(j{"kind": "patient"}, j{})
	r.change(id, nil, nil, j{"actions": []j{{"what": "", "by_date": "2026-07-10"}}}, 400, "what is to be done")
	r.change(id, nil, nil, j{"causes": []string{"fate"}}, 400, "not in the list")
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
			io.WriteString(w, `{"staff":[{"id":"E1","name":"Name E1","kind":"EMT"}],"vehicles":[{"id":"V1","name":"Medic 1"}]}`)
		}
	}))
	defer d.Close()
	r.s.Dispatch = &server.Part{Name: "Dispatch", URL: d.URL}
	r.ok(r.s.Work(t.Context(), true))
	get := func(path string) string {
		res, err := http.Get(r.web.URL + "/api/agencies/C" + path)
		r.ok(err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	if b := get("/lists"); !strings.Contains(b, `"name":"Medic 1"`) || !strings.Contains(b, `"name":"Name E1"`) {
		t.Fatal(b)
	}
	down = true
	if r.s.Work(t.Context(), false) == nil || !strings.Contains(get("/today"), "Dispatch answered with status 503") {
		t.Fatal("a silence went unseen")
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	id, _ := r.report(j{"kind": "patient"}, j{"happened": "A secret fall", "staff_ids": []string{"E1", "HR-2"}})
	res, err := http.Post(r.web.URL+"/api/agencies/A/cases/"+id+"/files?name=x", "application/octet-stream", strings.NewReader("%PDF-1.4 secret"))
	r.ok(err)
	var f struct {
		ID string `json:"file_id"`
	}
	r.ok(json.NewDecoder(res.Body).Decode(&f))
	res.Body.Close()
	v := r.want("GET", "/settings", nil, 200, "")
	set := v["settings"].(j)
	set["reviewers"] = []j{{"user_id": "MD-1", "name": "Dr. Example"}}
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 200, "")
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 409, "Somebody else")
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
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "incidents", UserID: user, Name: user, May: map[string][]string{"A": may}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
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
	body := `{"unnamed":true,"facts":{"kind":"patient","at":"2026-06-19T15:00:00Z"},"form":{"happened":"The oxygen was empty"}}`
	call("", nil, "POST", a+"/reports", body, 401)
	call("X", []string{"bills.work"}, "POST", a+"/reports", body, 403)
	call("E1", looks, "POST", a+"/reports", body, 200)
	if b := call("HR", boss, "GET", a+"/cases?year=2026", "", 200) + call("HR", boss, "GET", a+"/events", "", 200); strings.Contains(b, `"E1"`) && !strings.Contains(b, "Somebody who works here") || strings.Contains(b, `"who":"E1"`) || strings.Contains(b, `"by":"E1"`) {
		t.Error("a name got out", b)
	}
	call("E1", looks, "GET", a+"/lists", "", 200)
	paths := []string{"/today", "/cases?year=2026", "/cases/" + id, "/trends?from=2026-01-01&to=2026-12-31", "/files/" + f.ID}
	for _, p := range paths {
		if b := call("E1", looks, "GET", a+p, "", 403); strings.Contains(b, "secret") {
			t.Error(p, "tells it")
		}
		call("MD-1", looks, "GET", a+p, "", 200)
		call("HR", boss, "GET", a+p, "", 200)
		call("HR", boss, "GET", "/api/agencies/B"+p, "", 403)
	}
	for _, p := range []string{"/settings", "/events"} {
		call("MD-1", looks, "GET", a+p, "", 403)
	}
	// A manager who was part of it sees that there is something, and no more.
	for i, p := range paths {
		want := 200
		if i == 2 || i == 4 {
			want = 403
		}
		if b := call("hr-2", boss, "GET", a+p, "", want); strings.Contains(b, "secret") {
			t.Error(p, "tells the one it is about")
		}
	}
	for _, p := range []string{"/cases/" + id + "/close", "/cases/" + id + "/files", "/steps/" + id + "/review", "/steps/" + id + "/review/undo"} {
		call("E1", looks, "POST", a+p, `{}`, 403)
		body := `{"needed":true}`
		if strings.HasSuffix(p, "files") {
			body = "%PDF-1.4"
		}
		call("HR-2", boss, "POST", a+p, body, 403)
	}
	call("MD-1", looks, "POST", a+"/steps/"+id+"/review", `{"needed":true}`, 200)
}

// A year at a made-up agency, and a second way to count it: plain SQL.
func TestTheSampleAndSQLAgree(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 10, 14, 15, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	c, err := sample.Fill(t.Context(), s, 3)
	if err != nil || c.Cases < 20 || c.Open != 4 {
		t.Fatal(c, err)
	}
	r := rand.New(rand.NewPCG(4, 4))
	pick := func(l ...string) string { return l[r.IntN(len(l))] }
	for range 200 {
		at := now.AddDate(0, 0, -10-r.IntN(500)).Add(time.Duration(r.IntN(1440)) * time.Minute)
		f := law.Facts{Kind: pick("complaint", "patient", "device", "vehicle", "property", "praise"), At: at, Known: at, Harm: pick("", "none", "minor", "serious", "death")}
		k, err := s.Report(t.Context(), sample.Agency, "HR", "", false, f, server.Form{Happened: "x", Vehicle: pick("", "VEH-201", "VEH-202")})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Save(t.Context(), sample.Agency, "HR", k.CaseID, 0, k.Facts, k.Form, server.Review{Causes: []string{pick("talk", "tired"), "rush"}}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.Trends(t.Context(), sample.Agency, "2025-11-15", "2026-09-20")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	b, _ := json.Marshal(d)
	var v struct {
		Kinds, Causes, Vehicles []struct {
			Key           string
			Count, Harmed int
		}
		Months []struct {
			Month         string
			Count, Praise int
		}
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for _, x := range v.Kinds {
		got["kind "+x.Key], got["harm "+x.Key] = x.Count, x.Harmed
	}
	for _, x := range v.Causes {
		got["cause "+x.Key] = x.Count
	}
	for _, x := range v.Vehicles {
		got["vehicle "+x.Key] = x.Count
	}
	for _, x := range v.Months {
		got["month "+x.Month], got["praise "+x.Month] = x.Count, x.Praise
	}
	rows, err := s.DB.Query(t.Context(), `
		WITH c AS (SELECT *, (facts->>'at')::timestamptz AT TIME ZONE 'America/Chicago' AS t, facts->>'kind' AS kind FROM incidents.cases), d AS (SELECT * FROM c WHERE t::date BETWEEN '2025-11-15' AND '2026-09-20')
		SELECT 'kind '||kind, count(*) FROM d GROUP BY 1 UNION ALL SELECT 'harm '||kind, count(*) FILTER (WHERE facts->>'harm' IN ('serious','death')) FROM d GROUP BY 1
		UNION ALL SELECT 'cause '||x, count(DISTINCT case_id) FROM d, jsonb_array_elements_text(review->'causes') x GROUP BY 1 UNION ALL SELECT 'vehicle '||(form->>'vehicle_id'), count(*) FROM d WHERE kind<>'praise' AND form->>'vehicle_id'<>'' GROUP BY 1
		UNION ALL SELECT 'month '||to_char(t,'YYYY-MM'), count(*) FILTER (WHERE kind<>'praise') FROM d GROUP BY 1 UNION ALL SELECT 'praise '||to_char(t,'YYYY-MM'), count(*) FILTER (WHERE kind='praise') FROM d GROUP BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var key string
	var n, seen int
	if _, err := pgx.ForEachRow(rows, []any{&key, &n}, func() error {
		seen++
		if got[key] != n {
			t.Errorf("%s: %d, SQL says %d", key, got[key], n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if seen != len(got) || seen < 30 {
		t.Errorf("%d counts and %d by SQL", len(got), seen)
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
	rep := `{"report_id":"a1","staff_id":"E1","unnamed":true,"facts":{"kind":"patient","at":"2026-06-19T15:00:00Z"},"form":{"happened":"The oxygen was empty"}}`
	ask("POST", "/api/v1/reports?agency_id=A", "", rep, 401, "program_key")
	ask("POST", "/api/v1/reports?agency_id=A", "wrong", rep, 401, "program_key")
	one := ask("POST", "/api/v1/reports?agency_id=A", "k", rep, 200, "case_id")
	if two := ask("POST", "/api/v1/reports?agency_id=A", "k", rep, 200, "case_id"); one != two {
		t.Error("two cases from one report", one, two)
	}
	ask("POST", "/api/v1/reports?agency_id=NO", "k", rep, 404, "no_agency")
	if l := fmt.Sprint(r.want("GET", "/cases?year=2026", nil, 200, "")); !strings.Contains(l, "Somebody who works here") || strings.Contains(l, "E1") {
		t.Error("the name got out", l)
	}
	r.s.Key, r.s.Gated = "", true
	ask("POST", "/api/v1/reports?agency_id=A", "", rep, 401, "program_key")
}
