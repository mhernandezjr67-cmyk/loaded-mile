// Package official runs the official NEMSIS checks: the public schemas and national
// rules, through tools/check_nemsis.py, which stays running because the rules take
// about a second to get ready.
package official

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Finding is one message from the check.
type Finding struct {
	Rules    string `json:"rules,omitempty"`
	RuleID   string `json:"rule_id,omitempty"`
	Level    string `json:"level,omitempty"`
	Message  string `json:"message"`
	Location string `json:"location,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// Report is what the check found.
type Report struct {
	Kind         string         `json:"kind"`
	Passed       bool           `json:"passed"`
	Structure    []Finding      `json:"structure_errors"`
	Errors       []Finding      `json:"rule_errors"`
	Warnings     []Finding      `json:"rule_warnings"`
	RulesApplied map[string]int `json:"rules_applied"`
	SVRL         []string       `json:"svrl,omitempty"` // the reports as XML, when asked for
}

// ErrNotSetUp says this computer cannot run the official check.
var ErrNotSetUp = errors.New("the official NEMSIS check is not set up on this computer")

// Checker is one running check program. A nil Checker answers ErrNotSetUp.
type Checker struct {
	Command []string // like python3 -I tools/check_nemsis.py --serve
	Dir     string   // where files wait to be checked

	mu   sync.Mutex
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Reader
	errs *tail
	next int
}

// Find looks for the check beside the program, and gives nil when it is not there.
// extra are more rule files, each like EMSDataSet=texas.sch.
func Find(tools string, extra ...string) *Checker {
	script := filepath.Join(tools, "check_nemsis.py")
	for _, p := range []string{script, filepath.Join(tools, "nemsis-files", "XSDs")} {
		if _, err := os.Stat(p); err != nil {
			return nil
		}
	}
	args := []string{"python3", "-I", script, "--serve"}
	for _, e := range extra {
		args = append(args, "--rules", e)
	}
	return &Checker{Command: args}
}

type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 2000 {
		t.b = t.b[len(t.b)-2000:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.TrimSpace(t.b))
}

func (c *Checker) start() error {
	if c.cmd != nil {
		return nil
	}
	cmd := exec.Command(c.Command[0], c.Command[1:]...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	c.errs = &tail{}
	cmd.Stderr = c.errs
	if err := cmd.Start(); err != nil {
		return err
	}
	c.cmd, c.in, c.out = cmd, in, bufio.NewReaderSize(out, 1<<20)
	return nil
}

func (c *Checker) stop() {
	if c.cmd == nil {
		return
	}
	c.in.Close()
	c.cmd.Process.Kill() //nolint:errcheck // it may have ended by itself
	c.cmd.Wait()         //nolint:errcheck // how it ended does not matter
	c.cmd = nil
}

// Close ends the check program.
func (c *Checker) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stop()
}

// Check runs the check on one file. An error means nothing is known about the file.
func (c *Checker) Check(ctx context.Context, file []byte, svrl bool) (*Report, error) {
	if c == nil {
		return nil, ErrNotSetUp
	}
	f, err := os.CreateTemp(c.Dir, "nemsis-check-*.xml")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(file)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.start(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotSetUp, err)
	}
	c.next++
	q, err := json.Marshal(map[string]any{"id": c.next, "file": f.Name(), "svrl": svrl})
	if err != nil {
		return nil, err
	}
	type answer struct {
		line []byte
		err  error
	}
	got := make(chan answer, 1)
	in, out := c.in, c.out
	go func() {
		_, err := in.Write(append(q, '\n'))
		if err == nil {
			var line []byte
			line, err = out.ReadBytes('\n')
			got <- answer{line, err}
			return
		}
		got <- answer{nil, err}
	}()
	limit := time.NewTimer(2 * time.Minute)
	defer limit.Stop()
	select {
	case a := <-got:
		var r struct {
			ID     int     `json:"id"`
			Report *Report `json:"report"`
			Error  string  `json:"error"`
		}
		if a.err != nil {
			c.stop()
			return nil, fmt.Errorf("the official check stopped: %v: %s", a.err, c.errs)
		}
		if err := json.Unmarshal(a.line, &r); err != nil || r.ID != c.next {
			c.stop()
			return nil, fmt.Errorf("the official check gave an answer that makes no sense")
		}
		if r.Report == nil {
			return nil, fmt.Errorf("the official check did not run: %s", r.Error)
		}
		return r.Report, nil
	case <-ctx.Done():
		c.stop()
		return nil, ctx.Err()
	case <-limit.C:
		c.stop()
		return nil, errors.New("the official check took more than two minutes")
	}
}
