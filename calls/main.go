// Calls is the phone desk of a billing office: who is calling, what may be said, which call back was promised, and
// what insurers say about claims they have not answered.
//
//	calls serve           the screen and the JSON interface, with the database in DATABASE_URL
//	calls serve -sample   the same, with a made-up office
//	calls demo            made-up calls for it, in an empty database
//
// It dials nothing, records no voice and sends nothing.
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
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // on a computer without its own list

	"loadedmile/calls/books"
	"loadedmile/calls/door"
	"loadedmile/calls/fake"
	"loadedmile/calls/store"
	"loadedmile/calls/web"
)

const help = `calls serve [-addr 127.0.0.1:8410] [-sample]   the screen
calls demo                                    made-up calls, in an empty database

DATABASE_URL names a PostgreSQL database for the calls. APP_DATABASE_URL and APP_SETUP name the books of the
joined program (app). -sample works with a made-up office instead. The README lists the other settings.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "calls:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	addr := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8410"), "address to listen on")
	sample := f.Bool("sample", false, "work with a made-up office")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "demo" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL database")
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr has to be on this computer, such as 127.0.0.1:8410. People come in through the access folder")
	}
	var b books.Books
	if *sample || args[0] == "demo" {
		b = fake.New(time.Now())
	} else {
		from, file := os.Getenv("APP_DATABASE_URL"), os.Getenv("APP_SETUP")
		if from == "" || file == "" {
			return errors.New("set APP_DATABASE_URL and APP_SETUP to the books of the joined program, or start with -sample")
		}
		j, err := books.Open(ctx, from, file)
		if err != nil {
			return err
		}
		defer j.DB.Close()
		b = j
	}
	s, err := store.Open(ctx, dsn, os.Getenv("LM_TIMEZONE"), b)
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if args[0] == "demo" {
		return fake.Demo(ctx, s)
	}
	go s.Mind(ctx, time.Minute, func(err error) { slog.Warn("the books were not read, and will be asked again", "error", err) })
	s.Wishes = web.Privacy(os.Getenv("PRIVACY_URL"), os.Getenv("LM_PRIVACY_KEY"))
	sites := sites(os.Getenv)
	h := &http.Server{Addr: *addr, Handler: (&web.Server{Store: s, Door: door.FromEnv("calls", "LM_CALLS_KEY"), Sites: sites, Seen: web.Access(os.Getenv("ACCESS_URL"), os.Getenv("LM_ACCESS_KEY"))}).Handler(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 3 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		h.Shutdown(c) //nolint:errcheck // the program ends either way
	}()
	slog.Info("the phone desk is open", "address", "http://"+*addr)
	if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// sites says where the other parts are. The joined program runs patient billing and the work screen on the ports after its own.
func sites(getenv func(string) string) map[string]string {
	out := map[string]string{}
	if u, err := url.Parse(getenv("APP_URL")); err == nil && u.Port() != "" {
		n, _ := strconv.Atoi(u.Port())
		out["patients"] = "http://" + net.JoinHostPort(u.Hostname(), strconv.Itoa(n+1))
		out["workspace"] = "http://" + net.JoinHostPort(u.Hostname(), strconv.Itoa(n+4))
	}
	if u := getenv("PRIVACY_URL"); strings.HasPrefix(u, "http://") {
		out["privacy"] = strings.TrimSuffix(u, "/")
	}
	return out
}
