package desk

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/pass"
	"loadedmile/claims/sample"
)

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }
func miles(s string) *engine.Quantity {
	q, err := engine.ParseQuantity(s)
	if err != nil {
		panic(err)
	}
	return &q
}

func trip(id, like string, change func(*engine.Trip)) engine.Trip {
	for _, t := range sample.Batch().Trips {
		if t.TripID == like {
			t.TripID = id
			if change != nil {
				change(&t)
			}
			return t
		}
	}
	panic(like)
}

func plan(id string, c *engine.Contract) []engine.Payer {
	return []engine.Payer{{Kind: engine.Commercial, Name: "Plan " + id, OfficeAllyID: id, MemberID: "0RP5172048", Active: yes(), Contract: c}}
}

// batch has every kind of question in it, at two agencies.
func batch() *engine.Batch {
	b := sample.Batch()
	limit := 180
	full := func() *engine.Contract {
		return &engine.Contract{Source: "contract", FilingLimitDays: &limit, AuthForNonEmergency: no(), PCSForNonEmergency: no()}
	}
	b.Agencies[0].AcceptsAssignment = yes()
	second := b.Agencies[0]
	second.AgencyID, second.Name = "GUL", "Gulfside Sample EMS"
	b.Agencies = append(b.Agencies, second)
	b.Trips = []engine.Trip{
		trip("N1", "2001", func(t *engine.Trip) { t.Outcome, t.Payers = engine.NoTransport, plan("TESTA", full()) }),
		trip("N2", "2001", func(t *engine.Trip) {
			t.Outcome, t.Payers, t.DateOfService = engine.NoTransport, plan("TESTA", full()), "2026-12-05"
		}),
		trip("G1", "2001", func(t *engine.Trip) {
			t.AgencyID, t.Outcome, t.Payers = "GUL", engine.NoTransport, plan("TESTA", full())
		}),
		trip("T1", "2001", nil),
		trip("T2", "2001", nil),
		trip("M1", "2002", func(t *engine.Trip) { t.NearestAppropriate, t.TransportReason = no(), "preferred_physician" }),
		trip("D1", "2003", func(t *engine.Trip) { t.Payers = plan("TESTD", nil) }),
	}
	return b
}

type rig struct {
	*testing.T
	*Desk
	path string
}

func start(t *testing.T) *rig {
	t.Helper()
	r := &rig{T: t, path: filepath.Join(t.TempDir(), "answers.jsonl")}
	r.reopen()
	return r
}

func (r *rig) reopen() {
	r.Helper()
	a, err := OpenAnswers(r.path)
	if err != nil {
		r.Fatal(err)
	}
	r.Cleanup(a.Close)
	r.Desk = New(a)
	r.Now = func() time.Time { return time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC) }
	r.Load(batch())
}

func (r *rig) q(what, agency string) *Question {
	r.Helper()
	for _, q := range r.Questions(nil, agency, 0, 500).Questions {
		if q.What == what {
			return q
		}
	}
	r.Fatalf("no question %s for %q", what, agency)
	return nil
}

func (r *rig) status(trip string) string {
	for _, x := range r.report.Results {
		if x.TripID == trip {
			return x.Status
		}
	}
	return "?"
}

var quill = Who{Name: "R. Quill"}

