package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/hospital/match"
	"loadedmile/hospital/store"
	"loadedmile/hospital/visit"
)

// The examples in the README are what the program takes and gives.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Version  int            `json:"version"`
		Hospital visit.Hospital `json:"hospital"`
	}
	var trips struct {
		Trips []match.Trip `json:"trips"`
	}
	var news store.News
	into := map[string]any{"hospital": &h, "trips": &trips, "news": &news}
	n := 0
	for _, m := range regexp.MustCompile("(?s)```json (\\w+)\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		x := json.NewDecoder(strings.NewReader(m[2]))
		x.DisallowUnknownFields()
		if err := x.Decode(into[m[1]]); err != nil {
			t.Errorf("%s: %v", m[1], err)
		}
		n++
		if m[1] != "news" {
			continue
		}
		// Everything an answer has stands in the example, or is named below it.
		var was map[string]json.RawMessage
		var all struct{ Answer map[string]json.RawMessage }
		json.Unmarshal([]byte(m[2]), &all) //nolint:errcheck // read above
		full, _ := json.Marshal(news.Answer)
		json.Unmarshal(full, &was) //nolint:errcheck // just written
		for k := range was {
			if _, ok := all.Answer[k]; !ok {
				t.Errorf("the example of the news has no %s", k)
			}
		}
	}
	if n != len(into) {
		t.Fatalf("%d examples", n)
	}
	for _, k := range visit.Kinds {
		if !strings.Contains(string(b), "`"+k+"`") {
			t.Errorf("the README does not name the insurance %s", k)
		}
	}
}
