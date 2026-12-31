package pass

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

// File is the gate's key file. It is read again when a pass does not fit, because
// the gate may start after us or change its key while we run.
type File struct {
	Part, Path string
	mu         sync.Mutex
	keys       Keys
	read       time.Time
}

// FromEnv gives the key file named by LM_ACCESS_KEYS, or nil when there is no gate.
func FromEnv(part string) *File {
	if at := os.Getenv("LM_ACCESS_KEYS"); at != "" {
		return &File{Part: part, Path: at}
	}
	return nil
}

func (f *File) current(again bool) Keys {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys != nil && !again || time.Since(f.read) < time.Second {
		return f.keys
	}
	f.read = time.Now()
	k, err := ReadKeys(f.Path)
	if err != nil {
		// Keep the keys we have. With none, every pass is refused.
		slog.Error("the gate's keys could not be read, so new ones are not known", "part", f.Part, "error", err)
		return f.keys
	}
	f.keys = k
	return k
}

// Who gives the pass on a request, or ErrNoPass.
func (f *File) Who(r *http.Request) (*Pass, error) {
	text := r.Header.Get(Header)
	p, err := Check(text, f.Part, r, f.current(false), time.Now())
	if err != nil && text != "" {
		p, err = Check(text, f.Part, r, f.current(true), time.Now())
	}
	return p, err
}

// Guard is the same as the function Guard, with keys that may come later or change.
func (f *File) Guard(open []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(open, r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		p, err := f.Who(r)
		if err != nil {
			refuse(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), inContext{}, p)))
	})
}

func refuse(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	json.NewEncoder(w).Encode(map[string]string{"code": "no_pass", "error": err.Error()}) //nolint:errcheck // the reader has gone away
}
