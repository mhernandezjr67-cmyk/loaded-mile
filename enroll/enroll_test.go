package enroll

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const today = "2026-12-30"

func sample(t *testing.T) Record {
	t.Helper()
	b, err := os.ReadFile("testdata/record.json")
	if err != nil {
		t.Fatal(err)
	}
	var r Record
	if err := strict(b, &r); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	return r
}

func codes(list []Reason) string {
	var s []string
	for _, r := range list {
		s = append(s, r.Code)
	}
	return strings.Join(s, " ")
}

func TestRules(t *testing.T) {
	mcr := func(f func(*Payer)) func(*Record) { return func(r *Record) { f(&r.Payers[0]) } }
	gap := func(g ...Gap) func(*Record) { return mcr(func(p *Payer) { p.Gaps = g }) }
	for _, c := range []struct {
		name          string
		change        func(*Record)
		payer, date   string
		asOf          string
		want, reasons string
		notes, fileBy string
	}{
		{"plain", nil, "MCR", "2026-12-20", today, yes, "", "", "2027-12-20"},
		{"leap day", mcr(func(p *Payer) {
			p.BillFromDate = "2024-01-01"
			p.FiledDate = "2024-01-01"
			p.ApprovedDate = "2024-02-01"
		}), "MCR", "2024-02-29", "2025-02-28", hold, "license_unknown", "", "2025-02-28"},
		{"unknown payer", nil, "XYZ", "2026-12-20", today, hold, "payer_unknown", "", ""},
		{"first day", nil, "MCR", "2025-02-08", "2025-06-01", yes, "", "", "2026-02-08"},
		{"day too early", nil, "MCR", "2025-02-07", "2025-06-01", no, "before_enrollment", "", "2026-02-07"},
		{"day before the gap", nil, "MCR", "2026-03-31", today, yes, "", "", "2027-03-31"},
		{"first day of the gap", nil, "MCR", "2026-04-01", today, no, "deactivated", "", "2027-04-01"},
		{"last day of the gap", nil, "MCR", "2026-04-20", today, no, "deactivated", "", "2027-04-20"},
		{"day after the gap", nil, "MCR", "2026-04-21", today, yes, "", "", "2027-04-21"},
		{"good trip, shut out now", gap(Gap{Kind: "deactivated", From: "2026-12-15"}), "MCR", "2026-12-01", today, hold, "shut_out_now", "", "2027-12-01"},
		{"shut out only later", gap(Gap{Kind: "ended", From: "2027-01-15"}), "MCR", "2026-12-20", today, yes, "", "", "2027-12-20"},
		{"revoked, trip before", gap(Gap{Kind: "revoked", From: "2026-12-15"}), "MCR", "2026-12-01", today, yes, "", "", "2027-02-13"},
		{"revoked, 60 days gone", gap(Gap{Kind: "revoked", From: "2026-10-30"}), "MCR", "2026-10-01", today, hold, "filing_day_passed", "", "2026-12-29"},
		{"revoked, 60th day", gap(Gap{Kind: "revoked", From: "2026-10-31"}), "MCR", "2026-10-01", today, yes, "", "", "2026-12-30"},
		{"paused", gap(Gap{Kind: "stayed", From: "2026-12-15"}), "MCR", "2026-12-20", today, hold, "stayed", "", "2027-12-20"},
		{"paused, trip before", gap(Gap{Kind: "stayed", From: "2026-12-15"}), "MCR", "2026-12-14", today, yes, "", "", "2027-12-14"},
		{"pause over, not in order", gap(Gap{Kind: "stayed", From: "2026-11-01", To: "2026-12-10"}), "MCR", "2026-11-20", today, hold, "stay_not_restored", "", "2027-11-20"},
		{"pause lifted", gap(Gap{Kind: "stayed", From: "2026-11-01", To: "2026-12-10", Restored: true}), "MCR", "2026-11-20", today, yes, "", "stay_restored", "2027-11-20"},
		{"renewal missed, trip after", mcr(func(p *Payer) { p.RevalidationDue = "2026-11-30" }), "MCR", "2026-12-01", today, hold, "revalidation_missed", "", "2027-12-01"},
		{"renewal missed, trip before", mcr(func(p *Payer) { p.RevalidationDue = "2026-11-30" }), "MCR", "2026-11-30", today, yes, "", "revalidation_missed", "2027-11-30"},
		{"renewal filed late", mcr(func(p *Payer) { p.RevalidationDue = "2026-11-30"; p.RevalidationFiled = "2026-12-01" }), "MCR", "2026-12-01", today, hold, "revalidation_missed", "", "2027-12-01"},
		{"renewal filed in time", mcr(func(p *Payer) { p.RevalidationDue = "2026-11-30"; p.RevalidationFiled = "2026-11-30" }), "MCR", "2026-12-01", today, yes, "", "", "2027-12-01"},
		{"renewal due today", mcr(func(p *Payer) { p.RevalidationDue = today }), "MCR", "2026-12-20", today, yes, "", "", "2027-12-20"},
		{"Medicaid renewal missed", func(r *Record) { r.Payers[1].RevalidationDue = "2026-12-10" }, "TXM", "2026-12-01", today, hold, "revalidation_missed", "", "2027-03-06"},
		{"never applied", mcr(func(p *Payer) { p.FiledDate, p.ApprovedDate, p.BillFromDate, p.Gaps = "", "", "", nil }), "MCR", "2026-12-20", today, hold, "not_enrolled", "", "2027-12-20"},
		{"applied, 30 days back", mcr(func(p *Payer) { p.FiledDate, p.ApprovedDate, p.BillFromDate = "2026-12-01", "", "" }), "MCR", "2026-11-01", today, hold, "enrollment_open", "", "2027-11-01"},
		{"applied, 31 days back", mcr(func(p *Payer) { p.FiledDate, p.ApprovedDate, p.BillFromDate = "2026-12-01", "", "" }), "MCR", "2026-10-31", today, hold, "enrollment_open long_before_filing", "", "2027-10-31"},
		{"new Medicaid number", nil, "TXM", "2026-06-05", today, yes, "", "", "2027-02-23"},
		{"new number, year is up", func(r *Record) { r.Payers[1].BillFromDate = "2026-01-10" }, "TXM", "2026-01-10", today, yes, "", "", "2027-01-10"},
		{"old Medicaid number", nil, "TXM", "2026-11-21", today, yes, "", "", "2027-02-24"},
		{"plan leans on Medicaid", func(r *Record) {
			p := &r.Payers[2]
			p.ApprovedDate, p.BillFromDate = "2026-12-01", "2026-05-01"
			p.FiledDate = "2026-05-01"
		}, "STAR", "2026-05-31", "2026-08-01", no, "TXM:before_enrollment", "", "2026-09-03"},
		{"no contract needed", nil, "COM", "2026-12-20", today, yes, "", "", "2027-06-18"},
		{"no limit known", func(r *Record) { r.Payers[3].FilingLimitDays = 0 }, "COM", "2026-12-20", today, yes, "", "filing_limit_unknown", ""},
		{"too late", nil, "COM", "2026-07-02", today, hold, "filing_day_passed", "", "2026-12-29"},
		{"last day", nil, "COM", "2026-07-03", today, yes, "", "", "2026-12-30"},
		{"license's last day", nil, "COM", "2027-01-31", "2027-02-10", yes, "", "", "2027-07-30"},
		{"license lapsed", nil, "COM", "2027-02-01", "2027-02-10", no, "license_lapsed", "", "2027-07-31"},
		{"license lapsed, trip not made yet", nil, "COM", "2027-02-01", today, hold, "license_lapsed", "", "2027-07-31"},
		{"renewal of license open", func(r *Record) { r.Licenses[0].RenewalFiled = "2027-01-31" }, "COM", "2027-02-01", "2027-02-10", hold, "license_renewal_open", "", "2027-07-31"},
		{"license renewal filed after", func(r *Record) { r.Licenses[0].RenewalFiled = "2027-02-01" }, "COM", "2027-02-01", "2027-02-10", no, "license_lapsed", "", "2027-07-31"},
		{"license renewed", func(r *Record) {
			r.Licenses = append(r.Licenses, License{LicenseID: "TX-2", Kind: "ems_provider", State: "TX", From: "2027-02-01", To: "2029-01-31"})
		}, "COM", "2027-02-01", "2027-02-10", yes, "", "", "2027-07-31"},
		{"license suspended", func(r *Record) { r.Licenses[0].Suspended = []Span{{"2026-12-20", ""}} }, "COM", "2026-12-20", today, no, "license_suspended", "", "2027-06-18"},
		{"suspension over", func(r *Record) { r.Licenses[0].Suspended = []Span{{"2026-12-01", "2026-12-19"}} }, "COM", "2026-12-20", today, yes, "", "", "2027-06-18"},
		{"only a lab waiver", func(r *Record) { r.Licenses = r.Licenses[1:] }, "COM", "2026-12-20", today, hold, "license_unknown", "", "2027-06-18"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := sample(t)
			if c.change != nil {
				c.change(&r)
			}
			if err := r.Validate(); err != nil {
				t.Fatal(err)
			}
			a, err := r.Check(Trip{AgencyID: "BAY", TripID: "T", PayerID: c.payer, ServiceDate: c.date, PickupState: "TX"}, c.asOf)
			if err != nil {
				t.Fatal(err)
			}
			if a.MayBill != c.want || codes(a.Reasons) != c.reasons || codes(a.Notes) != c.notes || a.FileBy != c.fileBy {
				t.Errorf("got %s [%s] notes [%s] by %q\nwant %s [%s] notes [%s] by %q", a.MayBill, codes(a.Reasons), codes(a.Notes), a.FileBy, c.want, c.reasons, c.notes, c.fileBy)
			}
			if (a.MayBill == yes) != (a.Patient == "as_usual") {
				t.Errorf("may_bill %s but patient %s", a.MayBill, a.Patient)
			}
		})
	}
}

