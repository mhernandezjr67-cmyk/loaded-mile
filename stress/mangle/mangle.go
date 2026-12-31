// Package mangle breaks good files the way real ones break, and holds the
// software to rules that must be true whatever goes in.
//
// This file uses only the standard library and is copied, as it is, next to the
// code under test. That is how code other folders keep internal gets tested
// without changing those folders.
package mangle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Finding is one thing that went wrong. The same thing is written down once.
type Finding struct {
	Target string `json:"target"`
	Kind   string `json:"kind"` // panic, slow, rule
	Sign   string `json:"sign"` // the same for the same fault
	Words  string `json:"words"`
	Seed   uint64 `json:"seed"`
	Input  string `json:"input"` // file with what was fed in
	Times  int    `json:"times"`
}

// Broken is a rule the software did not keep.
type Broken string

func (b Broken) Error() string { return string(b) }

// Break makes one. Words before the first colon are what tells two faults apart.
func Break(format string, a ...any) error { return Broken(fmt.Sprintf(format, a...)) }

// Slow is the longest one input may take.
const Slow = 10 * time.Second

// Loop feeds broken inputs to work until the time is up. make builds an input
// from a random source; work uses it and returns a Broken error when a rule
// does not hold. Any other error is the software saying no, which is fine.
func Loop(t *testing.T, target string, build func(r *rand.Rand) []byte, work func(in []byte) error) {
	t.Helper()
	long := 2 * time.Second
	if d, err := time.ParseDuration(os.Getenv("STRESS_FOR")); err == nil {
		long = d
	}
	seed := uint64(1)
	if n, err := strconv.ParseUint(os.Getenv("STRESS_SEED"), 10, 64); err == nil {
		seed = n
	}
	out := os.Getenv("STRESS_OUT")
	if out == "" {
		out = t.TempDir()
	}
	found := map[string]*Finding{}
	note := func(kind, sign, words string, at uint64, in []byte) {
		f := found[kind+sign]
		if f == nil {
			h := fnv.New32a()
			h.Write([]byte(target + kind + sign))
			f = &Finding{Target: target, Kind: kind, Sign: sign, Words: words, Seed: at, Input: fmt.Sprintf("%s-%08x.in", strings.ReplaceAll(target, "/", "-"), h.Sum32())}
			found[kind+sign] = f
			_ = os.WriteFile(filepath.Join(out, f.Input), in, 0o600)
		}
		f.Times++
	}
	taken, refused, tries := 0, 0, 0
	for end := time.Now().Add(long); time.Now().Before(end); tries++ {
		at := seed*1_000_000_007 + uint64(tries)
		in := build(rand.New(rand.NewPCG(at, 7)))
		type ending struct {
			err         error
			sign, words string
		}
		done := make(chan ending, 1)
		go func() {
			var e ending
			defer func() {
				if p := recover(); p != nil {
					e.sign, e.words = where(debug.Stack()), fmt.Sprint(p)
				}
				done <- e
			}()
			e.err = work(bytes.Clone(in))
		}()
		select {
		case e := <-done:
			var b Broken
			switch {
			case e.sign != "":
				note("panic", e.sign, e.words, at, in)
			case errors.As(e.err, &b):
				head, _, _ := strings.Cut(string(b), ":")
				note("rule", head, string(b), at, in)
			case e.err != nil:
				refused++
			default:
				taken++
			}
		case <-time.After(Slow):
			buf := make([]byte, 1<<20)
			note("slow", where(buf[:runtime.Stack(buf, true)]), "it took more than "+Slow.String(), at, in)
			end = time.Now() // the stuck one cannot be stopped, so this target ends here
		}
	}
	list := []*Finding{}
	for _, f := range found {
		list = append(list, f)
		t.Logf("FOUND %s %s: %s (%d times, seed %d)", f.Kind, f.Sign, f.Words, f.Times, f.Seed)
	}
	slices.SortFunc(list, func(a, b *Finding) int { return b.Times - a.Times })
	raw, _ := json.MarshalIndent(map[string]any{"target": target, "tries": tries, "taken": taken, "refused": refused, "seed": seed, "findings": list}, "", " ")
	if err := os.WriteFile(filepath.Join(out, strings.ReplaceAll(target, "/", "-")+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d tries, %d taken, %d refused, %d faults", target, tries, taken, refused, len(list))
}

var frame = regexp.MustCompile(`(?m)^(loadedmile/[^\s(]+(?:\(\*?\w+\))?[^\s(]*)\([^\n]*\n\t\S*/([\w./-]+\.go):(\d+)`)

// where names the first line of our own code in a stack.
func where(stack []byte) string {
	for _, m := range frame.FindAllSubmatch(stack, -1) {
		if f, file := string(m[1]), string(m[2]); !strings.Contains(f, "zzstress") && !strings.HasPrefix(file, "zzstress") && !strings.Contains(f, "TestStress") {
			return f + " at " + file + ":" + string(m[3])
		}
	}
	return "outside our code"
}

// ---- breaking things ----

var odd = []string{"", " ", "0", "-1", "null", "NaN", "2026-02-30", "0001-01-01", "9999-12-31", "2026-12-31T25:61:00Z", "24:00", "é", "\u0000", "\u202e", "😀", "'", "\"", "<b>", "../../etc/passwd", "a\nb", "a\tb", "~*:^", "1e999", "00000000000", strings.Repeat("A", 300), strings.Repeat("9", 40)}

var numbers = []string{"0", "-1", "1", "2", "0.1", "-0.001", "99999999", "2147483648", "-2147483649", "9007199254740993", "9223372036854775807", "-9223372036854775808", "1e18", "1e308", "0.0000001"}

type spot struct {
	set  func(any)
	drop func()
	now  any
	key  string
}

func spots(v any, set func(any), key string, out *[]spot) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range sorted(x) {
			s := spot{set: func(n any) { x[k] = n }, drop: func() { delete(x, k) }, now: x[k], key: k}
			*out = append(*out, s)
			spots(x[k], s.set, k, out)
		}
	case []any:
		for i := range x {
			s := spot{set: func(n any) { x[i] = n }, now: x[i], key: key}
			*out = append(*out, s)
			spots(x[i], s.set, key, out)
		}
		*out = append(*out, spot{set: set, now: v, key: key})
	}
}

