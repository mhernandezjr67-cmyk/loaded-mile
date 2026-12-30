package parts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const prog = "package main\nfunc main() { http.ListenAndServe(\"\", nil) }\n"

func TestDetect(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"main.go": prog, "go.mod": "module demo\n", // the Windows demo at the top is not a part
		"dist/index.html": "x", "tools/release/main.go": prog, "ops/main.go": prog, "docs/readme.md": "x",
		"core/go.mod": "module core\n", "core/cmd/core/main.go": prog, "core/cmd/worker/main.go": prog, "core/cmd/seed/main.go": prog, "core/internal/x/x.go": "package x\n",
		"intake/main.go":             prog,
		"claims/lib.go":              "package claims\n",
		"payer-files/cmd/x/main.go":  prog,
		"broken/main.go":             "package main\nfunc main( {",
		"notes/readme.txt":           "x",
		"flat/server_windows.go":     "//go:build never\n\npackage main\nfunc main() {}\n",
		"solo/cmd/solo/main_test.go": "package main\nfunc main() {}\n",
	})
	got, err := Detect(root, map[string]Setting{})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Part{}
	for _, p := range got {
		by[p.Name] = p
	}
	for _, no := range []string{"ops", "tools", "dist", "docs", "notes"} {
		if _, ok := by[no]; ok {
			t.Errorf("%s is not a part", no)
		}
	}
	core := by["core"]
	if len(core.Processes) != 2 || core.Processes[0].Name != "core" || core.Processes[1].Name != "core-worker" || !core.Processes[1].Worker || !core.Processes[1].NoTrial || core.Processes[0].Module != "core" {
		t.Errorf("core: %+v", core)
	}
	if len(core.Tools) != 1 || core.Tools[0] != "core/cmd/seed" {
		t.Errorf("seed should be a tool: %v", core.Tools)
	}
	if p := by["intake"]; len(p.Processes) != 1 || p.Processes[0].Module != "." || p.Database != "lm_intake" {
		t.Errorf("intake: %+v", p)
	}
	if p := by["payer-files"]; len(p.Processes) != 1 || p.Database != "lm_payer_files" || p.Processes[0].Name != "payer-files" {
		t.Errorf("payer-files: %+v", p)
	}
	for _, n := range []string{"claims", "broken", "flat", "solo"} {
		if by[n].Problem == "" {
			t.Errorf("%s has nothing to start and should say so: %+v", n, by[n])
		}
	}
}

func TestReadsHowToStart(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"patients/cmd/pb/main.go":   "package main\nfunc main() { switch cmd := a[0]; { case cmd == \"serve\": }; if a[0] == \"migrate\" {}; fs.String(\"addr\", \"\", \"\") }\n",
		"patients/web/web.go":       "package web\nvar _ = srv.ListenAndServe()\n",
		"claims/cmd/claims/main.go": "package main\nfunc main() { switch os.Args[1] { case \"check\": } }\n",
		"claims/x_test.go":          "package claims\nvar _ = srv.ListenAndServe()\n",
	})
	got, err := Detect(root, map[string]Setting{})
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	if c := got[0]; !c.Command || len(c.Processes) != 0 || c.Problem != "" {
		t.Errorf("claims is a command and must not be kept running: %+v", c)
	}
	if p := got[1].Processes; len(p) != 1 || strings.Join(p[0].Args, " ") != "serve -addr {addr}" || len(p[0].Setup) != 1 || p[0].Setup[0] != "migrate" {
		t.Errorf("%+v", p)
	}
}

func TestSettings(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"core/main.go": prog, "core/cmd/tool/main.go": prog, "old/main.go": prog,
		"parts.json": `{"old":{"skip":true},"core":{"database":"shared","processes":[{"package":".","args":["serve","{port}"],"health":"/ok"},{"name":"core-night","package":".","args":["work"],"worker":true}]}}`,
		"bad.json":   `{"core":{"databse":"x"}}`,
	})
	set, err := Settings(filepath.Join(root, "parts.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Detect(root, set)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	p := got[0]
	if p.Database != "shared" || len(p.Processes) != 2 || p.Processes[0].Name != "core" || p.Processes[1].Name != "core-night" || p.Processes[0].Package != "core" || len(p.Tools) != 1 {
		t.Errorf("%+v", p)
	}
	if _, err := Settings(filepath.Join(root, "bad.json")); err == nil {
		t.Error("a misspelt setting must be an error, not ignored")
	}
}
