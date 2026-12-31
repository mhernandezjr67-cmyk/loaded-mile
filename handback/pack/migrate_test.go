package pack_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Another billing program can take the package in: the part migrate reads its lists, asks a
// person five questions about words, and its books then hold the same money.
func TestAnotherProgramReadsIt(t *testing.T) {
	if _, err := os.Stat("../../migrate/main.go"); err != nil {
		t.Skip("the part migrate is not beside this one")
	}
	r, files, _, _ := made(t)
	dir := t.TempDir()
	bin, in, work := filepath.Join(dir, "migrate"), filepath.Join(dir, "in"), filepath.Join(dir, "work")
	c := exec.Command("go", "build", "-o", bin, ".")
	c.Dir = "../../migrate"
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	run := func(into any, args ...string) {
		t.Helper()
		b, err := exec.Command(bin, args...).Output()
		if err != nil {
			e, _ := err.(*exec.ExitError)
			t.Fatalf("%v: %v %s", args, err, e.Stderr)
		}
		if into != nil {
			if err := json.Unmarshal(b, into); err != nil {
				t.Fatalf("%v: %v", args, err)
			}
		}
	}
	os.Mkdir(in, 0o700) //nolint:errcheck // seen below
	for _, n := range []string{"trips", "patients", "payments"} {
		if err := os.WriteFile(filepath.Join(in, n+".csv"), files["lists/"+n+".csv"], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(nil, "setup", "-work", work, "-agencies", "BAY=Bayline EMS")
	var plan struct {
		Mappings []struct {
			Layout string                       `json:"layout_id"`
			Holds  string                       `json:"holds"`
			Words  map[string]map[string]string `json:"words"`
			Cols   []struct {
				Column, State string
			} `json:"columns"`
		} `json:"mappings"`
	}
	run(&plan, "plan", "-in", in, "-work", work)
	if len(plan.Mappings) != 3 {
		t.Fatalf("%+v", plan)
	}
	asked := 0
	for _, m := range plan.Mappings {
		a := map[string]any{"layout_id": m.Layout, "person": "Pat Example", "date": "2026-12-31", "holds": m.Holds}
		leave := map[string]string{}
		for _, c := range m.Cols {
			if c.State == "check" {
				leave[c.Column] = ""
				asked++
			}
		}
		say := map[string]map[string]string{}
		for f, w := range m.Words {
			for k, v := range w {
				if v != "" {
					continue
				}
				asked++
				if say[f] == nil {
					say[f] = map[string]string{}
				}
				say[f][k] = map[string]string{"closed": "transported", "being billed": "transported", "waiting for the chart": "transported", "sent to collections": "write_off", "paid in part": "closed"}[k]
			}
		}
		a["columns"], a["words"] = leave, say
		b, _ := json.Marshal(a)
		f := filepath.Join(dir, "answer.json")
		os.WriteFile(f, b, 0o600) //nolint:errcheck // migrate tells
		run(nil, "approve", "-work", work, "-answer", f)
	}
	if asked > 8 {
		t.Errorf("a person was asked %d things", asked)
	}
	var p struct {
		Counts map[string]int `json:"counts"`
		Proof  struct {
			OK       bool `json:"ok"`
			Agencies []struct {
				Charge  int64 `json:"charge_cents"`
				Balance int64 `json:"balance_cents"`
			} `json:"agencies"`
		} `json:"proof"`
	}
	run(&p, "practice", "-in", in, "-work", work)
	x := r.Manifest.Totals
	if !p.Proof.OK || int64(p.Counts["trips"]) != x.Trips || int64(p.Counts["patients"]) < x.Patients || p.Proof.Agencies[0].Charge != x.ChargeCents || p.Proof.Agencies[0].Balance != x.OwedCents {
		t.Errorf("%+v, not %+v", p, x)
	}
}
