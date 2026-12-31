package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/app/parts"
	"loadedmile/app/prove"
	"loadedmile/app/world"
	"loadedmile/collections/pretend"
	gp "loadedmile/gateway/pretend"
	"loadedmile/ops/pg"
	"loadedmile/ops/proc"
)

// Plan says how large and how rough a run is.
type Plan struct {
	Dir       string
	Repo      string
	Trips     int
	Days      int
	Seed      uint64
	Patched   bool
	Screens   bool // with app's work screen, for people
	Stop      int  // show: leave everything as it is on this day
	Chaos     float64
	KillEvery time.Duration
	Helping   map[string]bool
	Say       func(string, ...any)
}

// part is one real program, started again whenever it dies.
type part struct {
	name  string
	args  []string
	env   []string
	log   string
	mu    sync.Mutex
	child *exec.Cmd
	stop  atomic.Bool
	gone  chan struct{}
	Died  atomic.Int64
	bad   atomic.Bool // it dies at every start
}

func (p *part) keep() {
	defer close(p.gone)
	out, err := os.OpenFile(p.log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		slog.Error(p.name, "error", err)
		return
	}
	defer out.Close()
	quick := 0
	for !p.stop.Load() {
		c := exec.Command(p.args[0], p.args[1:]...)
		c.Stdout, c.Stderr, c.Env = out, out, append(os.Environ(), p.env...)
		proc.Group(c)
		p.mu.Lock()
		if p.stop.Load() {
			p.mu.Unlock()
			return
		}
		err := c.Start()
		p.child = c
		p.mu.Unlock()
		if err != nil {
			slog.Error(p.name, "error", err)
			time.Sleep(time.Second)
			continue
		}
		began := time.Now()
		c.Wait() //nolint:errcheck // dying is part of the test
		if p.stop.Load() {
			return
		}
		p.Died.Add(1)
		if quick++; time.Since(began) > 3*time.Second {
			quick = 0
		}
		if quick > 25 {
			p.bad.Store(true)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (p *part) kill() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.child == nil || p.child.Process == nil || p.stop.Load() {
		return false
	}
	proc.Kill(p.child)
	return true
}

func (p *part) halt() {
	p.stop.Store(true)
	p.mu.Lock()
	c := p.child
	p.mu.Unlock()
	if c != nil && c.Process != nil {
		proc.Stop(c, p.gone, 10*time.Second)
	}
}

// Run is one season with every part as its own program.
type Run struct {
	Plan
	World       *world.World
	Schedule    *scheduler
	Paper       *typist
	booked      map[string]bool // plans with a ride of the next days, for looking around
	App         string          // app itself; the made-up season comes by hide
	Dispatch    string          // and dispatch itself; the season comes by the scheduler
	DB          *pg.Server
	DSN         map[string]string // by part
	Parts       map[string]*part
	Payers      *payers
	Papers      *mailDesk
	Office      *office
	Work        string // app's work screen
	Rounds      string
	Collections string
	Collectors  map[string]*pretend.Collector
	tookFile    map[string]bool
	LastMonth   string // the last one closed
	Front       *front
	Carrier     *carrier
	Gateway     string
	Coverage    string
	Clock       string
	SimDays     int
	Took        time.Duration
	Bank        bankBook
	Calls       map[string]int // to one patient
	Desk        map[string]int // what people settled in the other parts

	now   atomic.Int64
	serve []*http.Server
}

func (r *Run) time() time.Time { return time.Unix(r.now.Load(), 0).UTC() }

func (r *Run) set(t time.Time) error {
	r.now.Store(t.Unix())
	return replace(r.Clock, []byte(t.UTC().Format(time.RFC3339)))
}

func (r *Run) listen(h http.Handler) (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	r.serve = append(r.serve, s)
	go s.Serve(l) //nolint:errcheck // it ends with the run
	return "http://" + l.Addr().String(), nil
}

// ports finds n free ones in a row, below the range the system hands out itself.
func ports(n int) (string, error) {
	for range 300 {
		from := 21000 + 20*rand.IntN(450)
		ok := true
		for i := range n {
			l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", from+i))
			if err != nil {
				ok = false
				break
			}
			l.Close()
		}
		if ok {
			return fmt.Sprintf("127.0.0.1:%d", from), nil
		}
	}
	return "", errors.New("no free ports")
}

// patch works on a copy of the repository with our proposals for faults that wait
// for their owners (patches/, numbered as in FOUND.md). A proposal that is already
// in the owner's code is left out by itself.
func (r *Run) patch(ctx context.Context) error {
	src := filepath.Join(r.Dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		return err
	}
	c := exec.CommandContext(ctx, "git", "archive", "--format=tar", "HEAD", "--", ".", ":(exclude)Loaded*", ":(exclude)dist", ":(exclude)docs")
	c.Dir = r.Repo
	var why bytes.Buffer
	c.Stderr = &why
	in, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	err = untar(in, src)
	io.Copy(io.Discard, in) //nolint:errcheck // so that git can end
	if e := c.Wait(); err == nil && e != nil {
		err = fmt.Errorf("%w: %s", e, why.String())
	}
	if err != nil {
		return fmt.Errorf("copying the repository: %w", err)
	}
	list, err := filepath.Glob(filepath.Join(r.Repo, "together", "patches", "*.patch"))
	if err != nil {
		return err
	}
	for _, p := range list {
		if p, err = filepath.Abs(p); err != nil {
			return err
		}
		git := func(more ...string) error {
			c := exec.CommandContext(ctx, "git", append(append([]string{"apply"}, more...), p)...)
			c.Dir, c.Env = src, append(os.Environ(), "GIT_CEILING_DIRECTORIES="+r.Dir)
			raw, err := c.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%w: %s", err, raw)
			}
			return err
		}
		name := filepath.Base(p)
		if git("--check") == nil {
			if err := git(); err != nil {
				return err
			}
			r.Say("with our proposal %s", name)
		} else if git("--check", "-R") == nil {
			r.Say("the owner has taken %s", name)
		} else {
			r.Say("left out, because the code has changed: %s", name)
		}
	}
	r.Repo = src
	return nil
}

func untar(in io.Reader, to string) error {
	t := tar.NewReader(in)
	for {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !filepath.IsLocal(h.Name) {
			return fmt.Errorf("%q leaves the folder", h.Name)
		}
		at := filepath.Join(to, filepath.FromSlash(h.Name))
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(at, 0o755)
		case tar.TypeReg:
			var f *os.File
			if err = os.MkdirAll(filepath.Dir(at), 0o755); err == nil {
				if f, err = os.OpenFile(at, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, h.FileInfo().Mode().Perm()|0o600); err == nil {
					_, err = io.Copy(f, t)
					err = errors.Join(err, f.Close())
				}
			}
		}
		if err != nil {
			return err
		}
	}
}

