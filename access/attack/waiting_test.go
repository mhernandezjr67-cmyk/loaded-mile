package attack

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/access/gate"
	"loadedmile/access/pass"
)

// The first page counts what waits in each part. A number must never tell somebody about an agency that is
// not theirs, and never be a guess.
func TestWhatWaitsIsCountedForTheirOwnAgenciesOnly(t *testing.T) {
	o := open(t)
	all, err := gate.Parts()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	asked, passes := []string{}, []*pass.Pass{}
	me, work := `{"agencies":[{"agency_id":"BAY"},{"agency_id":"CFA"},{"agency_id":"MESA"}]}`, map[string]string{"BAY": `{"work":[1,2,3]}`, "CFA": `{"work":[1,1,1,1,1,1,1]}`, "MESA": `{"work":null}`}
	status, part := map[string]int{}, "privacy"
	behind := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := pass.Check(r.Header.Get(pass.Header), part, r, o.keys, o.clock())
		if err != nil {
			w.WriteHeader(401)
			io.WriteString(w, `{"code":"no_pass"}`)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		asked, passes = append(asked, r.URL.Path), append(passes, p)
		if strings.HasSuffix(r.URL.Path, "/me") {
			io.WriteString(w, me)
			return
		}
		id := strings.Split(r.URL.Path, "/")[3]
		if s := status[id]; s != 0 {
			w.WriteHeader(s)
		}
		io.WriteString(w, work[id])
	}))
	defer behind.Close()
	u, _ := url.Parse(behind.URL)
	made := func(id string) *gate.Gate {
		g, err := gate.New(&gate.Gate{Part: all[id], Door: o.d, To: u, Site: "http://x", Hub: o.hub, From: func(*http.Request) string { return "" }})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := made("privacy")
	count := func(who string) string {
		t.Helper()
		w, err := o.d.Lookup(t.Context(), who)
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		asked, passes = []string{}, []*pass.Pass{}
		mu.Unlock()
		n, ok := g.Waiting(t.Context(), w, nil, make(chan struct{}, 4))
		return fmt.Sprint(n, ok)
	}
	is := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	is("the owner", count("owner"), "10 true")
	is("a biller of one agency", count("part-biller"), "3 true")
	if slices.ContainsFunc(asked, func(s string) bool { return strings.Contains(s, "CFA") || strings.Contains(s, "MESA") }) {
		t.Error("another agency was asked about:", asked)
	}
	is("a dispatcher, whose job has no papers", count("dispatcher"), "0 true")
	if len(asked) != 1 {
		t.Error("a dispatcher's count asked for", asked)
	}

	// Emergency access is for one record, written down. It does not widen a count.
	o.must("INSERT INTO emergencies (emergency_id, user_id, agency_id, reason, starts_at, ends_at) VALUES ('E1', 'dispatcher', 'CFA', 'A crew is waiting for an address', $1, $2)", o.clock(), o.clock().Add(time.Hour))
	if w, err := o.d.Lookup(t.Context(), "dispatcher"); err != nil || len(w.Emergencies) != 1 {
		t.Fatal("the emergency is not open, so this shows nothing:", err)
	}
	paper, list := g, work
	g, part, work = made("quality"), "quality", map[string]string{"BAY": `{"counts":{"waiting":4}}`, "CFA": `{"counts":{"waiting":9}}`, "MESA": `{"counts":{"waiting":1}}`}
	is("charts to review, for the owner", count("owner"), "14 true")
	is("in an emergency", count("dispatcher"), "0 true")
	for _, p := range passes {
		if p.Can("trips.look", "CFA") {
			t.Error("the pass for a count carried the emergency")
		}
	}
	for _, bad := range []string{`{"counts":{"waiting":-1}}`, `{"counts":{"waiting":1.5}}`, `{"counts":{"waiting":"9"}}`, `{"counts":9}`, `{"counts":{"waiting":99999999999999999999}}`} {
		work["CFA"] = bad
		if got := count("owner"); !strings.HasSuffix(got, "false") {
			t.Errorf("%s was counted as %s", bad, got)
		}
	}
	g, part, work = paper, "privacy", list

	// What cannot be counted has no number at all.
	for what, x := range map[string]struct {
		status int
		body   string
	}{"an error": {500, `{"work":[1]}`}, "not JSON": {200, "<html>"}, "half an answer": {200, `{"work":[1,`}, "no list": {200, `{"other":[]}`}, "a word for a list": {200, `{"work":"many"}`}, "nothing": {200, ""}, "the sign-in's own page": {401, "{}"}} {
		mu.Lock()
		was := work["CFA"]
		work["CFA"], status["CFA"] = x.body, x.status
		mu.Unlock()
		if got := count("owner"); !strings.HasSuffix(got, "false") {
			t.Errorf("%s was counted as %s", what, got)
		}
		mu.Lock()
		work["CFA"], status["CFA"] = was, 0
		mu.Unlock()
	}
	status["CFA"] = 404 // it does not know the agency any more
	is("an agency the part does not know", count("owner"), "3 true")
	delete(status, "CFA")

	// A part that was broken into names agencies to make the gate ask odd addresses.
	me = `{"agencies":[{"agency_id":"../../v1/breaches"},{"agency_id":"BAY?x="},{"agency_id":""},{"agency_id":7},"BAY",{"agency_id":"BAY"}]}`
	is("odd names", count("owner"), "3 true")
	if len(asked) != 2 {
		t.Error("odd addresses were asked:", asked)
	}
	many := []string{}
	for i := range gate.MostAgencies + 1 {
		many = append(many, fmt.Sprintf(`{"agency_id":"A%d"}`, i))
	}
	me = `{"agencies":[` + strings.Join(many, ",") + `]}`
	if got := count("owner"); !strings.HasSuffix(got, "false") || len(asked) != 1 {
		t.Errorf("too many agencies: %s after %d questions", got, len(asked))
	}
	behind.Close()
	if got := count("owner"); got != "0 false" {
		t.Error("a part that is down:", got)
	}
}

func TestThePageOfWhatWaits(t *testing.T) {
	o := open(t)
	want(t, "signed out", o.browser().data("GET", o.hub+"/waiting", ""), 200, "Sign in")
	b := o.in("biller")
	before := o.reached()
	want(t, "a biller", b.data("GET", o.hub+"/waiting", ""), 200, `"workspace":2`, `"mailroom":1`)
	after := o.reached()
	if after == before {
		t.Fatal("no part was asked")
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { want(t, "again", b.data("GET", o.hub+"/waiting", ""), 200, `"workspace":2`) })
	}
	wg.Wait()
	if n := o.reached() - after; n != 0 {
		t.Errorf("twenty more looks asked the parts %d times", n)
	}
	r := o.in("dispatcher").data("GET", o.hub+"/waiting", "")
	want(t, "a dispatcher", r, 200, `"waiting":{}`)
	if n := o.count("SELECT count(*) FROM access_log WHERE action IN ('look','list') AND part IN ('workspace','mailroom')"); n != 0 {
		t.Errorf("a count was written down as %d looks at patients", n)
	}
	// A browser that hurries away leaves nobody else waiting.
	if r.has("Secret") {
		t.Error("a patient's name came with a count")
	}
}