func TestVehicle(t *testing.T) {
	r := sample(t)
	r.Licenses = append(r.Licenses, License{LicenseID: "V1", Kind: "vehicle", State: "TX", VehicleID: "M7", From: "2026-01-01", To: "2026-11-30"})
	for vehicle, want := range map[string]string{"": yes, "M7": no, "M8": yes} {
		a, err := r.Check(Trip{AgencyID: "BAY", TripID: "T", PayerID: "COM", ServiceDate: "2026-12-20", PickupState: "TX", VehicleID: vehicle}, today)
		if err != nil || a.MayBill != want {
			t.Errorf("vehicle %q: %+v %v, want %s", vehicle, a, err, want)
		}
	}
}

func TestOverpayment(t *testing.T) {
	r := sample(t)
	for date, want := range map[string]int64{"2026-04-10": 41250, "2026-04-21": 0} {
		a, _ := r.Check(Trip{AgencyID: "BAY", TripID: "T", PayerID: "MCR", ServiceDate: date, PickupState: "TX", PaidCents: 41250}, today)
		if a.OverpaymentToReview != want {
			t.Errorf("%s: %d, want %d", date, a.OverpaymentToReview, want)
		}
	}
	// Already paid, so the filing day no longer matters.
	if a, _ := r.Check(Trip{AgencyID: "BAY", TripID: "T", PayerID: "COM", ServiceDate: "2026-05-01", PickupState: "TX", PaidCents: 900}, today); a.MayBill != yes {
		t.Errorf("paid long ago: %+v", a)
	}
	// A later hold does not soften a no.
	if a, _ := r.Check(Trip{AgencyID: "BAY", TripID: "T", PayerID: "XYZ", ServiceDate: "2027-02-01", PickupState: "TX"}, "2027-02-10"); a.MayBill != no || codes(a.Reasons) != "license_lapsed payer_unknown" {
		t.Errorf("no turned into hold: %+v", a)
	}
	// Paid on hold is a question of records, not yet money to give back.
	a, _ := r.Check(Trip{AgencyID: "BAY", TripID: "T", PayerID: "COM", ServiceDate: "2026-12-20", PickupState: "LA", PaidCents: 900}, today)
	if a.MayBill != hold || a.OverpaymentToReview != 0 {
		t.Errorf("%+v", a)
	}
}

