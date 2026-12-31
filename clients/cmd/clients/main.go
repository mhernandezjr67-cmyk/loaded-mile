// Command clients is the billing company's side with its ambulance agencies.
package main

import (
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
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/clients/internal/books"
	"loadedmile/clients/internal/pass"
	"loadedmile/clients/internal/pull"
	"loadedmile/clients/internal/web"
	"loadedmile/clients/internal/world"
)

const usage = `clients: the billing company's side with its ambulance agencies. Made-up data only.

  clients migrate                                   build or update the tables
  clients demo                                      three made-up agencies with six months of trips up to today; prints the logins once
  clients serve [-addr 127.0.0.1:8100] [-company NAME]
                                                    the pages, the JSON interface and the monthly closing
  clients pull -setup FILE                          read the joined program's books (its database in APP_DATABASE_URL)
  clients add-agency -id ID -name NAME -first YYYY-MM [-timezone TZ] [-close-day 5] [-contact WHO] [-email WHERE]
  clients add-key AGENCY_ID LABEL                   a machine key for the JSON interface, printed once
  clients add-person -email E -name N -role ROLE [-agencies A,B]
                                                    manager, biller, agency_manager or agency_staff
  clients remove-person EMAIL                       shut a login at once
  clients prove -dir FOLDER [-agencies 12] [-months 12] [-trips 120] [-seed 1] [-kill-every 2s]

The database is in DATABASE_URL. prove needs an empty one whose name ends in "test".
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "clients:", err)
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
	open := func() (*books.Service, error) { return books.Open(ctx, dsn, time.Now) }
	switch cmd {
	case "migrate":
		return books.Migrate(ctx, dsn)
	case "serve":
		return serve(ctx, dsn, f, args)
	case "demo":
		return demo(ctx, dsn)
	case "pull":
		setup := f.String("setup", "", "the joined program's setup.json")
		if err := f.Parse(args); err != nil {
			return err
		}
		return doPull(ctx, dsn, *setup)
	case "add-agency":
		a, firstMonth := books.Agency{}, ""
		f.StringVar(&a.ID, "id", "", "")
		f.StringVar(&a.Name, "name", "", "")
		f.StringVar(&a.Timezone, "timezone", "America/Chicago", "")
		f.StringVar(&a.Contact, "contact", "", "")
		f.StringVar(&a.Email, "email", "", "")
		f.IntVar(&a.CloseDay, "close-day", 5, "")
		f.StringVar(&firstMonth, "first", "", "")
		if err := f.Parse(args); err != nil {
			return err
		}
		s, err := open()
		if err != nil {
			return err
		}
		return s.AddAgency(ctx, a, firstMonth)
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
	case "add-person":
		email, name, role, at := f.String("email", "", ""), f.String("name", "", ""), f.String("role", "", ""), f.String("agencies", "", "")
		if err := f.Parse(args); err != nil {
			return err
		}
		s, err := open()
		if err != nil {
			return err
		}
		list := strings.FieldsFunc(*at, func(r rune) bool { return r == ',' || r == ' ' })
		pw, secret, err := s.AddPerson(ctx, *email, *name, *role, list)
		if err == nil {
			fmt.Printf("Password: %s\nAuthenticator secret: %s\n", pw, secret)
		}
		return err
	case "remove-person":
		if len(args) != 1 {
			return errors.New("give the email address")
		}
		s, err := open()
		if err != nil {
			return err
		}
		return s.RemovePerson(ctx, args[0])
	case "prove":
		p := world.Plan{}
		dir := f.String("dir", "", "")
		f.IntVar(&p.Agencies, "agencies", 12, "")
		f.IntVar(&p.Months, "months", 12, "")
		f.IntVar(&p.Trips, "trips", 120, "")
		f.Uint64Var(&p.Seed, "seed", 1, "")
		every := f.Duration("kill-every", 2*time.Second, "")
		if err := f.Parse(args); err != nil {
			return err
		}
		if p.Agencies < 1 || p.Agencies > 12 || p.Months < 1 || p.Months > 24 || p.Trips < 5 || *dir == "" {
			return errors.New("prove needs -dir, 1 to 12 agencies, 1 to 24 months and at least 5 trips")
		}
		return prove(ctx, dsn, *dir, p, *every)
	}
	fmt.Print(usage)
	return fmt.Errorf("there is no command %q", cmd)
}

func serve(ctx context.Context, dsn string, f *flag.FlagSet, args []string) error {
	def := os.Getenv("ADDR")
	if def == "" {
		def = "127.0.0.1:8100"
	}
	addr := f.String("addr", def, "")
	every := f.Duration("every", time.Minute, "")
	company := f.String("company", "Loaded Mile Billing (made up)", "")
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
	if file := os.Getenv("LM_ACCESS_KEYS"); file != "" {
		if keys, err = pass.ReadKeys(file); err != nil {
			return fmt.Errorf("the sign-in's keys: %w", err)
		}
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
	if err := books.Migrate(ctx, dsn); err != nil {
		return err
	}
	s, err := books.Open(ctx, dsn, clock)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if os.Getenv("LM_TRIAL") == "" { // a trial runs on a copy and must do nothing by itself
		w := &books.Worker{S: s, MailDir: os.Getenv("MAILROOM_DIR"), Every: *every}
		done := make(chan struct{})
		go func() { w.Run(ctx); close(done) }()
		defer func() { end(); <-done }()
	}
	all := http.NewServeMux()
	all.Handle("/v1/agencies/", web.Office(s, os.Getenv("LM_CLIENTS_KEY")))
	all.Handle("/", web.New(s, *company, false, keys))
	h := &http.Server{Addr: *addr, Handler: all, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Shutdown(c) //nolint:errcheck // the program is ending
	}()
	slog.Info("clients is ready", "address", "http://"+*addr)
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

func doPull(ctx context.Context, dsn, setup string) error {
	from := os.Getenv("APP_DATABASE_URL")
	if from == "" || setup == "" {
		return errors.New("set APP_DATABASE_URL to the joined program's database, and give -setup its setup.json")
	}
	set, err := pull.ReadSetup(setup)
	if err != nil {
		return err
	}
	src, err := pgx.Connect(ctx, from)
	if err != nil {
		return err
	}
	defer src.Close(context.Background()) //nolint:errcheck // only read
	s, err := books.Open(ctx, dsn, time.Now)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	list, err := s.Agencies(ctx)
	if err != nil {
		return err
	}
	var all error
	for _, a := range list {
		known := false
		for _, x := range set.Agencies {
			known = known || x.AgencyID == a.ID
		}
		if !known {
			continue
		}
		r, err := pull.Agency(ctx, src, s, set, a.ID)
		if err != nil {
			all = errors.Join(all, fmt.Errorf("%s: %w", a.ID, err))
			continue
		}
		fmt.Printf("%s: %d trips changed, %d new money entries (%d for a closed month), %d paper requests\n", a.ID, r.Trips, r.Entries, r.Late, r.Requests)
	}
	return all
}

func demo(ctx context.Context, dsn string) error {
	if err := books.Migrate(ctx, dsn); err != nil {
		return err
	}
	// Six closed months and the one we are in, so the pages have something to show today.
	today := time.Now()
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	w := world.New(world.Plan{Seed: 5, Agencies: 3, Months: 7, Trips: 60, First: month.AddDate(0, -6, 0).Format("2006-01")})
	now := today
	s, err := books.Open(ctx, dsn, func() time.Time { return now })
	if err != nil {
		return err
	}
	defer s.DB.Close()
	list, err := s.Agencies(ctx)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		return errors.New("this database already has agencies, so the demo was not added")
	}
	type login struct{ who, email, role, at, pw, secret string }
	logins := []login{{who: "Morgan Sample", email: "morgan@company.example", role: "manager"}, {who: "Robin Sample", email: "robin@company.example", role: "manager"},
		{who: "Billie Sample", email: "billie@company.example", role: "biller", at: "BAY,CFA"}, {who: "Alex Sample", email: "alex@bay.example", role: "agency_manager", at: "BAY"}, {who: "Sam Sample", email: "sam@bay.example", role: "agency_staff", at: "BAY"}}
	for _, a := range w.Agencies {
		if err := s.AddAgency(ctx, a, w.First); err != nil {
			return err
		}
	}
	for i, l := range logins {
		at := []string{}
		if l.at != "" {
			at = strings.Split(l.at, ",")
		}
		if logins[i].pw, logins[i].secret, err = s.AddPerson(ctx, l.email, l.who, l.role, at); err != nil {
			return err
		}
	}
	now, _ = time.Parse(time.DateOnly, w.First+"-01")
	viewer := func(email string) (*books.Viewer, error) {
		v := &books.Viewer{Side: "company", Role: "manager"}
		for _, a := range w.Agencies {
			v.Agencies = append(v.Agencies, a.ID)
		}
		return v, s.DB.QueryRow(ctx, "SELECT person_id, name FROM people WHERE email=$1", email).Scan(&v.ID, &v.Name)
	}
	one, err := viewer("morgan@company.example")
	if err != nil {
		return err
	}
	two, err := viewer("robin@company.example")
	if err != nil {
		return err
	}
	for _, a := range w.Agencies {
		for _, c := range w.Contracts[a.ID] {
			id, err := s.ProposeContract(ctx, one, a.ID, c.StartsOn, c.Terms)
			if err != nil {
				return err
			}
			if err := s.DecideContract(ctx, two, a.ID, id, true); err != nil {
				return err
			}
		}
	}
	work := &books.Worker{S: s}
	for i := range w.Deliveries {
		d := &w.Deliveries[i]
		if d.Day > today.Format(time.DateOnly) {
			break
		}
		if day, _ := time.Parse(time.DateOnly, d.Day); day.Add(8*time.Hour).After(now) && d.Day != now.Format(time.DateOnly) {
			now = day.Add(20 * time.Hour) // the afternoon in Texas, after the closing hour
			if work.Tick(ctx) > 0 {
				return errors.New("a month did not close")
			}
			now = day.Add(8 * time.Hour)
		}
		if _, err := s.Take(ctx, &d.Feed); err != nil {
			return err
		}
	}
	now = today
	if work.Tick(ctx) > 0 {
		return errors.New("a month did not close")
	}
	for _, a := range w.Agencies { // all but the newest invoice are approved and paid
		l, err := s.Invoices(ctx, two, a.ID)
		if err != nil {
			return err
		}
		for i := len(l) - 1; i > 0; i-- {
			if _, err := s.Approve(ctx, two, a.ID, l[i].ID); err != nil {
				return err
			}
			if i > 1 && l[i].Total > 0 {
				if err := s.Receive(ctx, two, a.ID, l[i].ID, now.Format(time.DateOnly), l[i].Total, "CHK-"+l[i].Month); err != nil {
					return err
				}
			}
		}
	}
	fmt.Println("Three made-up agencies are ready. These logins are shown only once.")
	for _, l := range logins {
		fmt.Printf("  %-14s %-24s password %s  authenticator secret %s\n", l.role, l.email, l.pw, l.secret)
	}
	return nil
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
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	began := time.Now()
	rep, err := world.Prove(ctx, world.New(p), world.Rough{Exe: exe, DSN: dsn, Dir: dir, KillEvery: every, Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }})
	if err != nil {
		return err
	}
	fmt.Printf("\n%d trips, %d money entries, %d messages (%d were repeats) in %s\nThe program was killed %d times, and %d requests had to be sent again\n%d statements, %d invoices, %d late entries\nCollected %s, our invoices %s, paid to us %s\n",
		rep.Trips, rep.Entries, rep.Messages, rep.Repeats, time.Since(began).Round(time.Second), rep.Kills, rep.Retries, rep.Statements, rep.Invoices, rep.Late, books.Dollars(rep.Collected), books.Dollars(rep.Billed), books.Dollars(rep.Paid))
	if len(rep.Faults) > 0 {
		return fmt.Errorf("%d faults, such as:\n  %s", len(rep.Faults), strings.Join(rep.Faults, "\n  "))
	}
	fmt.Println("Every number matches.")
	return nil
}
