package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// Partners are the outside services core talks to.
type Partners interface {
	Eligibility(context.Context, EligibilityAsk) (EligibilityAnswer, error)
	Authorize(context.Context, AuthAsk) (AuthAnswer, error)
	Send(context.Context, SendAsk) (SendAnswer, error)
	Lookup(ctx context.Context, agencyID, sendID string) (LookupAnswer, error)
	// Answer asks whether a payer has decided. by is empty, or the kind of the
	// payer that a claim was passed on to.
	Answer(ctx context.Context, agencyID, claimID, by, on string) (*ClaimAnswer, error)
	Bill(ctx context.Context, agencyID string, b PatientBalance) error
	PatientStatus(ctx context.Context, agencyID, tripID string) (string, error)
	PatientEvents(ctx context.Context, agencyID string) ([]json.RawMessage, error)
	AckPatientEvent(ctx context.Context, agencyID, eventID string) error
}

// EligibilityAsk asks whether a payer covered the patient that day. With no
// payer it searches for coverage nobody told us about.
type EligibilityAsk struct {
	AgencyID      string `json:"agency_id"`
	LastName      string `json:"last_name"`
	FirstName     string `json:"first_name"`
	BirthDate     string `json:"birth_date"`
	DateOfService string `json:"date_of_service"`
	Payer         *Payer `json:"payer"`
}

type EligibilityAnswer struct {
	Active bool   `json:"active"`
	Payer  *Payer `json:"payer"` // what the payer has on file; may correct the member number
}

// AuthAsk carries a key, so asking twice opens one request, not two.
type AuthAsk struct {
	RequestID     string `json:"request_id"`
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	Payer         Payer  `json:"payer"`
	DateOfService string `json:"date_of_service"`
	On            string `json:"on"`
}

type AuthAnswer struct {
	Decision string `json:"decision"` // approved, denied, pending
	Number   string `json:"number"`
	Reason   string `json:"reason"`
}

// SendAsk is a claim or an appeal on its way to the clearinghouse.
type SendAsk struct {
	SendID        string `json:"send_id"`
	Kind          string `json:"kind"` // claim or appeal
	AgencyID      string `json:"agency_id"`
	AgencyNPI     string `json:"agency_npi"`
	ClaimID       string `json:"claim_id"`
	TripID        string `json:"trip_id"`
	Frequency     string `json:"frequency"`
	Replaces      string `json:"replaces"`
	Payer         Payer  `json:"payer"`
	LastName      string `json:"last_name"`
	FirstName     string `json:"first_name"`
	BirthDate     string `json:"birth_date"`
	DateOfService string `json:"date_of_service"`
	Lines         []Line `json:"lines"`
	ChargeCents   int64  `json:"charge_cents"`
	Letter        string `json:"letter"` // appeals only
	On            string `json:"on"`
}

