package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/accidents/internal/scratch"
	"loadedmile/accidents/internal/world"
)

func build(t *testing.T) string {
	exe := filepath.Join(t.TempDir(), "accidents")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return exe
}

// A short round of the crash proof: two agencies, every story at least twice, killed about once a second.
func TestCrashes(t *testing.T) {
	dsn := scratch.DB(t)
	rep, err := world.Prove(t.Context(), world.New(world.Plan{Seed: 7, Agencies: 2, Months: 1, Trips: world.Stories}), world.Rough{Exe: build(t), DSN: dsn, Dir: t.TempDir(), KillEvery: time.Second, Say: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Faults) > 0 || rep.Kills == 0 || rep.Repeats == 0 || rep.Offers == 0 || rep.LiensEnded == 0 || len(rep.Stories) != world.Stories {
		t.Fatalf("%+v", rep)
	}
}

func TestCommands(t *testing.T) {
	exe, dsn := build(t), scratch.DB(t)
	run := func(want string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, exe, args...)
		c.Env = append(os.Environ(), "DATABASE_URL="+dsn, "LM_TEST=", "LM_ACCESS_KEYS="+filepath.Join(t.TempDir(), "gone"))
		out, err := c.CombinedOutput()
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(string(out), want)) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("", "migrate")
	run("", "migrate")
	run("answers only on this computer", "serve", "-addr", "0.0.0.0:8140")
	run("only for tests", "serve", "-clock-file", "x")
	run("the sign-in's keys", "serve", "-demo") // with a key file named and missing, nobody gets in, demo or not
	run("no command", "nothing")
	run("needs an ID", "add-agency", "-id", "a b", "-name", "X", "-address", "Y")
	run("", "demo")
	run("already has agencies", "demo")
	if out := run("", "add-key", "AG01", "test"); !strings.HasPrefix(out, "lma_") {
		t.Fatal(out)
	}
}

// An address that somebody else has is said at once. The program does not hang, and does not say that it is ready.
func TestTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // the test is over
	exe, dsn := build(t), scratch.DB(t)
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	c := exec.CommandContext(ctx, exe, "serve", "-addr", l.Addr().String())
	c.Env = append(os.Environ(), "DATABASE_URL="+dsn, "LM_ACCESS_KEYS=")
	if out, err := c.CombinedOutput(); err == nil || ctx.Err() != nil || !strings.Contains(string(out), "bind") || strings.Contains(string(out), "is ready") {
		t.Errorf("%v %v\n%s", err, ctx.Err(), out)
	}
}
