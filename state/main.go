// Command state keeps an ambulance agency's own data and reports it, with the
// agency's finished charts, to the states it works in.
//
//	state serve                 run the program
//	state serve -sample         the same, with a made-up agency and a made-up state
//	state pretend               run only a made-up state
//	state check FILE...         check NEMSIS files
//	state agency ID NAME        add an agency by hand
package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/state/nemsis"
	"loadedmile/state/official"
	"loadedmile/state/pretend"
	"loadedmile/state/server"
)

//go:embed web
var web embed.FS

//go:embed sample/bay.json
var sampleAgency []byte

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "state:", err)
		os.Exit(1)
	}
}

func env(name, or string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return or
}

func run(args []string) error {
	command := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch command {
	case "serve":
		return serve(ctx, args)
	case "pretend":
		return runPretend(ctx, args)
	case "check":
		return check(ctx, args)
	case "agency":
		if len(args) != 2 {
			return errors.New("write: state agency ID NAME")
		}
		s, done, err := open(ctx, env("DATA_DIR", "data"))
		if err != nil {
			return err
		}
		defer done()
		return s.AddAgency(ctx, args[0], args[1], nil)
	}
	return fmt.Errorf("there is no command %q", command)
}

func open(ctx context.Context, data string) (*server.Server, func(), error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return nil, nil, errors.New("DATABASE_URL is not set")
	}
	seal, err := server.NewSeal(data)
	if err != nil {
		return nil, nil, err
	}
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, nil, err
	}
	s, err := server.New(ctx, db, seal)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return s, db.Close, nil
}

type words []string

func (w *words) String() string     { return strings.Join(*w, ", ") }
func (w *words) Set(s string) error { *w = append(*w, s); return nil }

// toolsDir finds the folder with the official check, beside the program or here.
func toolsDir() string {
	if v := os.Getenv("LM_NEMSIS_TOOLS"); v != "" {
		return v
	}
	if exe, err := os.Executable(); err == nil {
		if d := filepath.Join(filepath.Dir(exe), "tools"); official.Find(d) != nil {
			return d
		}
	}
	return "tools"
}

func serve(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := f.String("addr", env("ADDR", "127.0.0.1:8098"), "address to listen on")
	data := f.String("data", env("DATA_DIR", "data"), "folder for the key that seals passwords")
	charting := f.String("charting", env("CHARTING_URL", ""), "address of the charting part")
	user := f.String("charting-user", env("CHARTING_USER", "BILL-1"), "charting's billing sign-in; its PIN goes in CHARTING_PIN")
	dispatch := f.String("dispatch", env("DISPATCH_URL", ""), "address of the dispatch part")
	every := f.Duration("every", 30*time.Second, "how often to look for work")
	settle := f.Duration("settle", 10*time.Minute, "how long after the last change agency data is sent")
	home := f.Bool("home-only", false, "send only to a made-up state on this computer")
	sample := f.Bool("sample", false, "made-up agency, and a made-up state to send to")
	var rules words
	f.Var(&rules, "rules", "a state's own rule file for the official check, like EMSDataSet=texas.sch; may be repeated")
	f.Parse(args) //nolint:errcheck // it exits by itself
	if f.NArg() > 0 {
		return fmt.Errorf("%q does not belong here", f.Arg(0))
	}
	s, done, err := open(ctx, *data)
	if err != nil {
		return err
	}
	defer done()
	s.Settle, s.HomeOnly = *settle, *home || *sample || os.Getenv("LM_TRIAL") == "1"
	if s.Official = official.Find(toolsDir(), rules...); s.Official == nil {
		log.Print("the official NEMSIS check is not on this computer (tools/fetch_nemsis.sh gets it), so charts are checked for structure only before they are sent")
	} else {
		defer s.Official.Close()
	}
	if *charting != "" {
		s.Charts = &server.Charting{URL: *charting, UserID: *user, PIN: os.Getenv("CHARTING_PIN")}
	}
	if *dispatch != "" {
		s.Dispatch = &server.Dispatch{URL: *dispatch, Key: os.Getenv("LM_DISPATCH_KEY")}
	}
	files, err := fs.Sub(web, "web")
	if err != nil {
		return err
	}
	if err := s.Files(files); err != nil {
		return err
	}
	if *sample {
		if err := addSample(ctx, s); err != nil {
			return err
		}
	}
	if err := s.Meet(ctx); err != nil {
		log.Print(err)
	}
	// Whatever ends the program, such as an address that is taken, ends the work too.
	ctx, stop := context.WithCancel(ctx)
	worked := make(chan struct{})
	go func() { defer close(worked); s.Run(ctx, *every) }()
	defer func() { stop(); <-worked }()
	return listen(ctx, *addr, s.Handler(), "state reporting")
}

