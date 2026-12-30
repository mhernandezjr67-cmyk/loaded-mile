package parts

import (
	"context"
	"encoding/json"

	core "loadedmile/core/bridge"
	patients "loadedmile/patients/bridge"
)

// Core is the core part: it moves each trip through its stages and asks a
// person when a rule cannot decide.
type Core struct {
	Remote
	Keys map[string]string // one key for each agency
	*core.Service
}

func (c *Core) key(agency string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + c.Keys[agency]}
}

// Give hands core a trip, or a newer version of one. The same message is taken once.
func (c *Core) Give(ctx context.Context, agency string, body []byte) error {
	return c.do(ctx, "POST", "/v1/trips", c.key(agency), body, nil)
}

// Tell hands core a payer's answer while core waits for a person about it.
func (c *Core) Tell(ctx context.Context, agency string, answer []byte) error {
	return c.do(ctx, "POST", "/v1/answers", c.key(agency), answer, nil)
}

func (c *Core) Events(ctx context.Context, agency string) ([]json.RawMessage, error) {
	var out struct {
		Events []json.RawMessage `json:"events"`
	}
	err := c.do(ctx, "GET", "/v1/events?limit=200", c.key(agency), nil, &out)
	return out.Events, err
}

func (c *Core) Ack(ctx context.Context, agency, event string) error {
	return c.do(ctx, "POST", "/v1/events/"+event+"/ack", c.key(agency), nil, nil)
}

// Patients is the patients part: statements, the patient website and payments.
type Patients struct {
	Remote
	Keys map[string]string
	*patients.Service
}

func (p *Patients) key(agency string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + p.Keys[agency]}
}

// Bill hands over a balance. The same message_id is taken once.
func (p *Patients) Bill(ctx context.Context, agency string, body []byte) (json.RawMessage, error) {
	var out json.RawMessage
	err := p.do(ctx, "POST", "/v1/balances", p.key(agency), body, &out)
	return out, err
}

func (p *Patients) Status(ctx context.Context, agency, trip string) (json.RawMessage, error) {
	var out json.RawMessage
	err := p.do(ctx, "GET", "/v1/trips/"+trip, p.key(agency), nil, &out)
	return out, err
}

func (p *Patients) Events(ctx context.Context, agency string) ([]json.RawMessage, error) {
	var out struct {
		Events []json.RawMessage `json:"events"`
	}
	err := p.do(ctx, "GET", "/v1/events?limit=200", p.key(agency), nil, &out)
	return out.Events, err
}

func (p *Patients) Ack(ctx context.Context, agency, event string) error {
	return p.do(ctx, "POST", "/v1/events/"+event+"/ack", p.key(agency), nil, nil)
}
