package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/handback/books"
	"loadedmile/handback/store"
)

func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```json leaving\n(.*?)```").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("no example")
	}
	var l store.Leaving
	d := json.NewDecoder(strings.NewReader(m[1]))
	d.DisallowUnknownFields()
	if err := d.Decode(&l); err != nil {
		t.Fatal(err)
	}
	if err := l.Check(); err != nil {
		t.Error(err)
	}
	for _, x := range books.Tables {
		if !strings.Contains(string(b), "`"+x.Name+"`") {
			t.Errorf("the README does not name %s", x.Name)
		}
	}
}
