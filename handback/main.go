// Command handback gives an agency all the data that is held for it, in plain files that are
// proved against the books, and follows the steps when an agency leaves.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // Windows and small servers have no time zones of their own

	"loadedmile/handback/books"
	"loadedmile/handback/pack"
	"loadedmile/handback/pass"
	"loadedmile/handback/store"
	"loadedmile/handback/web"
)

const help = `handback: an agency's whole data, given back in plain files

  handback serve -addr 127.0.0.1:8420
  handback make -agency BAY -out FILE.zip      one package, without a server

APP_DATABASE_URL   a read-only login to the database of app
APP_SETUP          the setup.json of app
HANDBACK_DB        serve only: its own PostgreSQL database
DATA_DIR           serve only: a folder for packages that wait to be fetched
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "handback:", err)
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
	listen := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8420"), "address to listen on")
	agency := f.String("agency", "", "the agency to pack")
	out := f.String("out", "", "the file to write")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "make" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	if os.Getenv("APP_DATABASE_URL") == "" || os.Getenv("APP_SETUP") == "" {
		return errors.New("APP_DATABASE_URL and APP_SETUP have to name the database and the setup.json of app")
	}
	b, err := books.Open(ctx, os.Getenv("APP_DATABASE_URL"), os.Getenv("APP_SETUP"))
	if err != nil {
		return err
	}
	defer b.DB.Close()
	if args[0] == "make" {
		return once(ctx, b, *agency, *out)
	}
	dsn, dir := cmp.Or(os.Getenv("HANDBACK_DB"), os.Getenv("DATABASE_URL")), os.Getenv("DATA_DIR")
	if dsn == "" || dir == "" {
		return errors.New("HANDBACK_DB and DATA_DIR have to name a PostgreSQL database and a folder")
	}
	s, err := store.Open(ctx, dsn, filepath.Join(dir, "packages"), b)
	if err != nil {
		return err
	}
	defer s.Close()
	keys := pass.FromEnv("handback")
	h := &http.Server{Addr: *listen, Handler: (&web.Server{Store: s, Keys: keys, Programs: web.ProgramKey("LM_HANDBACK_KEY")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: time.Hour, IdleTimeout: 2 * time.Minute}
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if err := s.Sweep(ctx); err != nil {
					slog.Error("old packages could not be deleted", "error", err)
				}
			case <-ctx.Done():
				x, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				h.Shutdown(x) //nolint:errcheck // the program ends either way
				return
			}
		}
	}()
	slog.Info("handback is listening", "address", *listen, "sign_in", keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func once(ctx context.Context, b *books.Books, agency, out string) error {
	if agency == "" || out == "" {
		return errors.New("name the agency with -agency and the file with -out")
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	r, err := pack.Make(ctx, b, agency, "the command line", f)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(out)
		return err
	}
	for _, c := range r.Checks {
		fmt.Printf("%-4s %s", map[bool]string{true: "ok", false: "NO"}[c.OK], c.What)
		if c.Why != "" {
			fmt.Printf(": %s", c.Why)
		}
		fmt.Println()
	}
	fmt.Printf("%s, %d bytes, SHA-256 %s\n", out, r.Bytes, r.SHA256)
	if !r.OK() {
		return errors.New("the package does not agree with the books")
	}
	return nil
}
