package main

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The ops part runs "coverage serve -addr ADDRESS". The rest is in the environment.
func TestStartsTheWayOpsStartsIt(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "coverage.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	c := exec.Command(bin, "serve", "-addr", addr)
	c.Env = append(os.Environ(), "LM_TEST=1", "DATA_DIR="+t.TempDir())
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Wait()
	defer c.Process.Kill()
	for range 100 {
		if r, err := http.Get("http://" + addr + "/healthz"); err == nil {
			r.Body.Close()
			if r.StatusCode != 200 {
				t.Fatal(r.Status)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("it never came up")
}
