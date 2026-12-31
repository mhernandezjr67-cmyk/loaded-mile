// Command salestax works out Texas sales tax on a billing company's fees and prepares the
// returns.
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

	"loadedmile/salestax/demo"
	"loadedmile/salestax/pass"
	"loadedmile/salestax/store"
	"loadedmile/salestax/web"
)

const help = `salestax: Texas sales tax on a billing company's fees

  salestax serve -addr 127.0.0.1:8370
  salestax demo                          fill an empty database with a made-up company

The database is named by SALESTAX_DB, such as postgres://user@127.0.0.1:5432/salestax
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "salestax:", err)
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
	listen := f.String("addr", or(os.Getenv("ADDR"), "127.0.0.1:8370"), "address to listen on")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "demo" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := or(os.Getenv("SALESTAX_DB"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return errors.New("SALESTAX_DB is not set. Name a PostgreSQL database, such as postgres://user@127.0.0.1:5432/salestax")
	}
	s, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer s.Close()
	if args[0] == "demo" {
		if _, _, err := s.Company(ctx); err == nil {
			return errors.New("this database already has a company. Use an empty one")
		}
		return demo.Fill(ctx, s)
	}
	keys := pass.FromEnv("salestax")
	h := &http.Server{Addr: *listen, Handler: (&web.Server{Store: s, Keys: keys, Programs: web.ProgramKey("LM_SALESTAX_KEY")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("salestax is listening", "address", *listen, "sign_in", keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
