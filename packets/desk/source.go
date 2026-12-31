package desk

import (
	"bytes"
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

	"loadedmile/packets/record"
)

// Printable are the papers this program prints itself.
var Printable = []string{"run_report", "signature", "mileage_record", "dispatch_record"}

// ErrLater means a part did not answer. It never means that a paper does not exist.
var ErrLater = errors.New("try later")

var client = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// source reads charts and calls from the other parts.
type source struct {
	set *Setup

	mu    sync.Mutex
	token string
	names map[string]record.Agency // units and crew, from charting's sign-in
}

func fetch(ctx context.Context, method, u, token string, in any) ([]byte, int, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key, ok := strings.CutPrefix(token, "program:"); ok && key != "" {
		req.SetBasicAuth("packets", key)
	} else if token != "" && !ok {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %s", ErrLater, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %s", ErrLater, err)
	}
	if resp.StatusCode >= 500 || resp.StatusCode == 429 {
		return nil, resp.StatusCode, fmt.Errorf("%w: it answered %d", ErrLater, resp.StatusCode)
	}
	return raw, resp.StatusCode, nil
}

func (s *source) signIn(ctx context.Context) error {
	raw, code, err := fetch(ctx, "POST", s.set.Charting+"/api/v1/sign-in", "", map[string]string{"user_id": s.set.User, "pin": s.set.PIN, "device_id": "packets-part"})
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("%w: charting refused the sign-in (%d)", ErrLater, code)
	}
	var out struct {
		Token    string          `json:"token"`
		Agencies []record.Agency `json:"agencies"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" {
		return fmt.Errorf("%w: charting's sign-in answer cannot be read", ErrLater)
	}
	s.token, s.names = out.Token, map[string]record.Agency{}
	for _, a := range out.Agencies {
		s.names[a.AgencyID] = a
	}
	return nil
}

// chart reads one chart. Nil without an error means there is none.
func (s *source) chart(ctx context.Context, a *Agency, trip string) (*record.Chart, *record.Agency, error) {
	if s.set.Charting == "" {
		return nil, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for try := 0; ; try++ {
		if s.token == "" {
			if err := s.signIn(ctx); err != nil {
				return nil, nil, err
			}
		}
		raw, code, err := fetch(ctx, "GET", s.set.Charting+"/api/v1/agencies/"+url.PathEscape(a.ChartingID)+"/trips/"+url.PathEscape(trip), s.token, nil)
		switch {
		case err != nil:
			return nil, nil, err
		case code == 401 && try == 0:
			s.token = ""
			continue
		case code == 404:
			return nil, nil, nil
		case code != 200:
			return nil, nil, fmt.Errorf("%w: charting answered %d", ErrLater, code)
		}
		c, err := record.ReadChart(raw)
		if err != nil {
			return nil, nil, err
		}
		if c.TripID != trip || c.AgencyID != a.ChartingID {
			return nil, nil, fmt.Errorf("charting gave the chart of another trip (%s)", c.TripID)
		}
		who := a.Agency
		who.Units, who.Crew = s.names[a.ChartingID].Units, s.names[a.ChartingID].Crew
		return c, &who, nil
	}
}

func (s *source) call(ctx context.Context, a *Agency, trip string) (*record.Call, error) {
	if s.set.Dispatch == "" {
		return nil, nil
	}
	raw, code, err := fetch(ctx, "GET", s.set.Dispatch+"/api/agencies/"+url.PathEscape(a.DispatchID)+"/trips/"+url.PathEscape(trip), "program:"+s.set.DispatchKey, nil)
	switch {
	case err != nil:
		return nil, err
	case code == 404:
		return nil, nil
	case code != 200:
		return nil, fmt.Errorf("%w: dispatch answered %d", ErrLater, code)
	}
	c, err := record.ReadCall(raw)
	if err != nil {
		return nil, err
	}
	if c.Trip.TripID != trip || c.Trip.AgencyID != a.DispatchID {
		return nil, fmt.Errorf("dispatch gave the record of another trip (%s)", c.Trip.TripID)
	}
	return c, nil
}

// print makes one of the Printable papers. A nil paper comes with the reason in words.
func (s *source) print(ctx context.Context, a *Agency, trip, kind string) (p *record.Printed, why string, err error) {
	if kind == "dispatch_record" {
		c, err := s.call(ctx, a, trip)
		if err != nil {
			return nil, "", err
		}
		if c == nil {
			return nil, "dispatch has no record of trip " + trip, nil
		}
		if h := c.Hold(); h != "" {
			return nil, h, nil
		}
		p, err = record.DispatchRecord(&a.Agency, c, a.zone)
		return p, "", err
	}
	c, who, err := s.chart(ctx, a, trip)
	if err != nil {
		return nil, "", err
	}
	if c == nil {
		return nil, "there is no chart for trip " + trip, nil
	}
	if h := c.Hold(); h != "" {
		return nil, h, nil
	}
	switch kind {
	case "run_report":
		p, err = record.RunReport(who, c)
	case "signature":
		if len(c.Items("signatures")) == 0 {
			return nil, "nobody signed on the chart", nil
		}
		p, err = record.SignatureForm(who, c)
	case "mileage_record":
		p, err = record.MileageRecord(who, c)
	default:
		return nil, strings.ReplaceAll(kind, "_", " ") + " cannot be printed here", nil
	}
	return p, "", err
}
