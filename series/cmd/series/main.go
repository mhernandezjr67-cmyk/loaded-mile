// Command series looks after patients who ride by ambulance again and again.
//
//	series check -in cases.json [-as-of 2026-12-30]
//	series serve -data folder [-addr 127.0.0.1:8990]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"loadedmile/series"
	"loadedmile/series/desk"
	"loadedmile/series/door"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "series:", err)
		os.Exit(1)
	}
}

func run(args []string, w io.Writer) error {
	usage := errors.New("usage: series check|serve (see README.md)")
	if len(args) == 0 {
		return usage
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	in := f.String("in", "", "the cases")
	asOf := f.String("as-of", time.Now().Format(time.DateOnly), "the day to answer for")
	addr := f.String("addr", "127.0.0.1:8990", "address on this computer")
	data := f.String("data", os.Getenv("DATA_DIR"), "a private folder for what people write down")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "serve":
		return serve(*addr, *data)
	case "check":
		b, err := os.ReadFile(*in)
		if err != nil {
			return err
		}
		q, err := series.Read(b)
		if err != nil {
			return fmt.Errorf("%s: %w", *in, err)
		}
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		return e.Encode(series.All(q, *asOf))
	}
	return usage
}

func serve(addr, data string) error {
	if data == "" {
		return errors.New("serve needs -data or DATA_DIR")
	}
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("the address must be on this computer, such as 127.0.0.1:8990")
	}
	s, err := desk.Open(data, time.Now)
	if err != nil {
		return err
	}
	defer s.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: desk.Guarded(s, door.FromEnv("series", "LM_SERIES_KEY")), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		end, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(end)
	}()
	fmt.Fprintln(os.Stderr, "listening on http://"+addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}
