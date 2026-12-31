package join

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/app/parts"
	"loadedmile/claims/flow"
	"loadedmile/claims/oa"
	core "loadedmile/core/bridge"
	patients "loadedmile/patients/bridge"
)

// Clearing is an open connection to the clearinghouse.
type Clearing interface {
	flow.Mailbox
	Close() error
}

// Link is one of the parts' own pages.
type Link struct{ Name, At string }

// Options are the settings of one running program.
type Options struct {
	DSN, Data   string // the database, and a folder for the chart database, keys and rulebook changes
	SetupFile   string
	Clock       parts.Clock
	Stepped     bool          // a test moves the clock by hand
	FileEvery   time.Duration // the shortest time between two claim files of one agency
	Rest        time.Duration // the pause when there is nothing to do
	Workers     int           // trips core has in hand at once
	BriefDays   int
	Chaos       float64
	Tune        core.Tune
	Outside     string // the pretend outside world: eligibility, bank and mail
	PaperURL    string // the paperpay part, which writes payment files from notices on paper
	CoverageURL string // the coverage part itself, which takes rulings; empty: the same address as Outside
	Clearing    *oa.Config
	MailDir     string
	MailTrips   string // file with our trips, which the mailroom part ties papers to
	Lists       string // folder with the monthly exclusion lists
	ChartWeb    string
	PatientSite string // address printed on statements
	DispatchURL string // a dispatch part that runs elsewhere on this machine
	ChartURL    string
	ChartUser   string
	ChartPIN    string
}

// App is the joined program.
type App struct {
	Options
	DB       *pgxpool.Pool
	Setup    *parts.Setup
	Core     *parts.Core
	Patients *parts.Patients
	Bookings parts.Bookings
	Charts   parts.Charts
	Mail     parts.Mail
	Cover    parts.Eligibility
	Bank     parts.Bank
	Notices  parts.Notices // payment notices on paper, typed in by a person; nil when nobody does
	Post     parts.Post
	Rules    parts.Rules
	Guard    parts.Guard

	// RepeatsRefused says the clearinghouse turns away a file number it has seen.
	// The pretend one does. Nobody has confirmed it for a real one.
	RepeatsRefused bool

	DispatchSite, ChartSite http.Handler
	Links                   []Link // the parts' own pages, for the front page

	dsn         string
	houseKeys   map[string]string
	house       *http.Server
	users       sync.Map
	nudged      sync.Map // when core last heard late answers, by agency
	noticed     sync.Map // when paperpay was last asked for new files, by agency
	told        sync.Map // when core last heard one claim's answer again
	failing     sync.Map // trips that fail, and how often in a row
	lastLetters time.Time
	lastList    time.Time // when the mailroom last got our trips, and what was in the list
	listSum     string
	closers     []func()
}

func (a *App) agency(id string) *parts.Agency {
	for i := range a.Setup.Agencies {
		if a.Setup.Agencies[i].AgencyID == id {
			return &a.Setup.Agencies[i]
		}
	}
	return nil
}

// Dial opens the clearinghouse connection.
func (a *App) Dial() (Clearing, error) {
	if a.Clearing == nil {
		return nil, parts.ErrNotConnected
	}
	return oa.Open(*a.Clearing)
}

