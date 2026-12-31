package serve_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
)

func rides(id string) auth.Request {
	return auth.Request{RequestID: id, AgencyID: "BAY", TripID: "T9", PayerID: "COM", LastName: "Stockard", FirstName: "Nell", BirthDate: "1950-05-05", Sex: "F", MemberID: "MH5510", Code: "A0428", From: "2027-01-04", To: "2027-02-26", Rides: 48, RoundTrip: true, Repetitive: true,
		MilesTenths: 123, Diagnoses: []string{"N18.6", "Z99.2"}, Reason: "Cannot sit up because of a sacral wound", Stretcher: true, BedConfined: true,
		Origin: auth.Place{Letter: "R", Name: "Home", Street: "1 Example Street", City: "Houston", State: "TX", Zip: "77001"}, Destination: auth.Place{Letter: "J", Name: "Example Dialysis", Street: "2 Example Way", City: "Houston", State: "TX", Zip: "77002"},
		Certification: auth.Certification{DocumentID: "D1", SignerName: "A. Example", SignedOn: "2026-12-20", Certifies: true}}
}

func (r *rig) auth(q auth.Request) (int, auth.Result) {
	r.t.Helper()
	code, m := r.post("/v1/authorizations", q)
	b, _ := json.Marshal(m)
	var out auth.Result
	json.Unmarshal(b, &out)
	if code != 200 {
		out.Why = fmt.Sprint(m["message"])
	}
	return code, out
}

func (r *rig) sent() (n int) {
	for _, s := range r.house.Heard() {
		if strings.Contains(s, "*278*") {
			n++
		}
	}
	return
}

func TestApprovalOnTheWire(t *testing.T) {
	r := start(t)
	code, out := r.auth(rides("A1"))
	if code != 200 || out.Status != "approved" || out.Number == "" || out.ValidFrom != "2027-01-04" || out.ValidTo != "2027-02-26" {
		t.Fatalf("%d %+v", code, out)
	}
	s := r.house.Heard()[0]
	for _, want := range []string{"~ST*278*0001*005010X217~BHT*0007*13*LM", "~NM1*X3*2*MERIDIAN HEALTH PLAN*****PI*COM01~", "~HL*4*3*EV*1~TRN*1*LM", "~UM*HS*I*56*41:B~DTP*AAH*RD8*20270104-20270226~HI*ABK:N186*ABF:Z992~CRC*07*Y*09*04*12~",
		"~CR1***X**DH*13***HOME TO EXAMPLE DIALYSIS AND BACK*CANNOT SIT UP BECAUSE OF A SACRAL WOUND~NM1*PW*2*HOME~N3*1 EXAMPLE STREET~N4*HOUSTON*TX*77001~NM1*FS*2*EXAMPLE DIALYSIS~",
		"~HL*5*4*SS*0~SV1*HC:A0428:RJ**UN*24~HL*6*4*SS*0~SV1*HC:A0428:JR**UN*24~SE*"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s in\n%s", want, s)
		}
	}
}

func TestOnlyWhatTheRecordsSay(t *testing.T) {
	r := start(t)
	q := rides("A1")
	q.Stretcher, q.BedConfined = false, false
	r.auth(q)
	if !strings.Contains(r.house.Heard()[0], "~CRC*07*Y*09~") {
		t.Error("claimed a condition nobody recorded")
	}
	for name, f := range map[string]func(*auth.Request){
		"no certification":  func(q *auth.Request) { q.Certification = auth.Certification{} },
		"unsigned":          func(q *auth.Request) { q.Certification.SignedOn = "" },
		"signed tomorrow":   func(q *auth.Request) { q.Certification.SignedOn = "2026-12-31" },
		"does not certify":  func(q *auth.Request) { q.Certification.Certifies = false },
		"signed too early":  func(q *auth.Request) { q.Certification.SignedOn = "2026-11-04" },
		"an emergency":      func(q *auth.Request) { q.Code = "A0429" },
		"no reason":         func(q *auth.Request) { q.Reason = " " },
		"no diagnosis":      func(q *auth.Request) { q.Diagnoses = nil },
		"odd round trips":   func(q *auth.Request) { q.Rides = 47 },
		"half an address":   func(q *auth.Request) { q.Destination.Street = "" },
		"payer uses a form": func(q *auth.Request) { q.PayerID = "MCR" },
	} {
		q := rides("B-" + name)
		q.From, q.To = "2027-01-04", "2027-02-26"
		f(&q)
		q.MemberID = "OTHER" + q.MemberID
		before := r.sent()
		if code, out := r.auth(q); code != 422 || r.sent() != before {
			t.Errorf("%s: %d %s", name, code, out.Why)
		}
	}
	q = rides("OK")
	q.MemberID, q.Certification.SignedOn = "MH9", "2026-11-05" // exactly 60 days before
	if code, out := r.auth(q); code != 200 {
		t.Errorf("60 days is still good: %s", out.Why)
	}
}

