// Command app is the joined ambulance billing program: dispatch, charting, the
// mailroom, coding, checks, claim filing, payments, denials, second payers and
// patient billing, run together, day and night, over one PostgreSQL database.
//
//	app up        start everything with one command, with a made-up outside world
//	app serve     run only the program, with the database in DATABASE_URL
//	app migrate   build or update the tables
//	app prove     run a season with crashes and account for every dollar
//	app audit     check the books of an earlier run again
//
// There is no live mode. Every outside connection is a test.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"loadedmile/app/join"
	"loadedmile/app/parts"
	"loadedmile/app/prove"
	"loadedmile/app/world"
	"loadedmile/claims/oa"
	core "loadedmile/core/bridge"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{"up"}
	}
	cmds := map[string]func(context.Context, []string) error{"up": up, "serve": serve, "migrate": migrate, "prove": proveIt, "audit": audit}
	f := cmds[args[0]]
	if f == nil {
		fmt.Fprintln(os.Stderr, "Use one of: up, serve, migrate, prove, audit. Add -h for the choices of each.")
		os.Exit(2)
	}
	if err := f(ctx, args[1:]); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// settings reads a config file, or works out sensible ones without it.
func settings(file, addr, data string) (*prove.Config, error) {
	c := &prove.Config{Addr: addr, DatabaseURL: os.Getenv("DATABASE_URL"), Data: data}
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, c); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
	}
	if c.DatabaseURL == "" {
		return nil, errors.New("set DATABASE_URL to a PostgreSQL database, or use \"app up\", which makes its own")
	}
	var err error
	if c.Data, err = filepath.Abs(c.Data); err != nil {
		return nil, err
	}
	if c.SetupFile == "" { // the first start gets the made-up agencies
		c.SetupFile = filepath.Join(c.Data, "setup.json")
		if _, err := os.Stat(c.SetupFile); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(c.Data, 0o700); err != nil {
				return nil, err
			}
			raw, err := json.MarshalIndent(world.Setup(), "", "  ")
			if err != nil {
				return nil, err
			}
			if err := os.WriteFile(c.SetupFile, raw, 0o600); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Join(c.Data, "exclusions"), 0o700); err != nil {
				return nil, err
			}
			if err := world.WriteList(filepath.Join(c.Data, "exclusions"), time.Now()); err != nil {
				return nil, err
			}
		}
	}
	return c, nil
}

// folder finds a part's web pages: where the setting says, or in this repository.
func folder(setting, path string) string {
	if v := os.Getenv(setting); v != "" {
		return v
	}
	tries := []string{filepath.Join("..", path), path}
	if exe, err := os.Executable(); err == nil {
		tries = append(tries, filepath.Join(filepath.Dir(exe), "..", path), filepath.Join(filepath.Dir(exe), path))
	}
	for _, p := range tries {
		if _, err := os.Stat(filepath.Join(p, "index.html")); err == nil {
			return p
		}
	}
	return ""
}

func options(c *prove.Config, patients string) join.Options {
	o := join.Options{DSN: c.DatabaseURL, Data: c.Data, SetupFile: c.SetupFile, Clock: prove.RealClock{}, FileEvery: 15 * time.Minute, Rest: time.Second, Workers: 4, BriefDays: 1,
		Tune: core.Tune{Lease: 2 * time.Minute, Send: 30 * time.Second, Margin: 30 * time.Second, Cool: time.Minute}, Chaos: c.Chaos, PatientSite: patients, ChartWeb: folder("LM_CHART_WEB", "charting/web")}
	if c.ClockFile != "" {
		o.Clock, o.Stepped, o.FileEvery, o.Rest = &prove.FileClock{Path: c.ClockFile}, true, 0, 25*time.Millisecond
		o.Workers, o.BriefDays = 6, 30
		// A test must not wait minutes for core to let go of what a dead worker held.
		o.Tune = core.Tune{Lease: 6 * time.Second, Send: 2 * time.Second, Margin: 2 * time.Second, Cool: time.Second}
	}
	o.Lists = filepath.Join(c.Data, "exclusions")
	if x := c.Outside; x != nil && os.Getenv("LM_TRIAL") == "" { // a trial on a copy of the data sends nothing
		o.Outside, o.CoverageURL, o.PaperURL, o.MailDir, o.MailTrips, o.Lists = x.Outside, x.Coverage, x.PaperPay, x.MailDir, x.MailTrips, x.Lists
		o.Clearing = &oa.Config{Host: x.Host, Port: x.Port, Username: x.User, PasswordEnv: prove.PasswordEnv, HostKey: x.HostKey, Inbound: "inbound", Outbound: "outbound", TimeoutSeconds: 20, Test: true}
	}
	return o
}

