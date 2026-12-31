// Rounds runs the errands between the parts that no part runs by itself. It reads
// the joined program's books, asks each part what it is there to be asked, and
// keeps one list of what people should know. It changes nothing in the books.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // Windows has no list of time zones

	"github.com/jackc/pgx/v5"

	"loadedmile/app/parts"
	"loadedmile/rounds/door"
)

const usage = `rounds serve [-addr 127.0.0.1:8996] [-data data] [-config rounds.json]   go round by the clock, and show the list
rounds once  [-data data] [-config rounds.json] [errand ...]             run errands now, and print the list
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "rounds:", err)
		os.Exit(1)
	}
}

// Config says which parts there are. A part that is not named is left alone.
type Config struct {
	Test     bool   `json:"test"`
	AppSetup string `json:"app_setup"`            // the joined program's setup.json
	Days     int    `json:"look_back_days"`       // how old a trip may be; 400 unless set
	Enroll   *Site  `json:"enroll,omitempty"`     // may this agency bill this payer
	Coding   *Site  `json:"coding,omitempty"`     // codes no payer accepts
	Series   *Site  `json:"series,omitempty"`     // repeating rides; also needs dispatch_url
	Owed     *Site  `json:"owed,omitempty"`       // what Texas law makes private plans pay; also takes plans
	Facility *Site  `json:"facilities,omitempty"` // trips a hospital or nursing home owes; keys come from ROUNDS_FACILITIES_KEY_<agency_id>
	Commands []struct {
		Name  string   `json:"name"`
		Run   []string `json:"run"`
		Every string   `json:"every"`
		Say   string   `json:"when_it_says_no"` // set: ending with an error is news, not a breakdown
		Do    string   `json:"do"`
	} `json:"commands,omitempty"`
}

type Site struct {
	URL          string          `json:"url"`
	Every        string          `json:"every"`
	DispatchURL  string          `json:"dispatch_url,omitempty"`
	DispatchUser string          `json:"dispatch_user,omitempty"`
	Plans        map[string]Plan `json:"plans,omitempty"`
}

// fromEnv is the config when nobody wrote one: ops tells each part where the
// others are, in ENROLL_URL and so on.
func fromEnv() *Config {
	c := &Config{Test: os.Getenv("LM_TEST") != "", AppSetup: os.Getenv("APP_SETUP"), Days: 400}
	site := func(name string) *Site {
		if at := os.Getenv(name); at != "" {
			return &Site{URL: at}
		}
		return nil
	}
	c.Enroll, c.Coding, c.Owed = site("ENROLL_URL"), site("CODING_URL"), site("OWED_URL")
	if c.Series = site("SERIES_URL"); c.Series != nil {
		if c.Series.DispatchURL = os.Getenv("DISPATCH_URL"); c.Series.DispatchURL == "" {
			c.Series = nil
		}
	}
	return c
}

func readConfig(path string) (*Config, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) && os.Getenv("LM_TEST") != "" {
		return fromEnv(), nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	c := &Config{}
	if err := d.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if !c.Test {
		return nil, errors.New("only test mode exists: set \"test\": true. Lawyers, billing experts and a security reviewer have to look at this before real use")
	}
	if c.Days == 0 {
		c.Days = 400
	}
	return c, nil
}

func every(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err == nil && d < time.Second {
		err = errors.New("less than a second")
	}
	if err != nil {
		return 0, fmt.Errorf("every %q: %w", s, err)
	}
	return d, nil
}

func (c *Config) errands() (out []Errand, err error) {
	add := func(name string, s *Site, def time.Duration, f func(context.Context, *Round) ([]Finding, string, error), keep bool) {
		d, e := every(s.Every, def)
		err = errors.Join(err, e)
		out = append(out, Errand{Name: name, Every: d, Run: f, Keep: keep})
	}
	local := func(name, at string) string {
		h, _, e := net.SplitHostPort(strings.TrimPrefix(at, "http://"))
		if ip := net.ParseIP(h); !strings.HasPrefix(at, "http://") || e != nil || h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			err = errors.Join(err, fmt.Errorf("%s: %q is not an address on this computer, and patients' facts may not leave it", name, at))
		}
		return strings.TrimSuffix(at, "/")
	}
	if s := c.Enroll; s != nil {
		add("enroll", s, time.Hour, enrollErrand(local("enroll", s.URL)), false)
	}
	if s := c.Coding; s != nil {
		add("coding", s, time.Hour, codingErrand(local("coding", s.URL)), false)
	}
	if s := c.Series; s != nil {
		user := s.DispatchUser
		if user == "" {
			user = "billing"
		}
		add("series", s, time.Hour, seriesErrand(local("series", s.URL), local("dispatch", s.DispatchURL), user), false)
	}
	if s := c.Owed; s != nil {
		add("owed", s, 6*time.Hour, owedErrand(local("owed", s.URL), s.Plans), false)
	}
	if s := c.Facility; s != nil {
		add("facilities", s, time.Hour, facilitiesErrand(local("facilities", s.URL), func(a string) string { return os.Getenv("ROUNDS_FACILITIES_KEY_" + a) }), true)
	}
	for _, x := range c.Commands {
		if x.Name == "" || len(x.Run) == 0 {
			return nil, errors.New("a command needs a name and what to run")
		}
		add(x.Name, &Site{Every: x.Every}, 24*time.Hour, commandErrand(x.Run, x.Say, x.Do), false)
	}
	seen := map[string]bool{}
	for _, e := range out {
		if seen[e.Name] {
			err = errors.Join(err, fmt.Errorf("two errands are called %q", e.Name))
		}
		seen[e.Name] = true
	}
	return out, err
}

// Walker runs errands and writes down what they find.
type Walker struct {
	conf    *Config
	errands []Errand
	book    *Book
	dsn     string
	now     func() time.Time
	mu      sync.Mutex
	kept    map[string]bool
	missing string // what somebody has to set before any errand can go
}

func open(config, data string) (*Walker, error) {
	c, err := readConfig(config)
	if err != nil {
		return nil, err
	}
	w := &Walker{conf: c, dsn: os.Getenv("APP_DATABASE_URL"), now: time.Now, kept: map[string]bool{}}
	if w.errands, err = c.errands(); err != nil {
		return nil, err
	}
	switch { // the page opens all the same, and says what is missing
	case w.dsn == "":
		w.missing = "Set APP_DATABASE_URL to the joined program's database."
	case c.AppSetup == "":
		w.missing = "Name the joined program's setup.json, as app_setup in the config or in APP_SETUP."
	case len(w.errands) == 0:
		w.missing = "The config names no part to ask."
	}
	if at := os.Getenv("ROUNDS_CLOCK_FILE"); at != "" && os.Getenv("LM_TEST") != "" { // tests move the time
		w.now = func() time.Time {
			for range 50 {
				raw, err := os.ReadFile(at)
				if t, e := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw))); err == nil && e == nil {
					return t
				}
				time.Sleep(5 * time.Millisecond)
			}
			slog.Error("the test clock cannot be read", "file", at)
			os.Exit(1)
			return time.Time{}
		}
	}
	w.book, err = openBook(data)
	return w, err
}

// visit runs one errand once.
func (w *Walker) visit(ctx context.Context, e *Errand) error {
	ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
	defer stop()
	err := func() error {
		set, err := parts.ReadSetup(w.conf.AppSetup) // read again each time: agencies and payers join
		if err != nil {
			return err
		}
		w.mu.Lock()
		kept := w.kept[e.Name]
		w.mu.Unlock()
		r := &Round{conf: w.conf, set: set, now: w.now(), kept: kept, web: &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
		r.rides = func(ctx context.Context, a *parts.Agency) ([]*Ride, error) {
			db, err := pgx.Connect(ctx, w.dsn)
			if err != nil {
				return nil, errors.New("the joined program's database cannot be reached") // the address holds a password
			}
			defer db.Close(context.WithoutCancel(ctx))
			return books(ctx, db, a, r.now.AddDate(0, 0, -w.conf.Days).Format(time.DateOnly))
		}
		found, told, err := e.Run(ctx, r)
		if err != nil {
			return err
		}
		err = w.book.took(e.Name, found, told, e.Keep, w.now())
		w.mu.Lock()
		w.kept[e.Name] = err == nil
		w.mu.Unlock()
		return err
	}()
	if err != nil && ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		n := w.book.failed(e.Name, err, w.now())
		slog.Warn("an errand did not work", "errand", e.Name, "times", n, "why", err)
	}
	return err
}

// walk keeps one errand going. After trouble it waits a little longer each time.
func (w *Walker) walk(ctx context.Context, e Errand) {
	fails := 0
	for {
		wait := e.Every
		if err := w.visit(ctx, &e); err != nil {
			fails++
			wait = min(e.Every, 15*time.Second<<min(fails, 8))
		} else {
			fails = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	def := os.Getenv("DATA_DIR")
	if def == "" {
		def = "data"
	}
	addr, data, config := f.String("addr", "127.0.0.1:8996", "where the list is shown; this computer only"), f.String("data", def, "where the list is kept"), f.String("config", "", "which parts to ask")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if *config == "" {
		*config = filepath.Join(*data, "rounds.json")
	}
	switch args[0] {
	case "once":
		w, err := open(*config, *data)
		if err != nil {
			return err
		}
		if w.missing != "" {
			return errors.New(w.missing)
		}
		var all error
		for _, name := range f.Args() {
			if !slices.ContainsFunc(w.errands, func(e Errand) bool { return e.Name == name }) {
				return fmt.Errorf("there is no errand %q in the config", name)
			}
		}
		for i := range w.errands {
			if e := &w.errands[i]; f.NArg() == 0 || slices.Contains(f.Args(), e.Name) {
				if err := w.visit(ctx, e); err != nil {
					all = errors.Join(all, fmt.Errorf("%s: %w", e.Name, err))
				}
			}
		}
		found, visits := w.book.list("", false)
		out, err := json.MarshalIndent(map[string]any{"findings": found, "errands": visits}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return all
	case "serve":
		host, _, err := net.SplitHostPort(*addr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("the address must be on this computer, such as 127.0.0.1:8996, not %q", *addr)
		}
		w, err := open(*config, *data)
		if err != nil {
			return err
		}
		var all sync.WaitGroup
		if w.missing != "" {
			slog.Warn("no errand goes yet", "why", w.missing)
		} else if os.Getenv("LM_TRIAL") == "" { // a trial runs on a copy and must do nothing by itself
			for _, e := range w.errands {
				all.Go(func() { w.walk(ctx, e) })
			}
		}
		s := &http.Server{Addr: *addr, Handler: w.site(door.FromEnv("rounds", "LM_ROUNDS_KEY")), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
		go func() {
			<-ctx.Done()
			c, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			s.Shutdown(c) //nolint:errcheck // the program is ending
		}()
		slog.Info("rounds is ready", "address", "http://"+*addr, "errands", len(w.errands))
		err = s.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		all.Wait()
		return err
	}
	fmt.Print(usage)
	return fmt.Errorf("there is no command %q", args[0])
}