func TestOneAnswerSettlesEveryTripOfAPlan(t *testing.T) {
	r := start(t)
	q := r.q(engine.AskNoTransport, "BAY")
	if q.Waiting != 2 || q.Only != 2 {
		t.Fatalf("%+v", q)
	}
	g := Given{QuestionID: q.QuestionID, Value: Value{Yes: no()}, Basis: "amendment 2"}
	if e, err := r.Try(nil, Who{}, g); err != nil || e.Closed != 2 || e.Loosened != 0 || r.status("N1") != engine.Held {
		t.Fatalf("%v %+v", err, e)
	}
	e, err := r.Give(nil, quill, g)
	if err != nil || e.Closed != 2 || r.status("N1") != engine.NotBillable || r.status("N2") != engine.NotBillable {
		t.Fatalf("%v %+v", err, e)
	}
	if r.status("G1") != engine.Held {
		t.Error("one agency's contract settled another agency's trip")
	}
	if _, err := r.TakeBack(nil, quill, e.Answer.AnswerID, "wrong year"); err != nil || r.status("N1") != engine.Held {
		t.Error(err, r.status("N1"))
	}
	if _, err := r.TakeBack(nil, quill, e.Answer.AnswerID, "again"); err == nil {
		t.Error("taken back twice")
	}
	// A term with dates covers only those trips.
	g.LastAnswer, g.From = r.q(engine.AskNoTransport, "BAY").LastAnswer, "2026-12-10"
	if e, err := r.Give(nil, quill, g); err != nil || e.Closed != 1 || e.Held != 1 || r.status("N2") != engine.Held {
		t.Errorf("%v %+v", err, e)
	}
}

// A plan that pays is asked about once more: how it wants the letters.
func TestAPlanThatPaysWithoutATransport(t *testing.T) {
	r := start(t)
	yes := true
	if _, err := r.Give(nil, quill, Given{QuestionID: r.q(engine.AskNoTransport, "BAY").QuestionID, Value: Value{Yes: &yes}, Basis: "amendment 2"}); err != nil {
		t.Fatal(err)
	}
	q := r.q(engine.AskLetters, "BAY")
	if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: "RR"}, Basis: "amendment 2"}); err == nil {
		t.Error("took letters nobody offered")
	}
	if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: engine.PickupTwice}, Basis: "amendment 2"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range r.Questions(nil, "BAY", 0, 50).Questions {
		if q.What == engine.AskLetters || q.What == engine.AskNoTransport {
			t.Errorf("still asked: %+v", q)
		}
	}
}

func TestAPlanWithNoContractAtAll(t *testing.T) {
	r := start(t)
	for range 5 { // each answer brings the next question
		open := r.Questions(nil, "BAY", 0, 50).Questions
		asked := false
		for _, q := range open {
			if q.PayerID != "TESTD" {
				continue
			}
			asked = true
			v := map[string]Value{engine.AskDeadline: {Days: 200}, engine.AskFilingCode: {Text: "ci"}, engine.AskPCS: {Yes: no()}, engine.AskAuth: {Yes: no()}}[q.What]
			if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: v, Basis: "page " + q.What}); err != nil {
				t.Fatal(q.What, err)
			}
			break
		}
		if !asked {
			break
		}
	}
	if r.status("D1") != engine.Ready {
		t.Fatalf("%+v", r.report.Results[6].Holds)
	}
	// Each term names its own source, and an invented one is not lent to the others.
	for _, c := range r.report.Results[6].Checks {
		if c.Rule == "filing_deadline" && !strings.Contains(c.Reason, "page filing_limit_days (R. Quill, 2026-12-30)") {
			t.Error(c.Reason)
		}
	}
}

func TestTwins(t *testing.T) {
	for name, c := range map[string]struct {
		v      Value
		t1, t2 string
	}{
		"two trips": {Value{Yes: yes()}, engine.Ready, engine.Ready}, "keep the first": {Value{Keep: "T1"}, engine.Ready, engine.NotBillable}, "keep the second": {Value{Keep: "T2"}, engine.NotBillable, engine.Ready},
	} {
		r := start(t)
		q := r.q(engine.SeparateTrips, "")
		if q.Waiting != 2 {
			t.Fatalf("%+v", q)
		}
		if d, err := r.Question(nil, q.QuestionID); err != nil || !strings.Contains(d.Trips[0].SoFar, "Trip "+d.Trips[0].TripID+" of ") || !strings.Contains(d.Trips[0].SoFar, "HELD.") {
			t.Errorf("%v %+v", err, d)
		}
		if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: c.v, Basis: "run reports"}); err != nil || r.status("T1") != c.t1 || r.status("T2") != c.t2 {
			t.Errorf("%s: %v %s %s", name, err, r.status("T1"), r.status("T2"))
		}
	}
}

