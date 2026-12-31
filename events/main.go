// Events looks after ambulances that stand by at ball games, rodeos and concerts: price, agreement, crews, hours and invoice.
//
//	events serve [-addr 127.0.0.1:8935] [-data folder]
//	events migrate
//	events demo      serve, with made-up events
//
// It needs DATABASE_URL. There is no live mode.
package main

import (
	"cmp"
	"context"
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
	_ "time/tzdata" // Windows has no list of time zones

	"loadedmile/events/book"
	"loadedmile/events/deal"
	"loadedmile/events/door"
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
		return errors.New("use: events serve | migrate | demo")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8935", "address, on this computer only")
	data := fs.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "folder with setup.json")
	fs.Parse(args[1:])

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	db, err := book.Open(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	if args[0] == "demo" {
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname='events'`).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errors.New("this needs an empty database, and this one already has events")
		}
	}
	if err := book.Migrate(ctx, db); err != nil {
		return err
	}
	b := &book.Book{DB: db, Now: time.Now, Door: door.FromEnv("events", "LM_EVENTS_KEY")}
	switch args[0] {
	case "migrate":
		return nil
	case "demo":
		if b.Set, err = book.Parse([]byte(book.Sample)); err != nil {
			return err
		}
		if err := show(ctx, b); err != nil {
			return err
		}
	case "serve":
		path := filepath.Join(*data, "setup.json")
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) { // the first start writes a made-up one
			if err := errors.Join(os.MkdirAll(*data, 0o700), os.WriteFile(path, []byte(book.Sample+"\n"), 0o600)); err != nil {
				return err
			}
		}
		if b.Set, err = book.Load(path); err != nil {
			return err
		}
		if u := os.Getenv("DISPATCH_URL"); u != "" && b.Set.Dispatch == "" {
			b.Set.Dispatch = u
		}
		b.Set.DispatchKey = os.Getenv("LM_DISPATCH_KEY")
	default:
		return fmt.Errorf("there is no command %q", args[0])
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8935")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	go b.Watch(ctx, time.Minute)
	srv := &http.Server{Handler: b.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("events", "page", "http://"+l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// show books a few made-up events around today.
func show(ctx context.Context, b *book.Book) error {
	now := time.Now()
	zone, _ := time.LoadLocation("America/Chicago")
	at := func(days, hour int) time.Time {
		d := now.In(zone).AddDate(0, 0, days)
		return time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, zone)
	}
	n := 0
	do := func(id string, o book.Order) (*book.Event, error) {
		n++
		o.MessageID, o.AgencyID, o.EventID, o.By = fmt.Sprint("demo-", n), "BAY", id, "Demo"
		return b.Do(ctx, o)
	}
	for _, x := range []struct {
		name, where, host string
		days, hour, long  int
		people, count     int
		upTo              string
	}{{"Friday night football", "Made Up Field", "Sample High School Boosters", 3, 18, 4, 3500, 1, "agree"}, {"Bluebonnet Music Fair", "Fairgrounds, Fayette County", "Bluebonnet Fair Company", 16, 10, 12, 12000, 2, "quote"},
		{"Ranch Rodeo", "Sample Arena", "Example Rodeo Club", -2, 12, 6, 2200, 1, "agree"}, {"River Run 10K", "River Road", "River Runners", -40, 6, 5, 800, 1, "invoice"}, {"Company picnic", "Oak Park", "Example Widgets", 30, 11, 5, 400, 1, "ask"}} {
		f := &deal.Facts{Name: x.name, Where: x.where, People: x.people, Host: deal.Host{Name: x.host, Contact: "Sam Sample", Phone: "(361) 555-0111", Address: "1 Example Street, Corpus Christi, TX 78401"},
			Posts: []deal.Post{{PostID: "A", PriceID: "ALS", Count: x.count, Start: at(x.days, x.hour), End: at(x.days, x.hour).Add(time.Duration(x.long) * time.Hour)}}}
		if x.people > 10000 {
			f.Guide = "Fayette County"
		}
		e, err := do("", book.Order{Do: "ask", Facts: f})
		if err == nil && x.upTo != "ask" {
			e, err = do(e.EventID, book.Order{Do: "quote"})
		}
		if err == nil && (x.upTo == "agree" || x.upTo == "invoice") {
			e, err = do(e.EventID, book.Order{Do: "agree", Agreed: &deal.Agreed{Quote: e.Offer, Who: "Sam Sample", On: now.In(zone).Format(time.DateOnly), Proof: "Made-up binder"}})
		}
		if err == nil && x.upTo == "invoice" {
			p := f.Posts[0]
			if _, err = do(e.EventID, book.Order{Do: "worked", Unit: "A/1", Worked: &deal.Worked{Arrived: p.Start.Add(-10 * time.Minute), Released: p.End.Add(25 * time.Minute), Away: []deal.Away{{From: p.Start.Add(time.Hour), To: p.Start.Add(100 * time.Minute), Why: "Emergency on Highway 9"}}}}); err == nil {
				_, err = do(e.EventID, book.Order{Do: "invoice"})
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
