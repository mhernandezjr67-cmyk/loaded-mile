package parts

import (
	"strings"
	"testing"
)

func TestFullDiagnosisCodes(t *testing.T) {
	for _, x := range []struct{ code, words, want string }{
		{"R07.9", "", "R07.9"},
		{"T07", "", "T07.XXXA"},
		{"I21", "", "I21.9"},
		{"S79.91", "Pain in the left hip after a fall.", "S79.912A"},
		{"S79.91", "Pt c/o L hip pain. L hip shortened.", "S79.912A"},
		{"S79.91", "rt. hip swollen", "S79.911A"},
		{"S49.9", "deformity, Right upper arm", "S49.91XA"},
		{"S79.91", "", ""},
		{"S79.91", "Left hip pain, then right hip pain", ""},
		{"S79.91", "Denies left hip pain. Fell in the hall.", ""},
		{"S79.91", "The crew left the hip pads at home", ""},
		{"S79.91", "Left scene at 14:20. Hip pain.", ""},
		{"S79.91", "left arm weakness", ""},
		{"F19", "", ""},
	} {
		got, ask := exact(x.code, x.words)
		if got != x.want || (ask == "") != (x.want != "") {
			t.Errorf("%s with %q: %q, %q", x.code, x.words, got, ask)
		}
	}
	if s := Heading("S79.91"); !strings.Contains(s, "S79.911A for the right side") || Heading("S79.911A") != "" {
		t.Error(s)
	}
	for code := range bodyWords {
		if x := inexact[code]; x.right == "" || x.left == "" {
			t.Errorf("%s has no code for each side", code)
		}
	}

	c := read(t, set(plain(), "situation", m{"impression": code("S79.91"), "symptom": code("I21"), "other_symptoms": []m{code("R06.02")}, "complaint": "fell, R hip pain"}))
	if got := strings.Join(c.Trip.Diagnoses, " "); got != "S79.911A" || c.Inexact != "" {
		t.Errorf("%s, %s", got, c.Inexact)
	}
	if got := strings.Join(c.Trip.Symptoms, " "); got != "I21.9 R06.02" {
		t.Errorf("symptoms %s", got)
	}
	if c = read(t, set(plain(), "situation", m{"symptom": code("R06.02")})); strings.Join(c.Trip.Diagnoses, " ") != "R06.02" {
		t.Errorf("with no impression the symptom is the reason: %v", c.Trip.Diagnoses)
	}
}