func TestAnswersThatAreRefused(t *testing.T) {
	r := start(t)
	id := func(what string) string { return r.q(what, "BAY").QuestionID }
	for name, g := range map[string]Given{
		"no choice":           {QuestionID: id(engine.AskNoTransport), Basis: "page 3"},
		"no basis":            {QuestionID: id(engine.AskNoTransport), Value: Value{Yes: no()}, Basis: " a "},
		"long basis":          {QuestionID: id(engine.AskNoTransport), Value: Value{Yes: no()}, Basis: strings.Repeat("a", 301)},
		"dates backwards":     {QuestionID: id(engine.AskNoTransport), Value: Value{Yes: no()}, Basis: "page 3", From: "2026-12-02", To: "2026-12-01"},
		"dates on a trip":     {QuestionID: id(engine.SeparateTrips), Value: Value{Yes: yes()}, Basis: "page 3", From: "2026-12-02"},
		"not two, not one":    {QuestionID: id(engine.SeparateTrips), Value: Value{Yes: no()}, Basis: "page 3"},
		"two and one":         {QuestionID: id(engine.SeparateTrips), Value: Value{Yes: yes(), Keep: "T1"}, Basis: "page 3"},
		"keep another trip":   {QuestionID: id(engine.SeparateTrips), Value: Value{Keep: "M1"}, Basis: "page 3"},
		"no miles":            {QuestionID: id(engine.AskNearer), Value: Value{Text: "Bay Clinic"}, Basis: "page 3"},
		"zero miles":          {QuestionID: id(engine.AskNearer), Value: Value{Text: "Bay Clinic", Miles: miles("0")}, Basis: "page 3"},
		"zero days":           {QuestionID: id(engine.AskDeadline), Basis: "page 3"},
		"a question unknown":  {QuestionID: "q00", Value: Value{Yes: yes()}, Basis: "page 3"},
		"an answer not there": {QuestionID: id(engine.AskNoTransport), Value: Value{Yes: no()}, Basis: "page 3", LastAnswer: "a1"},
	} {
		if _, err := r.Give(nil, quill, g); err == nil {
			t.Errorf("%s was saved", name)
		}
	}
	if _, err := r.Give(nil, Who{Name: "  "}, Given{QuestionID: id(engine.AskNoTransport), Value: Value{Yes: no()}, Basis: "page 3"}); err == nil {
		t.Error("nobody answered it")
	}
	if raw, _ := os.ReadFile(r.path); len(raw) != 0 {
		t.Errorf("refused answers left %q", raw)
	}
	// Miles that make no sense are refused at once.
	q := r.q(engine.AskNearer, "BAY")
	if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: "Bay Clinic", Miles: miles("900")}, Basis: "a slip"}); err == nil || !strings.Contains(err.Error(), "is not nearer") {
		t.Fatal(err)
	}
	if e, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: "Bay Clinic", Miles: miles("2.5")}, Basis: "the map"}); err != nil || e.Ready != 1 {
		t.Error(err, e)
	}
}

