// Gateway reads bank files, sends letters and faxes, and passes coverage questions on.
//
//	gateway serve [-addr 127.0.0.1:8960] [-data folder]
//	gateway migrate
//	gateway bank -file name [-account number]
//	gateway demo      serve, with a made-up mail and fax service, letters and bank files
//	gateway prove     months of made-up work with crashes, compared with the truth
//
// It needs DATABASE_URL. There is no live mode: every connection must be on this computer.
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
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"loadedmile/gateway/bank"
	"loadedmile/gateway/door"
	"loadedmile/gateway/hub"
	"loadedmile/gateway/pretend"
	"loadedmile/gateway/prove"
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
		return errors.New("use: gateway serve | migrate | bank | demo | prove")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8960", "address, on this computer only")
	data := fs.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "folder with setup.json")
	file := fs.String("file", "", "bank: the file to read")
	account := fs.String("account", "", "bank: the account number, for a spreadsheet that does not name it")
	seed := fs.Uint64("seed", 1, "prove: another number gives another world")
	days := fs.Int("days", 90, "prove: made-up days")
	letters := fs.Int("letters", 6, "prove: letters for each agency and day")
	calm := fs.Bool("calm", false, "prove: break nothing")
	out := fs.String("out", "", "prove: also write the report here")
	fs.Parse(args[1:])

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	db, err := hub.Open(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	if args[0] == "prove" {
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname='gateway'`).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errors.New("the proof needs an empty database, and this one already has a gateway")
		}
	}
	if err := hub.Migrate(ctx, db); err != nil {
		return err
	}
	switch args[0] {
	case "migrate":
		return nil
	case "prove":
		rep, err := prove.Run(ctx, db, prove.Plan{Seed: *seed, Days: *days, Letters: *letters, Calm: *calm}, func(s string) { fmt.Fprintln(os.Stderr, s) })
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
	case "serve", "demo", "bank":
	default:
		return fmt.Errorf("there is no command %q", args[0])
	}
	set, err := setup(filepath.Join(*data, "setup.json"))
	if err != nil {
		return err
	}
	h := &hub.Hub{DB: db, Set: set, Now: time.Now, Quiet: os.Getenv("LM_TRIAL") != "", Door: door.FromEnv("gateway", "LM_GATEWAY_KEY")}
	if args[0] == "bank" {
		raw, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		rep, err := h.LoadBank(ctx, filepath.Base(*file), raw, *account)
		if err != nil {
			return err
		}
		raw, _ = json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(raw))
		if rep.Status == "refused" {
			return errors.New("the file was not used")
		}
		return nil
	}
	if args[0] == "demo" {
		if err := show(ctx, h); err != nil {
			return err
		}
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8960. There is no sign-in yet")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	every := time.Minute
	if args[0] == "demo" {
		every = 2 * time.Second
	}
	go h.Run(ctx, every)
	srv := &http.Server{Handler: h.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("gateway", "page", "http://"+l.Addr().String(), "trial", h.Quiet)
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// setup reads the setup. The first start writes a made-up one.
func setup(path string) (*hub.Setup, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		s := hub.Setup{MadeUp: true, Coverage: "http://127.0.0.1:8970", Packets: "http://127.0.0.1:8965"}
		for i, name := range []string{"Bayou Sample EMS", "Hill Country Sample Ambulance"} {
			id := fmt.Sprintf("AG%d", i+1)
			s.Agencies = append(s.Agencies, hub.Agency{AgencyID: id, Name: name, NPI: "1234567893", Address: []string{fmt.Sprintf("%d Sample Street", 100*(i+1)), "Houston, TX 77001"}, Phone: "713-555-0100",
				Payers: []hub.Payer{
					{OfficeAllyID: "SAMPLE1", Name: "Sample Medicare Contractor", Reach: hub.Reach{Fax: "713-555-0111", Mail: []string{"Appeals", "PO Box 1", "Dallas, TX 75001"}}},
					{OfficeAllyID: "SAMPLE2", Name: "Sample Health Plan", Reach: hub.Reach{Mail: []string{"Claims Appeals", "PO Box 2", "Austin, TX 78701"}}},
				},
				Papers:   hub.Reach{Fax: "713-555-0122"},
				Accounts: []hub.Account{{Number: fmt.Sprintf("00011122%d", i+1), Format: "bai2", Rules: bank.Rules{}, NotPayers: []string{"CARD PROCESSOR"}}}})
		}
		raw, _ := json.MarshalIndent(s, "", "  ")
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, append(raw, '\n'), 0o600)); err != nil {
			return nil, err
		}
	}
	return hub.Load(path)
}

// show fills a demo: some letters that arrive, some that do not, and three bank files.
func show(ctx context.Context, h *hub.Hub) error {
	shift := time.Duration(0) // the demo's day passes in minutes
	begin := time.Now()
	h.Now = func() time.Time { return begin.Add(time.Since(begin)*600 + shift) }
	c := pretend.NewCarrier(uint64(begin.UnixNano()), h.Now)
	h.Set.Carrier = httptest.NewServer(c).URL
	a := h.Set.Agencies[0]
	tag := begin.Format("0102-150405")
	c.Plan("DEMO-"+tag+"-2|"+a.Payers[0].Fax, "busy", "delivered")
	c.Plan("DEMO-"+tag+"-3|Claims Appeals", "returned")
	for i, l := range []hub.Letter{
		{Kind: "appeal", PayerID: a.Payers[0].OfficeAllyID, ClaimNumber: "C1001", PayerClaim: "9926001", AmountCents: 48215, Text: "You denied this claim because the trip was not needed for the patient's health.\n\nThe crew's report says that the patient could not sit up or stand, and had oxygen during the whole trip. The report and the physician certification are with this letter.\n\nPlease look at the claim again and pay it."},
		{Kind: "records", PayerID: a.Payers[0].OfficeAllyID, ClaimNumber: "C1002", Text: "You asked for the record of this trip. It is with this letter."},
		{Kind: "question", PayerID: a.Payers[1].OfficeAllyID, ClaimNumber: "C1003", Text: "We have had no answer to this claim for 45 days. Please tell us where it stands."},
		{Kind: "refund", PayerID: "NOT-IN-SETUP", ClaimNumber: "C1004", AmountCents: 12000, Text: "You paid this claim twice. We return the second payment."},
		{Kind: "paper_request", ClaimNumber: "T-2201", Text: "signature"},
	} {
		l.LetterID, l.AgencyID, l.NPI = fmt.Sprintf("DEMO-%s-%d", tag, i+1), a.AgencyID, a.NPI
		if err := h.TakeLetter(ctx, l); err != nil {
			return err
		}
	}
	day := begin.Format(time.DateOnly)
	good := pretend.BAI2(a.Accounts[0].Number, day, []pretend.Entry{
		{Cents: 482150, Type: "142", Trace: "82" + strings.ReplaceAll(tag, "-", ""), Words: "HCCLAIMPMT SAMPLE PAYER"},
		{Cents: 30500, Type: "165", Words: "CARD PROCESSOR BATCH 12"},
		{Cents: -120000, Type: "455", Words: "PAYROLL"},
		{Cents: -9900, Type: "455", Trace: "7" + strings.ReplaceAll(tag, "-", ""), Words: "REVERSAL"},
	})
	for _, f := range []struct {
		name string
		raw  []byte
	}{{"bank-" + day + ".bai", good}, {"bank-" + day + "-cut-off.bai", good[:len(good)*2/3]}} {
		if _, err := h.LoadBank(ctx, f.name, f.raw, ""); err != nil {
			return err
		}
	}
	return nil
}
