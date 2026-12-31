package main

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"loadedmile/stress/mangle"
)

//go:embed harness mangle/mangle.go agree ask/ask.go
var parts embed.FS

// Result is what one reader made of its broken files.
type Result struct {
	Target   string           `json:"target"`
	Tries    int              `json:"tries"`
	Taken    int              `json:"taken"`
	Refused  int              `json:"refused"`
	Seed     uint64           `json:"seed"`
	Findings []mangle.Finding `json:"findings"`
	Trouble  string           `json:"trouble,omitempty"` // the test itself could not run
}

type job struct{ module, pkg string }

func jobs(tree string) (list []job) {
	seen := map[job]bool{}
	_ = fs.WalkDir(parts, tree, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel := strings.TrimPrefix(path.Dir(p), tree+"/")
			m, pkg, _ := strings.Cut(rel, "/")
			if j := (job{m, pkg}); !seen[j] {
				seen[j] = true
				list = append(list, j)
			}
		}
		return nil
	})
	return
}

// readers copies the parts to a work folder, puts the tests in the copies, and
// runs them. The parts themselves are only read.
func readers(ctx context.Context, root, out string, each time.Duration, seed uint64, only []string) ([]Result, error) {
	work, err := os.MkdirTemp("", "loadedmile-stress-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	if err := os.MkdirAll(out, 0o700); err != nil {
		return nil, err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return nil, err
	}
	helper, err := parts.ReadFile("mangle/mangle.go")
	if err != nil {
		return nil, err
	}
	helper = []byte(strings.Replace(string(helper), "\npackage mangle\n", "\npackage zzstress\n", 1))
	copied := map[string]bool{}
	var all []Result
	for _, j := range jobs("harness") {
		if len(only) > 0 && !slices.Contains(only, j.module) {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, j.module)); err != nil {
			continue // this part does not exist yet
		}
		home, inside, err := place(root, work, "harness", "zzstress/mangle.go", helper, j, copied)
		if err != nil {
			return nil, err
		}
		list, err := try(ctx, home, "./"+path.Join(inside, j.pkg), out, each, seed)
		if err != nil {
			all = append(all, Result{Target: strings.TrimSuffix(j.module+"/"+j.pkg, "/"), Trouble: err.Error()})
		}
		all = append(all, list...)
	}
	return all, nil
}

// place copies a part to the work folder, once, and puts our tests for one of its packages into the copy.
// helper is a file they use, and as is where it goes. It gives the folder of the module and the part's place in it.
func place(root, work, tree, as string, helper []byte, j job, copied map[string]bool) (home, inside string, err error) {
	// Most parts are modules of their own. One without a go.mod belongs to the module at the top.
	home, name := filepath.Join(work, j.module), "loadedmile/"+j.module
	if _, err := os.Stat(filepath.Join(root, j.module, "go.mod")); err != nil {
		mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
		if err != nil {
			return "", "", err
		}
		first, _, _ := strings.Cut(string(mod), "\n")
		home, inside = filepath.Join(work, "top"), j.module
		name = strings.TrimSpace(strings.TrimPrefix(first, "module ")) + "/" + j.module
		if err := os.MkdirAll(home, 0o700); err != nil {
			return "", "", err
		}
		sums, _ := os.ReadFile(filepath.Join(root, "go.sum"))
		if err := errors.Join(os.WriteFile(filepath.Join(home, "go.mod"), mod, 0o600), os.WriteFile(filepath.Join(home, "go.sum"), sums, 0o600)); err != nil {
			return "", "", err
		}
	}
	folder := filepath.Join(home, inside)
	if !copied[j.module] {
		copied[j.module] = true
		if _, err := os.Stat(folder); err != nil { // it may be here already, as a neighbour
			if err := os.CopyFS(folder, os.DirFS(filepath.Join(root, j.module))); err != nil {
				return "", "", err
			}
		}
		if err := neighbours(root, work, j.module); err != nil {
			return "", "", err
		}
		at := filepath.Join(folder, filepath.FromSlash(as))
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return "", "", err
		}
		if err := os.WriteFile(at, helper, 0o600); err != nil {
			return "", "", err
		}
	}
	from := path.Join(tree, j.module, j.pkg)
	files, _ := parts.ReadDir(from)
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		b, err := parts.ReadFile(path.Join(from, f.Name()))
		if err != nil {
			return "", "", err
		}
		b = []byte(strings.ReplaceAll(string(b), `"loadedmile/`+j.module, `"`+name))
		file := "zzstress_" + strings.TrimSuffix(f.Name(), ".go.txt") + "_test.go"
		if err := os.WriteFile(filepath.Join(folder, filepath.FromSlash(j.pkg), file), b, 0o600); err != nil {
			return "", "", err
		}
	}
	return home, inside, nil
}

