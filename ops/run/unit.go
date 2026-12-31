package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/ops/alert"
	"loadedmile/ops/leaks"
	"loadedmile/ops/parts"
	"loadedmile/ops/pg"
	"loadedmile/ops/proc"
)

// State is how a part is doing, in the words the status page uses.
type State string

// States of a part.
const (
	Starting State = "starting"
	Well     State = "working"
	Unwell   State = "not answering"
	Down     State = "down"
	Stopped  State = "stopped"
	Broken   State = "cannot start"
)

// unit is one program being kept alive.
type unit struct {
	parts.Process
	bin, dir string
	env      []string
	port     int
	log      *leaks.Log

	mu       sync.Mutex
	state    State
	why      string
	pid      int
	path     string                      // the page that proved it is working
	loose    bool                        // it answers, but has no page we know, so any answer without an error counts
	share    func(context.Context) error // lets it use roles other parts made
	bare     bool                        // no page to check, so only the process is watched
	since    time.Time
	restarts int
	fails    []time.Time
	stop     context.CancelFunc
	done     chan struct{}
	asks     func(name string) bool

	gate                *unit // the sign-in, when it has to make a key for this part
	serviceKey, keyFile string
	after               []*unit // parts it asks things of, which get a head start
	sampled             string  // the file that says made-up data is in; empty when none is wanted
}

func (u *unit) set(s State, why string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state != s {
		u.since = time.Now()
	}
	u.state, u.why = s, why
}

func (u *unit) now() (State, int) { u.mu.Lock(); defer u.mu.Unlock(); return u.state, u.pid }

// Only these pass from our own surroundings into a part, so the keys and
// passwords this program holds do not leak into every part.
var passOn = []string{"PATH", "HOME", "USER", "LANG", "LC_ALL", "TZ", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "SystemRoot", "SYSTEMDRIVE", "SystemDrive", "WINDIR", "windir", "COMSPEC", "ComSpec", "APPDATA", "LOCALAPPDATA", "USERPROFILE", "PATHEXT", "NUMBER_OF_PROCESSORS", "SSL_CERT_FILE", "SSL_CERT_DIR"}

func baseEnv() []string {
	var out []string
	for _, k := range passOn {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// fill puts real values into {port}, {addr}, {db}, {data}, {url:part} and {url:part+1}.
func fill(s string, port int, db, data string, urls map[string]string) string {
	s = strings.NewReplacer("{port}", strconv.Itoa(port), "{addr}", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), "{db}", db, "{data}", data).Replace(s)
	for k, v := range urls {
		s = strings.ReplaceAll(s, "{url:"+k+"}", v)
	}
	// A part with several ports in a row: {url:app+3} is its fourth page.
	return nextPort.ReplaceAllStringFunc(s, func(m string) string {
		f := nextPort.FindStringSubmatch(m)
		at, more := urls[f[1]], 0
		i := strings.LastIndexByte(at, ':')
		if i < 0 {
			return ""
		}
		first, err := strconv.Atoi(at[i+1:])
		if more, _ = strconv.Atoi(f[2]); err != nil {
			return ""
		}
		return at[:i+1] + strconv.Itoa(first+more)
	})
}

var nextPort = regexp.MustCompile(`\{url:([a-z0-9_-]+)\+(\d)\}`)

// partEnv is what every part is told: its database, its port and where the others are.
func partEnv(p parts.Process, port int, db, data string, urls map[string]string, extra ...string) []string {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	env := append(baseEnv(), "DATABASE_URL="+db, "PORT="+strconv.Itoa(port), "ADDR="+addr, "LISTEN_ADDR="+addr, "HTTP_ADDR="+addr, "DATA_DIR="+data)
	if u, err := url.Parse(db); err == nil {
		pass, _ := u.User.Password()
		env = append(env, "PGHOST="+u.Hostname(), "PGPORT="+u.Port(), "PGUSER="+u.User.Username(), "PGPASSWORD="+pass, "PGDATABASE="+strings.TrimPrefix(u.Path, "/"))
		if m := u.Query().Get("sslmode"); m != "" {
			env = append(env, "PGSSLMODE="+m)
		}
	}
	for k, v := range urls {
		env = append(env, strings.ToUpper(strings.ReplaceAll(k, "-", "_"))+"_URL="+v)
	}
	env = append(env, extra...)
	for k, v := range p.Env {
		env = append(env, k+"="+fill(v, port, db, data, urls))
	}
	return env
}

// prepare runs the part's setup command, if it has one, and once in its life
// the command that fills it with made-up data.
func (u *unit) prepare(ctx context.Context, longest time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, longest)
	defer cancel()
	run := func(args []string, out io.Writer) error {
		once := func() error {
			cmd := exec.CommandContext(ctx, u.bin, args...)
			cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = u.dir, u.env, out, u.log, 2*time.Second
			return cmd.Run()
		}
		err := once()
		if err != nil && u.share != nil && u.share(ctx) == nil {
			err = once() // it may have needed a role that another part made first
		}
		if err != nil {
			return fmt.Errorf("%s: %w. Its log has the reason", strings.Join(args, " "), err)
		}
		return nil
	}
	if u.gate != nil {
		if err := u.fetchKey(ctx); err != nil {
			return err
		}
	}
	if len(u.Setup) > 0 {
		if err := run(u.Setup, u.log); err != nil {
			return err
		}
	}
	if u.sampled == "" {
		return nil
	}
	if _, err := os.Stat(u.sampled); err == nil {
		return nil
	}
	// Without the made-up data the part still works, so a failure here is only in its log.
	// Some parts print the logins of their made-up people once. That is no slip to
	// warn a person about, and logs hide passwords, so what is said goes here only.
	words, said := "Made-up data was added when this part first started for testing.\n", &strings.Builder{}
	err := run(u.Sample, said)
	fmt.Fprintln(u.log, "made-up data for testing: what was said about it is in", u.sampled)
	if said.Len() > 0 && said.Len() < 1<<16 {
		words += "It said:\n\n" + said.String()
	}
	if err != nil {
		fmt.Fprintln(u.log, "the made-up data was not added:", err)
		words = "Made-up data could not be added. The log has the reason. Delete this file to try again.\n"
	}
	return os.WriteFile(u.sampled, []byte(words), 0o600)
}

