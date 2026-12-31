package serve_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/coverage/auth"
)

func (r *rig) again(id string) (int, auth.Result) {
	r.t.Helper()
	code, m := r.post("/v1/authorizations/again", map[string]string{"request_id": id})
	b, _ := json.Marshal(m)
	var out auth.Result
	json.Unmarshal(b, &out)
	if code != 200 {
		out.Why = fmt.Sprint(m["message"])
	}
	return code, out
}

// later moves the clock, so that asking again is allowed.
func (r *rig) later(d time.Duration) {
	at := r.c.Now().Add(d)
	r.c.Now = func() time.Time { return at }
	r.desk.Now = r.c.Now
}

func says(s ...string) func(string) []string { return func(string) []string { return s } }

const event, days, line1, line2 = "HL*4*3*EV*1", "DTP*AAH*RD8*20270104-20270226", "SV1*HC:A0428:RJ**UN*24", "SV1*HC:A0428:JR**UN*24"

func pending(t *testing.T, ref string) *rig {
	r := start(t)
	s := []string{"HCR*A4**0U"}
	if ref != "" {
		s = append(s, "REF*NT*"+ref)
	}
	r.house.Approve = says(s...)
	if _, out := r.auth(rides("A1")); out.Status != "pending" || out.PayerRef != ref {
		t.Fatalf("%+v", out)
	}
	return r
}

func TestAgainOnTheWire(t *testing.T) {
	r := pending(t, "F100")
	r.house.Inquire = says(event, "UM*HS", "HCR*A1*AU55", "REF*NT*F100", days, "HL*5*4*SS*0", line1, "HL*6*4*SS*0", line2)
	code, out := r.again("A1")
	if code != 200 || out.Status != "approved" || out.Number != "AU55" || out.ValidTo != "2027-02-26" || out.DecidedBy != "Meridian Health Plan" || out.LookedAt == "" {
		t.Fatalf("%d %+v", code, out)
	}
	h := r.house.Heard()
	s := h[len(h)-1]
	for _, want := range []string{"*005010X215~", "~BHT*0007*28*LM", "~HL*4*3*EV*0~TRN*1*LM", "~UM*HS~REF*NT*F100~DTP*AAH*RD8*20270104-20270226~SE*"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s in\n%s", want, s)
		}
	}
	for _, x := range []string{".278", ".278-answer"} {
		if _, err := os.Stat(filepath.Join(r.dir, "files", out.LookedTrace+x)); err != nil {
			t.Error(err)
		}
	}
	r.open() // a restart
	if _, now := r.auth(rides("A1")); now.Number != "AU55" || now.Trace == now.LookedTrace {
		t.Errorf("after a restart: %+v", now)
	}
	if code, _ := r.again("A1"); code != 409 {
		t.Error("asked about something decided", code)
	}
}

