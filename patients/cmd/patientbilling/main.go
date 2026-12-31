// Command patientbilling runs patient billing: the website, the staff pages,
// the JSON interface and the worker. Test mode only.
package main

import (
	"context"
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

	"loadedmile/patients/internal/bill"
	"loadedmile/patients/internal/web"
)

const usage = `Usage: patientbilling <command>

  migrate                       build or update the database
  serve                         run the website, JSON interface and worker
  work                          run the worker once and stop
  demo                          add two made-up agencies, logins and trips
  add-agency ID NAME PHONE ADDRESS
  add-key AGENCY_ID LABEL       make a key for the JSON interface
  add-staff EMAIL NAME AGENCY_ID=ROLE...   roles: biller, approver
                                (reads the password from STAFF_PASSWORD)

Settings, from the environment:
  DATABASE_URL    PostgreSQL address (needed)
  LISTEN          where to listen (default 127.0.0.1:8080)
  SITE_URL        address printed on statements (default http://localhost:8080)
  PATIENTS_MODE   must be "test" or empty; there is no live mode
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
	if m := env("PATIENTS_MODE", "test"); m != "test" {
		return fmt.Errorf("PATIENTS_MODE is %q, but only test mode exists: payments, email, texts and mail are never real", m)
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL")
	}
	if args[0] == "migrate" {
		return bill.Migrate(ctx, dsn)
	}
	s, err := bill.Open(ctx, dsn, strings.TrimRight(env("SITE_URL", "http://localhost:8080"), "/"))
	if err != nil {
		return err
	}
	defer s.DB.Close()
	every, err := testClock(s)
	if err != nil {
		return err
	}
	switch cmd, rest := args[0], args[1:]; {
	case cmd == "serve":
		return serve(ctx, s, every)
	case cmd == "work":
		c, err := s.RunOnce(ctx)
		fmt.Printf("%+v\n", c)
		return err
	case cmd == "demo":
		return demo(ctx, s)
	case cmd == "add-agency" && len(rest) == 4:
		_, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, phone, address) VALUES ($1,$2,$3,$4)", rest[0], rest[1], rest[2], rest[3])
		return err
	case cmd == "add-key" && len(rest) == 2:
		key, err := s.AddKey(ctx, rest[0], rest[1])
		if err == nil {
			fmt.Println("Key (shown once):", key)
		}
		return err
	case cmd == "add-staff" && len(rest) >= 3:
		roles := map[string]string{}
		for _, r := range rest[2:] {
			a, role, ok := strings.Cut(r, "=")
			if !ok {
				return fmt.Errorf("write %q as AGENCY_ID=ROLE", r)
			}
			roles[a] = role
		}
		_, secret, err := s.AddStaff(ctx, rest[0], rest[1], os.Getenv("STAFF_PASSWORD"), roles)
		if err == nil {
			fmt.Println("Authenticator app secret (shown once):", secret)
		}
		return err
	}
	flag.Usage()
	return errors.New("unknown command")
}

// testClock lets the crash test run months of statements in minutes, and gives how
// often the worker looks. PATIENTS_TEST_CLOCK is start time, real unix time at the
// start, speed.
func testClock(s *bill.Service) (every time.Duration, err error) {
	v := os.Getenv("PATIENTS_TEST_CLOCK")
	if v == "" {
		return time.Minute, nil
	}
	f := strings.Split(v, ",")
	if len(f) != 3 {
		return 0, errors.New("PATIENTS_TEST_CLOCK is start,unix,speed")
	}
	start, err1 := time.Parse(time.RFC3339, f[0])
	unix, err2 := strconv.ParseInt(f[1], 10, 64)
	speed, err3 := strconv.ParseFloat(f[2], 64)
	if err := errors.Join(err1, err2, err3); err != nil {
		return 0, err
	}
	s.Now = func() time.Time {
		return start.Add(time.Duration(float64(time.Since(time.Unix(unix, 0))) * speed))
	}
	return max(time.Duration(float64(time.Hour)/speed), 100*time.Millisecond), nil
}

func serve(ctx context.Context, s *bill.Service, every time.Duration) error {
	srv := &http.Server{Addr: env("LISTEN", "127.0.0.1:8080"), Handler: web.New(s),
		ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	done := make(chan struct{})
	go func() { s.Run(ctx, every); close(done) }()
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
	slog.Info("listening", "address", srv.Addr, "mode", "test")
	err := srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	return err
}