// Open builds every table, starts every part that runs inside, and connects them.
func Open(ctx context.Context, o Options) (a *App, err error) {
	a = &App{Options: o, dsn: o.DSN, houseKeys: map[string]string{}, RepeatsRefused: true}
	defer func() {
		if err != nil {
			a.Close()
			a = nil
		}
	}()
	for _, u := range []string{o.Outside, o.CoverageURL, o.PaperURL, o.DispatchURL, o.ChartURL} {
		if err = parts.OnThisMachine(u); err != nil {
			return
		}
	}
	if a.Setup, err = parts.ReadSetup(o.SetupFile); err != nil {
		return
	}
	for _, d := range a.Setup.Doubts() {
		slog.Warn("the setup leaves something open", "what", d)
	}
	if err = os.MkdirAll(o.Data, 0o700); err != nil {
		return
	}
	if err = Migrate(ctx, o.DSN); err != nil {
		return a, fmt.Errorf("our own tables: %w", err)
	}
	if a.DB, err = openPool(ctx, o.DSN, 16); err != nil {
		return
	}
	a.closers = append(a.closers, a.DB.Close)

	// Core and patient billing.
	cs, err := core.Open(ctx, o.DSN, o.Clock.Now, o.Tune)
	if err != nil {
		return a, fmt.Errorf("core: %w", err)
	}
	a.closers = append(a.closers, cs.Close)
	ps, err := patients.Open(ctx, o.DSN, o.PatientSite, o.Clock.Now)
	if err != nil {
		return a, fmt.Errorf("patients: %w", err)
	}
	a.closers = append(a.closers, ps.Close)
	a.Core = &parts.Core{Remote: parts.Remote{Handler: cs.Handler()}, Service: cs, Keys: map[string]string{}}
	a.Patients = &parts.Patients{Remote: parts.Remote{Handler: ps.Handler()}, Service: ps, Keys: map[string]string{}}
	for i := range a.Setup.Agencies {
		g := &a.Setup.Agencies[i]
		b := &g.Billing
		if err = cs.AddAgency(ctx, core.Agency{ID: g.AgencyID, Name: b.Name, NPI: b.NPI, Timezone: g.Timezone, Prices: b.PricesCents, ALS: b.ALSProcedures}); err != nil {
			return
		}
		if err = ps.AddAgency(ctx, patients.Agency{ID: g.AgencyID, Name: b.Name, Phone: g.Phone, Timezone: g.Timezone,
			Address: b.Address.Street + "\n" + b.Address.City + ", " + b.Address.State + " " + b.Address.Zip}); err != nil {
			return
		}
		if err = a.In(ctx, g.AgencyID, func(t *Tx) error {
			return joinErr(t.route("agency", g.AgencyID), t.route("npi", b.NPI))
		}); err != nil {
			return
		}
		a.houseKeys[g.AgencyID] = newID("house")
	}
	if err = a.keys(ctx); err != nil {
		return
	}

	// Core reaches its outside services over an address only this machine has.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return
	}
	a.house = &http.Server{Handler: a.House(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := a.house.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("the house stopped", "error", err)
		}
	}()
	a.closers = append(a.closers, func() { a.house.Close() })
	at := "http://" + ln.Addr().String()
	if err = cs.Connect(at, at, a.houseKeys); err != nil {
		return
	}

	// Where trips come from.
	if o.DispatchURL != "" {
		a.Bookings = &parts.Dispatch{Remote: parts.Remote{URL: o.DispatchURL, Key: os.Getenv("LM_DISPATCH_KEY")}, User: "billing"}
	} else {
		ds, h, e := parts.HostDispatch(ctx, o.DSN, o.Clock)
		if err = e; err != nil {
			return
		}
		a.closers = append(a.closers, ds.DB.Close)
		if err = parts.SeedDispatch(ctx, ds, a.Setup, o.Clock.Now()); err != nil {
			return
		}
		a.DispatchSite = h
		a.Bookings = &parts.Dispatch{Remote: parts.Remote{Handler: h}, User: "billing"}
	}
	if o.ChartURL != "" {
		a.Charts = parts.NewCharting(nil, o.ChartURL, o.ChartUser, o.ChartPIN)
	} else {
		set, e := parts.ChartSetup(a.Setup)
		if err = e; err != nil {
			return
		}
		store, h, e := parts.HostCharting(filepath.Join(o.Data, "charting"), o.ChartWeb, set, o.Clock)
		if err = e; err != nil {
			return
		}
		a.closers = append(a.closers, func() { store.Close() }) //nolint:errcheck // nothing is unsaved
		a.ChartSite = h
		a.Charts = parts.NewCharting(h, "", "", "")
	}
	if o.MailDir != "" {
		a.Mail = &parts.MailFolder{Dir: o.MailDir}
	}
	out := &parts.Outside{Remote: parts.Remote{URL: o.Outside}, Coverage: parts.Remote{URL: o.CoverageURL, Key: os.Getenv("LM_COVERAGE_KEY")}}
	a.Cover, a.Bank, a.Post = out, out, out
	if o.PaperURL != "" {
		a.Notices = &parts.PaperPay{Remote: parts.Remote{URL: o.PaperURL, Key: os.Getenv("LM_PAPERPAY_KEY")}}
	}
	if a.Guard, err = parts.OpenCompliance(filepath.Join(o.Data, "compliance"), o.Lists, a.Setup); err != nil {
		return
	}
	a.closers = append(a.closers, func() { a.Guard.Close() }) //nolint:errcheck // each entry is on disk already
	if a.Rules, err = parts.OpenRulebook(filepath.Join(o.Data, "rulebook")); err != nil {
		return a, fmt.Errorf("rulebook: %w", err)
	}
	return a, nil
}

// keys makes the machine keys for core and patient billing once and keeps them in
// a file only this program can read.
func (a *App) keys(ctx context.Context) error {
	path := filepath.Join(a.Data, "keys.json")
	saved := map[string]map[string]string{}
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &saved); err != nil {
			return err
		}
	}
	fresh := false
	for _, g := range a.Setup.Agencies {
		k := saved[g.AgencyID]
		if k == nil {
			c, err := a.Core.AddKey(ctx, g.AgencyID, "joined program")
			if err != nil {
				return err
			}
			p, err := a.Patients.AddKey(ctx, g.AgencyID, "joined program")
			if err != nil {
				return err
			}
			k, fresh = map[string]string{"core": c, "patients": p}, true
			saved[g.AgencyID] = k
		}
		a.Core.Keys[g.AgencyID], a.Patients.Keys[g.AgencyID] = k["core"], k["patients"]
	}
	if !fresh {
		return nil
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, mustJSON(saved), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Close lets everything go.
func (a *App) Close() {
	for i := len(a.closers) - 1; i >= 0; i-- {
		a.closers[i]()
	}
	a.closers = nil
}

// WorthWaiting says whether the database was merely away, so that starting
// again a little later could help.
func WorthWaiting(err error) bool {
	var no *pgconn.PgError
	if errors.As(err, &no) {
		return strings.HasPrefix(no.Code, "08") || strings.HasPrefix(no.Code, "57P") || no.Code == "53300"
	}
	var c *pgconn.ConnectError
	return errors.As(err, &c) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}
