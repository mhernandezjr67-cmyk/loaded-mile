package fake

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
)

// Server is a made-up hospital's FHIR server. It checks the sign-in as a real one does.
type Server struct {
	*httptest.Server
	Client string
	Keys   any // what the other side's JWKS address gives

	mu        sync.Mutex
	Things    []map[string]any // every resource it has
	Asked     []string         // searches, without the server's own address
	Tokens    int
	Busy      int // answer 429 so many times
	Forget    bool
	Elsewhere string // where the next page is, to try to lead a client away
	used      map[string]bool
	token     string
}

// NewServer starts one.
func NewServer(client string, keys any) *Server {
	s := &Server{Client: client, Keys: keys, used: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

func (s *Server) say(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/fhir+json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // a test
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Path {
	case "/r4/.well-known/smart-configuration":
		s.say(w, 200, map[string]any{"token_endpoint": s.URL + "/token", "token_endpoint_auth_methods_supported": []string{"private_key_jwt"}, "token_endpoint_auth_signing_alg_values_supported": []string{"RS384", "ES384"}})
		return
	case "/token":
		if err := s.check(r); err != nil {
			s.say(w, 400, map[string]any{"error": "invalid_client", "error_description": err.Error()})
			return
		}
		s.Tokens++
		s.token = fmt.Sprintf("tok-%d", s.Tokens)
		s.say(w, 200, map[string]any{"access_token": s.token, "token_type": "bearer", "expires_in": 300})
		return
	}
	if s.Busy > 0 {
		s.Busy--
		w.Header().Set("Retry-After", "120")
		s.say(w, 429, map[string]any{"resourceType": "OperationOutcome", "issue": []any{map[string]any{"code": "throttled"}}})
		return
	}
	if s.Forget {
		s.Forget, s.token = false, "gone"
	}
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		s.say(w, 401, map[string]any{"resourceType": "OperationOutcome", "issue": []any{map[string]any{"code": "login"}}})
		return
	}
	s.Asked = append(s.Asked, r.URL.RequestURI())
	kind := strings.TrimPrefix(r.URL.Path, "/r4/")
	if k, id, ok := strings.Cut(kind, "/"); ok {
		for _, x := range s.Things {
			if x["resourceType"] == k && x["id"] == id {
				s.say(w, 200, x)
				return
			}
		}
		s.say(w, 404, map[string]any{})
		return
	}
	q := r.URL.Query()
	entries := []any{}
	for _, x := range s.Things {
		if x["resourceType"] == kind && fits(x, q) {
			entries = append(entries, map[string]any{"resource": x, "search": map[string]any{"mode": "match"}})
		}
	}
	b := map[string]any{"resourceType": "Bundle", "type": "searchset"}
	// Two at a time, so that a client has to turn the page.
	from := 0
	fmt.Sscan(q.Get("from"), &from) //nolint:errcheck // absent on the first page
	if len(entries) > from+2 {
		q.Set("from", fmt.Sprint(from+2))
		next := s.URL + r.URL.Path + "?" + q.Encode()
		if s.Elsewhere != "" {
			next = s.Elsewhere
		}
		b["link"] = []any{map[string]any{"relation": "next", "url": next}}
	}
	b["entry"] = entries[min(from, len(entries)):min(from+2, len(entries))]
	s.say(w, 200, b)
}

func fits(x map[string]any, q url.Values) bool {
	if p := q.Get("patient"); p != "" {
		ref := ""
		for _, k := range []string{"subject", "beneficiary"} {
			if m, ok := x[k].(map[string]any); ok {
				ref = m["reference"].(string)
			}
		}
		if ref != "Patient/"+p {
			return false
		}
	}
	if d := q.Get("birthdate"); d != "" && x["birthDate"] != d {
		return false
	}
	if f := q.Get("family"); f != "" {
		ok := false
		for _, n := range x["name"].([]any) {
			ok = ok || strings.HasPrefix(strings.ToLower(n.(map[string]any)["family"].(string)), strings.ToLower(f))
		}
		if !ok {
			return false
		}
	}
	if x["resourceType"] == "Encounter" {
		p, _ := x["period"].(map[string]any)
		from, _ := p["start"].(string)
		to, _ := p["end"].(string)
		for _, d := range q["date"] {
			if v, ok := strings.CutPrefix(d, "ge"); ok && to != "" && to[:10] < v {
				return false
			}
			if v, ok := strings.CutPrefix(d, "le"); ok && from[:10] > v {
				return false
			}
		}
	}
	return true
}

// check looks at the signed note.
func (s *Server) check(r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	if r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" || !strings.Contains(r.PostForm.Get("scope"), "system/Patient.r") {
		return fmt.Errorf("the form is wrong")
	}
	p := strings.Split(r.PostForm.Get("client_assertion"), ".")
	if len(p) != 3 {
		return fmt.Errorf("no note")
	}
	dec := func(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }
	var head struct{ Alg, Kid, Typ string }
	var body struct {
		Iss, Sub, Aud, Jti string
		Exp, Iat           int64
	}
	if json.Unmarshal(dec(p[0]), &head) != nil || json.Unmarshal(dec(p[1]), &body) != nil {
		return fmt.Errorf("the note can not be read")
	}
	if head.Alg != "ES384" || body.Iss != s.Client || body.Sub != s.Client || body.Aud != s.URL+"/token" || body.Exp-body.Iat > 300 || body.Jti == "" || s.used[body.Jti] {
		return fmt.Errorf("the note says the wrong thing: %+v", body)
	}
	s.used[body.Jti] = true
	b, _ := json.Marshal(s.Keys)
	var set struct {
		Keys []struct{ Kid, X, Y string }
	}
	json.Unmarshal(b, &set) //nolint:errcheck // a test
	for _, k := range set.Keys {
		if k.Kid == head.Kid {
			sig := dec(p[2])
			h := sha512.Sum384([]byte(p[0] + "." + p[1]))
			key := ecdsa.PublicKey{Curve: elliptic.P384(), X: new(big.Int).SetBytes(dec(k.X)), Y: new(big.Int).SetBytes(dec(k.Y))}
			if len(sig) == 96 && ecdsa.Verify(&key, h[:], new(big.Int).SetBytes(sig[:48]), new(big.Int).SetBytes(sig[48:])) {
				return nil
			}
			return fmt.Errorf("the signature is wrong")
		}
	}
	return fmt.Errorf("the key is not known")
}

// Add puts resources written as JSON into the server.
func (s *Server) Add(list ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range list {
		m := map[string]any{}
		if err := json.Unmarshal([]byte(x), &m); err != nil {
			panic(err)
		}
		s.Things = append(s.Things, m)
	}
}
