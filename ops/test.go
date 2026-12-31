package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	remember(ctx, src)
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

// remember makes the copy a Git repository of its own, because some tests ask
// Git for the code. Without Git those tests say so themselves.
func remember(ctx context.Context, src string) {
	for _, a := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "--no-verify", "-m", "the code under test"}} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", src, "-c", "user.name=ops", "-c", "user.email=ops@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, a...)...)
		if cmd.Run() != nil {
			return
		}
	}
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
	// Some tests make databases of their own, which a login on a real server may not.
	if err := srv.Exec(ctx, "postgres", `alter role "`+p.Database+`_test" createdb`); err != nil {
		return err
	}
	// Parts tested before this one may have made roles with the names it wants.
	if err := srv.Share(ctx, p.Database+"_test"); err != nil {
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
				fmt.Printf("::error title=%s::%s\n", p.Name, strings.NewReplacer("%", "%25", "\r", "", "\n", "%0A").Replace(reasons(string(out))))
			}
			return fmt.Errorf("go %s: %w", args[0], err)
		}
		if n := strings.Count(string(out), "\n"); args[0] == "test" {
			fmt.Printf("     %s: %d packages\n", p.Name, n)
		}
	}
	return nil
}

var tells = regexp.MustCompile(`^\s*--- FAIL|^\s+\w+_test\.go:\d+: |^panic: |^FAIL|DATA RACE|^\S+\.go:\d+:\d+: `)

// reasons picks the lines that say why a test failed out of everything the parts print while they run.
func reasons(out string) string {
	var why, rest []string
	for line := range strings.Lines(out) {
		if len(line) > 600 {
			line = line[:600] + "\n"
		}
		switch {
		case strings.HasPrefix(line, "ok ") || strings.Contains(line, "[no test files]") || strings.HasPrefix(line, "go: downloading"):
		case tells.MatchString(line):
			why = append(why, line)
		default:
			rest = append(rest, line)
		}
	}
	return strings.Join(append(why[:min(len(why), 40)], rest[max(0, len(rest)-max(5, 25-len(why))):]...), "")
}
