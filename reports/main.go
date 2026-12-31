// Reports shows how the billing goes: what came in, what is open and with whom, how fast payers pay and why they say no.
//
//	reports serve [-addr 127.0.0.1:8975]
//	reports month -agency BAY -month 2026-07 -out folder      PDF, JSON and spreadsheet of one month's end
//	reports check [-day 2026-07-31]                           works the main numbers out again with plain SQL
//
// It reads the joined program's database, named in APP_DATABASE_URL or DATABASE_URL, and its setup.json, named in
// APP_SETUP. It writes to neither.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/reports/check"
	"loadedmile/reports/door"
	"loadedmile/reports/facts"
	"loadedmile/reports/site"
	"loadedmile/reports/sums"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("use: reports serve | month | check")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8975", "address, on this computer only")
	setup := fs.String("setup", os.Getenv("APP_SETUP"), "the joined program's setup.json")
	agency := fs.String("agency", "", "month: the agency")
	month := fs.String("month", "", "month: such as 2026-07")
	out := fs.String("out", ".", "month: the folder to write to")
	day := fs.String("day", "", "check: the day, or the newest one in the books")
	every := fs.Duration("every", 5*time.Minute, "serve: how often the books are read again")
	fs.Parse(args[1:])
	url := cmp.Or(os.Getenv("APP_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if url == "" || *setup == "" {
		return errors.New("set APP_DATABASE_URL to the joined program's database, and APP_SETUP to its setup.json")
	}
	set, err := facts.ReadSetup(*setup)
	if err != nil {
		return err
	}
	if args[0] == "serve" {
		return serve(ctx, &site.Site{URL: url, Set: set, Door: door.FromEnv("reports", "LM_REPORTS_KEY")}, *addr, *every)
	}
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		return errors.New("the joined program's database cannot be reached")
	}
	defer db.Close(ctx)
	switch args[0] {
	case "month":
		first, err := facts.Date(*month + "-01")
		if err != nil {
			return errors.New("give -month as 2026-07")
		}
		a, err := facts.Books(ctx, db, set, *agency)
		if err != nil {
			return err
		}
		end := facts.Of(first.Time().AddDate(0, 1, -1))
		if end > a.Read {
			return fmt.Errorf("%s is not over in the books, which end on %s", *month, a.Read)
		}
		f, err := site.Pick(a, func(k string) string { return map[string]string{"as_of": end.String()}[k] })
		if err != nil {
			return err
		}
		r := sums.Make(a, f)
		pdf, err := site.Paper(r, end.Time())
		if err != nil {
			return err
		}
		base := filepath.Join(*out, "report-"+*agency+"-"+*month)
		raw, _ := json.MarshalIndent(r, "", "  ")
		sheet, err := os.Create(base + ".csv")
		if err != nil {
			return err
		}
		if err := errors.Join(site.Months(sheet, r), sheet.Close(), os.WriteFile(base+".pdf", pdf, 0o600), os.WriteFile(base+".json", append(raw, '\n'), 0o600)); err != nil {
			return err
		}
		fmt.Println(base + ".pdf, .json and .csv")
		return nil
	case "check":
		bad := 0
		for _, x := range set.Agencies {
			a, err := facts.Books(ctx, db, set, x.AgencyID)
			if err != nil {
				return err
			}
			d := a.Read
			if *day != "" {
				if d, err = facts.Date(*day); err != nil {
					return err
				}
			}
			n, wrong, err := check.Agency(ctx, db, x.Timezone, a, d)
			if err != nil {
				return err
			}
			fmt.Printf("%s on %s: %d numbers compared, %d differ\n", x.AgencyID, d, n, len(wrong))
			for _, w := range wrong {
				fmt.Println("  " + w)
			}
			bad += len(wrong)
		}
		if bad > 0 {
			return fmt.Errorf("%d numbers differ", bad)
		}
		return nil
	}
	return fmt.Errorf("there is no command %q", args[0])
}

func serve(ctx context.Context, s *site.Site, addr string, every time.Duration) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8975")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go s.Run(ctx, every)
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("reports", "page", "http://"+l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
