// Package desk asks the billing office what holds up claims, keeps the answers,
// and puts them on the trips so that the engine can go on.
package desk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"loadedmile/claims/engine"
)

// Answer is one answer a person gave.
type Answer struct {
	AnswerID   string      `json:"answer_id"`
	QuestionID string      `json:"question_id"`
	What       string      `json:"what"`
	AgencyID   string      `json:"agency_id"`
	TripIDs    []string    `json:"trip_ids,omitempty"`
	PayerID    string      `json:"office_ally_payer_id,omitempty"`
	PayerName  string      `json:"payer_name,omitempty"`
	Value      Value       `json:"value"`
	Basis      string      `json:"basis"`
	From       engine.Date `json:"from,omitempty"` // for a plan's term: the first and last trip date it covers
	To         engine.Date `json:"to,omitempty"`
	AnsweredBy string      `json:"answered_by"`
	UserID     string      `json:"user_id,omitempty"`
	AnsweredOn engine.Date `json:"answered_on"`
	At         string      `json:"at"`

	Withdrawn *Withdrawal `json:"withdrawn,omitempty"`
}

// Value is what was answered. Which part is used depends on the question.
type Value struct {
	Yes   *bool            `json:"yes,omitempty"`
	Days  int              `json:"days,omitempty"`
	Text  string           `json:"text,omitempty"`
	Miles *engine.Quantity `json:"loaded_miles,omitempty"`
	Keep  string           `json:"keep_trip_id,omitempty"` // one trip was entered twice: the one that stays
}

// Withdrawal takes an answer back. The answer stays in the file.
type Withdrawal struct {
	By     string `json:"by"`
	UserID string `json:"user_id,omitempty"`
	At     string `json:"at"`
	Why    string `json:"why"`
}

// line is one line of the file.
type line struct {
	Answer   *Answer     `json:"answer,omitempty"`
	Withdraw string      `json:"withdraw,omitempty"` // answer_id
	Taken    *Withdrawal `json:"taken_back,omitempty"`
}

// Answers is the file of answers. Lines are only added.
type Answers struct {
	List []*Answer // oldest first

	path, lock string
	f          *os.File
	byID       map[string]*Answer
}

// ReadAnswers reads the file without holding it, so a send can use the answers
// while the screen is open. A missing file has no answers.
func ReadAnswers(path string) (*Answers, error) {
	a, _, err := read(path)
	return a, err
}

func read(path string) (*Answers, int, error) {
	a := &Answers{path: path, byID: map[string]*Answer{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	// The last line has no end when a crash or a running save cut it. It was
	// never confirmed to anyone, so it does not count.
	whole := bytes.LastIndexByte(raw, '\n') + 1
	for n, l := range bytes.Split(raw[:whole], []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		var x line
		if err := json.Unmarshal(l, &x); err != nil {
			return nil, 0, fmt.Errorf("line %d of %s cannot be read: %w", n+1, path, err)
		}
		if err := a.take(x); err != nil {
			return nil, 0, fmt.Errorf("line %d of %s: %w", n+1, path, err)
		}
	}
	return a, whole, nil
}

func (a *Answers) take(x line) error {
	switch {
	case x.Answer != nil && x.Answer.AnswerID != "" && a.byID[x.Answer.AnswerID] == nil:
		a.byID[x.Answer.AnswerID] = x.Answer
		a.List = append(a.List, x.Answer)
	case x.Withdraw != "" && x.Taken != nil && a.byID[x.Withdraw] != nil:
		a.byID[x.Withdraw].Withdrawn = x.Taken
	default:
		return errors.New("it is neither a new answer nor the withdrawal of one")
	}
	return nil
}

// OpenAnswers reads the file and keeps it for adding. One screen at a time.
func OpenAnswers(path string) (*Answers, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock := path + ".lock"
	if err := hold(lock); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("another screen is using %s. If none is, delete %s and try again", path, lock)
		}
		return nil, err
	}
	a, whole, err := read(path)
	if err == nil {
		a.lock = lock
		a.f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	}
	if err == nil {
		if err = a.f.Truncate(int64(whole)); err == nil {
			_, err = a.f.Seek(int64(whole), 0)
		}
	}
	if err != nil {
		os.Remove(lock)
		return nil, err
	}
	held[lock] = true
	return a, nil
}

var held = map[string]bool{} // the locks of this program, which opens one at a time

// hold makes the lock file. One left behind by a program that died does not count.
func hold(lock string) error {
	for range 2 {
		l, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = fmt.Fprint(l, os.Getpid())
			return errors.Join(err, l.Close())
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		raw, _ := os.ReadFile(lock)
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || (pid != os.Getpid() && running(pid)) || (pid == os.Getpid() && held[lock]) {
			return os.ErrExist
		}
		if err := os.Remove(lock); err != nil {
			return err
		}
	}
	return os.ErrExist
}

func running(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return true // FindProcess already failed when there is none
	}
	// Inside a container a dead program can stay listed until its parent looks.
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		if i := bytes.LastIndexByte(raw, ')'); i > 0 && len(raw) > i+2 && raw[i+2] == 'Z' {
			return false
		}
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, os.ErrPermission)
}

// Close lets the next screen in.
func (a *Answers) Close() {
	if a.f != nil {
		a.f.Close()
		os.Remove(a.lock)
		delete(held, a.lock)
		a.f = nil
	}
}

// add writes a line to the disk before anything believes it.
func (a *Answers) add(x line) error {
	if a.f == nil {
		return errors.New("the answers were opened for reading only")
	}
	raw, err := json.Marshal(x)
	if err != nil {
		return err
	}
	at, err := a.f.Seek(0, 1)
	if err != nil {
		return err
	}
	if _, err = a.f.Write(append(raw, '\n')); err == nil {
		err = a.f.Sync()
	}
	if err != nil { // leave no half line in front of the next one
		a.f.Truncate(at)
		a.f.Seek(at, 0)
		return fmt.Errorf("the answer was not saved: %w", err)
	}
	return a.take(x)
}

// current is the newest answer to a question that nobody took back.
func (a *Answers) current(questionID string) *Answer {
	for i := len(a.List) - 1; i >= 0; i-- {
		if x := a.List[i]; x.QuestionID == questionID && x.Withdrawn == nil {
			return x
		}
	}
	return nil
}

// standing lists the answers that count: the newest one to each question.
func (a *Answers) standing() []*Answer {
	out, seen := []*Answer{}, map[string]bool{}
	for i := len(a.List) - 1; i >= 0; i-- {
		if x := a.List[i]; x.Withdrawn == nil && !seen[x.QuestionID+string(x.From)] {
			seen[x.QuestionID+string(x.From)] = true
			out = append(out, x)
		}
	}
	return out
}
