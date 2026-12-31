package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/privacy/book"
	"loadedmile/privacy/door"
	"loadedmile/privacy/fake"
	"loadedmile/privacy/law"
	"loadedmile/privacy/pass"
	"loadedmile/privacy/store"
)

const program = "made-up-program-key-0123456789"

type office struct {
	*testing.T
	s   *store.Store
	h   http.Handler
	key ed25519.PrivateKey
	mu  sync.Mutex
	now time.Time
}

func open(t *testing.T) *office {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	o := &office{T: t, now: time.Date(2027, 1, 5, 18, 0, 0, 0, time.UTC)}
	for range 2 { // the tables are made again without harm
		s, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		if o.s == nil {
			if _, err := s.DB.Exec(ctx, "DROP SCHEMA privacy CASCADE"); err != nil {
				t.Fatal(err)
			}
			s.DB.Close()
			if s, err = store.Open(ctx, dsn); err != nil {
				t.Fatal(err)
			}
		} else {
			o.s.DB.Close()
		}
		o.s = s
	}
	t.Cleanup(o.s.DB.Close)
	o.s.Now = func() time.Time { o.mu.Lock(); defer o.mu.Unlock(); return o.now }
	pub, key, _ := ed25519.GenerateKey(nil)
	o.key = key
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_PRIVACY_KEY", program)
	o.h = (&Server{Store: o.s, Door: door.FromEnv("privacy", "LM_PRIVACY_KEY")}).Handler()
	for _, a := range []book.Agency{{AgencyID: "BAY", Name: "Bayline", State: "TX", Zone: "America/Chicago", Contact: "Privacy office, 555-010-0100", Address: "1 Example Road", TellDays: 5, WeTell: true}, {AgencyID: "CDR", Name: "Cedar", State: "OK", Zone: "America/Chicago"}} {
		if err := o.s.SaveAgency(ctx, "test", a); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

type may = map[string][]string

var (
	rae  = may{"BAY": {look, work}}
	boss = may{"*": {look, work, manage, logs}}
)

// ask sends one request as a person, or as another program when who is "program".
func (o *office) ask(who string, m may, method, at string, in any) (int, map[string]any, string) {
	o.Helper()
	var b []byte
	switch x := in.(type) {
	case nil:
	case string:
		b = []byte(x)
	default:
		b, _ = json.Marshal(in)
	}
	r := httptest.NewRequest(method, at, bytes.NewReader(b))
	r.Host = "127.0.0.1:8370"
	r.Header.Set("Content-Type", "application/json")
	if who == "program" {
		r.SetBasicAuth("app", program)
	} else if m != nil {
		r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "privacy", UserID: who, Name: who, May: m, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "K1", o.key))
	}
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out) //nolint:errcheck // pages are not JSON
	return w.Code, out, w.Body.String()
}

func (o *office) want(what string, code int, who string, m may, method, at string, in any, words ...string) map[string]any {
	o.Helper()
	got, out, text := o.ask(who, m, method, at, in)
	if got != code {
		o.Errorf("%s: got %d, want %d: %.300s", what, got, code, text)
	}
	for _, w := range words {
		if !strings.Contains(text, w) {
			o.Errorf("%s: %q is not in %.500s", what, w, text)
		}
	}
	return out
}

type obj = map[string]any

func trip(id, name, dob, day string) obj {
	return obj{"trip_id": id, "patient": obj{"name": name, "dob": dob}, "service_date": day, "books_closed": true}
}

func dig(v any, path ...any) any {
	for _, p := range path {
		switch p := p.(type) {
		case string:
			v = v.(obj)[p]
		case int:
			v = v.([]any)[p]
		}
	}
	return v
}

