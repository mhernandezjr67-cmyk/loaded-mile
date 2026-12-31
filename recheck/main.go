// Command recheck asks again about the insurance of patients with rides booked
// ahead, so that a plan that changed is found before the ride. See README.md.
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
	_ "time/tzdata"

	"loadedmile/recheck/door"
)

// Config says where the other parts are.
type Config struct {
	Test     bool   `json:"test"`
	Dispatch string `json:"dispatch_url"`
	User     string `json:"dispatch_user"`
	Coverage string `json:"coverage_url"`
	AppSetup string `json:"app_setup"`
	Days     int    `json:"days_ahead"`
	Every    string `json:"every"`

	Agencies []Agency `json:"-"`
	every    time.Duration
}

// Agency is what we read of the joined program's setup.json.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Timezone string `json:"timezone"`
	Payers   []struct {
		PayerID string `json:"payer_id"`
		Name    string `json:"name"`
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
	c.User, c.Days, c.Every = cmp.Or(c.User, "billing"), cmp.Or(c.Days, 10), cmp.Or(c.Every, "10m")
	if c.Days < 1 || c.Days > 60 {
		return nil, errors.New("days_ahead is 1 to 60")
	}
	if c.every, err = time.ParseDuration(c.Every); err != nil || c.every < 100*time.Millisecond {
		return nil, fmt.Errorf("every %q is not a time such as 10m", c.Every)
	}
	for _, at := range []string{c.Dispatch, c.Coverage} {
		h, _, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimSuffix(at, "/"), "http://"))
		if at != "" && (!strings.HasPrefix(at, "http://") || err != nil || !here(h)) {
			return nil, fmt.Errorf("%q is not an address on this computer, and patients' facts may not leave it", at)
		}
	}
	return c, nil
}

func here(host string) bool {
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return host == "localhost" || ip != nil && ip.IsLoopback()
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

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "recheck:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "serve" {
		return errors.New("usage: recheck serve [-addr 127.0.0.1:8995] [-config recheck.json] [-data folder]")
	}
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := f.String("addr", "127.0.0.1:8995", "address on this computer")
	config := f.String("config", "", "the settings file")
	data := f.String("data", os.Getenv("DATA_DIR"), "a private folder for the answers")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if h, _, err := net.SplitHostPort(*addr); err != nil || !here(h) {
		return fmt.Errorf("the address must be on this computer, such as 127.0.0.1:8995, not %q", *addr)
	}
	if *data == "" {
		return errors.New("serve needs -data or DATA_DIR")
	}
	c, err := readConfig(cmp.Or(*config, filepath.Join(*data, "recheck.config.json")))
	if err != nil {
		return err
	}
	lacks := c.lacks()
	if lacks == "" {
		if err := c.readSetup(); err != nil {
			lacks = "The joined program's setup.json cannot be read yet: " + err.Error()
		}
	}
	d, err := openDesk(c, newParts(c), *data, time.Now)
	if err != nil {
		return err
	}
	if os.Getenv("LM_TRIAL") != "" { // a trial on a copy of the data asks nobody
		lacks = cmp.Or(lacks, "This is a trial on a copy, so nobody is asked.")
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
	s := &http.Server{Addr: *addr, Handler: d.site(door.FromEnv("recheck", "LM_RECHECK_KEY"), lacks), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
	go func() {
		<-ctx.Done()
		end, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		s.Shutdown(end) //nolint:errcheck // the program is ending
	}()
	slog.Info("recheck is ready", "address", "http://"+*addr, "waits_for", lacks)
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}
