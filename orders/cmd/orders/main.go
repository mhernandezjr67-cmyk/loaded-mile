// Command orders lets nursing homes, hospitals and dialysis centers order rides, with the certification signed before the ride.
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

	"loadedmile/orders/desk"
	"loadedmile/orders/pass"
	"loadedmile/orders/send"
	"loadedmile/orders/web"
	"loadedmile/orders/world"
)

const usage = `orders: facilities order rides online, and the certification is signed before the ride. Made-up data only.

  orders migrate                                build or update the tables
  orders demo                                   a made-up agency with three facilities. It prints their logins.
  orders serve [-addr 127.0.0.1:8200] [-demo]   the pages and the JSON interface
                                                -demo lets you pick a made-up person of the office instead of signing in,
                                                and plays dispatch when DISPATCH_URL is not set
  orders code SECRET                            the six digits of an authenticator app, for the demo
  orders prove -dir FOLDER [-agencies 3] [-days 40] [-orders 12] [-seed 1] [-kill-every 2s]

The database is in DATABASE_URL. Dispatch is at DISPATCH_URL with the key LM_DISPATCH_KEY. The office comes only
from the Loaded Mile sign-in: LM_ACCESS_KEYS names its public key file. SITE_URL is the address facilities and
physicians open. prove needs an empty database whose name ends in "test".
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "orders:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if len(args) == 2 && args[0] == "code" {
		c := desk.Code(strings.ToUpper(strings.TrimSpace(args[1])), time.Now())
		if c == "" {
			return errors.New("this is not a key for an authenticator app")
		}
		fmt.Println(c)
		return nil
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	cmd, args := args[0], args[1:]
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "migrate":
		return desk.Migrate(ctx, dsn)
	case "serve":
		return serve(ctx, dsn, f, args)
	case "demo":
		return demo(ctx, dsn)
	case "prove":
		p := world.Plan{}
		dir := f.String("dir", "", "")
		f.IntVar(&p.Agencies, "agencies", 3, "")
		f.IntVar(&p.Days, "days", 40, "")
		f.IntVar(&p.Orders, "orders", 12, "")
		f.Uint64Var(&p.Seed, "seed", 1, "")
		every := f.Duration("kill-every", 2*time.Second, "")
		if err := f.Parse(args); err != nil {
			return err
		}
		if p.Agencies < 1 || p.Agencies > 40 || p.Days < 5 || p.Days > 400 || p.Orders < 1 || p.Orders > 200 || *dir == "" {
			return errors.New("prove needs -dir, 1 to 40 agencies, 5 to 400 days and 1 to 200 orders a day")
		}
		return prove(ctx, dsn, *dir, p, *every)
	}
	fmt.Print(usage)
	return fmt.Errorf("there is no command %q", cmd)
}

// people are the made-up persons of -demo.
var people = []*desk.Office{
	{ID: "demo-morgan", Name: "Morgan Sample, owner of the billing company", Look: []string{"*"}, Work: []string{"*"}, Manage: []string{"*"}},
	{ID: "demo-billie", Name: "Billie Sample, biller", Look: []string{"*"}, Work: []string{"*"}},
	{ID: "demo-robin", Name: "Robin Sample, reads one agency", Look: []string{"AG01"}},
}

func serve(ctx context.Context, dsn string, f *flag.FlagSet, args []string) error {
	def := os.Getenv("ADDR")
	if def == "" {
		def = "127.0.0.1:8200"
	}
	addr := f.String("addr", def, "")
	every := f.Duration("every", 10*time.Second, "")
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
	var who []*desk.Office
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
	if s.Site = os.Getenv("SITE_URL"); s.Site == "" {
		s.Site = "http://" + *addr
	}
	d := &send.Dispatch{S: s, URL: os.Getenv("DISPATCH_URL"), Key: os.Getenv("LM_DISPATCH_KEY")}
	if os.Getenv("LM_TRIAL") != "" {
		d.URL = "" // a trial run books nothing
	} else if d.URL == "" && *pick && keys == nil {
		play := world.NewDispatch(clock)
		play.Drive = true
		var stop func()
		if d.URL, stop, err = play.Listen(); err != nil {
			return err
		}
		defer stop()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if err := d.Round(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("a round with dispatch", "trouble", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(*every):
			}
		}
	}()
	defer func() { end(); <-done }()
	h := &http.Server{Addr: *addr, Handler: web.New(s, keys, who, os.Getenv("LM_ORDERS_KEY"), strings.HasPrefix(s.Site, "https://")), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Shutdown(c) //nolint:errcheck // the program is ending
	}()
	slog.Info("orders is ready", "address", "http://"+*addr)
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
	defer s.DB.Close()
	l, err := s.Agencies(ctx)
	if err != nil || len(l) > 0 {
		return errors.Join(err, errors.New("this database already has agencies, so the demo was not added"))
	}
	if err := world.Demo(ctx, s, func(f string, a ...any) { fmt.Printf(f+"\n", a...) }); err != nil {
		return err
	}
	fmt.Println("Start it with: orders serve -demo")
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
	r, err := world.Prove(ctx, p, world.Rough{Exe: exe, DSN: dsn, Dir: dir, KillEvery: every, Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }})
	if err != nil {
		return err
	}
	fmt.Printf("\n%s", r.Words(time.Since(began)))
	if len(r.Faults) > 0 {
		return fmt.Errorf("%d faults, such as:\n  %s", len(r.Faults), strings.Join(r.Faults[:min(40, len(r.Faults))], "\n  "))
	}
	fmt.Println("Every order was booked once and only once, and every certification is what the made-up world expects.")
	return nil
}
