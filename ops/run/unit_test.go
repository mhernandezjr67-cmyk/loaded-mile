package run

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/ops/leaks"
	"loadedmile/ops/parts"
)

// Made-up data goes in once, however often the part starts again, and a
// failure to add it never keeps the part from starting.
func TestSampleGoesInOnce(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip(err)
	}
	for _, c := range []struct {
		name string
		args []string
		says string
	}{{"works", []string{"version"}, "It said:\n\ngo version go"}, {"fails", []string{"no-such-command"}, "could not"}} {
		dir := t.TempDir()
		mark := filepath.Join(dir, "sample.txt")
		u := &unit{Process: parts.Process{Name: c.name, Sample: c.args}, bin: gobin, dir: dir, env: os.Environ(), sampled: mark, log: leaks.OpenLog(dir, c.name)}
		if err := u.prepare(context.Background(), time.Minute); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		b, _ := os.ReadFile(mark)
		if !strings.Contains(string(b), c.says) {
			t.Errorf("%s: the note says %q", c.name, b)
		}
		u.bin = filepath.Join(dir, "not-there") // a second run would fail
		if err := u.prepare(context.Background(), time.Minute); err != nil {
			t.Errorf("%s: it ran again: %v", c.name, err)
		}
		if err := u.log.Close(); err != nil { // Windows removes no file that is open
			t.Error(err)
		}
	}
}

func TestFill(t *testing.T) {
	urls := map[string]string{"app": "http://127.0.0.1:8200", "coding": "http://127.0.0.1:8096"}
	got := fill(`{"a":"{url:app}","b":"{url:app+3}","c":"{url:coding}/x","d":"{data}/y","e":"{addr}","f":"{url:nobody+2}"}`, 9000, "postgres://x", "/d", urls)
	want := `{"a":"http://127.0.0.1:8200","b":"http://127.0.0.1:8203","c":"http://127.0.0.1:8096/x","d":"/d/y","e":"127.0.0.1:9000","f":""}`
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestOccupied(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if got := occupied(port, 1); got != port {
		t.Errorf("another program holds %d, and the answer is %d", port, got)
	}
	time.AfterFunc(300*time.Millisecond, func() { _ = l.Close() })
	if got := occupied(port, 1); got != 0 {
		t.Errorf("the address was given up, and the answer is %d", got)
	}
}
