package desk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/series"
)

// 9 AM in Texas on December 30, 2026.
func now() time.Time { return time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC) }

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// feed is three round trips a week to dialysis from December 14 to January 15.
func feed() Feed {
	f := Feed{AgencyID: "BAY"}
	for d := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC); d.Before(time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
		if w := d.Weekday(); w != time.Monday && w != time.Wednesday && w != time.Friday {
			continue
		}
		status, day := "completed", d.Format(time.DateOnly)
		if day >= "2026-12-30" {
			status = "booked"
		}
		for i, r := range [][2]string{{"HOME", "DIAL"}, {"DIAL", "HOME"}} {
			f.Trips = append(f.Trips, FeedTrip{TripID: fmt.Sprintf("T-%s-%d", day, i), ServiceDate: day, Priority: "scheduled", Level: "BLS", PatientID: "P 1", PatientName: "Dale Q Pickering",
				OriginID: r[0], OriginName: map[string]string{"HOME": "Stone Creek"}[r[0]], DestName: map[string]string{"HOME": "Stone Creek"}[r[1]], DestinationID: r[1], PickupAt: day + []string{"T11:30:00Z", "T17:00:00Z"}[i], PayerKind: "medicare", MemberID: "0EG4TE5MK71", Status: status})
		}
	}
	return f
}

func entry(kind, patient string, v any) Entry {
	b, _ := json.Marshal(v)
	return Entry{By: "Dana", Kind: kind, AgencyID: "BAY", PatientID: patient, Data: b}
}

