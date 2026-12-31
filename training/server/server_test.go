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

	"loadedmile/state/pass"
	"loadedmile/training/need"
	"loadedmile/training/sample"
	"loadedmile/training/server"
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
	if _, err := db.Exec(t.Context(), `DROP SCHEMA IF EXISTS training CASCADE`); err != nil {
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
	for id, l := range map[string]string{"E1": "emt", "P1": "paramedic", "D1": "driver"} {
		r.want("POST", "/people", j{"staff_id": id, "name": "Name " + id, "level": l, "active": true, "hired_on": "2025-01-01"}, 200, "")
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

func (r *rig) paper(staff, kind, from, to string) string {
	r.Helper()
	return r.want("POST", "/people/"+staff+"/papers", j{"kind_id": kind, "from_date": from, "to_date": to}, 200, "")["paper_id"].(string)
}

func (r *rig) row(staff string) j {
	r.Helper()
	return r.want("GET", "/people/"+staff, nil, 200, "")["row"].(j)
}

func (r *rig) state(staff, kind string) j {
	r.Helper()
	for _, s := range r.row(staff)["states"].([]any) {
		if s.(j)["kind_id"] == kind {
			return s.(j)
		}
	}
	return nil
}

func shift(id, day string, who ...string) server.Unit {
	z, _ := time.LoadLocation("America/Chicago")
	d, _ := time.ParseInLocation(time.DateOnly, day, z)
	u := server.Unit{ShiftID: id, Vehicle: "Medic 1", Date: day, Start: d.Add(19 * time.Hour), End: d.Add(31 * time.Hour), Status: "ready"}
	for _, w := range who {
		until := "2026-07-15"
		u.Crew = append(u.Crew, server.Member{StaffID: w, Name: "Name " + w, Cert: "EMT", Until: &until})
	}
	return u
}

func TestAPersonsPapers(t *testing.T) {
	r := start(t)
	// Before the first card is typed in, nobody is stopped for it.
	if r.row("E1")["may_work"] != true || r.state("E1", "cpr") != nil {
		t.Fatal("stopped by an empty list")
	}
	r.paper("P1", "cpr", "2025-01-01", "")
	if s := r.state("P1", "cpr"); s["to_date"] != "2026-12-31" || s["state"] != "ok" {
		t.Fatalf("%v", s)
	}
	if s := r.state("E1", "cpr"); s["state"] != "missing" || r.row("E1")["may_work"] != false {
		t.Fatalf("%v", s)
	}
	id := r.paper("E1", "cpr", "", "2026-06-18") // the first day comes from the last
	if s := r.state("E1", "cpr"); s["state"] != "ended" || s["days_left"].(float64) != -1 {
		t.Fatalf("%v", s)
	}
	r.want("GET", "/people/E1", nil, 200, `"from_date":"2024-06-19"`)
	r.want("POST", "/people/E1/papers", j{"kind_id": "cpr", "to_date": "2026-06-18"}, 409, "same")
	r.want("POST", "/people/E1/papers", j{"kind_id": "cpr", "from_date": "2026-06-18", "to_date": "2026-06-17"}, 400, "bad_date")
	r.want("POST", "/people/E1/papers", j{"kind_id": "cpr", "from_date": "2026-02-30"}, 400, "bad_date")
	r.want("POST", "/people/E1/papers", j{"kind_id": "license", "from_date": "2026-02-20"}, 400, "no_end")
	r.want("POST", "/people/E1/papers", j{"kind_id": "cpr", "from_date": "2026-02-20", "declined": true}, 400, "not_declined")
	r.paper("E1", "license", "", "2028-01-01")
	r.want("GET", "/people/E1", nil, 200, `"kind_id":"license","number":"","from_date":"","to_date":"2028-01-01"`)
	r.want("GET", "/current?day=2026-01-01", nil, 200, `{"staff_id":"E1","level":"emt","may_work":true,"why":[]}`) // it was not typed in then, and nothing says that it was missing
	r.want("POST", "/people/ZZ/papers", j{"kind_id": "cpr", "from_date": "2026-02-20"}, 404, "no_person")
	r.want("POST", "/papers/"+id+"/undo", j{"why": ""}, 400, "no_why")
	r.want("POST", "/papers/"+id+"/undo", j{"why": "Another person's"}, 200, "")
	r.want("POST", "/papers/"+id+"/undo", j{"why": "Again"}, 404, "not_there")
	if s := r.state("E1", "cpr"); s["state"] != "missing" {
		t.Fatalf("%v", s)
	}
	// The state's certificate has to be looked up, and be for the level.
	c := r.want("POST", "/people/P1/papers", j{"kind_id": "state", "level": "emt", "to_date": "2028-01-01"}, 200, "")["paper_id"].(string)
	if s := r.state("P1", "state"); s["state"] != "low" || s["stops"] != true {
		t.Fatalf("%v", s)
	}
	r.want("POST", "/people/P1/papers", j{"kind_id": "state", "to_date": "2028-01-02", "number": "7"}, 200, "")
	if s := r.state("P1", "state"); s["state"] != "unchecked" || s["paper_id"] == c {
		t.Fatalf("%v", s)
	}
	r.want("POST", "/papers/"+r.state("P1", "state")["paper_id"].(string)+"/checked", j{}, 200, "")
	if s := r.state("P1", "state"); s["state"] != "ok" {
		t.Fatalf("%v", s)
	}
	r.want("GET", "/staff-list", nil, 200, `"first_name":"Name","chart_name":"Name P1","certificates":[{"level":"paramedic","number":"7","state":"TX","valid_from":"2024-01-03","valid_to":"2028-01-02"}`)
	r.want("GET", "/current?day=2028-01-03", nil, 200, `{"staff_id":"P1","level":"paramedic","may_work":false,"why":["state","license","cpr"]}`)
	r.want("GET", "/events", nil, 200, "Another person's")
}

func TestShifts(t *testing.T) {
	r := start(t)
	ctx := t.Context()
	r.paper("E1", "cpr", "2024-07-01", "2026-06-30")
	r.paper("P1", "cpr", "2026-01-01", "")
	r.paper("D1", "cpr", "2026-01-01", "")
	for i, d := range []string{"2026-06-10", "2026-06-29", "2026-06-30", "2026-07-01"} {
		r.ok(r.s.TakeShifts(ctx, "A", d, []server.Unit{shift(fmt.Sprint("S", i), d, "E1", "P1")}))
	}
	// A night shift of June 30 runs into July 1, when the card has ended.
	b, _ := json.Marshal(r.want("GET", "/today", nil, 200, "")["shifts"])
	if s := string(b); strings.Count(s, "shift_id") != 2 || !strings.Contains(s, `"service_date":"2026-06-30"`) || !strings.Contains(s, `"why":["CPR for health care"]`) {
		t.Fatal(s)
	}
	r.want("GET", "/gaps?from=2026-06-01&to=2026-06-29", nil, 200, `"shifts":[]`)
	r.ok(r.s.TakeShifts(ctx, "A", "2026-06-30", []server.Unit{shift("S2", "2026-06-30", "P1")})) // somebody else took it
	r.ok(r.s.TakeShifts(ctx, "A", "2026-07-01", nil))
	r.want("GET", "/gaps?from=2026-06-01&to=2026-07-29", nil, 200, `"shifts":[]`)
	r.want("GET", "/gaps?from=2026-06-01&to=2027-07-29", nil, 400, "bad_date")
}

func TestClasses(t *testing.T) {
	r := start(t)
	c := j{"title": "Yearly class", "on_date": "2026-06-20", "starts": "18:30", "lasts": 120, "kinds": []string{"bloodborne", "hazmat"}, "areas": j{"preparatory": 100, "medical": 0}, "approval": "9", "invited": []string{"E1", "P1"}}
	id := r.want("POST", "/classes", c, 200, "")["class_id"].(string)
	r.want("POST", "/classes/"+id+"/hold", j{"came": []string{"E1"}}, 409, "not_yet")
	r.now = r.now.AddDate(0, 0, 1)
	c["version"], c["title"] = 5, "Other"
	r.want("PUT", "/classes/"+id, c, 409, "changed")
	c["version"] = 0
	r.want("PUT", "/classes/"+id, c, 200, "")
	r.want("POST", "/classes/"+id+"/hold", j{"came": []string{"E1", "E1"}}, 404, "twice")
	r.want("POST", "/classes/"+id+"/hold", j{"came": []string{"E1", "D1"}}, 200, `{"credits":2,"papers":4}`)
	r.want("POST", "/classes/"+id+"/hold", j{"came": []string{"E1", "D1"}}, 200, `{"credits":0,"papers":0}`)
	if s := r.state("E1", "bloodborne"); s["to_date"] != "2027-06-19" {
		t.Fatalf("%v", s)
	}
	r.want("POST", "/classes/"+id+"/hold", j{"came": []string{"E1", "P1"}}, 200, `{"credits":1,"papers":2}`) // it was P1, not D1
	if r.state("D1", "bloodborne")["state"] != "missing" || r.state("P1", "hazmat")["state"] != "ok" {
		t.Fatal("a class that was put right")
	}
	r.want("GET", "/people/D1", nil, 200, `"undone":true`)
	res, err := http.Get(r.web.URL + "/api/v1/attended?from=2026-06-01&to=2026-06-30")
	r.ok(err)
	b, _ := io.ReadAll(res.Body)
	if string(b) != `{"classes":[{"agency_id":"A","class_id":"`+id+`","title":"Other","from_at":"2026-06-20T18:30:00-05:00","to_at":"2026-06-20T20:30:00-05:00","came":["E1","P1"]}]}` {
		t.Fatal(string(b))
	}
	r.s.Key = "k"
	if res, _ = http.Get(r.web.URL + "/api/v1/attended?from=2026-06-01&to=2026-06-30"); res.StatusCode != 401 {
		t.Fatal(res.StatusCode)
	}
	r.want("PUT", "/classes/"+id, c, 409, "changed")
	r.want("POST", "/classes/"+id+"/cancel", j{}, 409, "not_planned")
	two := r.want("POST", "/classes", c, 200, "")["class_id"].(string)
	r.want("POST", "/classes/"+two+"/cancel", j{}, 200, "")
	r.want("POST", "/classes/"+two+"/hold", j{"came": []string{"E1"}}, 409, "cancelled")
}

func TestAPastedList(t *testing.T) {
	r := start(t)
	r.want("POST", "/people", j{"staff_id": "E2", "name": "Name E1", "level": "emt", "active": true}, 200, "")
	list := "Name\tPaper\tNumber\tIssued\tEnds\nE1\tCPR for health care\t\t3/15/2026\t\nName P1\tstate ems  certificate\tN7\t\t1/2/28\n\nP1, Name\tDriver's license\tL1\t\t2029-02-28\nName E1\tcpr\t\t1/1/2026\t\nD1\tCPR for health care\t\t13/1/2026\t\nD1\tKarate\t\t1/1/2026\t\nNobody\tcpr\t\t1/1/2026\t\nD1\tcpr\t\t1/1/2026\t1/1/2025"
	v := r.want("POST", "/import", j{"text": list, "apply": false}, 200, `"good":3`)
	bad := []string{}
	for _, x := range v["rows"].([]any) {
		if p := x.(j)["problem"].(string); p != "" {
			bad = append(bad, p[:12])
		}
	}
	if strings.Join(bad, "|") != "Two people h|A date has t|There is no |Nobody here |The last day" {
		t.Fatal(bad)
	}
	if r.state("E1", "cpr") != nil {
		t.Fatal("looking kept something")
	}
	r.want("POST", "/import", j{"text": list, "apply": true}, 200, `"good":3`)
	r.want("POST", "/import", j{"text": list, "apply": true}, 200, `"good":0`)
	if s := r.state("P1", "state"); s["to_date"] != "2028-01-02" || s["state"] != "unchecked" {
		t.Fatalf("%v", s)
	}
	r.want("POST", "/import", j{"text": "E1;cpr;;4/15/2026;", "apply": true}, 200, `"good":1`)
	r.want("POST", "/import", j{"text": "\ufeff\"P1\",cpr,,2026-04-15,", "apply": true}, 200, `"good":1`)
}

func TestFiles(t *testing.T) {
	r := start(t)
	id := r.paper("E1", "mask", "2026-06-01", "")
	send := func(of, name string, b []byte, want int) string {
		t.Helper()
		res, err := http.Post(r.web.URL+"/api/agencies/A/files/"+of+"?name="+name, "application/octet-stream", bytes.NewReader(b))
		r.ok(err)
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%d %s", res.StatusCode, out)
		}
		v := map[string]string{}
		json.Unmarshal(out, &v) //nolint:errcheck // a refusal
		return v["file_id"]
	}
	pdf := []byte("%PDF-1.4 made up")
	send(id, "x.html", []byte("<html><script>1</script>"), 400)
	send("PAP-NONE", "x.pdf", pdf, 404)
	send(id, "x.pdf", append(pdf, make([]byte, 11<<20)...), 413)
	f := send(id, "..%2Fcard%22.exe", pdf, 200)
	res, err := http.Get(r.web.URL + "/api/agencies/A/files/" + f)
	r.ok(err)
	b, _ := io.ReadAll(res.Body)
	if !bytes.Equal(b, pdf) || res.Header.Get("Content-Type") != "application/pdf" || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment; filename=") || strings.Contains(res.Header.Get("Content-Disposition"), "exe") || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatal(res.Header)
	}
	r.want("GET", "/people/E1", nil, 200, f)
}

