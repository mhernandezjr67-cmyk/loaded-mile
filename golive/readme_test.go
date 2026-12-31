package main

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"loadedmile/golive/gather"
	"loadedmile/golive/work"
)

// Every field and word that the program has is in the README.
func TestReadmeIsTrue(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, x := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(text, -1) {
		if !json.Valid([]byte(x[1])) {
			t.Errorf("not JSON:\n%s", x[1])
		}
	}
	for _, v := range []any{gather.Point{}, gather.About{}, gather.Role{}, work.Event{}, work.Note{}, work.Item{}, work.Count{}, work.View{}, work.Next{}, work.Do{}, work.Group{}} {
		r := reflect.TypeOf(v)
		for i := range r.NumField() {
			n, _, _ := strings.Cut(r.Field(i).Tag.Get("json"), ",")
			if n != "" && !strings.Contains(text, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", r, n)
			}
		}
	}
	names := []string{"open", "asked", "change", "changed", "settled", "accepted", "know", "gone"}
	for _, r := range gather.Roles {
		names = append(names, r.ID)
	}
	for w := range work.Words {
		names = append(names, w)
	}
	for _, n := range names {
		if !strings.Contains(text, "`"+n+"`") {
			t.Errorf("%s is not in the README", n)
		}
	}
	g, err := os.ReadFile("gate.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range regexp.MustCompile(`"on": "((?:GET|POST) /v1/[a-z]+)`).FindAllStringSubmatch(string(g), -1) {
		if !strings.Contains(text, x[1]) {
			t.Errorf("%s is not in the README", x[1])
		}
	}
}
