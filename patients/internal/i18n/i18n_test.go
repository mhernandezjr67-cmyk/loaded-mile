package i18n

import (
	"regexp"
	"strings"
	"testing"
)

// Both languages must have the same phrases with the same blanks.
func TestSamePhrases(t *testing.T) {
	blank := regexp.MustCompile(`%[sd]`)
	for k, en := range Words["en"] {
		es, ok := Words["es"][k]
		if !ok || strings.TrimSpace(es) == "" {
			t.Errorf("no Spanish for %s", k)
		}
		if a, b := blank.FindAllString(en, -1), blank.FindAllString(es, -1); strings.Join(a, "") != strings.Join(b, "") {
			t.Errorf("%s: blanks differ: %v and %v", k, a, b)
		}
	}
	if len(Words["en"]) != len(Words["es"]) {
		t.Error("Spanish has extra phrases")
	}
}
