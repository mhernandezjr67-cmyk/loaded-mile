package world

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/accidents/internal/desk"
	"loadedmile/accidents/internal/pass"
)

// Rough is how the proof treats the program.
type Rough struct {
	Exe, DSN, Dir string
	Demo          bool          // fills a database to look at, without an audit
	KillEvery     time.Duration // on average; 0 never kills it
	Say           func(string, ...any)
}

// people are who works at the made-up billing office.
var people = map[string]string{"u1": "Morgan Sample", "u2": "Robin Sample", "u3": "Billie Sample"}

type driver struct {
	r       Rough
	addr    string
	keys    map[string]string
	sign    ed25519.PrivateKey
	clock   atomic.Int64
	mu      sync.Mutex
	proc    *exec.Cmd
	stop    bool
	kills   atomic.Int64
	retries atomic.Int64
}

func (d *driver) now() time.Time { return time.Unix(0, d.clock.Load()) }

func (d *driver) setClock(day string, hour int) error {
	loc, _ := time.LoadLocation("America/Chicago")
	t, _ := time.ParseInLocation(time.DateOnly, day, loc)
	t = time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, loc) // the hour on the wall, also on the days the clocks change
	if t.Before(d.now()) {
		return nil
	}
	d.clock.Store(t.UnixNano())
	tmp := filepath.Join(d.r.Dir, "clock.new")
	if err := os.WriteFile(tmp, []byte(t.UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(d.r.Dir, "clock"))
}

func (d *driver) start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stop {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(d.r.Dir, "program.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // the child has its own copy
	c := exec.Command(d.r.Exe, "serve", "-addr", d.addr, "-every", "100ms", "-clock-file", filepath.Join(d.r.Dir, "clock"))
	c.Env = append(os.Environ(), "DATABASE_URL="+d.r.DSN, "LM_TEST=1", "LM_ACCESS_KEYS="+filepath.Join(d.r.Dir, "keys.txt"))
	c.Stdout, c.Stderr = f, f
	if err := c.Start(); err != nil {
		return err
	}
	d.proc = c
	return nil
}

func (d *driver) kill() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.proc != nil {
		d.proc.Process.Kill() //nolint:errcheck // it may be gone already
		d.proc.Wait()         //nolint:errcheck // killed on purpose
		d.proc = nil
	}
}

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// ask repeats a request until the program answers, across its deaths.
func (d *driver) ask(ctx context.Context, make func() *http.Request) (int, []byte, error) {
	for try := 0; ; try++ {
		if try > 0 {
			d.retries.Add(1)
			select {
			case <-ctx.Done():
				return 0, nil, ctx.Err()
			case <-time.After(60 * time.Millisecond):
			}
		}
		if try > 1500 {
			return 0, nil, errors.New("the program stopped answering")
		}
		resp, err := client.Do(make().WithContext(ctx))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close() //nolint:errcheck // read already
		if err != nil || resp.StatusCode == 503 {
			continue
		}
		return resp.StatusCode, b, nil
	}
}

func (d *driver) deliver(ctx context.Context, f desk.Feed) error {
	b, _ := json.Marshal(f)
	code, out, err := d.ask(ctx, func() *http.Request {
		r, _ := http.NewRequest("POST", "http://"+d.addr+"/v1/feed", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+d.keys[f.AgencyID])
		return r
	})
	if err == nil && code != 200 {
		err = fmt.Errorf("message %s: status %d: %s", f.MessageID, code, out)
	}
	return err
}

// post sends a form as a person, with a pass signed the way the sign-in signs it.
// fine lists answers that mean an earlier try, before a crash, did the work.
func (d *driver) post(ctx context.Context, who, path string, form url.Values, fine ...string) error {
	code, body, err := d.ask(ctx, func() *http.Request {
		r, _ := http.NewRequest("POST", "http://"+d.addr+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "accidents", UserID: who, Name: people[who], May: map[string][]string{"*": {"bills.look", "bills.work", "people.manage"}},
			Method: "POST", Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", d.sign))
		return r
	})
	if err != nil || code == 303 {
		return err
	}
	for _, f := range fine {
		if bytes.Contains(body, []byte(f)) {
			return nil
		}
	}
	return fmt.Errorf("%s %v: status %d: %.1200s", path, form, code, body)
}
