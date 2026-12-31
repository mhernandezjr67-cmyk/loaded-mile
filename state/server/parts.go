package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"loadedmile/state/site"
)

// Charting reads finished charts through the charting part's own addresses, with its
// billing sign-in.
type Charting struct {
	URL, UserID, PIN string
	Device           string // what charting calls this computer
	HTTP             *http.Client

	mu    sync.Mutex
	token string
	known []ChartAgency
	fails int // sign-ins refused in a row
	after time.Time
	why   error
}

// ChartAgency is an agency as charting's own settings describe it.
type ChartAgency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	State    string `json:"state"` // like TX
	StateID  string `json:"nemsis_state_id"`
	Number   string `json:"nemsis_agency_number"`
	Units    []struct {
		CallSign string `json:"call_sign"`
		Number   string `json:"vehicle_number"`
	} `json:"units"`
	Crew []struct {
		UserID  string `json:"user_id"`
		First   string `json:"first_name"`
		Last    string `json:"last_name"`
		Level   string `json:"level"`
		StateID string `json:"state_id"`
	} `json:"crew"`
}

// Agencies lists the agencies this sign-in may read.
func (c *Charting) Agencies(ctx context.Context) ([]ChartAgency, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == "" {
		if err := c.signIn(ctx); err != nil {
			return nil, err
		}
	}
	return c.known, nil
}

// signIn waits longer after each refusal, because charting locks out a guesser.
func (c *Charting) signIn(ctx context.Context) error {
	if c.PIN == "" {
		return errors.New("charting: its billing sign-in's PIN is not set (CHARTING_PIN)")
	}
	if time.Now().Before(c.after) {
		return c.why
	}
	err := c.tryIn(ctx)
	var e *partError
	if errors.As(err, &e) && e.status >= 400 && e.status < 500 {
		c.fails++
		c.after, c.why = time.Now().Add(min(time.Hour, time.Minute<<min(c.fails-1, 6))), err
	} else if err == nil {
		c.fails = 0
	}
	return err
}

func (c *Charting) tryIn(ctx context.Context) error {
	b, err := fetch(ctx, c.HTTP, "POST", trimURL(c.URL)+"/api/v1/sign-in", nil, map[string]string{"user_id": c.UserID, "pin": c.PIN, "device_id": cmp.Or(c.Device, "state-reporting")})
	if err != nil {
		return fmt.Errorf("signing in to charting: %w", err)
	}
	var in struct {
		Token    string
		Agencies []ChartAgency
	}
	if err := json.Unmarshal(b, &in); err != nil || in.Token == "" {
		return errors.New("signing in to charting: it gave no token")
	}
	c.token, c.known = in.Token, in.Agencies
	return nil
}

// ChartRow is one finished chart in charting's list.
type ChartRow struct {
	TripID      string   `json:"trip_id"`
	ServiceDate string   `json:"service_date"`
	Status      string   `json:"status"`
	RunNumber   string   `json:"run_number"`
	LastSeq     int64    `json:"last_seq"`
	NeedsReview []string `json:"needs_review"`
}

type partError struct {
	status int
	words  string
}

func (e *partError) Error() string { return e.words }

func fetch(ctx context.Context, h *http.Client, method, address string, head map[string]string, in any) ([]byte, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range head {
		r.Header.Set(k, v)
	}
	if h == nil {
		h = http.DefaultClient
	}
	res, err := h.Do(r)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		var e struct {
			Error   json.RawMessage `json:"error"`
			Message string          `json:"message"`
		}
		json.Unmarshal(b, &e) //nolint:errcheck // without words, the number is said
		words := e.Message
		if words == "" {
			json.Unmarshal(e.Error, &words) //nolint:errcheck // same
		}
		if words == "" {
			words = fmt.Sprintf("it answered with status %d", res.StatusCode)
		}
		return nil, &partError{res.StatusCode, words}
	}
	if method == "GET" && bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) {
		b = site.Clean(b)
	}
	return b, nil
}

