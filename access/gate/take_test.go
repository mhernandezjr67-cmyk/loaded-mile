package gate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTakeDoors(t *testing.T) {
	root := t.TempDir()
	put := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	door := func(id, more string) string {
		return `{"` + id + `":{"name":"N, of: ` + id + `","text":"a \"b\", c:d <x>","opens":"trips.look","routes":[{"on":"GET /{$}","act":"open"},{"on":"GET /a/{agency}","act":"look","need":"trips.look","say":"x"}]` + more + `}}`
	}
	one := strings.Replace(door("one", ""), `"name"`, `"place":1,"group":"Money","name"`, 1)
	put("access/gate/parts.json", one)
	put("access/ops.json", `{"sites": {"signin": 0}, "processes": [{"ports": 9}]}`)
	take := func() string {
		t.Helper()
		l, err := TakeIn(filepath.Join(root, "access"), root, 9)
		if err != nil {
			return strings.Join(l, ",") + " " + err.Error()
		}
		return strings.Join(l, ",")
	}
	put("zed/gate.json", door("zed", `,"closed":{"/v1/":"Only for programs."}`))
	put("bad/gate.json", door("other", ""))
	put("odd/gate.json", door("odd", `,"color":"red"`))
	put("early/gate.json", strings.Replace(door("early", ""), `"name"`, `"place":1,"name"`, 1))
	put("half/gate.json", `{"half":`)
	put("free/gate.json", strings.Replace(door("free", ""), `"need":"trips.look"`, `"need":"trips.everything"`, 1))
	put("ant/gate.json", door("ant", ""))
	got := take()
	for _, w := range []string{"bad/gate.json", "odd/gate.json", "early/gate.json", "half/gate.json", "free/gate.json", "color", "trips.everything"} {
		if !strings.Contains(got, w) {
			t.Errorf("nothing was said about %s: %s", w, got)
		}
	}
	all, err := understand([]byte(get("access/gate/parts.json")))
	if err != nil || len(all) != 3 || strings.Join(Row(all), " ") != "one ant zed" {
		t.Fatal(err, all)
	}
	if p := all["zed"]; p.Group != "Agencies" || p.Name != "N, of: zed" || p.Text != `a "b", c:d <x>` || p.Closed["/v1/"] == "" {
		t.Errorf("%+v", p)
	}
	if s := get("access/ops.json"); !strings.Contains(s, `"sites": {"signin": 0, "one": 1, "ant": 2, "zed": 3}, "processes"`) || !json.Valid([]byte(s)) {
		t.Error(s)
	}
	for _, x := range []string{"bad", "odd", "early", "half", "free"} {
		os.RemoveAll(filepath.Join(root, x))
	}
	was := get("access/gate/parts.json")
	if got := take(); got != "" || get("access/gate/parts.json") != was {
		t.Error("a second time changed something:", got)
	}
	// A name that sorts first does not move anybody, and a group chosen here stays.
	put("access/gate/parts.json", strings.Replace(was, `"place": 3, "group": "Agencies"`, `"place": 3, "group": "Trips"`, 1))
	put("aaa/gate.json", door("aaa", ""))
	put("zed/gate.json", strings.Replace(door("zed", ""), "N, of", "New", 1))
	if got := take(); got != "aaa,zed" {
		t.Error("changed:", got)
	}
	all, err = understand([]byte(get("access/gate/parts.json")))
	if err != nil || strings.Join(Row(all), " ") != "one ant zed aaa" || all["zed"].Group != "Trips" || all["zed"].Name != "New: zed" || all["zed"].Closed != nil {
		t.Error(err, Row(all), all["zed"])
	}
	// No more than there are ports.
	for _, x := range []string{"p5", "p6", "p7", "p8", "p9"} {
		put(x+"/gate.json", door(x, ""))
	}
	was = get("access/gate/parts.json")
	if got := take(); !strings.Contains(got, "more than the 9 ports") || get("access/gate/parts.json") != was {
		t.Error("too many parts:", got)
	}
	// Our own file, written again, says the same.
	var mine map[string]raw
	if err := json.Unmarshal(partsJSON, &mine); err != nil {
		t.Fatal(err)
	}
	if string(write(mine)) != string(partsJSON) {
		t.Error("gate/parts.json is not written the way take-doors writes it. Run it and commit")
	}
}

// What the program does when it starts.
func TestNow(t *testing.T) {
	built, err := Parts()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	put := func(id, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, id), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, id, "gate.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	door := func(id, need string) string {
		return `{"` + id + `":{"name":"New","text":"x","opens":"trips.look","routes":[{"on":"GET /a/{agency}","act":"look","need":"` + need + `","say":"x"}]}}`
	}
	for _, from := range []string{"", root} { // nothing beside us
		if all, changed, err := Now(from, 120); err != nil || len(changed) > 0 || len(all) != len(built) {
			t.Fatal(from, changed, err)
		}
	}
	put("dispatch", door("dispatch", "trips.look"))
	put("zzz", door("zzz", "trips.look"))
	put("core", door("core", "trips.everything"))
	put("half", `{"half":`)
	all, changed, err := Now(root, 120)
	if strings.Join(changed, " ") != "dispatch zzz" || all["dispatch"].Name != "New" || all["dispatch"].Place != built["dispatch"].Place || all["zzz"].Place != len(built)+1 {
		t.Error(changed, all["dispatch"], all["zzz"])
	}
	if all["core"].Name != built["core"].Name || len(all["core"].Routes) != len(built["core"].Routes) || all["half"] != nil {
		t.Error("a door with a mistake was taken")
	}
	if err == nil || !strings.Contains(err.Error(), "core/gate.json") || !strings.Contains(err.Error(), "half/gate.json") {
		t.Error("nothing was said about the mistakes:", err)
	}
	// Too many for our ports: those that were built in still open.
	if all, changed, err := Now(root, len(built)+1); len(all) != len(built) || all["dispatch"].Name == "New" || len(changed) > 0 || err == nil {
		t.Error(len(all), changed, err)
	}
}