// fetchKey has the gate make a key for this part, once, and keeps it.
func (u *unit) fetchKey(ctx context.Context) error {
	have := func(e string) bool { return strings.HasPrefix(e, u.serviceKey+"=") }
	if slices.ContainsFunc(u.env, have) {
		return nil
	}
	key, err := os.ReadFile(u.keyFile)
	if err != nil {
		out, _, err := u.gate.command(ctx, "service-key", u.Name)
		if err != nil {
			return fmt.Errorf("the sign-in made no key for it: %w", err)
		}
		w := strings.Fields(string(out))
		if len(w) == 0 || len(w[len(w)-1]) < 16 {
			return errors.New("the sign-in printed no key for it")
		}
		key = []byte(w[len(w)-1])
		if err := os.WriteFile(u.keyFile, key, 0o600); err != nil {
			return err
		}
	}
	u.env = append(u.env, u.serviceKey+"="+string(key))
	return nil
}

// command runs one of the part's own commands with its settings. What it prints
// goes to whoever asked and to no log, because it can be a key or a link.
func (u *unit) command(ctx context.Context, args ...string) (out, notes []byte, err error) {
	var a, b bytes.Buffer
	cmd := exec.CommandContext(ctx, u.bin, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay, cmd.Stdout, cmd.Stderr = u.dir, u.env, 2*time.Second, &a, &b
	if err = cmd.Run(); err != nil {
		err = fmt.Errorf("%w: %s", err, shortened(b.Bytes()))
	}
	return a.Bytes(), b.Bytes(), err
}

// Command runs a command of one part, for a person at the keyboard.
func (r *Runner) Command(ctx context.Context, part string, args []string) ([]byte, error) {
	for _, u := range r.live() {
		if u.Name == part {
			ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
			defer stop()
			r.say("Running a command of %s for a person", part)
			out, notes, err := u.command(ctx, args...)
			return append(out, notes...), err
		}
	}
	return nil, fmt.Errorf("%s is not one of the parts that are running", part)
}

// launch starts the program once. The returned channel closes when it has ended.
func (u *unit) launch() (*exec.Cmd, chan struct{}, error) {
	cmd := exec.Command(u.bin, u.Args...)
	cmd.Dir, cmd.Env = u.dir, u.env
	cmd.Stdout, cmd.Stderr = u.log, u.log
	cmd.WaitDelay = 2 * time.Second // do not wait for a grandchild that kept the log open
	proc.Group(cmd)
	started := make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		// On Linux a program is tied to the thread that started it, so that
		// thread has to stay for as long as the program runs.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err == nil {
			_ = cmd.Wait()
		}
		close(exited)
	}()
	if err := <-started; err != nil {
		return nil, nil, err
	}
	return cmd, exited, nil
}

