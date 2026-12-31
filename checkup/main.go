// Command checkup looks at an ambulance agency's old claim files (837) and payment files
// (835) and says which money did not come, and what can still be claimed.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // Windows and small servers have no time zones of their own

	"loadedmile/checkup/edi"
	"loadedmile/checkup/fake"
	"loadedmile/checkup/look"
	"loadedmile/checkup/paper"
	"loadedmile/checkup/pass"
	"loadedmile/checkup/web"
)

const help = `checkup: what an agency's old claims and payments left lying

  checkup serve -addr 127.0.0.1:8410
  checkup look -agency "NAME" -out FOLDER FILES...    files, folders or zips
        writes report.html, report.json and list.csv
  checkup sample FOLDER                               a made-up year to try it with
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "checkup:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "serve":
		listen := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8410"), "address to listen on")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		return serve(*listen)
	case "look":
		agency := f.String("agency", "", "name on the report")
		out := f.String("out", "", "a folder for the report")
		today := f.String("today", time.Now().Format(time.DateOnly), "the day that decides what is still possible")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() == 0 || *out == "" {
			return errors.New("name the files and, with -out, a folder for the report")
		}
		if _, err := time.Parse(time.DateOnly, *today); err != nil {
			return errors.New("-today has to be a day such as 2026-12-31")
		}
		return once(*agency, *out, *today, f.Args())
	case "sample":
		if len(args) != 2 {
			return errors.New("name a folder for the made-up files")
		}
		if err := os.MkdirAll(args[1], 0o700); err != nil {
			return err
		}
		for n, b := range fake.Make(1, 2500, time.Now().UTC().Truncate(24*time.Hour)).Files {
			if err := os.WriteFile(filepath.Join(args[1], n), b, 0o600); err != nil {
				return err
			}
		}
		return nil
	}
	fmt.Print(help)
	return fmt.Errorf("there is no command %q", args[0])
}

func once(agency, out, today string, from []string) error {
	x := &edi.Files{}
	for _, p := range from {
		if err := filepath.WalkDir(p, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if i, err := d.Info(); err != nil || i.Size() > edi.Most {
				return fmt.Errorf("%s is larger than 1 GB", p)
			}
			b, err := os.ReadFile(p)
			if err == nil {
				x.Add(p, b)
			}
			return err
		}); err != nil {
			return err
		}
	}
	if len(x.Claims)+len(x.Answers) == 0 {
		return errors.New("none of these files is an 837 or an 835")
	}
	rides := look.Look(x, today)
	r := look.Tell(x, rides, agency, today)
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	write := func(name string, do func(*os.File) error) error {
		w, err := os.OpenFile(filepath.Join(out, name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		return errors.Join(do(w), w.Close())
	}
	return errors.Join(
		write("report.html", func(w *os.File) error { return paper.Write(w, r) }),
		write("report.json", func(w *os.File) error {
			e := json.NewEncoder(w)
			e.SetIndent("", "  ")
			return e.Encode(r)
		}),
		write("list.csv", func(w *os.File) error { return look.WriteList(w, rides) }),
	)
}

func serve(listen string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	keys := pass.FromEnv("checkup")
	s := &web.Server{Keys: keys, Programs: web.ProgramKey("LM_CHECKUP_KEY"), Now: time.Now}
	h := &http.Server{Addr: listen, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Minute, WriteTimeout: 25 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				s.Sweep()
			case <-ctx.Done():
				x, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				h.Shutdown(x) //nolint:errcheck // the program ends either way
				return
			}
		}
	}()
	slog.Info("checkup is listening", "address", listen, "sign_in", keys != nil)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
