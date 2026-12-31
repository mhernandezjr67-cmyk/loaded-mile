// Response measures how fast ambulances arrive, against what the contract with the city says.
//
//	response serve [-addr 127.0.0.1:8945] [-data folder]
//	response migrate
//	response demo      serve, with a made-up year up to today
//	response prove     a made-up year in three cities with crashes, compared with the truth
//
// It needs DATABASE_URL. There is no live mode.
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
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // Windows has no list of time zones

	"loadedmile/response/book"
	"loadedmile/response/door"
	"loadedmile/response/pretend"
	"loadedmile/response/prove"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("use: response serve | migrate | demo | prove")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8945", "address, on this computer only")
	data := fs.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "folder with setup.json")
	seed := fs.Uint64("seed", 1, "prove: another number gives other cities")
	days := fs.Int("days", 365, "prove: made-up days")
	calm := fs.Bool("calm", false, "prove: break nothing")
	out := fs.String("out", "", "prove: also write the report here")
	fs.Parse(args[1:])

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	db, err := book.Open(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	if args[0] == "prove" || args[0] == "demo" {
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname='response'`).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errors.New("this needs an empty database, and this one already has response times")
		}
	}
	if err := book.Migrate(ctx, db); err != nil {
		return err
	}
	b := &book.Book{DB: db, Now: time.Now, Door: door.FromEnv("response", "LM_RESPONSE_KEY")}
	switch args[0] {
	case "migrate":
		return nil
	case "prove":
		rep, err := prove.Run(ctx, db, prove.Plan{Seed: *seed, Days: *days, Calm: *calm}, func(s string) { fmt.Fprintln(os.Stderr, s) })
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(raw))
		if *out != "" {
			if err := os.WriteFile(*out, append(raw, '\n'), 0o644); err != nil {
				return err
			}
		}
		if len(rep.Wrong) > 0 {
			return fmt.Errorf("%d things are wrong", len(rep.Wrong))
		}
		return nil
	case "demo":
		if b.Set, err = book.Parse([]byte(prove.Setup())); err != nil {
			return err
		}
		if err := show(ctx, b); err != nil {
			return err
		}
	case "serve":
		path := filepath.Join(*data, "setup.json")
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) { // the first start writes a made-up one
			if err := errors.Join(os.MkdirAll(*data, 0o700), os.WriteFile(path, []byte(prove.Setup()+"\n"), 0o600)); err != nil {
				return err
			}
		}
		if b.Set, err = book.Load(path); err != nil {
			return err
		}
		if u := os.Getenv("DISPATCH_URL"); u != "" && b.Set.Dispatch == "" {
			b.Set.Dispatch = u
		}
		b.Set.DispatchKey = os.Getenv("LM_DISPATCH_KEY")
	default:
		return fmt.Errorf("there is no command %q", args[0])
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8945")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	go b.Follow(ctx, time.Minute)
	srv := &http.Server{Handler: b.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("response", "page", "http://"+l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// show fills the three contracts with calls from the first of last year's January to yesterday.
func show(ctx context.Context, b *book.Book) error {
	for style, c := range b.Set.Agencies[0].Contracts {
		city := pretend.New(style, 7, c.Zone())
		now := time.Now().In(c.Zone())
		for d := time.Date(2026, 1, 1, 0, 0, 0, 0, c.Zone()); d.Before(now.AddDate(0, 0, -1)); d = d.AddDate(0, 0, 1) {
			for i, x := range city.Day(d) {
				if i == 0 && d.Day()%9 == 0 {
					x.Lost = "arrived"
				}
			}
		}
		out, err := b.TakeFile(ctx, "BAY", c.ContractID, "Demo", "made-up-year.csv", city.File(city.Calls))
		if err != nil {
			return err
		}
		if len(out.Refused) > 0 {
			return fmt.Errorf("the demo: %+v", out.Refused[0])
		}
	}
	return nil
}
