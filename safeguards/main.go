// Safeguards keeps the work that the HIPAA Security Rule asks of a billing company, and its proof.
//
//	safeguards serve  the screen and the JSON interface, with the database in DATABASE_URL
//	safeguards demo   a made-up company, in an empty database
//
// It sends nothing anywhere. It asks the other parts on this computer what they can prove.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // on a computer without its own list

	"loadedmile/safeguards/door"
	"loadedmile/safeguards/fake"
	"loadedmile/safeguards/read"
	"loadedmile/safeguards/store"
	"loadedmile/safeguards/web"
)

const help = `safeguards serve [-addr 127.0.0.1:8380] [-every 1h]   the screen
safeguards demo                                          a made-up company, in an empty database

DATABASE_URL names a PostgreSQL database. The README lists the other settings.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "safeguards:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	addr := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8380"), "address to listen on")
	every := f.Duration("every", time.Hour, "how often to ask the other parts")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "demo" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr has to be on this computer, such as 127.0.0.1:8380. People come in through the access folder")
	}
	s, err := store.Open(ctx, dsn, os.Getenv("LM_TIMEZONE"))
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if args[0] == "demo" {
		return fake.Demo(ctx, s)
	}
	from := read.From{Access: os.Getenv("ACCESS_URL"), AccessKey: os.Getenv("LM_ACCESS_KEY"), Ops: os.Getenv("OPS_URL"), Privacy: os.Getenv("PRIVACY_URL"), PrivacyKey: os.Getenv("LM_PRIVACY_KEY"), HTTP: &http.Client{Timeout: 2 * time.Minute}}
	go from.Mind(ctx, s, *every, func(err error) { slog.Warn("another part was not read, and will be asked again", "error", err) })
	h := &http.Server{Addr: *addr, Handler: (&web.Server{Store: s, Door: door.FromEnv("safeguards", "LM_SAFEGUARDS_KEY"), Again: func(ctx context.Context) error { return from.All(ctx, s, true) }}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 3 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("safeguards is open", "address", "http://"+*addr)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
