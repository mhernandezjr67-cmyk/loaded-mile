// Paperpay turns payment notices on paper into the payment files the other parts
// read. Made-up data only.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"loadedmile/app/parts"
	"loadedmile/paperpay/door"
)

const usage = `paperpay types payment notices on paper into the books, balanced to the check.

  paperpay serve [-addr 127.0.0.1:8998] [-data data]

It reads the joined program's claims (APP_DATABASE_URL) and its setup.json (APP_SETUP),
and the scans in the mailroom (MAILROOM_URL, may be left out).
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "paperpay:", err)
		os.Exit(1)
	}
}

func readSetup(path string) (*parts.Setup, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("app's setup cannot be read: %w", err)
	}
	s := &parts.Setup{}
	if err := json.Unmarshal(raw, s); err != nil {
		return nil, fmt.Errorf("app's setup cannot be read: %w", err)
	}
	if !s.MadeUp {
		return nil, errors.New("app's setup does not say made_up_data. This program is for made-up data only")
	}
	return s, nil
}

func ours(at string) bool {
	u, err := url.Parse(at)
	if err != nil || u.Scheme != "http" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if args[0] != "serve" {
		fmt.Print(usage)
		return fmt.Errorf("there is no command %q", args[0])
	}
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8998"), "the pages and the JSON interface; this computer only")
	data := f.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "where the notices and files are kept")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("the address must be on this computer, such as 127.0.0.1:8998, not %q", *addr)
	}
	d, err := openDesk(*data)
	if err != nil {
		return err
	}
	setup, dsn, mail := os.Getenv("APP_SETUP"), os.Getenv("APP_DATABASE_URL"), os.Getenv("MAILROOM_URL")
	if mail != "" && !ours(mail) {
		return errors.New("MAILROOM_URL must be on this computer")
	}
	d.set = func() (*parts.Setup, error) { return readSetup(setup) }
	d.books = &appBooks{dsn}
	if at := os.Getenv("PAPERPAY_CLOCK_FILE"); at != "" && os.Getenv("LM_TEST") != "" { // tests move the time
		d.now = func() time.Time {
			for range 50 {
				raw, err := os.ReadFile(at)
				if t, e := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw))); err == nil && e == nil {
					return t
				}
				time.Sleep(5 * time.Millisecond)
			}
			slog.Error("the test clock cannot be read", "file", at)
			os.Exit(1)
			return time.Time{}
		}
	}
	lacks := ""
	switch {
	case dsn == "":
		lacks = "Set APP_DATABASE_URL to the joined program's database."
	case setup == "":
		lacks = "Set APP_SETUP to the joined program's setup.json."
	}
	s := &http.Server{Addr: *addr, Handler: d.site(door.FromEnv("paperpay", "LM_PAPERPAY_KEY"), newMailroom(mail), lacks), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		end, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		s.Shutdown(end) //nolint:errcheck // the program is ending
	}()
	slog.Info("paperpay is ready", "address", "http://"+*addr, "waits_for", lacks)
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
