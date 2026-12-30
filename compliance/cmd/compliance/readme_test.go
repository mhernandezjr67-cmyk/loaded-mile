package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
)

func readme(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fields walks a type and gives every JSON name it can hold.
func fields(ty reflect.Type, seen map[reflect.Type]bool, out map[string]string) {
	switch ty.Kind() { //nolint:exhaustive // the rest hold no fields
	case reflect.Pointer, reflect.Slice, reflect.Map:
		fields(ty.Elem(), seen, out)
	case reflect.Struct:
		if seen[ty] {
			return
		}
		seen[ty] = true
		for i := range ty.NumField() {
			f := ty.Field(i)
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && name != "-" {
				out[name] = ty.Name()
			}
			if f.IsExported() && f.Tag.Get("json") != "-" {
				fields(f.Type, seen, out)
			}
		}
	}
}

func TestREADMENamesEveryActionAndField(t *testing.T) {
	text := readme(t)
	names, seen := map[string]string{}, map[reflect.Type]bool{}
	for name, a := range actions {
		if !strings.Contains(text, "| `"+name+"` |") {
			t.Errorf("README.md has no row for the action %s", name)
		}
		fields(a.in, seen, names)
		fields(a.out, seen, names)
	}
	for _, v := range []any{engine.VerifyIn{}, engine.VerifyOut{}, engine.SourcesOut{}} {
		fields(reflect.TypeOf(v), seen, names)
	}
	for name, in := range names {
		if !strings.Contains(text, "`"+name+"`") {
			t.Errorf("README.md does not explain %s.%s", in, name)
		}
	}
	for _, u := range engine.Unverified {
		if !strings.Contains(text, "| "+u.ID+" |") {
			t.Errorf("README.md does not list %s", u.ID)
		}
	}
	for _, s := range engine.Sources().Sources {
		if !strings.Contains(text, "`"+s.ID+"`") || !strings.Contains(text, s.URL) {
			t.Errorf("README.md does not list the source %s", s.ID)
		}
	}
}

// Every example in the README must be something the program really reads or writes.
func TestREADMEExamplesFitTheProgram(t *testing.T) {
	blocks := regexp.MustCompile("(?s)`([a-z_]+)` (input|output):\n\n```json\n(.*?)\n```").FindAllStringSubmatch(readme(t), -1)
	if len(blocks) < 20 {
		t.Fatalf("only %d examples were found", len(blocks))
	}
	for _, m := range blocks {
		a, ok := actions[m[1]]
		if !ok {
			t.Errorf("there is no action %s", m[1])
			continue
		}
		ty := a.in
		if m[2] == "output" {
			ty = a.out
		}
		d := json.NewDecoder(strings.NewReader(m[3]))
		d.DisallowUnknownFields()
		if err := d.Decode(reflect.New(ty).Interface()); err != nil {
			t.Errorf("the %s example for %s: %v", m[2], m[1], err)
		}
	}
}

func TestPrintFields(t *testing.T) {
	if os.Getenv("PRINT_FIELDS") == "" {
		t.Skip("a helper for writing the README")
	}
	seen := map[reflect.Type]bool{}
	var show func(ty reflect.Type)
	show = func(ty reflect.Type) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Map {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct || seen[ty] {
			return
		}
		seen[ty] = true
		line := []string{}
		for i := range ty.NumField() {
			f := ty.Field(i)
			line = append(line, strings.TrimSuffix(f.Tag.Get("json"), ",omitempty")+":"+f.Type.String())
		}
		fmt.Println(ty.Name(), strings.Join(line, " "))
		for i := range ty.NumField() {
			show(ty.Field(i).Type)
		}
	}
	names := []string{}
	for n := range actions {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		fmt.Println("##", n, actions[n].in.Name(), "->", actions[n].out.Name())
		show(actions[n].in)
		show(actions[n].out)
	}
}
