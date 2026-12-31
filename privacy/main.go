// Command privacy keeps what the privacy rules ask of an ambulance agency and its billing
// company: patients' requests and their deadlines, who got which record, how long papers
// are kept, and what to do after a breach.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // Windows and small servers have no time zones of their own

	"github.com/jackc/pgx/v5"

	"loadedmile/privacy/book"
	"loadedmile/privacy/books"
	"loadedmile/privacy/door"
	"loadedmile/privacy/fake"
	"loadedmile/privacy/store"
	"loadedmile/privacy/web"
)

const help = `privacy: patients' requests, who got which record, how long papers are kept, breaches

  privacy serve [-addr 127.0.0.1:8370] [-every 5m]
  privacy demo                  fill an empty database with made-up agencies
  privacy pull                  read the other parts once: APP_DATABASE_URL and PACKETS_URL

DATABASE_URL names a PostgreSQL database. Made-up data only.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "privacy:", err)
		os.Exit(1)
	}
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	addr := f.String("addr", or(os.Getenv("ADDR"), "127.0.0.1:8370"), "address to listen on")
	every := f.Duration("every", 5*time.Minute, "how often to read the other parts")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "demo" && args[0] != "pull" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr has to be on this computer, such as 127.0.0.1:8370. People come in through the access folder")
	}
	s, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	switch args[0] {
	case "demo":
		return fake.Demo(ctx, s)
	case "pull":
		return pull(ctx, s)
	}
	go func() {
		for {
			if err := pull(ctx, s); err != nil && ctx.Err() == nil {
				slog.Warn("another part was not read, and will be asked again", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(*every):
			}
		}
	}()
	h := &http.Server{Addr: *addr, Handler: (&web.Server{Store: s, Door: door.FromEnv("privacy", "LM_PRIVACY_KEY")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("privacy is open", "address", "http://"+*addr)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// pull reads what the other parts know: the trips in the joined program's books, and
// what packets sent out. Reading twice changes nothing.
func pull(ctx context.Context, s *store.Store) error {
	err := trips(ctx, s, os.Getenv("APP_DATABASE_URL"), os.Getenv("APP_SETUP"))
	ags, err2 := s.Agencies(ctx)
	if err2 != nil {
		return err2
	}
	return errors.Join(err, packets(ctx, s, ags, os.Getenv("PACKETS_URL"), os.Getenv("LM_PACKETS_KEY")))
}

func trips(ctx context.Context, s *store.Store, dsn, setup string) error {
	if dsn == "" {
		return nil
	}
	if setup == "" {
		return errors.New("APP_DATABASE_URL is set, so APP_SETUP has to name app's setup.json")
	}
	list, err := books.Setup(setup)
	if err != nil {
		return err
	}
	db, err := books.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer db.Close(ctx)
	have, err := s.Agencies(ctx)
	if err != nil {
		return err
	}
	// What is wrong with one agency does not keep the others waiting.
	var wrong []error
	for _, a := range list {
		if err := agency(ctx, s, db, a, have); err != nil {
			wrong = append(wrong, fmt.Errorf("the books of %s: %w", a.AgencyID, err))
		}
	}
	return errors.Join(wrong...)
}

func agency(ctx context.Context, s *store.Store, db *pgx.Conn, a books.Agency, have map[string]book.Agency) error {
	// A new agency starts with what the setup says. After that, a person's settings stay.
	if _, ok := have[a.AgencyID]; !ok {
		if err := s.SaveAgency(ctx, "app", a.Agency); err != nil {
			return err
		}
	}
	_, err := books.Trips(ctx, db, a, func(t []book.Trip) error { return s.SaveTrips(ctx, a.AgencyID, t) })
	return err
}

func packets(ctx context.Context, s *store.Store, ags map[string]book.Agency, at, key string) error {
	if at == "" {
		return nil
	}
	c := http.Client{Timeout: 30 * time.Second}
	for id, a := range ags {
		zone, err := time.LoadLocation(a.Zone)
		if err != nil {
			return err
		}
		for {
			after, err := s.After(ctx, id, "packets")
			if err != nil {
				return err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, at+"/releases?"+url.Values{"agency_id": {id}, "after": {fmt.Sprint(after)}}.Encode(), nil)
			if err != nil {
				return err
			}
			if key != "" {
				req.SetBasicAuth("privacy", key)
			}
			res, err := c.Do(req)
			if err != nil {
				return err
			}
			var in struct {
				Releases []struct {
					Seq     int64     `json:"seq"`
					TripID  string    `json:"trip_id"`
					Payer   string    `json:"office_ally_payer_id"`
					Purpose string    `json:"purpose"`
					Papers  []string  `json:"papers"`
					At      time.Time `json:"at"`
				} `json:"releases"`
			}
			err = json.NewDecoder(res.Body).Decode(&in)
			res.Body.Close()
			if res.StatusCode != 200 {
				return fmt.Errorf("packets answered %d", res.StatusCode)
			}
			if err != nil {
				return fmt.Errorf("packets: %w", err)
			}
			for _, r := range in.Releases {
				x := book.Sent{AgencyID: id, TripID: r.TripID, On: book.Day(r.At, zone), To: "Payer " + r.Payer, What: list(r.Papers), Why: or(r.Purpose, "Not said"), Basis: "care_pay_run", By: "packets", Source: "packets", SourceID: fmt.Sprint(r.Seq)}
				if r.Payer == "" {
					x.To, x.Basis = "Not said. See packets", "unknown"
				}
				if _, err := s.AddSent(ctx, &x); err != nil {
					return fmt.Errorf("packets, release %d: %w", r.Seq, err)
				}
				after = r.Seq
			}
			if len(in.Releases) == 0 {
				break
			}
			if err := s.Read(ctx, id, "packets", after); err != nil {
				return err
			}
		}
	}
	return nil
}

func list(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += ", "
		}
		out += x
	}
	return or(out, "Not said")
}
