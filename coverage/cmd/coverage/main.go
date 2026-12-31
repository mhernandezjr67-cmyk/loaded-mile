// Command coverage finds out who covered a patient on the day of a trip.
//
//	coverage check -setup setup.json -in question.json
//	coverage serve -setup setup.json -data folder [-addr 127.0.0.1:8970]
//	coverage pretend [-addr 127.0.0.1:8971]
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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

	"loadedmile/coverage"
	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/pretend"
	"loadedmile/coverage/serve"
	"loadedmile/coverage/status"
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
			if *setup == "" && *data == "" && os.Getenv("DATA_DIR") != "" {
				err = managed(*addr)
			} else {
				err = service(*setup, *data, *addr)
			}
		case "pretend":
			pass := os.Getenv("COVERAGE_PRETEND_PASSWORD")
			if pass == "" {
				err = errors.New("COVERAGE_PRETEND_PASSWORD is empty")
			} else {
				err = listen(*addr, &pretend.House{User: "pretend", Password: pass, Policies: pretend.People(), Claims: pretend.Claims(), Medicare: "CMS"})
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

// managed is how the ops part starts this one: only an address, the folder in
// DATA_DIR, and in test mode the made-up payers built in. Without a setup of its
// own outside test mode it stops, and says so.
func managed(addr string) error {
	data := os.Getenv("DATA_DIR")
	if setup := os.Getenv("COVERAGE_SETUP"); setup != "" {
		return service(setup, data, addr)
	}
	if os.Getenv("LM_TEST") != "1" {
		return errors.New("COVERAGE_SETUP must name the setup file")
	}
	c, err := serve.ReadSetup(bytes.NewReader(coverage.SampleSetup))
	if err != nil {
		return err
	}
	b := make([]byte, 16)
	rand.Read(b)
	pass := hex.EncodeToString(b)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	go http.Serve(l, &pretend.House{User: "pretend", Password: pass, Policies: pretend.People(), Claims: pretend.Claims(), Medicare: "CMS"})
	os.Setenv("COVERAGE_PRETEND_PASSWORD", pass)
	k, err := link.New(link.Settings{URL: "http://" + l.Addr().String() + "/", Username: "pretend", PasswordEnv: "COVERAGE_PRETEND_PASSWORD"}, c.SenderID, true)
	if err != nil {
		return err
	}
	s, err := serve.Open(data)
	if err != nil {
		return err
	}
	who := &check.Checker{Config: c, Carrier: k, Now: time.Now, Keep: s.Keep, Rulings: s.Rulings}
	return start(addr, who, s)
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
	return start(addr, c, s)
}

// start puts all three kinds of questions behind one address, over one connection.
func start(addr string, c *check.Checker, s *serve.Store) error {
	l := c.Carrier.(*link.Core)
	d := &auth.Desk{Config: c.Config, Carrier: l, Now: c.Now, Keep: s.KeepAuth, Log: s.LogAuth}
	list, err := s.Auths()
	if err != nil {
		return err
	}
	d.Load(list)
	return listen(addr, serve.Locked(serve.Handler(c, &status.Asker{Config: c.Config, Carrier: l, Now: c.Now, Keep: s.KeepStatus}, d, s)))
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