func sorted(m map[string]any) []string {
	k := make([]string, 0, len(m))
	for n := range m {
		k = append(k, n)
	}
	slices.Sort(k)
	return k
}

func one[T any](r *rand.Rand, l []T) T { return l[r.IntN(len(l))] }

var day = regexp.MustCompile(`^\d{4}-\d\d-\d\d`)

// JSON changes a few values of a document and keeps the rest. Most changes are
// small, so the software gets past its first checks.
func JSON(r *rand.Rand, raw []byte) []byte {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return Text(r, raw)
	}
	for range 1 + r.IntN(4) {
		var l []spot
		spots(v, func(n any) { v = n }, "", &l)
		if len(l) == 0 {
			break
		}
		s := one(r, l)
		switch x := s.now.(type) {
		case string:
			if len(x) > 200 { // a file inside the document
				s.set(string(Text(r, []byte(x))))
				break
			}
			switch n := r.IntN(10); {
			case n < 5 && day.MatchString(x): // a real day, a little off
				if t, err := time.Parse(time.DateOnly, x[:10]); err == nil {
					s.set(t.AddDate(0, 0, one(r, []int{-400, -91, -31, -1, 1, 2, 31, 60, 366})).Format(time.DateOnly) + x[10:])
				}
			case n < 7:
				s.set(copyOf(one(r, l).now)) // something from elsewhere in the document
			case n < 9:
				s.set(one(r, odd))
			default:
				s.set(string(Text(r, []byte(x))))
			}
		case json.Number:
			switch r.IntN(4) {
			case 0, 1:
				if n, err := x.Int64(); err == nil {
					s.set(json.Number(strconv.FormatInt(n+one(r, []int64{-1, 1, -100, 100, n, -2 * n}), 10)))
				}
			case 2:
				s.set(json.Number(one(r, numbers)))
			default:
				s.set(x.String())
			}
		case bool:
			s.set(!x)
		case []any:
			switch n := r.IntN(6); {
			case len(x) == 0 || n == 0:
				s.set([]any{})
			case n == 1: // the same thing twice
				s.set(append(slices.Clone(x), copyOf(one(r, x))))
			case n == 2:
				i := r.IntN(len(x))
				s.set(append(slices.Clone(x[:i]), x[i+1:]...))
			case n == 3:
				y := slices.Clone(x)
				r.Shuffle(len(y), func(i, j int) { y[i], y[j] = y[j], y[i] })
				s.set(y)
			case n == 4:
				s.set(nil)
			default:
				s.set(copyOf(one(r, l).now))
			}
		default:
			switch n := r.IntN(4); {
			case n == 0 && s.drop != nil:
				s.drop()
			case n == 1:
				s.set(nil)
			case n == 2:
				s.set(copyOf(one(r, l).now))
			default:
				s.set(map[string]any{})
			}
		}
		if s.drop != nil && r.IntN(12) == 0 {
			s.drop()
		}
		v = copyOf(v) // no value may sit in two places
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	if r.IntN(200) == 0 {
		b = b[:r.IntN(len(b)+1)]
	}
	return b
}

