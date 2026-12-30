// Package x12 reads 835 payment files. It never gives up on a whole file
// because one part is bad: every problem is written down next to the part it
// belongs to, and everything that can be read is returned.
package x12

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Cents is money. Whole cents only, never a float.
type Cents int64

func (c Cents) String() string {
	s, v := "", int64(c)
	if v < 0 {
		s, v = "-", -v
	}
	whole := fmt.Sprint(v / 100)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", s, whole, v%100)
}

const maxDigits = 12 // just under ten billion dollars; more than that is a damaged file

// ParseMoney turns an X12 decimal into whole cents. It refuses anything that
// would need rounding, because a payment file has no business sending it.
func ParseMoney(s string) (Cents, error) {
	n, err := parseDecimal(s, 2)
	return Cents(n), err
}

// ParseThousandths reads a quantity such as 12.3 miles as 12300.
func ParseThousandths(s string) (int64, error) { return parseDecimal(s, 3) }

func parseDecimal(s string, places int) (int64, error) {
	t := strings.TrimSpace(s)
	neg := strings.HasPrefix(t, "-")
	t = strings.TrimPrefix(t, "-")
	whole, frac, _ := strings.Cut(t, ".")
	if whole == "" && frac == "" {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	for len(frac) > places && frac[len(frac)-1] == '0' {
		frac = frac[:len(frac)-1]
	}
	if len(frac) > places {
		return 0, fmt.Errorf("%q has more than %d decimal places", s, places)
	}
	frac += strings.Repeat("0", places-len(frac))
	digits := strings.TrimLeft(whole+frac, "0")
	if len(digits) > maxDigits {
		return 0, fmt.Errorf("%q is too large", s)
	}
	var n int64
	for _, c := range []byte(digits) {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%q is not a number", s)
		}
		n = n*10 + int64(c-'0')
	}
	if neg {
		n = -n
	}
	return n, nil
}

// ParseDate turns CCYYMMDD into YYYY-MM-DD.
func ParseDate(s string) (string, error) {
	t, err := time.Parse("20060102", strings.TrimSpace(s))
	if err != nil {
		return "", fmt.Errorf("%q is not a date", s)
	}
	return t.Format("2006-01-02"), nil
}

// Segment is one X12 segment already cut into elements. Element 0 is its name.
type Segment struct {
	El  []string
	sub byte
}

// Get returns element i, or "" when the segment is shorter than that.
func (s Segment) Get(i int) string {
	if i < len(s.El) {
		return strings.TrimSpace(s.El[i])
	}
	return ""
}

// Parts cuts a composite element such as HC:A0428:RJ.
func (s Segment) Parts(i int) []string {
	v := s.Get(i)
	if v == "" {
		return nil
	}
	p := strings.Split(v, string(s.sub))
	for j := range p {
		p[j] = strings.TrimSpace(p[j])
	}
	return p
}

type interchange struct {
	segs []Segment
	cut  bool // the data stopped in the middle of a segment
}

var errNotX12 = errors.New("not an X12 file")

// split cuts raw bytes into interchanges, reading each one's own separators
// from its ISA header.
func split(raw []byte) ([]interchange, []string, error) {
	var out []interchange
	var notes []string
	b := bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil, errors.New("the file is empty")
	}
	for {
		at := bytes.Index(b, []byte("ISA"))
		if at < 0 {
			if len(out) == 0 {
				return nil, nil, fmt.Errorf("%w: no ISA header (%s)", errNotX12, looksLike(b))
			}
			if len(bytes.TrimSpace(b)) > 0 {
				notes = append(notes, "there is extra data after the end of the file")
			}
			return out, notes, nil
		}
		if junk := bytes.TrimSpace(b[:at]); len(junk) > 0 {
			notes = append(notes, fmt.Sprintf("%d stray characters before an ISA header", len(junk)))
		}
		b = b[at:]
		el, sub, term, err := separators(b)
		if err != nil {
			if len(out) == 0 {
				return nil, notes, err
			}
			return out, append(notes, err.Error()), nil
		}
		ic := interchange{cut: true}
		for len(b) > 0 {
			end := bytes.IndexByte(b, term)
			if end < 0 {
				if len(bytes.TrimSpace(b)) == 0 {
					ic.cut = false
				}
				b = nil
				break
			}
			text := strings.Trim(string(b[:end]), "\r\n\t ")
			b = b[end+1:]
			if text == "" {
				continue
			}
			s := Segment{El: strings.Split(text, string(el)), sub: sub}
			s.El[0] = strings.ToUpper(strings.TrimSpace(s.El[0]))
			ic.segs = append(ic.segs, s)
			if s.El[0] == "IEA" {
				ic.cut = false
				break
			}
		}
		out = append(out, ic)
		if len(b) == 0 {
			return out, notes, nil
		}
	}
}

// separators reads the element, component and segment marks. The ISA header is
// fixed width, but some senders trim it, so this counts elements instead.
func separators(b []byte) (el, sub, term byte, err error) {
	bad := func(why string) (byte, byte, byte, error) {
		return 0, 0, 0, fmt.Errorf("the ISA header is damaged: %s", why)
	}
	if len(b) < 5 {
		return bad("it is cut short")
	}
	el = b[3]
	if isAlnum(el) || el == '\n' || el == '\r' {
		return bad("no element separator")
	}
	pos, seen := 0, 0
	for i := 3; i < len(b) && i < 400; i++ {
		if b[i] == el {
			seen++
			if seen == 16 {
				pos = i
				break
			}
		}
	}
	if seen < 16 || pos+2 >= len(b) {
		return bad("it is cut short")
	}
	sub, term = b[pos+1], b[pos+2]
	if isAlnum(sub) || isAlnum(term) || sub == el || term == el || term == sub {
		return bad("its separators make no sense")
	}
	return el, sub, term, nil
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == ' '
}

func looksLike(b []byte) string {
	t := bytes.ToLower(bytes.TrimSpace(b))
	switch {
	case bytes.HasPrefix(t, []byte("%pdf")):
		return "it is a PDF"
	case bytes.HasPrefix(t, []byte("<!doctype html")), bytes.HasPrefix(t, []byte("<html")):
		return "it is a web page"
	case bytes.HasPrefix(t, []byte("pk\x03\x04")):
		return "it is a zip file"
	case bytes.HasPrefix(t, []byte("{")), bytes.HasPrefix(t, []byte("[")):
		return "it is JSON"
	}
	return "unknown contents"
}
