// Approvals asks private plans to approve planned rides before they are driven.
// Dispatch knows the rides and coverage knows how to ask. A person fills in what
// neither knows and says when to ask.
package main

import (
	"cmp"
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
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Windows has no list of time zones

	"loadedmile/approvals/door"
)

const usage = `approvals serve [-addr 127.0.0.1:8997] [-data data] [-config approvals.config.json]
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "approvals:", err)
		os.Exit(1)
	}
}

// Config says where the other parts are.
type Config struct {
	Test     bool   `json:"test"`
	Dispatch string `json:"dispatch_url"`
	User     string `json:"dispatch_user"`
	// Dispatchers is who writes an approval into dispatch, by agency. Dispatch takes
	// it only from a dispatcher of that agency. Left out: "DSP-" and the agency's ID,
	// as the joined program names them.
	Dispatchers map[string]string `json:"dispatchers,omitempty"`
	Coverage    string            `json:"coverage_url"`
	AppSetup    string            `json:"app_setup"` // the joined program's setup.json, for the agencies and their payers
	Days        int               `json:"days_ahead"`
	Every       string            `json:"every"`

	Agencies []Agency `json:"-"`
	every    time.Duration
}

// Agency is what we need of the joined program's setup.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Timezone string `json:"timezone"`
	Billing  struct {
		Name string `json:"name"`
	} `json:"billing"`
	Payers []struct {
		PayerID string `json:"payer_id"`
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		Wants   *bool  `json:"authorization_for_non_emergency"`
	} `json:"payers"`
}

func readConfig(path string) (*Config, error) {
	c := &Config{}
	f, err := os.Open(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && os.Getenv("LM_TEST") != "": // ops says where everybody is
		c = &Config{Test: true, Dispatch: os.Getenv("DISPATCH_URL"), Coverage: os.Getenv("COVERAGE_URL"), AppSetup: os.Getenv("APP_SETUP")}
	case err != nil:
		return nil, err
	default:
		defer f.Close()
		d := json.NewDecoder(f)
		d.DisallowUnknownFields()
		if err := d.Decode(c); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if !c.Test {
		return nil, errors.New(`only test mode exists: set "test": true. A billing expert, a lawyer and a security reviewer have to look at this before real use`)
	}
	c.User, c.Days, c.Every = cmp.Or(c.User, "billing"), cmp.Or(c.Days, 30), cmp.Or(c.Every, "2m")
	if c.Days < 1 || c.Days > 180 {
		return nil, errors.New("days_ahead is 1 to 180")
	}
	if c.every, err = time.ParseDuration(c.Every); err != nil || c.every < 100*time.Millisecond {
		return nil, fmt.Errorf("every %q is not a time such as 2m", c.Every)
	}
	for _, at := range []string{c.Dispatch, c.Coverage} {
		h, _, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimSuffix(at, "/"), "http://"))
		if ip := net.ParseIP(h); at != "" && (!strings.HasPrefix(at, "http://") || err != nil || h != "localhost" && (ip == nil || !ip.IsLoopback())) {
			return nil, fmt.Errorf("%q is not an address on this computer, and patients' facts may not leave it", at)
		}
	}
	return c, nil
}

// lacks says what somebody still has to set.
func (c *Config) lacks() string {
	switch {
	case c.Dispatch == "":
		return "Say where dispatch is: dispatch_url in the config, or DISPATCH_URL."
	case c.Coverage == "":
		return "Say where coverage is: coverage_url in the config, or COVERAGE_URL."
	case c.AppSetup == "":
		return "Name the joined program's setup.json: app_setup in the config, or APP_SETUP."
	}
	return ""
}

func (c *Config) readSetup() error {
	raw, err := os.ReadFile(c.AppSetup)
	if err != nil {
		return err
	}
	var s struct {
		Agencies []Agency `json:"agencies"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return fmt.Errorf("%s: %w", c.AppSetup, err)
	}
	if len(s.Agencies) == 0 {
		return fmt.Errorf("%s names no agency", c.AppSetup)
	}
	c.Agencies = s.Agencies
	return nil
}

func (c *Config) zone(agency string) *time.Location {
	for _, a := range c.Agencies {
		if a.AgencyID == agency && a.Timezone != "" {
			if z, err := time.LoadLocation(a.Timezone); err == nil {
				return z
			}
		}
	}
	z, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.UTC
	}
	return z
}

func (c *Config) name(agency string) string {
	for _, a := range c.Agencies {
		if a.AgencyID == agency {
			return cmp.Or(a.Billing.Name, agency)
		}
	}
	return agency
}

// plan is one payer as far as approvals go.
type plan struct {
	id, closed string
	wants      bool // its contract wants every planned ride approved
}

// payer finds a plan by the name dispatch uses, and says why nothing can be asked
// from here when that is so.
func (c *Config) payer(agency, name string) plan {
	same := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	for _, a := range c.Agencies {
		if a.AgencyID != agency {
			continue
		}
		for _, p := range a.Payers {
			if same(p.Name) != same(name) {
				continue
			}
			x := plan{id: p.PayerID, wants: p.Wants != nil && *p.Wants}
			switch p.Kind {
			case "medicare":
				x.wants, x.closed = false, "Medicare takes these through its program for repeating rides. That is the series part"
			case "texas_medicaid", "other_medicaid":
				x.closed = "Medicaid takes this from the hospital or nursing home, on its own form"
			}
			return x
		}
	}
	return plan{closed: fmt.Sprintf("a plan called %q in the setup, so that it is known how to ask it", name)}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if args[0] != "serve" {
		fmt.Print(usage)
		return fmt.Errorf("there is no command %q", args[0])
	}
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr, data, config := f.String("addr", cmp.Or(os.Getenv("ADDR"), "127.0.0.1:8997"), "the page and the JSON interface; this computer only"), f.String("data", cmp.Or(os.Getenv("DATA_DIR"), "data"), "where the questions are kept"), f.String("config", "", "where the other parts are")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("the address must be on this computer, such as 127.0.0.1:8997, not %q", *addr)
	}
	c, err := readConfig(cmp.Or(*config, filepath.Join(*data, "approvals.config.json")))
	if err != nil {
		return err
	}
	d := &Desk{conf: c, parts: newParts(c), now: time.Now, quiet: os.Getenv("LM_TRIAL") != ""}
	if at := os.Getenv("APPROVALS_CLOCK_FILE"); at != "" && os.Getenv("LM_TEST") != "" { // tests move the time
		d.now = func() time.Time {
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
	if d.book, err = openBook(*data); err != nil {
		return err
	}
	lacks := c.lacks()
	if lacks == "" {
		if err := c.readSetup(); err != nil {
			lacks = "The joined program's setup.json cannot be read yet: " + err.Error()
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for lacks == "" {
			if err := d.look(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("not everything worked; trying again", "why", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(c.every):
			}
		}
	}()
	s := &http.Server{Addr: *addr, Handler: d.site(door.FromEnv("approvals", "LM_APPROVALS_KEY"), lacks), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		end, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		s.Shutdown(end) //nolint:errcheck // the program is ending
	}()
	slog.Info("approvals is ready", "address", "http://"+*addr, "waits_for", lacks)
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}
