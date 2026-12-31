// Command accidents finds out who pays for an ambulance trip after an accident.
package main

import (
	"context"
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

	"github.com/jackc/pgx/v5"

	"loadedmile/accidents/internal/desk"
	"loadedmile/accidents/internal/pass"
	"loadedmile/accidents/internal/pays"
	"loadedmile/accidents/internal/web"
	"loadedmile/accidents/internal/world"
)

const usage = `accidents: finds out who pays for an ambulance trip after an accident. Made-up data only.

  accidents migrate                                build or update the tables
  accidents demo                                   two made-up agencies with half a year of accidents up to today
  accidents serve [-addr 127.0.0.1:8140] [-demo]   the pages, the JSON interface and the daily work
                                                   -demo lets you pick a made-up person instead of signing in
  accidents add-agency -id ID -name NAME -address TEXT [-timezone TZ] [-phone P] [-lien-on-form]
  accidents add-key AGENCY_ID LABEL                a machine key for the JSON interface, printed once
  accidents prove -dir FOLDER [-agencies 4] [-months 6] [-trips 32] [-seed 1] [-kill-every 2s]

The database is in DATABASE_URL. serve takes people only from the Loaded Mile sign-in: LM_ACCESS_KEYS names
its public key file. prove needs an empty database whose name ends in "test".
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "accidents:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	cmd, args := args[0], args[1:]
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	open := func() (*desk.Service, error) { return desk.Open(ctx, dsn, time.Now) }
	switch cmd {
	case "migrate":
		return desk.Migrate(ctx, dsn)
	case "serve":
		return serve(ctx, dsn, f, args)
	case "demo":
		return demo(ctx, dsn)
	case "add-agency":
		a := desk.Agency{}
		f.StringVar(&a.ID, "id", "", "")
		f.StringVar(&a.Name, "name", "", "")
		f.StringVar(&a.Timezone, "timezone", "America/Chicago", "")
		f.StringVar(&a.Address, "address", "", "")
		f.StringVar(&a.Phone, "phone", "", "")
		f.BoolVar(&a.LienOnForm, "lien-on-form", false, "")
		if err := f.Parse(args); err != nil {
			return err
		}
		s, err := open()
		if err != nil {
			return err
		}
		return s.AddAgency(ctx, a)
	case "add-key":
		if len(args) != 2 {
			return errors.New("give the agency_id and a label")
		}
		s, err := open()
		if err != nil {
			return err
		}
		key, err := s.AddKey(ctx, args[0], args[1])
		if err == nil {
			fmt.Println(key)
		}
		return err
	case "prove":
		p := world.Plan{}
		dir := f.String("dir", "", "")
		f.IntVar(&p.Agencies, "agencies", 4, "")
		f.IntVar(&p.Months, "months", 6, "")
		f.IntVar(&p.Trips, "trips", 32, "")
		f.Uint64Var(&p.Seed, "seed", 1, "")
		every := f.Duration("kill-every", 2*time.Second, "")
		if err := f.Parse(args); err != nil {
			return err
		}
		if p.Agencies < 1 || p.Agencies > 60 || p.Months < 1 || p.Months > 36 || p.Trips < 5 || *dir == "" {
			return errors.New("prove needs -dir, 1 to 60 agencies, 1 to 36 months and at least 5 trips")
		}
		return prove(ctx, dsn, *dir, p, *every)
	}
	fmt.Print(usage)
	return fmt.Errorf("there is no command %q", cmd)
}

// people are the made-up persons of -demo.
var people = []*desk.Who{
	{ID: "demo-morgan", Name: "Morgan Sample, owner", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}},
	{ID: "demo-robin", Name: "Robin Sample, owner", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}},
	{ID: "demo-billie", Name: "Billie Sample, biller", May: map[string][]string{"*": {desk.Look, desk.Work}}},
	{ID: "demo-alex", Name: "Alex Sample, manager at one agency", May: map[string][]string{"AG01": {desk.Look}}},
}

func serve(ctx context.Context, dsn string, f *flag.FlagSet, args []string) error {
	def := os.Getenv("ADDR")
	if def == "" {
		def = "127.0.0.1:8140"
	}
	addr := f.String("addr", def, "")
	every := f.Duration("every", time.Minute, "")
	pick := f.Bool("demo", false, "")
	clockFile := f.String("clock-file", "", "")
	if err := f.Parse(args); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("this is a test system and answers only on this computer, not on %q", *addr)
	}
	clock := time.Now
	if *clockFile != "" {
		if os.Getenv("LM_TEST") == "" {
			return errors.New("-clock-file is only for tests")
		}
		clock = fileClock(*clockFile)
	}
	var keys pass.Keys
	var who []*desk.Who
	if file := os.Getenv("LM_ACCESS_KEYS"); file != "" {
		if keys, err = pass.ReadKeys(file); err != nil {
			return fmt.Errorf("the sign-in's keys: %w", err)
		}
	} else if *pick {
		who = people
	}
	// An address that is taken is said at once, and before anything begins to work.
	door, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer door.Close() //nolint:errcheck // the server has closed it already, or never got it
	// Whatever ends the program ends the work in the background too.
	ctx, end := context.WithCancel(ctx)
	defer end()
	if err := desk.Migrate(ctx, dsn); err != nil {
		return err
	}
	s, err := desk.Open(ctx, dsn, clock)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if os.Getenv("LM_TRIAL") == "" { // a trial runs on a copy and must do nothing by itself
		w := &desk.Worker{S: s, Every: *every}
		done := make(chan struct{})
		go func() { w.Run(ctx); close(done) }()
		defer func() { end(); <-done }()
	}
	all := http.NewServeMux()
	all.Handle("/v1/agencies/", web.Office(s, os.Getenv("LM_ACCIDENTS_KEY")))
	all.Handle("/", web.New(s, keys, who))
	h := &http.Server{Addr: *addr, Handler: all, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Shutdown(c) //nolint:errcheck // the program is ending
	}()
	slog.Info("accidents is ready", "address", "http://"+*addr)
	if err := h.Serve(door); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// fileClock reads the time from a file, so a test can move it.
func fileClock(path string) func() time.Time {
	return func() time.Time {
		for range 100 {
			b, err := os.ReadFile(path)
			if err == nil {
				if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b))); err == nil {
					return t
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		slog.Error("the test clock cannot be read", "file", path)
		os.Exit(1)
		return time.Time{}
	}
}

func demo(ctx context.Context, dsn string) error {
	if err := desk.Migrate(ctx, dsn); err != nil {
		return err
	}
	s, err := desk.Open(ctx, dsn, time.Now)
	if err != nil {
		return err
	}
	l, err := s.Agencies(ctx)
	s.DB.Close()
	if err != nil || len(l) > 0 {
		return errors.Join(err, errors.New("this database already has agencies, so the demo was not added"))
	}
	today := time.Now()
	w := world.New(world.Plan{Seed: 5, Agencies: 2, Months: 8, Trips: 14, First: today.AddDate(0, -7, 1-today.Day()).Format("2006-01")})
	w.LastDay = today.Format(time.DateOnly)
	dir, err := os.MkdirTemp("", "accidents-demo")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a folder of its own
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := world.Prove(ctx, w, world.Rough{Exe: exe, DSN: dsn, Dir: dir, Demo: true, Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }}); err != nil {
		return err
	}
	fmt.Println("Two made-up agencies are ready. Start it with: accidents serve -demo")
	return nil
}

func prove(ctx context.Context, dsn, dir string, p world.Plan, every time.Duration) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(cfg.Database, "test") {
		return errors.New("prove only touches a database whose name ends in \"test\"")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	began := time.Now()
	rep, err := world.Prove(ctx, world.New(p), world.Rough{Exe: exe, DSN: dsn, Dir: dir, KillEvery: every, Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }})
	if err != nil {
		return err
	}
	fmt.Printf("\n%d trips in %d kinds of stories, in %s\n%d messages (%d repeats or old ones), %d decisions, %d letters, %d answers\nThe program was killed %d times, and %d requests had to be sent again\n",
		rep.Trips, len(rep.Stories), time.Since(began).Round(time.Second), rep.Messages, rep.Repeats, rep.Decisions, rep.Letters, rep.Answers, rep.Kills, rep.Retries)
	for _, k := range pays.BillKinds {
		fmt.Printf("%-14s %5d bills, paid %s\n", k, rep.Bills[k], desk.Dollars(rep.Paid[k]))
	}
	fmt.Printf("%d offers, %s let go; %d liens filed, %d ended\n", rep.Offers, desk.Dollars(rep.LetGo), rep.Liens, rep.LiensEnded)
	if len(rep.Faults) > 0 {
		return fmt.Errorf("%d faults, such as:\n  %s", len(rep.Faults), strings.Join(rep.Faults[:min(40, len(rep.Faults))], "\n  "))
	}
	fmt.Println("Every trip ended where its story ends, and every cent matches.")
	return nil
}