func lines(t *testing.T, dir string) int {
	b, err := os.ReadFile(filepath.Join(dir, "entries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

func TestFeed(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	f := feed()
	f.Trips = append(f.Trips, FeedTrip{TripID: "E", ServiceDate: "2026-12-20", Priority: "emergency", Level: "BLS", PatientID: "P2", PayerKind: "medicare", Status: "completed"},
		FeedTrip{TripID: "C", ServiceDate: "2026-12-20", Priority: "scheduled", Level: "BLS", PatientID: "P3", PayerKind: "commercial", Status: "completed"})
	got, err := s.Take(f, "dispatch")
	if err != nil || *got != (Taken{Trips: 32, NewRides: 30, NotOurs: 2, NewPeople: 1}) {
		t.Fatalf("%+v %v", got, err)
	}
	c, _ := s.Case("BAY", "P 1")
	if c.Patient.LastName != "Pickering" || c.Patient.FirstName != "Dale Q" || c.Rides[0].PickupTime != "05:30" || c.Rides[0].HCPCS != "A0428" {
		t.Errorf("%+v %+v", c.Patient, c.Rides[0])
	}
	// The same list again writes nothing.
	n := lines(t, dir)
	if got, err = s.Take(f, "dispatch"); err != nil || got.Same != 30 || got.NewRides+got.Changed != 0 || lines(t, dir) != n {
		t.Errorf("%+v %v, %d lines, was %d", got, err, lines(t, dir), n)
	}
	// A person's facts are not overwritten by a later list.
	if err := s.Save(entry("patient", "P 1", series.Patient{PatientID: "P 1", LastName: "Pickering", FirstName: "Dale", BirthDate: "1944-07-15"})); err != nil {
		t.Fatal(err)
	}
	f.Trips[0].Status = "cancelled"
	f.Trips[1].PayerKind = "commercial"
	f.Trips[2].PatientID, f.Trips[2].PatientName = "P9", "Nell Stockard"
	if got, err = s.Take(f, "dispatch"); err != nil || got.Changed != 3 || got.NewRides != 1 || got.NewPeople != 1 {
		t.Errorf("%+v %v", got, err)
	}
	c, _ = s.Case("BAY", "P 1")
	for i := range 3 {
		if c.Rides[i].Status != "cancelled" {
			t.Errorf("ride %d is still %s", i, c.Rides[i].Status)
		}
	}
	if c.Patient.BirthDate != "1944-07-15" || s.Patient("BAY", f.Trips[2].TripID) != "P9" {
		t.Errorf("%+v, trip belongs to %q", c.Patient, s.Patient("BAY", f.Trips[2].TripID))
	}
	// And back again.
	f.Trips[2].PatientID = "P 1"
	if _, err = s.Take(f, "dispatch"); err != nil || s.Patient("BAY", f.Trips[2].TripID) != "P 1" {
		t.Errorf("%v, trip belongs to %q", err, s.Patient("BAY", f.Trips[2].TripID))
	}
	// Everything is there after a restart, and exactly the same.
	before, _ := json.Marshal(s.Batch(""))
	s.Close()
	after, _ := json.Marshal(open(t, dir).Batch(""))
	if string(before) != string(after) {
		t.Error("a restart changed something")
	}
	for name, change := range map[string]func(*Feed){
		"twice":         func(f *Feed) { f.Trips[1].TripID = f.Trips[0].TripID },
		"no agency":     func(f *Feed) { f.AgencyID = "" },
		"no such day":   func(f *Feed) { f.Trips[5].ServiceDate = "x" },
		"done tomorrow": func(f *Feed) { f.Trips[len(f.Trips)-1].Status = "completed" },
	} {
		dir := t.TempDir()
		s, f := open(t, dir), feed()
		change(&f)
		if _, err := s.Take(f, "dispatch"); !errors.Is(err, ErrEntry) || lines(t, dir) != 0 || len(s.Batch("").Cases) != 0 {
			t.Errorf("%s: %v, %d lines", name, err, lines(t, dir))
		}
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	ok := entry("record", "P1", series.Record{DocumentID: "D1", Date: "2026-12-01"})
	for name, e := range map[string]Entry{
		"nobody":        {Kind: "record", AgencyID: "BAY", PatientID: "P1", Data: ok.Data},
		"no agency":     {By: "D", Kind: "record", PatientID: "P1", Data: ok.Data},
		"no patient":    {By: "D", Kind: "record", AgencyID: "BAY", Data: ok.Data},
		"kind":          entry("letter", "P1", 1),
		"field":         entry("record", "P1", map[string]string{"document": "D"}),
		"other patient": entry("patient", "P1", series.Patient{PatientID: "P2"}),
		"other agency":  entry("agency", "", series.Agency{AgencyID: "X"}),
		"bad date":      entry("record", "P1", series.Record{DocumentID: "D1", Date: "soon"}),
		"short number":  entry("request", "P1", series.Request{RequestID: "R", HCPCS: "A0428", StartDate: "2026-12-01", SentDate: "2026-12-01", Decision: "affirmed", Number: "1", From: "2026-12-01", To: "2026-12-31", RidesGiven: 4}),
		"still to come": entry("ride", "P1", series.Ride{TripID: "T", ServiceDate: "2026-12-31", From: "A", To: "B", HCPCS: "A0428", Status: "done"}),
	} {
		// The good entry before it must not be kept either.
		if err := s.Save(ok, e); !errors.Is(err, ErrEntry) || lines(t, dir) != 0 {
			t.Errorf("%s: %v, %d lines", name, err, lines(t, dir))
		}
	}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if err := s.Save(entry("record", "P1", series.Record{DocumentID: fmt.Sprint(i), Date: "2026-12-01"})); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if c, h := s.Case("BAY", "P1"); len(c.Records) != 40 || len(h) != 40 {
		t.Errorf("%d records, %d in the history", len(c.Records), len(h))
	}
	s.Close()
	name := filepath.Join(dir, "entries.jsonl")
	whole, _ := os.ReadFile(name)
	os.WriteFile(name, append(whole, whole[:50]...), 0o600)
	s = open(t, dir)
	if c, _ := s.Case("BAY", "P1"); len(c.Records) != 40 || lines(t, dir) != 40 {
		t.Error("a cut-off line did harm")
	}
	if b, _ := os.ReadFile(name); string(b) != string(whole) {
		t.Error("the cut-off line is still in the file")
	}
	ride := series.Ride{TripID: "T", ServiceDate: "2026-12-29", From: "A", To: "B", HCPCS: "A0428", Status: "done"}
	if err := s.Save(entry("ride", "P1", ride), entry("ride", "P2", ride)); err == nil || !strings.Contains(err.Error(), "belongs to patient P1") {
		t.Errorf("one trip for two patients: %v", err)
	}
	s.Close()
	os.WriteFile(name, []byte(strings.Replace(string(whole), `"by"`, `"bye"`, 1)), 0o600)
	if s, err := Open(dir, now); err == nil {
		s.Close()
		t.Error("opened a damaged file")
	}
}

type browser struct {
	t   *testing.T
	srv *httptest.Server
	c   *http.Client
}

func (b browser) do(method, path, origin, kind, body string) (int, string) {
	b.t.Helper()
	q, _ := http.NewRequest(method, b.srv.URL+path, strings.NewReader(body))
	if origin != "" {
		q.Header.Set("Origin", origin)
	}
	if kind != "" {
		q.Header.Set("Content-Type", kind)
	}
	p, err := b.c.Do(q)
	if err != nil {
		b.t.Fatal(err)
	}
	defer p.Body.Close()
	x, _ := io.ReadAll(p.Body)
	return p.StatusCode, string(x)
}

func (b browser) form(path string, kv ...string) (int, string) {
	v := url.Values{"by": {"Dana Whitlow"}}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return b.do("POST", path, b.srv.URL, "application/x-www-form-urlencoded", v.Encode())
}

// A patient's whole course: rides come in, a statement, a request, the letter,
// and then every ride has its number.
func TestWholeCourse(t *testing.T) {
	s := open(t, t.TempDir())
	srv := httptest.NewServer(Handler(s))
	defer srv.Close()
	b := browser{t, srv, srv.Client()}
	f, _ := json.Marshal(feed())
	if code, x := b.do("POST", "/v1/dispatch", "", "application/json", strings.Replace(string(f), `"level"`, `"shift_id":null,"level"`, 1)); code != 200 {
		t.Fatal(code, x)
	}
	const at = "/patients/BAY/P%201"
	see := func(path string, want ...string) {
		t.Helper()
		code, x := b.do("GET", path, "", "", "")
		for _, w := range want {
			if code != 200 || !strings.Contains(x, w) {
				t.Errorf("%s: %d, no %q", path, code, w)
			}
		}
	}
	see("/", "Pickering, Dale Q", `href="/patients/BAY/P%201"`, "send request")
	see(at, "Not ready", "the birth date", "attending physician")
	post := func(path string, kv ...string) {
		t.Helper()
		if code, x := b.form(path, kv...); code != 200 {
			t.Fatalf("%s: %d %s", path, code, x)
		}
	}
	post("/agencies/BAY", "name", "Bayline", "npi", "1000000004", "address", "1 Sample Road", "contact_name", "Dana", "contact_phone", "555-0100", "garaged_state", "TX")
	post(at+"/patient", "last_name", "Pickering", "first_name", "Dale", "birth_date", "1944-07-15", "medicare_number", "0EG4TE5MK71", "chronic", "yes")
	post(at+"/certification", "document_id", "PCS-1", "signed_date", "2026-12-11", "signer_name", "Dr. Sample", "signer_role", "attending_physician", "credentials", "MD", "signer_npi", "1000000012", "signer_address", "2 Clinic Street")
	post(at+"/record", "document_id", "DOC-1", "date", "2026-12-10", "what", "Nursing assessment", "from_clinician", "yes")
	see(at, "Ready to send")
	see(at+"/request", "833-200-9268", "24 one-way transports, A0428, starting 2026-12-21", "PCS-1", "DOC-1", "Stone Creek to DIAL")
	post(at+"/request", "request_id", "R1", "hcpcs", "A0428", "start_date", "2026-12-21", "rides_requested", "24", "sent_date", "2026-12-28", "decision", "")
	see(at, "letter on request R1", "has not decided")
	// The letter with a mistake in it is not saved, and says why.
	if code, x := b.form(at+"/request", "request_id", "R1", "decision", "affirmed", "decided_date", "2026-12-30", "unique_tracking_number", "123"); code != 422 || !strings.Contains(x, "14 letters and digits") || !strings.Contains(x, `role="alert"`) {
		t.Errorf("%d", code)
	}
	post(at+"/request", "request_id", "R1", "decision", "affirmed", "decided_date", "2026-12-30", "unique_tracking_number", "UTN00000000001", "approved_from", "2026-12-21", "approved_to", "2027-02-18", "rides_approved", "24")
	c, h := s.Case("BAY", "P 1")
	if q := c.Requests[0]; q.SentDate != "2026-12-28" || q.HCPCS != "A0428" || q.RidesGiven != 24 || len(h) != 6 || h[5].By != "Dana Whitlow" {
		t.Errorf("%+v, %d in the history", q, len(h))
	}
	for trip, want := range map[string]string{"T-2026-12-18-1": `"billing":"free"`, "T-2026-12-21-0": `"unique_tracking_number":"UTN00000000001"`, "T-2027-01-15-1": `"unique_tracking_number":"UTN00000000001"`} {
		if code, x := b.do("GET", "/v1/rides/BAY/"+trip, "", "", ""); code != 200 || !strings.Contains(x, want) {
			t.Errorf("%s: %d %s", trip, code, x)
		}
	}
	see("/", "Nothing to do", "16 rides until 2027-02-18")
	if code, _ := b.do("GET", at+"/request", "", "", ""); code != 404 {
		t.Error("a request page with nothing to ask")
	}
}

func TestDoor(t *testing.T) {
	s := open(t, t.TempDir())
	srv := httptest.NewServer(Handler(s))
	defer srv.Close()
	b := browser{t, srv, srv.Client()}
	const form = "application/x-www-form-urlencoded"
	ok := "by=D&name=B&npi=1000000004"
	for _, x := range []struct {
		method, path, origin, kind, body string
		want                             int
	}{
		{"POST", "/agencies/BAY", "http://evil.example", form, ok, 403},
		{"POST", "/agencies/BAY", "null", form, ok, 403},
		{"POST", "/agencies/BAY", srv.URL, form, "name=B", 422},
		{"POST", "/patients/BAY/P1/secret", srv.URL, form, ok, 404},
		{"GET", "/patients/BAY/P1", "", "", "", 404},
		{"GET", "/v1/rides/BAY/T1", "", "", "", 404},
		{"POST", "/v1/entries", "", "text/plain", "{}", 415},
		{"POST", "/v1/entries", "", "application/json", `{"entry":[]}`, 422},
		{"POST", "/v1/dispatch", "", "application/json", `[]`, 422},
		{"POST", "/v1/series", "", "application/json", `{"cases":[]}`, 422},
		{"GET", "/healthz", "", "", "", 200},
		{"GET", "/style.css", "", "", "", 200},
		{"GET", "/nothing", "", "", "", 404},
	} {
		if code, _ := b.do(x.method, x.path, x.origin, x.kind, x.body); code != x.want {
			t.Errorf("%s %s from %q: %d, want %d", x.method, x.path, x.origin, code, x.want)
		}
	}
	if len(s.Agencies()) != 0 {
		t.Error("something was saved")
	}
	w := httptest.NewRecorder()
	q := httptest.NewRequest("GET", "/", nil)
	q.Host = "evil.example"
	Handler(s).ServeHTTP(w, q)
	if w.Code != 403 {
		t.Errorf("another name: %d", w.Code)
	}
	// With "no-referrer" a real browser sends our own forms with "Origin: null".
	p, err := http.Get(srv.URL + "/")
	if err != nil || p.Header.Get("Referrer-Policy") != "same-origin" {
		t.Errorf("Referrer-Policy %q %v", p.Header.Get("Referrer-Policy"), err)
	}
	p.Body.Close()
	// Names are text, not page.
	bad := `<script>alert(1)</script>`
	if err := s.Save(entry("patient", "P/2 ?#", series.Patient{PatientID: "P/2 ?#", LastName: bad})); err != nil {
		t.Fatal(err)
	}
	code, x := b.do("GET", "/patients/BAY/"+url.PathEscape("P/2 ?#"), "", "", "")
	if code != 200 || strings.Contains(x, bad) || !strings.Contains(x, `action="/patients/BAY/P%2F2%20%3F%23/record"`) {
		t.Errorf("%d %.300s", code, x)
	}
}