func TestDispatch(t *testing.T) {
	r := start(t)
	ctx := t.Context()
	down := false
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case down:
			w.WriteHeader(503)
		case q.URL.Path == "/api/agencies":
			io.WriteString(w, `{"agencies":[{"agency_id":"C","name":"Agency C","timezone":"America/Chicago"}]}`)
		case strings.HasSuffix(q.URL.Path, "/setup"):
			io.WriteString(w, `{"staff":[{"id":"E1","name":"Name E1","kind":"EMT"},{"id":"Q1","name":"Name Q1","kind":"CCP"},{"id":"X1","name":"Desk","kind":"dispatcher"}]}`)
		default:
			u := []server.Unit{}
			if q.URL.Query().Get("date") == "2026-06-20" {
				u = append(u, shift("S1", "2026-06-20", "E1"))
			}
			json.NewEncoder(w).Encode(j{"units": u}) //nolint:errcheck // a test
		}
	}))
	defer d.Close()
	r.s.Dispatch = &server.Part{Name: "Dispatch", URL: d.URL}
	r.ok(r.s.Work(ctx, true))
	get := func(path string) string {
		res, err := http.Get(r.web.URL + "/api/agencies/C" + path)
		r.ok(err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	if b := get("/today"); strings.Contains(b, "Desk") || !strings.Contains(b, `"name":"Name Q1","level":"paramedic"`) {
		t.Fatal(b)
	}
	n, err := r.s.FromDispatch(ctx, "C", "HR")
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if b := get("/people/E1"); !strings.Contains(b, `"from_date":"2022-07-16","to_date":"2026-07-15"`) || !strings.Contains(b, `"state":"unchecked"`) && !strings.Contains(b, `"state":"soon"`) {
		t.Fatal(b)
	}
	if n, _ = r.s.FromDispatch(ctx, "C", "HR"); n != 0 {
		t.Fatal("taken twice")
	}
	r.now = r.now.AddDate(0, 0, 1) // the real one came, and dispatch still has the old day
	if _, err := r.s.NewPaper(ctx, "C", "HR", "E1", server.Paper{Paper: need.Paper{KindID: "state", From: "2026-06-20", To: "2030-07-15"}}); err != nil {
		t.Fatal(err)
	}
	if b := get("/people/E1"); !strings.Contains(b, `"dispute":"2026-07-15"`) {
		t.Fatal(b)
	}
	down = true
	if r.s.Work(ctx, false) == nil || !strings.Contains(get("/today"), "Dispatch answered with status 503") {
		t.Fatal("a silence went unseen")
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	r.paper("E1", "mask", "2024-06-01", "")
	r.paper("E1", "cpr", "2026-06-01", "")
	m := r.want("GET", "/today", nil, 200, "")["kinds"].([]any)
	for _, k := range m { // a health matter that keeps somebody from working
		if k.(j)["kind_id"] == "mask" {
			k.(j)["stops"] = true
			r.want("PUT", "/kinds/mask", k, 200, "")
		}
	}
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
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "training", UserID: user, Name: user, May: map[string][]string{"A": may}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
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
	call("", nil, "GET", a+"/today", "", 401)
	call("X", []string{"bills.work"}, "GET", a+"/today", "", 403)
	call("HR", boss, "GET", "/api/agencies/B/today", "", 403)
	for _, p := range []string{"/today", "/people/E1", "/current", "/gaps?from=2026-06-01&to=2026-06-02"} {
		if b := call("D", looks, "GET", a+p, "", 200); strings.Contains(b, "mask") || strings.Contains(b, "epatitis") {
			t.Errorf("%s tells about somebody's health: %s", p, b)
		}
	}
	if b := call("D", looks, "GET", a+"/current", "", 200); !strings.Contains(b, `"staff_id":"E1","level":"emt","may_work":false,"why":["other"]`) {
		t.Error(b)
	}
	if b := call("HR", boss, "GET", a+"/people/E1", "", 200); !strings.Contains(b, "mask") {
		t.Error("a manager does not see it")
	}
	paper := `{"kind_id":"cpr","from_date":"2026-06-02"}`
	call("D", looks, "POST", a+"/people/E1/papers", paper, 403)
	call("e1", boss, "POST", a+"/people/E1/papers", paper, 403) // their own
	call("HR", boss, "POST", a+"/people/E1/papers", paper, 200)
	call("E1", boss, "PUT", a+"/people/E1", `{"name":"Me","level":"driver","active":true}`, 403)
	st := r.paper("E1", "state", "", "2028-01-01")
	call("E1", boss, "POST", a+"/papers/"+st+"/checked", `{}`, 403)
	call("HR", boss, "POST", a+"/papers/"+st+"/checked", `{}`, 200)
	cl := r.want("POST", "/classes", j{"title": "C", "on_date": "2026-06-18", "kinds": []string{"cpr"}}, 200, "")["class_id"].(string)
	call("E1", boss, "POST", a+"/classes/"+cl+"/hold", `{"came":["E1","P1"]}`, 403)
	call("E1", boss, "POST", a+"/classes/"+cl+"/hold", `{"came":["P1"]}`, 200)
	for _, p := range []string{"/staff-list", "/events"} {
		call("D", looks, "GET", a+p, "", 403)
	}
	call("D", looks, "PUT", a+"/kinds/cpr", `{}`, 403)
}

// Three years at a made-up agency, and a second way to say who may not work: plain SQL.
func TestTheSampleAndSQLAgree(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 10, 14, 15, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	c, err := sample.Fill(t.Context(), s, 3)
	if err != nil || c.People != 14 || c.Classes < 30 || c.Shifts < 150 {
		t.Fatal(c, err)
	}
	// Then a few hundred random cards, so that ends, gaps and overlaps meet.
	r := rand.New(rand.NewPCG(4, 4))
	for range 300 {
		id := fmt.Sprintf("CRW-CEDAR-%02d", 1+r.IntN(14))
		k := []string{"state", "cpr", "license", "clearance"}[r.IntN(4)]
		from := need.Day("2026-08-01").Add(r.IntN(90))
		lv := ""
		if k == "state" {
			lv = []string{"emt", "paramedic"}[r.IntN(2)]
			if id == "CRW-CEDAR-13" {
				continue
			}
		}
		p := server.Paper{Paper: need.Paper{KindID: k, From: from, To: from.Add(r.IntN(25)), Level: lv}}
		x, err := s.NewPaper(t.Context(), sample.Agency, "HR", id, p)
		if err != nil {
			continue // the same one again
		}
		if r.IntN(5) == 0 {
			if err := s.Undo(t.Context(), sample.Agency, "HR", "paper", x, "test"); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Forget the long ones, so that there is something to find.
	if _, err := s.DB.Exec(t.Context(), `UPDATE training.papers SET undone=true WHERE to_date>'2026-11-30' AND right(paper_id,1)<'C'`); err != nil {
		t.Fatal(err)
	}
	g, err := s.Gaps(t.Context(), sample.Agency, "2026-08-10", "2026-10-31", true)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, x := range g["shifts"].([]server.Shift) {
		got = append(got, x.ShiftID+" "+x.StaffID)
	}
	rows, err := s.DB.Query(t.Context(), `
		WITH lv(l, n) AS (VALUES ('driver',0),('eca',1),('emt',2),('aemt',3),('paramedic',4)),
		days AS (SELECT s.shift_id, s.staff_id, p.level, d.d FROM training.shifts s JOIN training.people p USING (agency_id, staff_id),
			LATERAL (SELECT s.service_date AS d UNION SELECT ((s.end_at - interval '1 minute') AT TIME ZONE 'America/Chicago')::date) d WHERE s.service_date BETWEEN '2026-08-10' AND '2026-10-31')
		SELECT DISTINCT shift_id||' '||staff_id FROM days, training.kinds k WHERE (k.kind->>'stops')::boolean AND k.kind->'levels' ? days.level AND NOT (
			EXISTS (SELECT 1 FROM training.papers p WHERE p.staff_id=days.staff_id AND p.kind_id=k.kind_id AND NOT undone AND coalesce(from_date,'1900-01-01')<=days.d AND coalesce(to_date,'9999-01-01')>=days.d AND (k.kind_id<>'state' OR (SELECT n FROM lv WHERE l=p.level)>=(SELECT n FROM lv WHERE l=days.level))))`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{}
	var w string
	for rows.Next() {
		if err := rows.Scan(&w); err != nil {
			t.Fatal(err)
		}
		want = append(want, w)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || len(got) < 40 {
		t.Fatalf("%d and %d", len(got), len(want))
	}
	t.Logf("%d shifts found both ways", len(got))
}
