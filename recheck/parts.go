package main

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
	"os"
	"strings"
	"time"
)

// parts is the way to dispatch and coverage.
type parts struct {
	dispatch, user, coverage string
	names                    map[string]string // payer_id to name, from the setup
	web                      *http.Client
}

func newParts(c *Config) *parts {
	p := &parts{dispatch: strings.TrimSuffix(c.Dispatch, "/"), user: c.User, coverage: strings.TrimSuffix(c.Coverage, "/"), names: map[string]string{},
		web: &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, a := range c.Agencies {
		for _, x := range a.Payers {
			p.names[x.PayerID] = x.Name
		}
	}
	return p
}

func (p *parts) name(id string) string { return cmp.Or(p.names[id], id) }

// refusal is an answer of another part that is not a yes.
type refusal struct {
	Status int
	Words  string
}

func (r *refusal) Error() string { return r.Words }

func (p *parts) call(ctx context.Context, method, base, path, env string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if base == p.dispatch {
		req.Header.Set("X-User-Id", p.user)
	}
	if k := os.Getenv(env); k != "" { // behind the shared sign-in programs need the other part's key
		req.SetBasicAuth("recheck", k)
	}
	resp, err := p.web.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // an address can hold a patient's name
		}
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var x struct { // both parts say it, each in its own way
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(raw, &x) //nolint:errcheck // then only the number is shown
		return &refusal{resp.StatusCode, strings.TrimSpace(fmt.Sprintf("%s (%d)", x.Message+x.Error.Message, resp.StatusCode))}
	}
	return json.Unmarshal(raw, out)
}

func (p *parts) planned(ctx context.Context, agency, from, to string) ([]Trip, error) {
	var feed struct {
		Trips []Trip `json:"trips"`
	}
	if err := p.call(ctx, "GET", p.dispatch, fmt.Sprintf("/api/agencies/%s/billing?from=%s&to=%s", url.PathEscape(agency), from, to), "LM_DISPATCH_KEY", nil, &feed); err != nil {
		return nil, fmt.Errorf("dispatch: %w", err)
	}
	return feed.Trips, nil
}

// birth asks dispatch for a patient's birth date. The search goes by name; only
// the same patient_id counts.
func (p *parts) birth(ctx context.Context, agency, patient, name string) (string, error) {
	var got struct {
		Patients []struct {
			ID    string `json:"id"`
			Birth string `json:"kind"`
		} `json:"patients"`
	}
	if name == "" {
		return "", nil
	}
	if err := p.call(ctx, "GET", p.dispatch, "/api/agencies/"+url.PathEscape(agency)+"/patients?q="+url.QueryEscape(name), "LM_DISPATCH_KEY", nil, &got); err != nil {
		return "", fmt.Errorf("dispatch: %w", err)
	}
	for _, x := range got.Patients {
		if x.ID == patient {
			return x.Birth, nil
		}
	}
	return "", nil
}

func (p *parts) insurance(ctx context.Context, g *group, name [2]string, birth string) (*answer, error) {
	a := &answer{}
	in := map[string]string{"agency_id": g.agency, "trip_id": g.rides[0], "last_name": name[0], "first_name": name[1], "birth_date": birth, "sex": "",
		"service_date": g.from, "payer_name": g.booked.PayerName, "member_id": g.booked.MemberID}
	if err := p.call(ctx, "POST", p.coverage, "/v1/checks", "LM_COVERAGE_KEY", in, a); err != nil {
		return nil, fmt.Errorf("coverage: %w", err)
	}
	return a, nil
}
