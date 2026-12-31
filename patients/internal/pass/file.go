package pass

import (
	"log/slog"
	"net/http"
	"os"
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