// Every answer that is not surely about this request leaves it as it was.
func TestAgainOnlyMine(t *testing.T) {
	ok := []string{"HCR*A1*AU55", days, "HL*5*4*SS*0", line1}
	with := func(s ...string) []string { return append([]string{event}, append(s, ok...)...) }
	for _, x := range []struct {
		name, ref string
		answer    []string
		want      string // status after
		say       string
	}{
		{"by number", "F100", with("REF*NT*F100"), "approved", "said where"},
		{"by number, no", "F100", []string{event, "REF*NT*F100", "HCR*A3**0V"}, "denied", "said where"},
		{"by number, still open", "F100", []string{event, "REF*NT*F100", "HCR*A4**0U"}, "pending", "said where"},
		{"by number, part", "F100", []string{event, "REF*NT*F100", "HCR*A2*AU55"}, "needs_person", "said where"},
		{"by number, other days", "F100", []string{event, "REF*NT*F100", "HCR*A1*AU55", "DTP*AAH*RD8*20270104-20270110"}, "needs_person", "said where"},
		{"another number", "F100", with("REF*NT*F999"), "pending", "shows nothing"},
		{"the right one of two", "F100", append(with("REF*NT*F999"), "HL*6*3*EV*1", "REF*NT*F100", "HCR*A3**0V"), "denied", "said where"},
		{"by days and rides", "", append([]string{event}, ok...), "approved", "said where"},
		{"two for these days", "", append(append([]string{event}, ok...), "HL*6*3*EV*1", "HCR*A3**0V", days, "HL*7*6*SS*0", line1), "pending", "more than one"},
		{"other days", "", []string{event, "HCR*A1*AU55", "DTP*AAH*RD8*20270105-20270226", "HL*5*4*SS*0", line1}, "pending", "shows nothing"},
		{"approved for longer than asked", "", []string{event, "HCR*A1*AU55", days, "DTP*007*RD8*20270101-20270331", "HL*5*4*SS*0", line1}, "approved", "said where"},
		{"the same, the other way round", "", []string{event, "HCR*A1*AU55", "DTP*007*RD8*20270101-20270331", days, "HL*5*4*SS*0", line1}, "approved", "said where"},
		{"longer, and other rides' days", "", []string{event, "HCR*A1*AU55", "DTP*AAH*RD8*20270105-20270226", "DTP*007*RD8*20270101-20270331", "HL*5*4*SS*0", line1}, "pending", "shows nothing"},
		{"longer, and no days of rides", "", []string{event, "HCR*A1*AU55", "DTP*007*RD8*20270101-20270331", "HL*5*4*SS*0", line1}, "pending", "shows nothing"},
		{"good for fewer days than the rides", "", []string{event, "HCR*A1*AU55", days, "DTP*007*RD8*20270104-20270131", "HL*5*4*SS*0", line1}, "needs_person", "said where"},
		{"other rides", "", []string{event, "HCR*A1*AU55", days, "HL*5*4*SS*0", "SV1*HC:A0426:RJ**UN*24"}, "pending", "shows nothing"},
		{"no days", "", []string{event, "HCR*A1*AU55", "HL*5*4*SS*0", line1}, "pending", "shows nothing"},
		{"no rides", "", []string{event, "HCR*A1*AU55", days}, "pending", "shows nothing"},
		{"nothing there", "", []string{event, "AAA*Y**AA*C"}, "pending", "no such request"},
		{"cannot look", "", []string{event, "AAA*Y**42*R"}, "pending", "code 42"},
		{"another person", "F100", append([]string{"NM1*IL*1*STOCKARD*NELL****MI*ZZ1"}, with("REF*NT*F100")...), "pending", "another person"},
		{"another birth date", "F100", append([]string{"DMG*D8*19510505"}, with("REF*NT*F100")...), "pending", "another person"},
		{"not a decision", "F100", []string{event, "REF*NT*F100"}, "needs_person", "said where"},
		{"a question back", "F100", []string{event, "XYZ*1"}, "pending", "could not be read"},
	} {
		t.Run(x.name, func(t *testing.T) {
			r := pending(t, x.ref)
			r.house.Inquire = says(x.answer...)
			code, out := r.again("A1")
			if code != 200 || out.Status != x.want || !strings.Contains(out.Looked, x.say) {
				t.Errorf("%d %+v", code, out)
			}
			if (out.Number != "") != (x.want == "approved") {
				t.Errorf("number %q", out.Number)
			}
			if x.ref != "" && out.PayerRef != x.ref {
				t.Errorf("the payer's file number became %q", out.PayerRef)
			}
			if out.Status == "pending" {
				if code, _ := r.auth(func() auth.Request { q := rides("A2"); return q }()); code != 409 {
					t.Error("a second request for the same rides went out")
				}
			}
		})
	}
}

// The answer to one request must never land on another.
func TestAgainTwoRequests(t *testing.T) {
	r := pending(t, "")
	if code, m := r.post("/v1/authorizations/decisions", auth.Decision{RequestID: "A1", Decision: "denied", Person: "D. Biller", Date: "2026-12-30", Reason: "Phone"}); code != 200 {
		t.Fatal(m)
	}
	q := rides("A2") // asked anew after the no
	if _, out := r.auth(q); out.Status != "pending" {
		t.Fatalf("%+v", out)
	}
	r.house.Inquire = says(event, "HCR*A3**0V", days, "HL*5*4*SS*0", line1)
	if _, out := r.again("A2"); out.Status != "pending" || !strings.Contains(out.Looked, "more than once") {
		t.Errorf("the old no was taken for the new request: %+v", out)
	}

	r = start(t)
	r.house.Approve = says("HCR*A3**0V", "REF*NT*F1")
	r.auth(rides("A1"))
	r.house.Approve = says("HCR*A4**0U")
	r.auth(rides("A2"))
	r.house.Inquire = says(event, "HCR*A3**0V", "REF*NT*F1", days, "HL*5*4*SS*0", line1)
	if _, out := r.again("A2"); out.Status != "pending" {
		t.Errorf("a case with the number of another request was taken: %+v", out)
	}
	r.later(2 * time.Hour)
	r.house.Inquire = says(event, "HCR*A3**0V", "REF*NT*F1", days, "HL*5*4*SS*0", line1, "HL*6*3*EV*1", "HCR*A1*AU2", "REF*NT*F2", days, "HL*7*6*SS*0", line1)
	if _, out := r.again("A2"); out.Status != "approved" || out.Number != "AU2" || out.PayerRef != "F2" {
		t.Errorf("%+v", out)
	}
}