var usualPages = []string{"/healthz", "/health", "/readyz", "/livez", "/api/health", "/"}

var checker = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (u *unit) get(ctx context.Context, path string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", u.port, path), nil)
	if err != nil {
		return 0, err
	}
	resp, err := checker.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	return resp.StatusCode, nil
}

func good(code int) bool { return code/100 == 2 || code/100 == 3 || code == 401 || code == 403 }

var errNoPage = errors.New("it has not opened its port")

// check asks the part whether it is well. While no page is known it looks for one.
func (u *unit) check(ctx context.Context) error {
	if u.Worker {
		return nil
	}
	if p := u.page(); p != "" {
		code, err := u.get(ctx, p)
		if err != nil {
			return errors.New("no answer")
		}
		if u.anyAnswer() && code < 500 {
			return nil
		}
		if !good(code) {
			return fmt.Errorf("%s answered %d", p, code)
		}
		return nil
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(u.port)), time.Second)
	if err != nil {
		return errNoPage
	}
	c.Close()
	last, answered := errors.New("no page answers"), false
	for _, p := range usualPages {
		code, err := u.get(ctx, p)
		if err == nil && good(code) {
			u.mu.Lock()
			u.path = p
			u.mu.Unlock()
			return nil
		}
		answered = answered || err == nil
		if err == nil && code >= 500 {
			last = fmt.Errorf("%s answered %d", p, code)
			return last // it has a health page, and the page says no
		}
	}
	if answered {
		u.mu.Lock()
		u.path, u.loose = "/", true
		u.mu.Unlock()
		return nil
	}
	return last
}

func (u *unit) anyAnswer() bool { u.mu.Lock(); defer u.mu.Unlock(); return u.loose }

func (u *unit) page() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.Health != "" {
		return u.Health
	}
	return u.path
}

