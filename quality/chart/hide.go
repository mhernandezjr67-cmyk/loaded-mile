// Package chart readies a care report for a quality review: it takes out who the
// patient is, and puts the rest in words that anyone can read.
package chart

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"loadedmile/state/nemsis"
)

// What a review does not need, because it says who the patient is or where they live, or
// is a picture that may.
var gone = []string{
	"ePatient.01", "ePatient.PatientNameGroup", "ePatient.05", "ePatient.06", "ePatient.09", "ePatient.10", "ePatient.11", "ePatient.12", "ePatient.17", "ePatient.18", "ePatient.19", "ePatient.20", "ePatient.21", "ePatient.22",
	"eScene.11", "eScene.12", "eScene.13", "eScene.14", "eScene.15", "eScene.16", "eScene.17", "eScene.19", "eScene.20", "eScene.23",
	"eResponse.17", "eResponse.18", "eDisposition.09", "eDisposition.10",
	"eHistory.PractitionerGroup", "eOther.FileGroup", "eOther.SignatureGroup", "eOutcome.ExternalDataGroup",
	"eInjury.11", "eInjury.12", "eInjury.13", "eInjury.14", "eInjury.15",
	"eLabs.07", "eLabs.08", "eDevice.01", "eDevice.WaveformGroup", "ePayment", "eCustomResults",
}

var (
	social = regexp.MustCompile(`\b\d{3}[- ]\d{2}[- ]\d{4}\b`)
	phone  = regexp.MustCompile(`(?:\+?1[-. ]?)?(?:\(\d{3}\) ?|\b\d{3}[-. ])\d{3}[-. ]\d{4}\b|\b[2-9]\d{2}[2-9]\d{6}\b`)
	twice  = regexp.MustCompile(`\[patient\](?:[, ]+\[patient\])+`)
	mail   = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)
)

// Hide takes the patient's identity out of one report: the fields that hold it, and
// their name, address, phone, email, birth date and Social Security number wherever the
// crew typed them into words. Other people's names in the words stay, because nothing in
// the file says that they are names.
func Hide(report *nemsis.Node) {
	var names []string
	for _, f := range []string{"ePatient.02", "ePatient.03"} {
		for _, n := range report.All("ePatient", "ePatient.PatientNameGroup", f) {
			names = append(names, words(n.Text)...)
		}
	}
	var marks []mark
	if len(names) > 0 {
		marks = append(marks, mark{whole(names), "[patient]"})
	}
	exact := func(say string, at ...string) {
		for _, n := range report.All(at...) {
			if t := strings.TrimSpace(n.Text); utf8.RuneCountInString(t) >= 5 {
				marks = append(marks, mark{whole([]string{t}), say})
			}
		}
	}
	exact("[address]", "ePatient", "ePatient.05")
	exact("[address]", "eScene", "eScene.15")
	for _, n := range report.All("ePatient", "ePatient.17") {
		if d := dates(strings.TrimSpace(n.Text)); d != nil {
			marks = append(marks, mark{whole(d), "[birth date]"})
		}
	}
	marks = append(marks, mark{social, "[number]"}, mark{phone, "[phone]"}, mark{mail, "[email]"})
	cut(report)
	report.Walk(func(n *nemsis.Node) {
		if len(n.Kids) > 0 || n.Text == "" || !free(n.Name) {
			return
		}
		for _, m := range marks {
			n.Text = m.out(n.Text)
		}
		n.Text = twice.ReplaceAllString(n.Text, "[patient]")
	})
}

type mark struct {
	find *regexp.Regexp
	say  string
}

// out puts say in place of each find that stands alone, not inside a longer word.
func (m mark) out(text string) string {
	var b strings.Builder
	from := 0
	for from < len(text) {
		at := m.find.FindStringIndex(text[from:])
		if at == nil {
			break
		}
		a, z := from+at[0], from+at[1]
		before, _ := utf8.DecodeLastRuneInString(text[:a])
		after, _ := utf8.DecodeRuneInString(text[z:])
		b.WriteString(text[from:a])
		if a > 0 && inWord(before) || z < len(text) && inWord(after) {
			_, one := utf8.DecodeRuneInString(text[a:])
			b.WriteString(text[a : a+one])
			from = a + one
			continue
		}
		b.WriteString(m.say)
		from = z
	}
	b.WriteString(text[from:])
	return b.String()
}

func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// free says whether a field holds words that a person typed.
func free(name string) bool {
	switch name {
	case "eNarrative.01", "eSituation.04", "eSituation.16", "eSituation.17", "eDispatch.03", "eHistory.19", "eDisposition.26", "eScene.02", "eProtocols.01", "eDisposition.01":
		return true
	}
	for _, id := range []string{"eRecord.", "eResponse.0", "eResponse.1", "eCrew.", "eScene.03", "eDispatch.06", "eMedications.09", "eMedications.12", "eProcedures.09", "eProcedures.12", "eDisposition.02", "eOther."} {
		if strings.HasPrefix(name, id) { // numbers and IDs of the run, the unit and the crew
			return false
		}
	}
	d := nemsis.D()
	def := d.Care.Find(name)
	if def == nil {
		return true
	}
	t := d.Types[def.Type]
	return t != nil && len(t.Codes) == 0 && t.Base == "xs:string" && len(t.Patterns) == 0 && !strings.HasSuffix(def.Type, "UUID")
}

func cut(n *nemsis.Node) {
	n.Kids = slices.DeleteFunc(n.Kids, func(k *nemsis.Node) bool { return slices.Contains(gone, k.Name) })
	for _, k := range n.Kids {
		cut(k)
	}
}

// words splits a name into the parts worth looking for. A part that is also an everyday
// word in a chart, such as Hand or Hill, is still taken out: a gap in the words is
// better than a name.
func words(name string) []string {
	var out []string
	add := func(w string) {
		if utf8.RuneCountInString(w) >= 2 && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	name = strings.TrimSpace(name)
	add(name)
	for _, w := range strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' && r != '’' }) {
		add(w)
	}
	return out
}

// whole finds any of the texts, in any case, longest first.
func whole(texts []string) *regexp.Regexp {
	texts = slices.Clone(texts)
	slices.SortFunc(texts, func(a, b string) int { return len(b) - len(a) })
	for i, t := range texts {
		texts[i] = regexp.QuoteMeta(t)
	}
	return regexp.MustCompile(`(?i)` + strings.Join(texts, "|"))
}

// dates gives the ways a birth date may be written.
func dates(iso string) []string {
	if len(iso) < 10 || iso[4] != '-' || iso[7] != '-' {
		return nil
	}
	y, m, d := iso[:4], iso[5:7], iso[8:10]
	short := func(s string) string { return strings.TrimPrefix(s, "0") }
	var out []string
	for _, sep := range []string{"/", "-", "."} {
		for _, mm := range []string{m, short(m)} {
			for _, dd := range []string{d, short(d)} {
				out = append(out, mm+sep+dd+sep+y, mm+sep+dd+sep+y[2:])
			}
		}
	}
	return append(out, iso[:10])
}
