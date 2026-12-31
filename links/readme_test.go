package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/links/carry"
)

// The example in the README is what the program gives, and every kind is explained.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```json found\n(.*?)```").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("no example")
	}
	var i carry.Item
	d := json.NewDecoder(strings.NewReader(m[1]))
	d.DisallowUnknownFields()
	if err := d.Decode(&i); err != nil {
		t.Fatal(err)
	}
	if i.Title != carry.Kinds[i.Kind] || i.Text == "" || i.Do == "" {
		t.Errorf("%+v", i)
	}
	for k := range carry.Kinds {
		if !strings.Contains(string(b), "| `"+k+"` |") {
			t.Errorf("the README does not name %q", k)
		}
	}
}
