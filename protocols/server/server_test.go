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

	"loadedmile/protocols/sample"
	"loadedmile/protocols/server"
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
	if _, err := db.Exec(t.Context(), `DROP SCHEMA IF EXISTS protocols CASCADE`); err != nil {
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
		r.want("POST", "/people", j{"staff_id": id, "name": "Name " + id, "level": l}, 200, "")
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

// write makes a document with a draft, and gives its ID.
func (r *rig) write(kind, title, text, from string) string {
	r.Helper()
	id := r.want("POST", "/documents", j{"kind": kind, "title": title}, 200, "")["doc_id"].(string)
	r.draft(id, 0, text, from, "")
	return id
}

func (r *rig) draft(id string, saves int, text, from, change string) string {
	r.Helper()
	return r.want("POST", "/documents/"+id+"/draft", j{"saves": saves, "text": text, "from_date": from, "change": change, "must_read": true}, 200, "")["version_id"].(string)
}

func (r *rig) entry(day, staff, title string) j {
	r.Helper()
	res, err := http.Get(r.web.URL + "/api/v1/book?agency_id=A&day=" + day + "&staff_id=" + staff)
	r.ok(err)
	defer res.Body.Close()
	var v struct{ Documents []j }
	r.ok(json.NewDecoder(res.Body).Decode(&v))
	for _, d := range v.Documents {
		if d["title"] == title {
			return d
		}
	}
	return nil
}

func TestAProtocol(t *testing.T) {
	r := start(t)
	id := r.write("protocol", "Stroke", "One", "2026-06-01")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1, "name": "Somebody"}, 403, "Only a medical director")
	v := r.want("GET", "/settings", nil, 200, "")
	set := v["settings"].(j)
	set["directors"] = []j{{"user_id": "this computer", "name": "Dr. Example", "title": "Medical director"}}
	r.want("PUT", "/settings", j{"version": v["version"], "settings": set}, 200, "")
	if r.entry("2026-06-19", "", "Stroke") != nil {
		t.Fatal("a draft is in the book")
	}
	// The director signs what they read, and nothing else.
	r.draft(id, 1, "Two", "2026-06-01", "")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1}, 409, "changed since you read it")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 2}, 200, "")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 2}, 409, "no_draft")
	e := r.entry("2026-06-19", "E1", "Stroke")
	one := e["version"].(j)
	if one["text"] != "Two" || one["signed_name"] != "Dr. Example" || e["read_by"] != "2026-07-03" || len(one["print"].(string)) != 64 {
		t.Fatal(e)
	}
	// A signed version stays as it is, whatever somebody types into the database.
	for _, q := range []string{`UPDATE protocols.versions SET text='x'`, `DELETE FROM protocols.versions`, `INSERT INTO protocols.files SELECT version_id, 'x', 'x' FROM protocols.versions`, `DELETE FROM protocols.events`} {
		if _, err := r.s.DB.Exec(t.Context(), q); err == nil {
			t.Error("it ran:", q)
		}
	}
	// The next version. It cannot reach back, and says what is new.
	r.want("POST", "/documents/"+id+"/draft", j{"saves": 2, "text": "x", "from_date": "2026-07-01"}, 409, "signed or thrown away")
	r.draft(id, 0, "Three", "2026-06-10", "")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1}, 400, "what is new")
	r.draft(id, 1, "Three", "2026-06-10", "It is shorter")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 2}, 400, "days that are over")
	r.draft(id, 2, "Three", "2026-06-25", "It is shorter")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 3}, 200, "")
	for day, want := range map[string]string{"2026-06-01": "Two", "2026-06-24": "Two", "2026-06-25": "Three", "2027-01-01": "Three"} {
		if got := r.entry(day, "", "Stroke")["version"].(j)["text"]; got != want {
			t.Error(day, got)
		}
	}
	if r.entry("2026-05-31", "", "Stroke")["version"] != nil {
		t.Error("it counted before its first day")
	}
	// What comes next is what has to be read now.
	e = r.entry("2026-06-19", "E1", "Stroke")
	if e["next"].(j)["text"] != "Three" || e["read_by"] != "2026-07-09" {
		t.Fatal(e)
	}
	// The end of it.
	r.want("POST", "/documents/"+id+"/end", j{"last_day": "2026-06-30"}, 400, "Say why")
	r.want("POST", "/documents/"+id+"/end", j{"last_day": "2026-06-01", "why": "x"}, 400, "today or later")
	r.want("POST", "/documents/"+id+"/end", j{"last_day": "2026-06-30", "why": "It moved"}, 200, "")
	if r.entry("2026-07-01", "", "Stroke") != nil || r.entry("2026-06-30", "", "Stroke")["version"].(j)["text"] != "Three" {
		t.Fatal("the last day")
	}
	r.draft(id, 0, "Four", "2026-08-01", "Back again")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1}, 200, "")
	if r.entry("2026-08-01", "", "Stroke")["version"].(j)["text"] != "Four" {
		t.Fatal("a new version brings it back")
	}
	r.want("PUT", "/documents/"+id, j{"kind": "policy", "title": "Stroke"}, 409, "signed already")
	r.want("PUT", "/documents/"+id, j{"kind": "protocol", "title": "Stroke", "section": "3.3", "subject": "adult", "levels": []string{"emt"}}, 200, "")
}