// tablet builds the crew's app as charting/build.sh does, in a folder of ours.
func (r *Run) tablet(ctx context.Context, to string) error {
	from := filepath.Join(r.Repo, "charting")
	if err := os.CopyFS(to, os.DirFS(filepath.Join(from, "web"))); err != nil {
		return err
	}
	root, err := exec.CommandContext(ctx, "go", "env", "GOROOT").Output()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(root)), "lib", "wasm", "wasm_exec.js"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(to, "wasm_exec.js"), raw, 0o600); err != nil {
		return err
	}
	c := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-s -w", "-o", filepath.Join(to, "chart.wasm"), "./wasm")
	c.Dir, c.Env = from, append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	if raw, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, raw)
	}
	return nil
}

func (r *Run) build(ctx context.Context, name, folder, pkg string) (string, error) {
	out := filepath.Join(r.Dir, "bin", name)
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	c := exec.CommandContext(ctx, "go", "build", "-o", out, pkg)
	c.Dir = filepath.Join(r.Repo, folder)
	if raw, err := c.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s does not build: %s", folder, raw)
	}
	return out, nil
}

func (r *Run) start(name string, env []string, args ...string) {
	p := &part{name: name, args: args, env: env, log: filepath.Join(r.Dir, name+".log"), gone: make(chan struct{})}
	r.Parts[name] = p
	go p.keep()
}

// patchedHere names the folder this very program was built from, once it has the
// proposals in it.
const patchedHere = "TOGETHER_SRC"

// rebuilt runs this program again from a copy of the code that has our proposals,
// because the made-up world runs inside it. It says false when there is no need to.
func rebuilt(ctx context.Context, p Plan) (bool, error) {
	list, _ := filepath.Glob(filepath.Join(p.Repo, "together", "patches", "*.patch"))
	if !p.Patched || len(list) == 0 || os.Getenv(patchedHere) != "" {
		return false, nil
	}
	r := &Run{Plan: p}
	var err error
	if r.Dir, err = filepath.Abs(p.Dir); err == nil {
		if err = os.MkdirAll(filepath.Join(r.Dir, "bin"), 0o755); err == nil {
			err = r.patch(ctx)
		}
	}
	if err != nil {
		return true, err
	}
	bin, err := r.build(ctx, "together", "together", ".")
	if err != nil {
		return true, err
	}
	c := exec.CommandContext(ctx, bin, os.Args[1:]...)
	c.Env, c.Stdout, c.Stderr = append(os.Environ(), patchedHere+"="+r.Repo), os.Stdout, os.Stderr
	c.Cancel = func() error { return c.Process.Signal(os.Interrupt) }
	c.WaitDelay = time.Minute
	return true, c.Run()
}

