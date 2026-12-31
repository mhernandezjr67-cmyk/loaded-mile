package columns

import (
	"fmt"
	"strings"
	"testing"

	"loadedmile/migrate/internal/table"
	"loadedmile/migrate/internal/value"
)

// sheet makes a table of n rows from headings and one function for the cells.
func sheet(name string, heads []string, n int, cells func(i int) []string) *table.Table {
	t := &table.Table{ID: name, File: name, Source: table.CSV, Columns: heads}
	for i := range n {
		t.Rows = append(t.Rows, table.Row{At: i + 2, Cells: cells(i)})
	}
	return t
}

func asks(m *Mapping, part string) bool {
	for _, a := range m.Ask {
		if strings.Contains(a, part) {
			return true
		}
	}
	return false
}

func field(m *Mapping, name string) string {
	for _, c := range m.Columns {
		if c.Name == name {
			return c.Field
		}
	}
	return "no such column"
}

// Headings from old books the program had never seen (world/BUGS.md 81).
func TestHeadingsFromHurriedBooks(t *testing.T) {
	m := Guess([]*table.Table{sheet("cust.csv", []string{"Cust No", "Cust Last", "Cust First", "D.O.B."}, 60, func(i int) []string {
		return []string{fmt.Sprint(900 + i), "Garrity", "Inez", fmt.Sprintf("%d/%d/1950", 1+i%12, 1+i%28)}
	})}, nil)
	for h, f := range map[string]string{"Cust Last": "patient.last_name", "Cust First": "patient.first_name", "D.O.B.": "patient.birth_date"} {
		if field(m, h) != f {
			t.Errorf("%s: %q, want %q", h, field(m, h), f)
		}
	}
	m = Guess([]*table.Table{sheet("pay.csv", []string{"Payment No", "Claim No", "Payment Amount", "Payment Type", "Posted", "From Whom"}, 60, func(i int) []string {
		return []string{fmt.Sprint(1 + i), fmt.Sprint(500 + i), fmt.Sprintf("%d.10", 20+i), "Payment", fmt.Sprintf("%d/%d/2026", 1+i%12, 1+i%28), []string{"Insurance", "Patient"}[i%2]}
	})}, nil)
	if field(m, "Posted") != "payment.date" || field(m, "From Whom") != "payment.from" {
		t.Errorf("Posted is %q, From Whom is %q", field(m, "Posted"), field(m, "From Whom"))
	}
}

func trips(end string) *table.Table {
	return sheet("trips.csv", []string{"Trip No", "Patient No", "Service Date", "Origin", "Destination", end}, 60, func(i int) []string {
		return []string{fmt.Sprint(7000 + i), fmt.Sprint(900 + i), fmt.Sprintf("%d/%d/2026", 1+i%12, 1+i%28), "Home", "Bayshore", []string{"Transported", "Refused", "Cancelled"}[i%3]}
	})
}

// A sheet of trips that does not say how they ended asks, names the columns nobody
// knew, and is not approved until a person has answered.
func TestAFactNobodyFoundIsAsked(t *testing.T) {
	tb := trips("How It Went Down")
	b := &Book{}
	m := b.Plan([]*table.Table{tb})[0]
	const lack = "How the trip ended"
	if m.Holds != "trips" || m.Status == Approved || !asks(m, "missing: "+lack) || !contains(m.NotKnown, "How It Went Down") {
		t.Fatalf("holds %s, %s, asks %q, not known %q", m.Holds, m.Status, m.Ask, m.NotKnown)
	}
	yes := Answer{Layout: m.Layout, Person: "Pat Example", Date: "2026-12-30", Holds: "trips", Columns: map[string]string{}}
	for _, c := range m.Columns {
		if c.State == Check {
			yes.Columns[c.Name] = c.Field
		}
	}
	if _, err := b.Approve(yes); err == nil || !strings.Contains(err.Error(), "How It Went Down") {
		t.Fatalf("approved without an answer, or the column is not named: %v", err)
	}
	// It is that column.
	good := yes
	good.Columns = map[string]string{"How It Went Down": "trip.status"}
	for k, v := range yes.Columns {
		if k != "How It Went Down" {
			good.Columns[k] = v
		}
	}
	good.Words = map[string]map[string]string{"trip.status": {}}
	b2 := &Book{}
	b2.Plan([]*table.Table{tb})
	r, err := b2.Approve(good)
	if err != nil && !strings.Contains(err.Error(), "word") {
		t.Fatal(err)
	}
	if err == nil && field(r, "How It Went Down") != "trip.status" {
		t.Error("the answer was not kept")
	}
	// Or the file does not hold it, and then nobody is asked again next month.
	yes.Without = []string{lack}
	if yes.Columns["How It Went Down"] == "" {
		yes.Columns["How It Went Down"] = ""
	}
	if _, err := b.Approve(yes); err != nil {
		t.Fatal(err)
	}
	if m = b.Plan([]*table.Table{tb})[0]; m.Status != Approved || len(m.Ask) > 0 {
		t.Errorf("asked again: %s %q", m.Status, m.Ask)
	}
}

// A date that can be read both ways is asked about until somebody answers
// (world/BUGS.md 83).
func TestADateQuestionStays(t *testing.T) {
	days := []string{"3/2/26", "6/9/26", "7/10/26"}
	tb := sheet("patients.csv", []string{"Patient No", "Last Name", "First Name", "Birth Date", "Left Us"}, 3, func(i int) []string {
		return []string{fmt.Sprint(900 + i), "Garrity", "Inez", "1950-03-04", days[i]}
	})
	b := &Book{}
	m := b.Plan([]*table.Table{tb})[0]
	a := Answer{Layout: m.Layout, Person: "Pat Example", Date: "2026-12-30", Holds: "patients", Columns: map[string]string{"Left Us": "patient.death_date"}}
	for _, c := range m.Columns {
		if _, ok := a.Columns[c.Name]; !ok && c.State == Check {
			a.Columns[c.Name] = c.Field
		}
	}
	m, err := b.Approve(a)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Asking() {
		t.Fatal("approve does not know that the dates are open")
	}
	for i := range 4 {
		m = b.Plan([]*table.Table{tb})[0]
		if m.Status == Approved || !asks(m, "dates: Left Us") {
			t.Fatalf("plan %d: %s, asks %q", i+1, m.Status, m.Ask)
		}
	}
	a.DateOrder = map[string]value.Order{"Left Us": "day_first"}
	if _, err := b.Approve(a); err != nil {
		t.Fatal(err)
	}
	// And the answer lasts, however often the files are read (world/BUGS.md 95).
	for i := range 4 {
		m = b.Plan([]*table.Table{tb})[0]
		if m.Status != Approved || m.Asking() {
			t.Fatalf("plan %d after the answer: still %s, asks %q", i+1, m.Status, m.Ask)
		}
		for _, c := range m.Columns {
			if c.Name == "Left Us" && c.Order != value.Order("day_first") {
				t.Errorf("the order became %q", c.Order)
			}
		}
	}
}
