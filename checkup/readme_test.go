package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/checkup/look"
)

func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```json report\n(.*?)```").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("no example")
	}
	var r look.Report
	d := json.NewDecoder(strings.NewReader(m[1]))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		t.Fatal(err)
	}
	if r.Can.Cents+r.Ask.Cents+r.Late.Cents != r.Missed.Cents || r.Can.Rides+r.Ask.Rides+r.Late.Rides != r.Missed.Rides || r.Kinds[0].Title != look.Kinds["denied"] {
		t.Error("the example does not add up")
	}
	for k := range look.Kinds {
		if !strings.Contains(string(b), "| `"+k+"` |") {
			t.Errorf("the README does not name %q", k)
		}
	}
}