// self is the program that runs the parts with no program of their own that fits
// here (part-coverage and so on). With proposals it is built from the code that has them.
func (r *Run) self(ctx context.Context) (string, error) {
	list, _ := filepath.Glob(filepath.Join(r.Repo, "together", "patches", "*.patch"))
	if !r.Patched || len(list) == 0 || os.Getenv(patchedHere) != "" {
		return os.Executable()
	}
	return r.build(ctx, "parts", "together", ".")
}

// oneNumber takes a contradiction out of the made-up season. Now and then a payer has
// given a patient a new number for one ride and not for the other ride of that day.
// app/world is asked trip by trip and never sees it. A real payer is asked by number.
func oneNumber(w *world.World) {
	for _, t := range w.Trips {
		if len(t.Covers) == 0 || t.Covers[0].Old == "" {
			continue
		}
		c := &t.Covers[0]
		for _, x := range w.Trips {
			if x != t && x.Day == t.Day && len(x.Covers) > 0 && x.Covers[0].OA == c.OA && x.Covers[0].Old == "" && x.Covers[0].Number == c.Old {
				c.Number, c.Old, t.Payer = c.Old, "", ""
				break
			}
		}
	}
}

// Start builds every part, connects them, and waits until all of them answer.
func Start(ctx context.Context, p Plan) (r *Run, err error) {
	r = &Run{Plan: p, booked: map[string]bool{}, DSN: map[string]string{}, Parts: map[string]*part{}, Desk: map[string]int{}, Calls: map[string]int{}}
	if r.Dir, err = filepath.Abs(p.Dir); err != nil {
		return r, err
	}
	r.Clock = filepath.Join(r.Dir, "clock")
	if err := os.MkdirAll(filepath.Join(r.Dir, "bin"), 0o755); err != nil {
		return r, err
	}
	if err := r.set(prove.First); err != nil {
		return r, err
	}
	if src := os.Getenv(patchedHere); p.Patched && src != "" {
		r.Repo = src
	} else if p.Patched {
		if err := r.patch(ctx); err != nil {
			return r, err
		}
	}
	r.Say("building the parts")
	if p.Screens { // the tablet app runs in the browser; it goes into our own folder, never into the repository
		if err := r.tablet(ctx, filepath.Join(r.Dir, "charting-web")); err != nil {
			return r, fmt.Errorf("the tablet app does not build: %w", err)
		}
	}
	app, err := r.build(ctx, "app", "app", ".")
	if err != nil {
		return r, err
	}
	self, err := r.self(ctx)
	if err != nil {
		return r, err
	}
	bin, err := pg.FindBin()
	if err != nil {
		return r, err
	}
	port, err := pg.FreePort(0)
	if err != nil {
		return r, err
	}
	if r.DB, err = pg.Local(bin, filepath.Join(r.Dir, "postgres"), port); err != nil {
		return r, err
	}
	if err := r.DB.Start(ctx); err != nil {
		return r, err
	}
	secret, err := pg.Secret(filepath.Join(r.Dir, "database-secret"))
	if err != nil {
		return r, err
	}
	for _, n := range []string{"app", "gateway", "clients", "collections"} {
		if r.DSN[n], err = r.DB.Ensure(ctx, "together_"+n, secret); err != nil {
			return r, err
		}
	}
	if r.World, err = world.New(filepath.Join(r.Dir, "world"), p.Seed, p.Trips, p.Days, prove.First); err != nil {
		return r, err
	}
	oneNumber(r.World)
	if err := r.World.Start(); err != nil {
		return r, err
	}
	out := r.World.Connections()

	const password = "made-up-password"
	r.Payers = newPayers(r.World, password)
	payersAt, err := r.listen(r.Payers)
	if err != nil {
		return r, err
	}
	r.Carrier = newCarrier(p.Seed, r.time)
	carrierAt, err := r.listen(r.Carrier)
	if err != nil {
		return r, err
	}
	at, err := ports(16) // five for app, one each for gateway, coverage, clients, enroll, coding, owed, series, rounds, collections, approvals and paperpay
	if err != nil {
		return r, err
	}
	host, first, _ := net.SplitHostPort(at)
	n := 0
	fmt.Sscan(first, &n)
	gatewayAt, coverageAt := fmt.Sprintf("%s:%d", host, n+5), fmt.Sprintf("%s:%d", host, n+6)
	r.Work = fmt.Sprintf("http://%s:%d", host, n+4)
	r.Gateway, r.Coverage = "http://"+gatewayAt, "http://"+coverageAt
	if r.Front, err = newFront(r.Gateway, r.Coverage, r.World, p.Helping); err != nil {
		return r, err
	}
	frontAt, err := r.listen(r.Front)
	if err != nil {
		return r, err
	}
	mailroom := ""
	_, e1 := exec.LookPath("tesseract")
	_, e2 := exec.LookPath("pdftoppm")
	if e1 == nil && e2 == nil {
		if mailroom, err = r.build(ctx, "mailroom", "mailroom", "."); err != nil {
			return r, err
		}
	} else {
		r.Say("Tesseract or Poppler is not on this computer, so papers skip the mailroom")
	}
	r.Papers = newMailDesk(mailroom, filepath.Join(r.Dir, "mailroom"), out.MailDir, r.World, p.Helping)
	clients, err := r.build(ctx, "clients", "clients", "./cmd/clients")
	if err != nil {
		return r, err
	}
	clientsAt := fmt.Sprintf("%s:%d", host, n+7)
	r.Office = &office{bin: clients, dsn: r.DSN["clients"], app: r.DSN["app"], setup: filepath.Join(r.Dir, "setup.json"), at: "http://" + clientsAt, now: r.time}
	names := map[string]string{}
	for _, a := range r.World.Set.Agencies {
		r.Office.agencies, names[a.AgencyID] = append(r.Office.agencies, a.AgencyID), a.Billing.Name
	}
	if err := openOffice(ctx, r.Office, names); err != nil {
		return r, err
	}
	r.Papers.office = r.Office
	// What app is told: its outside is the real gateway, its coverage the real coverage
	// part, and its papers come out of the real mailroom, which gets app's own list of trips.
	out.Outside, out.Coverage, out.PaperPay = frontAt, r.Coverage, fmt.Sprintf("http://%s:%d", host, n+15)
	if mailroom != "" {
		if err := os.MkdirAll(filepath.Dir(r.Papers.book()), 0o700); err != nil {
			return r, err
		}
		out.MailDir, out.MailTrips = r.Papers.out(), r.Papers.book()
	}
	if r.World.At, err = prove.Sites(at); err != nil {
		return r, err
	}
	if err := r.hide(); err != nil {
		return r, err
	}
	cfg := prove.Config{Addr: at, DatabaseURL: r.DSN["app"], Data: filepath.Join(r.Dir, "data"), SetupFile: filepath.Join(r.Dir, "setup.json"), ClockFile: r.Clock, Chaos: p.Chaos, NoScreen: !p.Screens, Outside: &out}
	for path, v := range map[string]any{"setup.json": r.World.Set, "app.json": cfg, "coverage.json": forCoverage(r.World.Set, payersAt), "gateway/setup.json": forGateway(r.World.Set, r.Coverage, carrierAt)} {
		if err := write(filepath.Join(r.Dir, path), v); err != nil {
			return r, err
		}
	}
	r.start("coverage", []string{passwordEnv + "=" + password}, self, "part-coverage", "-setup", filepath.Join(r.Dir, "coverage.json"), "-data", filepath.Join(r.Dir, "coverage"), "-addr", coverageAt, "-clock", r.Clock)
	r.start("gateway", []string{"DATABASE_URL=" + r.DSN["gateway"]}, self, "part-gateway", "-setup", filepath.Join(r.Dir, "gateway", "setup.json"), "-addr", gatewayAt, "-clock", r.Clock)
	r.start("app", []string{prove.PasswordEnv + "=" + r.World.Password(), "LM_WORKSPACE_WEB=" + filepath.Join(r.Repo, "workspace", "web"), "LM_CHART_WEB=" + filepath.Join(r.Dir, "charting-web")}, app, "serve", "-config", filepath.Join(r.Dir, "app.json"))
	r.start("clients", []string{"DATABASE_URL=" + r.DSN["clients"], "MAILROOM_DIR=" + filepath.Join(r.Dir, "mailroom", "in"), "LM_TEST=1"}, clients, "serve", "-addr", clientsAt, "-clock-file", r.Clock, "-every", "300ms")
	for name, u := range map[string]string{"coverage": r.Coverage, "gateway": r.Gateway, "clients": r.Office.at} {
		if err := r.healthy(ctx, name, u+"/healthz"); err != nil {
			return r, err
		}
	}
	if err := r.startPaper(ctx, fmt.Sprintf("%s:%d", host, n+15)); err != nil { // app asks it, so it comes before the first day
		return r, err
	}
	if err := r.settle(ctx, prove.First); err != nil {
		return r, err
	}
	at = fmt.Sprintf("%s:%d", host, n+13)
	r.Collections = "http://" + at
	if err := write(filepath.Join(r.Dir, "collections", "setup.json"), r.collectorsSetup()); err != nil {
		return r, err
	}
	r.start("collections", []string{"DATABASE_URL=" + r.DSN["collections"], "PATIENTS_DATABASE_URL=" + r.DSN["app"]}, self, "part-collections", "-addr", at, "-data", filepath.Join(r.Dir, "collections"), "-clock", r.Clock)
	if err := r.healthy(ctx, "collections", r.Collections+"/healthz"); err != nil {
		return r, err
	}
	if err := r.startErrands(ctx, host, n+8); err != nil {
		return r, err
	}
	if err := r.startApprovals(ctx, fmt.Sprintf("%s:%d", host, n+14)); err != nil {
		return r, err
	}
	return r, nil
}

