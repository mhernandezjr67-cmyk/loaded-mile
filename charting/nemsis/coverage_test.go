package nemsis

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/charting/chart"
	"loadedmile/charting/sample"
)

// Counts the elements the samples and a fully filled chart really export, so
// the numbers in CERTIFICATION.md stay true.
func TestCoverageNumbers(t *testing.T) {
	f, _ := files(t)
	seen := map[string]bool{}
	s := sample.Charts()[4]
	s.Events = s.Events[:len(s.Events)-1] // before closing
	for _, sec := range chart.Sections {
		for _, fd := range sec.Fields {
			p := sec.Key + "/" + fd.Key
			if sec.Repeats {
				p = sec.Key + "/zzzz99/" + fd.Key
			}
			st := chart.Fold(sample.Records(s.Events), now)
			if fd.Key == "removed" || st.Has(p) {
				continue
			}
			v := map[string]any{"text": "abc", "long": "abc", "date": "2026-12-01", "time": "2026-12-27T09:45:00-06:00", "number": max(fd.Min, 1), "unit": "CFA-M31", "crew": "CFA-201", "strokes": "1,1 9,9"}[fd.Type]
			if fd.Type == "code" || fd.Type == "codes" {
				v = chart.Lists[fd.List][0][0]
				if fd.Type == "codes" {
					v = []string{v.(string)}
				}
			}
			if x := map[string]string{"zip": "77511", "state": "TX", "county": "48039", "phone": "281-555-0142"}[fd.Format]; x != "" {
				v = x
			}
			s.Set(p, v)
		}
	}
	s.Close("Not known")
	out, err := Export(chart.Fold(sample.Records(s.Events), now), f.Agency("CFA"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`<(e[A-Z]\w+\.\d\d)`).FindAllStringSubmatch(string(out), -1) {
		seen[m[1]] = true
	}
	doc, err := os.ReadFile("../CERTIFICATION.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := "| 201 of 438 |"; len(seen) != 201 || !strings.Contains(string(doc), want) {
		t.Fatalf("a full chart exports %d elements; update CERTIFICATION.md", len(seen))
	}
}