// What the record says is never overruled, and the batch is not touched.
func TestTheRecordWins(t *testing.T) {
	limit := 30
	b := &engine.Batch{AsOf: "2026-12-30", Trips: []engine.Trip{
		trip("A", "2001", func(x *engine.Trip) {
			x.Payers = plan("P", &engine.Contract{Source: "contract", FilingLimitDays: &limit})
			x.ServiceLacked = "burn unit"
			x.NearestFacility = &engine.NearerPlace{Name: "Record", LoadedMiles: *miles("2"), Basis: "map", AnsweredBy: "Pat", AnsweredOn: "2026-12-29"}
		}),
	}}
	before, _ := json.Marshal(b)
	out := apply(b, []*Answer{
		{What: engine.AskDeadline, AgencyID: "BAY", PayerID: "P", Value: Value{Days: 400}, Basis: "x"}, {What: engine.AskAuth, AgencyID: "BAY", PayerID: "P", Value: Value{Yes: yes()}, Basis: "x"},
		{What: engine.AskLacked, AgencyID: "BAY", TripIDs: []string{"A"}, Value: Value{Text: "other"}}, {What: engine.AskNearer, AgencyID: "BAY", TripIDs: []string{"A"}, Value: Value{Text: "other", Miles: miles("1")}},
		{What: engine.SignerIsNotCrew, AgencyID: "ZZZ", TripIDs: []string{"A"}},
	})
	x := out.Trips[0]
	if c := x.Payers[0].Contract; *c.FilingLimitDays != 30 || c.AuthForNonEmergency == nil || !*c.AuthForNonEmergency || x.ServiceLacked != "burn unit" || x.NearestFacility.Name != "Record" || len(x.Answers) != 0 {
		t.Errorf("%+v %+v", c, x)
	}
	if after, _ := json.Marshal(b); !bytes.Equal(before, after) {
		t.Error("the batch was changed")
	}
}

func TestTheFileSurvives(t *testing.T) {
	r := start(t)
	q := r.q(engine.AskNoTransport, "BAY")
	if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Yes: no()}, Basis: "page 3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAnswers(r.path); err == nil {
		t.Fatal("two screens on one file")
	}
	r.answers.Close()
	if _, err := r.Give(nil, quill, Given{QuestionID: r.q(engine.AskNearer, "BAY").QuestionID, Value: Value{Text: "B", Miles: miles("1")}, Basis: "page 3"}); err == nil {
		t.Error("said saved after the file was closed")
	}
	// A crash in the middle of a line, with the lock left behind by a dead program.
	f, _ := os.OpenFile(r.path, os.O_APPEND|os.O_WRONLY, 0)
	io.WriteString(f, `{"answer":{"answer_id":"half`)
	f.Close()
	os.WriteFile(r.path+".lock", []byte("999999999"), 0o600)
	if a, err := ReadAnswers(r.path); err != nil || len(a.List) != 1 {
		t.Fatal(err)
	}
	r.reopen()
	if r.status("N1") != engine.NotBillable || len(r.answers.List) != 1 {
		t.Error("the answer is gone")
	}
	q = r.q(engine.AskNearer, "BAY")
	if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: "B", Miles: miles("1")}, Basis: "page 3"}); err != nil {
		t.Fatal(err)
	}
	r.answers.Close()
	r.reopen()
	if len(r.answers.List) != 2 {
		t.Errorf("%d answers", len(r.answers.List))
	}
	// Damage in the middle is reported, never skipped.
	r.answers.Close()
	raw, _ := os.ReadFile(r.path)
	os.WriteFile(r.path, append([]byte("garbage\n"), raw...), 0o600)
	if _, err := OpenAnswers(r.path); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Error(err)
	}
	if _, err := os.Stat(r.path + ".lock"); err == nil {
		t.Error("a failed start left its lock")
	}
}

func TestManyPeopleAtOnce(t *testing.T) {
	r := start(t)
	q := r.q(engine.AskNoTransport, "BAY")
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := range 20 {
		wg.Go(func() {
			r.Questions(nil, "", 0, 100)
			r.Question(nil, q.QuestionID)
			if _, err := r.Give(nil, Who{Name: fmt.Sprint("P", i)}, Given{QuestionID: q.QuestionID, Value: Value{Yes: no()}, Basis: "page 3"}); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
			r.Past(nil, "", 0, 10)
		})
	}
	wg.Wait()
	if won != 1 || len(r.answers.List) != 1 {
		t.Errorf("%d people were told it was saved", won)
	}
}