func TestAgainAfterALostAnswer(t *testing.T) {
	r := start(t)
	r.house.SetFault(func(_ int, w http.ResponseWriter, _ string) (bool, func(string) string) {
		http.Error(w, "down", 502)
		return true, nil
	})
	if _, out := r.auth(rides("A1")); out.Status != "unsure" {
		t.Fatalf("%+v", out)
	}
	if code, out := r.again("A1"); code != 200 || out.Status != "unsure" || !strings.Contains(out.Looked, "No usable answer") {
		t.Errorf("%d %+v", code, out)
	}
	r.house.SetFault(nil)
	n := len(r.house.Heard())
	if r.again("A1"); len(r.house.Heard()) != n {
		t.Error("asked twice within the hour")
	}
	r.later(time.Hour)
	if _, out := r.again("A1"); out.Status != "unsure" || !strings.Contains(out.Looked, "no such request") {
		t.Errorf("%+v", out)
	}
	r.later(time.Hour)
	r.house.Inquire = says(event, "HCR*A4**0U", "REF*NT*F7", days, "HL*5*4*SS*0", line1)
	if _, out := r.again("A1"); out.Status != "pending" || out.PayerRef != "F7" {
		t.Errorf("%+v", out)
	}
}

func TestWaiting(t *testing.T) {
	r := pending(t, "F100")
	q := rides("M1")
	q.PayerID, q.MemberID, q.TripID, q.From = "MCD", "123456789", "T1", "2027-01-02"
	if _, out := r.auth(q); out.Status != "pending" {
		t.Fatalf("%+v", out)
	}
	if code, out := r.again("M1"); code != 422 || !strings.Contains(out.Why, "call it") {
		t.Errorf("a payer without this inquiry: %d %+v", code, out)
	}
	if code, _ := r.again("NONE"); code != 409 {
		t.Error("unknown request", code)
	}
	list := func(agency string) (s string) {
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/v1/authorizations/waiting?agency_id="+agency, nil))
		var x struct{ Waiting []auth.Waiting }
		if err := json.Unmarshal(w.Body.Bytes(), &x); err != nil || w.Code != 200 {
			t.Fatal(w.Code, err)
		}
		for _, y := range x.Waiting {
			s += fmt.Sprint(y.Result.RequestID, y.CanAsk, " ")
		}
		return
	}
	if s := list("BAY"); s != "M1 false A1 true " && s != "M1false A1true " {
		t.Errorf("%q", s)
	}
	if s := list("CFA"); s != "" {
		t.Errorf("another agency sees %q", s)
	}
	r.house.Inquire = says(event, "REF*NT*F100", "HCR*A3**0V")
	r.again("A1")
	if s := list(""); strings.Contains(s, "A1") {
		t.Errorf("a decided request still waits: %q", s)
	}
}

func TestAgainDamaged(t *testing.T) {
	rnd := rand.New(rand.NewSource(215))
	for i := range 150 {
		r := pending(t, "F100")
		r.house.Inquire = says(event, "HCR*A1*AU55", "REF*NT*F100", days, "HL*5*4*SS*0", line1, "HL*6*4*SS*0", line2)
		r.house.SetFault(func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(s string) string {
				b := []byte(s)
				for range 1 + i%4 {
					b[rnd.Intn(len(b))] = byte(32 + rnd.Intn(95))
				}
				return string(b[:len(b)-rnd.Intn(2)*rnd.Intn(len(b))])
			}
		})
		code, out := r.again("A1")
		if code != 200 && code != 503 {
			t.Fatal(i, code, out)
		}
		if out.Status == "approved" && (out.ValidFrom > "2027-01-04" || out.ValidTo < "2027-02-26" || out.Number == "") {
			t.Errorf("%d: %+v", i, out)
		}
	}
}

