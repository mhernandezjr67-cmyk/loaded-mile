package codes

import (
	"strings"
	"testing"
)

func TestDiagnosis(t *testing.T) {
	for _, x := range []struct {
		code, day    string
		known, valid bool
		why          string
	}{
		{"r07.9", "2027-01-05", true, true, ""},
		{"R079", "2024-01-05", true, true, ""},
		{"S72.002A", "2026-12-30", true, true, ""},
		{"S72.002", "2026-12-30", true, false, "heading"},
		{"S72", "2026-12-30", true, false, "heading"},
		{"R99.99", "2026-12-30", true, false, "not on the official"},
		{"786.50", "2026-12-30", true, false, "not on the official"},
		{"R07.9", "2020-01-05", false, false, "covers 2023-10-01"},
		{"R07.9", "2030-01-05", false, false, "covers"},
		{"R07.9", "01/05/2027", false, false, "must look like"},
		{"", "2027-01-05", true, false, "not on the official"},
	} {
		a := Diagnosis(x.code, x.day)
		if a.Known != x.known || a.Valid != x.valid || !strings.Contains(a.Why, x.why) {
			t.Errorf("%s on %s: %+v", x.code, x.day, a)
		}
	}
	if a := Diagnosis("S72.00", "2026-12-30"); len(a.More) < 10 || a.More[0].Code != "S72.001A" {
		t.Errorf("more exact codes: %+v", a.More)
	}
}

// Every change between editions is dated by the edition it came in.
func TestCodesComeAndGo(t *testing.T) {
	var began, ended int
	for c, rows := range icd().rows {
		for _, r := range rows {
			if r.From != icd().first && r.Billable && len(rows) == 1 {
				began++
				if Diagnosis(c, r.From).Valid != true || Diagnosis(c, "2024-01-01").Valid {
					t.Fatalf("%s should start on %s", c, r.From)
				}
			}
			if r.To != "" && r.Billable && rows[len(rows)-1].To != "" {
				ended++
				if !Diagnosis(c, r.To).Valid {
					t.Fatalf("%s should still count on %s", c, r.To)
				}
			}
		}
	}
	if began < 500 || ended < 20 {
		t.Errorf("only %d new and %d ended codes", began, ended)
	}
}

func TestHCPCSAndZIP(t *testing.T) {
	for _, c := range []string{"A0425", "A0426", "A0427", "A0428", "A0429", "A0433", "A0434", "GM", "QL", "GY"} {
		if a := HCPCS(c, "2027-01-05"); !a.Valid {
			t.Errorf("%+v", a)
		}
	}
	if a := HCPCS("A0999X", "2027-01-05"); a.Valid {
		t.Error("made-up code")
	}
	if a := ZIP("77030-1234", "2027-01-05"); !a.Valid || a.Row.State != "TX" || a.Row.Area != "urban" {
		t.Errorf("%+v", a)
	}
	if a := ZIP("00000", "2027-01-05"); a.Valid {
		t.Error("00000 is no ZIP code")
	}
}

func TestNeverTogether(t *testing.T) {
	for _, x := range []struct {
		a, b string
		want bool
	}{{"R53.1", "M62.81", true}, {"M62.81", "R53.1", true}, {"R07.9", "R06.02", false}, {"R53.1", "R53.1", false}, {"I10", "R07.9", false}} {
		if w, got := NeverTogether(x.a, x.b); got != x.want {
			t.Errorf("%s with %s: %v %s", x.a, x.b, got, w)
		}
	}
}

func TestSearch(t *testing.T) {
	for _, x := range [][2]string{{"weakness", "R53.1"}, {"shortness of breath", "R06.02"}, {"chest pain", "R07.9"}, {"bed confinement status", "Z74.01"}, {"dialysis status", "Z99.2"}, {"seizure", "R56.9"}} {
		ok := false
		var got []string
		for _, h := range Search(x[0], "2027-01-05", 8) {
			got = append(got, h.Code)
			ok = ok || h.Code == x[1]
		}
		if !ok {
			t.Errorf("%s: %v does not hold %s", x[0], got, x[1])
		}
	}
	if len(Search("", "2027-01-05", 5))+len(Search("zzqqy", "2027-01-05", 5)) != 0 {
		t.Error("nothing should fit")
	}
}
