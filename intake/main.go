// Command intake takes in care reports from agencies that chart in another
// product, checks that none is missing, and hands them to billing as trips.
package main

import (
	"context"
	"encoding/json"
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

	"loadedmile/intake/care"
	"loadedmile/intake/desk"
	"loadedmile/intake/fake"
	"loadedmile/intake/pass"
	"loadedmile/intake/score"
	"loadedmile/intake/web"
)

const help = `intake: care reports from any charting product, as trips for billing

  intake serve   -addr 127.0.0.1:8330 [-drop FOLDER] [-behind-https]
  intake setup   agencies.json          add agencies, their people and places
  intake load    AGENCY FILE...         take in files by hand
  intake demo                           fill an empty database with made-up agencies and reports
  intake samples -out FOLDER            write made-up exports from five products
  intake trial   -calls 5000            send made-up exports through and score them (empty database)

The database is named by INTAKE_DB, such as postgres://user@127.0.0.1:5432/intake
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "intake:", err)
		os.Exit(1)
	}
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func open(ctx context.Context) (*desk.Desk, error) {
	dsn := or(os.Getenv("INTAKE_DB"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return nil, errors.New("INTAKE_DB is not set. Name a PostgreSQL database, such as postgres://user@127.0.0.1:5432/intake")
	}
	return desk.Open(ctx, dsn)
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	listen := f.String("addr", or(os.Getenv("ADDR"), "127.0.0.1:8330"), "address to listen on")
	folder := ""
	if d := os.Getenv("DATA_DIR"); d != "" {
		folder = filepath.Join(d, "drop")
	}
	drop := f.String("drop", folder, "folder where files for each agency arrive")
	behind := f.Bool("behind-https", false, "a door in front takes the HTTPS off and sets X-Forwarded-Proto")
	out := f.String("out", "samples", "folder for the made-up files")
	calls := f.Int("calls", 5000, "how many calls to make up")
	seed := f.Uint64("seed", 1, "the same number makes the same calls")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "samples":
		return samples(*out, *calls, *seed)
	case "serve", "setup", "load", "demo", "trial":
	default:
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	d, err := open(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	switch args[0] {
	case "serve":
		if os.Getenv("LM_TRIAL") == "1" {
			*drop = "" // a trial runs on a copy, and the files belong to the real one
		}
		return serve(ctx, d, *listen, *drop, *behind)
	case "setup":
		return setup(ctx, d, f.Args())
	case "load":
		return load(ctx, d, f.Args())
	case "demo", "trial":
		have, err := d.Agencies(ctx)
		if err != nil {
			return err
		}
		if len(have) > 0 {
			return errors.New("this database already has agencies. Use an empty one")
		}
		n := *calls
		if args[0] == "demo" {
			n = min(n, 400)
		}
		r, err := score.Run(ctx, d, n, *seed)
		if err != nil {
			return err
		}
		if args[0] == "demo" {
			fmt.Println("The database has made-up agencies and reports now. Start it with: intake serve")
			return nil
		}
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		if err := e.Encode(r); err != nil {
			return err
		}
		if !r.OK() {
			return errors.New("some checks did not hold")
		}
	}
	return nil
}

func serve(ctx context.Context, d *desk.Desk, listen, drop string, behind bool) error {
	s := &web.Server{Desk: d, Door: &desk.Door{Desk: d}, Keys: pass.FromEnv("intake"), BehindHTTPS: behind}
	h := &http.Server{Addr: listen, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			if handed, notes, err := d.Tick(ctx); err != nil && ctx.Err() == nil {
				slog.Error("the regular work failed", "error", err)
			} else if handed+notes > 0 {
				slog.Info("regular work", "handed_on", handed, "notes", notes)
			}
			if drop != "" {
				if err := d.Collect(ctx, drop); err != nil && ctx.Err() == nil {
					slog.Error("the drop folder", "error", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("intake is listening", "address", listen, "sign_in", s.Keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func setup(ctx context.Context, d *desk.Desk, files []string) error {
	if len(files) != 1 {
		return errors.New("name one file with the agencies")
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		return err
	}
	var x struct {
		Agencies []desk.Settings `json:"agencies"`
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	for _, a := range x.Agencies {
		people, places := a.Staff, a.Places
		if err := d.SaveAgency(ctx, a, "setup"); err != nil {
			return fmt.Errorf("%s: %w", a.AgencyID, err)
		}
		if err := d.SavePeople(ctx, a.AgencyID, people, "setup"); err != nil {
			return fmt.Errorf("%s: %w", a.AgencyID, err)
		}
		if err := d.SavePlaces(ctx, a.AgencyID, append([]care.Place{}, places...), "setup"); err != nil {
			return fmt.Errorf("%s: %w", a.AgencyID, err)
		}
		fmt.Printf("%s: %d people, %d places\n", a.AgencyID, len(people), len(places))
	}
	return nil
}

func load(ctx context.Context, d *desk.Desk, args []string) error {
	if len(args) < 2 {
		return errors.New("name the agency and at least one file")
	}
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	for _, name := range args[1:] {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		files, err := desk.Files(filepath.Base(name), b)
		if err != nil {
			return err
		}
		for n, body := range files {
			r, err := d.Receive(ctx, desk.Incoming{Channel: "upload", Sender: "command line", Name: n, Agency: args[0], Body: body})
			if err != nil {
				return err
			}
			if err := e.Encode(r); err != nil {
				return err
			}
		}
	}
	return nil
}

func samples(out string, calls int, seed uint64) error {
	s := fake.Make(calls, seed)
	n := 0
	for _, a := range s.Agencies {
		dir := filepath.Join(out, a.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "lists.xml"), a.Lists(), 0o644); err != nil {
			return err
		}
		for _, f := range append(append([]fake.File{}, s.Files...), s.Later...) {
			if f.Agency == a {
				if err := os.WriteFile(filepath.Join(dir, f.Name), f.Body, 0o644); err != nil {
					return err
				}
				n++
			}
		}
	}
	fmt.Printf("%d files for %d agencies in %s\n", n, len(s.Agencies), out)
	return nil
}