func (c *Charting) get(ctx context.Context, path string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for try := 0; ; try++ {
		if c.token == "" {
			if err := c.signIn(ctx); err != nil {
				return nil, err
			}
		}
		b, err := fetch(ctx, c.HTTP, "GET", trimURL(c.URL)+path, map[string]string{"Authorization": "Bearer " + c.token}, nil)
		var e *partError
		if errors.As(err, &e) && e.status == 401 && try == 0 {
			c.token = ""
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("charting: %w", err)
		}
		return b, nil
	}
}

// After lists finished charts that are new or changed since a point.
func (c *Charting) After(ctx context.Context, agency string, seq int64) ([]ChartRow, error) {
	b, err := c.get(ctx, fmt.Sprintf("/api/v1/agencies/%s/trips?status=finished&after_seq=%d", url.PathEscape(agency), seq))
	if err != nil {
		return nil, err
	}
	var out struct{ Trips []ChartRow }
	err = json.Unmarshal(b, &out)
	return out.Trips, err
}

// File gives one chart as a NEMSIS file.
func (c *Charting) File(ctx context.Context, agency, trip string) ([]byte, error) {
	return c.get(ctx, "/api/v1/agencies/"+url.PathEscape(agency)+"/trips/"+url.PathEscape(trip)+"/nemsis")
}

// Dispatch reads the trip board, to fill in vehicles and people and to find runs that
// have no finished chart.
type Dispatch struct {
	URL, Key string // Key is LM_DISPATCH_KEY when dispatch is behind the shared sign-in
	HTTP     *http.Client
}

func (d *Dispatch) get(ctx context.Context, path string, out any) error {
	r, err := http.NewRequest("GET", d.URL, nil)
	if err != nil {
		return err
	}
	r.SetBasicAuth("state", d.Key)
	head := map[string]string{"X-User-Id": "state-reporting"}
	if d.Key != "" {
		head["Authorization"] = r.Header.Get("Authorization")
	}
	b, err := fetch(ctx, d.HTTP, "GET", trimURL(d.URL)+path, head, nil)
	if err != nil {
		return fmt.Errorf("dispatch: %w", err)
	}
	return json.Unmarshal(b, out)
}

// Agencies lists the agencies dispatch runs.
func (d *Dispatch) Agencies(ctx context.Context) ([]ChartAgency, error) {
	var out struct{ Agencies []ChartAgency }
	err := d.get(ctx, "/api/agencies", &out)
	return out.Agencies, err
}

// Choice is a person, vehicle or place in dispatch.
type Choice struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Kind string   `json:"kind"`
	Lat  *float64 `json:"lat"`
	Lon  *float64 `json:"lon"`
}

// Setup gives an agency's people, vehicles and places.
func (d *Dispatch) Setup(ctx context.Context, agency string) (out struct {
	Agency   struct{ Name, Timezone string }
	Staff    []Choice
	Vehicles []Choice
	Places   []Choice
}, err error) {
	err = d.get(ctx, "/api/agencies/"+url.PathEscape(agency)+"/setup?patients=no", &out)
	return out, err
}

// Run is one trip that a crew went out on.
type Run struct {
	TripID      string     `json:"trip_id"`
	ServiceDate string     `json:"service_date"`
	Status      string     `json:"status"`
	EnrouteAt   *time.Time `json:"enroute_at"`
	VehicleName *string    `json:"vehicle_name"`
}

// Runs lists the trips of a span of days that a crew went out on, finished or not.
func (d *Dispatch) Runs(ctx context.Context, agency, from, to string) ([]Run, error) {
	var out struct{ Trips []Run }
	if err := d.get(ctx, "/api/agencies/"+url.PathEscape(agency)+"/billing?from="+from+"&to="+to, &out); err != nil {
		return nil, err
	}
	went := []Run{}
	for _, t := range out.Trips {
		if t.EnrouteAt != nil && (t.Status == "completed" || t.Status == "cancelled") {
			went = append(went, t)
		}
	}
	return went, nil
}

func trimURL(s string) string { return strings.TrimRight(s, "/") }