func listen(ctx context.Context, addr string, h http.Handler, what string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		wait, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(wait) //nolint:errcheck // the process is ending
	}()
	log.Printf("%s on http://%s", what, l.Addr())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// The made-up state's sign-in. It guards nothing: that state only exists here.
const (
	sampleUser = "WS_SAMPLE"
	samplePass = "made-up-password"
)

func pretendState(slow time.Duration) *pretend.Server {
	return &pretend.Server{Users: map[string]string{sampleUser: samplePass}, NeedsAgency: true, KB: 20480, Slow: func() time.Duration { return slow }, Checker: official.Find(toolsDir())}
}

func runPretend(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("pretend", flag.ExitOnError)
	addr := f.String("addr", "127.0.0.1:8099", "address to listen on; this computer only")
	slow := f.Duration("slow", 5*time.Second, "how long it takes to work on a file")
	f.Parse(args) //nolint:errcheck // it exits by itself
	if h, _, err := net.SplitHostPort(*addr); err != nil || h != "localhost" && !net.ParseIP(h).IsLoopback() {
		return errors.New("the made-up state answers this computer only")
	}
	p := pretendState(*slow)
	defer p.Checker.Close()
	log.Printf("sign in to it as %s with the password %s", sampleUser, samplePass)
	return listen(ctx, *addr, p, "a made-up state")
}

func addSample(ctx context.Context, s *server.Server) error {
	l, err := net.Listen("tcp", env("LM_PRETEND_ADDR", "127.0.0.1:8099"))
	if err != nil {
		return fmt.Errorf("the made-up state: %w", err)
	}
	p := pretendState(5 * time.Second)
	p.Checker = s.Official
	go http.Serve(l, p) //nolint:errcheck // it ends with the program
	log.Printf("a made-up state on http://%s", l.Addr())
	if err := s.AddAgency(ctx, "BAY", "Bayline EMS", nil); err != nil {
		return err
	}
	var rec nemsis.Record
	if err := json.Unmarshal(sampleAgency, &rec); err != nil {
		return err
	}
	return s.Sample(ctx, "BAY", rec, "http://"+l.Addr().String()+"/ws", sampleUser, samplePass)
}

func check(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return errors.New("name at least one file")
	}
	o := official.Find(toolsDir())
	defer o.Close()
	bad := 0
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		n, err := nemsis.Read(bytes.NewReader(b))
		if err != nil {
			fmt.Printf("%s: %v\n", p, err)
			bad++
			continue
		}
		problems := append(nemsis.Structure(n), nemsis.Rules(n, time.Now())...)
		for _, x := range problems {
			fmt.Printf("%s: %s: %s (%s): %s\n", p, x.Level, x.Title, x.Path, x.Message)
		}
		wrong := nemsis.Bad(problems)
		r, err := o.Check(ctx, b, false)
		switch {
		case errors.Is(err, official.ErrNotSetUp):
			fmt.Printf("%s: the official check is not on this computer; only this program's own checks ran\n", p)
		case err != nil:
			return err
		default:
			if n.Name != "DEMDataSet" { // for agency files the two say the same
				for _, e := range r.Errors {
					fmt.Printf("%s: error: %s (%s)\n", p, e.Message, e.RuleID)
				}
				for _, e := range r.Warnings {
					fmt.Printf("%s: warning: %s (%s)\n", p, e.Message, e.RuleID)
				}
			}
			wrong = wrong || !r.Passed
		}
		if wrong {
			bad++
		} else {
			fmt.Printf("%s: passed\n", p)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d files have errors", bad, len(files))
	}
	return nil
}
