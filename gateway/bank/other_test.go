package bank

import (
	"fmt"
	"strings"
	"testing"
)

func sheet(t *testing.T, r Rules, raw string) (string, error) {
	t.Helper()
	list, err := Read([]byte(raw), "1", func(string) Rules { return r })
	var out []string
	for _, l := range list {
		out = append(out, fmt.Sprint(l.Date, " ", l.Cents, " ", l.Text))
	}
	return strings.Join(out, "; "), err
}

func TestSpreadsheetsOfManyBanks(t *testing.T) {
	plain := Rules{DateColumn: "Date", AmountColumn: "Amount", TextColumn: "Text"}
	named := plain
	named.WayColumn = "Way"
	for _, x := range []struct {
		name  string
		rules Rules
		raw   string
		want  string // empty: refused
		why   string
	}{
		{"signs", plain, "Date,Text,Amount\n2026-03-02,A,10.00\n2026-03-03,B,-4.00\n", "2026-03-02 1000 A; 2026-03-03 -400 B", ""},
		{"a direction we know", named, "Date,Text,Way,Amount\n2026-03-02,A,CREDIT,10.00\n2026-03-03,FUEL,DEBIT,100.00\n2026-03-04,C,dr,3\n", "2026-03-02 1000 A; 2026-03-03 -10000 FUEL; 2026-03-04 -300 C", ""},
		{"a direction we know, and signs too", named, "Date,Text,Way,Amount\n2026-03-03,FUEL,DEBIT,-100.00\n", "2026-03-03 -10000 FUEL", ""},
		{"a direction that says nothing", named, "Date,Text,Way,Amount\n2026-03-03,FUEL,,100.00\n", "", "does not say"},
		{"money in with a minus", named, "Date,Text,Way,Amount\n2026-03-03,FUEL,CREDIT,-100.00\n", "", "do not agree"},
		{"a direction nobody told us about", plain, "Date,Text,Way,Amount\n2026-03-02,A,CREDIT,10.00\n2026-03-03,FUEL,DEBIT,100.00\n", "", "Name that column as direction_column"},
		{"the same, and it agrees with the signs", plain, "Details,Date,Text,Amount\nCREDIT,2026-03-02,A,10.00\nDEBIT,2026-03-03,FUEL,-100.00\n", "2026-03-02 1000 A; 2026-03-03 -10000 FUEL", ""},
		{"the word stands in the text", plain, "Date,Text,Amount\n2026-03-02,DEBIT,10.00\n", "2026-03-02 1000 DEBIT", ""},
		{"lines about the account first", plain, "Account 1234\nBalance on 2026-03-02,\"1,000.00\"\n\nDate,Text,Amount\n2026-03-02,A,10.00\n", "2026-03-02 1000 A", ""},
		{"a comma too many in every row", plain, "Date,Text,Amount\n2026-03-02,A,10.00,\n2026-03-02,B,11.00,,\n", "2026-03-02 1000 A; 2026-03-02 1100 B", ""},
		{"a comma in a text without quotes", plain, "Date,Amount,Text\n2026-03-02,10.00,CHECK, LATE\n", "", "row 2 has 4 fields"},
		{"a row too short", plain, "Top\nDate,Text,Amount\n2026-03-02,A,10.00\n2026-03-02,A\n", "", "row 4 has 2 fields"},
		{"no such columns anywhere", plain, "Day,Text,Amount\n2026-03-02,A,10.00\n", "", `no column called "Date"`},
	} {
		got, err := sheet(t, x.rules, x.raw)
		if x.want == "" && (err == nil || !strings.Contains(err.Error(), x.why)) || x.want != "" && (err != nil || got != x.want) {
			t.Errorf("%s: %q, %v", x.name, got, err)
		}
	}
}

func TestPaymentNumbers(t *testing.T) {
	for text, want := range map[string]string{
		"HCCLAIMPMT TRN*1*8260302001*1123456789~":  "8260302001",
		"HCCLAIMPMT TRN*1*8260302001~":             "8260302001", // cut right after the number
		`HCCLAIMPMT TRN*1*8260302001\`:             "8260302001",
		"HCCLAIMPMT TRN*1*8260302001*":             "8260302001",
		"HCCLAIMPMT TRN*1*A_1/2#3*1123456789":      "A_1/2#3",
		"HCCLAIMPMT TRN* 1 * 12 34-5.6 *112345678": "12 34-5.6",
		"HCCLAIMPMT TRN*1*82603020":                "", // perhaps cut inside the number
		"HCCLAIMPMT TRN*2*8260302001*1":            "",
	} {
		if got := (Line{Text: text}).Trace(); got != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
}
