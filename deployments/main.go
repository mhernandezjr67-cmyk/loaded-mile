// Command deployments keeps the days of crews the state sent to a disaster, and works out what the
// state pays back for them.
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
	"syscall"
	"time"
	_ "time/tzdata" // Windows and small servers have no time zones of their own

	"loadedmile/deployments/fake"
	"loadedmile/deployments/pass"
	"loadedmile/deployments/store"
	"loadedmile/deployments/web"
)

const help = `deployments: ambulances the state sends to a disaster, and what it pays back

  deployments serve -addr 127.0.0.1:8430
  deployments demo                          fill an empty database with two made-up missions

The database is named by DEPLOYMENTS_DB, such as postgres://user@127.0.0.1:5432/deployments
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "deployments:", err)
		os.Exit(1)
	}
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	listen := f.String("addr", or(os.Getenv("ADDR"), "127.0.0.1:8430"), "address to listen on")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "demo" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := or(os.Getenv("DEPLOYMENTS_DB"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return errors.New("DEPLOYMENTS_DB is not set. Name a PostgreSQL database, such as postgres://user@127.0.0.1:5432/deployments")
	}
	s, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer s.Close()
	if args[0] == "demo" {
		have, err := s.Agencies(ctx)
		if err != nil {
			return err
		}
		if len(have) > 0 {
			return errors.New("this database already has missions. Use an empty one")
		}
		_, _, err = fake.Demo(ctx, s)
		return err
	}
	keys := pass.FromEnv("deployments")
	h := &http.Server{Addr: *listen, Handler: (&web.Server{Store: s, Keys: keys, Programs: web.ProgramKey("LM_DEPLOYMENTS_KEY")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("deployments is listening", "address", *listen, "sign_in", keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
