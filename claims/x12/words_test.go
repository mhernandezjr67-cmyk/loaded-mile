package x12

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestWordsForRefusals(t *testing.T) {
	for _, c := range []struct {
		codes []StatusCode
		want  string
	}{
		{[]StatusCode{{"A7", "164", "IL"}}, "The reply says the policy holder's member number is wrong (A7:164:IL). " + askCoverage},
		{[]StatusCode{{"A7", "504", "QC"}, {"A7", "504", "QC"}}, "The reply says the patient's last name does not match (A7:504:QC, A7:504:QC). " + askCoverage},
		{[]StatusCode{{"A7", "500", "85"}}, "The reply says the agency's ZIP code is wrong (A7:500:85). Correct it in the agency's record."},
		{[]StatusCode{{"A7", "505", "71"}}, "The reply says the attending physician's first name does not match (A7:505:71). Check the physician's name and NPI."},
		{[]StatusCode{{"A8", "496", "85"}}, "The reply says the sender is not approved for the agency (A8:496:85). Finish the payer's electronic claims enrollment with Office Ally."},
		{[]StatusCode{{"A7", "504", ""}}, "The reply says a last name does not match (A7:504). " + askCoverage},
		{[]StatusCode{{"A2", "20", "PR"}}, "The reply says it was accepted for processing (A2:20:PR)."},
		{[]StatusCode{{"A7", "21", ""}, {"A7", "562", "85"}}, "The reply says something is missing or not valid and the agency's NPI is wrong (A7:21, A7:562:85). " + enrollment},
		{[]StatusCode{{"A7", "9999", ""}}, "Status A7:9999."},
	} {
		if got := plain(c.codes); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
}

func TestEveryWordReadsWell(t *testing.T) {
	for code, w := range words {
		for _, entity := range []string{"", "IL", "85"} {
			s := plain([]StatusCode{{"A7", code, entity}})
			if strings.ContainsAny(s, "{}") || strings.Contains(s, "  ") || !strings.HasSuffix(s, ".") {
				t.Errorf("%s: %s", code, s)
			}
		}
		if w.said == "" || strings.HasSuffix(w.said, ".") || w.next != "" && !strings.HasSuffix(w.next, ".") {
			t.Errorf("%s: %+v", code, w)
		}
	}
	// Every code that leads to a correction has words.
	src, err := os.ReadFile("../flow/correct.go")
	if err != nil {
		t.Skip(err)
	}
	n := 0
	for _, m := range regexp.MustCompile(`(?m)^\t"(\d{2,3})": +\{`).FindAllStringSubmatch(string(src), -1) {
		n++
		if words[m[1]].said == "" {
			t.Errorf("%s leads to a correction and has no words", m[1])
		}
	}
	if n < 8 {
		t.Errorf("found only %d codes that lead to a correction", n)
	}
}

func TestFormatErrorsInWords(t *testing.T) {
	for want, e := range map[string]FieldError{
		"the policy holder's city, state or ZIP code has a code that is not allowed (N4 element 3 in loop 2010BA)": {Segment: "N4", Position: "17", Loop: "2010BA", Element: "3", Code: "7", Value: "7700"},
		"the pickup's street address is missing (N3 in loop 2310E)":                                                {Segment: "N3", Loop: "2310E", Code: "3"},
		"the claim's own line has a value that this field may not have (CLM element 5 part 3 in loop 2300)":        {Segment: "CLM", Loop: "2300", Element: "5:3", Code: "I6"},
		"a part of the file was refused with code Z9 (XYZ)":                                                        {Segment: "XYZ", Code: "Z9"},
	} {
		if got := e.Words(); got != want {
			t.Errorf("%s\nwant %s", got, want)
		}
	}
	if s := faults([]FieldError{{Segment: "N3", Code: "3"}, {Segment: "N4", Code: "3"}, {Segment: "HI", Code: "3"}, {Segment: "SV1", Code: "3"}}); strings.Count(s, ";") != 2 {
		t.Error(s)
	}
	for _, m := range []map[string]string{segmentFaults, elementFaults, segmentHolds, loopOwner} {
		for k, w := range m {
			if w == "" || strings.HasSuffix(w, ".") {
				t.Errorf("%s: %q", k, w)
			}
		}
	}
}