func (r *Run) hopeless() error {
	for n, p := range r.Parts {
		if p.bad.Load() {
			return fmt.Errorf("%s dies each time it starts. See %s", n, p.log)
		}
	}
	return nil
}

func (r *Run) healthy(ctx context.Context, name, at string) error {
	for limit := time.Now().Add(time.Minute); time.Now().Before(limit); time.Sleep(50 * time.Millisecond) {
		if err := r.hopeless(); err != nil {
			return err
		}
		if resp, err := http.Get(at); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("%s does not answer at %s. See %s", name, at, r.Parts[name].log)
}

// settle moves the clock and waits until app has nothing left to do then.
func (r *Run) settle(ctx context.Context, now time.Time) error {
	if err := r.mail(ctx); err != nil {
		return err
	}
	if err := r.set(now); err != nil {
		return err
	}
	c := http.Client{Timeout: 10 * time.Second}
	for limit := time.Now().Add(10 * time.Minute); time.Now().Before(limit); time.Sleep(20 * time.Millisecond) {
		if resp, err := c.Get(r.World.At.App + "/v1/idle"); err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var in struct{ Clock time.Time }
			if json.Unmarshal(raw, &in) == nil && in.Clock.Equal(now) {
				return nil
			}
		}
		if err := r.hopeless(); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("app was still busy after 10 minutes at %s. See %s", now.Format(time.RFC3339), r.Parts["app"].log)
}

// Rough kills one part after the other at random moments.
func (r *Run) Rough(ctx context.Context) {
	if r.KillEvery <= 0 {
		return
	}
	d := rand.New(rand.NewPCG(r.Seed, 31))
	names := []string{"app", "gateway", "coverage", "clients", "enroll", "coding", "owed", "series", "rounds", "collections", "approvals", "paperpay"}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(float64(r.KillEvery) * (0.3 + 1.4*d.Float64()))):
			}
			r.Parts[names[d.IntN(len(names))]].kill()
		}
	}()
}

