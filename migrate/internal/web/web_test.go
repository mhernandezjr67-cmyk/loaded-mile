package web

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/migrate/internal/fake"
	"loadedmile/migrate/internal/office"
)

func TestScreen(t *testing.T) {
	dir := t.TempDir()
	if err := fake.Make(dir, 120, 1, "c", "2026-12-30"); err != nil {
		t.Fatal(err)
	}
	o, err := office.Open(filepath.Join(dir, "export"), filepath.Join(dir, "work"), "2026-12-30", func() string { return "2026-12-30T00:00:00Z" })
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	h := Handler(o, Fresh{}, "127.0.0.1:8793")
	do := func(method, path, body, host, mark string) (int, string) {
		q := httptest.NewRequest(method, path, strings.NewReader(body))
		q.Host = host
		if mark != "" {
			q.Header.Set("X-Migrate", mark)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code, w.Body.String()
	}
	const here = "127.0.0.1:8793"
	for _, x := range []struct {
		method, path, body, host, mark string
		code                           int
		says                           string
	}{
		{"GET", "/", "", here, "", 200, "Move from an old system"},
		{"GET", "/api/state", "", "evil.example:8793", "", 403, ""}, // another site's name pointed at this computer
		{"POST", "/api/plan", "{}", here, "", 403, ""},              // a form on another site
		{"POST", "/api/plan", "{}", here, "1", 422, "name the agencies"},
		{"POST", "/api/settings", `{"agencies":[{"agency_id":"B AY","name":"x"}],"clean_days_to_finish":1}`, here, "1", 422, "agency_id"},
		{"POST", "/api/settings", `{"agencies":[{"agency_id":"BAY","name":"Bayline EMS"},{"agency_id":"CFA","name":"Coastal First Ambulance"}],"clean_days_to_finish":1}`, here, "1", 200, "ok"},
		{"POST", "/api/settings", `{"agency":1}`, here, "1", 422, "unknown field"},
		{"POST", "/api/plan", "{}", here, "1", 200, "all_trips.txt"},
		{"POST", "/api/practice", "{}", here, "1", 422, "not approved"},
		{"POST", "/api/live", `{"person":"Pat"}`, here, "1", 422, "practice run"},
		{"POST", "/api/live", `{}`, here, "1", 422, "name of the person"},
		{"POST", "/api/undo", `{"person":"Pat"}`, here, "1", 422, "nothing is live"},
		{"POST", "/api/compare", `{}`, here, "1", 422, "-fresh"},
		{"POST", "/api/finish", `{"person":"Pat"}`, here, "1", 422, "clean days"},
		{"GET", "/api/state", "", here, "", 200, `"waiting"`},
		{"GET", "/api/pairs", "", here, "", 200, `"total":0`},
		{"GET", "/nothing", "", here, "", 404, ""},
	} {
		code, body := do(x.method, x.path, x.body, x.host, x.mark)
		if code != x.code || !strings.Contains(body, x.says) {
			t.Errorf("%s %s: %d %.200s", x.method, x.path, code, body)
		}
	}
	if err := Serve(t.Context(), "0.0.0.0:0", o, Fresh{}); err == nil || err == http.ErrServerClosed {
		t.Error("the screen opened itself to other computers")
	}
}
