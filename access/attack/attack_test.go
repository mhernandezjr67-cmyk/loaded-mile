package attack

import (
	"context"
	"encoding/csv"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/access/door"
	"loadedmile/access/gate"
	"loadedmile/access/pass"
)

func TestGuessing(t *testing.T) {
	o := open(t)
	b := o.browser()
	good := o.code("biller")
	answers := []string{}
	for _, x := range [][3]string{{"biller", "wrong wrong wrong", good}, {"biller", password, "000000"}, {"nobody", password, good}, {"biller", password, ""}} {
		r := b.try(x[0], x[1], x[2])
		want(t, "a wrong sign-in", r, 401, "That did not match")
		answers = append(answers, strings.ReplaceAll(r.body, x[0]+"@", "X@"))
	}
	if answers[0] != answers[1] || answers[1] != answers[2] {
		t.Error("the answer tells a thief which part was wrong, or that the person exists")
	}
	want(t, "the fourth", b.try("biller", "x", "1"), 401)
	want(t, "the fifth", b.try("biller", "x", "1"), 401)
	want(t, "the sixth, with everything right", b.try("biller", password, o.code("biller")), 429, "Too many tries")
	for range 5 {
		b.try("nobody", "x", "1")
	}
	want(t, "a person who does not exist is locked the same way", b.try("nobody", "x", "1"), 429)
	o.wait(16 * time.Minute)
	want(t, "after the wait", b.try("biller", password, o.code("biller")), 200)

	// Many at the same moment must not slip past the count.
	o2, before := o.browser(), o.count("SELECT count(*) FROM access_log WHERE action = 'sign_in_failed' AND user_id = 'auditor'")
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() { o2.try("auditor", "guess guess", "123456") })
	}
	wg.Wait()
	if n := o.count("SELECT count(*) FROM access_log WHERE action = 'sign_in_failed' AND user_id = 'auditor'") - before; n > 5 {
		t.Errorf("%d guesses were checked at once", n)
	}
}

func TestAStrangerCannotLockSomeoneOut(t *testing.T) {
	o := open(t)
	b := o.in("biller")
	thief := o.browser()
	thief.address = "203.0.113.9"
	for range 12 {
		thief.try("biller", "guess", "123456")
	}
	b.data("POST", o.hub+"/_access/out", "")
	want(t, "the real person, on their own browser", b.try("biller", password, o.code("biller")), 200, "Hello")
}

func TestAnAddressThatTriesEveryone(t *testing.T) {
	o := open(t)
	b := o.browser()
	b.address = "203.0.113.9"
	for i := range 30 {
		b.try(say("person%d", i), "guess", "123456")
	}
	want(t, "the next one from there", b.try("owner", password, o.code("owner")), 429)
	if err := o.d.Watch(t.Context()); err != nil {
		t.Fatal(err)
	}
	want(t, "the alert", o.in("owner").page(o.hub+"/alerts"), 200, "wrong sign-ins in 10 minutes")
}

func TestACodeWorksOnce(t *testing.T) {
	o := open(t)
	code := o.code("biller")
	want(t, "first", o.browser().try("biller", password, code), 200)
	want(t, "again, seen over a shoulder", o.browser().try("biller", password, code), 401)
	o.wait(5 * time.Minute)
	want(t, "an old one", o.browser().try("biller", password, code), 401)
}

func TestSessionsEnd(t *testing.T) {
	o := open(t)
	trip := o.sites["workspace"] + "/api/trips/BAY/T1"
	b := o.into("biller", "workspace")
	want(t, "at work", b.data("GET", trip, ""), 200, "Secret, Patient")
	for range 4 { // a page that refreshes itself is not a person
		o.wait(4 * time.Minute)
		b.data("GET", o.sites["workspace"]+"/_access/ping", "")
	}
	want(t, "after 16 minutes without use", b.data("GET", trip, ""), 401)

	b = o.into("biller", "workspace")
	for range 80 {
		o.wait(10 * time.Minute)
		if b.data("POST", o.sites["workspace"]+"/_access/ping", "").code != 200 {
			break
		}
	}
	want(t, "after half a day, used or not", b.data("GET", trip, ""), 401)

	b = o.into("biller", "workspace")
	jar := b.c.Jar
	b.data("POST", o.sites["workspace"]+"/_access/out", "")
	old := o.browser()
	old.c.Jar = jar
	want(t, "the old cookie after signing out", old.data("GET", trip, ""), 401)
	want(t, "and at the first page", old.page(o.hub+"/people"), 200, "Sign in")
	if n := o.count("SELECT count(*) FROM access.sessions"); n != 0 {
		t.Errorf("%d sessions are left", n)
	}
}

func TestSomeoneWhoLeaves(t *testing.T) {
	o := open(t)
	b, d, boss := o.into("biller", "workspace"), o.into("dispatcher", "dispatch"), o.in("owner")
	trip := o.sites["workspace"] + "/api/trips/BAY/T1"
	want(t, "before", b.data("GET", trip, ""), 200)
	want(t, "a slip", boss.form(o.hub+"/people/biller", url.Values{"do": {"remove"}, "confirm": {"bill"}}), 400, "exactly")
	want(t, "removed", boss.form(o.hub+"/people/biller", url.Values{"do": {"remove"}, "confirm": {"biller"}}), 200, "Removed")
	want(t, "the very next click", b.data("GET", trip, ""), 401)
	if n := o.count("SELECT count(*) FROM access.sessions WHERE user_id = 'biller'"); n != 0 {
		t.Errorf("%d of their sessions are left", n)
	}
	want(t, "signing in again", o.browser().try("biller", password, "123456"), 401)
	b.form(o.hub+"/forgot", url.Values{"email": {"biller@sample.example"}})
	time.Sleep(100 * time.Millisecond)
	if n := o.count("SELECT count(*) FROM access.links WHERE user_id = 'biller'"); n != 0 {
		t.Error("someone who left can still get a link")
	}
	// A job that is taken away counts from the next click too.
	board := o.sites["dispatch"] + "/api/agencies/BAY/board"
	want(t, "before", d.data("GET", board, ""), 200)
	want(t, "new job", boss.form(o.hub+"/people/dispatcher", url.Values{"do": {"jobs"}, "role": {"crew"}, "agency_id": {"BAY"}}), 200)
	want(t, "the very next click", d.data("GET", board, ""), 403)
	want(t, "the name stays in the log", boss.page(o.hub+"/log?user_id=biller"), 200, "The biller")
}

