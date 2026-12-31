// Command veterans looks after trips VA may pay for: telling VA of an emergency in time,
// which of VA's ways to pay fits, each way's last day, and when a veteran may not be billed.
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

	"loadedmile/veterans/fake"
	"loadedmile/veterans/pass"
	"loadedmile/veterans/store"
	"loadedmile/veterans/web"
)

const help = `veterans: ambulance trips the Department of Veterans Affairs may pay for

  veterans serve -addr 127.0.0.1:8380
  veterans demo                          fill an empty database with made-up trips

The database is named by VETERANS_DB, such as postgres://user@127.0.0.1:5432/veterans
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "veterans:", err)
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
	listen := f.String("addr", or(os.Getenv("ADDR"), "127.0.0.1:8380"), "address to listen on")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "demo" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := or(os.Getenv("VETERANS_DB"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return errors.New("VETERANS_DB is not set. Name a PostgreSQL database, such as postgres://user@127.0.0.1:5432/veterans")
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
			return errors.New("this database already has trips. Use an empty one")
		}
		return fake.Demo(ctx, s)
	}
	keys := pass.FromEnv("veterans")
	go func() { // last days pass while nobody writes anything
		for t := time.NewTicker(15 * time.Minute); ; {
			if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				slog.Error("looking at the open trips again", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	h := &http.Server{Addr: *listen, Handler: (&web.Server{Store: s, Keys: keys, Programs: web.ProgramKey("LM_VETERANS_KEY")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("veterans is listening", "address", *listen, "sign_in", keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
