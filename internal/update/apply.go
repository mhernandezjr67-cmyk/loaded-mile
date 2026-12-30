package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// A running program cannot replace itself on Windows, so a copy of the version
// that already works does it: wait for the app to close, swap the file, start
// the new version, and put the old one back if the new one does not come up.

// FinishFlag starts a copy of the app as that helper instead of as a window.
const FinishFlag = "--finish-update"

const (
	planFile    = "plan.json"
	healthyFile = "healthy"
	resultFile  = "result.json"
	skipFile    = "skip"
)

// Plan is what the helper needs to know.
type Plan struct {
	Target   string `json:"target"`
	New      string `json:"new"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Previous string `json:"previous"`
	From     string `json:"from"`
	Version  string `json:"version"`
}

// Result tells the next start that an update did not take.
type Result struct {
	Version string `json:"version"`
	Reason  string `json:"reason"`
}

// ErrFolder means the app sits somewhere it may not be replaced.
var ErrFolder = errors.New("this folder does not allow changes")

// Install checks the download once more, keeps a copy of the working version
// and starts the helper. The caller must then close the app.
func Install(target, current, dir string, m *Manifest, newPath string) error {
	if err := Matches(newPath, m.Size, m.SHA256); err != nil {
		return err
	}
	probe, err := os.CreateTemp(filepath.Dir(target), ".lm-*")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrFolder, err)
	}
	probe.Close()
	os.Remove(probe.Name())

	p := Plan{Target: target, New: newPath, Size: m.Size, SHA256: m.SHA256, From: current, Version: m.Version,
		Previous: filepath.Join(dir, "previous-"+current+".exe")}
	if err := copyFile(target, p.Previous); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	plan := filepath.Join(dir, planFile)
	if err := os.WriteFile(plan, b, 0o600); err != nil {
		return err
	}
	cmd := exec.Command(p.Previous, FinishFlag, plan)
	cmd.Dir = dir
	// The helper reads until this pipe closes, which happens only when the app is truly gone.
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	holdOpen = pipe
	return cmd.Start()
}

// holdOpen keeps the pipe from being closed early by the garbage collector.
var holdOpen io.Closer

// Timing is separate so tests do not wait.
type Timing struct{ Close, Healthy, Retry time.Duration }

// Normal waits long enough for a slow office computer.
var Normal = Timing{Close: time.Minute, Healthy: 2 * time.Minute, Retry: 500 * time.Millisecond}

// Finish is the helper's whole job.
func Finish(planPath string, closed io.Reader, t Timing) error {
	dir := filepath.Dir(planPath)
	b, err := os.ReadFile(planPath)
	if err != nil {
		return err
	}
	var p Plan
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	fail := func(reason string, restart bool) error {
		r, _ := json.Marshal(Result{p.Version, reason})
		os.WriteFile(filepath.Join(dir, resultFile), r, 0o600)
		os.WriteFile(filepath.Join(dir, skipFile), []byte(p.Version), 0o600)
		if restart {
			start(p.Target)
		}
		return errors.New(reason)
	}

	gone := make(chan struct{})
	go func() { io.Copy(io.Discard, closed); close(gone) }()
	select {
	case <-gone:
	case <-time.After(t.Close):
		return fail("the app did not close", false)
	}

	if err := Matches(p.New, p.Size, p.SHA256); err != nil {
		return fail("the download changed after it was checked", true)
	}
	if err := swap(p.New, p.Target, t.Retry); err != nil {
		return fail("Windows would not replace the app file", true)
	}
	healthy := filepath.Join(dir, healthyFile)
	os.Remove(healthy)
	cmd, err := start(p.Target)
	if err == nil {
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		if waitHealthy(healthy, p.Version, done, t) {
			return nil
		}
		cmd.Process.Kill()
		<-done
	}
	if err := swap(p.Previous, p.Target, t.Retry); err != nil {
		return fail("the new version did not start, and Windows would not put the old one back", false)
	}
	return fail("the new version did not start", true)
}

func waitHealthy(path, version string, done <-chan struct{}, t Timing) bool {
	ok := func() bool { b, err := os.ReadFile(path); return err == nil && string(b) == version }
	limit := time.After(t.Healthy)
	for {
		select {
		case <-done:
			return ok()
		case <-limit:
			return ok()
		case <-time.After(t.Retry / 2):
			if ok() {
				return true
			}
		}
	}
}

func start(path string) (*exec.Cmd, error) {
	cmd := exec.Command(path)
	cmd.Dir = filepath.Dir(path)
	return cmd, cmd.Start()
}

// swap copies next to the target and renames over it, so a power cut leaves
// either the old file or the new one, never half of one. Virus scanners hold
// new files open for a moment, hence the retries.
func swap(from, target string, wait time.Duration) error {
	tmp := target + ".new"
	defer os.Remove(tmp)
	if err := copyFile(from, tmp); err != nil {
		return err
	}
	var err error
	for range 40 {
		if err = os.Rename(tmp, target); err == nil {
			return nil
		}
		time.Sleep(wait)
	}
	return err
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	return err
}

// Healthy is called once the first screen is drawn.
func Healthy(dir, version string) {
	if os.MkdirAll(dir, 0o700) == nil {
		os.WriteFile(filepath.Join(dir, healthyFile), []byte(version), 0o600)
	}
}

// LastFailure returns, once, why the last update did not take.
func LastFailure(dir string) *Result {
	path := filepath.Join(dir, resultFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	os.Remove(path)
	var r Result
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

// Skipped is the version that failed here before. It is not offered again by
// itself, so a bad release cannot trap anyone in a loop.
func Skipped(dir string) string { b, _ := os.ReadFile(filepath.Join(dir, skipFile)); return string(b) }

// Forget lets a skipped version be tried again.
func Forget(dir string) { os.Remove(filepath.Join(dir, skipFile)) }

// Tidy clears old downloads and helpers. It keeps the skip note.
func Tidy(dir string) {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if n := e.Name(); n != skipFile && n != resultFile && !e.IsDir() {
			os.Remove(filepath.Join(dir, n))
		}
	}
}
