package proc

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestIs(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux says")
	}
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	pid := cmd.Process.Pid
	for range 200 { // until the new program has taken the place of this one
		if Is(pid, "sleep") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !Is(pid, "sleep") || Is(pid, "postgres") {
		t.Error("a living program was not told apart by its name")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	for range 200 { // dead, and nobody has asked for its last word yet
		if !Is(pid, "sleep") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if Is(pid, "sleep") {
		t.Error("a program that has ended counts as living")
	}
	_ = cmd.Wait()
	if Is(1<<30, "sleep") || Is(os.Getpid(), "postgres") {
		t.Error("nobody, or this test, counts as PostgreSQL")
	}
}