// Every day for three years, against a plain count of the days that are fine.
func TestEveryDay(t *testing.T) {
	r := sample(t)
	fine := map[string]bool{}
	from, _ := day("2025-02-08")
	for d := from; d.Format(time.DateOnly) <= "2027-01-31"; d = d.AddDate(0, 0, 1) {
		s := d.Format(time.DateOnly)
		fine[s] = !strings.HasPrefix(s, "2026-04-") || d.Day() > 20
	}
	r.Payers[0].RevalidationFiled = "2027-01-05"
	n := 0
	for d := from.AddDate(-1, 0, 0); d.Year() < 2028; d = d.AddDate(0, 0, 1) {
		s := d.Format(time.DateOnly)
		a, err := r.Check(Trip{AgencyID: "BAY", TripID: "T", PayerID: "MCR", ServiceDate: s, PickupState: "TX"}, s)
		if err != nil {
			t.Fatal(err)
		}
		if a.MayBill == yes {
			n++
		}
		if (a.MayBill == yes) != fine[s] {
			t.Errorf("%s: %s %s, fine %v", s, a.MayBill, codes(a.Reasons), fine[s])
		}
	}
	if n < 600 {
		t.Errorf("only %d good days", n)
	}
}

func TestDeadlines(t *testing.T) {
	find := func(r Record, on, what, about string) *Due {
		for _, d := range r.Deadlines(on) {
			if d.What == what && d.About == about {
				return &d
			}
		}
		return nil
	}
	r := sample(t)
	for _, c := range []struct{ on, what, about, due, level string }{
		{"2026-07-27", "revalidation", "MCR", "", ""},
		{"2026-08-02", "revalidation", "MCR", "2027-02-28", "later"},
		{today, "revalidation", "MCR", "2027-02-28", "soon"},
		{"2027-03-01", "revalidation", "MCR", "2027-02-28", "late"},
		{"2026-10-20", "license_renewal", "TX-1", "2026-11-02", "now"},
		{"2027-02-01", "license_renewal", "TX-1", "", ""},
		{"2027-02-01", "license_expiry", "TX-1", "2027-01-31", "late"},
		{today, "license_expiry", "LAB-1", "2027-01-31", "soon"},
		{today, "report_change", "C1", "2027-01-09", "now"},
		{"2027-01-10", "report_change", "C1", "2027-01-09", "late"},
		{"2026-04-10", "reactivate", "MCR", "", "now"},
		{"2026-04-21", "reactivate", "MCR", "", ""},
		{today, "electronic_payment_files", "TXM", "", "now"},
		{today, "direct_deposit", "STAR", "", ""}, // not approved yet
	} {
		d := find(r, c.on, c.what, c.about)
		if c.level == "" {
			if d != nil {
				t.Errorf("%s %s %s: %+v, want nothing", c.on, c.what, c.about, d)
			}
			continue
		}
		if d == nil || d.DueDate != c.due || d.Level != c.level {
			t.Errorf("%s %s %s: %+v, want %s %s", c.on, c.what, c.about, d, c.due, c.level)
		}
	}
	r.Changes[0].Kind = "other"
	if d := find(r, today, "report_change", "C1"); d == nil || d.DueDate != "2027-03-10" {
		t.Errorf("other changes have 90 days: %+v", d)
	}
	r.Changes[0].Reported = "2026-12-11"
	if d := find(r, today, "report_change", "C1"); d != nil {
		t.Errorf("already told: %+v", d)
	}
	r.Licenses = append(r.Licenses, License{LicenseID: "TX-2", Kind: "ems_provider", State: "TX", From: "2027-02-01", To: "2029-01-31"})
	if d := find(r, "2027-02-01", "license_expiry", "TX-1"); d != nil {
		t.Errorf("renewed: %+v", d)
	}
	r.Payers[0].Gaps = []Gap{{Kind: "stayed", From: "2026-12-15"}}
	if d := find(r, today, "end_pause", "MCR"); d == nil || d.DueDate != "2027-02-12" {
		t.Errorf("pause: %+v", d)
	}
	r.Payers[0].Gaps = []Gap{{Kind: "revoked", From: "2026-12-15"}}
	if d := find(r, today, "last_claims", "MCR"); d == nil || d.DueDate != "2027-02-13" {
		t.Errorf("last claims: %+v", d)
	}
	r.Payers[0].FiledDate, r.Payers[0].ApprovedDate = "", ""
	if d := find(r, today, "apply", "MCR"); d == nil || d.Level != "now" {
		t.Errorf("apply: %+v", d)
	}
	late := false
	for _, d := range sampleDeadlines(t) {
		if d.Level == "late" && late {
			t.Error("late work is not first")
		}
		late = late || d.Level != "late"
	}
}

