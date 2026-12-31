package alert

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type box struct {
	mu   sync.Mutex
	fail int
	got  []Alert
}

func (b *box) Name() string { return "test" }
func (b *box) Send(_ context.Context, a Alert) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail > 0 {
		b.fail--
		return errors.New("down")
	}
	b.got = append(b.got, a)
	return nil
}

func TestOneProblemOneAlert(t *testing.T) {
	b := &box{fail: 2}
	d := New(filepath.Join(t.TempDir(), "alerts.jsonl"), b)
	d.Remind = 50 * time.Millisecond
	for range 5 {
		d.Raise("part:core", Warning, "core is down", `last line: password=hunter22`)
	}
	d.Raise("part:core", Critical, "core is still down", "")
	d.Raise("part:core", Critical, "core is still down", "")
	time.Sleep(60 * time.Millisecond)
	d.Raise("part:core", Critical, "core is still down", "")
	d.Clear("part:core", "core is back")
	d.Clear("part:core", "core is back")
	if len(d.Open()) != 0 {
		t.Error("still open")
	}
	d.Close()
	var levels []string
	for _, a := range b.got {
		levels = append(levels, string(a.Level))
		if strings.Contains(a.Detail, "hunter22") {
			t.Error("a password went out in an alert")
		}
	}
	if got := strings.Join(levels, " "); got != "warning critical critical over" {
		t.Errorf("sent %s", got)
	}
}

func TestSurvivesAFullDisk(t *testing.T) {
	b := &box{}
	d := New(filepath.Join(t.TempDir(), "no-such-folder", "alerts.jsonl"), b)
	d.Raise("disk", Critical, "The disk is full", "")
	d.Close()
	if len(b.got) != 1 {
		t.Error("the alert must still go out when it cannot be written down")
	}
}

func TestPing(t *testing.T) {
	code := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, _ := io.ReadAll(r.Body); r.Method != "GET" || len(b) > 0 || r.URL.RawQuery != "" {
			t.Errorf("said more than it should: %s %s %s", r.Method, r.URL, b)
		}
		w.WriteHeader(code)
	}))
	if err := Ping(t.Context(), srv.URL+"/secret-key"); err != nil {
		t.Fatal(err)
	}
	code = 404
	if err := Ping(t.Context(), srv.URL+"/secret-key"); err == nil {
		t.Error("a refusal counts as a miss")
	}
	srv.Close()
	if err := Ping(t.Context(), srv.URL+"/secret-key"); err == nil || strings.Contains(err.Error(), "secret-key") {
		t.Errorf("the address holds a key and must not be shown: %v", err)
	}
}
