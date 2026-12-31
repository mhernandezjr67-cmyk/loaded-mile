// Package link carries questions to payers over HTTPS, in the multipart form of
// the CAQH CORE connectivity rule that clearinghouses and payers use for
// real-time eligibility. It talks only to this computer unless allow_live is set.
package link

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"loadedmile/coverage/check"
)

type Settings struct {
	URL            string `json:"url"`
	Username       string `json:"username"`
	PasswordEnv    string `json:"password_env"` // the name of the variable, never the password
	TimeoutSeconds int    `json:"timeout_seconds"`
	AllowLive      bool   `json:"allow_live"`
}

type Core struct {
	set    Settings
	sender string
	pass   string
	http   *http.Client
}

// From reads the connector part of the setup.
func From(c *check.Config) (*Core, error) {
	b, err := json.Marshal(c.Connector)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var s Settings
	if err := d.Decode(&s); err != nil {
		return nil, fmt.Errorf("connector: %w", err)
	}
	return New(s, c.SenderID, c.Test)
}

func New(s Settings, sender string, test bool) (*Core, error) {
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return nil, errors.New("connector: url is not an address")
	}
	ip := net.ParseIP(u.Hostname())
	local := ip != nil && ip.IsLoopback()
	switch {
	case !local && !s.AllowLive:
		return nil, errors.New("connector: only this computer (127.0.0.1) can be reached until allow_live is set")
	case !local && u.Scheme != "https":
		return nil, errors.New("connector: a payer must be reached over https")
	case u.User != nil:
		return nil, errors.New("connector: put no password in the url")
	}
	pass := os.Getenv(s.PasswordEnv)
	if s.PasswordEnv == "" || pass == "" {
		return nil, fmt.Errorf("connector: the environment variable %q named in password_env is empty", s.PasswordEnv)
	}
	wait := time.Duration(s.TimeoutSeconds) * time.Second
	if wait <= 0 {
		wait = 70 * time.Second // payers may take 60 seconds
	}
	return &Core{set: s, sender: sender, pass: pass, http: &http.Client{Timeout: wait,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("the payer's address moved") }}}, nil
}

// Exchange carries a coverage question.
func (c *Core) Exchange(ctx context.Context, p *check.Payer, question []byte) ([]byte, error) {
	return c.carry(ctx, "X12_270_Request_005010X279A1", p.ReceiverID, question)
}

// ExchangeStatus carries a question about a claim.
func (c *Core) ExchangeStatus(ctx context.Context, p *check.Payer, question []byte) ([]byte, error) {
	return c.carry(ctx, "X12_276_Request_005010X212", p.Status.ReceiverID, question)
}

// ExchangeAuth carries a request to approve rides.
func (c *Core) ExchangeAuth(ctx context.Context, p *check.Payer, question []byte) ([]byte, error) {
	return c.carry(ctx, "X12_278_Request_005010X217", p.Auth.ReceiverID, question)
}

// ExchangeInquiry carries a question about a request that was made before.
func (c *Core) ExchangeInquiry(ctx context.Context, p *check.Payer, question []byte) ([]byte, error) {
	return c.carry(ctx, "X12_278_Request_005010X215", p.Auth.ReceiverID, question)
}

func (c *Core) carry(ctx context.Context, kind, receiver string, question []byte) ([]byte, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	id := make([]byte, 16)
	rand.Read(id)
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	for _, f := range [][2]string{
		{"PayloadType", kind}, {"ProcessingMode", "RealTime"}, {"PayloadID", fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])},
		{"TimeStamp", time.Now().UTC().Format("2006-01-02T15:04:05Z")}, {"UserName", c.set.Username}, {"Password", c.pass},
		{"SenderID", c.sender}, {"ReceiverID", receiver}, {"CORERuleVersion", "2.2.0"}, {"Payload", string(question)},
	} {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	w.Close()
	req, err := http.NewRequestWithContext(ctx, "POST", c.set.URL, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := c.http.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // leave the address out of messages people see
		}
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return nil, fmt.Errorf("%w: the payer's server could not be reached", check.ErrNotSent)
		}
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, fmt.Errorf("%w: the sign-in was refused", check.ErrSetup)
	case resp.StatusCode != 200:
		return nil, fmt.Errorf("the payer's server answered %d", resp.StatusCode)
	}
	kind, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(kind, "multipart/") {
		return nil, errors.New("the payer's server sent something other than an answer")
	}
	form := map[string]string{}
	r := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
	for {
		part, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the answer is cut off: %v", err)
		}
		v, err := io.ReadAll(part)
		if err != nil {
			return nil, fmt.Errorf("the answer is cut off: %v", err)
		}
		form[part.FormName()] = string(v)
	}
	if code := form["ErrorCode"]; code != "" && code != "Success" {
		if strings.Contains(code, "UnAuthorized") || strings.HasSuffix(code, "Illegal") || strings.HasSuffix(code, "Required") || code == "VersionMismatch" {
			return nil, fmt.Errorf("%w: the payer's server refused the envelope (%s)", check.ErrSetup, code)
		}
		return nil, fmt.Errorf("the payer's server reported %s", code)
	}
	if form["Payload"] == "" {
		return nil, errors.New("the answer is empty")
	}
	return []byte(form["Payload"]), nil
}
