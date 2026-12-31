// Command facilities bills hospitals, nursing homes and hospices for the ambulance trips they owe.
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
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/facilities/internal/desk"
	"loadedmile/facilities/internal/pass"
	"loadedmile/facilities/internal/web"
	"loadedmile/facilities/internal/world"
)

const usage = `facilities: bills hospitals, nursing homes and hospices for the trips they owe. Made-up data only.

  facilities migrate                                   build or update the tables
  facilities demo                                      two made-up agencies with half a year of trips up to today
  facilities serve [-addr 127.0.0.1:8130] [-demo]      the pages, the JSON interface, the drafts and the reminders
                                                       -demo lets you pick a made-up person instead of signing in
  facilities add-agency -id ID -name NAME -billed-through YYYY-MM-DD [-every month|week] [-timezone TZ] [-remit-to TEXT] [-phone P]
  facilities add-key AGENCY_ID LABEL                   a machine key for the JSON interface, printed once
  facilities set-prime FISCAL_YEAR PERCENT SOURCE      the prime rate that counts for a Texas fiscal year
  facilities prove -dir FOLDER [-agencies 6] [-months 12] [-trips 60] [-seed 1] [-kill-every 2s]

The database is in DATABASE_URL. serve takes people only from the Loaded Mile sign-in: LM_ACCESS_KEYS names
its public key file. prove needs an empty database whose name ends in "test".
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "facilities:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	cmd, args := args[0], args[1:]
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	open := func() (*desk.Service, error) { return desk.Open(ctx, dsn, time.Now) }
	switch cmd {
	case "migrate":
		return desk.Migrate(ctx, dsn)
	case "serve":
		return serve(ctx, dsn, f, args)
	case "demo":
		return demo(ctx, dsn)
	case "add-agency":
		a := desk.Agency{}
		f.StringVar(&a.ID, "id", "", "")
		f.StringVar(&a.Name, "name", "", "")
		f.StringVar(&a.Timezone, "timezone", "America/Chicago", "")
		f.StringVar(&a.RemitTo, "remit-to", "", "")
		f.StringVar(&a.Phone, "phone", "", "")
		f.StringVar(&a.BillEvery, "every", "month", "")
		f.StringVar(&a.BilledThrough, "billed-through", "", "")
		if err := f.Parse(args); err != nil {
			return err
		}
		s, err := open()
		if err != nil {
			return err
		}
		return s.AddAgency(ctx, a)
	case "add-key":
		if len(args) != 2 {
			return errors.New("give the agency_id and a label")
		}
		s, err := open()
		if err != nil {
			return err
		}
		key, err := s.AddKey(ctx, args[0], args[1])
		if err == nil {
			fmt.Println(key)
		}
		return err
	case "set-prime":
		if len(args) != 3 {
			return errors.New("give the fiscal year, the rate in percent, and where you read it")
		}
		year, err := strconv.Atoi(args[0])
		rate, err2 := strconv.ParseFloat(args[1], 64)
		if err != nil || err2 != nil {
			return errors.New("the year and the rate must be numbers")
		}
		s, err := open()
		if err != nil {
			return err
		}
		return s.SetPrime(ctx, year, int(rate*100+0.5), args[2])
	case "prove":
		p := world.Plan{}
		dir := f.String("dir", "", "")
		f.IntVar(&p.Agencies, "agencies", 6, "")
		f.IntVar(&p.Months, "months", 12, "")
		f.IntVar(&p.Trips, "trips", 60, "")
		f.Uint64Var(&p.Seed, "seed", 1, "")
		every := f.Duration("kill-every", 2*time.Second, "")
		if err := f.Parse(args); err != nil {
			return err
		}
		if p.Agencies < 1 || p.Agencies > 60 || p.Months < 2 || p.Months > 36 || p.Trips < 5 || *dir == "" {
			return errors.New("prove needs -dir, 1 to 60 agencies, 2 to 36 months and at least 5 trips")
		}
		return prove(ctx, dsn, *dir, p, *every)
	}
	fmt.Print(usage)
	return fmt.Errorf("there is no command %q", cmd)
}

// people are the made-up persons of -demo.
var people = []*desk.Who{
	{ID: "demo-morgan", Name: "Morgan Sample, owner", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}},
	{ID: "demo-robin", Name: "Robin Sample, owner", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}},
	{ID: "demo-billie", Name: "Billie Sample, biller", May: map[string][]string{"*": {desk.Look, desk.Work}}},
	{ID: "demo-alex", Name: "Alex Sample, manager at one agency", May: map[string][]string{"BAY": {desk.Look}}},
}

func serve(ctx context.Context, dsn string, f *flag.FlagSet, args []string) error {
	def := os.Getenv("ADDR")
	if def == "" {
		def = "127.0.0.1:8130"
	}
	addr := f.String("addr", def, "")
	every := f.Duration("every", time.Minute, "")
	pick := f.Bool("demo", false, "")
	clockFile := f.String("clock-file", "", "")
	if err := f.Parse(args); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("this is a test system and answers only on this computer, not on %q", *addr)
	}
	clock := time.Now
	if *clockFile != "" {
		if os.Getenv("LM_TEST") == "" {
			return errors.New("-clock-file is only for tests")
		}
		clock = fileClock(*clockFile)
	}
	var keys pass.Keys
	var who []*desk.Who
	if file := os.Getenv("LM_ACCESS_KEYS"); file != "" {
		if keys, err = pass.ReadKeys(file); err != nil {
			return fmt.Errorf("the sign-in's keys: %w", err)
		}
	} else if *pick {
		who = people
	}
	// An address that is taken is said at once, and before anything begins to work.
	door, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer door.Close() //nolint:errcheck // the server has closed it already, or never got it
	// Whatever ends the program ends the work in the background too.
	ctx, end := context.WithCancel(ctx)
	defer end()
	if err := desk.Migrate(ctx, dsn); err != nil {
		return err
	}
	s, err := desk.Open(ctx, dsn, clock)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if os.Getenv("LM_TRIAL") == "" { // a trial runs on a copy and must do nothing by itself
		w := &desk.Worker{S: s, Every: *every}
		done := make(chan struct{})
		go func() { w.Run(ctx); close(done) }()
		defer func() { end(); <-done }()
	}
	all := http.NewServeMux()
	all.Handle("/v1/agencies/", web.Office(s, os.Getenv("LM_FACILITIES_KEY")))
	all.Handle("/", web.New(s, keys, who))
	h := &http.Server{Addr: *addr, Handler: all, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Shutdown(c) //nolint:errcheck // the program is ending
	}()
	slog.Info("facilities is ready", "address", "http://"+*addr)
	if err := h.Serve(door); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// fileClock reads the time from a file, so a test can move it.
func fileClock(path string) func() time.Time {
	return func() time.Time {
		for range 100 {
			b, err := os.ReadFile(path)
			if err == nil {
				if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b))); err == nil {
					return t
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		slog.Error("the test clock cannot be read", "file", path)
		os.Exit(1)
		return time.Time{}
	}
}

func demo(ctx context.Context, dsn string) error {
	if err := desk.Migrate(ctx, dsn); err != nil {
		return err
	}
	today := time.Now()
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	w := world.New(world.Plan{Seed: 5, Agencies: 2, Months: 7, Trips: 40, First: month.AddDate(0, -6, 0).Format("2006-01")})
	now := today
	s, err := desk.Open(ctx, dsn, func() time.Time { return now })
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if l, err := s.Agencies(ctx); err != nil || len(l) > 0 {
		return errors.Join(err, errors.New("this database already has agencies, so the demo was not added"))
	}
	one, two, biller := people[0], people[1], people[2]
	for _, a := range w.Agencies {
		if err := s.AddAgency(ctx, a); err != nil {
			return err
		}
	}
	for _, y := range []int{today.Year(), today.Year() + 1} {
		if err := s.SetPrime(ctx, y, 700, "Made up for the demo"); err != nil {
			return err
		}
	}
	at := 0
	last := today.Format(time.DateOnly)
	approve := func(agency, facility string, t desk.Terms) error {
		id, err := s.Propose(ctx, one, agency, desk.Contract{FacilityID: facility, StartsOn: w.First, Terms: t})
		if err != nil {
			return err
		}
		return s.DecideContract(ctx, two, agency, id, true)
	}
	for day := w.First; day <= last; {
		d, _ := time.Parse(time.DateOnly, day)
		now = d.Add(15 * time.Hour)
		for ; at < len(w.Deliveries) && w.Deliveries[at].Day <= day; at++ {
			if _, err := s.Take(ctx, &w.Deliveries[at].Feed); err != nil {
				return err
			}
		}
		for _, a := range w.Agencies {
			if day == w.First {
				if err := approve(a.ID, "", w.Lists[a.ID]); err != nil {
					return err
				}
				for f, t := range w.Contracts[a.ID] {
					if err := approve(a.ID, f, t); err != nil {
						return err
					}
				}
			}
			if _, err := s.DraftDue(ctx, a.ID); err != nil {
				return err
			}
			if err := s.Remind(ctx, a.ID); err != nil {
				return err
			}
			h, err := s.Home(ctx, one, a.ID)
			if err != nil {
				return err
			}
			for i, inv := range h.Drafts {
				if day[:7] == last[:7] && i%2 == 0 {
					continue // left for you to send
				}
				if _, err := s.Send(ctx, biller, a.ID, inv.ID); err != nil {
					return err
				}
			}
			if d.Day() == 20 { // facilities pay some of what they owe
				for _, ac := range h.Accounts {
					p, err := s.Account(ctx, one, a.ID, ac.Facility.FacilityID)
					if err != nil {
						return err
					}
					for _, inv := range p.Invoices {
						if inv.Number == 0 || inv.Open == 0 || (inv.Number+int64(d.Month()))%3 == 0 {
							continue
						}
						cents := inv.Open - inv.Disputed
						if inv.Number%7 == 0 {
							cents -= 5000
						}
						if cents <= 0 {
							continue
						}
						var picks []desk.Pick
						if day[:7] != last[:7] { // this month's short payment is left for you to match
							picks = []desk.Pick{{Invoice: inv.Number}}
						}
						if _, _, err := s.Pay(ctx, biller, a.ID, ac.Facility.FacilityID, day, cents, fmt.Sprintf("CHK-%d-%d", inv.Number, d.Month()), picks); err != nil {
							return err
						}
					}
				}
			}
			if d.Day() == 28 {
				for i, x := range h.Disputes {
					if i%3 == 2 {
						err = s.Credit(ctx, one, a.ID, x.ChargeID, desk.Release, 0, "Their coverage check shows Part A had ended")
					} else {
						err = s.Stand(ctx, biller, a.ID, x.ChargeID, "Our coverage check shows Part A on the trip date")
					}
					if err != nil {
						return err
					}
				}
				if h, err = s.Home(ctx, two, a.ID); err != nil {
					return err
				}
				for _, c := range h.Credits {
					if day[:7] == last[:7] {
						break // left for you to approve
					}
					if err := s.DecideCredit(ctx, two, a.ID, c.ID, true); err != nil {
						return err
					}
				}
			}
			if d.Day() == 9 { // and argue about one line
				for _, ac := range h.Accounts {
					if ac.Facility.FacilityID != "N1" && ac.Facility.FacilityID != "H2" {
						continue
					}
					p, err := s.Account(ctx, one, a.ID, ac.Facility.FacilityID)
					if err != nil {
						return err
					}
					for _, inv := range p.Invoices[:min(1, len(p.Invoices))] {
						if inv.Number > 0 && inv.Charges[0].Open() > 0 && inv.Charges[0].Dispute == "" {
							if err := s.Dispute(ctx, biller, a.ID, inv.Charges[0].ID, "stay_not_covered", "Their office says Part A had ended", day); err != nil {
								return err
							}
						}
					}
				}
			}
		}
		for _, x := range w.Truths {
			for _, t := range x.Told {
				if t.Day != day || slices.Contains([]string{"related", "decision"}, t.Form["field"]) && d.Month() == today.Month() {
					continue // this month's are left for you to answer
				}
				if err := tell(ctx, s, biller, x, t); err != nil {
					return err
				}
			}
		}
		day = d.AddDate(0, 0, 1).Format(time.DateOnly)
	}
	fmt.Println("Two made-up agencies are ready. Start it with: facilities serve -demo")
	return nil
}

// tell gives one of the world's answers without going through a page.
func tell(ctx context.Context, s *desk.Service, w *desk.Who, x *world.Truth, t world.Told) error {
	f := t.Form
	var v any
	field := f["field"]
	switch field {
	case "severely_disabled":
		v = f["value"] == "yes"
	case "purpose":
		v = f["value"]
	case "decision":
		v = map[string]string{"who": "facility", "facility_id": f["value"]}
	case "documents":
		v = []map[string]string{{"document_id": f["document"], "kind": f["kind"]}}
	case "stays":
		v = []map[string]string{{"kind": f["kind"], "facility_id": f["facility"], "from": f["from"], "to": f["to"]}}
	case "related":
		p, err := s.Trip(ctx, w, x.Agency, x.Trip)
		if err != nil {
			return err
		}
		yes := f["value"] == "yes"
		for i := range p.Facts.Stays {
			p.Facts.Stays[i].Related = &yes
		}
		field, v = "stays", p.Facts.Stays
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.AnswerTrip(ctx, w, x.Agency, x.Trip, desk.Answer{Field: field, Value: b, Why: f["why"]})
	return err
}

func prove(ctx context.Context, dsn, dir string, p world.Plan, every time.Duration) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(cfg.Database, "test") {
		return errors.New("prove only touches a database whose name ends in \"test\"")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	began := time.Now()
	rep, err := world.Prove(ctx, world.New(p), world.Rough{Exe: exe, DSN: dsn, Dir: dir, KillEvery: every, Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }})
	if err != nil {
		return err
	}
	fmt.Printf("\n%d trips of %d kinds, %d of them owed by a facility\n%d messages (%d repeats or old), %d answers by people, in %s\nThe program was killed %d times, and %d requests had to be sent again\n",
		rep.Trips, len(rep.Kinds), rep.ByFacility, rep.Messages, rep.Repeats, rep.Answers, time.Since(began).Round(time.Second), rep.Kills, rep.Retries)
	fmt.Printf("%d invoices for %s; %d disputes (%d stood, %d taken back); %d payments for %s, and %d checks came back\nCredited %s, interest %s, still open %s, not matched %s\n",
		rep.Invoices, desk.Dollars(rep.Billed), rep.Disputes, rep.Stood, rep.TakenBack, rep.Payments, desk.Dollars(rep.Paid), rep.Returned, desk.Dollars(rep.Credited), desk.Dollars(rep.Interest), desk.Dollars(rep.StillOpen), desk.Dollars(rep.ToMatch))
	if len(rep.Faults) > 0 {
		return fmt.Errorf("%d faults, such as:\n  %s", len(rep.Faults), strings.Join(rep.Faults, "\n  "))
	}
	fmt.Println("Every trip, line and cent matches.")
	return nil
}