// neighbours copies the parts that a part builds with, such as "replace loadedmile/claims => ../claims".
func neighbours(root, work, module string) error {
	b, err := os.ReadFile(filepath.Join(root, module, "go.mod"))
	if err != nil {
		return nil // it belongs to the module at the top
	}
	for l := range strings.Lines(string(b)) {
		if strings.HasSuffix(strings.TrimSpace(l), "=> ..") { // the module at the top
			if err := top(root, work); err != nil {
				return err
			}
			continue
		}
		_, to, ok := strings.Cut(l, "=> ../")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(strings.Fields(to)[0], "/") // "../app/bridge/core" comes with app
		at := filepath.Join(work, name)
		if _, err := os.Stat(at); err == nil || !filepath.IsLocal(name) {
			continue
		}
		if err := os.CopyFS(at, os.DirFS(filepath.Join(root, name))); err != nil {
			return err
		}
		if err := neighbours(root, work, name); err != nil {
			return err
		}
	}
	return nil
}

// top copies the module at the top: its own files, and the folders that are no modules of their own.
func top(root, work string) error {
	if _, err := os.Stat(filepath.Join(work, "go.mod")); err == nil {
		return nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range ents {
		from, to := filepath.Join(root, e.Name()), filepath.Join(work, e.Name())
		switch _, own := os.Stat(filepath.Join(from, "go.mod")); {
		case strings.HasPrefix(e.Name(), "."):
		case e.IsDir() && own != nil:
			if _, err := os.Stat(to); err == nil {
				continue
			}
			if code, _ := filepath.Glob(filepath.Join(from, "*.go")); len(code) == 0 && e.Name() != "internal" {
				continue
			}
			if err := os.CopyFS(to, os.DirFS(from)); err != nil {
				return err
			}
		case e.Type().IsRegular():
			b, err := os.ReadFile(from)
			if err != nil {
				return err
			}
			if err := os.WriteFile(to, b, 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func try(ctx context.Context, dir, pkg, out string, each time.Duration, seed uint64) ([]Result, error) {
	got, err := os.MkdirTemp("", "loadedmile-stress-out-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(got)
	c := exec.CommandContext(ctx, "go", "test", "-count=1", "-run", "^TestStress", "-timeout", (10*each + 10*time.Minute).String(), "-v", pkg)
	c.Dir = dir
	c.Env = append(os.Environ(), "STRESS_FOR="+each.String(), fmt.Sprintf("STRESS_SEED=%d", seed), "STRESS_OUT="+got, "GOWORK=off", "GOFLAGS=")
	raw, bad := c.CombinedOutput()
	var list []Result
	files, _ := filepath.Glob(filepath.Join(got, "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return list, err
		}
		var r Result
		if err := json.Unmarshal(b, &r); err != nil {
			return list, err
		}
		list = append(list, r)
	}
	inputs, _ := filepath.Glob(filepath.Join(got, "*.in"))
	for _, f := range inputs {
		b, err := os.ReadFile(f)
		if err != nil {
			return list, err
		}
		if err := os.WriteFile(filepath.Join(out, filepath.Base(f)), b, 0o600); err != nil {
			return list, err
		}
	}
	if bad != nil {
		_ = os.WriteFile(filepath.Join(out, strings.ReplaceAll(filepath.Base(dir)+"-"+strings.Trim(pkg, "./"), "/", "-")+".log"), raw, 0o600)
		return list, fmt.Errorf("%w: %s", bad, tail(raw))
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("no test ran: %s", tail(raw))
	}
	return list, nil
}

func tail(raw []byte) string {
	for _, mark := range []string{"\npanic: ", "\nfatal error: "} {
		if i := strings.Index(string(raw), mark); i >= 0 {
			return strings.TrimSpace(string(raw[i:min(len(raw), i+1200)]))
		}
	}
	var keep []string
	s := bufio.NewScanner(strings.NewReader(string(raw)))
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		if l := strings.TrimSpace(s.Text()); l != "" {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep[max(0, len(keep)-12):], "\n")
}
