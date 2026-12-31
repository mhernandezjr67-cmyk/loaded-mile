// Command owed works out what Texas law makes a private plan pay for a trip.
//
//	owed update -out data/rates.json
//	owed check -rates rates.json -in cases.json [-as-of 2026-12-30]
//	owed books -input payments-input.json -output payments-output.json -plans plans.json [-rates rates.json]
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
	"loadedmile/owed/books"
	"loadedmile/owed/desk"
	"loadedmile/owed/door"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "owed:", err)
		os.Exit(1)
	}
}

func run(args []string, w io.Writer) error {
	usage := errors.New("usage: owed check|takebacks|books|serve|update (see README.md)")
	if len(args) == 0 {
		return usage
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	rates := f.String("rates", os.Getenv("OWED_RATES"), "the list of published rates")
	out := f.String("out", "data/rates.json", "for update: where the new list goes")
	accept := f.Bool("accept-losses", false, "for update: also when many places are gone")
	input := f.String("input", "", "for books: what the payments part was given")
	output := f.String("output", "", "for books: what the payments part answered")
	plans := f.String("plans", "", "for books: who regulates each plan, and which have a contract")
	in := f.String("in", "", "the cases")
	asOf := f.String("as-of", time.Now().Format(time.DateOnly), "the day to answer for")
	data := f.String("data", os.Getenv("DATA_DIR"), "for serve: a private folder for the letters; without it nothing is kept")
	addr := f.String("addr", "127.0.0.1:8985", "address on this computer")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "check", "takebacks", "serve", "books":
	case "update":
		return update(w, owed.StateFiles, *out, *accept)
	default:
		return usage
	}
	t, err := table(*rates)
	if err != nil {
		return err
	}
	if args[0] == "serve" {
		return serve(*addr, t, *data)
	}
	if args[0] == "books" {
		return fromBooks(w, t, *input, *output, *plans)
	}
	b, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	var q owed.Request
	var back owed.TakebackRequest
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	v := any(&q)
	if args[0] == "takebacks" {
		v = &back
	}
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", *in, err)
	}
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	if args[0] == "takebacks" {
		return e.Encode(owed.AnswerTakebacks(back, *asOf))
	}
	return e.Encode(t.Answer(q, *asOf))
}

// fromBooks judges every claim the payments part has on file.
func fromBooks(w io.Writer, t *owed.Table, input, output, plans string) error {
	var in books.Input
	var out books.Output
	var p books.Plans
	for _, x := range []struct {
		name string
		v    any
		lax  bool
	}{{input, &in, true}, {output, &out, true}, {plans, &p, false}} {
		f, err := os.Open(x.name)
		if err != nil {
			return err
		}
		err = books.Read(f, x.v, x.lax)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", x.name, err)
		}
	}
	dir, err := os.MkdirTemp("", "owed-rulebook")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	medicare, err := books.Rulebook(dir)
	if err != nil {
		return err
	}
	q, left, err := books.Cases(&in, &out, &p, medicare)
	if err != nil {
		return err
	}
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(struct {
		owed.Response
		Takebacks owed.TakebackResponse `json:"takebacks"`
		LeftOut   []string              `json:"left_out"`
	}{t.Answer(*q, in.AsOf), owed.AnswerTakebacks(books.Takebacks(&in, &out, &p), in.AsOf), append([]string{}, left.Say()...)})
}

// table opens the rates: a file, or the state's list this program was built with.
// A test setup has made-up ones.
func table(name string) (*owed.Table, error) {
	if name == "" {
		if os.Getenv("LM_TEST") == "1" {
			return owed.ReadTable(bytes.NewReader(owed.SampleRates))
		}
		return owed.ReadTable(bytes.NewReader(owed.StateRates))
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return owed.ReadTable(f)
}

// update downloads the state's lists, says what changed, and only then replaces
// the file.
func update(w io.Writer, from [3]string, out string, accept bool) error {
	var got [3]io.Reader
	client := &http.Client{Timeout: 2 * time.Minute}
	for i, u := range from {
		r, err := client.Get(u)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, 100<<20))
		r.Body.Close()
		if err == nil && r.StatusCode != http.StatusOK {
			err = errors.New(r.Status)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", u, err)
		}
		got[i] = bytes.NewReader(b)
	}
	t, rep, err := owed.ReadState(got[0], got[1], got[2], time.Now().Format(time.DateOnly))
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(t, "", " ")
	if err != nil {
		return err
	}
	if _, err := owed.ReadTable(bytes.NewReader(b)); err != nil {
		return err
	}
	old := &owed.Table{}
	if f, err := os.Open(out); err == nil {
		old, err = owed.ReadTable(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("the list in use now: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	changes, lost := owed.Compare(old, t)
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	if err := e.Encode(struct {
		*owed.Report
		Changes []string `json:"changes"`
	}{rep, append([]string{}, changes...)}); err != nil {
		return err
	}
	had, have := old.Prices(), t.Prices()
	if (lost*20 > len(old.Places) || (had-have)*20 > had) && !accept {
		return fmt.Errorf("%d of %d places are gone, and there are %d prices where there were %d. Nothing was replaced. If that is right, run it again with -accept-losses", lost, len(old.Places), have, had)
	}
	if err := os.WriteFile(out+".new", b, 0o644); err != nil {
		return err
	}
	return os.Rename(out+".new", out)
}

func serve(addr string, t *owed.Table, data string) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("the address must be on this computer, such as 127.0.0.1:8985")
	}
	h := owed.Handler(t, time.Now)
	if data != "" {
		s, err := desk.Open(data, t, time.Now)
		if err != nil {
			return err
		}
		h = desk.Handler(s, h, door.FromEnv("owed", "LM_OWED_KEY"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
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