type SendAnswer struct {
	Status string `json:"status"` // accepted or rejected
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

// LookupAnswer says whether a send arrived. "Not found" counts only when the
// clearinghouse has finished everything it was sent up to CompleteThrough.
type LookupAnswer struct {
	Found bool `json:"found"`
	SendAnswer
	CompleteThrough time.Time `json:"complete_through"`
}

// ClaimAnswer is a payer's decision on a claim.
type ClaimAnswer struct {
	MessageID    string `json:"message_id"`
	AgencyID     string `json:"agency_id"`
	ClaimID      string `json:"claim_id"`
	AnsweredOn   string `json:"answered_on"`
	Result       string `json:"result"` // paid or denied
	Paid         int64  `json:"paid_cents"`
	Adjustment   int64  `json:"adjustment_cents"`
	Deductible   int64  `json:"deductible_cents"`
	Coinsurance  int64  `json:"coinsurance_cents"`
	Copay        int64  `json:"copay_cents"`
	DenialReason string `json:"denial_reason"`
	DenialText   string `json:"denial_text"`
	// The payer passed the claim on to the next payer by itself. A payment file
	// says so with claim status 19, 20 or 21, or remark MA18 or N89.
	Forwarded bool `json:"forwarded"`
	// Who answers, when it is the payer that a claim was passed on to: its kind,
	// such as medicare_supplement. claim_id is then the number we gave the first
	// claim, because the next payer knows no other. Empty for any other answer.
	AnsweredBy string `json:"answered_by"`
}

// NotSent marks an error that happened before anything left this machine.
type NotSent struct{ error }

// Refused marks a service's clear "no, this request is wrong". Trying again
// will not help.
type Refused struct{ Text string }

func (r *Refused) Error() string { return r.Text }

// Remote talks to services over HTTP. There is no live mode: it refuses any
// address that is not this machine.
type Remote struct {
	House    string            // clearinghouse and payers
	Patients string            // patient billing; empty means not connected
	Keys     map[string]string // patient billing key for each agency
	Client   *http.Client
	sender   *http.Client
}

// A worker can freeze between saving a send and sending it: a stopped machine,
// a closed laptop. By the time it wakes, another worker may have asked, heard
// "never arrived", and sent the claim again. So every send carries the time it
// goes stale, and the connection checks that at the moment of writing.
type staleKey struct{}

type promptConn struct {
	net.Conn
	stale time.Time
	begun bool // something has left; only the transport's one writer touches this
}

// errStale means that nothing has left. errCutOff means that a part has, and the
// clearinghouse may have all it needs: a freeze between the last byte of a claim
// and the end mark once billed a trip twice. Then we do not know, and must ask.
var (
	errStale  = errors.New("too late to send")
	errCutOff = errors.New("stopped in the middle of sending")
)

func (c *promptConn) Write(b []byte) (int, error) {
	// Round(0) compares wall clocks, which keep going while a machine sleeps.
	if now := time.Now().Add(time.Duration(oversleep.Load())); now.After(c.stale) || now.Round(0).After(c.stale.Round(0)) {
		if c.begun {
			return 0, errCutOff
		}
		return 0, errStale
	}
	c.begun = true
	n, err := c.Conn.Write(b)
	if f := afterWrite.Load(); f != nil {
		(*f)()
	}
	return n, err
}

// Tests only: a freeze between two writes.
var (
	oversleep  atomic.Int64
	afterWrite atomic.Pointer[func()]
)

func promptClient() *http.Client {
	var d net.Dialer
	return &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		stale, _ := ctx.Value(staleKey{}).(time.Time)
		return &promptConn{Conn: c, stale: stale}, nil
	}}}
}

// NewRemote checks the addresses.
func NewRemote(house, patients string, keys map[string]string) (*Remote, error) {
	for _, a := range []string{house, patients} {
		if a == "" {
			continue
		}
		u, err := url.Parse(a)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(u.Hostname()); u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, fmt.Errorf("%s is not on this machine; core has only a test mode", a)
		}
	}
	return &Remote{House: house, Patients: patients, Keys: keys, sender: promptClient(),
		Client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64, DisableKeepAlives: false}}}, nil
}