func TestWhoMayDoWhat(t *testing.T) {
	o := open(t)
	const b, c = "/v1/agencies/BAY", "/v1/agencies/CDR"
	o.want("trips from a program", 200, "program", nil, "PUT", b+"/trips", obj{"trips": []obj{trip("T1", "Pat Madeup", "1950-01-02", "2026-12-01")}})
	id := dig(o.want("a request", 200, "Rae", rae, "POST", b+"/requests", obj{"kind": "copy", "patient": obj{"name": "Pat Madeup", "dob": "1950-01-02"}, "asked_by": "patient", "received_on": "2027-01-04", "trip_ids": []string{"T1"}}), "request", "request_id").(string)
	reads := []string{"/work", "/settings", "/requests", "/requests/" + id, "/sent", "/pauses", "/keeping", "/keeping/T1", "/holds", "/lots", "/log"}
	for _, at := range reads {
		o.want("nobody: "+at, 401, "", nil, "GET", b+at, nil)
		o.want("their own: "+at, 200, "Rae", rae, "GET", b+at, nil)
		o.want("another agency: "+at, 403, "Rae", rae, "GET", c+at, nil)
		o.want("a biller without mail: "+at, 403, "Bo", may{"BAY": {"trips.look"}}, "GET", b+at, nil)
	}
	only := may{"BAY": {look}, "CDR": {look, work, manage}}
	for at, in := range map[string]any{"/requests": obj{}, "/requests/" + id + "/events": obj{"type": "note", "on": "2027-01-05", "text": "x"}, "/sent": obj{}, "/sent/1/strike": obj{"why": "x"}, "/pauses": obj{}, "/holds": obj{"why": "x"}, "/holds/H1/end": obj{"why": "x"}, "/lots": obj{"trip_ids": []string{"T1"}}, "/lots/D1": obj{"do": "stop"}} {
		o.want("someone who may only look: "+at, 403, "Lo", only, "POST", b+at, in)
	}
	o.want("settings are for whoever manages", 403, "Rae", rae, "PUT", b+"/settings", obj{"name": "x", "state": "TX", "timezone": "America/Chicago"})
	o.want("the end of a hold too", 403, "Rae", rae, "POST", b+"/holds/H1/end", obj{"why": "x"})
	o.want("and the second word on a destruction", 403, "Rae", rae, "POST", b+"/lots/D1", obj{"do": "approve"})
	for _, at := range []string{"/v1/breaches", "/v1/breaches/B1", "/v1/breaches/B1/letters/0"} {
		o.want("breaches need every agency: "+at, 403, "Mo", may{"BAY": {look, work, manage, logs}}, "GET", at, nil)
	}
	o.want("an auditor reads them", 200, "Au", may{"*": {logs}}, "GET", "/v1/breaches", nil)
	o.want("and writes nothing", 403, "Au", may{"*": {logs, look}}, "POST", "/v1/breaches", obj{})
	for _, at := range []string{"/requests", "/work", "/log"} {
		o.want("a program reads no requests", 403, "program", nil, "GET", b+at, nil)
	}
	me := o.want("me", 200, "Rae", rae, "GET", "/v1/me", nil, `"you":"Rae"`)
	if n := len(dig(me, "agencies").([]any)); n != 1 {
		t.Errorf("Rae sees %d agencies", n)
	}
	// What the browser claims about names counts for nothing.
	o.want("an event under another name", 200, "Rae", rae, "POST", b+"/requests/"+id+"/events", obj{"type": "note", "on": "2027-01-05", "text": "x", "by": "The owner"}, `"by":"Rae"`)
	o.want("a request at another agency by its ID", 404, "Lo", only, "GET", c+"/requests/"+id, nil)
	r := httptest.NewRequest("GET", "/healthz", nil)
	r.Host = "evil.example"
	w := httptest.NewRecorder()
	if o.h.ServeHTTP(w, r); w.Code != 403 {
		t.Error("it answers to a strange name")
	}
}

