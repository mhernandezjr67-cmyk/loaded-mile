package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/deployments/rules"
)

func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string, into any) {
		m := regexp.MustCompile("(?s)```json " + name + "\n(.*?)```").FindStringSubmatch(string(b))
		if m == nil {
			t.Fatalf("no example %s", name)
		}
		d := json.NewDecoder(strings.NewReader(m[1]))
		d.DisallowUnknownFields()
		if err := d.Decode(into); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var m rules.Mission
	read("mission", &m)
	if err := m.Check(); err != nil {
		t.Error(err)
	}
	var x struct{ Did []rules.Did }
	read("did", &x)
	d := &rules.Diary{}
	for _, y := range x.Did {
		if ok, err := d.Do(y, &m, &m.People[0], "CRW-01", "2026-08-26T08:00"); !ok || err != nil {
			t.Errorf("%+v: %v", y, err)
		}
	}
	for _, r := range rules.UnitRates {
		if !strings.Contains(string(b), rules.Dollars(r)) {
			t.Errorf("the README does not name %s", rules.Dollars(r))
		}
	}
}
