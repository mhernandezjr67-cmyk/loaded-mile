package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/intake/care"
	"loadedmile/intake/desk"
	"loadedmile/intake/fake"
	"loadedmile/intake/pass"
)

func TestEnvelope(t *testing.T) {
	wrap := func(s string) []byte {
		return []byte(`<e:Envelope xmlns:e="x"><e:Body><SubmitDataRequest><username>a &amp; b</username><submitPayload><payloadOfXmlElement>` + s + `</payloadOfXmlElement></submitPayload><schemaVersion>3.5.1</schemaVersion></SubmitDataRequest></e:Body></e:Envelope>`)
	}
	q, err := readEnvelope(wrap("\n <EMSDataSet>\n<username>evil</username></EMSDataSet> "))
	if err != nil || q.Operation != "SubmitData" || q.Fields["username"] != "a & b" || string(q.Payload) != "<EMSDataSet>\n<username>evil</username></EMSDataSet>" {
		t.Errorf("%+v %q %v", q, q.Payload, err)
	}
	q, err = readEnvelope(wrap("&lt;EMSDataSet/&gt;"))
	if err != nil || string(q.Payload) != "<EMSDataSet/>" {
		t.Errorf("a file sent as text: %q %v", q.Payload, err)
	}
	for _, bad := range []string{"", "hello", "<a/>", "<Envelope><Body></Body></Envelope>", `<!DOCTYPE x [<!ENTITY a "b">]><Envelope><Body><SubmitData/></Body></Envelope>`, string(wrap("<a/><b/>")), string(wrap("<a>"))} {
		if q, err := readEnvelope([]byte(bad)); err == nil {
			t.Errorf("%q was taken: %+v", bad, q)
		}
	}
}

func FuzzEnvelope(f *testing.F) {
	f.Add([]byte(`<Envelope><Body><SubmitDataRequest><username>a</username><submitPayload><payloadOfXmlElement><a/></payloadOfXmlElement></submitPayload></SubmitDataRequest></Body></Envelope>`))
	f.Fuzz(func(_ *testing.T, b []byte) { readEnvelope(b) }) //nolint:errcheck // it only must not crash
}

type desks struct {
	d   *desk.Desk
	s   *Server
	url string
	set *fake.Set
}

