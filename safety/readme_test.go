package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The README names every address there is and no other, and its JSON can be read.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	code, err := os.ReadFile("server/http.go")
	if err != nil {
		t.Fatal(err)
	}
	clean := func(s string) string {
		return strings.TrimPrefix(strings.SplitN(s, "?", 2)[0], "/api/agencies/{agency_id}")
	}
	has, says := map[string]bool{}, map[string]bool{}
	for _, m := range regexp.MustCompile("(?:on|HandleFunc)\\(\"([A-Z]+) (/[^\"]*)\"").FindAllStringSubmatch(string(code), -1) {
		has[m[1]+" "+clean(m[2])] = true
	}
	for _, m := range regexp.MustCompile("`(GET|POST|PUT) (/[^` ]*)`").FindAllStringSubmatch(string(b), -1) {
		says[m[1]+" "+clean(m[2])] = true
	}
	for a := range has {
		if !says[a] {
			t.Errorf("the README does not say %s", a)
		}
	}
	for a := range says {
		if !has[a] {
			t.Errorf("there is no %s", a)
		}
	}
	for _, m := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		if !json.Valid([]byte(m[1])) {
			t.Errorf("not JSON: %s", m[1])
		}
	}
}
