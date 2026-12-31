package rule

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

var letters = regexp.MustCompile(`[^a-z]+`)

func plain(s string) string {
	return strings.TrimSpace(letters.ReplaceAllString(strings.ToLower(s), " "))
}

// holds says whether a quote is in a text. "…" stands for words that were left out.
func holds(text, quote string) bool {
	text = plain(text)
	for piece := range strings.SplitSeq(quote, "…") {
		_, rest, ok := strings.Cut(text, plain(piece))
		if !ok {
			return false
		}
		text = rest
	}
	return true
}

// Every quote is what the two places say, and says honestly how many of them have it.
func TestWordsAreAsQuoted(t *testing.T) {
	b, err := os.ReadFile("testdata/quoted.json")
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Points map[string]map[string]string `json:"points"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	// One of them files two of its texts under the point beside it.
	also := map[string]string{"164.310(d)(1)": "164.310(d)(2)", "164.310(a)(2)(i)": "164.310(a)(2)(ii)"}
	for _, p := range Points {
		n := 0
		for _, ref := range []string{p.Ref, also[p.Ref]} {
			for _, text := range in.Points[ref] {
				if holds(text, p.Words) {
					n++
				}
			}
		}
		if want := map[string]int{Two: 2, One: 1, Title: 0}[p.Read]; n != want {
			t.Errorf("%s says %q, and %d places have these words: %s", p.Ref, p.Read, n, p.Words)
		}
	}
}

func TestPoints(t *testing.T) {
	ref := regexp.MustCompile(`^164\.3(08|10|12|14|16)(\([a-z0-9]+\))+(\([ivx]+\))?(\([A-Z]\))?$`)
	seen := map[string]bool{}
	for _, p := range Points {
		if !ref.MatchString(p.Ref) || seen[p.Ref] || p.Title == "" || p.Here == "" || len(p.By) == 0 || Read[p.Read] == "" {
			t.Errorf("%+v", p)
		}
		seen[p.Ref] = true
		if p.Need != Standard && p.Need != Required && p.Need != Addressable {
			t.Errorf("%s is %q", p.Ref, p.Need)
		}
	}
	if len(Points) != 62 || Points[0].URL() != "https://www.ecfr.gov/current/title-45/section-164.308" {
		t.Error(len(Points), Points[0].URL())
	}
}
