package world

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestStatement(t *testing.T) {
	w := Make(3, 60)
	for i, a := range w.Agencies {
		moves := w.Statement(a, "2026-01-01", "2026-12-31")
		refs, kinds := map[string]bool{}, map[string]int{}
		for _, m := range moves {
			if BankDay(m.Day) != m.Day {
				t.Fatalf("%s: a line on %s, when banks are closed", a.AgencyID, m.Day)
			}
			if refs[m.Ref] || m.Undoes != "" && !refs[m.Undoes] {
				t.Fatalf("%s: line %s comes twice, or takes back a line that did not come before", a.AgencyID, m.Ref)
			}
			refs[m.Ref] = true
			kinds[m.Kind]++
		}
		if kinds["payer_ach"] < 100 || kinds["payer_check"] == 0 || kinds["tax"] == 0 {
			t.Errorf("%s: %v", a.AgencyID, kinds)
		}
		s := BankStyles[i%len(BankStyles)]
		body := s.Write("0001", "2026-12-31", moves)
		if body != s.Write("0001", "2026-12-31", w.Statement(a, "2026-01-01", "2026-12-31")) {
			t.Errorf("%s: the same year gave another file", s.Name)
		}
		if s.Wide {
			for _, l := range strings.Split(strings.TrimSuffix(body, "\r\n"), "\r\n") {
				if len(l) != 80 {
					t.Fatalf("%s: a line of %d characters: %q", s.Name, len(l), l)
				}
			}
		}
		if s.XML {
			d := xml.NewDecoder(strings.NewReader(body))
			for {
				if _, err := d.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s: %v", s.Name, err)
				}
			}
		}
	}
}

func TestBankHolidays(t *testing.T) {
	for day, want := range map[string]string{
		"2026-01-01": "2026-01-02", "2026-01-19": "2026-01-20", "2026-02-16": "2026-02-17", "2026-05-25": "2026-05-26", "2026-06-19": "2026-06-22",
		"2026-07-03": "2026-07-03", "2026-07-04": "2026-07-06", "2026-09-07": "2026-09-08", "2026-10-12": "2026-10-13", "2026-11-11": "2026-11-12",
		"2026-11-26": "2026-11-27", "2026-12-25": "2026-12-28", "2023-01-01": "2023-01-03", "2027-07-04": "2027-07-06",
	} {
		if got := BankDay(day); got != want {
			t.Errorf("%s: %s, want %s", day, got, want)
		}
	}
}

func TestCourses(t *testing.T) {
	w := Make(1, 20000)
	seen := map[string]int{}
	for _, c := range w.Courses("2026-12-31") {
		before := 0
		for _, r := range c.Rides {
			if r.Trip.RidesBefore != before {
				t.Fatalf("%s: %d rides before, and the list has %d", r.Trip.TripID, r.Trip.RidesBefore, before)
			}
			before++
			seen[r.Answer]++
			if (r.Number != "") != (r.Answer == "approved") {
				t.Fatalf("%s: %s with number %q", r.Trip.TripID, r.Answer, r.Number)
			}
		}
	}
	for _, x := range []string{"free", "approved", "wait", "no_certification"} {
		if seen[x] == 0 {
			t.Errorf("no ride is %s: %v", x, seen)
		}
	}
}
