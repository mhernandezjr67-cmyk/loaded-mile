// Command charting serves the ambulance patient care report app.
//
//	charting                     run the server
//	charting samples -out DIR    write the made-up charts as JSON and NEMSIS files
//	charting fields              print the field table in README.md
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/charting/nemsis"
	"loadedmile/charting/sample"
	"loadedmile/charting/server"
	"loadedmile/charting/setup"
)

//go:embed all:web
var web embed.FS

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "samples":
		err = samples(os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == "fields":
		fmt.Print(fieldTable())
	default:
		err = serve(os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "charting:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	fl := flag.NewFlagSet("charting", flag.ExitOnError)
	addr := fl.String("addr", "127.0.0.1:8090", "address to listen on")
	data := fl.String("data", "data", "folder for the chart database")
	agencies := fl.String("agencies", "", "agencies file (default: the made-up sample agencies)")
	cert := fl.String("tls-cert", "", "HTTPS certificate; tablets need HTTPS to work with no internet")
	key := fl.String("tls-key", "", "HTTPS private key")
	check := fl.String("nemsis-check", "", "command that checks a NEMSIS file, for example: python3 -I tools/check_nemsis.py --json")
	demo := fl.Bool("sample-charts", false, "add the made-up charts to the database")
	fl.Parse(args)

	raw := sample.Setup
	if *agencies != "" {
		b, err := os.ReadFile(*agencies)
		if err != nil {
			return err
		}
		raw = b
	}
	f, err := setup.Read(raw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*data, 0o700); err != nil {
		return err
	}
	st, err := server.Open(*data, f)
	if err != nil {
		return err
	}
	defer st.Close()
	if *demo {
		if !f.Sample {
			return errors.New("-sample-charts only works with an agencies file marked \"sample\": true")
		}
		if err := addSamples(st, f); err != nil {
			return err
		}
	}
	files, err := fs.Sub(web, "web")
	if err != nil {
		return err
	}
	s, err := server.New(st, f, files)
	if err != nil {
		return err
	}
	s.CheckCommand = strings.Fields(*check)
	if key := os.Getenv("LM_ACCESS_KEY"); key != "" {
		u := strings.TrimRight(os.Getenv("ACCESS_URL"), "/")
		if u == "" {
			return errors.New("LM_ACCESS_KEY needs ACCESS_URL, the address of the shared sign-in part")
		}
		s.Access = &server.Access{URL: u, Key: key, HTTP: &http.Client{}}
	}
	h := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 4 * time.Minute, IdleTimeout: 2 * time.Minute}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		wait, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		h.Shutdown(wait)
	}()
	go func() {
		for {
			if err := s.TellAccess(ctx); err != nil && ctx.Err() == nil {
				log.Printf("telling the sign-in part who read charts: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	if *cert != "" {
		log.Printf("charting on https://%s", *addr)
		err = h.ListenAndServeTLS(*cert, *key)
	} else {
		log.Printf("charting on http://%s (without HTTPS, only this computer can use the app offline)", *addr)
		err = h.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// addSamples sends the made-up charts in the way a tablet would, so running it twice adds nothing.
func addSamples(st *server.Store, f *setup.File) error {
	for _, c := range sample.Charts() {
		p := &server.Person{UserID: c.User, Role: "crew", AgencyIDs: []string{c.Agency}}
		for _, m := range f.Agency(c.Agency).Crew {
			if m.UserID == c.User {
				p.Name = m.FirstName + " " + m.LastName
			}
		}
		var raw []json.RawMessage
		for _, e := range c.Events {
			b, err := json.Marshal(e)
			if err != nil {
				return err
			}
			raw = append(raw, b)
		}
		res, err := st.Add(p, raw, 0)
		if err != nil {
			return err
		}
		for _, r := range res {
			if r.Status == "refused" {
				return fmt.Errorf("sample chart %s: %s", c.Trip, r.Reason)
			}
		}
	}
	return nil
}

func samples(args []string) error {
	fl := flag.NewFlagSet("samples", flag.ExitOnError)
	out := fl.String("out", "samples", "folder to write to")
	fl.Parse(args)
	f, err := setup.Read(sample.Setup)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	for _, c := range sample.Charts() {
		st := chart.Fold(sample.Records(c.Events), time.Now())
		js, err := json.MarshalIndent(st.Document(), "", "  ")
		if err != nil {
			return err
		}
		x, err := nemsis.Export(st, f.Agency(c.Agency))
		if err != nil {
			return err
		}
		base := filepath.Join(*out, c.Agency+"-"+c.Trip)
		if err := errors.Join(os.WriteFile(base+".json", js, 0o644), os.WriteFile(base+".xml", x, 0o644)); err != nil {
			return err
		}
		fmt.Println(base+".json", base+".xml")
	}
	return nil
}

// fieldTable describes every field for README.md. TestReadme keeps the two the same.
func fieldTable() string {
	var b strings.Builder
	what := map[string]string{"text": "text", "long": "text", "date": "date", "time": "time", "number": "number", "code": "`{code, label}`", "codes": "list of `{code, label}`", "unit": "`unit_id`", "crew": "`user_id`", "strokes": "drawing"}
	for _, s := range chart.Sections {
		kind := "one object"
		if s.Repeats {
			kind = "a list; each item also has `item_id`"
		}
		fmt.Fprintf(&b, "\n**`%s`** (%s)\n\n| Field | Meaning | Value | NEMSIS |\n|---|---|---|---|\n", s.Key, kind)
		for _, f := range s.Fields {
			if f.Key == "removed" {
				continue
			}
			v := what[f.Type]
			if f.Type == "number" {
				v = fmt.Sprintf("number, %s to %s", chart.Num(f.Min), chart.Num(f.Max))
				if f.Decimals > 0 {
					v += fmt.Sprintf(", up to %d decimals", f.Decimals)
				}
				if f.Unit != "" {
					v += ", " + f.Unit
				}
			}
			if f.Format != "" {
				v = map[string]string{"zip": "`77062` or `77062-1234`", "state": "`TX`", "county": "`48201`", "phone": "`281-555-0142`"}[f.Format]
			}
			el := f.NEMSIS
			if el == "" {
				el = "not exported"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", f.Key, f.Label, v, el)
		}
	}
	return b.String()
}