func TestAgainNotAnAnswer(t *testing.T) {
	r := pending(t, "F100")
	r.house.Inquire = says(event, "REF*NT*F100", "HCR*A1*AU55")
	for name, change := range map[string]func(string) string{
		"another question's answer": func(s string) string {
			h := r.house.Heard()
			tr := strings.Split(strings.Split(h[len(h)-1], "~TRN*1*")[1], "*")[0]
			return strings.ReplaceAll(s, tr, "LMSOMETHINGELSE")
		},
		"our own question": func(string) string {
			h := r.house.Heard()
			return h[len(h)-1]
		},
	} {
		r.later(2 * time.Hour)
		r.house.SetFault(func(int, http.ResponseWriter, string) (bool, func(string) string) { return false, change })
		if _, out := r.again("A1"); out.Status != "pending" || strings.Contains(out.Looked, "said where") {
			t.Errorf("%s: %+v", name, out)
		}
	}
}

// Gulfstar takes 51 for a numbered case, and 28 when there is no number.
func TestAgainPurpose(t *testing.T) {
	for ref, want := range map[string]string{"F100": "~BHT*0007*51*", "": "~BHT*0007*28*"} {
		r := start(t)
		s := []string{"HCR*A4**0U"}
		if ref != "" {
			s = append(s, "REF*NT*"+ref)
		}
		r.house.Approve = says(s...)
		q := rides("A1")
		q.PayerID = "ADV"
		r.auth(q)
		r.again("A1")
		h := r.house.Heard()
		if !strings.Contains(h[len(h)-1], want) {
			t.Errorf("with number %q: no %s in %s", ref, want, h[len(h)-1])
		}
	}
}

func TestAgainAfterNeverArrived(t *testing.T) {
	r := start(t)
	r.house.Approve = says("HCR*CT")
	r.auth(rides("A1"))
	if code, m := r.post("/v1/authorizations/decisions", auth.Decision{RequestID: "A1", Decision: "never_arrived", Person: "D. Biller", Date: "2026-12-30", Reason: "Phone"}); code != 200 {
		t.Fatal(m)
	}
	r.house.Approve = says("HCR*A4**0U")
	r.auth(rides("A2"))
	r.house.Inquire = says(event, "HCR*A1*AU55", days, "HL*5*4*SS*0", line1)
	if _, out := r.again("A2"); out.Status != "approved" {
		t.Errorf("%+v", out)
	}
}

// From one hospital to a second, and the same day on to a third (world/BUGS.md 91).
func TestTwoTransfersOnOneDay(t *testing.T) {
	r := start(t)
	r.house.Approve = says("HCR*A4**0U")
	at := func(street, zip string) auth.Place {
		return auth.Place{Letter: "H", Name: "Hospital", Street: street, City: "Houston", State: "TX", Zip: zip}
	}
	ride := func(id string, from, to auth.Place) auth.Request {
		q := rides(id)
		q.TripID, q.To, q.Rides, q.RoundTrip, q.Repetitive, q.Origin, q.Destination = id, q.From, 1, false, false, from, to
		return q
	}
	one, two, three := at("1 First Road", "77001"), at("2 Second Street", "77002"), at("3 Third Way", "77003")
	if code, out := r.auth(ride("B1", one, two)); code != 200 {
		t.Fatal(out.Why)
	}
	if code, out := r.auth(ride("B2", two, three)); code != 200 || out.Status != "pending" {
		t.Error("the second transfer cannot be asked about:", out.Why)
	}
	for id, q := range map[string]auth.Request{"B5": ride("B5", one, three), "B6": ride("B6", three, two)} { // one end is the same
		if code, out := r.auth(q); code != 200 {
			t.Error(id, out.Why)
		}
	}
	for name, q := range map[string]auth.Request{"the same ride": ride("B3", one, two), "the same, spelled another way": ride("B4", at("1 FIRST RD", "77001-1234"), at("2 second st.", "77002"))} {
		if code, _ := r.auth(q); code != 409 {
			t.Errorf("%s was asked about twice", name)
		}
	}
	// The plan names only letters, so nobody can tell which of the two it means.
	r.house.Inquire = says(event, "HCR*A1*AU55", "DTP*AAH*D8*20270104", "HL*5*4*SS*0", "SV1*HC:A0428:HH**UN*1")
	if _, out := r.again("B2"); out.Status != "pending" || !strings.Contains(out.Looked, "more than once") {
		t.Errorf("%+v", out)
	}
	// Standing rides from a new address in the same weeks still count as the same.
	a, b := rides("C1"), rides("C2")
	b.Origin.Street, b.TripID = "9 New Home Lane", "T10"
	r.auth(a)
	if code, _ := r.auth(b); code != 409 {
		t.Error("two requests for one series")
	}
}
