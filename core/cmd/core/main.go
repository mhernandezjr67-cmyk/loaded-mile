// Command core runs the heart of billing: the work queues in the browser, the
// JSON interface and the day-and-night worker. Test mode only.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
	"loadedmile/core/internal/web"
)

const usage = `Usage: core <command>

  migrate                    build or update the database
  serve                      run the browser pages, the JSON interface and the worker
  work                       run only the worker; add as many as you like
  pretend                    run the pretend payers, clearinghouse and patient billing
  demo                       add two made-up agencies, four logins and 200 trips
  add-agency ID NAME NPI     with example prices
  set-price AGENCY_ID CODE CENTS
  set-skills AGENCY_ID als|bls NAME...   which procedures its State reserves for ALS staff, and which not
  add-key AGENCY_ID LABEL    make a key for the JSON interface
  add-user EMAIL NAME AGENCY_ID=ROLE...   roles: viewer, reviewer, biller, manager
                             (reads the password from USER_PASSWORD)
  end-access EMAIL           stop a person's access everywhere, now

Settings, from the environment:
  DATABASE_URL    PostgreSQL address (needed)
  LISTEN          where to listen (default 127.0.0.1:8090)
  HOUSE_URL       payers and clearinghouse (default http://127.0.0.1:8091)
  PATIENTS_URL    patient billing (default the pretend one, at HOUSE_URL)
  PATIENT_KEYS    its keys: AGENCY_ID=KEY,AGENCY_ID=KEY (default the pretend ones)
  WORKERS         trips in hand at once (default 4)
  CORE_MODE       must be "test" or empty; there is no live mode
`

func main() {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		flag.Usage()
		return errors.New("name a command")
	}
	if m := env("CORE_MODE", "test"); m != "test" {
		return fmt.Errorf("CORE_MODE is %q, but only test mode exists: no claim is ever really sent", m)
	}
	cmd, rest := args[0], args[1:]
	house := env("HOUSE_URL", "http://127.0.0.1:8091")
	if cmd == "pretend" {
		return runPretend(ctx, strings.TrimPrefix(house, "http://"))
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL")
	}
	if cmd == "migrate" {
		return flow.Migrate(ctx, dsn)
	}
	s, err := flow.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	switch {
	case cmd == "serve" || cmd == "work":
		if err := testClock(s); err != nil {
			return err
		}
		if s.Out, err = partners(ctx, s, house); err != nil {
			return err
		}
		n, err := strconv.Atoi(env("WORKERS", "4"))
		if err != nil || n < 1 || n > 200 {
			return errors.New("WORKERS must be a number from 1 to 200")
		}
		if cmd == "work" {
			slog.Info("working", "at once", n, "mode", "test")
			s.Run(ctx, n)
			return nil
		}
		return serve(ctx, s, n)
	case cmd == "demo":
		return demo(ctx, s)
	case cmd == "add-agency" && len(rest) == 3:
		err := s.AddAgency(ctx, rest[0], rest[1], rest[2], flow.ExamplePrices, []string{"IV access", "Cardiac monitor"})
		if err == nil {
			fmt.Println("Added with example prices and two example ALS skills. Put in its own with set-price and set-skills before it bills.")
		}
		return err
	case cmd == "set-skills" && len(rest) >= 3:
		return s.SetSkills(ctx, rest[0], rest[1], rest[2:])
	case cmd == "set-price" && len(rest) == 3:
		cents, err := strconv.ParseInt(rest[2], 10, 64)
		if err != nil || cents <= 0 {
			return errors.New("the price must be whole cents")
		}
		tag, err := s.DB.Exec(ctx, "UPDATE agencies SET prices_cents = prices_cents || jsonb_build_object($2::text, $3::bigint) WHERE agency_id=$1", rest[0], rest[1], cents)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New("no such agency")
		}
		return err
	case cmd == "add-key" && len(rest) == 2:
		key, err := s.AddKey(ctx, rest[0], rest[1])
		if err == nil {
			fmt.Println("Key (shown once):", key)
		}
		return err
	case cmd == "add-user" && len(rest) >= 3:
		roles := map[string]string{}
		for _, r := range rest[2:] {
			a, role, ok := strings.Cut(r, "=")
			if !ok {
				return fmt.Errorf("write %q as AGENCY_ID=ROLE", r)
			}
			roles[a] = role
		}
		_, secret, err := s.AddUser(ctx, rest[0], rest[1], os.Getenv("USER_PASSWORD"), roles)
		if err == nil {
			fmt.Println("Authenticator app secret (shown once):", secret)
		}
		return err
	case cmd == "end-access" && len(rest) == 1:
		return s.DisableUser(ctx, rest[0])
	}
	flag.Usage()
	return errors.New("unknown command")
}

