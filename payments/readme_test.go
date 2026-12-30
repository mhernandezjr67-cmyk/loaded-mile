package payments_test

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

// Every JSON field, in and out, must be in the README.
func TestReadmeNamesEveryField(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(x reflect.Type) {
		switch x.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			walk(x.Elem())
		case reflect.Struct:
			if seen[x] {
				return
			}
			seen[x] = true
			for i := range x.NumField() {
				f := x.Field(i)
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if name != "" && !strings.Contains(string(b), "`"+name+"`") && !strings.Contains(string(b), "**"+name+"**") {
					t.Errorf("%s.%s: %q is not in the README", x.Name(), f.Name, name)
				}
				walk(f.Type)
			}
		}
	}
	walk(reflect.TypeOf(payments.Input{}))
	walk(reflect.TypeOf(payments.Output{}))
}
