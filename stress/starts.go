package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A copy of a running program, started again with other settings.
type again struct {
	name string
	cmd  []string
	env  []string
	cwd  string
	port string // its own address, as it stands in cmd and env

	before string // its last words before it was asked to stop

	out  bytes.Buffer
	lock sync.Mutex
}

func (a *again) Write(b []byte) (int, error) {
	a.lock.Lock()
	defer a.lock.Unlock()
	if a.out.Len() < 1<<20 {
		a.out.Write(b)
	}
	return len(b), nil
}

func (a *again) last() string {
	a.lock.Lock()
	defer a.lock.Unlock()
	l := strings.Split(strings.TrimSpace(a.out.String()), "\n")
	s := l[len(l)-1]
	return s[:min(len(s), 180)]
}

// first reads from the computer how a running program was started.
func first(name string, pid int, url string) (*again, error) {
	dir := fmt.Sprintf("/proc/%d/", pid)
	cmd, err := os.ReadFile(dir + "cmdline")
	if err != nil {
		return nil, errors.New("this looks into /proc, so it works on Linux only, on the computer where ops runs")
	}
	env, err := os.ReadFile(dir + "environ")
	if err != nil {
		return nil, err
	}
	cwd, err := os.Readlink(dir + "cwd")
	if err != nil {
		return nil, err
	}
	_, port, err := net.SplitHostPort(strings.Trim(strings.TrimPrefix(url, "http://"), "/"))
	if err != nil {
		return nil, err
	}
	split := func(b []byte) []string { return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00") }
	return &again{name: name, cmd: split(cmd), env: split(env), cwd: cwd, port: port}, nil
}

var databaseAt = regexp.MustCompile(`(postgres(?:ql)?://[^@/ ]*@)[^/]+`)

// change gives a copy that listens at another port, and finds no database if none is true.
func (a *again) change(port string, none bool) *again {
	b := &again{name: a.name, cwd: a.cwd, port: port}
	for _, x := range a.cmd {
		b.cmd = append(b.cmd, strings.ReplaceAll(x, ":"+a.port, ":"+port))
	}
	for _, x := range a.env {
		k, v, _ := strings.Cut(x, "=")
		if k == "PORT" || strings.HasSuffix(k, "ADDR") {
			v = strings.ReplaceAll(v, a.port, port)
		}
		if none {
			v = databaseAt.ReplaceAllString(v, "${1}127.0.0.1:1")
			if k == "PGPORT" {
				v = "1"
			}
		}
		b.env = append(b.env, k+"="+v)
	}
	return b
}

// run starts it. It asks the program to stop after a while, and gives how it ended.
// ended is false when it was still working then. slow is how long it took to stop.
func (a *again) run(ctx context.Context, ask time.Duration) (ended bool, code int, slow time.Duration, err error) {
	defer func() { // what it says after it was asked to stop does not count
		if a.before == "" {
			a.before = a.last()
		}
	}()
	c := exec.CommandContext(ctx, a.cmd[0], a.cmd[1:]...)
	c.Env, c.Dir, c.Stdout, c.Stderr = a.env, a.cwd, a, a
	if err := c.Start(); err != nil {
		return false, 0, 0, err
	}
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	select {
	case <-done:
		return true, c.ProcessState.ExitCode(), 0, nil
	case <-time.After(ask):
	}
	start := time.Now()
	a.before = a.last()
	_ = c.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(25 * time.Second):
		_ = c.Process.Kill()
		<-done
	}
	return false, c.ProcessState.ExitCode(), time.Since(start), nil
}

// starts begins every program again, beside the one that runs, when something is wrong: its address
// is taken, there is no database, or it is told to stop while it is still getting ready.
func starts(ctx context.Context, page string, only []string) error {
	now, err := look(ctx, page)
	if err != nil {
		return err
	}
	var list []*again
	for _, p := range now.Parts {
		if p.Pid == 0 || !strings.HasPrefix(p.Page, "http://127.0.0.1:") || len(only) > 0 && !slices.Contains(only, p.Name) {
			continue
		}
		a, err := first(p.Name, p.Pid, p.Page)
		if err != nil {
			return err
		}
		list = append(list, a)
	}
	var lock sync.Mutex
	bad := map[string][]string{}
	note := func(a *again, f string, x ...any) {
		lock.Lock()
		defer lock.Unlock()
		bad[a.name] = append(bad[a.name], fmt.Sprintf(f, x...))
	}
	each := func(what string, f func(a *again)) {
		fmt.Println(what)
		var wg sync.WaitGroup
		room := make(chan bool, 6)
		for _, a := range list {
			wg.Go(func() {
				room <- true
				defer func() { <-room }()
				if ctx.Err() == nil {
					f(a)
				}
			})
		}
		wg.Wait()
	}
	each("Its address is taken", func(a *again) {
		b := a.change(a.port, false)
		switch ended, code, _, err := b.run(ctx, 20*time.Second); {
		case err != nil:
			note(a, "could not be started: %v", err)
		case !ended:
			note(a, "its address is taken, and it neither ends nor says so. Its last words: %s", b.before)
		case code == 0:
			note(a, "its address is taken, and it ends as if all were well")
		case b.before == "":
			note(a, "its address is taken, and it ends without a word")
		}
	})
	port := func() string { // some programs take the next four ports as well
		for {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return "0"
			}
			_, p, _ := net.SplitHostPort(l.Addr().String())
			l.Close()
			return p
		}
	}
	each("There is no database", func(a *again) {
		if !slices.ContainsFunc(a.env, func(x string) bool { return databaseAt.MatchString(x) }) {
			return
		}
		b := a.change(port(), true)
		ended, code, slow, err := b.run(ctx, 20*time.Second)
		switch {
		case err != nil:
			note(a, "could not be started: %v", err)
		case ended && code == 0:
			note(a, "there is no database, and it ends as if all were well")
		case b.before == "":
			note(a, "there is no database, and it says nothing")
		case !ended && slow > 15*time.Second:
			note(a, "there is no database, and it takes %s to stop when told to", slow.Round(time.Second))
		}
	})
	for _, after := range []time.Duration{20 * time.Millisecond, 120 * time.Millisecond, 500 * time.Millisecond} {
		each("It is told to stop "+after.String()+" after its start", func(a *again) {
			b := a.change(port(), false)
			if _, _, slow, err := b.run(ctx, after); err != nil {
				note(a, "could not be started: %v", err)
			} else if slow > 15*time.Second {
				note(a, "told to stop %s after its start, it takes %s. Its last words: %s", after, slow.Round(time.Second), b.before)
			}
		})
	}
	for _, a := range list {
		for _, w := range bad[a.name] {
			fmt.Printf("%-20s %s\n", a.name, w)
		}
	}
	fmt.Printf("%d programs were started again in five ways\n", len(list))
	if len(bad) > 0 {
		return fmt.Errorf("%d programs did not end as they should", len(bad))
	}
	return nil
}