func (r *Remote) call(ctx context.Context, method, addr, key string, in, out any) error {
	var body io.Reader
	size := int64(0)
	if in != nil {
		j, err := json.Marshal(in)
		if err != nil {
			return NotSent{err}
		}
		// A plain reader, so Go never sends the request a second time by itself.
		body, size = io.MultiReader(bytes.NewReader(j)), int64(len(j))
	}
	req, err := http.NewRequestWithContext(ctx, method, addr, body)
	if err != nil {
		return NotSent{err}
	}
	req.ContentLength = size // known, so it leaves in one piece, with no end mark to follow
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := r.Client
	if ctx.Value(staleKey{}) != nil {
		client = r.sender
	}
	resp, err := client.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.Is(err, errStale) {
			return NotSent{err}
		}
		if errors.As(err, &op) && op.Op == "dial" {
			return NotSent{err}
		}
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 500 || resp.StatusCode == 429 || resp.StatusCode == 408 {
		return fmt.Errorf("the service answered %d", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		var p Problem
		if json.Unmarshal(b, &p); p.Text == "" {
			p.Text = resp.Status
		}
		return &Refused{p.Text}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func (r *Remote) Eligibility(ctx context.Context, a EligibilityAsk) (out EligibilityAnswer, err error) {
	err = r.call(ctx, "POST", r.House+"/eligibility", "", a, &out)
	return
}

func (r *Remote) Authorize(ctx context.Context, a AuthAsk) (out AuthAnswer, err error) {
	err = r.call(ctx, "POST", r.House+"/authorizations", "", a, &out)
	return
}

func (r *Remote) Send(ctx context.Context, a SendAsk) (out SendAnswer, err error) {
	stale, ok := ctx.Deadline()
	if !ok {
		return out, NotSent{errors.New("a send needs a time limit")}
	}
	ctx = context.WithValue(ctx, staleKey{}, stale)
	if err = r.call(ctx, "POST", r.House+"/sends", "", a, &out); err == nil && !oneOf(out.Status, "accepted", "rejected") {
		err = errors.New("the clearinghouse gave an answer we do not understand")
	}
	return
}

func (r *Remote) Lookup(ctx context.Context, agencyID, sendID string) (out LookupAnswer, err error) {
	err = r.call(ctx, "GET", r.House+"/sends/"+url.PathEscape(agencyID)+"/"+url.PathEscape(sendID), "", nil, &out)
	return
}

func (r *Remote) Answer(ctx context.Context, agencyID, claimID, by, on string) (*ClaimAnswer, error) {
	var out struct {
		Answer *ClaimAnswer `json:"answer"`
	}
	err := r.call(ctx, "GET", r.House+"/answers/"+url.PathEscape(agencyID)+"/"+url.PathEscape(claimID)+"?on="+on+"&by="+url.QueryEscape(by), "", nil, &out)
	if out.Answer != nil && out.Answer.AnsweredBy != by {
		return nil, err // the first payer's answer again, from a service that does not know "by"
	}
	return out.Answer, err
}

func (r *Remote) patients(ctx context.Context, method, path, agencyID string, in, out any) error {
	if r.Patients == "" || r.Keys[agencyID] == "" {
		return NotSent{fmt.Errorf("patient billing is not connected for %s", agencyID)}
	}
	return r.call(ctx, method, r.Patients+path, r.Keys[agencyID], in, out)
}

func (r *Remote) Bill(ctx context.Context, agencyID string, b PatientBalance) error {
	return r.patients(ctx, "POST", "/v1/balances", agencyID, b, nil)
}

func (r *Remote) PatientStatus(ctx context.Context, agencyID, tripID string) (string, error) {
	var out struct {
		Status string   `json:"status"`
		Paused []string `json:"paused"`
		Owed   int64    `json:"balance_cents"`
	}
	err := r.patients(ctx, "GET", "/v1/trips/"+url.PathEscape(tripID), agencyID, nil, &out)
	if len(out.Paused) > 0 || out.Owed < 0 { // still being worked on, or a refund is due
		return "open", err
	}
	return out.Status, err
}

func (r *Remote) PatientEvents(ctx context.Context, agencyID string) ([]json.RawMessage, error) {
	if r.Patients == "" || r.Keys[agencyID] == "" {
		return nil, nil
	}
	var out struct {
		Events []json.RawMessage `json:"events"`
	}
	err := r.patients(ctx, "GET", "/v1/events?limit=200", agencyID, nil, &out)
	return out.Events, err
}

func (r *Remote) AckPatientEvent(ctx context.Context, agencyID, eventID string) error {
	return r.patients(ctx, "POST", "/v1/events/"+url.PathEscape(eventID)+"/ack", agencyID, nil, nil)
}

// breaker leaves a service alone for a while after many failures in a row, so
// an outage does not turn every trip into work for a person.
type breaker struct {
	mu    sync.Mutex
	fails map[string]int
	seen  map[string]bool // answered at least once since this program started
	until map[string]time.Time
	noted map[string]time.Time // when we last wrote down that it works
}

const failsUntilDown = 8

// report notes how a call went. changed is true when it is time to write down
// that the service works or that it went down.
func (b *breaker) report(service string, ok bool, cool time.Duration) (down, changed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fails == nil {
		b.fails, b.until, b.seen, b.noted = map[string]int{}, map[string]time.Time{}, map[string]bool{}, map[string]time.Time{}
	}
	was := b.fails[service] >= failsUntilDown
	if ok {
		// An earlier run may have marked it down and then stopped.
		was = was || !b.seen[service]
		b.seen[service] = true
		if time.Since(b.noted[service]) > time.Second {
			b.noted[service], was = time.Now(), true
		}
		delete(b.fails, service)
		delete(b.until, service)
		return false, was
	}
	b.fails[service]++
	if b.fails[service] >= failsUntilDown {
		b.until[service] = time.Now().Add(cool)
		return true, !was
	}
	return false, false
}

// closed lists services to leave alone right now.
func (b *breaker) closed() (out []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for s, t := range b.until {
		if time.Now().Before(t) {
			out = append(out, s)
		}
	}
	return
}