func TestARequestFromStartToEnd(t *testing.T) {
	o := open(t)
	const b = "/v1/agencies/BAY"
	pat := obj{"name": "Pat Madeup", "dob": "1950-01-02"}
	o.want("trips", 200, "Rae", rae, "PUT", b+"/trips", obj{"trips": []obj{trip("T1", "Madeup, Pat", "1950-01-02", "2026-12-01"), trip("T2", "Kim Other", "1960-01-02", "2026-12-01")}})
	o.want("somebody else's trip", 400, "Rae", rae, "POST", b+"/requests", obj{"kind": "copy", "patient": pat, "asked_by": "patient", "received_on": "2027-01-04", "trip_ids": []string{"T2"}}, "another patient")
	o.want("a field we do not know", 400, "Rae", rae, "POST", b+"/requests", obj{"kind": "copy", "birthday": "x"}, "bad_json")
	o.want("a zero byte", 400, "Rae", rae, "POST", b+"/requests", obj{"kind": "copy", "patient": pat, "asked_by": "patient", "received_on": "2027-01-04", "what": "a\x00b"}, "bad_value")

	for i, s := range []obj{
		{"on": "2026-12-20", "trip_id": "T1", "to": "Sheriff", "what": "Run report", "why": "A crash", "basis": "police"},
		{"on": "2026-12-21", "trip_id": "T1", "to": "Gulf Plan", "what": "Run report", "why": "Appeal", "basis": "care_pay_run"},
		{"on": "2026-12-22", "trip_id": "T1", "to": "A typing mistake", "what": "Run report", "why": "x", "basis": "court"},
		{"on": "2026-12-23", "trip_id": "T2", "to": "Sheriff", "what": "Kim's report", "why": "x", "basis": "police"},
	} {
		o.want(fmt.Sprint("sent ", i), 200, "Rae", rae, "POST", b+"/sent", s, `"added":true`)
	}
	o.want("strike the third", 200, "Rae", rae, "POST", b+"/sent/3/strike", obj{"why": "Wrong patient"})
	o.want("twice", 404, "Rae", rae, "POST", b+"/sent/3/strike", obj{"why": "Again"})
	// A program sends the same release twice, for a trip nobody knows yet.
	for i, added := range []string{"true", "false"} {
		o.want(fmt.Sprint("release, time ", i+1), 200, "program", nil, "POST", b+"/sent", obj{"on": "2026-12-24", "trip_id": "T9", "to": "Judge", "what": "Run report", "why": "Subpoena", "basis": "court", "source": "packets", "source_id": "77"}, `"added":`+added)
	}
	id := dig(o.want("they ask for the list", 200, "Rae", rae, "POST", b+"/requests", obj{"kind": "list", "patient": pat, "asked_by": "patient", "received_on": "2027-01-04"}), "request", "request_id").(string)
	at := b + "/requests/" + id
	l := o.want("the list before it is given", 200, "Rae", rae, "GET", at+"/letters/list", nil, "Sheriff", "1 record went out for a trip")
	if s := fmt.Sprint(l["letter"]); strings.Contains(s, "Gulf") || strings.Contains(s, "typing") || strings.Contains(s, "Kim") || strings.Contains(s, "Judge") {
		t.Error("the list shows what it may not:", s)
	}
	o.want("the trip becomes known", 200, "program", nil, "PUT", b+"/trips", obj{"trips": []obj{trip("T9", "Pat Madeup", "1950-01-02", "2026-12-10")}})
	o.want("and the list has it", 200, "Rae", rae, "GET", at+"/letters/list", nil, "Judge")
	o.want("checked", 200, "Rae", rae, "POST", at+"/events", obj{"type": "who", "on": "2027-01-05", "text": "Called"})
	o.want("given", 200, "Rae", rae, "POST", at+"/events", obj{"type": "granted", "on": "2027-01-05"}, `"state":"done"`)
	o.want("sent later", 200, "Rae", rae, "POST", b+"/sent", obj{"on": "2027-01-04", "trip_id": "T1", "to": "Late entry", "what": "x", "why": "x", "basis": "court"})
	if _, _, s := o.ask("Rae", rae, "GET", at+"/letters/list", nil); strings.Contains(s, "Late entry") {
		t.Error("the list that was given has to stay as it was given")
	}
	second := dig(o.want("a second list", 200, "Rae", rae, "POST", b+"/requests", obj{"kind": "list", "patient": pat, "asked_by": "patient", "received_on": "2027-01-05"}), "request", "request_id").(string)
	o.want("is not free any more", 200, "Rae", rae, "GET", b+"/requests/"+second+"/letters/list", nil, "Late entry", "last 12 months")

	// Nothing that happened can be changed, not even with the database's own words.
	for _, q := range []string{"UPDATE privacy.request_events SET doc = '{}'", "DELETE FROM privacy.request_events", "UPDATE privacy.requests SET doc = '{}'", "UPDATE privacy.sent SET day = '2020-01-01'", "DELETE FROM privacy.sent", "UPDATE privacy.lists_given SET doc = '{}'", "UPDATE privacy.did SET by = 'x'"} {
		if _, err := o.s.DB.Exec(t.Context(), q); err == nil {
			t.Error("the database let it happen:", q)
		}
	}
}

