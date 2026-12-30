// Package x12 writes 837P claim files and reads the replies to them.
//
// The layout follows CMS Transmittal 1947 (the 837P 005010X222A1 edit list) and
// Office Ally's 837P companion guide. The licensed X12 guide was not read.
package x12

import (
	"fmt"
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

// File is a parsed interchange.
type File struct {
	Segments  []Segment
	Component string // splits an element into parts
	Repeat    string
}

// Part returns one part of a composite element, counting from 1.
func (f *File) Part(element string, n int) string {
	p := strings.Split(element, f.Component)
	if n <= len(p) {
		return p[n-1]
	}
	return ""
}

// Parse reads one interchange. It takes its separators from the ISA segment and
// refuses a file that is cut short or whose counts do not add up, because a
// damaged reply must never be mistaken for good news.
func Parse(raw []byte) (*File, error) {
	s := strings.TrimPrefix(string(raw), "\ufeff")
	s = strings.TrimSpace(s)
	if len(s) < 106 || !strings.HasPrefix(s, "ISA") {
		return nil, fmt.Errorf("this is not an X12 file: it does not start with a full ISA segment")
	}
	elem, comp, end := s[3:4], s[104:105], s[105:106]
	if strings.Count(s[:105], elem) != 16 {
		return nil, fmt.Errorf("the ISA segment is damaged")
	}
	f := &File{Component: comp, Repeat: s[82:83]}
	if !strings.HasSuffix(s, end) {
		return nil, fmt.Errorf("the file is cut off in the middle of a segment")
	}
	for _, line := range strings.Split(strings.TrimSuffix(s, end), end) {
		line = strings.Trim(line, "\r\n")
		if line == "" {
			continue
		}
		f.Segments = append(f.Segments, strings.Split(line, elem))
	}
	return f, f.envelope()
}

func (f *File) envelope() error {
	var isa, gs, st Segment
	groups, sets, count, done := 0, 0, 0, false
	bad := func(why string, a ...any) error { return fmt.Errorf("the file is damaged: "+why, a...) }
	for i, s := range f.Segments {
		if done {
			return bad("there is more after the end")
		}
		count++
		switch s[0] {
		case "ISA":
			if i != 0 {
				return bad("a second ISA appears")
			}
			isa = s
		case "GS":
			if gs != nil || st != nil {
				return bad("a group starts inside another")
			}
			gs, sets = s, 0
			groups++
		case "ST":
			if gs == nil || st != nil {
				return bad("a transaction starts in the wrong place")
			}
			st, count = s, 1
			sets++
		case "SE":
			if st == nil || s.At(2) != st.At(2) || s.At(1) != fmt.Sprint(count) {
				return bad("transaction %s does not close correctly", s.At(2))
			}
			st = nil
		case "GE":
			if gs == nil || st != nil || s.At(2) != gs.At(6) || s.At(1) != fmt.Sprint(sets) {
				return bad("group %s does not close correctly", s.At(2))
			}
			gs = nil
		case "IEA":
			if gs != nil || st != nil || s.At(2) != isa.At(13) || s.At(1) != fmt.Sprint(groups) {
				return bad("the interchange does not close correctly")
			}
			done = true
		default:
			if st == nil && s[0] != "TA1" {
				return bad("%s appears outside a transaction", s[0])
			}
		}
	}
	if !done {
		return bad("the end is missing")
	}
	return nil
}

// Transactions splits the file into its ST to SE blocks, each with its GS.
type Transaction struct {
	Group    Segment
	Segments []Segment // from ST to SE
}

func (f *File) Transactions() []Transaction {
	out := []Transaction{}
	var gs Segment
	start := 0
	for i, s := range f.Segments {
		switch s[0] {
		case "GS":
			gs = s
		case "ST":
			start = i
		case "SE":
			out = append(out, Transaction{gs, f.Segments[start : i+1]})
		}
	}
	return out
}
