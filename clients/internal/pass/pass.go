// Package pass is what the other parts of Loaded Mile use to know who is asking.
// This is a copy of access/pass/pass.go, which says it may be copied.
//
// The gate signs a pass for every request it lets through. A part checks the
// signature with the gate's public key, and refuses any request without one. A
// name typed into a header by hand is then worth nothing.
package pass

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

// Header carries the pass.
const Header = "X-Loaded-Mile-Pass"

// Life is how long a pass is good for. A new one is made for every request.
const Life = 30 * time.Second

const mark = "loaded-mile-pass-1"

// Pass says who is asking and what they may do.
type Pass struct {
	Part      string              `json:"part"`    // the only part that may accept it
	UserID    string              `json:"user_id"` // the person, or what this part calls them
	Name      string              `json:"name"`    //
	SessionID string              `json:"session_id"`
	May       map[string][]string `json:"may"`       // agency_id to what they may do there; "*" is every agency
	Emergency string              `json:"emergency"` // the emergency_id, when that is the reason they may
	Method    string              `json:"method"`    // the request it was made for
	Path      string              `json:"path"`
	Expires   int64               `json:"expires"` // Unix seconds
}

// Can says whether the person may do something at an agency.
func (p *Pass) Can(what, agencyID string) bool {
	return p != nil && agencyID != "" && (slices.Contains(p.May["*"], what) || agencyID != "*" && slices.Contains(p.May[agencyID], what))
}

// Agencies lists where the person may do something. all is true for every agency.
func (p *Pass) Agencies(what string) (ids []string, all bool) {
	if p == nil {
		return nil, false
	}
	for id, may := range p.May {
		if slices.Contains(may, what) {
			if id == "*" {
				return nil, true
			}
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, false
}

var b64 = base64.RawURLEncoding

// Sign makes the text of a pass.
func Sign(p Pass, keyID string, key ed25519.PrivateKey) string {
	b, err := json.Marshal(p)
	if err != nil {
		panic(err) // a Pass is always JSON
	}
	head := mark + "." + keyID + "." + b64.EncodeToString(b)
	return head + "." + b64.EncodeToString(ed25519.Sign(key, []byte(head)))
}

// Keys holds the gate's public keys by name. Two are in use while a key is changed.
type Keys map[string]ed25519.PublicKey

// ReadKeys reads a key file: one "name key" on each line.
func ReadKeys(file string) (Keys, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	out := Keys{}
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		k, err := base64.StdEncoding.DecodeString(f[len(f)-1])
		if len(f) != 2 || err != nil || len(k) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%s: a line has to be a name and a public key", file)
		}
		out[f[0]] = k
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: there is no key in it", file)
	}
	return out, nil
}

// ErrNoPass is the one answer for every pass that is not good.
var ErrNoPass = errors.New("this request did not come through the sign-in")

// Check reads a pass meant for this part and this request.
func Check(text, part string, r *http.Request, keys Keys, now time.Time) (*Pass, error) {
	f := strings.Split(text, ".")
	if len(text) > 16<<10 || len(f) != 4 || f[0] != mark {
		return nil, ErrNoPass
	}
	key, ok := keys[f[1]]
	sig, err := b64.DecodeString(f[3])
	if !ok || err != nil || !ed25519.Verify(key, []byte(strings.Join(f[:3], ".")), sig) {
		return nil, ErrNoPass
	}
	b, err := b64.DecodeString(f[2])
	var p Pass
	if err != nil || json.Unmarshal(b, &p) != nil {
		return nil, ErrNoPass
	}
	if p.Part != part || p.UserID == "" || p.Method != r.Method || p.Path != r.URL.EscapedPath() || now.Unix() > p.Expires || p.Expires > now.Add(2*Life).Unix() {
		return nil, ErrNoPass
	}
	return &p, nil
}

type inContext struct{}

// From gives the pass that Guard accepted.
func From(ctx context.Context) *Pass {
	p, _ := ctx.Value(inContext{}).(*Pass)
	return p
}

// Guard lets only requests with a good pass reach a part. open lists the paths that
// need none, such as /healthz.
func Guard(part string, keys Keys, open []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(open, r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		p, err := Check(r.Header.Get(Header), part, r, keys, time.Now())
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"code": "no_pass", "error": err.Error()})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), inContext{}, p)))
	})
}
