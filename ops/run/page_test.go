package run

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/ops/alert"
	"loadedmile/ops/backup"
	"loadedmile/ops/parts"
)

func fake(t *testing.T) *Runner {
	d := t.TempDir()
	c := Default(d)
	c.Dir = d
	r := &Runner{Config: c, desk: alert.New(filepath.Join(d, "alerts.jsonl")), store: backup.Store{Dir: filepath.Join(d, "backups")}}
	t.Cleanup(r.desk.Close)
	return r
}

func TestPage(t *testing.T) {
	r := fake(t)
	r.units = []*unit{{state: Well}, {state: Down, why: `<script>alert(1)</script>`}}
	r.units[0].Name, r.units[1].Name = "core", "intake"
	h := r.handler("127.0.0.1:7070", "token")
	ask := func(method, host, path, auth string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		q := httptest.NewRequest(method, path, nil)
		q.Host = host
		if auth != "" {
			q.Header.Set("Authorization", auth)
		}
		h.ServeHTTP(w, q)
		return w
	}
	w := ask("GET", "127.0.0.1:7070", "/", "")
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, "intake needs a person") || strings.Contains(b, "<script>alert") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'sha256-") {
		t.Errorf("%d %s", w.Code, b)
	}
	if w := ask("GET", "127.0.0.1:7070", "/status.json", ""); w.Code != 503 || !strings.Contains(w.Body.String(), `"overall": "bad"`) {
		t.Errorf("an outside monitor must notice: %d", w.Code)
	}
	if w := ask("GET", "evil.example:7070", "/status.json", ""); w.Code != 421 {
		t.Errorf("another site could read the page: %d", w.Code)
	}
	for _, a := range []string{"", "Bearer wrong"} {
		if w := ask("POST", "127.0.0.1:7070", "/do/restore?arg=x", a); w.Code != 403 {
			t.Errorf("restore without the key: %d", w.Code)
		}
	}
}

func TestPageStaysOnThisComputer(t *testing.T) {
	r := fake(t)
	r.Page = "0.0.0.0:0"
	if _, err := r.Listen(); err == nil {
		t.Error("the page must not open to the network")
	}
}

func TestSettings(t *testing.T) {
	try := func(kv ...string) error {
		for i := 0; i < len(kv); i += 2 {
			t.Setenv(kv[i], kv[i+1])
		}
		c := Default(t.TempDir())
		return c.FromEnv()
	}
	if err := try("LM_ALERTS", "send"); err == nil {
		t.Error("sending to nobody must be an error")
	}
	if err := try("LM_ALERT_WEBHOOK", "http://hooks.example/x"); err == nil {
		t.Error("alerts must not go out unencrypted")
	}
	if err := try("LM_ALERT_WEBHOOK", "https://hooks.example/x"); err != nil {
		t.Error(err)
	}
	if err := try("LM_ALIVE_URL", "http://monitor.example/x"); err == nil {
		t.Error("the outside monitor must be asked over https")
	}
	if err := try("LM_ALIVE_URL", "https://monitor.example/x"); err != nil {
		t.Error(err)
	}
	dir := t.TempDir()
	if err := try("LM_DIR", dir, "LM_BACKUP_COPY_DIR", filepath.Join(dir, "copies")); err == nil {
		t.Error("a second copy on the same spot protects nothing")
	}
	if err := try("LM_DIR", dir, "LM_BACKUP_COPY_DIR", dir+"-other"); err != nil {
		t.Error(err)
	}
	if err := try("LM_BACKUP_EVERY", "daily"); err == nil {
		t.Error("a time that makes no sense must be an error")
	}
}

func TestPartsGetOnlyWhatTheyNeed(t *testing.T) {
	t.Setenv("LM_ALERT_WEBHOOK", "https://hooks.example/zebra")
	t.Setenv("LM_SMTP_PASSWORD", "zebra")
	q := parts1("core")
	env := strings.Join(partEnv(q, 8100, "postgres://a:b@127.0.0.1:5439/lm_core?sslmode=disable", "/data", map[string]string{"core-worker": "http://127.0.0.1:8101"}), "\n")
	if strings.Contains(env, "zebra") {
		t.Error("a part was given our own secrets")
	}
	for _, want := range []string{"DATABASE_URL=postgres://a:b@", "PORT=8100", "ADDR=127.0.0.1:8100", "PGDATABASE=lm_core", "CORE_WORKER_URL=http://127.0.0.1:8101", "MINE=8100-lm"} {
		if !strings.Contains(env, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func parts1(name string) (p parts.Process) {
	p.Name, p.Env = name, map[string]string{"MINE": "{port}-lm"}
	return p
}

func TestPortsInARow(t *testing.T) {
	taken := map[int]bool{38102: true}
	a, err := freePort(38100, 1, taken)
	if err != nil {
		t.Fatal(err)
	}
	b, err := freePort(38100, 5, taken)
	if err != nil {
		t.Fatal(err)
	}
	c, err := freePort(38100, 1, taken)
	if err != nil || b < 38103 || a == c || c == 38102 || (c >= b && c < b+5) {
		t.Fatalf("%d, %d to %d, %d: %v", a, b, b+4, c, err)
	}
}

func TestSettingsBelongToTheRelease(t *testing.T) {
	d := t.TempDir()
	r := &Runner{Config: Config{Repo: d, Settings: filepath.Join(d, "ops", "parts.json")}}
	rel := filepath.Join(d, "releases", "abc")
	if got := r.settings(rel); got != r.Settings {
		t.Errorf("a release without settings of its own reads %s", got)
	}
	its := filepath.Join(rel, "src", "ops", "parts.json")
	if err := os.MkdirAll(filepath.Dir(its), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(its, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.settings(rel); got != its {
		t.Errorf("it reads %s and not its own", got)
	}
	r.Settings = filepath.Join(t.TempDir(), "elsewhere.json") // set on purpose
	if got := r.settings(rel); got != r.Settings {
		t.Errorf("settings kept elsewhere were passed over for %s", got)
	}
}
