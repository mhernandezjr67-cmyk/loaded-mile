package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/intake/care"
	"loadedmile/intake/desk"
)

// The examples in the README are what the program takes and gives.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	into := map[string]any{
		"setup": &struct {
			Agencies []desk.Settings `json:"agencies"`
		}{}, "runs": &struct {
			Runs []desk.Run `json:"runs"`
		}{},
		"receipt": &struct {
			Files []desk.Receipt `json:"files"`
		}{}, "answer": &desk.Reply{},
		"feed": &struct {
			Lines []struct {
				desk.FeedLine
				Doc struct {
					care.Chart
					Version int `json:"report_version"`
				} `json:"doc"`
			} `json:"lines"`
			Next int64 `json:"next"`
			More bool  `json:"more"`
		}{},
	}
	n := 0
	for _, m := range regexp.MustCompile("(?s)```json (\\w+)\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		d := json.NewDecoder(strings.NewReader(m[2]))
		d.DisallowUnknownFields()
		if into[m[1]] == nil {
			t.Errorf("no test for the example %s", m[1])
		} else if err := d.Decode(into[m[1]]); err != nil {
			t.Errorf("%s: %v", m[1], err)
		}
		n++
	}
	if n != len(into) {
		t.Errorf("%d examples, should be %d", n, len(into))
	}
	for name := range care.Meanings {
		if !strings.Contains(string(b), "`"+name+"`") {
			t.Errorf("the README does not name %s", name)
		}
	}
	for kind := range desk.Kinds {
		if !strings.Contains(string(b), "`"+kind+"`") {
			t.Errorf("the README does not name %s", kind)
		}
	}
}
