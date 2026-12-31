// Together runs every part of Loaded Mile at the same time, each as the real
// program it is, and proves that they fit.
//
//	together prove -dir FOLDER [-trips 500] [-days 40] [-seed 1]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"loadedmile/app/prove"
	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/serve"
	"loadedmile/coverage/status"
	"loadedmile/gateway/hub"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("use: together show, or together prove -dir FOLDER. See README.md")
	}
	switch args[0] {
	case "prove":
		return proveIt(ctx, args[1:])
	case "show":
		return showIt(ctx, args[1:])
	case "part-coverage":
		return partCoverage(ctx, args[1:])
	case "part-series":
		return partSeries(ctx, args[1:])
	case "part-collections":
		return partCollections(ctx, args[1:])
	case "part-gateway":
		return partGateway(ctx, args[1:])
	}
	return fmt.Errorf("there is no command %q", args[0])
}

// helpers are the things a real part does not do yet (FOUND.md).
const helpers = "second_card,authorization"

func helping(list string) map[string]bool {
	out := map[string]bool{}
	for _, h := range strings.Split(list, ",") {
		if h != "" {
			out[h] = true
		}
	}
	return out
}

func proveIt(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("prove", flag.ContinueOnError)
	p := Plan{Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }}
	fs.StringVar(&p.Dir, "dir", "", "a new folder for this run")
	fs.StringVar(&p.Repo, "repo", "..", "the folder with all the parts")
	fs.IntVar(&p.Trips, "trips", 500, "how many trips")
	fs.IntVar(&p.Days, "days", 40, "days over which they happen")
	fs.Uint64Var(&p.Seed, "seed", 1, "the same number makes the same trips")
	fs.Float64Var(&p.Chaos, "chaos", 0, "app's own chance of dying at each of its worst moments")
	fs.DurationVar(&p.KillEvery, "kill-every", 0, "about how often one of the parts is killed; 0 for never")
	fs.BoolVar(&p.Patched, "patched", false, "with our proposals for faults that wait for their owners")
	help := fs.String("help-with", helpers, "facts the made-up world adds because no part can find them out yet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if p.Dir == "" {
		return errors.New("name a new folder with -dir")
	}
	if l, err := os.ReadDir(p.Dir); err == nil && len(l) > 0 && os.Getenv(patchedHere) == "" {
		return fmt.Errorf("%s is not empty", p.Dir)
	}
	p.Helping = helping(*help)
	if done, err := rebuilt(ctx, p); done {
		return err
	}
	return play(ctx, p)
}

// play runs a whole season and then looks at what every part wrote down.
func play(ctx context.Context, p Plan) error {
	r, err := Start(ctx, p)
	if r != nil {
		defer r.Close()
	}
	if err != nil {
		return err
	}
	rough, calm := context.WithCancel(ctx)
	r.Rough(rough)
	err = r.Season(ctx)
	calm()
	if e := r.World.Save(filepath.Join(r.Dir, "world.json")); err == nil {
		err = e
	}
	if e := r.tell(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return r.audit(ctx)
}

// The two parts below run their own code unchanged. Only the clock is ours: the
// made-up season passes in minutes.

func partCoverage(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("part-coverage", flag.ContinueOnError)
	setup, data, addr, clock := fs.String("setup", "", ""), fs.String("data", "", ""), fs.String("addr", "", ""), fs.String("clock", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	f, err := os.Open(*setup)
	if err != nil {
		return err
	}
	defer f.Close()
	c, err := serve.ReadSetup(f)
	if err != nil {
		return err
	}
	l, err := link.From(c)
	if err != nil {
		return err
	}
	s, err := serve.Open(*data)
	if err != nil {
		return err
	}
	k := &prove.FileClock{Path: *clock}
	d := &auth.Desk{Config: c, Carrier: l, Now: k.Now, Keep: s.KeepAuth, Log: s.LogAuth}
	list, err := s.Auths()
	if err != nil {
		return err
	}
	d.Load(list)
	return listen(ctx, *addr, serve.Handler(&check.Checker{Config: c, Carrier: l, Now: k.Now, Keep: s.Keep, Rulings: s.Rulings},
		&status.Asker{Config: c, Carrier: l, Now: k.Now, Keep: s.KeepStatus}, d, s))
}

func partGateway(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("part-gateway", flag.ContinueOnError)
	setup, addr, clock := fs.String("setup", "", ""), fs.String("addr", "", ""), fs.String("clock", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	db, err := hub.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := hub.Migrate(ctx, db); err != nil {
		return err
	}
	set, err := hub.Load(*setup)
	if err != nil {
		return err
	}
	k := &prove.FileClock{Path: *clock}
	h := &hub.Hub{DB: db, Set: set, Now: k.Now}
	go h.Run(ctx, 200*time.Millisecond)
	return listen(ctx, *addr, h.Handler())
}

func listen(ctx context.Context, addr string, h http.Handler) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		end, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		s.Shutdown(end) //nolint:errcheck // it is ending anyway
	}()
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
