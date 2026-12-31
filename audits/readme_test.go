package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/audits/cases"
	"loadedmile/audits/rules"
	"loadedmile/audits/store"
)

// The examples in the README are what the program takes, and the README names
// everything that can be sent.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var c cases.Case
	var e struct {
		Key string `json:"key"`
		cases.Event
	}
	var d store.Drawing
	into := map[string]any{"case": &c, "event": &e, "draw": &d}
	n := 0
	for _, m := range regexp.MustCompile("(?s)```json (\\w+)\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		x := json.NewDecoder(strings.NewReader(m[2]))
		x.DisallowUnknownFields()
		if err := x.Decode(into[m[1]]); err != nil {
			t.Errorf("%s: %v", m[1], err)
		}
		n++
	}
	if n != len(into) {
		t.Fatalf("%d examples", n)
	}
	c.AgencyID = "BAY"
	if err := c.Check(); err != nil {
		t.Error(err)
	}
	if err := c.Take(e.Event, "2027-01-04"); err != nil {
		t.Error(err)
	}
	for k := range cases.Types {
		if !strings.Contains(string(b), "`"+k+"`") {
			t.Errorf("the README does not name the event %s", k)
		}
	}
	for _, r := range rules.All.Rules {
		if k, ok := strings.CutPrefix(r.ID, "reviewer."); ok && !strings.Contains(string(b), "`"+k+"`") {
			t.Errorf("the README does not name the reviewer %s", k)
		}
	}
}
