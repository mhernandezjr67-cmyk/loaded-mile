// Package prove runs the joined program against the made-up outside world, kills
// it over and over, and then checks its books against the world's own.
package prove

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/app/parts"
	"loadedmile/app/world"
	"loadedmile/ops/pg"
	"loadedmile/ops/proc"
)

// Config is everything one running program must be told. It is kept in a file
// only this user can read.
type Config struct {
	Addr        string             `json:"addr"`
	DatabaseURL string             `json:"database_url"`
	Data        string             `json:"data_dir"`
	SetupFile   string             `json:"setup_file"`
	ClockFile   string             `json:"clock_file,omitempty"` // tests move the time by writing here
	Chaos       float64            `json:"chaos,omitempty"`
	NoScreen    bool               `json:"no_screen,omitempty"` // leave out the biller's screen
	Outside     *world.Connections `json:"outside,omitempty"`
}

// PasswordEnv is where the clearinghouse password travels, so it is in no file.
const PasswordEnv = "LM_APP_CLEARINGHOUSE_PASSWORD"

// Save writes the settings.
func (c *Config) Save(path string) error { return write(path, c) }

func write(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return replace(path, raw)
}

func replace(path string, raw []byte) error {
	if err := os.WriteFile(path+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// Plan says how large and how rough a run is.
type Plan struct {
	Dir       string
	Exe       string // this program
	Addr      string
	DSN       string // empty makes a private database in Dir
	Trips     int
	Days      int
	Seed      uint64
	Chaos     float64       // the chance of dying at each of the worst moments
	KillEvery time.Duration // about how often the program is killed from outside
	DropEvery time.Duration // about how often the database server is stopped dead
	Slow      time.Duration // a pause after each day, so a person can watch
	NoScreen  bool
	NoOffice  bool // leave every question to a person at the screen
	Say       func(string, ...any)
}

// Run is one season from first booking to last closed trip.
type Run struct {
	Plan
	World  *world.World
	DB     *pg.Server
	DSN    string
	Report *Report

	Crashes, Kills, Drops atomic.Int64
	SimDays               int
	Took                  time.Duration

	cfg   Config
	mu    sync.Mutex
	child *exec.Cmd
	stop  atomic.Bool
	quick int

	hopeless atomic.Bool
	gone     chan struct{}
}

// First is the first day of the made-up season. The rulebook's Texas prices
// start in February 2026.
var First = time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)

// Start prepares the database, the world and the program.
func Start(ctx context.Context, p Plan) (r *Run, err error) {
	r = &Run{Plan: p, DSN: p.DSN, gone: make(chan struct{})}
	if p.Dir, err = filepath.Abs(p.Dir); err != nil {
		return nil, err
	}
	r.Dir = p.Dir
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return r, err
	}
	if r.DSN == "" {
		if r.DB, r.DSN, err = Private(ctx, p.Dir); err != nil {
			return r, err
		}
	}
	if r.World, err = world.New(filepath.Join(p.Dir, "world"), p.Seed, p.Trips, p.Days, First); err != nil {
		return r, err
	}
	if err := r.World.Start(); err != nil {
		return r, err
	}
	if p.Addr == "" {
		if p.Addr, err = freePorts(); err != nil {
			return r, err
		}
	}
	at := r.World.Connections()
	r.cfg = Config{Addr: p.Addr, DatabaseURL: r.DSN, Data: filepath.Join(p.Dir, "data"), SetupFile: filepath.Join(p.Dir, "setup.json"), ClockFile: filepath.Join(p.Dir, "clock"), Chaos: p.Chaos, NoScreen: p.NoScreen, Outside: &at}
	r.World.At, err = Sites(p.Addr)
	if err != nil {
		return r, err
	}
	if err := joinErr(write(r.cfg.SetupFile, r.World.Set), r.cfg.Save(filepath.Join(p.Dir, "program.json")), r.clock(First)); err != nil {
		return r, err
	}
	go r.keepRunning()
	// Nothing has happened yet, so the first day settles in seconds. If it does
	// not, a part refuses the program, and its log says why.
	first, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	if err := r.settle(first, First); err != nil {
		return r, fmt.Errorf("the program never got through its first day: %w. The last thing it said: %s", err, r.lastWords())
	}
	return r, nil
}

