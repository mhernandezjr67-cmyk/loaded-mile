// Package edi writes the electronic attachment to a claim (X12 275), and reads what payers send about it:
// the request for papers (277) and the answers to a file (TA1, 999 and 824).
//
// The licensed X12 guides were not read. The layout follows the public companion guides that the README names.
package edi

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Segment is one X12 segment. Segment[0] is its name, Segment[1] its first element.
type Segment []string

// At returns element n, or "" when the segment is shorter.
func (s Segment) At(n int) string {
	if n < len(s) {
		return s[n]
	}
	return ""
}

// File is one interchange, from ISA to IEA.
type File struct {
	Segments  []Segment
	component string
}

// Part returns part n of an element that has parts, counting from 1.
func (f *File) Part(element string, n int) string {
	if p := strings.Split(element, f.component); n <= len(p) {
		return p[n-1]
	}
	return ""
}

// Set is one transaction in a file, from ST to SE, with the group around it.
type Set struct {
	*File
	Body  []Segment // from ST to SE
	Group Segment   // GS
}

func damaged(why string, a ...any) error { return fmt.Errorf("the file is damaged: "+why, a...) }

// Parse reads every interchange in a file. A paper inside a file may hold any character, so its segment
// is cut by the length it states and never by looking for the next separator. A file that is cut short, or whose
// counts do not add up, is refused.
func Parse(raw []byte) ([]*File, error) {
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	var out []*File
	for {
		raw = bytes.TrimLeft(raw, " \t\r\n")
		if len(raw) == 0 && len(out) > 0 {
			return out, nil
		}
		if len(raw) < 106 || string(raw[:3]) != "ISA" {
			if len(out) > 0 {
				return nil, damaged("something that is not X12 follows after the end")
			}
			return nil, errors.New("this is not an X12 file: it does not start with a full ISA segment")
		}
		elem, comp, end := raw[3], raw[104], raw[105]
		if bytes.Count(raw[:105], []byte{elem}) != 16 || raw[103] != elem {
			return nil, errors.New("this is not an X12 file: its ISA segment is damaged")
		}
		if elem == end || elem == comp || comp == end {
			return nil, errors.New("this is not an X12 file: two of its separators are the same")
		}
		f := &File{component: string(comp)}
		for done := false; !done; {
			raw = bytes.TrimLeft(raw, "\r\n")
			if len(raw) == 0 {
				return nil, damaged("it is cut off before the end")
			}
			s, rest, err := next(raw, elem, end)
			if err != nil {
				return nil, err
			}
			f.Segments, raw = append(f.Segments, s), rest
			if len(f.Segments) > 1 && s[0] == "ISA" {
				return nil, damaged("a second one starts before the first one ends")
			}
			done = s[0] == "IEA"
		}
		if _, err := f.Sets(); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
}

// next cuts one segment off. BIN and BDS say how long the data in them is.
func next(raw []byte, elem, end byte) (Segment, []byte, error) {
	size := map[string]int{"BIN": 1, "BDS": 2} // the element that holds the length. The data follows it
	head, _, _ := bytes.Cut(raw[:min(len(raw), 4)], []byte{elem})
	if at := size[string(head)]; at > 0 {
		parts := bytes.SplitN(raw[:min(len(raw), 64)], []byte{elem}, at+2)
		if len(parts) < at+2 {
			return nil, nil, damaged("a paper in it has no length")
		}
		n, err := strconv.Atoi(string(parts[at]))
		if err != nil || n < 0 {
			return nil, nil, damaged("a paper in it has the length %q", parts[at])
		}
		from := 0
		s := Segment{}
		for _, p := range parts[:at+1] {
			s, from = append(s, string(p)), from+len(p)+1
		}
		if n >= len(raw)-from || raw[from+n] != end {
			return nil, nil, damaged("a paper in it is not as long as the file says")
		}
		return append(s, string(raw[from:from+n])), raw[from+n+1:], nil
	}
	line, rest, ok := bytes.Cut(raw, []byte{end})
	if !ok {
		return nil, nil, damaged("it is cut off in the middle of a segment")
	}
	return strings.Split(string(line), string(elem)), rest, nil
}

// Sets checks the counts and control numbers, and returns the transactions.
func (f *File) Sets() ([]Set, error) {
	var out []Set
	var gs Segment
	st, sets, groups := -1, 0, 0
	isa, last := f.Segments[0], f.Segments[len(f.Segments)-1]
	same := func(a, b string) bool { return strings.TrimLeft(a, "0 ") == strings.TrimLeft(b, "0 ") }
	for i, s := range f.Segments {
		switch s[0] {
		case "GS":
			if gs != nil {
				return nil, damaged("a group starts before the last one ends")
			}
			gs, sets = s, 0
			groups++
		case "GE":
			if gs == nil || st >= 0 || !same(s.At(2), gs.At(6)) || s.At(1) != strconv.Itoa(sets) {
				return nil, damaged("the count or number at the end of a group is wrong")
			}
			gs = nil
		case "ST":
			if gs == nil || st >= 0 {
				return nil, damaged("a transaction starts where none can")
			}
			st = i
			sets++
		case "SE":
			if st < 0 || s.At(1) != strconv.Itoa(i-st+1) || s.At(2) != f.Segments[st].At(2) {
				return nil, damaged("the count or number at the end of a transaction is wrong")
			}
			out = append(out, Set{f, f.Segments[st : i+1], gs})
			st = -1
		case "ISA", "IEA", "TA1":
		default:
			if st < 0 {
				return nil, damaged("%q stands outside every transaction", s[0])
			}
		}
	}
	if gs != nil || st >= 0 || !same(last.At(2), isa.At(13)) || last.At(1) != strconv.Itoa(groups) {
		return nil, damaged("the count or number at its end is wrong")
	}
	return out, nil
}

// day turns an X12 date (20261231, or a range) into YYYY-MM-DD twice. Anything else gives "".
func day(kind, s string) (from, to string) {
	one := func(s string) string {
		if len(s) == 12 { // with the time
			s = s[:8]
		}
		if len(s) != 8 || strings.Trim(s, "0123456789") != "" {
			return ""
		}
		return s[:4] + "-" + s[4:6] + "-" + s[6:]
	}
	if a, b, ok := strings.Cut(s, "-"); ok && kind == "RD8" {
		if one(a) == "" || one(b) == "" {
			return "", ""
		}
		return one(a), one(b)
	}
	return one(s), one(s)
}

func compact(iso string) string { return strings.ReplaceAll(iso, "-", "") }

// writer builds a file with ~ * : ^ as its separators.
type writer struct {
	b     bytes.Buffer
	count int
	err   error
}

func (w *writer) fail(format string, a ...any) {
	if w.err == nil {
		w.err = fmt.Errorf(format, a...)
	}
}

func (w *writer) seg(parts ...string) {
	for len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	w.b.WriteString(strings.Join(parts, "*"))
	w.b.WriteByte('~')
	w.count++
}

var folded = strings.NewReplacer("Á", "A", "À", "A", "Â", "A", "Ä", "A", "Ã", "A", "É", "E", "È", "E", "Ê", "E", "Ë", "E", "Í", "I", "Ì", "I", "Î", "I", "Ï", "I",
	"Ó", "O", "Ò", "O", "Ô", "O", "Ö", "O", "Õ", "O", "Ú", "U", "Ù", "U", "Û", "U", "Ü", "U", "Ñ", "N", "Ç", "C", "’", "'", "–", "-")

// text prepares a value: capitals, accented letters written plainly, and nothing that could break the file.
func (w *writer) text(what, s string, most int) string {
	s = folded.Replace(strings.ToUpper(strings.Join(strings.Fields(s), " ")))
	if s == "" {
		w.fail("the %s is empty", what)
	}
	if len(s) > most {
		w.fail("the %s is longer than %d characters", what, most)
	}
	return w.id(what, s)
}

// id is for numbers and codes that must go out exactly as they are.
func (w *writer) id(what, s string) string {
	if i := strings.IndexFunc(s, func(c rune) bool {
		return !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune(" .,'-&/()#+=;!\"?%@_", c))
	}); i >= 0 {
		w.fail("the %s has a character that such a file cannot carry: %q", what, []rune(s[i:])[0])
	}
	return s
}

func oneOf(s string, list ...string) bool { return slices.Contains(list, s) }