func TestNeverTwoRequests(t *testing.T) {
	r := start(t)
	_, first := r.auth(rides("A1"))
	if _, again := r.auth(rides("A1")); again.Number != first.Number || r.sent() != 1 {
		t.Error("asked twice for one request")
	}
	q := rides("A1")
	q.Rides = 50
	if code, _ := r.auth(q); code != 409 {
		t.Error("one request_id took two different requests")
	}
	if code, _ := r.auth(rides("A2")); code != 409 || r.sent() != 1 {
		t.Error("a second request for the same rides went out")
	}
	back := rides("A3") // the way home alone is already in the round trip
	back.RoundTrip, back.Rides, back.From, back.To = false, 1, "2027-01-05", "2027-01-05"
	back.Origin, back.Destination = back.Destination, back.Origin
	if code, _ := r.auth(back); code != 409 {
		t.Error("asked again for half of an approved round trip")
	}
	later := rides("A4")
	later.From, later.To, later.Certification.SignedOn = "2027-02-27", "2027-03-31", "2026-12-30"
	if code, out := r.auth(later); code != 200 {
		t.Errorf("the next series: %s", out.Why)
	}
	// Many at once, as when two programs run.
	r = start(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, _ := json.Marshal(rides(fmt.Sprint("C", i%2)))
			w := httptestPost(r, "/v1/authorizations", b)
			if w != 200 && w != 409 {
				t.Error(w)
			}
		}()
	}
	wg.Wait()
	if r.sent() != 1 {
		t.Errorf("%d requests went out", r.sent())
	}
}

func TestDecisions(t *testing.T) {
	for _, x := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"approved", []string{"HCR*A1*AU1"}, "approved"},
		{"approved by ride", []string{"HL*5*4*SS*0", "HCR*A1*AU1", "SV1*HC:A0428:RJ**UN*24", "HL*6*4*SS*0", "HCR*A1*AU1", "SV1*HC:A0428:JR**UN*24"}, "approved"},
		{"approved for longer", []string{"HCR*A1*AU1", "DTP*AAH*RD8*20270101-20270401"}, "approved"},
		{"runs out in time", []string{"HCR*A1*AU1", "DTP*AAH*RD8*20270104-20270226", "DTP*036*D8*20270131"}, "needs_person"},
		{"approved without a number", []string{"HCR*A1"}, "needs_person"},
		{"only a month", []string{"HCR*A1*AU1", "DTP*AAH*RD8*20270104-20270131"}, "needs_person"},
		{"only one way", []string{"HL*5*4*SS*0", "HCR*A1*AU1", "SV1*HC:A0428:RJ**UN*24", "HL*6*4*SS*0", "HCR*A3**13", "SV1*HC:A0428:JR**UN*24"}, "needs_person"},
		{"fewer rides", []string{"HCR*A1*AU1", "HL*5*4*SS*0", "SV1*HC:A0428:RJ**UN*20"}, "needs_person"},
		{"another level", []string{"HCR*A1*AU1", "HL*5*4*SS*0", "SV1*HC:A0426:RJ**UN*24"}, "needs_person"},
		{"part", []string{"HCR*A2*AU1"}, "needs_person"},
		{"changed", []string{"HCR*A6*AU1"}, "needs_person"},
		{"call us", []string{"HCR*CT"}, "needs_person"},
		{"a code nobody knows", []string{"HCR*Q1*AU1"}, "needs_person"},
		{"no decision", nil, "needs_person"},
		{"looking", []string{"HCR*A4**0U", "REF*NT*FILE7", "MSG*Awaiting records"}, "pending"},
		{"no", []string{"HCR*A3**13", "REF*NT*FILE7"}, "denied"},
		{"not needed", []string{"HCR*NA"}, "not_needed"},
		{"cannot take it", []string{"AAA*N**57*C"}, "needs_person"},
	} {
		r := start(t)
		r.house.Approve = func(string) []string { return append([]string{}, x.lines...) }
		code, out := r.auth(rides("A1"))
		if code != 200 || out.Status != x.want || out.Why == "" || (out.Number != "") != (x.want == "approved") {
			t.Errorf("%s: %d %+v", x.name, code, out)
		}
		if x.name == "looking" && (out.PayerRef != "FILE7" || !strings.Contains(out.Why, "Awaiting records")) {
			t.Errorf("%+v", out)
		}
	}
}