func copyOf(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, y := range x {
			m[k] = copyOf(y)
		}
		return m
	case []any:
		l := make([]any, len(x))
		for i, y := range x {
			l[i] = copyOf(y)
		}
		return l
	}
	return v
}

// Text breaks anything written in lines or segments: X12, CSV, bank files, XML.
func Text(r *rand.Rand, raw []byte) []byte {
	b := bytes.Clone(raw)
	for range 1 + r.IntN(4) {
		if len(b) == 0 {
			return []byte(one(r, odd))
		}
		sep := []byte{'\n'}
		if n := bytes.Count(b, []byte{'~'}); n > bytes.Count(b, sep) {
			sep = []byte{'~'}
		}
		if n := bytes.Count(b, []byte{'\r'}); n > bytes.Count(b, sep) { // HL7
			sep = []byte{'\r'}
		}
		parts := bytes.Split(b, sep)
		i, j := r.IntN(len(parts)), r.IntN(len(parts))
		switch r.IntN(12) {
		case 0:
			b = b[:r.IntN(len(b))]
		case 1:
			parts = append(parts[:i:i], parts[i+1:]...)
			b = bytes.Join(parts, sep)
		case 2:
			parts = slices.Insert(parts, i, parts[j])
			b = bytes.Join(parts, sep)
		case 3:
			parts[i], parts[j] = parts[j], parts[i]
			b = bytes.Join(parts, sep)
		case 4, 5, 6: // one field of one line
			for _, c := range []byte{'*', '|', ',', '\t', '>', ';', '^'} {
				if f := bytes.Split(parts[i], []byte{c}); len(f) > 1 {
					k := r.IntN(len(f))
					switch r.IntN(4) {
					case 0:
						f[k] = nil
					case 1:
						f[k] = f[r.IntN(len(f))]
					case 2:
						f[k] = []byte(one(r, numbers))
					default:
						f[k] = []byte(one(r, odd))
					}
					parts[i] = bytes.Join(f, []byte{c})
					break
				}
			}
			b = bytes.Join(parts, sep)
		case 7:
			b[r.IntN(len(b))] = byte(r.IntN(256))
		case 8:
			k := r.IntN(len(b))
			b = slices.Insert(b, k, []byte(one(r, odd))...)
		case 9: // a digit
			for range 20 {
				if k := r.IntN(len(b)); b[k] >= '0' && b[k] <= '9' {
					b[k] = byte('0' + r.IntN(10))
					break
				}
			}
		case 10:
			k := r.IntN(len(b))
			b = append(b[:k:k], b[min(len(b), k+1+r.IntN(20)):]...)
		default:
			b = append(b, b[r.IntN(len(b)):]...)
		}
	}
	return b
}

var fence = regexp.MustCompile("(?ms)^```json[^\n]*\n(.*?)^```")

// Examples takes the JSON examples out of a README, those that have a field.
func Examples(readme, field string) (out [][]byte) {
	raw, err := os.ReadFile(readme)
	if err != nil {
		return nil
	}
	for _, m := range fence.FindAllSubmatch(raw, -1) {
		if json.Valid(m[1]) && (field == "" || bytes.Contains(m[1], []byte(`"`+field+`"`))) {
			out = append(out, m[1])
		}
	}
	return
}

// Same reports whether two values are the same when written down.
func Same(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// Add adds without wrapping round. ok is false when the sum does not fit.
func Add(a, b int64) (sum int64, ok bool) {
	sum = a + b
	return sum, (sum > a) == (b > 0)
}

// Files reads every file under a folder whose name ends in one of the endings.
func Files(dir string, endings ...string) (out [][]byte) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		for _, e := range endings {
			if strings.HasSuffix(p, e) {
				if raw, err := os.ReadFile(p); err == nil && len(raw) < 1<<20 {
					out = append(out, raw)
				}
				break
			}
		}
		return nil
	})
	return
}
