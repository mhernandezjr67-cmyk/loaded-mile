// Package hold lets one program at a time use a file. The lock is a small file next
// to it. One left behind by a program that died, or by a machine that is gone, does
// not count.
package hold

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrHeld says that another program is using the file.
var ErrHeld = errors.New("another program is using it")

// A running program touches its lock every beat. A lock from another machine that
// nobody touched for silent is dead. One that says nothing about its owner, from an
// older version, is dead after an hour.
var (
	beat   = 20 * time.Second
	silent = 2 * time.Minute
	old    = time.Hour
)

// Lock is a held file.
type Lock struct {
	path, mark string
	stop       chan struct{}
	once       sync.Once
}

var (
	mu    sync.Mutex
	mine  = map[string]bool{} // marks of this program that are in use
	count int
)

// Take makes the lock file at path, or fails with ErrHeld.
func Take(path string) (*Lock, error) {
	host, _ := os.Hostname()
	mu.Lock()
	count++
	mark := fmt.Sprintf("%d %s %d-%d", os.Getpid(), strings.Join(strings.Fields(host), "_"), time.Now().UnixNano(), count)
	mine[mark] = true // before the file is there, so that no other part of this program takes it for dead
	mu.Unlock()
	drop := func(err error) (*Lock, error) {
		mu.Lock()
		delete(mine, mark)
		mu.Unlock()
		return nil, err
	}
	for range 3 {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = f.WriteString(mark)
			if err = errors.Join(err, f.Close()); err != nil {
				os.Remove(path)
				return drop(err)
			}
			l := &Lock{path: path, mark: mark, stop: make(chan struct{})}
			go l.live(beat)
			return l, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return drop(err)
		}
		if !clear(path, host) {
			break
		}
	}
	return drop(ErrHeld)
}

// clear removes a dead lock. Several programs may find it at once, and a slow one must
// not remove what a fast one has just made, so only one at a time may look and remove.
func clear(path, host string) bool {
	guard := path + ".check"
	g, err := os.OpenFile(guard, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if i, e := os.Stat(guard); e == nil && time.Since(i.ModTime()) > time.Minute {
			os.Remove(guard) // its program died within that instant
		}
		return false
	}
	g.Close()
	defer os.Remove(guard)
	is, err := os.ReadFile(path)
	if err != nil {
		return errors.Is(err, os.ErrNotExist) // it has just gone
	}
	if !dead(path, string(is), host) {
		return false
	}
	// Its owner may have finished while we were judging, and the next one begun. An
	// owner removes its file before it stops counting as alive, so the same words
	// still being there means that nobody is coming back for it.
	if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, is) {
		return errors.Is(err, os.ErrNotExist)
	}
	return os.Remove(path) == nil
}

func (l *Lock) live(beat time.Duration) {
	t := time.NewTicker(beat)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case now := <-t.C:
			os.Chtimes(l.path, now, now)
		}
	}
}

// Release lets the next program in. It leaves a lock alone that is no longer its own.
func (l *Lock) Release() {
	if l == nil {
		return // a state that was never on the disk has no lock
	}
	l.once.Do(func() {
		close(l.stop)
		if is, err := os.ReadFile(l.path); err == nil && string(is) == l.mark {
			os.Remove(l.path)
		}
		mu.Lock()
		delete(mine, l.mark)
		mu.Unlock()
	})
}

func dead(path, mark, host string) bool {
	age := time.Duration(0)
	if i, err := os.Stat(path); err == nil {
		age = time.Since(i.ModTime())
	}
	words := strings.Fields(mark)
	pid := 0
	if len(words) > 0 {
		pid, _ = strconv.Atoi(words[0])
	}
	switch {
	case pid <= 0:
		return age > old
	case len(words) > 1 && words[1] != strings.Join(strings.Fields(host), "_"):
		return age > silent
	case pid == os.Getpid(): // an earlier program had the same number, unless it is us
		mu.Lock()
		defer mu.Unlock()
		return !mine[mark]
	}
	return !running(pid)
}

func running(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return true // FindProcess already failed when there is none
	}
	// Inside a container a dead program can stay listed until its parent looks.
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		if i := bytes.LastIndexByte(raw, ')'); i > 0 && len(raw) > i+2 && raw[i+2] == 'Z' {
			return false
		}
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, os.ErrPermission)
}