// When nobody can say whether the payer got the request, nothing goes out again
// until a person has asked.
func TestLostAnswers(t *testing.T) {
	r := start(t)
	r.house.Fault = func(int, http.ResponseWriter, string) (bool, func(string) string) {
		return false, func(s string) string { return s[:len(s)/2] }
	}
	_, out := r.auth(rides("A1"))
	if out.Status != "unsure" {
		t.Fatalf("%+v", out)
	}
	r.house.SetFault(nil)
	r.open() // a restart
	if _, out = r.auth(rides("A1")); out.Status != "unsure" || r.sent() != 1 {
		t.Errorf("%+v, %d sent", out, r.sent())
	}
	if code, _ := r.auth(rides("A2")); code != 409 {
		t.Error("a new number got around it")
	}
	d := auth.Decision{RequestID: "A1", Decision: "never_arrived", Person: "D. Biller", Date: "2026-12-30", Reason: "Called. They have nothing"}
	for i, f := range []func(*auth.Decision){func(d *auth.Decision) { d.Person = " " }, func(d *auth.Decision) { d.Reason = "" }, func(d *auth.Decision) { d.Date = "2027-01-01" }, func(d *auth.Decision) { d.RequestID = "X" }, func(d *auth.Decision) { d.Decision = "ok" }, func(d *auth.Decision) { d.Decision = "approved" }} {
		x := d
		f(&x)
		if code, _ := r.post("/v1/authorizations/decisions", x); code == 200 {
			t.Errorf("bad decision %d was taken", i)
		}
	}
	if code, m := r.post("/v1/authorizations/decisions", d); code != 200 {
		t.Fatal(m)
	}
	if _, out = r.auth(rides("A2")); out.Status != "approved" {
		t.Errorf("%+v", out)
	}
}

// The line drops after the payer has read the request, or the answer is for another one.
func TestMayHaveArrived(t *testing.T) {
	for name, f := range map[string]func(int, http.ResponseWriter, string) (bool, func(string) string){
		"line drops": func(_ int, w http.ResponseWriter, _ string) (bool, func(string) string) {
			c, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
			}
			if tc, ok := c.(*net.TCPConn); ok {
				tc.SetLinger(0) // a reset, not a clean end
			}
			c.Close()
			return true, nil
		},
		"another's answer": func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(s string) string { return strings.ReplaceAll(s, "*LM", "*LN") }
		},
	} {
		r := start(t)
		r.house.SetFault(f)
		if _, out := r.auth(rides("A1")); out.Status != "unsure" {
			t.Errorf("%s: %+v", name, out)
		}
		r.house.SetFault(nil)
		if r.auth(rides("A1")); r.sent() != 1 {
			t.Errorf("%s: sent %d times", name, r.sent())
		}
	}
}

// A crash between saving and hearing back leaves only the first line in the log.
func TestCrashWhileAsking(t *testing.T) {
	r := start(t)
	r.auth(rides("A1"))
	name := filepath.Join(r.dir, "authorizations.jsonl")
	b, _ := os.ReadFile(name)
	first := strings.SplitAfter(string(b), "\n")
	for _, cut := range []string{first[0], first[0] + first[1][:len(first[1])/2]} {
		os.WriteFile(name, []byte(cut), 0o600)
		r.open()
		if _, out := r.auth(rides("A1")); out.Status != "unsure" || r.sent() != 1 {
			t.Errorf("%+v, %d sent", out, r.sent())
		}
	}
}

