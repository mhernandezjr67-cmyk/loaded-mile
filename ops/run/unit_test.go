package run

import (
	"context"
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
	}{{"works", []string{"version"}, "was added"}, {"fails", []string{"no-such-command"}, "could not"}} {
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
	}
}
