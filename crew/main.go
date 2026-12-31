// Command crew serves the ambulance crews' phone app and the crew desk.
//
//	crew                    run the server
//	crew setpin STAFF_ID    give someone a PIN, read from standard input
package main

import (
	"bufio"
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/crew/server"
)

//go:embed web
var web embed.FS

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "crew:", err)
		os.Exit(1)
	}
}

func env(name, or string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return or
}

// quietly writes a problem down once, and again when it changes or a while has passed.
func quietly() func(error) {
	var last string
	var at time.Time
	return func(err error) {
		if err.Error() != last || time.Since(at) > 10*time.Minute {
			last, at = err.Error(), time.Now()
			log.Print(err)
		}
	}
}

func run() error {
	addr := flag.String("addr", env("ADDR", "127.0.0.1:8095"), "address to listen on")
	dispatch := flag.String("dispatch", env("DISPATCH_URL", "http://127.0.0.1:8090"), "address of the dispatch part")
	charting := flag.String("charting", env("CHARTING_URL", ""), "address of the charting part, for opening a trip's chart")
	protocols := flag.String("protocols", env("PROTOCOLS_URL", ""), "address of the protocols part, whose book the phones carry; its key goes in LM_PROTOCOLS_KEY")
	safety := flag.String("safety", env("SAFETY_URL", ""), "address of the safety part, which takes reports of injuries; its key goes in LM_SAFETY_KEY")
	incidents := flag.String("incidents", env("INCIDENTS_URL", ""), "address of the incidents part, which takes reports of what else went wrong; its key goes in LM_INCIDENTS_KEY")
	every := flag.Duration("every", 4*time.Second, "how often to ask dispatch for news")
	cert := flag.String("tls-cert", "", "HTTPS certificate; phones need HTTPS for location, camera and working with no signal")
	key := flag.String("tls-key", "", "HTTPS private key")
	sample := flag.Bool("sample", false, "made-up people only: everyone's PIN is "+server.SamplePIN)
	access := flag.String("access", "", "address of the shared sign-in part; its key goes in LM_ACCESS_KEY")
	flag.Parse()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL is not set")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	s, err := server.New(ctx, db, &server.Dispatch{URL: strings.TrimRight(*dispatch, "/"), Key: os.Getenv("LM_DISPATCH_KEY")})
	if err != nil {
		return err
	}
	s.ChartURL, s.Sample = strings.TrimRight(*charting, "/"), *sample
	if *protocols != "" {
		s.Protocols = &server.Protocols{URL: strings.TrimRight(*protocols, "/"), Key: os.Getenv("LM_PROTOCOLS_KEY"), HTTP: &http.Client{}}
	}
	if *safety != "" {
		s.Safety = &server.Program{Name: "safety", URL: strings.TrimRight(*safety, "/"), Key: os.Getenv("LM_SAFETY_KEY"), KeyName: "LM_SAFETY_KEY", HTTP: &http.Client{}}
	}
	if *incidents != "" {
		s.Incidents = &server.Program{Name: "incidents", URL: strings.TrimRight(*incidents, "/"), Key: os.Getenv("LM_INCIDENTS_KEY"), KeyName: "LM_INCIDENTS_KEY", HTTP: &http.Client{}}
	}
	if *access != "" {
		key := os.Getenv("LM_ACCESS_KEY")
		if key == "" {
			return errors.New("-access needs LM_ACCESS_KEY, made with: access service-key crew")
		}
		s.Access = &server.Access{URL: strings.TrimRight(*access, "/"), Key: key, HTTP: &http.Client{}}
	}
	if flag.Arg(0) == "setpin" {
		if err := s.Refresh(ctx); err != nil {
			return err
		}
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if err := s.SetPIN(ctx, flag.Arg(1), strings.TrimSpace(line)); err != nil {
			return err
		}
		fmt.Println("PIN set. Their phones are signed out.")
		return nil
	} else if flag.NArg() > 0 {
		return fmt.Errorf("unknown command %q", flag.Arg(0))
	}
	files, err := fs.Sub(web, "web")
	if err != nil {
		return err
	}
	if err := s.Files(files); err != nil {
		return err
	}
	s.ProgramKey = os.Getenv("LM_CREW_KEY")
	if os.Getenv("LM_TRIAL") == "1" {
		log.Print("a trial on a copy of the data: nothing is passed on to dispatch")
	} else {
		go s.Run(ctx, *every, quietly())
	}
	h := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		wait, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		h.Shutdown(wait)
	}()
	if *cert != "" {
		log.Printf("crew app on https://%s, crew desk on https://%s/desk", *addr, *addr)
		err = h.ListenAndServeTLS(*cert, *key)
	} else {
		log.Printf("crew app on http://%s, crew desk on http://%s/desk (without HTTPS, only this computer can use the app)", *addr, *addr)
		err = h.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
