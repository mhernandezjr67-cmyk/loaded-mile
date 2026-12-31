package chart

import (
	"bytes"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"loadedmile/quality/sample"
	"loadedmile/state/nemsis"
)

const run = "512555-0147" // a run number that looks like a phone number

func one(t *testing.T, story string) *nemsis.Node {
	t.Helper()
	d := nemsis.D().Care.Kid("Header").Kid("PatientCareReport")
	n, _ := nemsis.Compose(d, map[string]any{
		"eRecord": map[string]any{"eRecord.01": run},
		"ePatient": map[string]any{"ePatient.PatientNameGroup": map[string]any{"ePatient.02": "O'Neil-Sáenz", "ePatient.03": "Mark"}, "ePatient.05": "12 Sample St", "ePatient.12": "000000000", "ePatient.17": "1950-03-07",
			"ePatient.18": []any{"512-555-0147"}, "ePatient.19": []any{"mark@example.org"}, "ePatient.AgeGroup": map[string]any{"ePatient.15": "76", "ePatient.16": "2516009"}, "ePatient.07": "48439"},
		"eSituation": map[string]any{"eSituation.PatientComplaintGroup": []any{map[string]any{"eSituation.03": "2803001", "eSituation.04": "Mark says his chest hurts"}}},
		"eNarrative": map[string]any{"eNarrative.01": story},
		"ePayment":   map[string]any{"ePayment.01": "2601001"},
	})
	return n
}

func TestTheWordsLoseTheName(t *testing.T) {
	for in, want := range map[string]string{
		"MARK O'NEIL-SÁENZ, 76, fell.":                             "[patient], 76, fell.",
		"Pt Mark's skin had marks and Markers. Remark: Sáenz ok":   "Pt [patient]'s skin had marks and Markers. Remark: [patient] ok",
		"Lives at 12 sample st, born 3/7/1950 (03-07-50).":         "Lives at [address], born [birth date] ([birth date]).",
		"Wife at (512) 555-0147 or w@example.org, SSN 000-00-0000": "Wife at [phone] or [email], SSN [number]",
		"BP 120/80, 1 mg at 14:05, trip 261230-AAA111, 4500 ft":    "BP 120/80, 1 mg at 14:05, trip 261230-AAA111, 4500 ft",
	} {
		n := one(t, in)
		Hide(n)
		if got := n.Value("eNarrative", "eNarrative.01"); got != want {
			t.Errorf("%q\n became %q\n wanted %q", in, got, want)
		}
		if got := n.Value("eSituation", "eSituation.PatientComplaintGroup", "eSituation.04"); got != "[patient] says his chest hurts" {
			t.Errorf("complaint: %q", got)
		}
		if n.Value("eRecord", "eRecord.01") != run {
			t.Errorf("the run number became %q", n.Value("eRecord", "eRecord.01"))
		}
		n.One("eRecord").Kids = nil
		var b bytes.Buffer
		if err := nemsis.Write(&b, n, false); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"Neil", "Mark<", "Sample St", "000000000", "1950", "555", "example.org", "ePayment"} {
			if strings.Contains(b.String(), s) {
				t.Errorf("%s is still in the file", s)
			}
		}
		if n.Value("ePatient", "ePatient.AgeGroup", "ePatient.15") != "76" || n.Value("ePatient", "ePatient.07") != "48439" {
			t.Error("the age and county are gone")
		}
	}
}

// Every one of NEMSIS's own full test files, and random charts: nothing that says who
// the patient is may be left, and the rest has to come out in words.
func TestOfficialFiles(t *testing.T) {
	files, _ := filepath.Glob("../../state/tools/nemsis-files/Compliance/Pre-Testing/xml/full/2026-EMS-*.xml")
	if len(files) == 0 {
		t.Skip("the official files are not here; run state/tools/fetch_nemsis.sh")
	}
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		top, err := nemsis.Read(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range top.All("Header", "PatientCareReport") {
			var secret []string
			for _, at := range [][]string{{"ePatient.PatientNameGroup", "ePatient.02"}, {"ePatient.PatientNameGroup", "ePatient.03"}, {"ePatient.05"}, {"ePatient.12"}, {"ePatient.17"}, {"ePatient.18"}, {"ePatient.19"}, {"ePatient.21"}} {
				for _, n := range r.All(append([]string{"ePatient"}, at...)...) {
					if n.Text != "" {
						secret = append(secret, n.Text)
					}
				}
			}
			before := len(Look(r).Sections)
			Hide(r)
			v := Look(r)
			var b strings.Builder
			for _, s := range v.Sections {
				rows := s.Rows
				for _, g := range s.Groups {
					rows = append(rows, g.Rows...)
				}
				for _, x := range rows {
					b.WriteString(x.Label + ": " + x.Value + "\n")
					if regexp.MustCompile(`^\d{7}$`).MatchString(x.Value) && !strings.HasPrefix(x.Field, "eHistory") && x.Field != "eScene.03" {
						t.Errorf("%s: %s is still a code: %s", filepath.Base(p), x.Label, x.Value)
					}
				}
			}
			for _, s := range secret {
				if regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(s) + `\b`).MatchString(b.String()) {
					t.Errorf("%s: %q is still there", filepath.Base(p), s)
				}
			}
			if len(v.Sections) < before-2 || len(v.Sections) < 8 { // the payer and one other may go
				t.Errorf("%s: %d parts of %d are left", filepath.Base(p), len(v.Sections), before)
			}
		}
	}
	t.Logf("%d files", len(files))
}

func TestRandomChartsInWords(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 3))
	for i := range 300 {
		b, _, err := sample.File(sample.Wild(r, i))
		if err != nil {
			t.Fatal(err)
		}
		top, err := nemsis.Read(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		p := top.One("Header", "PatientCareReport")
		Hide(p)
		if v := Look(p); len(v.Sections) < 8 {
			t.Fatalf("%d parts", len(v.Sections))
		}
	}
}
