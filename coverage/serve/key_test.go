package serve_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"loadedmile/coverage/serve"
)

func TestLocked(t *testing.T) {
	const good, gate = "a-key-for-programs-that-is-long", "/somewhere/public.txt"
	for _, x := range []struct {
		name, gate, key, path, sent string
		want                        int
	}{
		{"alone", "", "", "/v1/checks", "", 200},
		{"signed in, no key made", gate, "", "/v1/checks", "", 401},
		{"signed in, no key made, empty password", gate, "", "/v1/checks", "-", 401},
		{"no key sent", gate, good, "/eligibility", "", 401},
		{"wrong key", gate, good, "/eligibility", good + "x", 401},
		{"right key", gate, good, "/eligibility", good, 200},
		{"a key without the gate still counts", "", good, "/eligibility", "", 401},
		{"short key", gate, "short", "/eligibility", "short", 401},
		{"short key without the gate", "", "short", "/eligibility", "short", 401},
		{"health", gate, good, "/healthz", "", 200},
		{"a longer path", gate, good, "/healthz/../eligibility", "", 401},
	} {
		t.Setenv("LM_ACCESS_KEYS", x.gate)
		t.Setenv("LM_COVERAGE_KEY", x.key)
		h := serve.Locked(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		r := httptest.NewRequest("POST", "http://127.0.0.1"+x.path, nil)
		if x.sent == "-" {
			r.SetBasicAuth("app", "")
		} else if x.sent != "" {
			r.SetBasicAuth("app", x.sent)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != x.want {
			t.Errorf("%s: %d, want %d", x.name, w.Code, x.want)
		}
	}
}