func (r *rig) read(staff, version string, answers []int, at time.Time, status int, word string) {
	r.Helper()
	b, _ := json.Marshal(j{"staff_id": staff, "version_id": version, "answers": answers, "read_at": at})
	res, err := http.Post(r.web.URL+"/api/v1/read?agency_id=A", "application/json", bytes.NewReader(b))
	r.ok(err)
	defer res.Body.Close()
	if out, _ := io.ReadAll(res.Body); res.StatusCode != status || !strings.Contains(string(out), word) {
		r.Fatalf("%s reads %s: %d %s", staff, version, res.StatusCode, out)
	}
}

func TestReading(t *testing.T) {
	r := start(t)
	id := r.want("POST", "/documents", j{"kind": "policy", "title": "Driving", "levels": []string{"emt", "driver"}}, 200, "")["doc_id"].(string)
	q := []j{{"ask": "Red light?", "options": []string{"Go", "Stop"}, "right": 1}}
	r.want("POST", "/documents/"+id+"/draft", j{"text": "Stop", "from_date": "2026-06-19", "must_read": true, "questions": []j{{"ask": "x", "options": []string{"one"}, "right": 0}}}, 400, "bad_question")
	v := r.want("POST", "/documents/"+id+"/draft", j{"text": "Stop", "from_date": "2026-06-19", "must_read": true, "questions": q}, 200, "")["version_id"].(string)
	r.read("E1", v, []int{1}, r.now, 409, "not signed")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1}, 400, "no_name")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1, "name": "Pat Manager", "title": "Director"}, 200, "")
	h := r.want("GET", "/readers", nil, 200, "")["documents"].([]any)[0].(j)
	if h["asked"] != 2.0 || h["read"] != 0.0 {
		t.Fatal(h)
	}
	r.read("E1", v, []int{0}, r.now, 400, "Red light?")
	r.read("E1", v, nil, r.now, 400, "Answer every question")
	r.read("E1", v, []int{1}, r.now.Add(48*time.Hour), 200, "") // a phone whose clock runs ahead
	r.read("E1", v, []int{1}, r.now, 200, "")                   // sent twice
	r.read("X9", v, []int{1}, r.now, 404, "no_person")
	if e := r.entry("2026-06-19", "E1", "Driving"); !strings.HasPrefix(e["read_at"].(string), "2026-06-19") {
		t.Fatal(e)
	}
	if e := r.entry("2026-06-19", "P1", "Driving"); e["read_by"] != "" {
		t.Fatal("a paramedic is asked", e)
	}
	r.now = r.now.AddDate(0, 0, 15)
	h = r.want("GET", "/readers", nil, 200, "")["documents"].([]any)[0].(j)
	if h["read"] != 1.0 || h["late"] != 1.0 {
		t.Fatal(h)
	}
	r.want("POST", "/versions/"+v+"/read", j{"answers": []int{1}}, 409, "nobody on the staff list")
	r.want("POST", "/versions/"+v+"/read", j{"staff_id": "D1"}, 200, "") // signed on paper
	r.want("GET", "/events", nil, 200, "read_on_paper")
	// Whoever comes later has time from their first day.
	r.want("POST", "/people", j{"staff_id": "E2", "name": "New", "level": "emt", "came": "2026-07-01"}, 200, "")
	r.want("POST", "/people", j{"staff_id": "E2", "name": "New", "level": "emt"}, 409, "taken")
	if e := r.entry("2026-07-04", "E2", "Driving"); e["read_by"] != "2026-07-15" {
		t.Fatal(e)
	}
	r.want("PUT", "/people/E2", j{"level": "emt", "active": false}, 200, "")
	if h = r.want("GET", "/readers", nil, 200, "")["documents"].([]any)[0].(j); h["asked"] != 2.0 {
		t.Fatal(h)
	}
}

