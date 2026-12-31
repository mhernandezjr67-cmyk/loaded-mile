// Command costs says what a ride costs an ambulance agency, and which contracts carry their share.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/costs/desk"
	"loadedmile/costs/fetch"
	"loadedmile/costs/pass"
	"loadedmile/costs/web"
	"loadedmile/costs/world"
)

const usage = `costs: what a ride costs an ambulance agency, and which contracts carry their share. Made-up data only.

  costs migrate                                build or update the tables
  costs demo                                   three made-up agencies with their last twelve months
  costs serve [-addr 127.0.0.1:8190] [-demo]   the pages and the JSON interface
                                               -demo lets you pick a made-up person instead of signing in
  costs prove -dir FOLDER [-agencies 4] [-months 12] [-size 100] [-seed 1] [-kill-every 2s]

The database is in DATABASE_URL. serve takes people only from the Loaded Mile sign-in: LM_ACCESS_KEYS names
its public key file. prove needs an empty database whose name ends in "test".
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "costs:", err)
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
	switch cmd {
	case "migrate":
		return desk.Migrate(ctx, dsn)
	case "serve":
		return serve(ctx, dsn, f, args)
	case "demo":
		return demo(ctx, dsn)
	case "prove":
		p := world.Plan{First: "2026-01"}
		dir := f.String("dir", "", "")
		f.IntVar(&p.Agencies, "agencies", 4, "")
		f.IntVar(&p.Months, "months", 12, "")
		f.IntVar(&p.Size, "size", 100, "")
		f.Uint64Var(&p.Seed, "seed", 1, "")
		every := f.Duration("kill-every", 2*time.Second, "")
		if err := f.Parse(args); err != nil {
			return err
		}
		if p.Agencies < 1 || p.Agencies > 60 || p.Months < 1 || p.Months > 60 || p.Size < 10 || p.Size > 1000 || *dir == "" {
			return errors.New("prove needs -dir, 1 to 60 agencies, 1 to 60 months and a size of 10 to 1000")
		}
		return prove(ctx, dsn, *dir, p, *every)
	}
	fmt.Print(usage)
	return fmt.Errorf("there is no command %q", cmd)
}

// people are the made-up persons of -demo.
var people = []*desk.Who{
	{ID: "demo-morgan", Name: "Morgan Sample, owner of the billing company", Agencies: []string{"*"}},
	{ID: "demo-alex", Name: "Alex Sample, manager at one agency", Agencies: []string{"AG01"}},
	{ID: "demo-billie", Name: "Billie Sample, biller"},
}

func serve(ctx context.Context, dsn string, f *flag.FlagSet, args []string) error {
	def := os.Getenv("ADDR")
	if def == "" {
		def = "127.0.0.1:8190"
	}
	addr := f.String("addr", def, "")
	every := f.Duration("every", 30*time.Second, "")
	again := f.Duration("read-every", 15*time.Minute, "")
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
	if base, key := os.Getenv("FACILITIES_URL"), os.Getenv("LM_FACILITIES_KEY"); base != "" && key != "" && os.Getenv("LM_TRIAL") == "" {
		if s.Send, err = facilities(base, key); err != nil {
			return err
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, err := s.Round(ctx); err != nil && ctx.Err() == nil {
				slog.Error("sending the prices", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(*every):
			}
		}
	}()
	defer func() { end(); <-done }()
	if f := reader(s); f != nil && os.Getenv("LM_TRIAL") == "" {
		read := make(chan struct{})
		go func() {
			defer close(read)
			for {
				if err := f.All(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("reading the other parts", "trouble", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(*again):
				}
			}
		}()
		defer func() { end(); <-read }()
	}
	h := &http.Server{Addr: *addr, Handler: web.New(s, keys, who, os.Getenv("LM_COSTS_KEY")), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Shutdown(c) //nolint:errcheck // the program is ending
	}()
	slog.Info("costs is ready", "address", "http://"+*addr)
	if err := h.Serve(door); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// reader is where trips, hours and costs come from by themselves. nil when no other part is set up.
func reader(s *desk.Service) *fetch.From {
	part := func(name, where, key string, bearer bool) *fetch.Part {
		if u := os.Getenv(where); u != "" {
			return &fetch.Part{Name: name, URL: u, Key: os.Getenv(key), Bearer: bearer}
		}
		return nil
	}
	f := &fetch.From{S: s, Dispatch: part("dispatch", "DISPATCH_URL", "LM_DISPATCH_KEY", false), Hours: part("hours", "HOURS_URL", "LM_HOURS_KEY", false), Fleet: part("fleet", "FLEET_URL", "LM_FLEET_KEY", false),
		Facilities: part("facilities", "FACILITIES_URL", "LM_FACILITIES_KEY", true), App: os.Getenv("APP_DATABASE_URL"), Setup: os.Getenv("APP_SETUP"), Zone: os.Getenv("LM_TIMEZONE"), Back: 100 * 24 * time.Hour}
	if f.Facilities != nil && f.Facilities.Key == "" {
		f.Facilities = nil // it lets no program in without a key, and the rest can be read without it
	}
	if f.Dispatch == nil && f.Hours == nil && f.Fleet == nil {
		return nil
	}
	return f
}

// facilities hands the lowest prices to the part that checks contracts against them.
func facilities(base, key string) (desk.Sender, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("FACILITIES_URL is not an address: %q", base)
	}
	c := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, body []byte, agency string) error {
		q, err := http.NewRequestWithContext(ctx, http.MethodPut, u.JoinPath("v1", "agencies", agency, "cost").String(), bytes.NewReader(body))
		if err != nil {
			return err
		}
		q.Header.Set("Authorization", "Bearer "+key)
		q.Header.Set("Content-Type", "application/json")
		r, err := c.Do(q)
		if err != nil {
			return errors.New("it does not answer")
		}
		defer r.Body.Close() //nolint:errcheck // it was only read
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<14))
		if r.StatusCode == 200 {
			return nil
		}
		var say struct {
			Message string `json:"message"`
		}
		json.Unmarshal(b, &say) //nolint:errcheck // without words there is the number
		return fmt.Errorf("it answered %d. %s", r.StatusCode, say.Message)
	}, nil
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
	now := time.Now()
	first := time.Date(now.Year(), now.Month()-12, 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
	if err := world.Demo(ctx, s, world.Plan{Seed: 4, Agencies: 3, Months: 12, Size: 60, First: first}, func(f string, a ...any) { fmt.Printf(f+"\n", a...) }); err != nil {
		return err
	}
	fmt.Println("Start it with: costs serve -demo")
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
	fmt.Printf("\n%d calls, %d of them with a patient, in %d months, in %s\n%s of cost\n%d messages, %d of them repeated or old\n%d costs typed, %d files, %d questions, %d typing mistakes taken back, %d months approved a second time\n%d agencies' prices arrived at the facilities part\nThe program was killed %d times, and %d requests had to be sent again\n",
		r.Calls, r.Rides, r.Months, time.Since(began).Round(time.Second), desk.Dollars(r.Cost), r.Messages, r.Repeats, r.Typed, r.Files, r.Questions, r.Taken, r.Again, r.Prices, r.Kills, r.Retries)
	if len(r.Faults) > 0 {
		return fmt.Errorf("%d faults, such as:\n  %s", len(r.Faults), strings.Join(r.Faults[:min(40, len(r.Faults))], "\n  "))
	}
	fmt.Printf("Every month adds up to the cent, and no ride is further than %.2f cents from the same rules in fractions.\n", r.Most)
	return nil
}