// lastWords is the end of the program's own log.
func (r *Run) lastWords() string {
	raw, err := os.ReadFile(filepath.Join(r.Dir, "program.log"))
	if err != nil {
		return err.Error()
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	return lines[len(lines)-1]
}

func joinErr(list ...error) error {
	for _, e := range list {
		if e != nil {
			return e
		}
	}
	return nil
}

// Private makes a database server of our own under dir.
func Private(ctx context.Context, dir string) (*pg.Server, string, error) {
	bin, err := pg.FindBin()
	if err != nil {
		return nil, "", fmt.Errorf("PostgreSQL is not installed here, and DATABASE_URL is not set: %w", err)
	}
	port, err := pg.FreePort(0)
	if err != nil {
		return nil, "", err
	}
	s, err := pg.Local(bin, filepath.Join(dir, "postgres"), port)
	if err != nil {
		return nil, "", err
	}
	if err := s.Start(ctx); err != nil {
		return nil, "", err
	}
	secret, err := pg.Secret(filepath.Join(dir, "database-secret"))
	if err != nil {
		return s, "", err
	}
	dsn, err := s.Ensure(ctx, "loadedmile_app", secret)
	return s, dsn, err
}

func (r *Run) clock(now time.Time) error {
	return replace(r.cfg.ClockFile, []byte(now.UTC().Format(time.RFC3339)))
}

// keepRunning starts the program again whenever it dies, as a server's own
// service manager would.
func (r *Run) keepRunning() {
	defer close(r.gone)
	out, err := os.OpenFile(filepath.Join(r.Dir, "program.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		slog.Error("log", "error", err)
		return
	}
	defer out.Close()
	for !r.stop.Load() {
		c := exec.Command(r.Exe, "serve", "-config", filepath.Join(r.Dir, "program.json"))
		c.Stdout, c.Stderr = out, out
		c.Env = append(os.Environ(), PasswordEnv+"="+r.World.Password())
		proc.Group(c)
		r.mu.Lock()
		if r.stop.Load() {
			r.mu.Unlock()
			return
		}
		err := c.Start()
		r.child = c
		r.mu.Unlock()
		if err != nil {
			slog.Error("start", "error", err)
			time.Sleep(time.Second)
			continue
		}
		began := time.Now()
		c.Wait() //nolint:errcheck // dying is the point
		if !r.stop.Load() {
			r.Crashes.Add(1)
			if r.quick++; time.Since(began) > 3*time.Second {
				r.quick = 0
			}
			if r.quick > 25 {
				r.hopeless.Store(true) // it dies at every start: a fault, and no test of ours
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// Rough begins killing the program and the database at random moments.
func (r *Run) Rough(ctx context.Context) {
	at := func(every time.Duration, seed uint64, f func()) {
		if every <= 0 {
			return
		}
		d := rand.New(rand.NewPCG(r.Seed, seed))
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(float64(every) * (0.3 + 1.4*d.Float64()))):
				}
				if r.stop.Load() {
					return
				}
				f()
			}
		}()
	}
	at(r.KillEvery, 9, func() {
		r.mu.Lock()
		if r.child != nil && r.child.Process != nil {
			proc.Kill(r.child)
			r.Kills.Add(1)
		}
		r.mu.Unlock()
	})
	if r.DB != nil {
		at(r.DropEvery, 10, func() {
			if err := r.DB.Kick(ctx); err != nil && ctx.Err() == nil {
				slog.Error("the database did not come back", "error", err)
				return
			}
			r.Drops.Add(1)
		})
	}
}

// settle moves the clock and waits until the program has nothing left to do
// at that moment.
func (r *Run) settle(ctx context.Context, now time.Time) error {
	if err := r.clock(now); err != nil {
		return err
	}
	c := http.Client{Timeout: 10 * time.Second}
	limit := time.Now().Add(15 * time.Minute)
	for time.Now().Before(limit) {
		resp, err := c.Get(r.World.At.App + "/v1/idle")
		if err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var in struct{ Clock time.Time }
			if json.Unmarshal(raw, &in) == nil && in.Clock.Equal(now) {
				return nil
			}
		}
		if r.hopeless.Load() {
			return fmt.Errorf("the program dies each time it starts. See %s", filepath.Join(r.Dir, "program.log"))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return fmt.Errorf("the program was still busy after 15 minutes at %s. See %s", now.Format(time.RFC3339), filepath.Join(r.Dir, "program.log"))
}

// Season runs day after day until every trip is closed and nobody has a
// question left.
func (r *Run) Season(ctx context.Context) error {
	began := time.Now()
	defer func() { r.Took = time.Since(began) }()
	quiet := 0
	for n := 0; ; n++ {
		day := First.AddDate(0, 0, n)
		if n > r.Days+510 {
			return fmt.Errorf("after %d days some trips are still open", n)
		}
		r.SimDays = n + 1
		morning := day.Add(22 * time.Hour)
		if err := r.settle(ctx, morning); err != nil {
			return err
		}
		if err := r.World.Day(ctx, morning); err != nil {
			return fmt.Errorf("%s: %w", day.Format(time.DateOnly), err)
		}
		err := r.settle(ctx, day.Add(23*time.Hour))
		if err != nil {
			return err
		}
		var answered int
		if !r.NoOffice {
			answered, err = r.World.Office(ctx)
		}
		if err != nil {
			return fmt.Errorf("%s: the office: %w", day.Format(time.DateOnly), err)
		}
		open, closed, err := r.open(ctx)
		if err != nil {
			return err
		}
		if r.Say != nil && (n%30 == 0 || r.Slow > 0) {
			r.Say("%s  %6d open  %6d closed  %4d crashes  %s", day.Format(time.DateOnly), open, closed, r.Crashes.Load(), time.Since(began).Round(time.Second))
		}
		if open == 0 && answered == 0 && !r.World.Busy() {
			if quiet++; quiet > 14 { // two quiet weeks, in case something still arrives
				return nil
			}
		} else {
			quiet = 0
		}
		if r.Slow > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(r.Slow):
			}
		}
	}
}

func (r *Run) open(ctx context.Context) (open, closed int, err error) {
	for _, a := range r.World.Set.Agencies {
		s, err := r.World.Stages(ctx, a.AgencyID)
		if err != nil {
			return 0, 0, err
		}
		for k, n := range s {
			if k == "closed" {
				closed += n
			} else {
				open += n
			}
		}
	}
	return
}

// Halt stops the program politely and keeps the database for the audit.
func (r *Run) Halt() {
	r.stop.Store(true)
	r.mu.Lock()
	c := r.child
	r.mu.Unlock()
	if c != nil && c.Process != nil {
		proc.Stop(c, r.gone, 10*time.Second)
	}
}

// Close ends everything this run started.
func (r *Run) Close() {
	r.Halt()
	if r.World != nil {
		r.World.Close()
	}
	if r.DB != nil {
		if err := r.DB.Stop(); err != nil {
			slog.Error("stopping the database", "error", err)
		}
	}
}

// FileClock reads the time from a file, so a test can move it.
type FileClock struct {
	Path string
	last atomic.Int64
}

func (c *FileClock) Now() time.Time {
	raw, err := os.ReadFile(c.Path)
	if err == nil {
		if t, e := time.Parse(time.RFC3339, string(raw)); e == nil {
			c.last.Store(t.Unix())
			return t
		}
	}
	return time.Unix(c.last.Load(), 0).UTC()
}

// RealClock is the clock on the wall.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }

var _ parts.Clock = (*FileClock)(nil)