// again repeats a call until the part answers: it may have just been killed.
func again(ctx context.Context, f func() error) error {
	var err error
	for range 240 {
		if err = f(); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return err
}

// Season runs day after day until every trip is closed.
func (r *Run) Season(ctx context.Context) error {
	began := time.Now()
	defer func() { r.Took = time.Since(began) }()
	ids := []string{}
	for _, a := range r.World.Set.Agencies {
		ids = append(ids, a.AgencyID)
	}
	quiet := 0
	for n := 0; ; n++ {
		day := prove.First.AddDate(0, 0, n)
		if n > r.Days+510 {
			return fmt.Errorf("after %d days some trips are still open", n)
		}
		r.SimDays = n + 1
		if err := r.settle(ctx, day.Add(22*time.Hour)); err != nil {
			return err
		}
		if err := r.World.Day(ctx, day.Add(22*time.Hour)); err != nil {
			return fmt.Errorf("%s: %w", day.Format(time.DateOnly), err)
		}
		if err := r.mail(ctx); err != nil {
			return fmt.Errorf("%s: the mail: %w", day.Format(time.DateOnly), err)
		}
		r.Papers.leave = r.Stop > 0 && n >= r.Stop-3
		r.Paper.leave = r.Stop > 0 && n >= r.Stop-8
		if err := r.Papers.day(ctx, day.Format(time.DateOnly)); err != nil {
			return fmt.Errorf("%s: %w", day.Format(time.DateOnly), err)
		}
		if err := again(ctx, func() error { return r.bankDay(day) }); err != nil {
			return fmt.Errorf("%s: the bank: %w", day.Format(time.DateOnly), err)
		}
		if err := again(ctx, func() error { _, err := r.Front.handOver(r.Gateway, ids); return err }); err != nil {
			return fmt.Errorf("%s: the post: %w", day.Format(time.DateOnly), err)
		}
		if err := r.settle(ctx, day.Add(23*time.Hour)); err != nil {
			return err
		}
		if err := r.slips(ctx); err != nil {
			return fmt.Errorf("%s: the way to the bank: %w", day.Format(time.DateOnly), err)
		}
		if _, err := r.collectors(day.Format(time.DateOnly)); err != nil {
			return fmt.Errorf("%s: the collector: %w", day.Format(time.DateOnly), err)
		}
		if n%7 == 6 {
			if err := again(ctx, func() error { return r.Office.pull(ctx) }); err != nil {
				return fmt.Errorf("%s: %w", day.Format(time.DateOnly), err)
			}
		}
		if r.Stop > 0 && n >= r.Stop-3 { // the last days stay on the desks, for people to look at
			if n >= r.Stop {
				return again(ctx, func() error { return r.Office.pull(ctx) })
			}
			continue
		}
		var facts int
		if err := again(ctx, func() (err error) { facts, err = r.clerk(ids); return }); err != nil {
			return fmt.Errorf("%s: the clerk: %w", day.Format(time.DateOnly), err)
		}
		answered, err := r.World.Office(ctx)
		if err != nil {
			return fmt.Errorf("%s: the office: %w", day.Format(time.DateOnly), err)
		}
		var other int
		if err := again(ctx, func() (err error) { other, err = r.desk(ids); return }); err != nil {
			return fmt.Errorf("%s: the desk: %w", day.Format(time.DateOnly), err)
		}
		open, closed := 0, 0
		for _, a := range ids {
			s, err := r.World.Stages(ctx, a)
			if err != nil {
				return err
			}
			for k, c := range s {
				if k == "closed" {
					closed += c
				} else {
					open += c
				}
			}
		}
		if n%30 == 0 {
			died := []string{}
			for _, k := range []string{"app", "gateway", "coverage", "clients"} {
				died = append(died, fmt.Sprintf("%s %d", k, r.Parts[k].Died.Load()))
			}
			r.Say("%s  %6d open  %6d closed  crashes: %s  %s", day.Format(time.DateOnly), open, closed, strings.Join(died, ", "), time.Since(began).Round(time.Second))
		}
		if open == 0 && answered+facts+other == 0 && !r.World.Busy() && !r.Bank.waiting(r.World) {
			if quiet++; quiet > 14 {
				return r.monthEnd(ctx, day)
			}
		} else {
			quiet = 0
		}
	}
}

// monthEnd reads the books once more and lets the clients part close the month.
func (r *Run) monthEnd(ctx context.Context, day time.Time) error {
	if err := again(ctx, func() error { return r.Office.pull(ctx) }); err != nil {
		return err
	}
	r.LastMonth = day.Format("2006-01")
	if err := r.settle(ctx, time.Date(day.Year(), day.Month()+1, 5, 20, 0, 0, 0, time.UTC)); err != nil {
		return err
	}
	return again(ctx, func() error {
		_, err := r.Office.statement(r.Office.agencies[len(r.Office.agencies)-1], r.LastMonth)
		if err != nil {
			return err
		}
		n, err := r.World.Office(ctx) // the new month brings its own questions
		if err == nil && n > 0 {
			err = errors.New("people were still answering")
		}
		return err
	})
}

// Close ends everything this run started. The database stays readable until then.
func (r *Run) Close() {
	for _, p := range r.Parts {
		p.halt()
	}
	for _, s := range r.serve {
		s.Close()
	}
	if r.World != nil {
		r.World.Close()
	}
	if r.DB != nil {
		say("database", r.DB.Stop())
	}
}

// ---- the bank ----

// bankBook remembers what the bank has already put in a file.
type bankBook struct {
	sent  int              // how many of the world's movements
	total map[string]int64 // by deposit, what our files add up to
	Files int              `json:"files"`
	Lines int              `json:"lines"`
	Extra int              `json:"lines_that_are_not_from_payers"`
}

func (b *bankBook) waiting(w *world.World) bool { return b.sent < len(w.Deposits) }

// bankDay writes one previous-day file for each agency, as a bank does, and
// gives it to the gateway. A correction is a line of its own for the difference.
func (r *Run) bankDay(day time.Time) error {
	b := &r.Bank
	if b.total == nil {
		b.total = map[string]int64{}
	}
	list := r.World.Deposits[b.sent:]
	date := day.Format(time.DateOnly)
	d := rand.New(rand.NewPCG(r.Seed, uint64(day.Unix())))
	totals := map[string]int64{}
	for i, a := range r.World.Set.Agencies {
		rows := []gp.Entry{}
		for _, x := range list {
			if x.AgencyID != a.AgencyID {
				continue
			}
			had, ok := totals[x.DepositID]
			if !ok {
				had = b.total[x.DepositID]
			}
			diff := x.AmountCents - had
			totals[x.DepositID] = x.AmountCents
			if diff == 0 {
				continue
			}
			words := "HCCLAIMPMT SAMPLE PAYER"
			kind := "142"
			if diff < 0 {
				words, kind = "REVERSAL", "455"
			}
			rows = append(rows, gp.Entry{Cents: diff, Type: kind, Trace: x.Trace, Words: words})
		}
		extra := 0
		if d.IntN(3) == 0 {
			rows, extra = append(rows, gp.Entry{Cents: int64(1000 + d.IntN(90000)), Type: "165", Words: "CARD PROCESSOR BATCH"}), extra+1
		}
		if d.IntN(14) == 0 {
			rows, extra = append(rows, gp.Entry{Cents: -int64(100000 + d.IntN(900000)), Type: "455", Words: "PAYROLL"}), extra+1
		}
		if len(rows) == 0 {
			continue
		}
		var out struct{ Status, Why string }
		if err := send(r.Gateway+"/bank/files", fmt.Sprintf("%s-%s.bai", a.AgencyID, date), gp.BAI2(account(i), date, rows), &out); err != nil {
			return err
		}
		if out.Status == "refused" {
			return fmt.Errorf("the gateway refused %s's file: %s", a.AgencyID, out.Why)
		}
		if out.Status == "read" {
			b.Files++
			b.Lines += len(rows)
			b.Extra += extra
		}
	}
	for k, v := range totals {
		b.total[k] = v
	}
	b.sent += len(list)
	return nil
}

func send(at, name string, body []byte, out any) error {
	req, err := http.NewRequest("POST", at, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("X-File-Name", name)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("%d: %s", resp.StatusCode, raw)
	}
	return json.Unmarshal(raw, out)
}

// desk is the billing company's own person, who looks at the gateway's page.
func (r *Run) desk(agencies []string) (n int, err error) {
	today := r.time().Format(time.DateOnly)
	if n, err = r.Front.settleRides(r.Payers, today, r.Desk); err != nil {
		return n, err
	}
	m, err := r.Schedule.settle(r.Payers, r.Desk)
	if n += m; err != nil {
		return n, err
	}
	for _, a := range append([]string{""}, agencies...) {
		var got struct {
			Questions []struct {
				ID      int64  `json:"question_id"`
				Kind    string `json:"kind"`
				Subject string `json:"subject"`
				Text    string `json:"text"`
			} `json:"questions"`
		}
		if err := get(r.Gateway+"/questions?agency_id="+a, &got); err != nil {
			return n, err
		}
		for _, q := range got.Questions {
			n++
			if q.Kind == "letter" {
				id := strings.TrimPrefix(q.Subject, "letter:")
				if err := post(r.Gateway+"/letters/"+id+"/resolve", map[string]any{"agency_id": a, "by": world.Biller, "action": "send", "note": "Called them. This is the right address.", "mail": []string{"Second Address", "1 Right Street", "Houston, TX 77001"}}, nil); err != nil {
					return n, err
				}
				r.Desk["letter sent to another address"]++
				continue
			}
			if err := post(fmt.Sprintf("%s/questions/%d/close", r.Gateway, q.ID), map[string]any{"agency_id": a, "by": world.Biller, "note": "Looked at the bank's site."}, nil); err != nil {
				return n, err
			}
			r.Desk["bank: "+q.Text]++
		}
	}
	return n, nil
}

// hide keeps the clerk's questions away from the people of app/world. They know
// nothing of the real coverage part, and say "never signed up for Medicare" to all.
func (r *Run) hide() error {
	r.App = r.World.At.App
	u, err := url.Parse(r.App)
	if err != nil {
		return err
	}
	to := httputil.NewSingleHostReverseProxy(u)
	to.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(502) }
	to.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.Method != "GET" || !strings.HasSuffix(resp.Request.URL.Path, "/work") || resp.StatusCode != 200 {
			return nil
		}
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		resp.Body.Close()
		var all map[string]json.RawMessage
		var list []json.RawMessage
		if err := json.Unmarshal(raw, &all); err != nil {
			return err
		}
		if err := json.Unmarshal(all["work"], &list); err != nil {
			return err
		}
		list = slices.DeleteFunc(list, func(x json.RawMessage) bool {
			var k struct {
				Code    string   `json:"code"`
				Why     string   `json:"why"`
				Actions []string `json:"actions"`
			}
			return json.Unmarshal(x, &k) == nil && (slices.Contains(k.Actions, "patient_signature_form") || k.Code == "coverage_refused" || k.Code == "missing_facts" && strings.Contains(k.Why, "Part A"))
		})
		if all["work"], err = json.Marshal(list); err != nil {
			return err
		}
		if raw, err = json.Marshal(all); err != nil {
			return err
		}
		resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		resp.Header.Set("Content-Length", fmt.Sprint(len(raw)))
		return nil
	}
	r.World.At.App, err = r.listen(to)
	return err
}

