// Packets prints the records of ambulance trips and binds the papers that a letter promises.
//
//	packets serve [-addr 127.0.0.1:8965] [-data folder]
//	packets migrate
//	packets print -agency BAY -trip T1 -out folder    the trip's records as PDF files
//
// It needs DATABASE_URL, and PACKETS_CHARTING_USER with PACKETS_CHARTING_PIN for charting's billing sign-in.
// There is no live mode: every connection must be on this computer.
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
	_ "time/tzdata" // Windows has no list of time zones

	"loadedmile/packets/desk"
	"loadedmile/packets/door"
	"loadedmile/packets/edi"
	"loadedmile/packets/record"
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
		return errors.New("use: packets serve | migrate | print")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8965", "address, on this computer only")
	data := fs.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "folder with setup.json")
	agency := fs.String("agency", "", "print: the agency")
	trip := fs.String("trip", "", "print: the trip")
	out := fs.String("out", ".", "print: the folder to write to")
	fs.Parse(args[1:])

	set, err := setup(filepath.Join(*data, "setup.json"))
	if err != nil {
		return err
	}
	set.User, set.PIN = os.Getenv("PACKETS_CHARTING_USER"), os.Getenv("PACKETS_CHARTING_PIN")
	set.DispatchKey, set.GatewayKey = os.Getenv("LM_DISPATCH_KEY"), os.Getenv("LM_GATEWAY_KEY")
	if args[0] == "print" { // needs no database
		d := desk.New(nil, set, time.Now)
		n := 0
		for _, k := range desk.Printable {
			raw, err := d.Print(ctx, *agency, *trip, k)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", k, err)
				continue
			}
			f := filepath.Join(*out, k+".pdf")
			if err := os.WriteFile(f, raw, 0o600); err != nil {
				return err
			}
			fmt.Println(f)
			n++
		}
		if n == 0 {
			return errors.New("nothing was printed")
		}
		return nil
	}
	if args[0] != "serve" && args[0] != "migrate" {
		return fmt.Errorf("there is no command %q", args[0])
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	db, err := desk.Open(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := desk.Migrate(ctx, db); err != nil || args[0] == "migrate" {
		return err
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8965. There is no sign-in yet")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	d := desk.New(db, set, time.Now)
	d.Door = door.FromEnv("packets", "LM_PACKETS_KEY")
	srv := &http.Server{Handler: d.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("packets", "page", "http://"+l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// setup reads the setup. The first start writes a made-up one that fits charting's sample agencies.
func setup(path string) (*desk.Setup, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		s := desk.Setup{MadeUp: true, Charting: "http://127.0.0.1:8090", Gateway: "http://127.0.0.1:8960"}
		for _, x := range [][2]string{{"BAY", "Bayline EMS"}, {"CFA", "Cedar Fork Fire & EMS"}, {"NLM", "Northline Medical Transport"}} {
			s.Agencies = append(s.Agencies, desk.Agency{Agency: record.Agency{AgencyID: x[0], Name: x[1], NPI: "1234567893"}, TimeZone: "America/Chicago",
				Street: "100 Made Up Road", City: "Corpus Christi", State: "TX", ZIP: "78401-0001",
				Payers: []edi.Payer{{PayerID: "MADEUP1", Name: "Made-up Health Plan", Version: "6020", Form: "cda", Sender: x[0] + "TEST", Receiver: "MADEUP1"}}})
		}
		raw, _ := json.MarshalIndent(s, "", "  ")
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, append(raw, '\n'), 0o600)); err != nil {
			return nil, err
		}
	}
	return desk.Load(path)
}
