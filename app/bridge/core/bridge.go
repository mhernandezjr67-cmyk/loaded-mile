// Package bridge lets the joined program run the core part inside itself, on the
// same clock. The core part keeps its code internal to its own module path, so
// this small module lives under that path. It adds no rules of its own.
package bridge

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"loadedmile/core/internal/flow"
	"loadedmile/core/internal/web"
)

// Service is core, running in this process.
type Service struct{ s *flow.Service }

// Tune holds core's real-time limits. Zero keeps core's own.
type Tune struct{ Lease, Send, Margin, Cool time.Duration }

// Agency is what core needs to know about one ambulance service.
type Agency struct {
	ID, Name, NPI, Timezone string
	Prices                  map[string]int64
	ALS                     []string
}

// Task is one thing core asks a person.
type Task struct {
	ID, TripID, Stage, Reason, Title, Detail string
	Actions                                  []string
	Since                                    time.Time
}

// Open builds the tables and connects with core's own limited role.
func Open(ctx context.Context, dsn string, now func() time.Time, t Tune) (*Service, error) {
	if err := flow.Migrate(ctx, dsn); err != nil {
		return nil, err
	}
	s, err := flow.Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	s.Now = now
	for _, x := range []struct {
		to *time.Duration
		v  time.Duration
	}{{&s.Tune.Lease, t.Lease}, {&s.Tune.Send, t.Send}, {&s.Tune.Margin, t.Margin}, {&s.Tune.Cool, t.Cool}} {
		if x.v > 0 {
			*x.to = x.v
		}
	}
	return &Service{s}, nil
}

// Connect names the services core calls. Core refuses any address that is not
// this machine.
func (b *Service) Connect(house, patients string, keys map[string]string) (err error) {
	b.s.Out, err = flow.NewRemote(house, patients, keys)
	return err
}

func (b *Service) Close() { b.s.DB.Close() }

// Handler is core's work pages and JSON interface.
func (b *Service) Handler() http.Handler { return web.New(b.s) }

// Run works until ctx ends.
func (b *Service) Run(ctx context.Context, workers int) { b.s.Run(ctx, workers) }

// AddAgency adds an ambulance service, or brings its prices up to date.
func (b *Service) AddAgency(ctx context.Context, a Agency) error {
	ids, err := b.s.AgencyIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id == a.ID {
			_, err := b.s.DB.Exec(ctx, "UPDATE agencies SET name=$2, npi=$3, timezone=$4, prices_cents=$5, als_procedures=$6 WHERE agency_id=$1", a.ID, a.Name, a.NPI, a.Timezone, a.Prices, a.ALS)
			return err
		}
	}
	if err := b.s.AddAgency(ctx, a.ID, a.Name, a.NPI, a.Prices, a.ALS); err != nil {
		return err
	}
	_, err = b.s.DB.Exec(ctx, "UPDATE agencies SET timezone=$2 WHERE agency_id=$1", a.ID, a.Timezone)
	return err
}

func (b *Service) AddKey(ctx context.Context, agency, label string) (string, error) {
	return b.s.AddKey(ctx, agency, label)
}

// Person finds or makes a login, so every decision carries a real name.
func (b *Service) Person(ctx context.Context, agency, email, name, password, role string) (id string, err error) {
	if err = b.s.DB.QueryRow(ctx, "SELECT user_id FROM users WHERE email=lower($1)", email).Scan(&id); err == nil {
		return id, nil
	}
	id, _, err = b.s.AddUser(ctx, email, name, password, map[string]string{agency: role})
	return id, err
}

// Due counts trips core could work on right now.
func (b *Service) Due(ctx context.Context, agency string) (n int, err error) {
	err = b.s.In(ctx, agency, func(t *flow.Tx) error {
		return t.QueryRow(ctx, "SELECT count(*) FROM trips WHERE agency_id=$1 AND status='moving' AND next_at <= $2", agency, t.Now).Scan(&n)
	})
	return
}

// Tasks lists what waits for a person, oldest first.
func (b *Service) Tasks(ctx context.Context, agency string, limit int) ([]Task, error) {
	list, err := b.s.Queue(ctx, agency, "", "", limit)
	out := make([]Task, len(list))
	for i, k := range list {
		r := flow.Reasons[k.Reason]
		out[i] = Task{k.ID, k.TripID, k.Stage, k.Reason, r.Title, k.Detail, r.Actions, k.Since}
	}
	return out, err
}

// Act carries out a person's decision.
func (b *Service) Act(ctx context.Context, agency, trip, userID, name, role, action string, form map[string]string) error {
	return b.s.Act(ctx, agency, trip, flow.User{ID: userID, Name: name, Role: role}, action, flow.Form(form))
}

// WhoDid names the last person who took one action on a trip, from core's log.
func (b *Service) WhoDid(ctx context.Context, agency, trip, action string) (string, error) {
	d, err := b.s.Detail(ctx, agency, trip)
	if err != nil {
		return "", err
	}
	for _, e := range d.Log { // newest first
		if strings.HasPrefix(e.Action, "person."+action) {
			return e.Name, nil
		}
	}
	return "", nil
}

// Refused gives core's own reason when it said no, and whether trying again could help.
func Refused(err error) (status int, code, text string, ok bool) {
	var p *flow.Problem
	if errors.As(err, &p) {
		return p.Status, p.Code, p.Text, true
	}
	return
}
