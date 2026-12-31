package visit

import (
	"regexp"
	"strings"
)

var plainLetters = strings.NewReplacer("Á", "A", "À", "A", "Â", "A", "Ä", "A", "Ã", "A", "Å", "A", "Ç", "C", "É", "E", "È", "E", "Ê", "E", "Ë", "E",
	"Í", "I", "Ì", "I", "Î", "I", "Ï", "I", "Ñ", "N", "Ó", "O", "Ò", "O", "Ô", "O", "Ö", "O", "Õ", "O", "Ú", "U", "Ù", "U", "Û", "U", "Ü", "U", "Ý", "Y", "ß", "SS", "Æ", "AE", "Ø", "O")

// Fold makes names comparable: capitals, no accents, letters only.
func Fold(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r
		}
		return -1
	}, plainLetters.Replace(strings.ToUpper(s)))
}

var suffix = regexp.MustCompile(`(?i)[\s,]+(?:jr|sr|ii|iii|iv|md|do)\.?$`)

// LastKey is a last name without a suffix, folded.
func LastKey(s string) string { return Fold(suffix.ReplaceAllString(strings.TrimSpace(s), "")) }

var placeholder = regexp.MustCompile(`(?i)^(?:unknown|unk|unidentified|trauma|unnamed|nn|no ?name|emergency|disaster|mci|xx+)\b`)

// Unnamed says whether the hospital did not know who the patient was, or had no name for
// a newborn yet. Such a name proves nothing.
func (p *Person) Unnamed() bool {
	l, f := Fold(p.Last), Fold(p.First)
	if l == "" || placeholder.MatchString(p.Last) || placeholder.MatchString(p.First) {
		return true
	}
	if l == "DOE" && (f == "" || f == "JOHN" || f == "JANE" || strings.HasPrefix(f, "BABY")) {
		return true
	}
	return strings.HasPrefix(f, "BABY") || f == "BB" || f == "BG" || f == "BOY" || f == "GIRL" || f == "NEWBORN" || f == "INFANT"
}