func TestReviewsSubjectsFilesAndAPastedBook(t *testing.T) {
	r := start(t)
	id := r.write("policy", "Infection control", "Wash", "2025-06-30")
	r.want("PUT", "/documents/"+id, j{"kind": "policy", "title": "Infection control", "subject": "infection"}, 200, "")
	res, err := http.Post(r.web.URL+"/api/agencies/A/documents/"+id+"/draft/file?name=%3Cx%3E.pdf", "application/octet-stream", strings.NewReader("%PDF-1.4 made up"))
	r.ok(err)
	if res.Body.Close(); res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	res, err = http.Post(r.web.URL+"/api/agencies/A/documents/"+id+"/draft/file?name=x", "application/octet-stream", strings.NewReader("<p>"))
	r.ok(err)
	if res.Body.Close(); res.StatusCode != 400 {
		t.Fatal(res.Status)
	}
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1, "name": "Pat"}, 409, "changed") // the file came after
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 2, "name": "Pat"}, 200, "")
	d := r.want("GET", "/work", nil, 200, "")
	if x := d["reviews"].([]any); len(x) != 1 || x[0].(j)["version"].(j)["review_by"] != "2026-06-30" {
		t.Fatal(x)
	}
	if c := d["covered"].(j)["infection"].([]any); len(c) != 1 {
		t.Fatal(c)
	}
	v := r.want("GET", "/documents/"+id, nil, 200, "")["in_force"].(string)
	r.want("POST", "/versions/"+v+"/reviewed", j{"note": "Still right"}, 200, "")
	if x := r.want("GET", "/work", nil, 200, "")["reviews"].([]any); len(x) != 0 {
		t.Fatal(x)
	}
	for path, want := range map[string]int{"/api/v1/file?agency_id=A&version_id=" + v: 200, "/api/v1/file?agency_id=B&version_id=" + v: 404, "/api/agencies/A/files/" + v: 200, "/api/agencies/B/files/" + v: 404} {
		res, err := http.Get(r.web.URL + path)
		r.ok(err)
		if res.Body.Close(); res.StatusCode != want {
			t.Error(path, res.Status)
		}
	}
	text := "# 1.1 One\nfirst\n# 1.2 Infection control\nx\n# Three\nthird"
	if x := r.want("POST", "/import", j{"kind": "protocol", "text": text}, 200, ""); x["fresh"] != 2.0 || x["applied"] != false {
		t.Fatal(x)
	}
	r.want("POST", "/import", j{"kind": "protocol", "text": text, "apply": true}, 200, "")
	if x := r.want("POST", "/import", j{"kind": "protocol", "text": text, "apply": true}, 200, ""); x["fresh"] != 0.0 {
		t.Fatal(x)
	}
	r.want("POST", "/import", j{"kind": "protocol", "text": "no title"}, 400, "no_parts")
	if x := r.want("GET", "/work", nil, 200, "")["drafts"].([]any); len(x) != 2 {
		t.Fatal(x)
	}
	r.want("POST", "/documents/"+id+"/draft/drop", nil, 409, "no_draft")
}

