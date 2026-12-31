package main

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"loadedmile/calls/books"
	"loadedmile/calls/desk"
	"loadedmile/calls/store"
)

// Every field, choice and address of the program is in the README, and every example there is JSON with no field that does not exist.
func TestReadmeIsTrue(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(text, -1)
	for i, to := range []any{&struct {
		AgencyID string          `json:"agency_id"`
		Answers  []store.Learned `json:"answers"`
	}{}, &store.Call{}, &store.Told{}, &store.Claim{}} {
		if i >= len(blocks) {
			t.Fatal("an example is missing")
		}
		d := json.NewDecoder(strings.NewReader(blocks[i][1]))
		d.DisallowUnknownFields()
		if err := d.Decode(to); err != nil {
			t.Errorf("example %d: %v", i+1, err)
		}
	}
	var see func(r reflect.Type)
	see = func(r reflect.Type) {
		for r.Kind() == reflect.Pointer || r.Kind() == reflect.Slice {
			r = r.Elem()
		}
		if r.Kind() != reflect.Struct || !strings.HasPrefix(r.PkgPath(), "loadedmile") {
			return
		}
		for i := range r.NumField() {
			f := r.Field(i)
			n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if n != "" && n != "-" && !strings.Contains(text, `"`+n+`"`) && !strings.Contains(text, "`"+n+"`") {
				t.Errorf("%s.%s (%s) is not in the README", r, f.Name, n)
			}
			see(f.Type)
		}
	}
	for _, v := range []any{store.Told{}, store.Call{}, store.Promise{}, store.Sheet{}, store.Insurer{}, store.Learned{}, store.Numbers{}, store.Query{}, desk.Ending{}, books.Money{}} {
		see(reflect.TypeOf(v))
	}
	for _, l := range [][]desk.Choice{desk.Reasons, desk.Outcomes, desk.Results} {
		for _, c := range l {
			if !strings.Contains(text, "`"+c.ID+"`") {
				t.Errorf("%s is not in the README", c.ID)
			}
		}
	}
	for _, k := range desk.Kinds {
		if !strings.Contains(text, "`"+k.ID+"`") || !strings.Contains(text, "\n| "+k.Name+" |") {
			t.Errorf("the caller %s, %s, is not in the README", k.ID, k.Name)
		}
	}
	web, err := os.ReadFile("web/web.go")
	if err != nil {
		t.Fatal(err)
	}
	gate, err := os.ReadFile("gate.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`"((?:GET|POST) /[^"]+)"`).FindAllStringSubmatch(string(web), -1) {
		if !strings.Contains(string(gate), `"`+m[1]+`"`) {
			t.Errorf("%s has no line in gate.json", m[1])
		}
		if strings.Contains(m[1], "/v1/") && !strings.Contains(text, m[1]) {
			t.Errorf("%s is not in the README", m[1])
		}
	}
}
