package parts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

// Remote speaks JSON to another part. The part may run on another address, or
// inside this program, in which case Handler answers directly and nothing
// crosses the network. The calls are the same either way.
type Remote struct {
	URL     string
	Handler http.Handler
	Client  *http.Client
	Key     string // a program's key, sent as the password when the other part wants one
}

// Refused is an answer that says no, with the part's own reason.
type Refused struct {
	Status     int
	Code, Text string
	Body       []byte // the whole answer, for those who can read more of it
}

func (e *Refused) Error() string { return fmt.Sprintf("refused (%d %s): %s", e.Status, e.Code, e.Text) }

// IsRefused reports a clear no, as opposed to a call that never got an answer.
func IsRefused(err error) (*Refused, bool) {
	var r *Refused
	ok := errors.As(err, &r) && r.Status >= 400 && r.Status < 500 && r.Status != 408 && r.Status != 429
	return r, ok
}

func (r *Remote) do(ctx context.Context, method, path string, headers map[string]string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, ok := in.([]byte)
		if !ok {
			var err error
			if raw, err = json.Marshal(in); err != nil {
				return err
			}
		}
		body = bytes.NewReader(raw)
	}
	base := strings.TrimSuffix(r.URL, "/")
	if r.Handler != nil {
		base = "http://localhost" // never dialled; dispatch answers no made-up host name
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if r.Key != "" && req.Header.Get("Authorization") == "" {
		req.SetBasicAuth("app", r.Key)
	}
	var status int
	var raw []byte
	if r.Handler != nil {
		if req.Body == nil {
			req.Body = http.NoBody // a server never sees an empty body as nil
		}
		req.RemoteAddr, req.RequestURI = "127.0.0.1:0", req.URL.RequestURI()
		w := httptest.NewRecorder()
		if err := answer(r.Handler, w, req); err != nil {
			return err
		}
		status, raw = w.Code, w.Body.Bytes()
	} else {
		c := r.Client
		if c == nil {
			c = &http.Client{Timeout: 60 * time.Second}
		}
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if raw, err = io.ReadAll(io.LimitReader(resp.Body, 64<<20)); err != nil {
			return err
		}
		status = resp.StatusCode
	}
	if status >= 300 {
		var e struct {
			Code    string          `json:"code"`
			Error   json.RawMessage `json:"error"`
			Message string          `json:"message"`
			Text    string          `json:"text"`
		}
		json.Unmarshal(raw, &e) //nolint:errcheck // an unreadable refusal is shown as it came
		text := e.Message + e.Text
		if e.Code == "" {
			json.Unmarshal(e.Error, &e.Code) //nolint:errcheck // some parts call it "error"
		}
		if text == "" {
			text = strings.TrimSpace(string(raw[:min(len(raw), 400)]))
		}
		return &Refused{status, e.Code, text, raw}
	}
	if out == nil {
		return nil
	}
	if p, ok := out.(*json.RawMessage); ok {
		*p = append((*p)[:0], raw...)
		return nil
	}
	return json.Unmarshal(raw, out)
}

// answer keeps one part's panic from taking the others down, as a server does.
func answer(h http.Handler, w http.ResponseWriter, r *http.Request) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%s %s broke: %v", r.Method, r.URL.Path, p)
		}
	}()
	h.ServeHTTP(w, r)
	return nil
}