// The sign-in: a pass opens its own agencies, for its own work, and nothing else.
func TestOnlyTheirOwnAgencies(t *testing.T) {
	r := start(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	_, wrong, _ := ed25519.GenerateKey(nil)
	h := httptest.NewServer(Handler(r.Desk, pass.Keys{"k": pub}, nil))
	defer h.Close()
	bay, gul := r.q(engine.AskNoTransport, "BAY"), r.q(engine.AskNoTransport, "GUL")
	call := func(k ed25519.PrivateKey, may map[string][]string, method, path, body string, change func(*pass.Pass)) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, h.URL+path, strings.NewReader(body))
		p := pass.Pass{Part: "claims", UserID: "u1", Name: "Pat Example", May: may, Method: method, Path: req.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}
		if change != nil {
			change(&p)
		}
		if k != nil {
			req.Header.Set(pass.Header, pass.Sign(p, "k", k))
		}
		if method == "POST" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	biller, reader := map[string][]string{"BAY": {look, work}}, map[string][]string{"BAY": {look}, "GUL": {look}}
	give := func(id string) string {
		return `{"question_id":"` + id + `","value":{"yes":false},"basis":"page 3","last_answer_id":"","answered_by":"The Owner"}`
	}
	for name, c := range map[string]struct {
		key                ed25519.PrivateKey
		may                map[string][]string
		method, path, body string
		change             func(*pass.Pass)
		want               int
	}{
		"no pass":                 {nil, nil, "GET", "/api/questions", "", nil, 401},
		"no pass for the page":    {nil, nil, "GET", "/", "", nil, 401},
		"health needs none":       {nil, nil, "GET", "/healthz", "", nil, 200},
		"another key":             {wrong, biller, "GET", "/api/questions", "", nil, 401},
		"another part's pass":     {key, biller, "GET", "/api/questions", "", func(p *pass.Pass) { p.Part = "workspace" }, 401},
		"an old pass":             {key, biller, "GET", "/api/questions", "", func(p *pass.Pass) { p.Expires = time.Now().Add(-time.Minute).Unix() }, 401},
		"a pass for another page": {key, biller, "POST", "/api/answers", give(bay.QuestionID), func(p *pass.Pass) { p.Path = "/api/questions" }, 401},
		"another agency's":        {key, biller, "GET", "/api/questions/" + gul.QuestionID, "", nil, 404},
		"answer for another":      {key, biller, "POST", "/api/answers", give(gul.QuestionID), nil, 409},
		"try for another":         {key, biller, "POST", "/api/try", give(gul.QuestionID), nil, 409},
		"a reader answers":        {key, reader, "POST", "/api/answers", give(bay.QuestionID), nil, 409},
		"a reader reads":          {key, reader, "GET", "/api/questions/" + gul.QuestionID, "", nil, 200},
	} {
		if got, body := call(c.key, c.may, c.method, c.path, c.body, c.change); got != c.want {
			t.Errorf("%s: %d %s", name, got, body)
		}
	}
	for _, path := range []string{"/api/questions", "/api/session", "/api/elsewhere", "/api/answers", "/api/questions?agency_id=GUL"} {
		if _, body := call(key, biller, "GET", path, "", nil); strings.Contains(body, "GUL") || strings.Contains(body, "Gulfside") {
			t.Errorf("%s shows another agency: %s", path, body)
		}
	}
	// The name on an answer comes from the pass, not from what was typed.
	code, body := call(key, biller, "POST", "/api/answers", give(bay.QuestionID), nil)
	var e Effect
	json.Unmarshal([]byte(body), &e)
	if code != 200 || e.Answer.AnsweredBy != "Pat Example" || e.Answer.UserID != "u1" {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := call(key, map[string][]string{"GUL": {look, work}}, "POST", "/api/answers/"+e.Answer.AnswerID+"/take-back", `{"why":"because"}`, nil); code != 404 {
		t.Error("another agency took it back")
	}
}

func TestOtherWebSitesAreKeptOut(t *testing.T) {
	r := start(t)
	h := Handler(r.Desk, nil, nil)
	q := r.q(engine.AskNoTransport, "BAY")
	body := `{"question_id":"` + q.QuestionID + `","value":{"yes":false},"basis":"page 3","last_answer_id":"","answered_by":"X"}`
	for name, c := range map[string]struct {
		change func(*http.Request)
		body   string
		want   int
	}{
		"another name for this computer": {func(r *http.Request) { r.Host = "evil.example" }, body, 421},
		"a plain form":                   {func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, body, 415},
		"another site":                   {func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, body, 403},
		"an unknown field":               {func(*http.Request) {}, `{"questoin_id":"x"}`, 400},
		"two at once":                    {func(*http.Request) {}, body + body, 400},
		"too long":                       {func(*http.Request) {}, `{"basis":"` + strings.Repeat("a", 70<<10) + `"}`, 400},
		"itself":                         {func(*http.Request) {}, body, 200},
	} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:8795/api/answers", strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		c.change(req)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	for path, want := range map[string]int{"/": 200, "/desk.js": 200, "/desk.css": 200, "/fonts/next-2.woff2": 200, "/api/nothing": 404, "/../go.mod": 404, "/api/questions?limit=-1": 400, "/api/questions?limit=501": 400, "/api/questions?limit=x": 400} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "http://127.0.0.1:8795/", nil)
		p, q, _ := strings.Cut(path, "?")
		req.URL.Path, req.URL.RawQuery = p, q
		h.ServeHTTP(w, req)
		if w.Code != want && !(want == 404 && w.Code == 307) {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		"Trip HBR-26-000704 on the same day.":                                "Trip # on the same day.",
		"The odometer shows 4.1 loaded miles, but the chart says 9.":         "The odometer shows # loaded miles, but the chart says #.",
		"Medicare's payment on A0425 adds up to $12.50, but it is 1,000.00.": "Medicare's payment on A0425 adds up to #, but it is #.",
	} {
		if got := Plain(in); got != want {
			t.Errorf("%q", got)
		}
	}
}

// Medicare denied the trip. One answer about the appeal sends it on to Texas
// Medicaid, on paper.
func TestAFinalMedicareDenial(t *testing.T) {
	r := start(t)
	b := sample.Batch()
	var medicaid engine.Payer
	for _, x := range b.Trips {
		for _, p := range x.Payers {
			if p.Kind == engine.TexasMedicaid {
				medicaid = p
			}
		}
	}
	b.Trips = []engine.Trip{trip("C1", "2001", func(t *engine.Trip) {
		first := (&engine.Batch{AsOf: b.AsOf, TestData: true, Agencies: b.Agencies, Trips: []engine.Trip{*t}}).Check().Results[0].Claim
		answer := &engine.Adjudication{Date: b.AsOf}
		for _, l := range first.Lines {
			answer.Lines = append(answer.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, Adjustments: []engine.Adjustment{{Group: "CO", Reason: "50", AmountCents: l.ChargeCents}}})
		}
		t.Payers = []engine.Payer{t.Payers[0], medicaid}
		t.Payers[0].Adjudication = answer
	})}
	r.Load(b)
	q := r.q(engine.DenialIsFinal, "")
	if q.Waiting != 1 || q.Only != 1 {
		t.Fatalf("%+v %+v", q, r.report.Results[0].Holds)
	}
	if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Yes: no()}, Basis: "the letter"}); err == nil {
		t.Error("no is not an answer here")
	}
	e, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Yes: yes()}, Basis: "the judge's letter"})
	if err != nil || e.Paper != 1 || e.Held != 0 || !r.report.Results[0].PaperOnly {
		t.Fatalf("%v %+v %+v", err, e, r.report.Results[0].Holds)
	}
}

