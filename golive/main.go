// Golive keeps one list of everything that has to be settled before real use: what no part could verify, what is not
// built, and who can answer it.
//
//	golive serve  the screen and the JSON interface, with the database in DATABASE_URL
//	golive list   prints the list as JSON, without a database
//
// It sends nothing anywhere. It reads what the folders beside it say about themselves in their README.md.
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
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // on a computer without its own list

	"loadedmile/golive/door"
	"loadedmile/golive/gather"
	"loadedmile/golive/store"
	"loadedmile/golive/web"
)

const help = `golive serve [-addr 127.0.0.1:8420] [-root ..] [-every 1h]   the screen
golive list  [-root ..]                                the list as JSON, without a database

DATABASE_URL names a PostgreSQL database. The README lists the other settings.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "golive:", err)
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
	addr := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8420"), "address to listen on")
	every := f.Duration("every", time.Hour, "how often to read the other folders")
	root := f.String("root", cmp.Or(os.Getenv("LM_ROOT"), ".."), "the folder that holds all parts")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "list" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	if args[0] == "list" {
		b, err := gather.Read(*root)
		if err != nil {
			return err
		}
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", " ")
		return e.Encode(map[string]any{"points": b.Points, "silent": b.Silent})
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr has to be on this computer, such as 127.0.0.1:8420. People come in through the access folder")
	}
	s, err := store.Open(ctx, dsn, os.Getenv("LM_TIMEZONE"))
	if err != nil {
		return err
	}
	defer s.DB.Close()
	book := &store.Shelf{Root: *root, Store: s}
	if err := book.Read(ctx); err != nil {
		slog.Warn("the parts were not read, and will be asked again", "error", err)
	}
	go func() {
		for range time.Tick(*every) {
			if err := book.Read(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("the parts were not read, and will be asked again", "error", err)
			}
		}
	}()
	h := &http.Server{Addr: *addr, Handler: (&web.Server{Store: s, Door: door.FromEnv("golive", "LM_GOLIVE_KEY"), Book: book.Last, Again: book.Read}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 3 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("golive is open", "address", "http://"+*addr)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
