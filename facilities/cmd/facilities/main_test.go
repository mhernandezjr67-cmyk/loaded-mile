package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/facilities/internal/scratch"
	"loadedmile/facilities/internal/world"
)

func build(t *testing.T) string {
	exe := filepath.Join(t.TempDir(), "facilities")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return exe
}

// A short round of the crash proof: three agencies, five months, killed about once a second.
func TestCrashes(t *testing.T) {
	dsn := scratch.DB(t)
	rep, err := world.Prove(t.Context(), world.New(world.Plan{Seed: 7, Agencies: 3, Months: 5, Trips: 30}), world.Rough{Exe: build(t), DSN: dsn, Dir: t.TempDir(), KillEvery: 700 * time.Millisecond, Say: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Faults) > 0 || rep.Kills == 0 || rep.TakenBack == 0 || rep.Returned == 0 || rep.Interest == 0 || rep.Repeats == 0 || len(rep.Kinds) < 18 {
		t.Fatalf("%+v", rep)
	}
}

func TestCommands(t *testing.T) {
	exe, dsn := build(t), scratch.DB(t)
	run := func(want string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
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
	run("answers only on this computer", "serve", "-addr", "0.0.0.0:8130")
	run("only for tests", "serve", "-clock-file", "x")
	run("the sign-in's keys", "serve", "-demo") // with a key file named and missing, nobody gets in, demo or not
	run("no command", "nothing")
	run("", "set-prime", "2027", "7.5", "Made up")
	run("", "demo")
	run("already has agencies", "demo")
	if out := run("", "add-key", "BAY", "test"); !strings.HasPrefix(out, "lmf_") {
		t.Fatal(out)
	}
}
