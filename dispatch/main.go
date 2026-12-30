// Command dispatch runs Loaded Mile dispatch, or fills it with sample data, or tests it with a simulated month.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/dispatch/api"
	"loadedmile/dispatch/core"
	"loadedmile/dispatch/sim"
)

const usage = `usage: dispatch serve|seed|simulate [flags]
DATABASE_URL names the PostgreSQL database.`

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		log.Fatal(usage)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8090", "address to listen on")
	every := fs.Duration("every", 30*time.Second, "how often the autopilot runs")
	days := fs.Int("days", 30, "days to simulate")
	start := fs.String("start", "2027-03-01", "first simulated day")
	seed := fs.Uint64("seed", 1, "random seed; the same seed gives the same month")
	calm := fs.Bool("calm", false, "simulate without breakdowns, sick calls or cancellations, for comparison")
	out := fs.String("out", "", "write the simulation report to this JSON file")
	fs.Parse(os.Args[2:])

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		log.Fatal("DATABASE_URL is not set")
	}
	db, err := pgxpool.New(ctx, url)
	check(err)
	defer db.Close()
	s := core.New(db)
	check(s.Migrate(ctx))

	switch os.Args[1] {
	case "seed":
		check(sim.Seed(ctx, s, time.Now().AddDate(0, 0, -1)))
		log.Print("sample agencies added")
	case "serve":
		go autopilot(ctx, s, *every)
		srv := &http.Server{Addr: *addr, Handler: api.Handler(s), ReadHeaderTimeout: 10 * time.Second}
		go func() { <-ctx.Done(); srv.Close() }()
		log.Printf("dispatch is at http://%s", *addr)
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			log.Fatal(err)
		}
	case "simulate":
		check(simulate(ctx, s, *start, *days, *seed, *calm, *out))
	default:
		log.Fatal(usage)
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func autopilot(ctx context.Context, s *core.Service, every time.Duration) {
	for {
		list, err := s.Agencies(ctx)
		if err != nil {
			log.Print("autopilot: ", err)
		}
		for _, a := range list {
			if _, err := s.Tick(ctx, a.AgencyID); err != nil {
				log.Printf("autopilot %s: %v", a.AgencyID, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func simulate(ctx context.Context, s *core.Service, first string, days int, seed uint64, calm bool, out string) error {
	start, err := time.Parse(time.DateOnly, first)
	if err != nil {
		return err
	}
	n := 0
	seeder := &core.Service{DB: s.DB, Now: s.Now, NewID: func(p string) string { n++; return fmt.Sprintf("%s-SEED-%04d", p, n) }}
	if err := sim.Seed(ctx, seeder, start); err != nil {
		return err
	}
	agencies, err := s.Agencies(ctx)
	if err != nil {
		return err
	}
	reports, errs := make([]*sim.Report, len(agencies)), make([]error, len(agencies))
	var wg sync.WaitGroup
	for i, a := range agencies {
		wg.Go(func() {
			reports[i], errs[i] = sim.Run(ctx, s, a.AgencyID, start, days, seed, calm, func(m string) { log.Print(m) })
		})
	}
	wg.Wait()
	b, _ := json.MarshalIndent(reports, "", "  ")
	fmt.Println(string(b))
	if out != "" {
		if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	for i, r := range reports {
		if errs[i] != nil {
			return errs[i]
		}
		if len(r.Broken) > 0 || len(r.Leftover) > 0 {
			return fmt.Errorf("%s: %d rules broken, %d trips left open", r.AgencyID, len(r.Broken), len(r.Leftover))
		}
	}
	return nil
}
