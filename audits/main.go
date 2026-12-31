// Command audits follows payers' reviews of an agency's claims, from the first letter
// to the last appeal, and the agency's own reviews.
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

	"loadedmile/audits/fake"
	"loadedmile/audits/pass"
	"loadedmile/audits/store"
	"loadedmile/audits/web"
)

const help = `audits: payers' reviews of claims, and the agency's own

  audits serve -addr 127.0.0.1:8340
  audits demo                          fill an empty database with made-up cases

The database is named by AUDITS_DB, such as postgres://user@127.0.0.1:5432/audits
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "audits:", err)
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
	listen := f.String("addr", or(os.Getenv("ADDR"), "127.0.0.1:8340"), "address to listen on")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "serve", "demo":
	default:
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := or(os.Getenv("AUDITS_DB"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return errors.New("AUDITS_DB is not set. Name a PostgreSQL database, such as postgres://user@127.0.0.1:5432/audits")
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
			return errors.New("this database already has cases. Use an empty one")
		}
		return fake.Demo(ctx, s)
	}
	keys := pass.FromEnv("audits")
	h := &http.Server{Addr: *listen, Handler: (&web.Server{Store: s, Keys: keys, Programs: web.ProgramKey("LM_AUDITS_KEY")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("audits is listening", "address", *listen, "sign_in", keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