// A ride to a doctor's office is asked about once, and either answer settles it.
func TestATripMedicareNeverCovers(t *testing.T) {
	for text, want := range map[string]string{engine.BillForDenial: engine.Ready, engine.NoMedicareClaim: engine.NotBillable} {
		r := start(t)
		b := sample.Batch()
		b.Trips = []engine.Trip{trip("P1", "2001", func(t *engine.Trip) { t.Destination.Kind = "physician_office" })}
		r.Load(b)
		q := r.q(engine.AskNotCovered, "")
		if q.Only != 1 {
			t.Fatalf("%+v", r.report.Results[0].Holds)
		}
		if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: "maybe"}, Basis: "the run report"}); err == nil {
			t.Error("took an answer that is none")
		}
		if e, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: text}, Basis: "the run report"}); err != nil || e.Held != 0 || r.status("P1") != want {
			t.Errorf("%s: %v %+v %s %+v", text, err, e, r.status("P1"), r.report.Results[0].Holds)
		}
	}
}

func TestTheEmergencyCode(t *testing.T) {
	r := start(t)
	b := sample.Batch()
	b.WantEmergencyCodes = true
	b.Trips = []engine.Trip{trip("E1", "2005", func(t *engine.Trip) { t.Diagnoses = []string{"I63.9"} })}
	r.Load(b)
	q := r.q(engine.AskEmergencyCode, "")
	for text, ok := range map[string]bool{"I63.9": false, "": false, "r41.82": true} {
		e, err := r.Try(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Text: text}, Basis: "run report: not awake"})
		if (err == nil) != ok || ok && e.Ready != 1 {
			t.Errorf("%q: %v %+v", text, err, e)
		}
	}
}

