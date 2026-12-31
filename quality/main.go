// Command quality is the clinical quality program for an ambulance agency: national
// measures, chart review, feedback to crews, and the medical director's report.
//
//	quality serve                                 run the program
//	quality serve -sample                         the same, with a made-up agency and a year of made-up charts
//	quality person AGENCY USER_ID ROLE NAME [CREW_ID]   add a person; the PIN is read from QUALITY_PIN
//	quality read AGENCY FILE...                   read care reports from NEMSIS files
//	quality measures FILE...                      say how the reports in NEMSIS files do, and keep nothing
package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/quality/measure"
	"loadedmile/quality/server"
	"loadedmile/state/nemsis"
	"loadedmile/state/pass"
	parts "loadedmile/state/server"
)

//go:embed web
var web embed.FS

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "quality:", err)
		os.Exit(1)
	}
}

func env(name, or string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return or
}

func run(args []string) error {
	command := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch command {
	case "serve":
		return serve(ctx, args)
	case "person":
		if len(args) != 4 && len(args) != 5 {
			return errors.New("write: quality person AGENCY USER_ID ROLE NAME [CREW_ID]")
		}
		pin := os.Getenv("QUALITY_PIN")
		if pin == "" {
			return errors.New("set QUALITY_PIN to the person's PIN first, so that it is not in the command")
		}
		s, done, err := open(ctx)
		if err != nil {
			return err
		}
		defer done()
		if err := s.AddAgency(ctx, args[0], ""); err != nil {
			return err
		}
		p := server.Person{AgencyID: args[0], UserID: args[1], Role: args[2], Name: args[3]}
		if len(args) == 5 {
			p.CrewID = args[4]
		}
		_, err = s.SavePerson(ctx, nil, p, pin)
		return err
	case "read":
		if len(args) < 2 {
			return errors.New("write: quality read AGENCY FILE...")
		}
		s, done, err := open(ctx)
		if err != nil {
			return err
		}
		defer done()
		if err := s.AddAgency(ctx, args[0], ""); err != nil {
			return err
		}
		for _, f := range args[1:] {
			b, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			got, err := s.Take(ctx, args[0], "", b)
			if err != nil {
				return fmt.Errorf("%s: %w", f, err)
			}
			fmt.Printf("%s: %d new, %d changed, %d the same, %d to review\n", f, got.New, got.Changed, got.Same, got.Reviews)
		}
		return nil
	case "measures":
		return measures(args)
	}
	return fmt.Errorf("there is no command %q", command)
}

func measures(files []string) error {
	if len(files) == 0 {
		return errors.New("name at least one file")
	}
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		top, err := nemsis.Read(bytes.NewReader(b))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		for _, f := range measure.Read(top) {
			fmt.Printf("%s: report %s\n", name, f.Number)
			for _, r := range measure.Look(f) {
				word := "not met"
				if r.Met {
					word = "met"
				}
				fmt.Printf("  %-16s %-8s %s\n", r.ID, word, r.Why)
			}
			for _, w := range measure.Why(f) {
				fmt.Printf("  review: %s: %s\n", w.Code, w.Detail)
			}
		}
	}
	return nil
}

func open(ctx context.Context) (*server.Server, func(), error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return nil, nil, errors.New("DATABASE_URL is not set")
	}
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, nil, err
	}
	s, err := server.New(ctx, db)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	s.Gated = pass.FromEnv("quality") != nil
	if s.Zone, err = time.LoadLocation(env("LM_TIMEZONE", "America/Chicago")); err != nil {
		db.Close()
		return nil, nil, err
	}
	return s, db.Close, nil
}

func serve(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := f.String("addr", env("ADDR", "127.0.0.1:8097"), "address to listen on")
	charting := f.String("charting", env("CHARTING_URL", ""), "address of the charting part")
	user := f.String("charting-user", env("CHARTING_USER", "BILL-1"), "charting's office sign-in; its PIN goes in CHARTING_PIN")
	every := f.Duration("every", 30*time.Second, "how often to look for finished charts")
	sample := f.Bool("sample", false, "a made-up agency with a year of made-up charts")
	f.Parse(args) //nolint:errcheck // it exits by itself
	if f.NArg() > 0 {
		return fmt.Errorf("%q does not belong here", f.Arg(0))
	}
	s, done, err := open(ctx)
	if err != nil {
		return err
	}
	defer done()
	if *charting != "" {
		s.Charts = &parts.Charting{URL: *charting, UserID: *user, PIN: os.Getenv("CHARTING_PIN"), Device: "quality"}
	}
	files, err := fs.Sub(web, "web")
	if err != nil {
		return err
	}
	if err := s.Files(files); err != nil {
		return err
	}
	if *sample {
		if err := addSample(ctx, s); err != nil {
			return err
		}
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	worked := make(chan struct{})
	go func() { defer close(worked); s.Run(ctx, *every) }()
	defer func() { <-worked }()
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		wait, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(wait) //nolint:errcheck // the process is ending
	}()
	log.Printf("quality on http://%s", l.Addr())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
