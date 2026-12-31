package hold

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOneAtATime(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.lock")
	l, err := Take(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Take(p); !errors.Is(err, ErrHeld) {
		t.Errorf("taken twice: %v", err)
	}
	l.Release()
	l.Release()
	if _, err := os.Stat(p); err == nil {
		t.Error("left behind")
	}
	if l, err = Take(p); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, []byte("1 elsewhere 5"), 0o600) // somebody else's by now
	l.Release()
	if _, err := os.Stat(p); err != nil {
		t.Error("removed another program's lock")
	}
}

func TestDeadLocks(t *testing.T) {
	host, _ := os.Hostname()
	gone := exec.Command(os.Args[0], "-test.run", "^$")
	if err := gone.Run(); err != nil {
		t.Skip(err)
	}
	for _, c := range []struct {
		name, mark string
		age        time.Duration
		free       bool
	}{
		{"a program that died", fmt.Sprintf("%d %s 1-1", gone.Process.Pid, host), 0, true},
		{"the older way to write it", fmt.Sprint(gone.Process.Pid), 0, true},
		{"a program that runs", fmt.Sprintf("%d %s 1-1", os.Getppid(), host), 48 * time.Hour, false},
		{"our own number, from before a restart", fmt.Sprintf("%d %s 1-1", os.Getpid(), host), 0, true},
		{"another machine that is busy", "7 elsewhere 1-1", time.Minute, false},
		{"another machine that is gone", "7 elsewhere 1-1", 3 * time.Minute, true},
		{"nobody's name, new", "", time.Minute, false},
		{"nobody's name, old", "", 2 * time.Hour, true},
	} {
		p := filepath.Join(t.TempDir(), "x.lock")
		os.WriteFile(p, []byte(c.mark), 0o600)
		then := time.Now().Add(-c.age)
		os.Chtimes(p, then, then)
		l, err := Take(p)
		if (err == nil) != c.free {
			t.Errorf("%s: %v", c.name, err)
		}
		if err == nil {
			l.Release()
		}
	}
}

func TestALivingLockIsTouched(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	l, err := Take(p)
	if err != nil {
		t.Fatal(err)
	}
	go l.live(5 * time.Millisecond)
	then := time.Now().Add(-time.Hour)
	os.Chtimes(p, then, then)
	time.Sleep(100 * time.Millisecond)
	if i, err := os.Stat(p); err != nil || time.Since(i.ModTime()) > time.Minute {
		t.Error("nobody touched it")
	}
	l.Release()
}

// Many programs find the same dead lock at once. Only one may have it.
func TestManyFindADeadLock(t *testing.T) {
	for range 200 {
		p := filepath.Join(t.TempDir(), "x.lock")
		os.WriteFile(p, []byte("999999999"), 0o600)
		var wg sync.WaitGroup
		var in, most, got atomic.Int32 // how many have it, had it at once, and had it at all
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				l, err := Take(p)
				if err != nil {
					return
				}
				got.Add(1)
				if n := in.Add(1); n > most.Load() {
					most.Store(n)
				}
				time.Sleep(time.Millisecond)
				in.Add(-1)
				l.Release()
			}()
		}
		wg.Wait()
		if most.Load() > 1 {
			t.Fatal("two had it at once")
		}
		if got.Load() == 0 {
			t.Fatal("nobody got it")
		}
	}
}
