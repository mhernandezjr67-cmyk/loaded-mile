// Command agencies starts new ambulance agencies in every part of Loaded Mile at once.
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
	"strings"
	"syscall"
	"time"

	"loadedmile/agencies/desk"
	"loadedmile/agencies/parts"
	"loadedmile/agencies/pass"
	"loadedmile/agencies/profile"
	"loadedmile/agencies/web"
)

const usage = `agencies: starts new ambulance agencies in every part at once, and keeps the parts the same. Made-up data only.

  agencies migrate                                  build or update the tables
  agencies demo                                     three made-up agencies: one that bills, one half ready, one waiting for approval
  agencies serve [-addr 127.0.0.1:8180] [-demo]     the pages, the JSON interface, and the rounds through the other parts
                                                    -demo lets you pick a made-up person instead of signing in
  agencies parts                                    which parts are set up here

The database is in DATABASE_URL. Files of other parts: APP_SETUP, COVERAGE_SETUP, GATEWAY_SETUP, PACKETS_SETUP,
COLLECTIONS_SETUP, DRUGS_SETUP. Addresses and keys of other parts: CLIENTS_URL and LM_CLIENTS_KEY, FACILITIES_URL and
LM_FACILITIES_KEY, ACCIDENTS_URL and LM_ACCIDENTS_KEY, COSTS_URL and LM_COSTS_KEY, ORDERS_URL and LM_ORDERS_KEY. LM_AGENCIES_KEY lets other programs in here.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "agencies:", err)
		os.Exit(1)
	}
}

// targets finds the other parts from the settings.
func targets(clock func() time.Time) ([]*parts.Target, error) {
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var out []*parts.Target
	for _, s := range parts.Specs {
		t := &parts.Target{Spec: s, Now: clock, HTTP: client}
		if s.Web {
			t.URL, t.Pass = os.Getenv(strings.ToUpper(s.Name)+"_URL"), os.Getenv(s.Key)
			if t.URL != "" {
				if err := near(t.URL); err != nil {
					return nil, fmt.Errorf("%s_URL: %w", strings.ToUpper(s.Name), err)
				}
			}
		} else {
			t.File = os.Getenv(strings.ToUpper(s.Name) + "_SETUP")
		}
		out = append(out, t)
	}
	return out, nil
}

// near refuses an address that is not on this computer: a key must not leave it.
func near(u string) error {
	rest, ok := strings.CutPrefix(u, "http://")
	host, _, err := net.SplitHostPort(strings.TrimRight(rest, "/"))
	if !ok || err != nil {
		return fmt.Errorf("%q is not an address such as http://127.0.0.1:8100", u)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("%s is not on this computer", host)
	}
	return nil
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	if cmd == "parts" {
		l, err := targets(time.Now)
		if err != nil {
			return err
		}
		for _, t := range l {
			where := t.File
			if t.Web {
				where = t.URL
			}
			_, _, err := t.Look(ctx, profile.Sample("NOBODY", 1))
			switch {
			case errors.Is(err, parts.ErrAway):
				where = "not set up here"
			case err != nil:
				where += "  " + err.Error()
			}
			fmt.Printf("%-12s %s\n", t.Name, where)
		}
		return nil
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	switch cmd {
	case "migrate":
		return desk.Migrate(ctx, dsn)
	case "demo":
		return demo(ctx, dsn)
	case "serve":
		return serve(ctx, dsn, args)
	}
	fmt.Print(usage)
	return fmt.Errorf("there is no command %q", cmd)
}

// people are the made-up persons of -demo.
var people = []*desk.Who{
	{ID: "demo-morgan", Name: "Morgan Sample, owner", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}},
	{ID: "demo-robin", Name: "Robin Sample, owner", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}},
	{ID: "demo-alex", Name: "Alex Sample, manager at one agency", May: map[string][]string{"BAY": {desk.Look, desk.Work}}},
	{ID: "demo-billie", Name: "Billie Sample, biller", May: map[string][]string{"*": {desk.Look}}},
}

func serve(ctx context.Context, dsn string, args []string) error {
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	def := os.Getenv("ADDR")
	if def == "" {
		def = "127.0.0.1:8180"
	}
	addr := f.String("addr", def, "")
	every := f.Duration("every", 30*time.Second, "")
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
	l, err := targets(clock)
	if err != nil {
		return err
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
	s, err := desk.Open(ctx, dsn, clock, l)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if os.Getenv("LM_TRIAL") == "" { // a trial runs on a copy, and the files belong to the real one
		done := make(chan struct{})
		go func() { s.Run(ctx, *every); close(done) }()
		defer func() { end(); <-done }()
	}
	h := &http.Server{Addr: *addr, Handler: web.New(s, keys, who, os.Getenv("LM_AGENCIES_KEY")), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Shutdown(c) //nolint:errcheck // the program is ending
	}()
	slog.Info("agencies is ready", "address", "http://"+*addr)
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
	l, err := targets(time.Now)
	if err != nil {
		return err
	}
	s, err := desk.Open(ctx, dsn, time.Now, l)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	one, two := people[0], people[1]
	if have, err := s.List(ctx, one); err != nil || len(have) > 0 {
		return errors.Join(err, errors.New("this database already has agencies, so the demo was not added"))
	}
	first := time.Now().AddDate(0, 0, 20).Format(time.DateOnly)
	for i, x := range []struct{ id, name string }{{"BAY", "Bayline EMS (made up)"}, {"CFA", "Cedar Fork Fire and EMS (made up)"}, {"NLM", "Northline Medical Transport (made up)"}} {
		p := profile.Sample(x.id, i+1)
		p.Name, p.FirstDay = x.name, first
		if i == 2 {
			p.PricesCents["A0428"], p.PricesCents["A0429"] = p.PricesCents["A0429"], p.PricesCents["A0428"] // for you to find
		}
		n, err := s.Save(ctx, one, p, 0, "New contract, signed this month")
		if err != nil {
			return err
		}
		if i == 2 {
			break
		}
		if err := s.Decide(ctx, two, x.id, n, true); err != nil {
			return err
		}
		for j, st := range parts.Steps(p) {
			if i == 1 && j > 4 {
				break
			}
			if err := s.Mark(ctx, one, x.id, st.ID, true, "Made up for the demo"); err != nil {
				return err
			}
		}
	}
	if _, err := s.Round(ctx); err != nil {
		return err
	}
	if err := s.Start(ctx, two, "BAY"); err != nil {
		return err
	}
	fmt.Println("Three made-up agencies are ready. Start it with: agencies serve -demo")
	return nil
}
