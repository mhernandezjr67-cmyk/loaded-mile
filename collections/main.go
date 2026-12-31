// Collections keeps what is with a collection agency: what may go there, what they brought in, and what comes back.
//
//	collections serve [-addr 127.0.0.1:8995] [-data folder]
//	collections migrate
//	collections read -agency AG1 -collector NORTH -file name
//	collections demo      serve, with a made-up collection agency that works fast
//	collections prove     months of made-up work with crashes, compared with the truth
//
// It needs DATABASE_URL. With PATIENTS_DATABASE_URL it follows the patients part, reading only. There is no live mode: files lie in a folder on this computer and go nowhere by themselves.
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

	"loadedmile/collections/book"
	"loadedmile/collections/door"
	"loadedmile/collections/pretend"
	"loadedmile/collections/prove"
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
		return errors.New("use: collections serve | migrate | read | demo | prove")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8995", "address, on this computer only")
	data := fs.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "folder with setup.json and the files")
	agency := fs.String("agency", "", "read: the ambulance agency")
	collector := fs.String("collector", "", "read: the collection agency")
	file := fs.String("file", "", "read: the file")
	seed := fs.Uint64("seed", 1, "prove: another number gives another world")
	days := fs.Int("days", 200, "prove: made-up days")
	each := fs.Int("each", 6, "prove: debts for each agency and day")
	calm := fs.Bool("calm", false, "prove: break nothing")
	out := fs.String("out", "", "prove: also write the report here")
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
	if args[0] == "prove" {
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname='collections'`).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errors.New("the proof needs an empty database, and this one already has collections")
		}
	}
	if err := book.Migrate(ctx, db); err != nil {
		return err
	}
	switch args[0] {
	case "migrate":
		return nil
	case "prove":
		rep, err := prove.Run(ctx, db, prove.Plan{Seed: *seed, Days: *days, PerDay: *each, Calm: *calm}, func(s string) { fmt.Fprintln(os.Stderr, s) })
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(raw))
		if *out != "" {
			if err := os.WriteFile(*out, append(raw, '\n'), 0o644); err != nil {
				return err
			}
		}
		if len(rep.Wrong) > 0 {
			return fmt.Errorf("%d things are wrong", len(rep.Wrong))
		}
		return nil
	case "serve", "demo", "read":
	default:
		return fmt.Errorf("there is no command %q", args[0])
	}
	set, err := setup(filepath.Join(*data, "setup.json"))
	if err != nil {
		return err
	}
	b := &book.Book{DB: db, Set: set, Now: time.Now, Folder: filepath.Join(*data, "files"), Quiet: os.Getenv("LM_TRIAL") != "", Door: door.FromEnv("collections", "LM_COLLECTIONS_KEY")}
	if url := os.Getenv("PATIENTS_DATABASE_URL"); url != "" && args[0] != "demo" {
		if b.Patients, err = book.OpenPatients(ctx, url); err != nil {
			return err
		}
		defer b.Patients.Close()
	}
	if args[0] == "read" {
		raw, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		f, err := b.Load(ctx, *agency, *collector, filepath.Base(*file), raw)
		if err != nil {
			return err
		}
		raw, _ = json.MarshalIndent(f, "", "  ")
		fmt.Println(string(raw))
		if f.Status == "refused" {
			return errors.New("the file was not used")
		}
		return nil
	}
	every := time.Minute
	if args[0] == "demo" {
		every = 2 * time.Second
		if err := show(ctx, b); err != nil {
			return err
		}
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8995")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	go b.Run(ctx, every)
	srv := &http.Server{Handler: b.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("collections", "page", "http://"+l.Addr().String(), "trial", b.Quiet)
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// setup reads the setup. The first start writes a made-up one.
func setup(path string) (*book.Setup, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		next := time.Now().AddDate(1, 0, 0).Format(time.DateOnly)
		s := book.Setup{MadeUp: true}
		for i, name := range []string{"Bayou Sample EMS", "Hill Country Sample Ambulance"} {
			s.Agencies = append(s.Agencies, book.Agency{AgencyID: fmt.Sprintf("AG%d", i+1), Name: name, Address: fmt.Sprintf("%d Sample Street, Houston, TX 77001", 100*(i+1)), Phone: "713-555-0100", SmallestCents: 2500, Collectors: []book.Collector{
				{CollectorID: "NORTH", Name: "North Sample Recovery", RateBP: 2500, BondUntil: next, PrivacyOn: "2026-01-01"},
				{CollectorID: "SOUTH", Name: "South Sample Services", RateBP: 3000, Remits: "gross", BondUntil: next, PrivacyOn: "2026-01-01"}}})
		}
		raw, _ := json.MarshalIndent(s, "", "  ")
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, append(raw, '\n'), 0o600)); err != nil {
			return nil, err
		}
	}
	return book.Load(path)
}

// show fills a demo: some debts, and a collection agency for which a day passes every few seconds.
func show(ctx context.Context, b *book.Book) error {
	begin := time.Now()
	b.Now = func() time.Time { return begin.Add(time.Since(begin) * 14400) } // a day in six seconds
	back := func(n int) string { return begin.AddDate(0, 0, -n).Format(time.DateOnly) }
	a := b.Set.Agencies[0]
	tag := begin.Format("0102-150405")
	for i, name := range []string{"Rosa Ejemplo", "Sam Sample", "Ines Muestra", "Bo Placeholder", "Lee Example", "Ana Prueba", "Kim Specimen", "Joe Pretend"} {
		var first, last string
		fmt.Sscan(name, &first, &last)
		owed := int64(18_000 + 13_700*i)
		q := book.Request{MessageID: fmt.Sprintf("DEMO-%s-%d", tag, i), AgencyID: a.AgencyID, TripID: fmt.Sprintf("DEMO-%s-%d", tag, i), ClaimID: fmt.Sprintf("C%d", i), AskedBy: "Biller One", ApprovedBy: "Owner Two", ApprovedOn: back(0), DateOfService: back(200), Action: "bill", BillTo: "patient", Paused: []book.Pause{},
			Debtor:     book.Debtor{FirstName: first, LastName: last, DateOfBirth: "1970-01-01", Address1: fmt.Sprintf("%d Example Street", i+1), City: "Pecan", State: "TX", Zip: "75000", Language: "en"},
			Statements: []string{back(160), back(130), back(100), back(70)}, ItemizedOn: back(160), LastStatement: owed, Amounts: book.Amounts{Charge: owed + 90_000, Insurance: 90_000, Owed: owed}}
		switch i {
		case 1:
			q.Paused = []book.Pause{{Reason: "dispute", Since: back(4)}}
		case 2:
			q.DateOfService = back(1500)
			q.Statements = []string{back(1400), back(1370), back(1340)}
		case 3:
			q.ItemizedOn = ""
		}
		if _, err := b.Place(ctx, q); err != nil {
			return err
		}
	}
	for _, c := range a.Collectors {
		go func() {
			co := pretend.New(uint64(begin.UnixNano()), c.RateBP, c.Remits == "gross", true)
			dir, day := filepath.Join(b.Folder, a.AgencyID, c.CollectorID), ""
			os.MkdirAll(filepath.Join(dir, "from_them"), 0o700)
			for ctx.Err() == nil {
				time.Sleep(time.Second)
				if now := b.Now().Format(time.DateOnly); now != day {
					day = now
				} else {
					continue
				}
				names, _ := filepath.Glob(filepath.Join(dir, "to_them", "*.csv"))
				for _, n := range names {
					if raw, err := os.ReadFile(n); err == nil {
						co.Take(raw, day)
						os.Remove(n)
					}
				}
				co.Work(day)
				if raw, no, _, _ := co.File(day); raw != nil {
					name := filepath.Join(dir, "from_them", fmt.Sprintf("%s_%05d", c.CollectorID, no))
					os.WriteFile(name+".part", raw, 0o600)
					os.Rename(name+".part", name+".csv")
				}
			}
		}()
	}
	return nil
}
