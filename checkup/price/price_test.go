package price

import (
	"slices"
	"testing"
)

func TestMedicare(t *testing.T) {
	for _, c := range []struct {
		name, day, zip string
		lines          []Line
		dialysis       bool
		want           []int64
	}{
		// 2025, locality 0441231 (Austin), urban: the numbers stand in the CMS file.
		{"rural first 17 miles", "2025-06-01", "76801", []Line{{"A0429", 1000}, {"A0425", 20000}}, false, nil},
		{"a year without a list", "2023-12-31", "77002", []Line{{"A0429", 1000}}, false, nil},
		{"not in Texas", "2025-06-01", "10001", []Line{{"A0429", 1000}}, false, nil},
		{"two rides on one claim", "2025-06-01", "77002", []Line{{"A0428", 1000}, {"A0428", 1000}}, false, nil},
		{"supplies are not in the list", "2025-06-01", "77002", []Line{{"A0429", 1000}, {"A0382", 1000}}, false, nil},
	} {
		got, ok := Medicare(c.day, c.zip, c.lines, c.dialysis)
		if c.name == "rural first 17 miles" {
			r := rates["2025"][zips["2025"]["76801"].locality+"A0425"]
			if want := whole(r.first17*17+r.rural*3, 1); !ok || zips["2025"]["76801"].area == "urban" || got[1] != want {
				t.Errorf("%s: %v %v, want %d", c.name, got, ok, want)
			}
			continue
		}
		if ok != (c.want != nil) || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v %v", c.name, got, ok)
		}
	}
	a, _ := Medicare("2026-03-01", "73960", []Line{{"A0428", 1000}, {"A0425", 1500}}, false)
	b, _ := Medicare("2026-03-01", "73960", []Line{{"A0428", 1000}, {"A0425", 1500}}, true)
	if zips["2026"]["73960"].area != "super_rural" || a[0] != rates["2026"]["0441299A0428"].super || b[0] != whole(a[0]*77, 100) || b[1] != whole(a[1]*77, 100) {
		t.Errorf("%v %v", a, b)
	}
}
