package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"loadedmile/safeguards/rule"
	"loadedmile/safeguards/work"
)

// Every field, word and number in the README is what the program has.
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
	for _, v := range []any{work.Settings{}, work.Contract{}, work.Taught{}, work.Risk{}, work.Device{}, work.Policy{}, work.Incident{}, work.Round{}, work.Decision{}, work.View{}, work.PointView{}, rule.Point{}, work.Shown{}, work.Check{}, work.Duty{}, work.Todo{}} {
		r := reflect.TypeOf(v)
		for i := range r.NumField() {
			n, _, _ := strings.Cut(r.Field(i).Tag.Get("json"), ",")
			if n != "" && !strings.Contains(text, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", r, n)
			}
		}
	}
	v := work.Look(work.Input{Today: "2027-03-01"}, time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC))
	names := []string{}
	for _, c := range v.Checks {
		names = append(names, c.ID)
	}
	for _, d := range v.Duties {
		names = append(names, d.ID)
	}
	for _, x := range work.Topics {
		names = append(names, x[0])
	}
	for _, c := range rule.Clauses {
		names = append(names, c.ID)
	}
	for _, n := range names {
		if !strings.Contains(text, "`"+n+"`") {
			t.Errorf("%s is not in the README", n)
		}
	}
	n := map[string]int{}
	for _, p := range rule.Points {
		n[p.Read]++
	}
	for _, want := range []string{fmt.Sprintf("%d points", len(rule.Points)), fmt.Sprintf("%d checks every hour", len(v.Checks)), fmt.Sprintf("%d are quoted alike", n[rule.Two]), fmt.Sprintf("%d are quoted by one", n[rule.One]), fmt.Sprintf("For %d, only the number", n[rule.Title])} {
		if !strings.Contains(text, want) {
			t.Errorf("the README should say %q", want)
		}
	}
}