func TestDispatch(t *testing.T) {
	r := start(t)
	list := `{"id":"E1","name":"Name E1","kind":"EMT"},{"id":"X1","name":"Desk","kind":"dispatcher"},{"id":"C1","name":"Name C1","kind":"CCP"}`
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/api/agencies" {
			io.WriteString(w, `{"agencies":[{"agency_id":"A","name":"Agency A","timezone":"America/Los_Angeles"}]}`)
			return
		}
		io.WriteString(w, `{"staff":[`+list+`]}`)
	}))
	defer d.Close()
	r.s.Dispatch = &server.Part{Name: "Dispatch", URL: d.URL}
	r.ok(r.s.Work(t.Context(), true))
	who := func() string { return fmt.Sprint(r.want("GET", "/people", nil, 200, "")["people"]) }
	if s := who(); !strings.Contains(s, "level:office name:Desk") || !strings.Contains(s, "level:paramedic name:Name C1") {
		t.Fatal(s)
	}
	r.want("PUT", "/people/X1", j{"level": "emt", "active": true}, 200, "")
	list = `{"id":"X1","name":"Desk","kind":"dispatcher"}`
	r.ok(r.s.Work(t.Context(), true))
	if s := who(); !strings.Contains(s, "level:emt name:Desk") || !strings.Contains(s, "active:false came:2026-06-19 in_dispatch:false level:paramedic") || !strings.Contains(s, "active:true came:2026-06-19 in_dispatch:false level:driver name:Name D1") {
		t.Fatal(s)
	}
	list = ""
	r.ok(r.s.Work(t.Context(), true))
	if s := who(); !strings.Contains(s, "active:true came:2026-06-19 in_dispatch:true level:emt name:Desk") {
		t.Fatal("an empty answer took everybody away", s)
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	r := start(t)
	id := r.write("policy", "Open", "A signed policy", "2026-06-01")
	r.want("POST", "/documents/"+id+"/draft/sign", j{"saves": 1, "name": "Pat"}, 200, "")
	r.draft(id, 0, "A secret draft", "2026-07-01", "New")
	med := r.write("protocol", "Medical", "A secret protocol", "2026-06-01")
	set := r.want("GET", "/settings", nil, 200, "")["settings"].(j)
	set["directors"] = []j{{"user_id": "MD-1", "name": "Dr. Example", "title": "MD"}}
	r.want("PUT", "/settings", j{"version": 0, "settings": set}, 200, "")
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
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "protocols", UserID: user, Name: user, May: map[string][]string{"A": may}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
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
	call("", nil, "GET", a+"/book", "", 401)
	call("X", []string{"bills.work"}, "GET", a+"/book", "", 403)
	call("e1", looks, "GET", "/api/agencies/B/book", "", 403)
	if b := call("e1", looks, "GET", a+"/book", "", 200); strings.Contains(b, "secret") || !strings.Contains(b, `"staff_id":"E1"`) {
		t.Error(b)
	}
	if b := call("e1", looks, "GET", a+"/documents/"+id, "", 200); strings.Contains(b, "secret") {
		t.Error(b)
	}
	if b := call("md-1", looks, "GET", a+"/documents/"+id, "", 200); !strings.Contains(b, "secret") {
		t.Error("the director does not see the draft")
	}
	for _, p := range []string{"/work", "/readers", "/people", "/settings", "/events"} {
		call("e1", looks, "GET", a+p, "", 403)
	}
	call("e1", looks, "POST", a+"/documents", `{"kind":"policy","title":"x"}`, 403)
	for _, p := range []string{"/draft", "/draft/file", "/draft/file/remove", "/draft/drop", "/draft/sign", "/end"} {
		body := map[string]string{"/draft": `{"text":"x","from_date":"2026-07-01"}`, "/draft/sign": `{"saves":1,"name":"Me"}`, "/end": `{"last_day":"2026-07-01","why":"x"}`}[p]
		call("e1", looks, "POST", a+"/documents/"+id+p, body, 403)
	}
	call("e1", looks, "POST", a+"/import", `{"kind":"policy","text":"# x","apply":true}`, 403)
	v := r.want("GET", "/documents/"+id, nil, 200, "")["in_force"].(string)
	call("e1", looks, "POST", a+"/versions/"+v+"/reviewed", `{}`, 403)
	call("e1", looks, "POST", a+"/versions/"+v+"/read", `{"staff_id":"P1"}`, 403)
	call("e1", looks, "POST", a+"/versions/"+v+"/read", `{"answers":[]}`, 200)
	call("HR", boss, "POST", a+"/documents/"+med+"/draft/sign", `{"saves":1,"name":"HR"}`, 403)
	call("MD-1", looks, "POST", a+"/documents/"+med+"/draft/sign", `{"saves":1}`, 200)
	call("MD-1", looks, "PUT", a+"/settings", `{}`, 403)
	// Programs come with a key, or not at all.
	q, _ := http.NewRequest("GET", web.URL+"/api/v1/book?agency_id=A", nil)
	for key, want := range map[string]int{"": 401, "wrong": 401, "right": 200} {
		r.s.Key = "right"
		q.SetBasicAuth("crew", key)
		res, err := http.DefaultClient.Do(q)
		r.ok(err)
		if res.Body.Close(); res.StatusCode != want {
			t.Error(key, res.Status)
		}
	}
}

