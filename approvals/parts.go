package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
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
	dispatchers              map[string]string
	web                      *http.Client
}

func newParts(c *Config) *parts {
	return &parts{dispatch: strings.TrimSuffix(c.Dispatch, "/"), user: c.User, dispatchers: c.Dispatchers, coverage: strings.TrimSuffix(c.Coverage, "/"),
		web: &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// refusal is an answer of another part that is not a yes.
type refusal struct {
	Status int
	Words  string
}

func (r *refusal) Error() string { return r.Words }

func (p *parts) call(ctx context.Context, method, at string, head map[string]string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, at, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	// Behind the shared sign-in the other parts let in only programs with their key.
	for part, env := range map[string]string{p.dispatch: "LM_DISPATCH_KEY", p.coverage: "LM_COVERAGE_KEY"} {
		if key := os.Getenv(env); key != "" && strings.HasPrefix(at, part+"/") {
			req.SetBasicAuth("approvals", key)
		}
	}
	resp, err := p.web.Do(req)
	if err != nil {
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
		json.Unmarshal(raw, &x) //nolint:errcheck // then the bare answer is shown
		words := x.Message + x.Error.Message
		if words == "" {
			words = strings.ToValidUTF8(string(raw[:min(200, len(raw))]), "")
		}
		return &refusal{resp.StatusCode, fmt.Sprintf("%s (%d)", strings.TrimSpace(words), resp.StatusCode)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (p *parts) planned(ctx context.Context, agency, from, to string) ([]Trip, error) {
	var feed struct {
		Trips []Trip `json:"trips"`
	}
	err := p.call(ctx, "GET", fmt.Sprintf("%s/api/agencies/%s/billing?from=%s&to=%s", p.dispatch, url.PathEscape(agency), from, to), map[string]string{"X-User-Id": p.user}, nil, &feed)
	if err != nil {
		return nil, fmt.Errorf("dispatch: %w", err)
	}
	return feed.Trips, nil
}

// record writes an approval into dispatch. Dispatch ties it to the rides itself.
func (p *parts) record(ctx context.Context, a *Ask) error {
	return p.call(ctx, "POST", p.dispatch+"/api/agencies/"+url.PathEscape(a.AgencyID)+"/authorizations", map[string]string{"X-User-Id": cmp.Or(p.dispatchers[a.AgencyID], "DSP-"+a.AgencyID)},
		map[string]any{"patient_id": a.Series.PatientID, "payer_id": a.PayerID, "auth_number": a.Number, "start_date": a.ValidFrom, "end_date": a.ValidTo, "trips_allowed": len(a.Series.Trips)}, nil)
}

type result struct {
	Status    string `json:"status"`
	Why       string `json:"why"`
	Number    string `json:"number"`
	PayerRef  string `json:"payer_file"`
	ValidFrom string `json:"valid_from"`
	ValidTo   string `json:"valid_to"`
	Looked    string `json:"looked"`
}

// stands asks the plan, through coverage, where a request stands.
func (p *parts) stands(ctx context.Context, id string) (*result, error) {
	r := &result{}
	return r, p.call(ctx, "POST", p.coverage+"/v1/authorizations/again", nil, map[string]string{"request_id": id}, r)
}

func (p *parts) authorize(ctx context.Context, q request) (*result, error) {
	r := &result{}
	return r, p.call(ctx, "POST", p.coverage+"/v1/authorizations", nil, q, r)
}

func (p *parts) decide(ctx context.Context, id string, w Word, today string) error {
	in := map[string]string{"request_id": id, "decision": w.Decision, "person": w.By, "date": today, "reason": w.Reason}
	if w.Decision == "approved" {
		in["number"], in["valid_from"], in["valid_to"] = w.Number, w.ValidFrom, w.ValidTo
	}
	return p.call(ctx, "POST", p.coverage+"/v1/authorizations/decisions", nil, in, nil)
}