// ready waits until the part answers. bare is true when it never opened a port,
// which is normal for a part that only works in the background.
func (u *unit) ready(ctx context.Context, exited <-chan struct{}, longest time.Duration) (bare bool, err error) {
	if u.Worker {
		select { // it has to survive its first moments
		case <-exited:
			return false, errors.New("it stopped as soon as it started")
		case <-time.After(min(1500*time.Millisecond, longest)):
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	end, quiet := time.Now().Add(longest), time.Now().Add(min(20*time.Second, longest/2))
	for {
		err := u.check(ctx)
		if err == nil {
			return false, nil
		}
		if u.Health == "" && errors.Is(err, errNoPage) && time.Now().After(quiet) {
			return true, nil
		}
		if time.Now().After(end) {
			return false, err
		}
		select {
		case <-exited:
			return false, errors.New("it stopped while starting")
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func gap(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return count(int(d/time.Minute), "minute")
	}
	return count(int(d.Seconds()), "second")
}

func exitWords(cmd *exec.Cmd) string {
	if cmd.ProcessState == nil {
		return "it stopped"
	}
	if c := cmd.ProcessState.ExitCode(); c >= 0 {
		return fmt.Sprintf("it stopped with exit code %d", c)
	}
	return "it was ended by the system (" + cmd.ProcessState.String() + ")"
}

// keep runs one part until ctx ends, restarting it whenever it stops or hangs.
func (r *Runner) keep(ctx context.Context, u *unit) {
	defer close(u.done)
	key, wait := "part:"+u.Name, 250*time.Millisecond
	var broke time.Time // when the current trouble began
	r.queue(ctx, u)
	first := true
	for ctx.Err() == nil {
		if !first {
			u.mu.Lock()
			u.restarts++
			u.mu.Unlock()
		}
		first = false
		began, worked := time.Now(), false
		reason := r.once(ctx, u, func() {
			wait, worked = 250*time.Millisecond, true
			if !broke.IsZero() {
				took := time.Since(broke).Round(100 * time.Millisecond)
				if r.desk.IsOpen(key) {
					r.desk.Clear(key, fmt.Sprintf("%s is working again after %s", u.Name, took))
				} else {
					r.desk.Tell(key, fmt.Sprintf("%s failed and was restarted", u.Name), fmt.Sprintf("It was working again after %s", took))
				}
				r.say("%s is working again after %s", u.Name, took)
				broke = time.Time{}
			}
		})
		if ctx.Err() != nil {
			break
		}
		now := time.Now()
		if broke.IsZero() {
			broke = now
			if !worked {
				broke = began // a start that never finished counts from its beginning
			}
		}
		u.mu.Lock()
		u.fails = slices.DeleteFunc(append(u.fails, now), func(t time.Time) bool { return now.Sub(t) > 10*time.Minute })
		n := len(u.fails)
		u.mu.Unlock()
		r.say("%s: %s. Restarting it", u.Name, reason)
		if n >= 5 {
			wait = r.Slow
			u.set(Down, reason)
			r.desk.Raise(key, alert.Critical, u.Name+" keeps failing", fmt.Sprintf("It failed %d times in 10 minutes; the last time %s. It is still tried every %s. The other parts keep running", n, reason, gap(r.Slow)))
		} else if now.Sub(broke) > r.DownAfter {
			u.set(Down, reason)
			r.desk.Raise(key, alert.Critical, u.Name+" is down", "Restarting has not helped: "+reason)
		} else {
			u.set(Starting, reason)
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, r.Slow)
	}
	u.set(Stopped, "")
}

// queue lets the parts this one asks things of start first. It never waits
// long: every part has to cope with another one being away.
func (r *Runner) queue(ctx context.Context, u *unit) {
	for end := time.Now().Add(min(20*time.Second, r.StartMax/2)); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
		if !slices.ContainsFunc(u.after, func(o *unit) bool { s, _ := o.now(); return s != Well }) {
			return
		}
	}
}

// once runs the part a single time and says why it ended.
func (r *Runner) once(ctx context.Context, u *unit, working func()) (why string) {
	u.set(Starting, "")
	if err := u.prepare(ctx, r.StartMax); err != nil {
		return "it could not prepare its database: " + plain(err)
	}
	// Asked first, because the other program would also answer for this one.
	if by := occupied(u.port, max(1, u.Ports)); by != 0 && !u.Worker {
		return fmt.Sprintf("another program on this computer uses its address, 127.0.0.1:%d. End that program, or stop everything and start it again, which gives the part a new address", by)
	}
	cmd, exited, err := u.launch()
	if err != nil {
		return "it could not be started: " + plain(err)
	}
	u.mu.Lock()
	u.pid = cmd.Process.Pid
	u.mu.Unlock()
	proc.FirstToGo(cmd.Process.Pid)
	greedy := make(chan int64, 1)
	go r.weigh(cmd.Process.Pid, exited, greedy)
	defer func() {
		proc.Stop(cmd, exited, 8*time.Second)
		u.mu.Lock()
		u.pid = 0
		u.mu.Unlock()
	}()
	bare, err := u.ready(ctx, exited, r.StartMax)
	if err != nil {
		select {
		case n := <-greedy:
			return tooMuch(n, r.Memory)
		case <-exited:
			return exitWords(cmd)
		default:
			return "it did not become ready: " + plain(err)
		}
	}
	u.mu.Lock()
	u.bare = bare
	u.mu.Unlock()
	u.set(Well, "")
	working()
	tick := time.NewTicker(r.Poll)
	defer tick.Stop()
	for misses := 0; ; {
		select {
		case <-ctx.Done():
			return "it was asked to stop"
		case n := <-greedy:
			return tooMuch(n, r.Memory)
		case <-exited:
			select {
			case n := <-greedy: // it was ended for this, which can be seen first
				return tooMuch(n, r.Memory)
			default:
				return exitWords(cmd)
			}
		case <-tick.C:
			if bare {
				continue
			}
			err := u.check(ctx)
			if err == nil {
				misses = 0
				u.set(Well, "")
				continue
			}
			if ctx.Err() != nil || !r.dbUp.Load() {
				misses = 0 // restarting it would not bring the database back
				u.set(Unwell, "waiting for the database")
				continue
			}
			misses++
			u.set(Unwell, err.Error())
			if misses >= 3 {
				// Ask the database directly first, and give parts time to find it
				// again after it was away: they are fine, it was not.
				if r.srv.Ping(ctx) != nil || time.Since(time.UnixMilli(r.dbBack.Load())) < 10*time.Second {
					misses = 0
					continue
				}
				proc.Kill(cmd)
				return "it stopped answering (" + err.Error() + ")"
			}
		}
	}
}

// weigh looks at a part's memory twice a second, because a bad file can fill a
// computer in a few seconds. A part over its limit is ended at once, so the
// others and the database keep theirs.
func (r *Runner) weigh(pid int, exited <-chan struct{}, greedy chan<- int64) {
	if r.Memory <= 0 {
		return
	}
	tick := time.NewTicker(min(500*time.Millisecond, r.Poll))
	defer tick.Stop()
	for {
		select {
		case <-exited:
			return
		case <-tick.C:
			n, ok := proc.Memory(pid)
			if ok && n > r.Memory {
				greedy <- n
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
				return
			}
		}
	}
}

func tooMuch(n, limit int64) string {
	return fmt.Sprintf("it held %d MB of memory, and may hold %d", n>>20, limit>>20)
}

func plain(err error) string {
	var p *os.PathError
	if errors.As(err, &p) {
		return p.Err.Error()
	}
	s, _ := leaks.Clean(err.Error())
	return s
}

// Steps does what a part needs before it can be built.
func Steps(ctx context.Context, dir string, steps []parts.Step) error {
	root := ""
	fix := func(s string) (string, error) {
		if strings.Contains(s, "{goroot}") && root == "" {
			b, err := exec.CommandContext(ctx, "go", "env", "GOROOT").Output()
			if err != nil {
				return "", err
			}
			root = strings.TrimSpace(string(b))
		}
		return filepath.FromSlash(strings.ReplaceAll(s, "{goroot}", root)), nil
	}
	for _, s := range steps {
		if len(s.Copy) == 2 {
			from, err := fix(s.Copy[0])
			if err != nil {
				return err
			}
			b, err := os.ReadFile(from)
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, filepath.FromSlash(s.Copy[1])), b, 0o644)
			}
			if err != nil {
				return err
			}
		}
		if len(s.Run) > 0 {
			cmd := exec.CommandContext(ctx, s.Run[0], s.Run[1:]...)
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly")
			for k, v := range s.Env {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			if b, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("%s: %s", s.Run[0], shortened(b))
			}
		}
	}
	return nil
}

