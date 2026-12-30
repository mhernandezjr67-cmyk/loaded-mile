package main

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"loadedmile/workspace/desk"
	"loadedmile/workspace/records"
)

// The README has to name every field the API uses, and its examples have to be JSON.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(text, -1)
	if len(blocks) < 12 {
		t.Fatalf("only %d examples", len(blocks))
	}
	for _, x := range blocks {
		var v any
		if err := json.Unmarshal([]byte(x[1]), &v); err != nil {
			t.Errorf("%v in\n%s", err, x[1])
		}
	}
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(r reflect.Type) {
		for r.Kind() == reflect.Pointer || r.Kind() == reflect.Slice || r.Kind() == reflect.Map {
			r = r.Elem()
		}
		if r.Kind() != reflect.Struct || seen[r] {
			return
		}
		seen[r] = true
		for i := range r.NumField() {
			f := r.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name != "" && name != "-" && !strings.Contains(text, `"`+name+`"`) && !strings.Contains(text, "`"+name+"`") {
				t.Errorf("%s.%s is not in the README", r, name)
			}
			walk(f.Type)
		}
	}
	for _, v := range []any{records.About{}, records.Trip{}, desk.Inbox{}, desk.Detail{}, desk.TripPage{}, desk.Hits{}, desk.Activity{}, desk.Ask{}, desk.Result{}, desk.Question{}, desk.Reply{}, desk.Decision{}} {
		walk(reflect.TypeOf(v))
	}
}
