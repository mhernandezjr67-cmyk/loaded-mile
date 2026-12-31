// Package prove breaks things on purpose and checks that they recover. Every
// drill uses the real programs, a real database and made-up data.
package prove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/ops/alert"
	"loadedmile/ops/proc"
	"loadedmile/ops/run"
)

type drill struct {
	name, does string
	run        func(*field) (string, error)
}

var drills = []drill{
	{"real-parts", "Kill every real part in this repository, one after another", realParts},
	{"crash-a-part", "Kill a part while claims are being entered", crashPart},
	{"freeze-a-part", "Freeze a part so it runs but does not answer", freezePart},
	{"eat-the-memory", "Make a part take more and more memory while claims are being entered", eatMemory},
	{"kill-a-worker", "Kill the background worker", killWorker},
	{"take-its-address", "Let another program take the address of a part", takeAddress},
	{"part-that-keeps-crashing", "Crash the same part again and again", crashLoop},
	{"kill-the-database", "Kill PostgreSQL without warning while claims are being entered", killDatabase},
	{"kill-the-watchdog", "Kill the watchdog itself, then start it again", killWatchdog},
	{"pull-the-plug", "Cut the power at random moments, also during an update and a backup", pullThePlug},
	{"fill-the-disk", "Fill the disk to its limit", fillDisk},
	{"restore-a-backup", "Back up during work, destroy the data, restore it", restoreBackup},
	{"lose-the-computer", "Lose the whole computer, and start again from the second copy of the backups", loseComputer},
	{"damaged-backup", "Damage a backup, and try the wrong key", damagedBackup},
	{"good-update", "Install a good new version while claims are being entered", goodUpdate},
	{"bad-updates", "Install versions that crash, do not build, or break their tables", badUpdates},
	{"update-that-fails-later", "Install a version that passes its trial and fails once live", lateFailure},
	{"update-that-breaks-the-data", "Install a version whose table change the old version cannot use, and that then fails", dataUndo},
	{"new-keys", "Give every part a new password and new keys while claims are being entered", newKeys},
	{"private-details", "Make a part log a password and a patient, and put a secret in an update", privateDetails},
}

// field is the place a drill happens in: a repository of its own, a running
// system, a person's inbox, and a clerk who keeps entering claims.
type field struct {
	ctx   context.Context
	dir   string
	repo  string
	home  string // the real repository
	r     *run.Runner
	conf  run.Config
	inbox *inbox
	staff []*clerk
}

// story keeps the last things the watchdog said, so a failed drill can be understood.
type story struct {
	mu    sync.Mutex
	lines []string
}

var said story

func (s *story) add(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, time.Now().Format("15:04:05.0 ")+line)
	if len(s.lines) > 30 {
		s.lines = s.lines[1:]
	}
}

func (s *story) take() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := strings.Join(s.lines, "\n")
	s.lines = nil
	return t
}

type inbox struct {
	*httptest.Server
	mu  sync.Mutex
	got []alert.Alert
}

func newInbox() *inbox {
	b := &inbox{}
	b.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var a alert.Alert
		if json.NewDecoder(r.Body).Decode(&a) == nil {
			b.mu.Lock()
			b.got = append(b.got, a)
			b.mu.Unlock()
		}
	}))
	return b
}

func (b *inbox) find(words string) *alert.Alert {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.got {
		if strings.Contains(b.got[i].Title, words) {
			return &b.got[i]
		}
	}
	return nil
}

func (b *inbox) wait(words string, longest time.Duration) (*alert.Alert, error) {
	for end := time.Now().Add(longest); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if a := b.find(words); a != nil {
			return a, nil
		}
	}
	return nil, fmt.Errorf("no alert said %q", words)
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=drill", "-c", "user.email=drill@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
	b, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, b)
	}
	return strings.TrimSpace(string(b)), nil
}

func newField(ctx context.Context, repo string, dir string) (*field, error) {
	f := &field{ctx: ctx, home: repo, dir: dir, repo: filepath.Join(dir, "repo"), inbox: newInbox()}
	if err := os.CopyFS(f.repo, os.DirFS(filepath.Join(repo, "ops", "samples"))); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(f.repo, "ops"), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(filepath.Join(f.repo, "parts.json"), filepath.Join(f.repo, "ops", "parts.json")); err != nil {
		return nil, err
	}
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "version 1"}} {
		if _, err := git(f.repo, a...); err != nil {
			return nil, err
		}
	}
	c := run.Default(f.repo)
	c.Dir = filepath.Join(dir, "run")
	c.KeyFile, c.Backups = filepath.Join(c.Dir, "keys", "backup.key"), filepath.Join(c.Dir, "backups")
	c.Page = "127.0.0.1:0"
	c.Poll, c.StartMax, c.DownAfter, c.Slow, c.Trial, c.Watch = 250*time.Millisecond, 15*time.Second, 4*time.Second, 5*time.Second, time.Second, 4*time.Second
	c.BackupEvery, c.TestEvery = 0, 0
	c.Limit, c.Reserve = 2<<30, 32<<20
	c.Senders = []alert.Sender{alert.Webhook{URL: f.inbox.URL}}
	c.Say = func(s string) {
		said.add(s)
		if os.Getenv("LM_LOUD") != "" {
			fmt.Println("      ", s)
		}
	}
	f.conf = c
	return f, nil
}

