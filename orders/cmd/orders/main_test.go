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

	"loadedmile/orders/scratch"
)

// The real program is killed again and again while made-up people order, sign, cancel and forget. Every order is booked once.
func TestProve(t *testing.T) {
	dsn, dir := scratch.DB(t), t.TempDir()
	exe := filepath.Join(dir, "orders")
	args := []string{"build", "-o", exe, "."}
	if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c := exec.Command(exe, "prove", "-dir", dir, "-agencies", "2", "-days", "6", "-orders", "6", "-seed", "4", "-kill-every", "1s")
	c.Env = append(os.Environ(), "DATABASE_URL="+dsn)
	out, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Every order was booked once and only once") {
		log, _ := os.ReadFile(filepath.Join(dir, "program.log"))
		t.Fatalf("%v\n%s\n%.3000s", err, out, log)
	}
	t.Log(string(out[strings.Index(string(out), "\n\n")+2:]))
}

func TestCommands(t *testing.T) {
	dsn := scratch.DB(t)
	ctx := context.Background()
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("LM_TEST", "") // ops sets it for every part
	if err := run(ctx, []string{"demo"}); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		args string
		want string
	}{{"demo", "already has agencies"}, {"serve -addr 0.0.0.0:80", "only on this computer"}, {"serve -clock-file x", "only for tests"}, {"prove", "prove needs"}, {"dance", "no command"}, {"code !", "not a key"}} {
		if err := run(ctx, strings.Fields(x.args)); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", x.args, err)
		}
	}
	t.Setenv("DATABASE_URL", "")
	if err := run(ctx, []string{"migrate"}); err == nil {
		t.Error("it works without a database")
	}
	for _, args := range [][]string{nil, {"code", "JBSWY3DPEHPK3PXP"}} {
		if err := run(ctx, args); err != nil {
			t.Error(err)
		}
	}
}

// An address that somebody else has is said at once. The program does not hang, and does not say that it is ready.
func TestTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // the test is over
	t.Setenv("DATABASE_URL", scratch.DB(t))
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	if err := run(ctx, []string{"serve", "-addr", l.Addr().String()}); err == nil || ctx.Err() != nil || !strings.Contains(err.Error(), "bind") {
		t.Error(err, ctx.Err())
	}
}
