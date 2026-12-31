// Command coverage finds out who covered a patient on the day of a trip.
//
//	coverage check -setup setup.json -in question.json
//	coverage serve -setup setup.json -data folder [-addr 127.0.0.1:8970]
//	coverage pretend [-addr 127.0.0.1:8971]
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

	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/pretend"
	"loadedmile/coverage/serve"
)

func main() {
	err := errors.New("usage: coverage check|serve|pretend (see README.md)")
	if len(os.Args) > 1 {
		f := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
		setup := f.String("setup", "", "the setup file")
		in := f.String("in", "-", "the question, or - for standard input")
		data := f.String("data", "", "a private folder for questions, answers and rulings")
		addr := f.String("addr", map[string]string{"pretend": "127.0.0.1:8971"}[os.Args[1]], "address on this computer")
		f.Parse(os.Args[2:])
		if *addr == "" {
			*addr = "127.0.0.1:8970"
		}
		switch os.Args[1] {
		case "check":
			err = one(*setup, *in, *data)
		case "serve":
			err = service(*setup, *data, *addr)
		case "pretend":
			pass := os.Getenv("COVERAGE_PRETEND_PASSWORD")
			if pass == "" {
				err = errors.New("COVERAGE_PRETEND_PASSWORD is empty")
			} else {
				err = listen(*addr, &pretend.House{User: "pretend", Password: pass, Policies: pretend.People(), Medicare: "CMS"})
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "coverage:", err)
		os.Exit(1)
	}
}

func checker(setup string) (*check.Checker, error) {
	r, err := os.Open(setup)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	c, err := serve.ReadSetup(r)
	if err != nil {
		return nil, err
	}
	l, err := link.From(c)
	if err != nil {
		return nil, err
	}
	return &check.Checker{Config: c, Carrier: l, Now: time.Now}, nil
}

func one(setup, in, data string) error {
	c, err := checker(setup)
	if err != nil {
		return err
	}
	r := io.Reader(os.Stdin)
	if in != "-" {
		f, err := os.Open(in)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	var q check.Question
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil {
		return err
	}
	if data != "" {
		s, err := serve.Open(data)
		if err != nil {
			return err
		}
		c.Keep, c.Rulings = s.Keep, s.Rulings
	}
	out, err := c.Check(context.Background(), q)
	if err != nil {
		return err
	}
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	return e.Encode(out)
}

func service(setup, data, addr string) error {
	if data == "" {
		return errors.New("serve needs -data")
	}
	c, err := checker(setup)
	if err != nil {
		return err
	}
	s, err := serve.Open(data)
	if err != nil {
		return err
	}
	c.Keep, c.Rulings = s.Keep, s.Rulings
	return listen(addr, serve.Handler(c, s))
}

func listen(addr string, h http.Handler) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("the address must be on this computer, such as 127.0.0.1:8970")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		end, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(end)
	}()
	fmt.Fprintln(os.Stderr, "listening on http://"+addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
