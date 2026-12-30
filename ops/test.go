package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"loadedmile/ops/parts"
	"loadedmile/ops/pg"
	"loadedmile/ops/run"
)

// testParts runs each part's own tests on a copy of the code, with an empty
// database of its own. No names means every part.
func testParts(ctx context.Context, repo string, race bool, names []string) (err error) {
	set, err := parts.Settings(filepath.Join(repo, "ops", "parts.json"))
	if err != nil {
		return err
	}
	bin, err := pg.FindBin()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "lm-parts-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // the database user has to pass through
		return err
	}
	src := filepath.Join(dir, "src")
	if err := run.CopyTree(repo, src, ""); err != nil {
		return err
	}
	found, err := parts.Detect(src, set)
	if err != nil {
		return err
	}
	for _, n := range names {
		if !slices.ContainsFunc(found, func(p parts.Part) bool { return p.Name == n }) {
			return fmt.Errorf("there is no part called %s", n)
		}
	}
	port, err := pg.FreePort(0)
	if err != nil {
		return err
	}
	srv, err := pg.Local(bin, filepath.Join(dir, "pg"), port)
	if err != nil {
		return err
	}
	if err := srv.Start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, srv.Stop()) }()
	var bad []string
	for _, p := range found {
		if len(names) > 0 && !slices.Contains(names, p.Name) {
			continue
		}
		start := time.Now()
		if err := testOne(ctx, srv, src, p, race); err != nil {
			fmt.Printf("FAIL %s: %v\n", p.Name, err)
			bad = append(bad, p.Name)
			continue
		}
		fmt.Printf("ok   %s, in %s\n", p.Name, time.Since(start).Round(time.Second))
	}
	if len(bad) > 0 {
		return fmt.Errorf("these parts have problems: %s", strings.Join(bad, ", "))
	}
	return nil
}

func testOne(ctx context.Context, srv *pg.Server, src string, p parts.Part, race bool) error {
	dir := filepath.Join(src, p.Name)
	if err := run.Steps(ctx, dir, p.Build); err != nil {
		return err
	}
	addr, err := srv.Ensure(ctx, p.Database+"_test", strings.Repeat("7e", 24))
	if err != nil {
		return err
	}
	test := []string{"test", "-count=1", "-p=1", "-timeout=20m"} // one package at a time, because they share the database
	if race && runtime.GOOS == "linux" {
		test = append(test, "-race")
	}
	for _, args := range [][]string{{"vet", "./..."}, append(test, "./...")} {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly", "TEST_DATABASE_URL="+addr, "LM_TEST=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			os.Stdout.Write(out[max(0, len(out)-20000):])
			if os.Getenv("GITHUB_ACTIONS") != "" { // shown beside the commit, without opening the log
				var why []string
				for line := range strings.Lines(string(out)) {
					if !strings.HasPrefix(line, "ok ") && !strings.Contains(line, "[no test files]") {
						why = append(why, line)
					}
				}
				said := strings.Join(why[max(0, len(why)-40):], "")
				fmt.Printf("::error title=%s::%s\n", p.Name, strings.NewReplacer("%", "%25", "\r", "", "\n", "%0A").Replace(said))
			}
			return fmt.Errorf("go %s: %w", args[0], err)
		}
		if n := strings.Count(string(out), "\n"); args[0] == "test" {
			fmt.Printf("     %s: %d packages\n", p.Name, n)
		}
	}
	return nil
}
