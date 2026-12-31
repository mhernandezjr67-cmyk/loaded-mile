// Command lastpayer looks for somebody else who has to pay, or can pay, for a ride
// of a patient without insurance, and watches the last days. See README.md.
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
	"syscall"
	"time"
	_ "time/tzdata"

	"loadedmile/lastpayer/door"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "lastpayer:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "serve" {
		return errors.New("usage: LM_TEST=1 lastpayer serve [-addr 127.0.0.1:9005] [-data folder] [-every 10m]")
	}
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := f.String("addr", "127.0.0.1:9005", "address on this computer")
	data := f.String("data", os.Getenv("DATA_DIR"), "a private folder for what people found out and did")
	every := f.Duration("every", 10*time.Minute, "how often the books are read")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if os.Getenv("LM_TEST") == "" {
		return errors.New("only test mode exists: set LM_TEST=1. A billing expert, a lawyer and a security reviewer have to look at this before real use")
	}
	if h, _, err := net.SplitHostPort(*addr); err != nil || !here(h) {
		return fmt.Errorf("the address must be on this computer, such as 127.0.0.1:9005, not %q", *addr)
	}
	if *data == "" {
		return errors.New("serve needs -data or DATA_DIR")
	}
	if *every < 100*time.Millisecond {
		return errors.New("every must be a time such as 10m")
	}
	d, err := openDesk(*data, time.Now)
	if err != nil {
		return err
	}
	lacks := ""
	done := make(chan struct{})
	dsn, setup := os.Getenv("APP_DATABASE_URL"), os.Getenv("APP_SETUP")
	switch {
	case os.Getenv("LM_TRIAL") != "":
		lacks = "This is a trial on a copy, so the books are not read."
		close(done)
	case dsn == "" || setup == "":
		lacks = "The books are not read, because APP_DATABASE_URL and APP_SETUP are not set. Rides come only from other programs."
		close(done)
	default:
		b, err := openBooks(ctx, dsn, setup)
		if err != nil {
			return err
		}
		go func() {
			defer close(done)
			defer b.db.Close()
			for {
				d.look(ctx, b)
				select {
				case <-ctx.Done():
					return
				case <-time.After(*every):
				}
			}
		}()
	}
	s := &http.Server{Addr: *addr, Handler: d.site(door.FromEnv("lastpayer", "LM_LASTPAYER_KEY"), lacks), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
	go func() {
		<-ctx.Done()
		end, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		s.Shutdown(end) //nolint:errcheck // the program is ending
	}()
	slog.Info("lastpayer is ready", "address", "http://"+*addr, "waits_for", lacks)
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}