func sampleDeadlines(t *testing.T) []Due { r := sample(t); return r.Deadlines(today) }

func TestBadRecords(t *testing.T) {
	for want, change := range map[string]func(*Record){
		"agency_id is empty":           func(r *Record) { r.AgencyID = " " },
		"a person must stand":          func(r *Record) { r.SavedBy = "" },
		"not a time zone":              func(r *Record) { r.TimeZone = "Texas" },
		"used twice":                   func(r *Record) { r.Payers[1].PayerID = "MCR" },
		"always need an enrollment":    func(r *Record) { r.Payers[0].Enrollment = "not_required" },
		"go together":                  func(r *Record) { r.Payers[0].BillFromDate = "" },
		"approved before it was filed": func(r *Record) { r.Payers[0].ApprovedDate = "2025-03-09" },
		"shares days":                  func(r *Record) { r.Payers[0].Gaps = append(r.Payers[0].Gaps, Gap{Kind: "ended", From: "2026-04-20"}) },
		"gap 2: shares days": func(r *Record) {
			r.Payers[0].Gaps = append(r.Payers[0].Gaps, Gap{Kind: "ended", From: "2026-03-01", To: "2026-04-01"})
		},
		"ends before it starts":    func(r *Record) { r.Licenses[0].To = "2024-01-01" },
		"only for a stay":          func(r *Record) { r.Payers[0].Gaps[0].Restored = true },
		"not another payer":        func(r *Record) { r.Payers[2].AlsoNeeds = []string{"STAR"} },
		"two capital letters":      func(r *Record) { r.Licenses[0].State = "Tx" },
		"vehicle_id goes with":     func(r *Record) { r.Licenses[0].Kind = "vehicle" },
		"must be a Medicare payer": func(r *Record) { r.Changes[0].PayerID = "TXM" },
		"is not a date":            func(r *Record) { r.Changes[0].Date = "2026-02-30" },
		"license LAB-1 to":         func(r *Record) { r.Licenses[1].To = "" },
		"needs revalidation_due":   func(r *Record) { r.Payers[1].RevalidationFiled = "2026-12-01" },
	} {
		r := sample(t)
		change(&r)
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		s, err := Open(dir, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	r := sample(t)
	if _, err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(r); !errors.Is(err, ErrVersion) {
		t.Errorf("old version saved: %v", err)
	}
	// Twenty people save from the same version: one wins.
	var wg sync.WaitGroup
	won := make(chan int, 20)
	for range 20 {
		wg.Go(func() {
			x := sample(t)
			x.Version = 1
			if got, err := s.Save(x); err == nil {
				won <- got.Version
			}
		})
	}
	wg.Wait()
	if len(won) != 1 {
		t.Errorf("%d saves won", len(won))
	}
	s.Close()

	// A crash in the middle of a line loses only that line.
	name := filepath.Join(dir, "records.jsonl")
	whole, _ := os.ReadFile(name)
	os.WriteFile(name, append(bytes.Clone(whole), whole[:200]...), 0o600)
	s = open()
	if after, _ := os.ReadFile(name); !bytes.Equal(after, whole) {
		t.Error("the cut-off line is still there")
	}
	if got := s.Get("BAY"); got == nil || got.Version != 2 {
		t.Fatalf("%+v", got)
	}
	r.Version = 2
	if _, err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	if s.Get("BAY").Version != 3 {
		t.Error("the save after the crash is gone")
	}
	s.Close()

	// Damage in the middle stops the start, rather than going back to old facts.
	whole, _ = os.ReadFile(name)
	lines := bytes.SplitAfter(whole, []byte("\n"))
	for what, b := range map[string][]byte{
		"changed letter": bytes.Replace(whole, []byte(`"agency_id"`), []byte(`"agency_ix"`), 1),
		"missing line":   append(bytes.Clone(lines[0]), lines[2]...),
	} {
		os.WriteFile(name, b, 0o600)
		if s, err := Open(dir, time.Now); err == nil {
			s.Close()
			t.Errorf("%s: opened all the same", what)
		}
		if after, _ := os.ReadFile(name); !bytes.Equal(after, b) {
			t.Errorf("%s: the file was changed", what)
		}
	}
}

func TestHTTP(t *testing.T) {
	// 11 PM in Texas is already the next day in UTC.
	now := func() time.Time { return time.Date(2026, 12, 31, 5, 0, 0, 0, time.UTC) }
	s, err := Open(t.TempDir(), now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv := httptest.NewServer(Handler(s, now))
	defer srv.Close()
	call := func(method, path, kind, body string, want int, into any) {
		t.Helper()
		q, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		q.Header.Set("Content-Type", kind)
		p, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Body.Close()
		if p.StatusCode != want {
			t.Errorf("%s %s: %d, want %d", method, path, p.StatusCode, want)
		}
		if into != nil {
			if err := json.NewDecoder(p.Body).Decode(into); err != nil {
				t.Error(err)
			}
		}
	}
	const js = "application/json"
	rec, _ := os.ReadFile("testdata/record.json")
	trips, _ := os.ReadFile("testdata/trips.json")
	call("GET", "/healthz", "", "", 200, nil)
	call("GET", "/v1/records/BAY", "", "", 404, nil)
	call("GET", "/v1/deadlines?agency_id=BAY", "", "", 404, nil)
	var out Response
	call("POST", "/v1/may-bill", js, string(trips), 200, &out)
	if len(out.Answers) != 0 || len(out.NotAnswered) != 4 {
		t.Errorf("without a record: %+v", out)
	}
	call("PUT", "/v1/records/BAY", "text/plain", string(rec), 415, nil)
	call("PUT", "/v1/records/OTHER", js, string(rec), 400, nil)
	call("PUT", "/v1/records/BAY", js, strings.Replace(string(rec), `"saved_by"`, `"savedby"`, 1), 400, nil)
	call("PUT", "/v1/records/BAY", js, strings.Replace(string(rec), "Dana Whitlow", "", 1), 422, nil)
	var saved Record
	call("PUT", "/v1/records/BAY", js, string(rec), 200, &saved)
	if saved.Version != 1 {
		t.Errorf("version %d", saved.Version)
	}
	call("PUT", "/v1/records/BAY", js, string(rec), 409, nil)
	call("GET", "/v1/records/BAY", "", "", 200, &saved)
	out = Response{}
	call("POST", "/v1/may-bill", js, string(trips), 200, &out)
	var got []string
	for _, a := range out.Answers {
		got = append(got, a.MayBill)
	}
	if strings.Join(got, " ") != "yes no hold hold" || len(out.NotAnswered) != 0 {
		t.Errorf("%v %+v", got, out.NotAnswered)
	}
	out = Response{}
	call("POST", "/v1/may-bill", js, `{"trips":[{"agency_id":"BAY","trip_id":"T","payer_id":"MCR","service_date":"12/20/2026","pickup_state":"TX"}]}`, 200, &out)
	if len(out.NotAnswered) != 1 {
		t.Errorf("a bad date was judged: %+v", out)
	}
	call("POST", "/v1/may-bill", js, `{"trips":[]}`, 422, nil)
	call("POST", "/v1/may-bill", js, `{"trips":[{}]} {}`, 400, nil)
	var w Work
	call("GET", "/v1/deadlines?agency_id=BAY", "", "", 200, &w)
	if w.AsOf != today || len(w.Deadlines) == 0 {
		t.Errorf("as of %s, %d deadlines", w.AsOf, len(w.Deadlines))
	}
	call("GET", "/v1/deadlines?agency_id=BAY&as_of=soon", "", "", 422, nil)
}

// Every field, reason and deadline must be in the README, and its samples must be real.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(x reflect.Type) {
		for x.Kind() == reflect.Pointer || x.Kind() == reflect.Slice {
			x = x.Elem()
		}
		if x.Kind() != reflect.Struct || seen[x] {
			return
		}
		seen[x] = true
		for i := range x.NumField() {
			n, _, _ := strings.Cut(x.Field(i).Tag.Get("json"), ",")
			if !strings.Contains(doc, "`"+n+"`") && !strings.Contains(doc, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", x.Name(), n)
			}
			walk(x.Field(i).Type)
		}
	}
	for _, v := range []any{Record{}, Request{}, Response{}, Work{}} {
		walk(reflect.TypeOf(v))
	}
	for name, find := range map[string]string{
		"bill.go": `(?:block\(\w+|note\(), ?"([a-z_]+)"|note\("([a-z_]+)"`,
		"due.go":  `What: "([a-z_]+)"`,
	} {
		src, _ := os.ReadFile(name)
		list := regexp.MustCompile(find).FindAllStringSubmatch(string(src), -1)
		if len(list) < 8 {
			t.Errorf("%s: found only %d codes", name, len(list))
		}
		for _, m := range list {
			if c := strings.Join(m[1:], ""); !strings.Contains(doc, "`"+c+"`") {
				t.Errorf("%s is not in the README", c)
			}
		}
	}
	for _, list := range [][]string{payerKinds, gapKinds, licenseKinds, signups} {
		for _, w := range list {
			if !strings.Contains(doc, "`"+w+"`") {
				t.Errorf("%s is not in the README", w)
			}
		}
	}
	for i, m := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(doc, -1) {
		if !json.Valid([]byte(m[1])) {
			t.Errorf("JSON sample %d is broken", i+1)
		}
	}
}

// A web page that points its own name at this computer gets nothing.
func TestOnlyThisComputer(t *testing.T) {
	s, err := Open(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Save(sample(t)); err != nil {
		t.Fatal(err)
	}
	h := Handler(s, time.Now)
	for _, c := range []struct {
		host, origin string
		want         int
	}{{"127.0.0.1:9", "", 200}, {"localhost", "", 200}, {"[::1]:9", "", 200}, {"evil.example:9", "", 403}, {"127.0.0.1.evil.example", "", 403}, {"10.0.0.5:9", "", 403}, {"", "", 403}, {"127.0.0.1:9", "http://evil.example", 403}} {
		q := httptest.NewRequest("GET", "/v1/records/BAY", nil)
		q.Host = c.host
		if c.origin != "" {
			q.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		if w.Code != c.want {
			t.Errorf("%q from %q: %d, want %d", c.host, c.origin, w.Code, c.want)
		}
	}
}
