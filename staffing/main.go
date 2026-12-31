// Staffing works out how many ambulances each hour of the week needs, and the shifts that give that with the fewest crew hours.
//
//	staffing serve [-addr 127.0.0.1:8925] [-data folder]
//	staffing prove    made-up cities with a known truth
//
// It reads dispatch, keeps nothing and needs no database. There is no live mode.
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

	"loadedmile/staffing/desk"
	"loadedmile/staffing/door"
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
		return errors.New("use: staffing serve | prove")
	}
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8925", "address, on this computer only")
	data := fs.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "folder with setup.json")
	cities := fs.Int("cities", 40, "prove: how many")
	out := fs.String("out", "", "prove: also write the report here")
	fs.Parse(args[1:])
	switch args[0] {
	case "migrate": // there is no database. Every part has this command
		return nil
	case "prove":
		rep, err := desk.Prove(ctx, *cities)
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(raw))
		if *out != "" {
			return os.WriteFile(*out, append(raw, '\n'), 0o644)
		}
		return nil
	case "serve":
	default:
		return fmt.Errorf("there is no command %q", args[0])
	}
	path := filepath.Join(*data, "setup.json")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) { // the first start writes a made-up one
		if err := errors.Join(os.MkdirAll(*data, 0o700), os.WriteFile(path, []byte(desk.Sample+"\n"), 0o600)); err != nil {
			return err
		}
	}
	set, err := desk.Load(path)
	if err != nil {
		return err
	}
	if u := os.Getenv("DISPATCH_URL"); u != "" && set.Dispatch == "" {
		if set, err = set.With(u); err != nil {
			return err
		}
	}
	set.DispatchKey = os.Getenv("LM_DISPATCH_KEY")
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8925")
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	d := &desk.Desk{Set: set, Now: time.Now}
	srv := &http.Server{Handler: d.Handler(door.FromEnv("staffing", "LM_STAFFING_KEY")), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		late, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(late)
	}()
	slog.Info("staffing", "page", "http://"+l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