// Medicare in place of a silent liability insurer, once a person gave up the claim.
func TestGivingUpALiabilityClaim(t *testing.T) {
	r := start(t)
	on := func(b bool) *bool { return &b }
	x := trip("L1", "2001", func(x *engine.Trip) {
		x.DateOfService = "2026-07-01"
		signed := *x.Signature
		signed.SignedDate = "2026-07-01"
		x.Signature = &signed
		x.Accident = &engine.Accident{Kind: "auto", Date: "2026-07-01", State: "TX"}
		limit := 700
		x.Payers = append([]engine.Payer{{Kind: engine.Liability, Name: "Pretend Liability", OfficeAllyID: "TLIAB", MemberID: "P-1", Active: on(true), CoversThisInjury: on(true), FilingCode: "LM", BilledOn: "2026-08-01", Contract: &engine.Contract{Source: "page 1", FilingLimitDays: &limit}}}, x.Payers...)
	})
	b := batch()
	b.Trips = []engine.Trip{x}
	first := b.Check().Results[0]
	if first.Claim == nil || first.Claim.Payer.Kind != engine.Liability {
		t.Fatalf("%+v", first.Holds)
	}
	b.History = []engine.PriorClaim{{ClaimID: first.ClaimID, AgencyID: x.AgencyID, TripID: x.TripID, MemberID: "P-1", DateOfService: x.DateOfService, HCPCS: first.Claim.Lines[0].HCPCS, RouteModifier: "RH", Status: "sent"}}
	r.Load(b)
	q := r.q(engine.LiabilityWithdrawn, "BAY")
	if _, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Yes: no()}, Basis: "not yet"}); err == nil {
		t.Error("a no was taken")
	}
	if e, err := r.Give(nil, quill, Given{QuestionID: q.QuestionID, Value: Value{Yes: yes()}, Basis: "letter of December 20"}); err != nil || e.Ready != 1 {
		t.Fatalf("%v %+v", err, e)
	}
	if c := r.report.Results[0].Claim; c.Payer.Kind != engine.Medicare || c.Payer.InsuranceType != "47" {
		t.Errorf("%+v", c.Payer)
	}
}

