// Command fleet looks after an ambulance agency's vehicles and what is on them: service
// by miles and date, faults and repairs, dated papers, costs, and supplies by lot.
//
//	fleet serve            run the program
//	fleet serve -sample    the same, with a made-up agency and four months of made-up work
package main

import (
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

	"loadedmile/fleet/sample"
	"loadedmile/fleet/server"
	"loadedmile/state/pass"
	parts "loadedmile/state/server"
)

//go:embed web
var web embed.FS

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "fleet:", err)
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
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if args[0] != "serve" {
			return fmt.Errorf("there is no command %q; write: fleet serve", args[0])
		}
		args = args[1:]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := f.String("addr", env("ADDR", "127.0.0.1:8094"), "address to listen on")
	dispatch := f.String("dispatch", env("DISPATCH_URL", ""), "address of the dispatch part; its key goes in LM_DISPATCH_KEY")
	crew := f.String("crew", env("CREW_URL", ""), "address of the crew part; its key goes in LM_CREW_KEY")
	charting := f.String("charting", env("CHARTING_URL", ""), "address of the charting part")
	user := f.String("charting-user", env("CHARTING_USER", "BILL-1"), "charting's office sign-in; its PIN goes in CHARTING_PIN")
	every := f.Duration("every", 30*time.Second, "how often to ask the other parts for news")
	trial := f.Bool("trial", os.Getenv("LM_TRIAL") == "1", "tell other parts nothing")
	made := f.Bool("sample", false, "a made-up agency with four months of made-up work")
	f.Parse(args) //nolint:errcheck // it exits by itself
	if f.NArg() > 0 {
		return fmt.Errorf("%q does not belong here", f.Arg(0))
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL is not set")
	}
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	s, err := server.New(ctx, db)
	if err != nil {
		return err
	}
	s.Gated, s.Trial = pass.FromEnv("fleet") != nil, *trial
	if s.Zone, err = time.LoadLocation(env("LM_TIMEZONE", "America/Chicago")); err != nil {
		return err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if *dispatch != "" {
		s.Dispatch = &server.Part{Name: "Dispatch", URL: *dispatch, Key: os.Getenv("LM_DISPATCH_KEY"), HTTP: client}
	}
	if *crew != "" {
		s.Crews = &server.Part{Name: "The crews' program", URL: *crew, Key: os.Getenv("LM_CREW_KEY"), HTTP: client}
	}
	if pin := os.Getenv("CHARTING_PIN"); *charting != "" && pin != "" {
		s.Charts = &parts.Charting{URL: *charting, UserID: *user, PIN: pin, Device: "fleet"}
	} else if *charting != "" {
		log.Print("charts are not read, because CHARTING_PIN is not set: nothing used on a trip comes off the supplies by itself")
	}
	files, err := fs.Sub(web, "web")
	if err != nil {
		return err
	}
	if err := s.Files(files); err != nil {
		return err
	}
	if *made {
		var there bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fleet.agencies WHERE agency_id=$1)`, sample.Agency).Scan(&there); err != nil {
			return err
		}
		if !there {
			log.Print("living four months at a made-up agency; this takes a moment")
			c, err := sample.Fill(ctx, s, 120, 1)
			if err != nil {
				return err
			}
			log.Printf("%+v", c)
		}
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	worked := make(chan struct{})
	go func() { defer close(worked); s.Run(ctx, *every) }()
	defer func() { <-worked }()
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		wait, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(wait) //nolint:errcheck // the process is ending
	}()
	log.Printf("fleet on http://%s", l.Addr())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