// Every day of 14 months at a made-up agency, and a second way to say what counted: plain SQL.
func TestTheSampleAndSQLAgree(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 10, 14, 15, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	c, err := sample.Fill(t.Context(), s, 3)
	if err != nil || c.Documents < 20 || c.Reads < 200 {
		t.Fatal(c, err)
	}
	r := rand.New(rand.NewPCG(4, 4))
	docs, err := s.Docs(t.Context(), sample.Agency)
	if err != nil {
		t.Fatal(err)
	}
	for range 200 { // versions one after the other, signed on random days for random days
		d := docs[r.IntN(len(docs))]
		at := now.AddDate(0, 0, -r.IntN(300))
		s.Now = func() time.Time { return at }
		x, err := s.Docs(t.Context(), sample.Agency)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(x, func(y server.Doc) bool { return y.DocID == d.DocID })
		saves := 0
		if v := x[i].Versions[0]; v.SignedAt == nil {
			saves = v.Saves
		}
		if _, err := s.Draft(t.Context(), sample.Agency, "MD-1", d.DocID, server.Version{Saves: saves, Text: fmt.Sprint(r.Int()), From: at.AddDate(0, 0, r.IntN(40)).Format(time.DateOnly), Change: "x", MustRead: r.IntN(4) > 0}); err != nil {
			t.Fatal(err)
		}
		if r.IntN(8) > 0 {
			if err := s.Sign(t.Context(), sample.Agency, "MD-1", d.DocID, saves+1, "", "", false); err != nil {
				t.Fatal(err)
			}
		}
		if r.IntN(12) == 0 {
			if err := s.End(t.Context(), sample.Agency, "MD-1", d.DocID, at.AddDate(0, 0, r.IntN(60)).Format(time.DateOnly), "x", true); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.Now = func() time.Time { return now }
	n := 0
	for day := now.AddDate(0, 0, -425); day.Before(now.AddDate(0, 0, 45)); day = day.AddDate(0, 0, 1) {
		on := day.Format(time.DateOnly)
		l, err := s.Book(t.Context(), sample.Agency, on, "")
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, e := range l {
			if e.Version != nil {
				got = append(got, e.Version.VersionID)
			}
		}
		rows, err := s.DB.Query(t.Context(), `SELECT DISTINCT ON (v.doc_id) version_id FROM protocols.versions v JOIN protocols.docs d USING (doc_id) WHERE signed_at IS NOT NULL AND from_date<=$1 AND coalesce(last_day,'9999-01-01')>=$1 ORDER BY v.doc_id, from_date DESC, number DESC`, on)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{}
		var id string
		if _, err := pgx.ForEachRow(rows, []any{&id}, func() error { want = append(want, id); return nil }); err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatal(on, got, want)
		}
		n += len(got)
	}
	t.Log(n, "answers agree")
}