// start brings version 1 up through the same update path a server uses.
func (f *field) start() error {
	var err error
	if f.r, err = run.Open(f.ctx, f.conf); err != nil {
		return err
	}
	if _, err := f.r.Listen(); err != nil {
		return err
	}
	f.r.Guard()
	if _, err := f.r.Update(f.ctx, "main"); err != nil {
		return err
	}
	return f.r.Settle(f.ctx, 20*time.Second)
}

func (f *field) close() {
	for _, c := range f.staff {
		c.goHome()
	}
	if f.r != nil {
		_ = f.r.Close()
	}
	f.inbox.Close()
}

func (f *field) part(name string) (run.PartStatus, error) {
	for _, p := range f.r.Status().Parts {
		if p.Name == name {
			return p, nil
		}
	}
	return run.PartStatus{}, fmt.Errorf("%s is not there", name)
}

// kill ends a part's whole group at once, as a crash would.
func (f *field) kill(name string) error {
	p, err := f.part(name)
	if err != nil {
		return err
	}
	pr, err := os.FindProcess(p.Pid)
	if err != nil || p.Pid == 0 {
		return fmt.Errorf("%s has no process", name)
	}
	return pr.Kill()
}

// until waits for a part to be working in a new process.
func (f *field) until(name string, oldPid int, longest time.Duration) (time.Duration, error) {
	start := time.Now()
	for time.Since(start) < longest {
		if p, err := f.part(name); err == nil && p.State == run.Well && p.Pid != oldPid && p.Pid != 0 {
			return time.Since(start), nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	p, _ := f.part(name)
	return 0, fmt.Errorf("%s was not back within %s (%s, %s)", name, longest, p.State, p.Why)
}

// clerk keeps entering claims and remembers each one the software said it saved.
type clerk struct {
	f     *field
	stop  chan struct{}
	done  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	saved []string
	tries atomic.Int64
}

var clerks atomic.Int64

func (f *field) hire() *clerk {
	c := &clerk{f: f, stop: make(chan struct{}), done: make(chan struct{})}
	f.staff = append(f.staff, c)
	who := clerks.Add(1)
	page := ""
	if p, err := f.part("frontdesk"); err == nil {
		page = p.Page
	}
	client := &http.Client{Timeout: 2 * time.Second}
	go func() {
		defer close(c.done)
		for n := 0; ; {
			select {
			case <-c.stop:
				return
			default:
			}
			id := fmt.Sprintf("LM-%d-%06d", who, n)
			c.tries.Add(1)
			resp, err := client.Post(page+"claims/"+id, "", nil)
			if err == nil {
				_ = resp.Body.Close()
			}
			if err == nil && resp.StatusCode == http.StatusCreated {
				c.mu.Lock()
				c.saved = append(c.saved, id)
				c.mu.Unlock()
				n++
				time.Sleep(2 * time.Millisecond)
				continue
			}
			time.Sleep(25 * time.Millisecond) // same claim again, as a careful program would
		}
	}()
	return c
}

func (c *clerk) goHome() { c.once.Do(func() { close(c.stop) }); <-c.done }

func (c *clerk) count() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.saved) }

// leave stops the clerk and checks that every claim it was told was saved is
// there exactly once.
func (c *clerk) leave() (int, error) {
	c.goHome()
	have, err := c.f.claims()
	if err != nil {
		return 0, err
	}
	lost := 0
	for _, id := range c.saved {
		if have[id] != 1 {
			lost++
		}
	}
	if lost > 0 {
		return len(c.saved), fmt.Errorf("%d of %d saved claims are missing or doubled", lost, len(c.saved))
	}
	return len(c.saved), nil
}