// One trip that is almost too late goes before many that have time.
func TestDeadlinesComeFirst(t *testing.T) {
	r := start(t)
	b := batch()
	limit := 100
	b.AsOf = "2026-12-30"
	b.Trips = append(b.Trips, trip("OLD", "2001", func(x *engine.Trip) {
		x.DateOfService, x.Outcome = "2026-10-01", engine.NoTransport // file by 2027-01-09
		x.Payers = plan("TESTZ", &engine.Contract{Source: "contract", FilingLimitDays: &limit, AuthForNonEmergency: no(), PCSForNonEmergency: no()})
	}), trip("LATE", "2001", func(x *engine.Trip) { // too late already
		x.DateOfService, x.Outcome = "2026-08-01", engine.NoTransport
		x.Payers = plan("TESTY", &engine.Contract{Source: "contract", FilingLimitDays: &limit, AuthForNonEmergency: no(), PCSForNonEmergency: no()})
	}))
	b.Trips = append(b.Trips, trip("UNK", "2003", func(x *engine.Trip) { x.DateOfService, x.Payers = "2026-10-20", plan("TESTX", nil) }))
	r.Load(b)
	l := r.Questions(nil, "", 0, 100).Questions
	if l[1].PayerID != "TESTX" || !l[1].Hurry || l[1].What != engine.AskDeadline || l[1].Due != "" {
		t.Errorf("%+v", l[1])
	}
	l = append(l[:1], l[2:]...)
	if !l[0].Hurry || l[0].PayerID != "TESTZ" || l[0].Due != "2027-01-09" || l[0].Waiting != 1 {
		t.Errorf("%+v", l[0])
	}
	// The same on the list of what others have to find out.
	b = batch()
	b.Trips = append(b.Trips, trip("SOON", "2001", func(x *engine.Trip) { x.DateOfService, x.Mileage = "2026-01-08", engine.Mileage{} }),
		trip("M8", "2001", func(x *engine.Trip) { x.Crew = nil }), trip("M9", "2001", func(x *engine.Trip) { x.Crew, x.DateOfService = nil, "2026-12-19" }))
	r.Load(b)
	if e := r.Elsewhere(nil, ""); len(e) < 2 || !e[0].Hurry || e[0].TripID != "SOON" || e[0].Due != "2027-01-08" || e[len(e)-1].Hurry {
		t.Errorf("%+v", e)
	}
	for _, q := range l[1:] {
		if q.Hurry || q.PayerID == "TESTY" && q.Due != "" {
			t.Errorf("%+v", q)
		}
	}
}

// A payer's number typed in small letters is the same payer: one question, one claim
// number, and one answer for both.
func TestOnePayerTypedTwoWays(t *testing.T) {
	r := start(t)
	b := batch()
	b.Trips = []engine.Trip{trip("A", "2003", func(x *engine.Trip) { x.Payers = plan("TESTD", nil) }), trip("B", "2003", func(x *engine.Trip) {
		x.Payers, x.DateOfService = plan(" testd", nil), "2026-12-18"
		x.Payers[0].Name = "Plan TESTD"
	})}
	r.Load(b)
	l := r.Questions(nil, "", 0, 100).Questions
	if len(l) != 1 || l[0].Waiting != 2 || l[0].PayerID != "TESTD" {
		t.Fatalf("%+v", l)
	}
	if e, err := r.Give(nil, quill, Given{QuestionID: l[0].QuestionID, Value: Value{Days: 180}, Basis: "contract, page 3"}); err != nil || len(e.Reasons) > 0 && strings.Contains(e.Reasons[0].Text, "filing limit") {
		t.Error(e, err)
	}
	if b.Trips[1].Payers[0].OfficeAllyID != " testd" {
		t.Error("the record itself was changed")
	}
	one := b.Trips[0]
	two := one
	two.Payers = plan("testd", nil)
	same := func(x engine.Trip) string {
		return (&engine.Batch{AsOf: b.AsOf, Agencies: b.Agencies, Trips: []engine.Trip{x}}).Check().Results[0].ClaimID
	}
	if same(one) != same(two) {
		t.Error("two claim numbers")
	}
}