// clerk answers at app's own work list what only somebody with a telephone can
// find out, and what the made-up office of app/world does not know about the real
// coverage part: whether Medicare Part A was paying for a stay (Medicare says so
// only after the nursing home has sent its bill), and what the patient's card says.
func (r *Run) clerk(agencies []string) (n int, err error) {
	for _, a := range agencies {
		var got struct {
			Work []struct {
				ID      string   `json:"work_id"`
				Trip    string   `json:"trip_id"`
				Code    string   `json:"code"`
				Why     string   `json:"why"`
				Actions []string `json:"actions"`
				Detail  struct {
					Problems []parts.CoverProblem `json:"problems"`
				} `json:"detail"`
			} `json:"work"`
		}
		at := r.App + "/v1/agencies/" + a + "/work"
		if err := r.asBiller(a, "GET", at+"?limit=500", nil, &got); err != nil {
			return n, err
		}
		for _, w := range got.Work {
			t := r.Front.trip(w.Trip)
			if t == nil {
				continue
			}
			var say map[string]any
			switch {
			case w.Code == "missing_facts" && strings.Contains(w.Why, "Part A"):
				say = map[string]any{"action": "fix", "words": "Called the nursing home.", "fix": map[string]any{"snf_stay": map[string]any{"part_a_covered": t.SNF}}}
				r.Desk["asked the nursing home about Part A"]++
			case slices.Contains(w.Actions, "patient_signature_form"): // what we drew; the office of app/world would say that a daughter signed
				say = map[string]any{"action": "patient_signature_form", "words": "Read the page. It is our form, and the patient signed it."}
				r.Desk["read a signature form"]++
			case w.Code == "coverage_refused" && len(w.Detail.Problems) > 0:
				say = r.card(t, w.Detail.Problems[0])
				if r.Calls[w.Trip]++; r.Calls[w.Trip] > 12 {
					return n, fmt.Errorf("trip %s: coverage was asked again and again: %s", w.Trip, w.Why)
				}
			default:
				continue
			}
			if err := r.asBiller(a, "POST", at+"/"+url.PathEscape(w.ID), say, nil); err != nil {
				return n, fmt.Errorf("trip %s, %s: %w", w.Trip, w.Code, err)
			}
			n++
		}
	}
	return n, nil
}

