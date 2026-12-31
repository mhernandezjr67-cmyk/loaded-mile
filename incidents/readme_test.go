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
	src := strings.ReplaceAll(string(code), `"+a+"`, "/api/agencies/{agency_id}")
	clean := func(s string) string {
		return strings.TrimPrefix(strings.SplitN(s, "?", 2)[0], "/api/agencies/{agency_id}")
	}
	has, says := map[string]bool{}, map[string]bool{}
	for _, m := range regexp.MustCompile("(?:on|inside|program|HandleFunc)\\(\"([A-Z]+) (/[^\"]*)\"").FindAllStringSubmatch(src, -1) {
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

// gate.json is the door in the shared sign-in. It names every address there is and no other,
// and asks for what the code asks for.
func TestGate(t *testing.T) {
	b, err := os.ReadFile("gate.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]struct {
		Routes []struct{ On, Need string } `json:"routes"`
		Closed map[string]string           `json:"closed"`
	}
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	has := map[string]string{}
	for on := range all["incidents"].Closed {
		has[on] = "closed"
	}
	for _, r := range all["incidents"].Routes {
		if r.Need != "" {
			has[r.On] = r.Need
		}
	}
	code, err := os.ReadFile("server/http.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(code), `"+a+"`, "/api/agencies/{agency_id}")
	// Behind some addresses the program itself lets only managers and reviewers through.
	src = regexp.MustCompile(`\binside\("([^"]+)", func`).ReplaceAllString(src, `on("$1", look, func`)
	need := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(\w+)\s*= \[\]string\{([^}]*)\}`).FindAllStringSubmatch(src, -1) {
		need[m[1]] = strings.NewReplacer(`"`, "", ", ", "|").Replace(m[2])
	}
	n := 0
	for _, m := range regexp.MustCompile(`\bon\("([A-Z]+ /[^"]*)", (\w+),`).FindAllStringSubmatch(src, -1) {
		n++
		if want := need[m[2]]; want == "" || has[m[1]] != want {
			t.Errorf("%s: the gate asks for %q, the code for %q", m[1], has[m[1]], want)
		}
	}
	for _, m := range regexp.MustCompile(`(?:program|HandleFunc)\("([A-Z]+ /api/[^"]*)"`).FindAllStringSubmatch(src, -1) {
		n++
		if has[m[1]] == "" {
			t.Errorf("the gate does not know %s", m[1])
		}
	}
	if n != len(has) {
		t.Errorf("the gate knows %d addresses, the code has %d", len(has), n)
	}
}