func TestNothingThereToAsk(t *testing.T) {
	r := start(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	good := r.desk.Carrier
	r.desk.Carrier, _ = link.New(link.Settings{URL: "http://" + addr, PasswordEnv: "COVERAGE_TEST_PASSWORD"}, "S", true)
	if code, out := r.auth(rides("A1")); code != 503 {
		t.Fatalf("%d %+v", code, out)
	}
	if code, _ := r.auth(rides("A2")); code != 503 {
		t.Error("a request that never left still blocks another")
	}
	r.open() // it never left, so the same request may go, even after a restart
	r.desk.Carrier = good
	if code, out := r.auth(rides("A1")); code != 200 || out.Status != "approved" {
		t.Errorf("%d %+v", code, out)
	}
}

func TestLetterAfterPending(t *testing.T) {
	r := start(t)
	r.house.Approve = func(string) []string { return []string{"HCR*A4**0U"} }
	r.auth(rides("A1"))
	d := auth.Decision{RequestID: "A1", Decision: "approved", Number: "PA77", ValidFrom: "2027-01-04", ValidTo: "2027-02-26", Person: "D. Biller", Date: "2026-12-30", Reason: "Letter of December 30"}
	if code, m := r.post("/v1/authorizations/decisions", auth.Decision{RequestID: "A1", Decision: "never_arrived", Person: "D. Biller", Date: "2026-12-30", Reason: "x"}); code != 409 {
		t.Error("the payer had answered", m)
	}
	if code, m := r.post("/v1/authorizations/decisions", d); code != 200 || m["decided_by"] != "D. Biller" {
		t.Fatal(code, m)
	}
	r.open()
	if _, out := r.auth(rides("A1")); out.Number != "PA77" || out.Status != "approved" {
		t.Errorf("%+v", out)
	}
	if code, _ := r.post("/v1/authorizations/decisions", d); code != 409 {
		t.Error("an approval was decided again")
	}
}

// The app reads the approval from the coverage answer.
func TestApprovalReachesTheCoverageAnswer(t *testing.T) {
	r := start(t)
	q := rides("A1")
	q.From, q.To, q.Rides, q.Repetitive = "2026-12-20", "2026-12-20", 2, false
	r.auth(q)
	ask := check.Question{AgencyID: "BAY", TripID: "T9", LastName: "Stockard", FirstName: "Nell", BirthDate: "1950-05-05", ServiceDate: "2026-12-20", PayerName: "Medicare", MemberID: "0EG4TE5MK74"}
	get := func(trip string) (out *check.Approval) {
		ask.TripID = trip
		code, m := r.post("/eligibility", ask)
		if code != 200 {
			t.Fatal(m)
		}
		b, _ := json.Marshal(m)
		var x check.Result
		json.Unmarshal(b, &x)
		for _, c := range x.Covers {
			if c.Authorization != nil {
				if c.PayerID != "COM" {
					t.Error("it is on another payer's cover")
				}
				out = c.Authorization
			}
		}
		return
	}
	if a := get("T9"); a == nil || a.Decision != "approved" || a.Number == "" || a.From != "2026-12-20" {
		t.Errorf("%+v", a)
	}
	if a := get("T10"); a != nil {
		t.Error("another ride that day got the approval")
	}
}

func TestDamagedApprovals(t *testing.T) {
	rnd := rand.New(rand.NewSource(278))
	r := start(t)
	r.house.Approve = func(string) []string { return []string{"HCR*A1*AU1", "DTP*AAH*RD8*20270104-20270131"} } // good for a month only
	for i := range 400 {
		r.house.Fault = func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(s string) string {
				seg := strings.Split(s, "~")
				k := rnd.Intn(len(seg) - 1)
				if rnd.Intn(2) == 0 {
					return s[:rnd.Intn(len(s)-1)]
				}
				return strings.Join(append(append([]string{}, seg[:k]...), seg[k+1:]...), "~")
			}
		}
		q := rides(fmt.Sprint("D", i))
		q.MemberID = fmt.Sprint("M", i)
		if _, out := r.auth(q); out.Status == "approved" {
			t.Fatalf("damage made an approval: %+v", out)
		}
	}
}
