package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/load"
	"loadedmile/migrate/internal/office"
)

// Every example in the README has to be one the program really reads or writes.
func TestReadmeExamples(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	type activity struct {
		Claims []office.Stand `json:"claims"`
	}
	into := map[string]any{"totals": &books.Totals{}, "settings": &office.Settings{}, "answer": &columns.Answer{}, "activity": &activity{}, "patient": &load.Patient{}, "trip": &load.Trip{}, "claim": &load.Claim{}, "payment": &load.Payment{}, "note": &load.Note{}, "problem": &load.Problem{}, "difference": &office.Difference{}}
	n := 0
	for _, g := range regexp.MustCompile("(?s)<!-- example: (\\w+) -->\n```json\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		v := into[g[1]]
		if v == nil {
			t.Fatalf("no such example %q", g[1])
		}
		d := json.NewDecoder(strings.NewReader(g[2]))
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			t.Errorf("%s: %v", g[1], err)
		}
		// Nothing the program writes may be missing from the example.
		out, _ := json.Marshal(v)
		var a, c map[string]any
		json.Unmarshal(out, &a)
		json.Unmarshal([]byte(g[2]), &c)
		for k := range a {
			if _, ok := c[k]; !ok && g[1] != "totals" && g[1] != "answer" {
				t.Errorf("the example for %s does not show %q", g[1], k)
			}
		}
		n++
	}
	if n != len(into) {
		t.Errorf("%d examples of %d", n, len(into))
	}
	for _, k := range load.ProblemKinds {
		if k.Title == "" || k.Do == "" {
			t.Errorf("%s has no title or advice", k.Name)
		}
	}
}