func shortened(b []byte) string {
	said, _ := leaks.Clean(strings.Join(strings.Fields(string(b[:min(len(b), 600)])), " "))
	return said
}

// compile checks that a part made only of commands builds.
func compile(ctx context.Context, src, name string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "./...")
	cmd.Dir = filepath.Join(src, name)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=-mod=readonly")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("it does not build: %s", shortened(b))
	}
	return nil
}

// build compiles the programs of a release.
func build(ctx context.Context, src, bin string, list []parts.Process) map[string]error {
	out := map[string]error{}
	for _, p := range list {
		rel, err := filepath.Rel(filepath.FromSlash(p.Module), filepath.FromSlash(p.Package))
		if err != nil {
			out[p.Name] = err
			continue
		}
		file, err := filepath.Abs(filepath.Join(bin, p.Name+exe()))
		if err != nil {
			out[p.Name] = err
			continue
		}
		// timetzdata puts the time zones into the program. Windows and small servers have none of their own.
		cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-tags", "timetzdata", "-o", file, "./"+filepath.ToSlash(rel))
		cmd.Dir = filepath.Join(src, filepath.FromSlash(p.Module))
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=-mod=readonly")
		if b, err := cmd.CombinedOutput(); err != nil {
			out[p.Name] = fmt.Errorf("it does not build: %s", shortened(b))
		}
	}
	return out
}

func exe() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// freePort finds n free ports in a row, from want upward, and marks them taken.
// occupied finds the first of n ports in a row that another program holds, or
// 0. A program that was just ended gets two seconds to let go.
func occupied(first, n int) int {
	for p := first; p < first+n; p++ {
		held := true
		for try := 0; held && try < 20; try++ {
			if try > 0 {
				time.Sleep(100 * time.Millisecond)
			}
			if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
				held = false
				_ = l.Close()
			}
		}
		if held {
			return p
		}
	}
	return 0
}

func freePort(want, n int, taken map[int]bool) (int, error) {
	free := func(p int) bool {
		got, err := pg.FreePort(p)
		return !taken[p] && err == nil && got == p
	}
next:
	for p := want; p < want+2000; p++ {
		for i := range n {
			if !free(p + i) {
				continue next
			}
		}
		for i := range n {
			taken[p+i] = true
		}
		return p, nil
	}
	return 0, errors.New("no free port")
}