func (f *field) claims() (map[string]int, error) {
	p, err := f.part("frontdesk")
	if err != nil {
		return nil, err
	}
	var last error
	for range 100 {
		resp, err := http.Get(p.Page + "claims")
		if err == nil && resp.StatusCode == http.StatusOK {
			var ids []string
			err = json.NewDecoder(resp.Body).Decode(&ids)
			resp.Body.Close()
			out := map[string]int{}
			for _, id := range ids {
				out[id]++
			}
			return out, err
		}
		last = err
		if err == nil {
			last = errors.New(resp.Status)
			resp.Body.Close()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, last
}

func pause(d time.Duration) { time.Sleep(d) }

func short(d time.Duration) string { return d.Round(10 * time.Millisecond).String() }

// version commits a new version of the front desk and returns its id.
func (f *field) version(n, fault string, more map[string]string) (string, error) {
	body := fmt.Sprintf("package main\n\nconst (\n\tversion = %q\n\tfault   = %q\n)\n", n, fault)
	files := map[string]string{"frontdesk/version.go": body}
	for k, v := range more {
		files[k] = v
	}
	for k, v := range files {
		p := filepath.Join(f.repo, filepath.FromSlash(k))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			return "", err
		}
	}
	if _, err := git(f.repo, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := git(f.repo, "commit", "-q", "-m", "version "+n); err != nil {
		return "", err
	}
	return git(f.repo, "rev-parse", "HEAD")
}

// back returns the repository to a good state, so faults do not add up.
func (f *field) back(sha string) error {
	_, err := git(f.repo, "reset", "-q", "--hard", sha)
	return err
}

func (f *field) says(want string) error {
	p, err := f.part("frontdesk")
	if err != nil {
		return err
	}
	resp, err := http.Get(p.Page)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "version "+want+".") {
		return fmt.Errorf("expected version %s to be running, but the page says %q", want, b)
	}
	return nil
}

// Result is what one drill showed.
type Result struct {
	Name, Does, Found, Err string
	Took                   time.Duration
	Skipped                bool
}

type skip string

func (s skip) Error() string { return string(s) }

// Run does the drills and writes the report.
func Run(ctx context.Context, repo, only, report string) error {
	var out []Result
	failed := 0
	fmt.Println("Breaking things on purpose, with made-up data only.")
	for _, d := range drills {
		if !strings.Contains(d.name, only) {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		start := time.Now()
		said.take()
		found, err := one(ctx, repo, d)
		res := Result{Name: d.name, Does: d.does, Found: found, Took: time.Since(start)}
		mark := "ok  "
		var s skip
		if errors.As(err, &s) {
			res.Skipped, res.Found, mark = true, string(s), "skip"
		} else if err != nil {
			res.Err, mark = err.Error(), "FAIL"
			failed++
		}
		out = append(out, res)
		fmt.Printf("%s %s: %s%s\n", mark, d.does, res.Found, res.Err)
		if res.Err == "" {
			continue
		}
		t := said.take()
		fmt.Println(t)
		if os.Getenv("GITHUB_ACTIONS") != "" { // shown beside the commit, without opening the log
			fmt.Printf("::error title=%s::%s\n", d.name, strings.NewReplacer("%", "%25", "\r", "", "\n", "%0A").Replace(res.Err+"\n"+t))
		}
	}
	if len(out) == 0 {
		return fmt.Errorf("no drill is called %q", only)
	}
	if report != "" {
		if err := os.WriteFile(report, []byte(markdown(out)), 0o644); err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d drills failed", failed, len(out))
	}
	fmt.Printf("Every drill passed (%d).\n", len(out))
	return nil
}

func one(ctx context.Context, repo string, d drill) (found string, err error) {
	dir, err := os.MkdirTemp("", "lm-prove-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // the database user has to pass through
		return "", err
	}
	f, err := newField(ctx, repo, dir)
	if err != nil {
		return "", err
	}
	defer f.close()
	return d.run(f)
}

func markdown(out []Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Proof\n\nWritten by `ops prove` on %s, on %s with %d processors. Every drill used the real programs, a real PostgreSQL and made-up claims. Run it again with `go run . prove` in this folder.\n\n| What was done | What happened | Result |\n|---|---|---|\n", time.Now().UTC().Format("2006-01-02"), runtime.GOOS, runtime.NumCPU())
	for _, r := range out {
		word := "Passed"
		if r.Skipped {
			word = "Not run here"
		} else if r.Err != "" {
			word = "**Failed**: " + r.Err
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", r.Does, r.Found, word)
	}
	b.WriteString("\nThe timings come from settings made for testing, which check parts four times a second. With the normal settings a crash is still noticed at once, and a frozen part after about 6 seconds.\n")
	return b.String()
}

func freeze(pid int) error {
	if !proc.CanFreeze {
		return skip("Windows cannot freeze a program this way")
	}
	return proc.Freeze(pid)
}
