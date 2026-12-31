// Drugs keeps the log of an ambulance agency's controlled drugs, as the DEA's rule of February 5, 2026 asks for.
//
//	drugs serve [-addr 127.0.0.1:8955] [-data folder]
//	drugs migrate
//	drugs demo      serve, with three made-up weeks in the log
//	drugs prove     months of made-up work with crashes, compared with the truth
//
// It needs DATABASE_URL. Charts are read with DRUGS_CHARTING_USER and DRUGS_CHARTING_PIN. There is no live mode.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"loadedmile/drugs/book"
	"loadedmile/drugs/door"
	"loadedmile/drugs/pretend"
	"loadedmile/drugs/prove"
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
		return errors.New("use: drugs serve | migrate | demo | prove")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8955", "address, on this computer only")
	data := fs.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "folder with setup.json")
	seed := fs.Uint64("seed", 1, "prove: another number gives another world")
	days := fs.Int("days", 180, "prove: made-up days")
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
		if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname='drugs'`).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errors.New("this needs an empty database, and this one already has a drug log")
		}
	}
	if err := book.Migrate(ctx, db); err != nil {
		return err
	}
	b := &book.Book{DB: db, Now: time.Now, Quiet: os.Getenv("LM_TRIAL") != "", Door: door.FromEnv("drugs", "LM_DRUGS_KEY")}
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
		if b.Set, err = book.Parse([]byte(prove.Setup(""))); err != nil {
			return err
		}
		if err := show(b); err != nil {
			return err
		}
	case "serve":
		path := filepath.Join(*data, "setup.json")
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) { // the first start writes a made-up one
			if err := errors.Join(os.MkdirAll(*data, 0o700), os.WriteFile(path, []byte(prove.Setup("")+"\n"), 0o600)); err != nil {
				return err
			}
		}
		if b.Set, err = book.Load(path); err != nil {
			return err
		}
		b.Set.User, b.Set.PIN = os.Getenv("DRUGS_CHARTING_USER"), os.Getenv("DRUGS_CHARTING_PIN")
	default:
		return fmt.Errorf("there is no command %q", args[0])
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8955")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	go b.Run(ctx, time.Minute)
	srv := &http.Server{Handler: b.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("drugs", "page", "http://"+l.Addr().String(), "trial", b.Quiet)
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// show writes three made-up weeks that end today into the log.
func show(b *book.Book) error {
	zone, _ := time.LoadLocation("America/Chicago")
	w := pretend.New(uint64(time.Now().UnixNano()), zone, false)
	today := time.Now().In(zone)
	for d := -21; d <= 0; d++ {
		w.Day(today.AddDate(0, 0, d))
	}
	slices.SortStableFunc(w.Papers, func(x, y pretend.Paper) int { return x.Comes.Compare(y.Comes) })
	h := b.Handler()
	for _, x := range w.Papers {
		if x.Comes.After(time.Now()) {
			break
		}
		raw, _ := json.Marshal(x.Body)
		r := httptest.NewRequest("POST", "http://localhost/v1/records", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != 200 {
			return fmt.Errorf("the demo: %s", rec.Body)
		}
	}
	return nil
}