func serve(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8200", "address of the first page; the parts' own pages use the next four ports")
	data := fs.String("data", "data", "folder for the chart database and keys")
	file := fs.String("config", "", "settings file; it replaces the other choices")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := settings(*file, *addr, *data)
	if err != nil {
		return err
	}
	// Take the addresses first: a second copy stops here, before it touches anything.
	at, err := prove.Ports(c.Addr)
	if err != nil {
		return err
	}
	lns := make([]net.Listener, len(at))
	for i, p := range at {
		if err := parts.OnThisMachine("http://" + p); err != nil {
			return err
		}
		if lns[i], err = net.Listen("tcp", p); err != nil {
			if i == 0 || *file != "" {
				return err
			}
			if lns[i], err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				return err
			}
		}
	}
	site := func(i int) string { return "http://" + lns[i].Addr().String() }
	var a *join.App
	for wait := time.Second; ; wait = min(2*wait, 30*time.Second) { // the database may start after us, or be away for a moment
		if a, err = join.Open(ctx, options(c, site(prove.SitePatients))); err == nil {
			break
		}
		if ctx.Err() != nil || !join.WorthWaiting(err) {
			return err
		}
		slog.Warn("waiting for the database", "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	defer a.Close()
	a.Links = []join.Link{{Name: "Patient bills", At: site(prove.SitePatients)}, {Name: "Charting", At: site(prove.SiteCharting)}, {Name: "Dispatch", At: site(prove.SiteDispatch)}, {Name: "Work screen", At: site(prove.SiteWork)}}
	var screen http.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "The work screen is off. Start the program where it can find the folder workspace/web, or name it in LM_WORKSPACE_WEB.", http.StatusNotFound)
	})
	if pages := folder("LM_WORKSPACE_WEB", "workspace/web"); pages != "" && !c.NoScreen {
		if screen, err = a.Desk(ctx, os.DirFS(pages)); err != nil {
			return err
		}
	}
	for i, h := range []http.Handler{a.Site(), a.Patients.Service.Handler(), a.ChartSite, a.DispatchSite, screen} {
		s := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		go func() {
			if err := s.Serve(lns[i]); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("a page stopped", "address", at[i], "error", err)
			}
		}()
		defer s.Close()
	}
	slog.Info("running", "address", site(0), "mode", "test")
	a.Run(ctx)
	return nil
}

func migrate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	data := fs.String("data", "data", "folder for the chart database and keys")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := settings("", "127.0.0.1:0", *data)
	if err != nil {
		return err
	}
	a, err := join.Open(ctx, options(c, ""))
	if err != nil {
		return err
	}
	a.Close()
	fmt.Println("The tables are up to date.")
	return nil
}

func plan(fs *flag.FlagSet) *prove.Plan {
	p := &prove.Plan{Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }}
	fs.StringVar(&p.Dir, "dir", "", "folder for this run; it must be empty or new")
	fs.StringVar(&p.Addr, "addr", "", "address of the first page")
	fs.IntVar(&p.Trips, "trips", 0, "how many trips")
	fs.IntVar(&p.Days, "days", 90, "days over which they happen")
	fs.Uint64Var(&p.Seed, "seed", 1, "the same number makes the same trips")
	return p
}