func TestAnotherAgency(t *testing.T) {
	o := open(t)
	b := o.into("dispatcher", "dispatch")
	at := o.sites["dispatch"]
	want(t, "their own", b.data("GET", at+"/api/agencies/BAY/board", ""), 200, "Secret, Patient")
	n := o.reached()
	for _, p := range []string{"/api/agencies/CFA/board", "/api/agencies/MESA/trips/T1", "/api/agencies/bay/board", "/api/agencies/*/board", "/api/agencies/BAY%2F..%2FCFA/board", "/api/agencies/BAY/../CFA/board", "/api/agencies//CFA/board", "/api/agencies/CFA%00/board", "/api/agencies/CFA;BAY/board",
		"/api/agencies/%43FA/board", "/api/agencies/CFA/board?agency_id=BAY", "/API/agencies/CFA/board", "/api/agencies/CFA/board/", "/api/agencies/BAY/trips/..%2F..%2FCFA%2Ftrips%2FT1", "/x/../api/agencies/CFA/board"} {
		if r := b.data("GET", at+p, ""); r.code < 400 || r.has("Secret") {
			t.Errorf("%s came through: %d %s", p, r.code, r.body)
		}
	}
	for _, p := range []string{"/api/agencies/CFA/trips", "/api/agencies/CFA/trips/T1/cancel"} {
		want(t, "POST "+p, b.data("POST", at+p, "{}"), 403)
	}
	want(t, "a method that is not on the list", b.data("DELETE", at+"/api/agencies/BAY/trips/T1", ""), 404)
	want(t, "a method in a header", b.data("POST", at+"/api/agencies/BAY/board", "", "X-HTTP-Method-Override", "GET"), 404)
	want(t, "the program's own address", b.data("POST", at+"/api/agencies/BAY/trips/T1/claim", `{"claim_id":"X"}`), 404)
	if o.reached() != n {
		t.Errorf("%d of them reached the part", o.reached()-n)
	}
	if r := b.data("GET", at+"/api/agencies", ""); !r.has("BAY") || r.has("CFA") || r.has("MESA") {
		t.Errorf("the list of agencies: %s", r.body)
	}
	if n := o.count("SELECT count(*) FROM access_log WHERE action = 'refused' AND user_id = 'dispatcher'"); n < 5 {
		t.Errorf("only %d were written down", n)
	}
	if err := o.d.Watch(t.Context()); err != nil {
		t.Fatal(err)
	}
	want(t, "the alert", o.in("owner").page(o.hub+"/alerts"), 200, "The dispatcher was turned away")
}

func TestAPartThatMixesAgencies(t *testing.T) {
	o := open(t)
	b := o.in("part-biller")
	want(t, "the page with every agency's totals", b.page(o.sites["app"]+"/"), 403, "Not part of your job")
	want(t, "the work screen, which keeps to the pass", o.into("part-biller", "workspace").data("GET", o.sites["workspace"]+"/api/inbox", ""), 200)
	if ids, all := must(pass.Check(o.last().Header.Get(pass.Header), "workspace", o.last(), o.keys, o.clock())).Agencies("trips.look"); all || !slices.Equal(ids, []string{"BAY"}) {
		t.Errorf("the pass says %v %v", ids, all)
	}
	want(t, "another agency's trip", b.data("GET", o.sites["workspace"]+"/api/trips/CFA/T1", ""), 401)

	// The same person, when the work screen does not check passes: nothing is shown.
	o = open(t)
	o.keeps = false
	b = o.into("part-biller", "workspace")
	want(t, "a work screen that would show everything", b.data("GET", o.sites["workspace"]+"/api/inbox", ""), 403)
	want(t, "a mailroom that would show everything", o.into("part-biller", "mailroom").data("GET", o.sites["mailroom"]+"/api/documents", ""), 403)
	want(t, "to someone with every agency it is fine", o.into("biller", "workspace").data("GET", o.sites["workspace"]+"/api/inbox", ""), 200)
}

func TestCookiesOfTheSignInStayOurs(t *testing.T) {
	o := open(t)
	b := o.into("biller", "workspace")
	u, _ := url.Parse(o.sites["workspace"])
	before := map[string]string{}
	for _, c := range b.c.Jar.Cookies(u) {
		before[c.Name] = c.Value
	}
	want(t, "a part that plants cookies", b.data("GET", o.sites["workspace"]+"/", ""), 200)
	got := map[string]string{}
	for _, c := range b.c.Jar.Cookies(u) {
		got[c.Name] = c.Value
	}
	if got["lm_clients"] != "planted" {
		t.Error("a part may keep a cookie of its own")
	}
	if maps.Copy(before, map[string]string{"lm_clients": "planted"}); !maps.Equal(before, got) || got["lm_in"] == "planted" {
		t.Errorf("the sign-in's cookies changed from %v to %v", before, got)
	}
	want(t, "and still works after", b.data("GET", o.sites["workspace"]+"/api/inbox", ""), 200)
	if c := o.last().Header.Get("Cookie"); c != "lm_clients=planted" {
		t.Errorf("the part was sent %q", c)
	}
}

func must(p *pass.Pass, err error) *pass.Pass {
	if err != nil {
		panic(err)
	}
	return p
}

func TestForgedNames(t *testing.T) {
	o := open(t)
	b := o.into("dispatcher", "dispatch")
	p := pass.Sign(pass.Pass{Part: "dispatch", UserID: "owner"}, "X", o.d.Keys.Sign)
	want(t, "with made-up headers", b.data("GET", o.sites["dispatch"]+"/api/agencies/BAY/board", "", "X-User-Id", "owner", "x-user-id", "owner", pass.Header, p, "Authorization", "Bearer stolen", "X-Forwarded-For", "127.0.0.1", "Connection", "X-User-Id, X-Loaded-Mile-Pass"), 200)
	h := o.last().Header
	if h.Get("X-User-Id") != "DSP-1" || len(h.Values("X-User-Id")) != 1 || h.Get("Authorization") != "" {
		t.Errorf("the part was told %v", h)
	}
	if got := must(pass.Check(h.Get(pass.Header), "dispatch", o.last(), o.keys, o.clock())); got.UserID != "DSP-1" || got.Name != "The dispatcher" {
		t.Errorf("the pass says %+v", got)
	}
	if c := h.Get("Cookie"); c != "lm_clients=planted" {
		t.Errorf("our cookies went to the part: %s", c)
	}
	want(t, "no cookie at all", o.browser().data("GET", o.sites["dispatch"]+"/api/agencies/BAY/board", "", "X-User-Id", "owner", pass.Header, p), 401)
	// Who decided on a paper is who is signed in, whatever was typed.
	m := o.into("biller", "mailroom")
	r := m.data("POST", o.sites["mailroom"]+"/api/documents/d-1/decision", `{"action":"handled","by":"The owner","BY":"The owner"}`)
	want(t, "a signed decision", r, 200, `"by":"The biller (biller)"`)
	if r.has("The owner") {
		t.Error("someone else's name went through")
	}
}

