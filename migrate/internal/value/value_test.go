package value

import "testing"

func TestCents(t *testing.T) {
	for s, want := range map[string]int64{"1,234.50": 123450, "$ 12": 1200, "(45.10)": -4510, "$(45.10)": -4510, "45.10-": -4510, "-45.1": -4510, "0.00": 0, "": 0, ".5": 50,
		"12.3400": 1234, "1234567.89": 123456789, "99.99 CR": -9999, "7 DR": 700, "-$3.05": -305, "+4": 400} {
		if got, err := Cents(s); err != nil || got != want {
			t.Errorf("%q: got %d %v, want %d", s, got, err, want)
		}
	}
	for _, s := range []string{"12.345", "abc", "1,23.00", "--5", "(5)-", "1.2.3", "12,34", "1e5", "$", "()"} {
		if got, err := Cents(s); err == nil {
			t.Errorf("%q was read as %d", s, got)
		}
	}
	if Money(-123456789) != "-$1,234,567.89" || Money(5) != "$0.05" || Money(100000) != "$1,000.00" {
		t.Error(Money(-123456789), Money(5), Money(100000))
	}
}

func TestDate(t *testing.T) {
	for s, want := range map[string]string{"3/4/2026": "2026-03-04", "03-04-26": "2026-03-04", "2026-03-04T10:11:12": "2026-03-04", "20260304": "2026-03-04", "03042026": "2026-03-04",
		"Mar 4, 2026": "2026-03-04", "4-Mar-26": "2026-03-04", "3/4/2026 2:05 PM": "2026-03-04", "12/31/27": "1927-12-31", "1/1/1900": "", "0001-01-01": "", "": "", "2/29/2024": "2024-02-29",
		"2026-03-04T10:11:12-06:00": "2026-03-04", "20260304 1405": "2026-03-04"} {
		if got, _, err := Date(s, MonthFirst, "2026-12-30"); err != nil || got != want {
			t.Errorf("%q: got %q %v, want %q", s, got, err, want)
		}
	}
	for _, s := range []string{"2/30/2026", "13/1/2026", "hello", "3/4/202", "2/29/2026", "99999", "0/0/0000"} {
		if got, _, err := Date(s, MonthFirst, "2026-12-30"); err == nil {
			t.Errorf("%q was read as %q", s, got)
		}
	}
	if _, c, _ := Date("3/4/2026 2:05 PM", MonthFirst, "2026-12-30"); c != "14:05" {
		t.Error(c)
	}
	if d, _, _ := Date("13/2/2026", DayFirst, "2026-12-30"); d != "2026-02-13" {
		t.Error(d)
	}
	if o, sure, _ := Order2([]string{"1/2/2026", "25/2/2026"}); o != DayFirst || !sure {
		t.Error(o, sure)
	}
	if _, sure, _ := Order2([]string{"1/2/2026", "5/2/2026"}); sure {
		t.Error("nothing settles this column")
	}
	if _, _, mixed := Order2([]string{"1/22/2026", "25/2/2026"}); !mixed {
		t.Error("both kinds are there")
	}
}

func TestOthers(t *testing.T) {
	if _, err := ID("1.23457E+11"); err == nil {
		t.Error("a number Excel spoiled was accepted")
	}
	for in, want := range map[string]string{"00123": "00123", "123.0": "123", `="00123"`: "00123", "'0042": "0042", "A-1 ": "A-1"} {
		if got, _ := ID(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if z, _ := Zip("1201"); z != "01201" {
		t.Error(z)
	}
	if z, _ := Zip("77002-1234"); z != "770021234" {
		t.Error(z)
	}
	l, f, m, s, ok := Split("DE LA CRUZ JR, Ana Maria")
	if !ok || l != "DE LA CRUZ" || f != "Ana" || m != "Maria" || s != "JR" {
		t.Error(l, f, m, s, ok)
	}
	if _, _, _, _, ok := Split("Ana Maria De La Cruz"); ok {
		t.Error("nobody can tell where that last name starts")
	}
	if Key("Núñez-O'Neil") != "NUNEZONEIL" {
		t.Error(Key("Núñez-O'Neil"))
	}
	if n, _ := Tenths("9.45 mi"); n != 95 {
		t.Error(n)
	}
}
