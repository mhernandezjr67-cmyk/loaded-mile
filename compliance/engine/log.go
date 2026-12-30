package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Entry is one line of log.jsonl. Each line ends with the SHA-256 of itself, and
// carries the hash of the line before it. Changing, removing or moving any line
// breaks every hash after it.
type Entry struct {
	Seq      int64           `json:"seq"`
	At       string          `json:"at"`
	Who      string          `json:"who"` // software:NAME or person:ID
	Action   string          `json:"action"`
	AgencyID string          `json:"agency_id,omitempty"`
	TripID   string          `json:"trip_id,omitempty"`
	ClaimID  string          `json:"claim_id,omitempty"`
	Ref      string          `json:"ref,omitempty"`
	Data     json.RawMessage `json:"data"`
	Prev     string          `json:"prev"`
	Hash     string          `json:"hash,omitempty"`
}

const (
	logName  = "log.jsonl"
	firstRef = "0000000000000000000000000000000000000000000000000000000000000000"
	tailSize = len(`,"hash":""}`) + 64
)

// seal writes the entry as one line. The hash covers every byte of the line up
// to the comma before "hash", plus a closing brace.
func (e *Entry) seal() []byte {
	e.Hash = ""
	body := toJSON(e)
	e.Hash = sum(body)
	return append(body[:len(body)-1], `,"hash":"`+e.Hash+"\"}\n"...)
}

// Break says where the log stops being trustworthy.
type Break struct {
	Line int64  `json:"line"`
	Why  string `json:"why"`
}

func (b *Break) Error() string {
	return fmt.Sprintf("the log is broken at line %d: %s", b.Line, b.Why)
}

// readLog checks every line and hands the good ones to use. tail is what follows
// the last line break, which is a line that never finished being written.
func readLog(raw []byte, use func(Entry) error) (last Entry, tail []byte, err error) {
	last.Hash = firstRef
	for n := int64(1); len(raw) > 0; n++ {
		i := bytes.IndexByte(raw, '\n')
		if i < 0 {
			return last, raw, nil
		}
		line := raw[:i]
		raw = raw[i+1:]
		var e Entry
		if len(line) < tailSize || json.Unmarshal(line, &e) != nil {
			return last, nil, &Break{n, "it is not a log line"}
		}
		body := append(append([]byte{}, line[:len(line)-tailSize]...), '}')
		switch {
		case sum(body) != e.Hash || !bytes.HasSuffix(line, []byte(`,"hash":"`+e.Hash+`"}`)):
			return last, nil, &Break{n, "its text was changed after it was written"}
		case e.Prev != last.Hash || e.Seq != last.Seq+1:
			return last, nil, &Break{n, "a line before it was removed, added or moved"}
		}
		if use != nil {
			if err := use(e); err != nil {
				return last, nil, &Break{n, err.Error()}
			}
		}
		last = e
	}
	return last, nil, nil
}

// Checkpoint is a copy of the newest hash. Kept somewhere else, it proves later
// that the log still holds everything it held then.
type Checkpoint struct {
	Seq  int64  `json:"seq"`
	Hash string `json:"hash"`
	At   string `json:"at"`
}

type VerifyIn struct {
	Checkpoints []Checkpoint `json:"checkpoints,omitempty"`
}

type VerifyOut struct {
	OK       bool       `json:"ok"`
	Entries  int64      `json:"entries"`
	Problems []Problem  `json:"problems"`
	Newest   Checkpoint `json:"newest"`
	Limits   string     `json:"limits"`
}

type Problem struct {
	Where string `json:"where"`
	Why   string `json:"why"`
}

// Verify checks the whole log and every stored file the log names. It changes
// nothing, and it works on a log that is too broken to open.
func Verify(dir string, in VerifyIn) (VerifyOut, error) {
	out := VerifyOut{Problems: []Problem{}, Limits: "A hash chain shows any change inside the log. It cannot show that the newest lines were cut off, or that the whole log was rewritten, unless a checkpoint was kept somewhere else and is given here."}
	add := func(where, why string) { out.Problems = append(out.Problems, Problem{where, why}) }
	raw, err := os.ReadFile(filepath.Join(dir, logName))
	if err != nil {
		return out, fmt.Errorf("the log could not be read: %w", err)
	}
	want := map[int64]Checkpoint{}
	for _, c := range in.Checkpoints {
		want[c.Seq] = c
	}
	files := map[string]int64{}
	before := ""
	last, tail, err := readLog(raw, func(e Entry) error {
		if c, ok := want[e.Seq]; ok {
			if c.Hash != e.Hash {
				add(fmt.Sprintf("line %d", e.Seq), "it does not match the checkpoint kept from "+c.At+", so the log was rewritten")
			}
			delete(want, e.Seq)
		}
		if e.At < before {
			add(fmt.Sprintf("line %d", e.Seq), "its time is earlier than the line before it, so the computer's clock was moved")
		}
		before = e.At
		for _, h := range fileRefs(e.Data) {
			if _, ok := files[h]; !ok {
				files[h] = e.Seq
			}
		}
		return nil
	})
	if err != nil {
		var b *Break
		if errors.As(err, &b) {
			add(fmt.Sprintf("line %d", b.Line), b.Why)
		}
	}
	if len(tail) > 0 {
		add("the last line", "it was never finished, which happens when the power fails. The next command sets it aside")
	}
	for seq, c := range want {
		if err == nil {
			add(fmt.Sprintf("line %d", seq), "the checkpoint from "+c.At+" names this line, but the log ends before it")
		}
	}
	for h, seq := range files {
		if _, err := getFile(dir, h); err != nil {
			add(fmt.Sprintf("stored file %s, first named on line %d", h, seq), err.Error())
		}
	}
	out.OK, out.Entries = len(out.Problems) == 0, last.Seq
	out.Newest = Checkpoint{last.Seq, last.Hash, last.At}
	return out, nil
}

// fileRefs finds the stored files an entry names: every field called "file", or
// ending in "_file", at any depth.
func fileRefs(data json.RawMessage) []string {
	if !bytes.Contains(data, []byte(`file":"`)) {
		return nil
	}
	var v any
	if json.Unmarshal(data, &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if s, ok := c.(string); ok && (k == "file" || strings.HasSuffix(k, "_file")) && len(s) == 64 {
					out = append(out, s)
				}
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(v)
	return out
}

func filePath(dir, hash string) string { return filepath.Join(dir, "files", hash[:2], hash) }

// getFile reads a stored file and proves it is still the one that was stored.
func getFile(dir, hash string) ([]byte, error) {
	if len(hash) != 64 || strings.Trim(hash, "0123456789abcdef") != "" {
		return nil, errors.New("this is not the name of a stored file")
	}
	b, err := os.ReadFile(filePath(dir, hash))
	if err != nil {
		return nil, errors.New("the stored file is missing")
	}
	if sum(b) != hash {
		return nil, errors.New("the stored file was changed")
	}
	return b, nil
}

// putFile stores bytes under their own hash, so nothing stored is ever replaced.
func putFile(dir string, b []byte) (string, error) {
	hash := sum(b)
	path := filePath(dir, hash)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return hash, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return hash, writeWhole(path, b)
}

// writeWhole never leaves half a file under the final name.
func writeWhole(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "part-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // already gone when the rename worked
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (b *Book) now() string { return b.clock().UTC().Format("2006-01-02T15:04:05.000Z") }

var systemClock = time.Now