func TestPasses(t *testing.T) {
	o := open(t)
	o.into("biller", "workspace").data("GET", o.sites["workspace"]+"/api/trips/BAY/T1", "")
	r := o.last()
	text, now := r.Header.Get(pass.Header), o.clock()
	ok := func(name string, good bool, err error) {
		if (err == nil) != good {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := pass.Check(text, "workspace", r, o.keys, now)
	ok("as it was made", true, err)
	_, err = pass.Check(text, "dispatch", r, o.keys, now)
	ok("at another part", false, err)
	_, err = pass.Check(text, "workspace", r, o.keys, now.Add(time.Minute))
	ok("a minute later", false, err)
	other := r.Clone(t.Context())
	other.URL.Path = "/api/trips/CFA/T1"
	_, err = pass.Check(text, "workspace", other, o.keys, now)
	ok("for another trip", false, err)
	other = r.Clone(t.Context())
	other.Method = "POST"
	_, err = pass.Check(text, "workspace", other, o.keys, now)
	ok("for a change", false, err)
	f := strings.Split(text, ".")
	for i := range f {
		g := slices.Clone(f)
		g[i] = g[i][:len(g[i])/2] + "A" + g[i][len(g[i])/2+1:]
		if g[i] == f[i] {
			g[i] = "B" + g[i][1:]
		}
		_, err = pass.Check(strings.Join(g, "."), "workspace", r, o.keys, now)
		ok("with a letter changed", false, err)
	}
	_, err = pass.Check(text, "workspace", r, pass.Keys{}, now)
	ok("without a key", false, err)
	mine, err := os.ReadFile("../pass/pass.go")
	if err != nil {
		t.Fatal(err)
	}
	copies, _ := filepath.Glob("../../*/pass/pass.go")
	inside, _ := filepath.Glob("../../*/internal/pass/pass.go")
	// The first words may say where a copy is from. From the package line on, all is the same.
	code := func(b []byte) string { _, x, _ := strings.Cut(string(b), "\npackage pass\n"); return x }
	if code(mine) == "" {
		t.Fatal("pass.go has no package line")
	}
	for _, file := range append(copies, inside...) {
		if copied, err := os.ReadFile(file); err != nil || code(mine) != code(copied) {
			t.Errorf("%s is not the same as pass/pass.go any more: %v", file, err)
		}
	}
}

func TestRaisingYourOwnJob(t *testing.T) {
	o := open(t)
	me := func(role, agency string) url.Values {
		return url.Values{"do": {"jobs"}, "role": {role}, "agency_id": {agency}}
	}
	add := func(email, role, agency string) url.Values {
		return url.Values{"name": {"New Person"}, "email": {email}, "role": {role}, "agency_id": {agency}}
	}
	for _, who := range []string{"biller", "dispatcher", "crew", "auditor"} {
		b := o.in(who)
		want(t, who+" opens people", b.page(o.hub+"/people"), 403)
		want(t, who+" adds an owner", b.form(o.hub+"/people", add("x@example.com", "owner", "*")), 403)
		want(t, who+" raises themself", b.form(o.hub+"/people/"+who, me("owner", "*")), 403)
	}
	m := o.in("manager")
	want(t, "a manager adds a dispatcher", m.form(o.hub+"/people", add("new@example.com", "dispatcher", "BAY")), 200, "Added")
	for _, x := range [][2]string{{"owner", "*"}, {"biller", "BAY"}, {"agency_manager", "BAY"}, {"auditor", "BAY"}, {"dispatcher", "CFA"}, {"crew", "*"}, {"boss", "BAY"}} {
		if r := m.form(o.hub+"/people", add("y@example.com", x[0], x[1])); r.code < 400 {
			t.Errorf("a manager gave the job %v", x)
		}
	}
	want(t, "a manager raises themself", m.form(o.hub+"/people/manager", me("owner", "*")), 403, "Someone else")
	want(t, "a manager raises their dispatcher", m.form(o.hub+"/people/dispatcher", me("owner", "*")), 403)
	for _, x := range []string{"owner", "biller", "mesa-crew", "no-such-person"} { // hidden and missing look alike
		want(t, "a manager opens "+x, m.page(o.hub+"/people/"+x), 404, "no such person, or they are not yours")
		want(t, "a manager removes "+x, m.form(o.hub+"/people/"+x, url.Values{"do": {"remove"}, "confirm": {x}}), 404)
		want(t, "a manager takes over "+x, m.form(o.hub+"/people/"+x, url.Values{"do": {"invite"}}), 404)
	}
	boss := o.in("owner")
	want(t, "an owner changes their own job", boss.form(o.hub+"/people/owner", me("crew", "BAY")), 403)
	want(t, "an owner removes the other owner", boss.form(o.hub+"/people/owner2", url.Values{"do": {"remove"}, "confirm": {"owner2"}}), 200)
	if err := o.sql("access_app", "DELETE FROM grants WHERE role = 'owner'"); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Errorf("the last owner could be taken away: %v", err)
	}
	want(t, "a new owner", boss.form(o.hub+"/people", add("boss@example.com", "owner", "*")), 200)
	want(t, "is told to the owners", boss.page(o.hub+"/alerts"), 200, "The owner made New Person an owner")
}

func TestChangesNeedACodeTypedLately(t *testing.T) {
	o := open(t)
	b := o.in("owner")
	o.wait(11 * time.Minute)
	b.data("POST", o.hub+"/_access/ping", "")
	f := url.Values{"name": {"N"}, "email": {"n@example.com"}, "role": {"crew"}, "agency_id": {"BAY"}}
	want(t, "someone at an open screen", b.form(o.hub+"/people", f), 403, "That code did not work")
	f.Set("code", o.code("owner"))
	want(t, "with a code", b.form(o.hub+"/people", f), 200, "Added")
}

func TestOtherWebSites(t *testing.T) {
	o := open(t)
	b := o.into("dispatcher", "dispatch")
	n := o.reached()
	post := o.sites["dispatch"] + "/api/agencies/BAY/trips/T1/cancel"
	want(t, "a form on another site", b.do("POST", post, "{}", "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate"), 403)
	want(t, "a page of another part", b.do("POST", post, "{}", "Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "cors"), 403)
	want(t, "an older browser", b.do("POST", post, "{}", "Origin", o.sites["workspace"]), 403)
	want(t, "the sign-out", b.do("POST", o.sites["dispatch"]+"/_access/out", "", "Sec-Fetch-Site", "cross-site"), 403)
	want(t, "the people page", o.in("owner").do("POST", o.hub+"/people/biller", "do=remove&confirm=biller", "Content-Type", "application/x-www-form-urlencoded", "Sec-Fetch-Site", "cross-site"), 403)
	if o.reached() != n {
		t.Error("something reached the part")
	}
	want(t, "the real page still works", b.data("POST", post, "{}"), 200)
}

func TestTheWayInCannotBeBorrowed(t *testing.T) {
	o := open(t)
	b := o.in("biller")
	b.c.CheckRedirect = nil
	who, err := o.d.Session(t.Context(), cookie(b, o.hub, "lm_in"), false)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fresh := func(part, state string) string { c, _ := o.d.Carry(ctx, who, part, state); return c }
	arrive := func(name, code, part, state string, good bool) {
		if _, err := o.d.Arrive(ctx, code, part, state); (err == nil) != good {
			t.Errorf("%s: %v", name, err)
		}
	}
	c := fresh("workspace", "S")
	arrive("the first time", c, "workspace", "S", true)
	arrive("the second time", c, "workspace", "S", false)
	arrive("at another part", fresh("workspace", "S"), "mailroom", "S", false)
	arrive("in another browser", fresh("workspace", "S"), "workspace", "other", false)
	arrive("in a browser that never asked", fresh("workspace", ""), "workspace", "", false)
	c = fresh("workspace", "S")
	o.wait(31 * time.Second)
	arrive("late", c, "workspace", "S", false)

	for _, to := range []string{"https://evil.example/", "//evil.example/", "/\\evil.example", "javascript:alert(1)", "/_access/out", "http:evil", "/\t/evil.example"} {
		if got := gate.Inside(to); got != "/" {
			t.Errorf("%q leads to %q", to, got)
		}
	}
	r := o.browser().form(o.hub+"/signin", url.Values{"email": {"biller@sample.example"}, "password": {password}, "code": {o.code("biller")}, "next": {"https://evil.example/"}})
	if r.at.String() != o.hub+"/" {
		t.Errorf("a sign-in ended at %s", r.at)
	}
}

func cookie(b *browser, at, name string) string {
	u, _ := url.Parse(at)
	for _, c := range b.c.Jar.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func TestLinks(t *testing.T) {
	o := open(t)
	boss := o.in("owner")
	boss.form(o.hub+"/people", url.Values{"user_id": {"newby"}, "name": {"New By"}, "email": {"newby@sample.example"}, "role": {"biller"}, "agency_id": {"BAY"}})
	at := o.letter("newby")
	u, _ := url.Parse(at)
	token := u.Query().Get("link")
	b := o.browser()
	r := b.page(at)
	want(t, "the page", r, 200, "Connect your phone", "New By")
	set := func(link, pw, code string) reply {
		return b.form(o.hub+"/set", url.Values{"link": {link}, "password": {pw}, "code": {code}})
	}
	l, err := o.d.Link(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	code := func() string { return door.TOTP(l.Secret, o.clock().Unix()/30) }
	for pw, why := range map[string]string{"short": "12 characters", "aaaaaaaaaaaaaaaa": "easy to guess", "password12345": "Many people", "newby newby1": "your own name"} {
		want(t, pw, set(token, pw, code()), 400, why)
	}
	want(t, "a wrong code", set(token, password, "000000"), 400, "did not match")
	want(t, "all right", set(token, password, code()), 200, "Save your spare codes")
	want(t, "the link again", set(token, password, code()), 410, "has been used")

	// Forgotten password: the letter alone is not enough.
	b.form(o.hub+"/forgot", url.Values{"email": {"newby@sample.example"}})
	r2 := b.form(o.hub+"/forgot", url.Values{"email": {"nobody@sample.example"}})
	want(t, "someone who does not exist gets the same words", r2, 200, "If that email has a sign-in here")
	for range 50 {
		if o.count("SELECT count(*) FROM access.links WHERE user_id = 'newby'") == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	u, _ = url.Parse(o.letter("newby"))
	token = u.Query().Get("link")
	want(t, "a thief with the email but no phone", set(token, "another fine password", "123456"), 400, "did not work")
	want(t, "ten guesses at the code", func() (r reply) {
		for range 11 {
			r = set(token, "another fine password", "123456")
		}
		return
	}(), 429)
	o.wait(31 * time.Minute)
	want(t, "after half an hour", b.page(o.hub+"/set?link="+token), 410)

	// A new link ends the old one, and a used one signs every browser out.
	boss = o.in("owner")
	old := o.in("biller")
	boss.form(o.hub+"/people/biller", url.Values{"do": {"phone"}})
	first := o.letter("biller")
	boss.form(o.hub+"/people/biller", url.Values{"do": {"phone"}})
	want(t, "the older link", b.page(first), 410)
	u, _ = url.Parse(o.letter("biller"))
	token = u.Query().Get("link")
	if l, err = o.d.Link(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	want(t, "a new phone without the password", set(token, "not the password", code()), 400, "did not match")
	want(t, "a new phone", set(token, password, code()), 200, "spare codes")
	want(t, "the old browser", old.page(o.hub+"/account"), 200, "Sign in")
	want(t, "the owners are told", boss.page(o.hub+"/alerts"), 200, "sent The biller a link")
}

func TestTheLogCannotBeRewritten(t *testing.T) {
	o := open(t)
	b := o.into("biller", "workspace")
	for i := range 20 {
		b.data("GET", say("%s/api/trips/BAY/T%d", o.sites["workspace"], i), "")
	}
	if _, err := o.d.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func() error { _, err := o.d.Verify(t.Context(), o.keys, o.d.SealFile()); return err }
	if err := check(); err != nil {
		t.Fatal("before anything was touched: ", err)
	}
	for _, as := range []string{"access_app", ""} { // the program's role, then the owner of the tables
		for _, q := range []string{"UPDATE log SET user_id = 'owner' WHERE seq = 5", "DELETE FROM log WHERE seq = 5", "TRUNCATE log", "UPDATE seals SET hash = ''", "DELETE FROM seals"} {
			if err := o.sql(as, q); err == nil {
				t.Errorf("%q worked as %q", q, as)
			}
		}
	}
	if err := o.sql("access_app", "UPDATE log_end SET seq = 1"); err == nil {
		t.Error("the program's role can move the end of the log")
	}

	// Now someone who runs the database, takes the locks off and knows how it works.
	const rechain = `DO $$ DECLARE r record; h bytea := sha256('loaded mile access log'); n bigint := 0; BEGIN
		FOR r IN SELECT * FROM log ORDER BY seq LOOP n := n + 1;
			UPDATE log SET seq = n, before = h, hash = sha256(h || part_of(n::text) || part_of((extract(epoch FROM r.at) * 1000000)::bigint::text) || part_of(r.user_id) || part_of(r.session_id) || part_of(r.agency_id) || part_of(r.trip_id) || part_of(r.part) || part_of(r.action) || part_of(r.what) || part_of(array_to_string(r.trips, E'\n')) || part_of(r.emergency) || part_of(r.address)) WHERE seq = r.seq RETURNING hash INTO h;
		END LOOP; UPDATE log_end SET seq = n, hash = h; END $$`
	for name, x := range map[string][2]string{
		"one word changed":                    {"UPDATE log SET user_id = 'owner' WHERE seq = 12", "line 12 does not say"},
		"one line taken out":                  {"DELETE FROM log WHERE seq = 12", "line 12 is missing"},
		"the end cut off":                     {"DELETE FROM log WHERE seq > 12; UPDATE log_end SET seq = 12, hash = (SELECT hash FROM log WHERE seq = 12)", "cut off the end"},
		"one line taken out, all made to fit": {"DELETE FROM log WHERE seq = 12; " + rechain, "cut off the end"},
		"one word changed, all made to fit":   {"UPDATE log SET user_id = 'owner' WHERE seq = 12; " + rechain, "written again after it was sealed"},
		"that, and the seals thrown away":     {"UPDATE log SET user_id = 'owner' WHERE seq = 12; " + rechain + "; DELETE FROM seals", "written again after it was sealed"},
	} {
		o.must("BEGIN; DROP TABLE IF EXISTS keep_log, keep_seals, keep_end; CREATE TABLE keep_log AS TABLE log; CREATE TABLE keep_seals AS TABLE seals; CREATE TABLE keep_end AS TABLE log_end; ALTER TABLE log DISABLE TRIGGER USER; ALTER TABLE seals DISABLE TRIGGER USER; " + x[0] + "; COMMIT")
		if err := check(); err == nil || !strings.Contains(err.Error(), x[1]) {
			t.Errorf("%s: %v", name, err)
		}
		o.must("BEGIN; DELETE FROM log; INSERT INTO log SELECT * FROM keep_log; DELETE FROM seals; INSERT INTO seals SELECT * FROM keep_seals; DELETE FROM log_end; INSERT INTO log_end SELECT * FROM keep_end; ALTER TABLE log ENABLE TRIGGER USER; ALTER TABLE seals ENABLE TRIGGER USER; COMMIT")
	}
	if err := check(); err != nil {
		t.Fatal("put back: ", err)
	}
	b2, _ := os.ReadFile(o.d.SealFile())
	fake := filepath.Join(t.TempDir(), "seals.jsonl")
	os.WriteFile(fake, []byte(strings.Replace(string(b2), `"signature":"`, `"signature":"AAAA`, 1)), 0o600)
	if _, err := o.d.Verify(t.Context(), o.keys, fake); err == nil {
		t.Error("a seal with a made-up signature was believed")
	}

	// The program notices by itself, the next time it seals.
	b.data("GET", o.sites["workspace"]+"/api/trips/BAY/T99", "")
	o.must("ALTER TABLE log DISABLE TRIGGER USER; UPDATE log SET trip_id = 'T1' WHERE trip_id = 'T99'; ALTER TABLE log ENABLE TRIGGER USER")
	var bad *door.ErrTampered
	if _, err := o.d.Seal(t.Context()); !errors.As(err, &bad) {
		t.Errorf("it sealed a changed line: %v", err)
	}
}

func TestNothingIsShownThatIsNotWrittenDown(t *testing.T) {
	o := open(t)
	b := o.into("biller", "workspace")
	trip := o.sites["workspace"] + "/api/trips/BAY/T1"
	want(t, "a trip", b.data("GET", trip, ""), 200)
	b.data("GET", o.sites["workspace"]+"/api/inbox", "")
	b.data("GET", o.sites["workspace"]+"/api/inbox", "") // the same list again is one line
	b.data("GET", o.sites["workspace"]+"/api/items/X", "")
	b.data("POST", o.sites["workspace"]+"/api/changes", "{}")
	for q, n := range map[string]int{
		"action = 'look' AND trip_id = 'T1' AND agency_id = 'BAY' AND what = 'Opened the trip'": 1,
		"action = 'look' AND trip_id = 'T1' AND what = 'Opened an inbox item'":                  1,
		"action = 'list' AND trips = '{BAY/T1,BAY/T2}'":                                         1,
		"action = 'change'": 1, "action = 'changed' AND trips = '{BAY/T1}'": 1} {
		if got := o.count("SELECT count(*) FROM access_log WHERE user_id = 'biller' AND " + q); got != n {
			t.Errorf("%s: %d lines, not %d", q, got, n)
		}
	}
	reached := o.reached()
	o.must("REVOKE INSERT ON log FROM access_app")
	want(t, "with the log out of order", b.data("GET", trip, ""), 502)
	n := o.reached()
	want(t, "a change", b.data("POST", o.sites["workspace"]+"/api/changes", "{}"), 503)
	if o.reached() != n || n != reached+1 {
		t.Error("a change went through without a line in the log")
	}
	o.must("GRANT INSERT ON log TO access_app")
	want(t, "and in order again", b.data("GET", trip, ""), 200)

	// Two hundred at once keep one unbroken chain.
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() { b.data("GET", say("%s/api/trips/BAY/C%d", o.sites["workspace"], i), "") })
	}
	wg.Wait()
	if n := o.count("SELECT count(DISTINCT trip_id) FROM access_log WHERE trip_id LIKE 'C%'"); n != 200 {
		t.Errorf("%d of 200 looks were written down", n)
	}
	if _, err := o.d.Verify(t.Context(), o.keys); err != nil {
		t.Error(err)
	}
}

func TestWhoMayReadTheLog(t *testing.T) {
	o := open(t)
	b := o.into("biller", "workspace")
	b.data("GET", o.sites["workspace"]+"/api/trips/BAY/T1", "")
	b.data("GET", o.sites["workspace"]+"/api/trips/CFA/T5", "")
	want(t, "a biller", b.page(o.hub+"/log"), 403)
	m := o.in("manager")
	r := m.page(o.hub + "/log")
	want(t, "a manager sees their own agency", r, 200, "T1")
	if r.has("T5") || r.has("CFA") {
		t.Error("and another one too")
	}
	for _, q := range []string{"?agency_id=CFA", "?agency_id=CFA&trip_id=T5", "?user_id=biller", "?agency_id=*", "?agency_id=BAY,CFA"} {
		if r := m.page(o.hub + "/log" + q); r.has(">T5<") || r.has("Opened the trip</td><td>Cedar") {
			t.Errorf("%s shows another agency", q)
		}
	}
	want(t, "a manager checks the whole log", m.form(o.hub+"/log/check", nil), 403)
	a := o.in("auditor")
	want(t, "an auditor", a.page(o.hub+"/log?agency_id=CFA&trip_id=T5"), 200, "The biller", "Opened the trip")
	want(t, "an auditor checks it", a.form(o.hub+"/log/check", nil), 200, "as they were written")
	if n := o.count("SELECT count(*) FROM access_log WHERE action = 'read_log' AND user_id = 'auditor'"); n < 2 {
		t.Error("reading the log was not written down")
	}
	if err := o.d.Write(t.Context(), door.Line{UserID: "biller", Part: "workspace", Action: "look", What: `=HYPERLINK("http://evil.example")`}); err != nil {
		t.Fatal(err)
	}
	r = a.page(o.hub + "/log.csv")
	rows, err := csv.NewReader(strings.NewReader(r.body)).ReadAll()
	if err != nil || len(rows) < 5 || r.has(`"=HYPERLINK`) || !r.has("'=HYPERLINK") {
		t.Errorf("the file: %v, %d rows", err, len(rows))
	}
}

func TestEmergencyAccess(t *testing.T) {
	o := open(t)
	b := o.into("dispatcher", "dispatch")
	board, cancel := o.sites["dispatch"]+"/api/agencies/CFA/board", o.sites["dispatch"]+"/api/agencies/CFA/trips/T1/cancel"
	want(t, "before", b.data("GET", board, ""), 403)
	f := url.Values{"agency_id": {"CFA"}, "reason": {"because"}}
	want(t, "without a real reason", b.form(o.hub+"/emergency", f), 400, "full sentence")
	f.Set("reason", "Cedar Fork's dispatcher collapsed and a crew is waiting for an address")
	want(t, "with one", b.form(o.hub+"/emergency", f), 200, "Emergency access to Cedar Fork is open")
	want(t, "reading", b.data("GET", board, ""), 200, "Secret, Patient")
	want(t, "changing", b.data("POST", cancel, "{}"), 403)
	want(t, "a third agency", b.data("GET", o.sites["dispatch"]+"/api/agencies/MESA/board", ""), 403)
	if n := o.count("SELECT count(*) FROM access_log WHERE emergency <> '' AND action = 'list' AND agency_id = 'CFA'"); n != 1 {
		t.Errorf("%d lines are marked as an emergency", n)
	}
	boss := o.in("owner")
	want(t, "the owner hears of it", boss.page(o.hub+"/alerts"), 200, "The dispatcher opened Cedar Fork with emergency access", "collapsed")
	if l, _ := o.d.Letters(t.Context(), "owner@sample.example", 5); !slices.ContainsFunc(l, func(x door.Letter) bool { return strings.Contains(x.Body, "emergency access") }) {
		t.Error("no letter went to the owner")
	}
	for range 5 {
		o.wait(13 * time.Minute)
		b.data("POST", o.sites["dispatch"]+"/_access/ping", "")
	}
	want(t, "an hour later", b.data("GET", board, ""), 403)
	want(t, "a crew", o.in("crew").form(o.hub+"/emergency", f), 403)
	want(t, "an auditor", o.in("auditor").form(o.hub+"/emergency", f), 403)
	stale, err := o.d.Lookup(t.Context(), "dispatcher") // no code typed, and no page in between
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.d.OpenEmergency(t.Context(), stale, "CFA", f.Get("reason")); err != door.ErrFresh {
		t.Errorf("it opened without a code: %v", err)
	}
	late := o.in("dispatcher")
	o.wait(11 * time.Minute)
	want(t, "at a screen left open", late.form(o.hub+"/emergency", f), 403, "code")
}

func TestAlerts(t *testing.T) {
	o := open(t)
	o.now = time.Date(2026, 12, 31, 7, 30, 0, 0, time.UTC) // half past one at night in Houston
	b := o.into("biller", "workspace")
	for i := range 65 {
		b.data("GET", say("%s/api/trips/BAY/N%d", o.sites["workspace"], i), "")
	}
	for range 3 {
		if err := o.d.Watch(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	boss := o.in("owner")
	r := boss.page(o.hub + "/alerts")
	want(t, "alerts", r, 200, "The biller opened 65 patient records in 10 minutes", "at night")
	if n := o.count("SELECT count(*) FROM access.alerts"); n != 2 {
		t.Errorf("%d alerts, so something was told twice or not at all", n)
	}
	want(t, "a manager sees the ones of their agency", o.in("manager").page(o.hub+"/alerts"), 200, "65 patient records")
	want(t, "an auditor cannot close one", o.in("auditor").form(o.hub+"/alerts", url.Values{"alert_id": {"1"}, "note": {"it is fine"}}), 403)
	want(t, "no words", boss.form(o.hub+"/alerts", url.Values{"alert_id": {"1"}, "note": {"ok"}}), 400)
	want(t, "closed", boss.form(o.hub+"/alerts", url.Values{"alert_id": {"1"}, "note": {"Month-end work, he asked first"}}), 200, "Month-end work")
	want(t, "twice", boss.form(o.hub+"/alerts", url.Values{"alert_id": {"1"}, "note": {"again again"}}), 409)
	// Nobody closes an alert about themself.
	boss.form(o.hub+"/people", url.Values{"name": {"N"}, "email": {"n@example.com"}, "role": {"owner"}, "agency_id": {"*"}})
	n := o.count("SELECT max(alert_id)::int FROM access.alerts")
	want(t, "their own", boss.form(o.hub+"/alerts", url.Values{"alert_id": {say("%d", n)}, "note": {"all is well here"}}), 403, "about you")
	want(t, "the other owner", o.in("owner2").form(o.hub+"/alerts", url.Values{"alert_id": {say("%d", n)}, "note": {"I know this person"}}), 200)
}

func TestTheServiceForOtherParts(t *testing.T) {
	o := open(t)
	key, err := o.d.AddService(t.Context(), "dispatch")
	if err != nil {
		t.Fatal(err)
	}
	b := o.browser()
	ask := func(at, body, key string) reply {
		return b.do("POST", o.hub+at, body, "Authorization", "Bearer "+key)
	}
	want(t, "no key", ask("/v1/may", `{}`, "lm_x"), 401)
	want(t, "may", ask("/v1/may", `{"user_id":"dispatcher","permission":"dispatch.work","agency_id":"BAY"}`, key), 200, `"allowed":true`)
	want(t, "may not", ask("/v1/may", `{"user_id":"dispatcher","permission":"dispatch.work","agency_id":"CFA"}`, key), 200, `"allowed":false`)
	want(t, "nobody", ask("/v1/may", `{"user_id":"x","permission":"dispatch.work","agency_id":"BAY"}`, key), 200, `"allowed":false`)
	want(t, "a typing mistake", ask("/v1/may", `{"user":"x"}`, key), 400)
	want(t, "seen", ask("/v1/seen", `{"user_id":"crew","agency_id":"BAY","trip_ids":["T1"],"what":"Opened on a phone"}`, key), 200)
	if n := o.count("SELECT count(*) FROM access_log WHERE user_id = 'crew' AND trip_id = 'T1' AND part = 'dispatch'"); n != 1 {
		t.Error("it was not written down")
	}
	// The crews' phones know a person by the staff_id that dispatch gave them.
	phone, err := o.d.AddService(t.Context(), "crew")
	if err != nil {
		t.Fatal(err)
	}
	o.must("INSERT INTO names VALUES ('crew','dispatch','BAY','CRW-1'), ('mesa-crew','dispatch','MESA','CRW-1'), ('mesa-crew','dispatch','CFA','biller')")
	step := func(id, agency string) string {
		return say(`{"user_id":%q,"permission":"dispatch.step","agency_id":%q}`, id, agency)
	}
	want(t, "a crew by their staff_id", ask("/v1/may", step("CRW-1", "BAY"), phone), 200, `"allowed":true`)
	want(t, "the same staff_id somewhere else is someone else", ask("/v1/may", step("CRW-1", "MESA"), phone), 200, `"allowed":true`)
	want(t, "and nobody at a third agency", ask("/v1/may", step("CRW-1", "CFA"), phone), 200, `"allowed":false`)
	want(t, "by their own user_id", ask("/v1/may", step("crew", "BAY"), phone), 200, `"allowed":true`)
	want(t, "a name that is also a user_id is the one it was given to", ask("/v1/may", `{"user_id":"biller","permission":"bills.work","agency_id":"CFA"}`, phone), 200, `"allowed":false`)
	want(t, "seen on a phone", ask("/v1/seen", `{"user_id":"CRW-1","agency_id":"BAY","trip_ids":["T2"],"what":"Was shown the trip on the crew phone"}`, phone), 200)
	if n := o.count("SELECT count(*) FROM access_log WHERE user_id = 'crew' AND trip_id = 'T2' AND part = 'crew'"); n != 1 {
		t.Error("the look was not written down under the person's own name")
	}
	o.must("INSERT INTO names VALUES ('mesa-crew','dispatch','BAY','CRW-1')")
	want(t, "one name for two people", ask("/v1/may", step("CRW-1", "BAY"), phone), 200, `"allowed":false`)
	want(t, "and still written down", ask("/v1/seen", `{"user_id":"CRW-1","agency_id":"BAY","trip_ids":["T3"],"what":"Was shown the trip on the crew phone"}`, phone), 200)
	if n := o.count("SELECT count(*) FROM access_log WHERE user_id = 'CRW-1' AND trip_id = 'T3'"); n != 1 {
		t.Error("a look by a doubtful name is missing")
	}
	boss := o.in("owner")
	o.must("DELETE FROM names WHERE their_id = 'CRW-1' AND user_id = 'mesa-crew' AND agency_id = 'BAY'")
	who, err := o.d.Session(t.Context(), cookie(boss, o.hub, "lm_in"), true)
	if err != nil {
		t.Fatal(err)
	}
	for agency, ok := range map[string]bool{"BAY": false, "*": false, "CFA": true} {
		if err := o.d.SetNames(t.Context(), who, "mesa-crew", []door.PartName{{Part: "dispatch", AgencyID: agency, TheirID: "CRW-1"}}); (err == nil) != ok {
			t.Errorf("CRW-1 for a second person at %s: %v", agency, err)
		}
	}
	want(t, "nobody left yet", ask("/v1/may", step("CRW-1", "CFA"), phone), 200, `"ended_at":null`)
	if who, err = o.d.Session(t.Context(), cookie(boss, o.hub, "lm_in"), true); err != nil {
		t.Fatal(err)
	}
	if err := o.d.Remove(t.Context(), who, "crew"); err != nil {
		t.Fatal(err)
	}
	want(t, "someone who left, by the name a phone still knows, and when", ask("/v1/may", step("CRW-1", "BAY"), phone), 200, `"allowed":false`, `"ended_at":"2026-12-30T`)
	if err := o.d.SetNames(t.Context(), who, "mesa-crew", []door.PartName{{Part: "dispatch", AgencyID: "BAY", TheirID: "CRW-1"}}); err != nil {
		t.Error("the name of someone who left can be given again:", err)
	}
	want(t, "and then it is the new one's", ask("/v1/may", step("CRW-1", "BAY"), phone), 200, `"allowed":false`, `"ended_at":null`)
	r := b.do("GET", o.hub+"/v1/people?agency_id=BAY", "", "Authorization", "Bearer "+key)
	want(t, "people", r, 200, "The dispatcher")
	if r.has("mesa-crew") || r.has("@") {
		t.Errorf("too much about people: %s", r.body)
	}
	o.into("dispatcher", "dispatch").data("GET", o.sites["dispatch"]+"/api/agencies/BAY/board", "")
	p := o.last().Header.Get(pass.Header)
	want(t, "a pass", ask("/v1/check", say(`{"pass":%q,"method":"GET","path":"/api/agencies/BAY/board"}`, p), key), 200, `"user_id":"DSP-1"`)
	want(t, "a pass for something else", ask("/v1/check", say(`{"pass":%q,"method":"GET","path":"/api/agencies/CFA/board"}`, p), key), 401)
	if _, err := o.d.AddService(t.Context(), "dispatch"); err != nil {
		t.Fatal(err)
	}
	want(t, "the old key", ask("/v1/may", `{}`, key), 401)
}

func TestSecretsAtRest(t *testing.T) {
	o := open(t)
	b := o.in("biller")
	token := cookie(b, o.hub, "lm_in")
	for _, table := range []string{"people", "sessions", "devices", "links", "doors", "spare_codes", "log", "tries"} {
		for _, secret := range []string{token, password, cookie(b, o.hub, "lm_device")} {
			if n := o.count("SELECT count(*) FROM access."+table+" x WHERE x::text LIKE '%' || $1 || '%'", secret); n != 0 {
				t.Errorf("%s holds a secret that opens something", table)
			}
		}
	}
	// One person's phone secret, copied onto another person, opens nothing.
	o.must("UPDATE people SET secret = (SELECT secret FROM people WHERE user_id = 'biller'), last_step = 0 WHERE user_id = 'auditor'")
	want(t, "a moved secret", o.browser().try("auditor", password, o.code2("biller")), 401)
	r := o.browser().page(o.hub + "/signin")
	for h, v := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "frame-ancestors 'none'"} {
		if !strings.Contains(r.head.Get(h), v) {
			t.Errorf("%s is %q", h, r.head.Get(h))
		}
	}
}

// Some parts take the agency after the question mark. The gate holds that against the
// person's job too, and the log says which agency it was.
func TestAnAgencyAfterTheQuestionMark(t *testing.T) {
	o := open(t)
	b := o.into("part-biller", "workspace")
	want(t, "their own", b.data("GET", o.sites["workspace"]+"/api/inbox?agency_id=BAY&trip_id=T1", ""), 200)
	want(t, "another", b.data("GET", o.sites["workspace"]+"/api/inbox?agency_id=CFA", ""), 403)
	want(t, "both, one after the other", b.data("GET", o.sites["workspace"]+"/api/inbox?agency_id=CFA&agency_id=BAY", ""), 403)
	want(t, "something that is no agency", b.data("GET", o.sites["workspace"]+"/api/inbox?agency_id=%00%27", ""), 400)
	var n int
	if err := o.d.DB.QueryRow(t.Context(), "SELECT count(*) FROM (SELECT set_config('access.see', '*', false)) s, log WHERE part = 'workspace' AND agency_id = 'BAY' AND trip_id = 'T1' AND user_id = 'part-biller'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("the log has %d lines about that trip at that agency", n)
	}
}

// Lines of the log are saved together. A stranger thing in one must not keep the pages of
// everybody else shut.
func TestLettersNoDatabaseCanKeep(t *testing.T) {
	o := open(t)
	a, b := o.into("biller", "workspace"), o.into("part-biller", "workspace")
	at := o.sites["workspace"]
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { a.data("POST", at+"/nothing/%00%ff%fe", "{}") })
		wg.Go(func() {
			if r := b.data("GET", at+"/api/trips/BAY/T1", ""); r.code != 200 {
				t.Errorf("someone else's page: %d %s", r.code, r.body)
			}
		})
	}
	wg.Wait()
	want(t, "a sign-in", o.browser().try("bil\x00ler", "x\x00", "0\x00"), 400, "cannot be kept")
	want(t, "a passkey", o.browser().data("POST", o.hub+"/passkey/signin", `{"id":"\u0000"}`), 403)
	if _, err := o.d.Verify(t.Context(), o.keys); err != nil {
		t.Error("the log does not hold together:", err)
	}
}

// The part safeguards shows an auditor that the sign-in works. Only it may ask, and no patient is in the answer.
func TestProof(t *testing.T) {
	o := open(t)
	keys := map[string]string{}
	for _, part := range []string{"safeguards", "dispatch"} {
		k, err := o.d.AddService(t.Context(), part)
		if err != nil {
			t.Fatal(err)
		}
		keys[part] = k
	}
	b := o.browser()
	ask := func(at, key string) reply { return b.do("GET", o.hub+at, "", "Authorization", "Bearer "+key) }
	want(t, "no key", ask("/v1/proof", "lm_x"), 401)
	want(t, "another part", ask("/v1/proof", keys["dispatch"]), 403)
	o.into("dispatcher", "dispatch").data("GET", o.sites["dispatch"]+"/api/agencies/BAY/board", "")
	b.try("biller", "wrong", "000000")
	if err := o.d.Remove(t.Context(), mustWho(o.d.Session(t.Context(), cookie(o.in("owner"), o.hub, "lm_in"), true)), "crew"); err != nil {
		t.Fatal(err)
	}
	if _, err := o.d.Seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := ask("/v1/proof?check=yes", keys["safeguards"])
	want(t, "the proof", r, 200, `"idle_minutes":15`, `{"agency_id":"BAY","name":"Bayline"}`, `"longest_hours":12`, `"left_open":0`, `"failed_30_days":1`, `"checked":true`, `"trouble":""`, `"user_id":"dispatcher"`, `"state":"removed"`)
	for _, secret := range []string{"T7", "Secret", "@sample", "hash"} {
		if r.has(secret) {
			t.Errorf("%s is in the proof", secret)
		}
	}
	// Somebody with the database's own password changes a line.
	o.must("ALTER TABLE log DISABLE TRIGGER ALL")
	o.must("UPDATE log SET what = 'Nothing' WHERE seq = 2")
	want(t, "a changed log", ask("/v1/proof?check=yes", keys["safeguards"]), 200, `"checked":true`, "line 2 does not say what it said")
	want(t, "without reading it", ask("/v1/proof", keys["safeguards"]), 200, `"checked":false`)
}

func mustWho(w *door.Who, err error) *door.Who {
	if err != nil {
		panic(err)
	}
	return w
}
