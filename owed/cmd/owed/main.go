// Command owed works out what Texas law makes a private plan pay for a trip.
//
//	owed check -rates rates.json -in cases.json [-as-of 2026-12-30]
//	owed serve -rates rates.json [-addr 127.0.0.1:8985]
package main

import (
	"bytes"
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

	"loadedmile/owed"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "owed:", err)
		os.Exit(1)
	}
}

func run(args []string, w io.Writer) error {
	usage := errors.New("usage: owed check|serve (see README.md)")
	if len(args) == 0 {
		return usage
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	rates := f.String("rates", os.Getenv("OWED_RATES"), "the list of published rates")
	in := f.String("in", "", "the cases")
	asOf := f.String("as-of", time.Now().Format(time.DateOnly), "the day to answer for")
	addr := f.String("addr", "127.0.0.1:8985", "address on this computer")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "check" && args[0] != "serve" {
		return usage
	}
	t, err := table(*rates)
	if err != nil {
		return err
	}
	if args[0] == "serve" {
		return serve(*addr, t)
	}
	b, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	var q owed.Request
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil {
		return fmt.Errorf("%s: %w", *in, err)
	}
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(t.Answer(q, *asOf))
}

// table opens the rates. Only a test setup falls back to the made-up ones.
func table(name string) (*owed.Table, error) {
	if name == "" {
		if os.Getenv("LM_TEST") == "1" {
			return owed.ReadTable(bytes.NewReader(owed.SampleRates))
		}
		return nil, errors.New("-rates or OWED_RATES must name the list of published rates")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return owed.ReadTable(f)
}

func serve(addr string, t *owed.Table) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("the address must be on this computer, such as 127.0.0.1:8985")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: owed.Handler(t, time.Now), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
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
