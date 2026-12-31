// Command enroll says whether an agency may bill a payer for a trip, and what
// runs out next.
//
//	enroll check -record record.json -in trips.json [-as-of 2026-12-30]
//	enroll deadlines -record record.json [-as-of 2026-12-30]
//	enroll serve [-addr 127.0.0.1:8980] [-data folder]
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

	"loadedmile/enroll"
	"loadedmile/enroll/desk"
	"loadedmile/enroll/door"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "enroll:", err)
		os.Exit(1)
	}
}

func run(args []string, w io.Writer) error {
	usage := errors.New("usage: enroll check|deadlines|serve (see README.md)")
	if len(args) == 0 {
		return usage
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	record := f.String("record", "", "the agency's record file")
	in := f.String("in", "", "the trips file")
	asOf := f.String("as-of", time.Now().Format(time.DateOnly), "the day to answer for")
	addr := f.String("addr", "127.0.0.1:8980", "address on this computer")
	data := f.String("data", os.Getenv("DATA_DIR"), "a private folder for the records")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "serve":
		return serve(*addr, *data)
	case "check", "deadlines":
	default:
		return usage
	}
	var r enroll.Record
	if err := load(*record, &r); err != nil {
		return err
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if _, err := time.Parse(time.DateOnly, *asOf); err != nil {
		return errors.New("-as-of must be a date like 2026-12-30")
	}
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	if args[0] == "deadlines" {
		return e.Encode(enroll.Work{AgencyID: r.AgencyID, AsOf: *asOf, RecordVersion: r.Version, Deadlines: r.Deadlines(*asOf)})
	}
	var q enroll.Request
	if err := load(*in, &q); err != nil {
		return err
	}
	out := enroll.Response{Answers: []enroll.Answer{}, NotAnswered: []enroll.NotAnswered{}}
	for _, t := range q.Trips {
		on := *asOf
		if q.AsOf != "" {
			on = q.AsOf
		}
		a, err := r.Check(t, on)
		if err != nil {
			out.NotAnswered = append(out.NotAnswered, enroll.NotAnswered{AgencyID: t.AgencyID, TripID: t.TripID, PayerID: t.PayerID, Error: err.Error()})
			continue
		}
		out.Answers = append(out.Answers, *a)
	}
	return e.Encode(out)
}

func load(name string, v any) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func serve(addr, data string) error {
	if data == "" {
		return errors.New("serve needs -data or DATA_DIR")
	}
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("the address must be on this computer, such as 127.0.0.1:8980")
	}
	s, err := enroll.Open(data, time.Now)
	if err != nil {
		return err
	}
	defer s.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: desk.Handler(s, time.Now, door.FromEnv("enroll", "LM_ENROLL_KEY")), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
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
