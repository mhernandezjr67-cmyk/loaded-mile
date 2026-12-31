package main

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"loadedmile/access/door"
	"loadedmile/access/gate"
	"loadedmile/access/pass"
)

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
	for _, v := range []any{pass.Pass{}, door.Seal{}, door.Member{}} {
		r := reflect.TypeOf(v)
		for i := range r.NumField() {
			if n := r.Field(i).Tag.Get("json"); !strings.Contains(text, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", r, n)
			}
		}
	}
	all, err := gate.Parts()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(order) {
		t.Errorf("%d parts and %d ports", len(all), len(order))
	}
	for _, id := range order {
		if all[id] == nil || !strings.Contains(text, "`"+id+"`") || !strings.Contains(text, strings.ToUpper(id)+"_URL") {
			t.Errorf("%s is missing somewhere", id)
		}
	}
	for _, r := range door.Roles {
		if !strings.Contains(text, "| "+r.Name+" |") {
			t.Errorf("the job %s is not in the table", r.Name)
		}
		for _, m := range r.May {
			if !strings.Contains(text, "`"+m+"`") {
				t.Errorf("the permission %s is not listed", m)
			}
		}
	}
}

func TestWhereThePartsAre(t *testing.T) {
	env := map[string]string{"WORKSPACE_URL": "http://127.0.0.1:9001", "CORE_URL": "http://127.0.0.1:9002/", "APP_URL": "http://127.0.0.1:8200"}
	got := where(pairs{"core": "http://127.0.0.1:7"}, func(k string) string { return env[k] })
	want := map[string]string{"app": "http://127.0.0.1:8200", "patients": "http://127.0.0.1:8201", "dispatch": "http://127.0.0.1:8203", "workspace": "http://127.0.0.1:8204", "core": "http://127.0.0.1:7"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	// The billing engine that runs by itself has nothing in it when app is there.
	if got := where(nil, func(k string) string { return env[k] }); got["core"] != "" || got["app"] == "" {
		t.Errorf("%v", got)
	}
}

// ops has to keep as many ports free as the sign-in and the parts use.
func TestOpsKeepsEnoughPorts(t *testing.T) {
	b, err := os.ReadFile("ops.json")
	if err != nil {
		t.Fatal(err)
	}
	var x struct {
		Processes []struct {
			Ports int `json:"ports"`
		} `json:"processes"`
	}
	if err := json.Unmarshal(b, &x); err != nil || len(x.Processes) != 1 {
		t.Fatal(err, x)
	}
	if n := x.Processes[0].Ports; n != inRow || n < len(order)+1 {
		t.Errorf("ops.json asks for %d ports, inRow is %d, and %d are needed", n, inRow, len(order)+1)
	}
}
