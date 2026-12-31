// Command hours keeps what ambulance crews worked, and works out what they are owed for it
// by the federal overtime rules. It pays nobody.
//
//	hours serve            run the program
//	hours serve -sample    the same, with a made-up agency and ten weeks of made-up shifts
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

	"loadedmile/hours/sample"
	"loadedmile/hours/server"
	"loadedmile/state/pass"
)

//go:embed web
var web embed.FS

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "hours:", err)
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
			return fmt.Errorf("there is no command %q; write: hours serve", args[0])
		}
		args = args[1:]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := f.String("addr", env("ADDR", "127.0.0.1:8093"), "address to listen on")
	dispatch := f.String("dispatch", env("DISPATCH_URL", ""), "address of the dispatch part; its key goes in LM_DISPATCH_KEY")
	crew := f.String("crew", env("CREW_URL", ""), "address of the crew part; its key goes in LM_CREW_KEY")
	train := f.String("training", env("TRAINING_URL", ""), "address of the training part; its key goes in LM_TRAINING_KEY")
	every := f.Duration("every", time.Minute, "how often to ask the other parts for news")
	made := f.Bool("sample", false, "a made-up agency with ten weeks of made-up shifts")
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
	s.Gated = pass.FromEnv("hours") != nil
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
	if *train != "" {
		s.Training = &server.Part{Name: "The training part", URL: *train, Key: os.Getenv("LM_TRAINING_KEY"), HTTP: client}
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
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM hours.agencies WHERE agency_id=$1)`, sample.Agency).Scan(&there); err != nil {
			return err
		}
		if !there {
			log.Print("making ten weeks at a made-up agency")
			c, err := sample.Fill(ctx, s, 10, 1)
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
	log.Printf("hours on http://%s", l.Addr())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