func start(t *testing.T) *desks {
	t.Helper()
	dsn := os.Getenv("INTAKE_TEST_DB")
	if dsn == "" {
		t.Skip("INTAKE_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	d, err := desk.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, "DROP SCHEMA intake CASCADE"); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d, err = desk.Open(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	x := &desks{d: d, s: &Server{Desk: d, Door: &desk.Door{Desk: d}}, set: fake.Make(100, 9)}
	for _, a := range x.set.Agencies {
		if err := d.SaveAgency(ctx, desk.Settings{Agency: care.Agency{AgencyID: a.ID, Name: a.Name, State: "TX", StateNumbers: []string{a.Number}, TimeZone: a.Zone}}, "test"); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Receive(ctx, desk.Incoming{Channel: "upload", Sender: "test", Name: "lists", Body: a.Lists()}); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(x.s.Handler())
	x.url = srv.URL
	t.Cleanup(func() { srv.Close(); d.Close() })
	return x
}

func (x *desks) file(agency int) []byte {
	for _, f := range x.set.Files {
		if f.Agency == x.set.Agencies[agency] && (len(f.Reports) > 1 || f.Reports[0] != "") {
			return f.Body
		}
	}
	return nil
}

func (x *desks) soap(t *testing.T, user, pw, org string, body []byte) string {
	t.Helper()
	b := `<Envelope><Body><SubmitDataRequest><username>` + user + `</username><password>` + pw + `</password><organization>` + org + `</organization><requestType>SubmitData</requestType><submitPayload><payloadOfXmlElement>` +
		string(body[bytes.Index(body, []byte("?>"))+2:]) + `</payloadOfXmlElement></submitPayload><requestDataSchema>61</requestDataSchema><schemaVersion>3.5.1</schemaVersion><additionalInfo/></SubmitDataRequest></Body></Envelope>`
	r, err := http.Post(x.url+"/nemsis", "text/xml", strings.NewReader(b))
	if err != nil {
		t.Error(err)
		return ""
	}
	defer r.Body.Close()
	got, _ := io.ReadAll(r.Body)
	_, c, _ := strings.Cut(string(got), "<statusCode>")
	c, _, _ = strings.Cut(c, "<")
	return c
}

func TestSenders(t *testing.T) {
	x := start(t)
	ctx := context.Background()
	a, b := x.set.Agencies[0].ID, x.set.Agencies[1].ID
	pw, err := x.d.AddProgram(ctx, desk.Program{Username: "vendor", Kind: "sender", Agencies: []string{a}, Name: "v"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	read, err := x.d.AddProgram(ctx, desk.Program{Username: "billing", Kind: "reader", Agencies: []string{a}, Name: "b"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	want := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %s, should be %s", what, got, want)
		}
	}
	want("another agency's file", x.soap(t, "vendor", pw, b, x.file(1)), "-3")
	want("a reader may not send", x.soap(t, "billing", read, a, x.file(0)), "-1")
	want("nobody", x.soap(t, "nobody", pw, a, x.file(0)), "-1")

	// The same file from eight sides at once is one trip.
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[string]int{}
	for range 8 {
		wg.Go(func() {
			c := x.soap(t, "vendor", pw, a, x.file(0))
			mu.Lock()
			codes[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes["-11"] != 7 {
		t.Errorf("eight at once: %v", codes)
	}
	var trips, feed int
	if err := x.d.DB.QueryRow(ctx, "SELECT (SELECT count(*) FROM intake.trip), (SELECT count(*) FROM intake.feed)").Scan(&trips, &feed); err != nil || trips != 1 || feed != 1 {
		t.Errorf("%d trips, %d lines for billing, %v", trips, feed, err)
	}

	// Ten wrong tries close the door for a guesser, but not for the vendor who is in already.
	for range 10 {
		x.soap(t, "vendor", "guess", a, x.file(0))
	}
	want("the vendor still sends", x.soap(t, "vendor", pw, a, x.file(0)), "-11")
	if err := x.d.StopProgram(ctx, "vendor"); err != nil {
		t.Fatal(err)
	}
	want("stopped at once", x.soap(t, "vendor", pw, a, x.file(0)), "-1")

	// Passwords do not travel in the clear.
	x.s.BehindHTTPS = true
	r, err := http.Post(x.url+"/nemsis", "text/xml", strings.NewReader("<Envelope/>"))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Errorf("a request without HTTPS got %d", r.StatusCode)
	}
}

func TestChartingsDoor(t *testing.T) {
	x := start(t)
	ctx := context.Background()
	a, b := x.set.Agencies[0].ID, x.set.Agencies[1].ID
	pw, err := x.d.AddProgram(ctx, desk.Program{Username: "billing", Kind: "reader", Agencies: []string{a}, Name: "b"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 1} {
		if _, err := x.d.Receive(ctx, desk.Incoming{Channel: "upload", Sender: "t", Name: "t", Body: x.file(i)}); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method, path, token string, body any, out any) int {
		t.Helper()
		j, _ := json.Marshal(body)
		r, _ := http.NewRequest(method, x.url+path, bytes.NewReader(j))
		r.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode
	}
	if c := call("POST", "/api/v1/sign-in", "", map[string]string{"user_id": "billing", "pin": "wrong", "device_id": "x"}, nil); c != 401 {
		t.Errorf("a wrong password got %d", c)
	}
	var in struct{ Token string }
	if c := call("POST", "/api/v1/sign-in", "", map[string]string{"user_id": "billing", "pin": pw, "device_id": "x"}, &in); c != 200 || in.Token == "" {
		t.Fatalf("sign in: %d", c)
	}
	var l struct {
		Trips []struct {
			TripID string `json:"trip_id"`
			Seq    int64  `json:"last_seq"`
		}
	}
	if c := call("GET", "/api/v1/agencies/"+a+"/trips?after_seq=0&status=finished", in.Token, nil, &l); c != 200 || len(l.Trips) != 1 {
		t.Fatalf("list: %d %+v", c, l)
	}
	var doc map[string]any
	if c := call("GET", "/api/v1/agencies/"+a+"/trips/"+l.Trips[0].TripID, in.Token, nil, &doc); c != 200 || doc["service_date"] == nil {
		t.Errorf("trip: %d %v", c, doc)
	}
	if c := call("GET", "/api/v1/agencies/"+b+"/trips", in.Token, nil, nil); c != 403 {
		t.Errorf("another agency's list got %d", c)
	}
	if c := call("GET", "/api/v1/agencies/"+a+"/trips", "nothing", nil, nil); c != 401 {
		t.Errorf("no token got %d", c)
	}
}

// Every address asks for a pass, and a pass for one agency opens no other.
func TestPass(t *testing.T) {
	x := start(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	file := t.TempDir() + "/keys"
	if err := os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	x.s.Keys = pass.FromEnv("intake")
	h := x.s.Handler()
	a, b := x.set.Agencies[0].ID, x.set.Agencies[1].ID
	do := func(method, path, body string, may map[string][]string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if may != nil {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "intake", UserID: "u", Name: "U", May: may, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	look, work, all := map[string][]string{a: {"trips.look"}}, map[string][]string{a: {"trips.look", "trips.work"}}, map[string][]string{"*": {"trips.look", "trips.work"}}
	for _, x := range []struct {
		method, path, body string
		work, every        bool
	}{
		{"GET", "/v1/agencies/%s", "", false, false}, {"GET", "/v1/agencies/%s/runs", "", false, false}, {"GET", "/v1/agencies/%s/files", "", false, false}, {"GET", "/v1/agencies/%s/summary", "", false, false},
		{"GET", "/v1/agencies/%s/messages", "", false, false}, {"GET", "/v1/agencies/%s/trips", "", false, false}, {"GET", "/v1/agencies/%s/feed", "", false, false},
		{"PUT", "/v1/agencies/%s/staff", `{"staff":[]}`, true, false}, {"PUT", "/v1/agencies/%s/places", `{"places":[]}`, true, false}, {"PUT", "/v1/agencies/%s/runs", `{"runs":[]}`, true, false},
		{"POST", "/v1/agencies/%s/files", "x", true, false}, {"PUT", "/v1/agencies/%s", `{"name":"x","state":"TX","time_zone":"America/Chicago"}`, true, true}, {"GET", "/v1/programs", "", true, true},
	} {
		path := func(id string) string {
			if strings.Contains(x.path, "%s") {
				return fmt.Sprintf(x.path, id)
			}
			return x.path
		}
		for _, c := range []struct {
			who  string
			may  map[string][]string
			id   string
			want bool
		}{{"nobody", nil, a, false}, {"a looker", look, a, !x.work}, {"a worker", work, a, !x.every}, {"a worker elsewhere", work, b, false}, {"the owner", all, b, true}} {
			got := do(x.method, path(c.id), x.body, c.may)
			if (got == 200) != c.want || got >= 500 {
				t.Errorf("%s %s as %s: %d", x.method, path(c.id), c.who, got)
			}
		}
	}
	if c := do("GET", "/healthz", "", nil); c != 200 {
		t.Errorf("healthz: %d", c)
	}
}

func TestAloneStaysAlone(t *testing.T) {
	h := alone(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	for _, x := range []struct {
		host, from, origin string
		want               int
	}{{"127.0.0.1:8330", "127.0.0.1:5", "", 200}, {"localhost:8330", "[::1]:5", "http://localhost:8330", 200}, {"evil.example", "127.0.0.1:5", "", 403}, {"127.0.0.1:8330", "10.0.0.9:5", "", 403}, {"127.0.0.1:8330", "127.0.0.1:5", "http://evil.example", 403}} {
		r := httptest.NewRequest("POST", "/v1/x", nil)
		r.Host, r.RemoteAddr = x.host, x.from
		if x.origin != "" {
			r.Header.Set("Origin", x.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != x.want {
			t.Errorf("%+v got %d", x, w.Code)
		}
	}
}

// Text no database can keep is the caller's mistake, not ours.
func TestZeroBytes(t *testing.T) {
	x := start(t)
	a := x.set.Agencies[0].ID
	for _, c := range [][3]string{{"GET", "/v1/agencies/" + a + "/trips/a%00b", ""}, {"GET", "/v1/agencies/" + a + "/trips?find=%00", ""}, {"GET", "/v1/agencies/" + a + "/trips?find=%ff", ""}, {"PUT", "/v1/agencies/" + a + "/staff", `{"staff":[{"name":"a\u0000b","numbers":["1"]}]}`},
		{"PUT", "/v1/agencies/" + a + "/runs", `{"runs":[{"run_number":"a\u0000","date":"2026-01-01"}]}`}, {"POST", "/v1/agencies/" + a + "/runs/excuse", `{"run_key":"x","reason":"\u0000"}`}, {"GET", "/v1/agencies/" + a + "/feed?after=99999999999999999999", ""}} {
		r, _ := http.NewRequest(c[0], x.url+c[1], strings.NewReader(c[2]))
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Errorf("%s %s got %d", c[0], c[1], resp.StatusCode)
		}
	}
}
