// Package read asks the other parts what they can prove.
package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"loadedmile/safeguards/store"
	"loadedmile/safeguards/work"
)

// From is where the other parts are. An empty address means that the part is not there.
type From struct {
	Access, AccessKey   string // the key is one made with: access service-key safeguards
	Ops                 string
	Privacy, PrivacyKey string
	HTTP                *http.Client
}

// All asks each of them. With check the whole log is read again, which is done once a day. Trouble with one keeps
// nobody from asking the others.
func (f From) All(ctx context.Context, s *store.Store, check bool) error {
	return errors.Join(f.access(ctx, s, check), f.ops(ctx, s), f.privacy(ctx, s))
}

func (f From) get(ctx context.Context, at string, key func(*http.Request), out any) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return errors.New("its address cannot be used")
	}
	key(r)
	res, err := f.HTTP.Do(r)
	if err != nil {
		return errors.New("it did not answer")
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return errors.New("it did not take our key")
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("it answered with the number %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out); err != nil {
		return errors.New("its answer could not be read")
	}
	return nil
}

// keep writes down what came, or why nothing did.
func keep(ctx context.Context, s *store.Store, source string, doc any, err error) error {
	trouble := ""
	if err != nil {
		trouble = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
	}
	if bad := s.Proof(ctx, source, doc, trouble); bad != nil {
		return bad
	}
	if err != nil {
		return fmt.Errorf("%s: %w", source, err)
	}
	return nil
}

func (f From) access(ctx context.Context, s *store.Store, check bool) error {
	if f.Access == "" {
		return nil
	}
	var x work.Access
	at := strings.TrimSuffix(f.Access, "/") + "/v1/proof"
	if check {
		at += "?check=yes"
	}
	err := f.get(ctx, at, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.AccessKey) }, &x)
	if err == nil && (x.At.IsZero() || len(x.People) == 0) {
		err = errors.New("its answer has no people in it")
	}
	return keep(ctx, s, "access", x, err)
}

func (f From) ops(ctx context.Context, s *store.Store) error {
	if f.Ops == "" {
		return nil
	}
	var x work.Ops
	err := f.get(ctx, strings.TrimSuffix(f.Ops, "/")+"/status.json", func(*http.Request) {}, &x)
	if err == nil && x.At.IsZero() {
		err = errors.New("its answer has no time in it")
	}
	return keep(ctx, s, "ops", x, err)
}

func (f From) privacy(ctx context.Context, s *store.Store) error {
	if f.Privacy == "" {
		return nil
	}
	var x struct {
		Open *int `json:"open"`
		Late *int `json:"late"`
	}
	err := f.get(ctx, strings.TrimSuffix(f.Privacy, "/")+"/v1/counts", func(r *http.Request) {
		if f.PrivacyKey != "" {
			r.SetBasicAuth("safeguards", f.PrivacyKey)
		}
	}, &x)
	if err == nil && (x.Open == nil || x.Late == nil) {
		err = errors.New("its answer has no counts in it")
	}
	b := work.Breaches{At: s.Now()}
	if err == nil {
		b.Open, b.Late = *x.Open, *x.Late
	}
	return keep(ctx, s, "privacy", b, err)
}

// Mind asks every hour, reads the whole log again once a day, and writes down where everything stands each day.
func (f From) Mind(ctx context.Context, s *store.Store, every time.Duration, warn func(error)) {
	full := ""
	for {
		check := full != s.Today()
		err := f.All(ctx, s, check)
		if err == nil {
			full = s.Today()
		}
		if err2 := Close(ctx, s); err2 != nil {
			err = errors.Join(err, err2)
		}
		if err != nil && ctx.Err() == nil {
			warn(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(map[bool]time.Duration{true: min(every, time.Minute), false: every}[err != nil]): // a part that is only starting is asked again soon
		}
	}
}

// Close keeps today's state, once.
func Close(ctx context.Context, s *store.Store) error {
	in, _, err := s.Input(ctx)
	if err != nil {
		return err
	}
	return s.Close(ctx, work.Look(in, s.Now()))
}