func TestAnswersAtTheSameTime(t *testing.T) {
	o := open(t)
	id := dig(o.want("a request", 200, "Rae", rae, "POST", "/v1/agencies/BAY/requests", obj{"kind": "copy", "patient": obj{"name": "Pat Madeup", "dob": "1950-01-02"}, "asked_by": "patient", "received_on": "2027-01-04"}), "request", "request_id").(string)
	at := "/v1/agencies/BAY/requests/" + id + "/events"
	o.want("checked", 200, "Rae", rae, "POST", at, obj{"type": "who", "on": "2027-01-05", "text": "Called"})
	var wg sync.WaitGroup
	var mu sync.Mutex
	good := 0
	for i := range 20 {
		wg.Go(func() {
			e := obj{"type": "granted", "on": "2027-01-05"}
			if i%2 == 0 {
				e = obj{"type": "refused", "on": "2027-01-05", "ground": "for_a_case", "text": "x"}
			}
			code, _, text := o.ask("Rae", rae, "POST", at, e)
			if code != 200 && code != 400 {
				t.Errorf("%d: %s", code, text)
			}
			if code == 200 {
				mu.Lock()
				good++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if good != 1 {
		t.Errorf("%d of 20 answers were taken", good)
	}
}

func TestMayItGo(t *testing.T) {
	o := open(t)
	const b = "/v1/agencies/BAY"
	pat := obj{"name": "Pat Madeup", "dob": "1950-01-02"}
	o.want("trips", 200, "program", nil, "PUT", b+"/trips", obj{"trips": []obj{trip("T1", "Pat Madeup", "1950-01-02", "2026-12-01"), trip("T2", "Pat Madeup", "1950-01-02", "2026-12-05")}})
	id := dig(o.want("a limit", 200, "Rae", rae, "POST", b+"/requests", obj{"kind": "limit", "patient": pat, "asked_by": "patient", "received_on": "2027-01-04", "plan": "Gulf Plan", "paid_in_full": true, "trip_ids": []string{"T1"}}), "request", "request_id").(string)
	at := b + "/requests/" + id + "/events"
	o.want("it cannot be refused", 400, "Rae", rae, "POST", at, obj{"type": "refused", "on": "2027-01-05", "text": "no"}, "has to be agreed to")
	o.want("checked", 200, "Rae", rae, "POST", at, obj{"type": "who", "on": "2027-01-05", "text": "Called"})
	o.want("agreed", 200, "Rae", rae, "POST", at, obj{"type": "granted", "on": "2027-01-05"}, `"in_force":true`)
	for trip, g := range map[string]string{"T1": "no", "T2": "yes", "T404": "ask"} {
		o.want("the billing program asks about "+trip, 200, "program", nil, "POST", b+"/may", obj{"trip_id": trip, "to": "plan", "purpose": "payment"}, `"go":"`+g+`"`)
	}
}

func TestPapersLeaveOnlyWithTwoPeopleAndNoHold(t *testing.T) {
	o := open(t)
	const b = "/v1/agencies/BAY"
	list := []obj{}
	for i := range 6 {
		list = append(list, trip(fmt.Sprint("T", i), "Pat Madeup", "1950-01-02", "2015-06-01"))
	}
	list[5]["service_date"] = "2020-06-01"
	list = append(list, obj{"trip_id": "OPEN", "patient": obj{"name": "Pat Madeup", "dob": "1950-01-02"}, "service_date": "2015-06-01"})
	o.want("trips", 200, "program", nil, "PUT", b+"/trips", obj{"trips": list})
	o.want("no rule is set", 200, "Rae", rae, "GET", b+"/keeping", nil, `"ready_count":0`, `"nobody_can_say":7`)
	set := obj{"name": "Bayline", "state": "TX", "timezone": "America/Chicago", "keeping": obj{"years": 10, "until_age": 21, "checked_with": "Lee Example", "state_law": "x"}}
	o.want("six years is too short", 400, "Boss", boss, "PUT", b+"/settings", obj{"name": "Bayline", "state": "TX", "timezone": "America/Chicago", "keeping": obj{"years": 6, "until_age": 21, "checked_with": "Lee Example", "state_law": "x"}}, "7 years")
	o.want("a rule", 200, "Boss", boss, "PUT", b+"/settings", set, `"set_by":"Boss"`)
	o.want("five are over", 200, "Rae", rae, "GET", b+"/keeping", nil, `"ready_count":5`, `"nobody_can_say":1`)
	o.want("one that is not", 400, "Rae", rae, "POST", b+"/lots", obj{"trip_ids": []string{"T0", "T5"}}, "Only 1 of these 2")
	lot := dig(o.want("a lot", 200, "Rae", rae, "POST", b+"/lots", obj{"trip_ids": []string{"T0", "T1", "T2"}}), "batch_id").(string)
	o.want("the same again", 400, "Rae", rae, "POST", b+"/lots", obj{"trip_ids": []string{"T2", "T3"}}, "another lot")
	at := b + "/lots/" + lot
	raeToo := may{"BAY": {look, work, manage}}
	o.want("done before it is approved", 400, "Rae", rae, "POST", at, obj{"do": "done", "how": "x", "proof": "x"}, "second person")
	o.want("by the same person", 400, "Rae", raeToo, "POST", at, obj{"do": "approve"}, "Someone else")
	hold := dig(o.want("a lawsuit", 200, "program", nil, "POST", b+"/holds", obj{"why": "Lawsuit", "trip_ids": []string{"T1"}}), "hold_id").(string)
	o.want("approved without what is held", 200, "Boss", boss, "POST", at, obj{"do": "approve"}, `"kept_after_all":["T1"]`, `"trip_ids":["T0","T2"]`)
	o.want("a second lawsuit", 200, "Rae", rae, "POST", b+"/holds", obj{"why": "Lawsuit 2", "trip_ids": []string{"T2"}})
	o.want("then it may not be done", 400, "Rae", rae, "POST", at, obj{"do": "done", "how": "Shredded", "proof": "C-1"}, "T2 may not be destroyed")
	o.want("stopped", 200, "Rae", rae, "POST", at, obj{"do": "stop"})
	lot = dig(o.want("a new lot", 200, "Rae", rae, "POST", b+"/lots", obj{"trip_ids": []string{"T0"}}), "batch_id").(string)
	at = b + "/lots/" + lot
	o.want("approved", 200, "Boss", boss, "POST", at, obj{"do": "approve"})
	o.want("without proof", 400, "Rae", rae, "POST", at, obj{"do": "done", "how": "Shredded"}, "certificate")
	o.want("done", 200, "Rae", rae, "POST", at, obj{"do": "done", "how": "Shredded by Example Shredding", "proof": "C-1"})
	o.want("it is written on the trip", 200, "program", nil, "GET", b+"/keeping/T0", nil, `"destroyed_on":"2027-01-05"`)
	o.want("a trip that is gone cannot come back", 200, "program", nil, "PUT", b+"/trips", obj{"trips": []obj{trip("T0", "New Name", "1950-01-02", "2015-06-01")}})
	o.want("it did not", 200, "program", nil, "GET", b+"/keeping/T0", nil, `"destroyed_on":"2027-01-05"`, "Pat Madeup")
	o.want("the hold ends", 200, "Boss", boss, "POST", b+"/holds/"+hold+"/end", obj{"why": "Settled"})
	o.want("and T1 is free", 200, "Rae", rae, "GET", b+"/keeping", nil, `"ready_count":3`)
	o.want("a request holds every trip of the patient", 200, "Rae", rae, "POST", b+"/requests", obj{"kind": "copy", "patient": obj{"name": "Pat Madeup", "dob": "1950-01-02"}, "asked_by": "patient", "received_on": "2027-01-04"})
	o.want("nothing is left", 200, "Rae", rae, "GET", b+"/keeping", nil, `"ready_count":0`)
}

// A hold and a destruction at the same moment: whoever is first, no paper is both held
// before the destruction and destroyed after it.
func TestAHoldAgainstADestruction(t *testing.T) {
	o := open(t)
	const b = "/v1/agencies/BAY"
	o.want("a rule", 200, "Boss", boss, "PUT", b+"/settings", obj{"name": "Bayline", "state": "TX", "timezone": "America/Chicago", "keeping": obj{"years": 10, "until_age": 21, "checked_with": "Lee Example", "state_law": "x"}})
	for i := range 15 {
		id := fmt.Sprint("R", i)
		o.want("trip", 200, "program", nil, "PUT", b+"/trips", obj{"trips": []obj{trip(id, "Pat Madeup", "1950-01-02", "2015-06-01")}})
		lot := dig(o.want("lot", 200, "Rae", rae, "POST", b+"/lots", obj{"trip_ids": []string{id}}), "batch_id").(string)
		o.want("approve", 200, "Boss", boss, "POST", b+"/lots/"+lot, obj{"do": "approve"})
		var wg sync.WaitGroup
		done, held := 0, 0
		var after string
		wg.Go(func() {
			done, _, _ = o.ask("Rae", rae, "POST", b+"/lots/"+lot, obj{"do": "done", "how": "x", "proof": "x"})
		})
		wg.Go(func() {
			held, _, _ = o.ask("program", nil, "POST", b+"/holds", obj{"why": "Lawsuit", "trip_ids": []string{id}})
			_, _, after = o.ask("program", nil, "GET", b+"/keeping/"+id, nil)
		})
		wg.Wait()
		_, _, end := o.ask("program", nil, "GET", b+"/keeping/"+id, nil)
		gone := func(s string) bool { return strings.Contains(s, `"destroyed_on":"2027`) }
		if held != 200 || done == 200 && !gone(after) || done != 200 && gone(end) {
			t.Fatalf("%s: done %d, held %d, gone after the hold %v, in the end %v", id, done, held, gone(after), gone(end))
		}
	}
}

func TestABreachFromStartToEnd(t *testing.T) {
	o := open(t)
	who := func(name string) obj {
		return obj{"agency_id": "BAY", "patient": obj{"name": name, "dob": "1950-01-02"}, "state": "TX", "address": "1 Example Road", "what": []string{"name"}, "trip_ids": []string{"T1"}}
	}
	o.want("at an agency nobody knows", 400, "Boss", boss, "POST", "/v1/breaches", obj{"title": "x", "what_happened": "x", "found_on": "2027-01-04", "people": []obj{{"agency_id": "NO", "patient": obj{"name": "x"}}}}, "not on file")
	id := dig(o.want("written down", 200, "Boss", boss, "POST", "/v1/breaches", obj{"title": "Fax", "what_happened": "A fax went to the wrong number.", "found_on": "2027-01-04", "people": []obj{who("Pat Madeup")}}), "breach", "breach_id").(string)
	at := "/v1/breaches/" + id
	o.want("two more", 200, "Boss", boss, "POST", at+"/change", obj{"people": []obj{who("Kim Other"), who("<b>Lee</b>")}}, `"people":3`)
	o.want("counted for another program", 200, "program", nil, "GET", "/v1/counts", nil, `"open":1`, `"late":0`)
	o.want("counted for a person", 403, "Boss", boss, "GET", "/v1/counts", nil)
	o.want("it is on the first page", 200, "Boss", boss, "GET", "/v1/agencies/BAY/work", nil, "Tell Bayline")
	if _, _, s := o.ask("Rae", rae, "GET", "/v1/agencies/BAY/work", nil); strings.Contains(s, "Tell Bayline") {
		t.Error("someone who may not see breaches sees one")
	}
	o.want("decided", 200, "Boss", boss, "POST", at+"/events", obj{"type": "decided", "on": "2027-01-05", "result": "breach"}, `"state":"breach"`, "What they can do")
	o.want("the letter is not complete", 400, "Boss", boss, "POST", at+"/events", obj{"type": "told", "who": "people", "agency_id": "BAY", "on": "2027-01-05", "text": "Mailing 1"}, "Missing")
	o.want("a letter with gaps says so", 200, "Boss", boss, "GET", at+"/letters/0", nil, "[what they can do]")
	o.want("the words", 200, "Boss", boss, "POST", at+"/change", obj{"words": obj{"what_they_can_do": "Read your statements.", "what_we_do": "Numbers are read back now.", "contact": "555-010-0100"}}, `"letter_lacks":[]`)
	o.want("a word that is not one of ours", 400, "Boss", boss, "POST", at+"/change", obj{"words": obj{"found_on": "2027-01-05"}})
	l := fmt.Sprint(o.want("the letter", 200, "Boss", boss, "GET", at+"/letters/1", nil)["letter"])
	for _, w := range []string{"Kim Other", "January 4, 2027", "wrong number", "Read your statements.", "read back now", "555-010-0100", "Bayline"} {
		if !strings.Contains(l, w) {
			t.Errorf("the letter lacks %q: %s", w, l)
		}
	}
	for _, x := range []string{"agency", "people", "hhs"} {
		o.want("told: "+x, 200, "Boss", boss, "POST", at+"/events", obj{"type": "told", "who": x, "agency_id": "BAY", "on": "2027-01-05", "text": "Proof"})
	}
	o.want("closed", 200, "Boss", boss, "POST", at+"/events", obj{"type": "closed", "on": "2027-01-05"}, `"state":"closed"`)
	o.want("then it is shut", 400, "Boss", boss, "POST", at+"/change", obj{"people": []obj{who("Late One")}}, "Open it again")
	o.want("someone who is not in it", 404, "Boss", boss, "GET", at+"/letters/3", nil)
	o.want("no such breach", 404, "Boss", boss, "GET", "/v1/breaches/B-NONE", nil)
}

func TestEveryLetterCanBeWritten(t *testing.T) {
	o := open(t)
	if _, err := o.s.DB.Exec(t.Context(), "TRUNCATE privacy.agencies CASCADE"); err != nil {
		t.Fatal(err)
	}
	if err := fake.Demo(t.Context(), o.s); err != nil {
		t.Fatal(err)
	}
	if fake.Demo(t.Context(), o.s) == nil {
		t.Error("the demo filled a database that was in use")
	}
	// One of each kind, done; one that took longer; one that was looked at again.
	for kind := range book.Kinds {
		in := obj{"kind": kind, "patient": obj{"name": "Pat Letter", "dob": "1950-01-02"}, "asked_by": "representative", "asker_name": "Terry Sample", "received_on": "2027-01-02", "written": true, "signed": true, "what": "x", "to": "A lawyer", "address": "9 Sample Street", "who_is_not": "My brother"}
		at := "/v1/agencies/BAY/requests/" + dig(o.want(kind, 200, "Boss", boss, "POST", "/v1/agencies/BAY/requests", in), "request", "request_id").(string) + "/events"
		todo := []obj{{"type": "who", "text": "x"}, {"type": "more_time", "text": "In storage", "until": "2027-02-20"}, {"type": "granted"}}
		if kind == "limit" || kind == "reach" {
			todo = append(todo[:1], todo[2])
		}
		if kind == "copy" {
			todo[2] = obj{"type": "granted", "part": true, "ground": "danger", "judge": "Dr. One", "text": "One page"}
			todo = append(todo, obj{"type": "ask_review"}, obj{"type": "reviewed", "judge": "Dr. Two", "text": "You may have it"})
		}
		for _, e := range todo {
			e["on"] = "2027-01-05"
			o.want(fmt.Sprint(kind, " ", e["type"]), 200, "Boss", boss, "POST", at, e)
		}
	}
	list := dig(o.want("requests", 200, "Boss", boss, "GET", "/v1/agencies/BAY/requests", nil), "requests").([]any)
	n := 0
	for _, x := range list {
		for _, w := range dig(x, "view", "letters").([]any) {
			at := fmt.Sprintf("/v1/agencies/BAY/requests/%s/letters/%s", dig(x, "request_id"), w)
			l := dig(o.want(at, 200, "Boss", boss, "GET", at, nil), "letter")
			s := fmt.Sprint(l)
			if n++; dig(l, "title") == "" || len(dig(l, "lacks").([]any)) > 0 {
				t.Errorf("%s: %s", at, s)
			}
			if w == "refused" && (!strings.Contains(s, "555-010-0142") || !strings.Contains(s, "Secretary of Health") || !strings.Contains(s, "The reason")) {
				t.Errorf("a refusal lacks what the rule asks for: %s", s)
			}
		}
	}
	if n < 17 {
		t.Errorf("only %d letters were tried", n)
	}
	o.want("a letter there is not", 400, "Boss", boss, "GET", fmt.Sprintf("/v1/agencies/BAY/requests/%s/letters/nothing", dig(list, 0, "request_id")), nil)
	// Every rule the screen names is on the list of rules.
	work := dig(o.want("work", 200, "Boss", boss, "GET", "/v1/agencies/BAY/work", nil), "work").([]any)
	for _, w := range work {
		if id := dig(w, "rule").(string); id != "" && id != "ours" && law.Rule(id).Title == "" {
			t.Errorf("no rule called %q", id)
		}
	}
}