func begin(ctx context.Context, p *prove.Plan) (*prove.Run, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	p.Exe, p.DSN = exe, os.Getenv("DATABASE_URL")
	if list, err := os.ReadDir(p.Dir); err == nil && len(list) > 0 {
		return nil, fmt.Errorf("%s already holds a run. Name a new folder with -dir, or delete it", p.Dir)
	}
	return prove.Start(ctx, *p)
}

func up(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	p := plan(fs)
	fs.DurationVar(&p.Slow, "day", 2*time.Second, "how long one made-up day takes")
	fs.BoolVar(&p.NoOffice, "by-hand", false, "nobody answers the questions but you, on the work screen or with a key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if p.Trips == 0 {
		p.Trips = 300
	}
	if p.Dir == "" {
		p.Dir = filepath.Join(os.TempDir(), fmt.Sprintf("loadedmile-app-%d", time.Now().Unix()))
	}
	if p.Addr == "" {
		p.Addr = "127.0.0.1:8200"
	}
	r, err := begin(ctx, p)
	if err != nil {
		return err
	}
	defer r.Close()
	fmt.Printf("Running at http://%s with made-up trips and a clock that runs fast. Files: %s\nPress Ctrl+C to stop.\n", p.Addr, p.Dir)
	if err := r.Season(ctx); err != nil {
		return err
	}
	fmt.Println("Every trip is closed. The pages stay open until you press Ctrl+C.")
	<-ctx.Done()
	return nil
}

func proveIt(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("prove", flag.ContinueOnError)
	p := plan(fs)
	fs.Float64Var(&p.Chaos, "chaos", 0.0004, "chance of dying at each of the worst moments")
	fs.DurationVar(&p.KillEvery, "kill-every", 40*time.Second, "about how often the program is killed from outside; 0 for never")
	fs.DurationVar(&p.DropEvery, "drop-every", 4*time.Minute, "about how often the database is stopped dead; 0 for never")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if p.Trips == 0 {
		p.Trips = 10000
	}
	if p.Dir == "" {
		return errors.New("name an empty folder for the run with -dir")
	}
	p.NoScreen = true // nobody looks
	r, err := begin(ctx, p)
	if err != nil {
		return err
	}
	defer r.Close()
	r.Rough(ctx)
	late := r.Season(ctx)
	r.Halt()
	if err := r.World.Save(filepath.Join(r.Dir, "world.json")); err != nil || ctx.Err() != nil {
		return errors.Join(late, err)
	}
	rep, err := prove.Audit(ctx, r.DSN, r.Dir)
	if err != nil {
		return err
	}
	rep.Run = map[string]any{"seed": p.Seed, "made_up_days": r.SimDays, "real_minutes": r.Took.Minutes(), "times_the_program_died": r.Crashes.Load(), "of_those_killed_from_outside": r.Kills.Load(), "times_the_database_was_stopped_dead": r.Drops.Load()}
	return errors.Join(late, finish(rep, r.Dir)) // a run that did not end is audited too, to show where it stands
}

func finish(rep *prove.Report, dir string) error {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), raw, 0o644); err != nil {
		return err
	}
	rep.Print(os.Stdout)
	if bad := rep.Failed(); len(bad) > 0 {
		return fmt.Errorf("%d checks failed: %s", len(bad), strings.Join(bad, "; "))
	}
	return nil
}

func audit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	dir := fs.String("dir", "", "folder of an earlier run")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		if _, err := os.Stat(filepath.Join(*dir, "postgres")); err != nil {
			return errors.New("name the folder of an earlier run with -dir")
		}
		s, d, err := prove.Private(ctx, *dir)
		if s != nil {
			defer s.Stop() //nolint:errcheck // the audit has its answer
		}
		if err != nil {
			return err
		}
		dsn = d
	}
	rep, err := prove.Audit(ctx, dsn, *dir)
	if err != nil {
		return err
	}
	return finish(rep, *dir)
}
