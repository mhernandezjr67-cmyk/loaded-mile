// Command links carries facts from the joined program app to the parts veterans, hospital,
// estates and members, brings back what they find, and lists what only a person can put right.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Windows and small servers have no time zones of their own

	"loadedmile/links/books"
	"loadedmile/links/carry"
	"loadedmile/links/pass"
	"loadedmile/links/web"
)

const help = `links: carries facts between app and the parts veterans, hospital, estates and members

  links serve -addr 127.0.0.1:8400 -every 1m
  links once                             one look at every agency, then stop

LINKS_DB            the program's own PostgreSQL database
APP_DATABASE_URL    a read-only login to the database of app
APP_SETUP           the setup.json of app
VETERANS_URL HOSPITAL_URL ESTATES_URL MEMBERS_URL
                    the parts. One that is not named is left out
LM_VETERANS_KEY LM_HOSPITAL_KEY LM_ESTATES_KEY LM_MEMBERS_KEY
                    their keys for programs, while the sign-in is on
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "links:", err)
		os.Exit(1)
	}
}

// part reads where a part is. The key may also stand in the address, as the password.
func part(name string) (*carry.Part, error) {
	up := strings.ToUpper(name)
	at, key := os.Getenv(up+"_URL"), os.Getenv("LM_"+up+"_KEY")
	if at == "" {
		return &carry.Part{Name: name}, nil
	}
	u, err := url.Parse(at)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%s_URL is not an address such as http://127.0.0.1:8380", up)
	}
	if p, ok := u.User.Password(); ok {
		key = p
	}
	u.User = nil
	return &carry.Part{Name: name, URL: u.String(), Key: key}, nil
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	listen := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8400"), "address to listen on")
	every := f.Duration("every", time.Minute, "how often to look for changes")
	day := f.String("today", "", "the day to take for today, for trying it with books of another time")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "once" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	if *every < time.Second {
		return errors.New("-every has to be a second or more")
	}
	dsn := cmp.Or(os.Getenv("LINKS_DB"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return errors.New("LINKS_DB is not set. Name a PostgreSQL database, such as postgres://user@127.0.0.1:5432/links")
	}
	if os.Getenv("APP_DATABASE_URL") == "" || os.Getenv("APP_SETUP") == "" {
		return errors.New("APP_DATABASE_URL and APP_SETUP have to name the database and the setup.json of app")
	}
	c := &carry.Carrier{Parts: map[string]*carry.Part{}, Now: time.Now}
	if *day != "" {
		t, err := time.Parse(time.DateOnly, *day)
		if err != nil {
			return errors.New("-today has to be a day such as 2026-05-02")
		}
		c.Now = func() time.Time { return t.Add(18 * time.Hour) }
	}
	var err error
	for _, n := range carry.Order {
		if c.Parts[n], err = part(n); err != nil {
			return err
		}
	}
	b, err := books.Open(ctx, os.Getenv("APP_DATABASE_URL"), os.Getenv("APP_SETUP"))
	if err != nil {
		return err
	}
	defer b.DB.Close()
	c.Books = b
	if c.DB, err = carry.Open(ctx, dsn); err != nil {
		return err
	}
	defer c.DB.Close()
	if args[0] == "once" {
		err := c.Run(ctx)
		for a, r := range c.Rounds() {
			fmt.Printf("%s: %d trips had changed, sent %v\n", a, r.Changed, r.Sent)
		}
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if err := c.Run(ctx); err != nil && ctx.Err() == nil {
				slog.Error("not everything was carried", "error", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(*every):
			}
		}
	}()
	keys := pass.FromEnv("links")
	h := &http.Server{Addr: *listen, Handler: (&web.Server{Carrier: c, Keys: keys, Programs: web.ProgramKey("LM_LINKS_KEY")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		x, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		h.Shutdown(x) //nolint:errcheck // the program ends either way
	}()
	slog.Info("links is listening", "address", *listen, "sign_in", keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		stop()
		<-done
		return err
	}
	<-done
	return nil
}