// card is what the patient says on the telephone about one insurance.
func (r *Run) card(t *world.Truth, p parts.CoverProblem) map[string]any {
	for i, c := range t.Covers {
		x := r.Front.payer(t.Agency, c.OA)
		if x == nil || x.PayerID != p.PayerID || c.Ended { // two payers that disagree are nobody's card, and an insurance that ended is none
			continue
		}
		last, number := t.Person.Last, c.Number // what the payer has on file today; it hears of a new name or number later
		var file parts.Coverage
		if err := post(r.Front.world+"/eligibility", parts.CoverageQuestion{AgencyID: t.Agency, TripID: t.TripID, MemberID: t.Covers[0].Number}, &file); err != nil {
			r.Say("nobody picked up the telephone: %v", err)
		}
		for _, f := range file.Covers {
			if f.OfficeAllyID == c.OA {
				last, number = f.LastName, f.MemberID
			}
		}
		r.Desk["the patient read the card out, "+p.Code]++
		card := map[string]string{"payer_name": x.Name, "member_id": number, "last_name": last}
		if i > 0 {
			card["another"] = "yes"
		}
		return map[string]any{"action": "new_card", "words": "Called the patient and read the card together.", "fields": card}
	}
	r.Desk["the patient has no such insurance, "+p.PayerID+" "+p.Code]++
	return map[string]any{"action": "no_such_insurance", "words": "The patient says there is no such insurance.", "fields": map[string]string{"problem_id": p.ProblemID}}
}

func (r *Run) asBiller(agency, method, at string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, at, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+world.Key(agency, "biller"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("%d: %s", resp.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
