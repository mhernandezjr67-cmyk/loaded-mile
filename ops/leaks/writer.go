package leaks

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const longestLine = 256 << 10

// Log cleans everything written to it, one line at a time, and keeps the result
// in files that never grow past a set size.
type Log struct {
	Path   string
	Max    int64                // size of one file
	Keep   int                  // older files to keep
	OnLeak func(kinds []string) // told what kind of thing was hidden, never the words

	mu   sync.Mutex
	buf  []byte
	skip bool // inside a line that was too long to keep
	f    *os.File
	size int64
	Lost int64 // lines that could not be written, for example on a full disk
}

// Write never fails: a full disk must not stop the program that is logging.
func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			if !l.skip {
				l.buf = append(l.buf, p...)
			}
			if len(l.buf) > longestLine {
				l.line() // cut, and drop the rest of it
				l.skip = true
			}
			break
		}
		if !l.skip {
			l.buf = append(l.buf, p[:i]...)
			l.line()
		}
		l.skip = false
		p = p[i+1:]
	}
	return n, nil
}

func (l *Log) line() {
	s := string(l.buf)
	l.buf = l.buf[:0]
	cut := ""
	if len(s) > longestLine {
		s, cut = s[:longestLine], " [line cut]"
	}
	clean, kinds := Clean(s)
	if len(kinds) > 0 && l.OnLeak != nil {
		l.OnLeak(kinds)
	}
	l.put(time.Now().UTC().Format("2006-01-02T15:04:05.000Z ") + clean + cut + "\n")
}

func (l *Log) put(s string) {
	if l.f != nil && l.size+int64(len(s)) > l.Max {
		l.f.Close()
		l.f = nil
		for i := l.Keep; i > 0; i-- {
			_ = os.Rename(l.old(i-1), l.old(i))
		}
	}
	if l.f == nil {
		f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			l.Lost++
			return
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			l.Lost++
			return
		}
		l.f, l.size = f, st.Size()
	}
	n, err := l.f.WriteString(s)
	l.size += int64(n)
	if err != nil {
		l.Lost++
	}
}

func (l *Log) old(i int) string {
	if i == 0 {
		return l.Path
	}
	return fmt.Sprintf("%s.%d", l.Path, i)
}

// Trim deletes the older files to make room, and returns the bytes freed.
func (l *Log) Trim() (freed int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := 1; i <= l.Keep; i++ {
		if st, err := os.Stat(l.old(i)); err == nil && os.Remove(l.old(i)) == nil {
			freed += st.Size()
		}
	}
	return freed
}

// Close writes any unfinished line and closes the file.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) > 0 {
		l.line()
	}
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// OpenLog makes a log of up to about 40 MB in all.
func OpenLog(dir, name string) *Log {
	return &Log{Path: filepath.Join(dir, name+".log"), Max: 10 << 20, Keep: 3}
}