func partners(ctx context.Context, s *flow.Service, house string) (flow.Partners, error) {
	keys := map[string]string{}
	at := os.Getenv("PATIENTS_URL")
	if at == "" {
		at = house
		ids, err := s.AgencyIDs(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			keys[id] = pretend.Key(id)
		}
	}
	for _, kv := range strings.Split(os.Getenv("PATIENT_KEYS"), ",") {
		if a, k, ok := strings.Cut(strings.TrimSpace(kv), "="); ok {
			keys[a] = k
		}
	}
	return flow.NewRemote(house, at, keys)
}

// testClock lets the crash test run months of business in minutes.
// CORE_TEST_CLOCK is start time, real unix time at the start, speed.
// CORE_TEST_TUNE is lease, send, margin, cool.
func testClock(s *flow.Service) error {
	if v := os.Getenv("CORE_TEST_CLOCK"); v != "" {
		p := strings.Split(v, ",")
		if len(p) != 3 {
			return errors.New("CORE_TEST_CLOCK needs three parts")
		}
		start, err1 := time.Parse(time.RFC3339, p[0])
		began, err2 := strconv.ParseInt(p[1], 10, 64)
		speed, err3 := strconv.ParseFloat(p[2], 64)
		if err := errors.Join(err1, err2, err3); err != nil {
			return err
		}
		flow.Speed = speed
		s.Now = func() time.Time {
			return start.Add(time.Duration(float64(time.Since(time.Unix(began, 0))) * speed))
		}
	}
	if v := os.Getenv("CORE_TEST_TUNE"); v != "" {
		to := []*time.Duration{&s.Tune.Lease, &s.Tune.Send, &s.Tune.Margin, &s.Tune.Cool}
		for i, x := range strings.Split(v, ",") {
			d, err := time.ParseDuration(x)
			if err != nil || i >= len(to) {
				return errors.New("CORE_TEST_TUNE needs four times, such as 5s,1s,1s,2s")
			}
			*to[i] = d
		}
	}
	return nil
}

func listen(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
	slog.Info("listening", "address", addr, "mode", "test")
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func serve(ctx context.Context, s *flow.Service, n int) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() { s.Run(ctx, n); close(done) }()
	err := listen(ctx, env("LISTEN", "127.0.0.1:8090"), web.New(s))
	stop()
	<-done
	return err
}

func runPretend(ctx context.Context, addr string) error {
	return listen(ctx, addr, pretend.Handler(pretend.NewHouse(pretend.Faults{}), pretend.NewPatients(pretend.Faults{})))
}

const demoPassword = "made-up-trips-only"

func demo(ctx context.Context, s *flow.Service) error {
	als := []string{"IV access", "Cardiac monitor"}
	if err := s.AddAgency(ctx, "pecan-ems", "Pecan County EMS (made up)", "9000000015", flow.ExamplePrices, als); err != nil {
		return fmt.Errorf("the demo can be added only once: %w", err)
	}
	if err := s.AddAgency(ctx, "bayline", "Bayline Ambulance (made up)", "9000000023", flow.ExamplePrices, als); err != nil {
		return err
	}
	for _, p := range [][2]string{{"viewer", "Vic Viewer"}, {"reviewer", "Remy Reviewer"}, {"biller", "Bea Biller"}, {"manager", "Mo Manager"}} {
		_, secret, err := s.AddUser(ctx, p[0]+"@example.com", p[1], demoPassword, map[string]string{"pecan-ems": p[0], "bayline": p[0]})
		if err != nil {
			return err
		}
		fmt.Printf("Login: %s@example.com, password %s, authenticator secret %s\n", p[0], demoPassword, secret)
	}
	for i, a := range []string{"pecan-ems", "bayline"} {
		for j, m := range pretend.Trips(a, 100, uint64(i+1), s.Now()) {
			raw, _ := json.Marshal(map[string]any{"message_id": fmt.Sprintf("demo-%d", j+1), "trip": m.Trip})
			if _, err := s.TakeTrip(ctx, a, raw); err != nil {
				return err
			}
		}
	}
	fmt.Println("Added 200 made-up trips.")
	return nil
}
