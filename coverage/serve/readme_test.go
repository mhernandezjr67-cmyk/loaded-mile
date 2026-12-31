package serve_test

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/status"
)

// Every field and every problem code must be in the README.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(x reflect.Type) {
		for x.Kind() == reflect.Pointer || x.Kind() == reflect.Slice {
			x = x.Elem()
		}
		if x.Kind() != reflect.Struct || seen[x] {
			return
		}
		seen[x] = true
		for i := range x.NumField() {
			n, _, _ := strings.Cut(x.Field(i).Tag.Get("json"), ",")
			if n != "" && !strings.Contains(doc, "`"+n+"`") && !strings.Contains(doc, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", x.Name(), n)
			}
			walk(x.Field(i).Type)
		}
	}
	for _, v := range []any{check.Config{}, check.Question{}, check.Result{}, check.Ruling{}, link.Settings{}, status.Question{}, status.Result{}, auth.Request{}, auth.Result{}, auth.Decision{}, auth.Waiting{}} {
		walk(reflect.TypeOf(v))
	}
	st, err := os.ReadFile("../status/status.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?:set|person)\("([a-z_]+)"`).FindAllStringSubmatch(string(st), -1) {
		if !strings.Contains(doc, "`"+m[1]+"`") {
			t.Errorf("status %s is not in the README", m[1])
		}
	}
	src, err := os.ReadFile("../check/check.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?:stuck|r\.problem)\("([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		if !strings.Contains(doc, "`"+m[1]+"`") {
			t.Errorf("problem %s is not in the README", m[1])
		}
	}
}
