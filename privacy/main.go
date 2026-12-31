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

	"loadedmile/privacy/book"
	"loadedmile/privacy/door"
	"loadedmile/privacy/fake"
	"loadedmile/privacy/store"
	"loadedmile/privacy/web"
)

const help = `privacy: patients' requests, who got which record, how long papers are kept, breaches

  privacy serve [-addr 127.0.0.1:8370] [-every 5m]
  privacy demo                  fill an empty database with made-up agencies
  privacy pull                  read the other parts once: PACKETS_URL and TRIPS_FILE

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

// pull reads what the other parts know: the mailroom's list of trips, and what packets
// sent out. Reading twice changes nothing.
func pull(ctx context.Context, s *store.Store) error {
	ags, err := s.Agencies(ctx)
	if err != nil {
		return err
	}
	return errors.Join(trips(ctx, s, ags, os.Getenv("TRIPS_FILE")), packets(ctx, s, ags, os.Getenv("PACKETS_URL")))
}

// trips reads the list that app writes for the mailroom. It does not say whether a trip's
// books are closed, so on its own it never lets papers go.
func trips(ctx context.Context, s *store.Store, ags map[string]book.Agency, file string) error {
	if file == "" {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var in struct {
		Trips []struct {
			AgencyID string       `json:"agency_id"`
			TripID   string       `json:"trip_id"`
			Patient  book.Patient `json:"patient"`
			Service  string       `json:"service_date"`
		} `json:"trips"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	by := map[string][]book.Trip{}
	for _, t := range in.Trips {
		if _, ok := ags[t.AgencyID]; !ok {
			continue
		}
		// What a better source said about it stays.
		if old, err := s.Trip(ctx, t.AgencyID, t.TripID); err == nil && (old.Closed || old.Patient == t.Patient && old.Service == t.Service) {
			continue
		}
		by[t.AgencyID] = append(by[t.AgencyID], book.Trip{TripID: t.TripID, Patient: t.Patient, Service: t.Service})
	}
	for a, list := range by {
		for len(list) > 0 {
			n := min(len(list), 1000)
			if err := s.SaveTrips(ctx, a, list[:n]); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			list = list[n:]
		}
	}
	return nil
}

func packets(ctx context.Context, s *store.Store, ags map[string]book.Agency, at string) error {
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
