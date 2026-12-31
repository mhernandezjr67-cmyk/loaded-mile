// Package hl7 reads and writes HL7 version 2 messages, the way hospital systems have
// told each other about patients since the 1980s.
//
// It is forgiving about what hospitals really send: line feeds instead of carriage
// returns, segments that are cut off, Latin-1 letters, fields nobody defined.
package hl7

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Null is what a sender writes to say "take the old value away". An empty field says
// "nothing new" instead.
const Null = `""`

// MaxMessage is the longest message that is read. Documents inside messages are longer,
// and none of them is wanted here.
const MaxMessage = 4 << 20

// Message is one message.
type Message struct {
	Segments                          []Segment
	field, comp, rep, esc, sub, trunc byte
}

// Segment is one line of it. Fields[0] is the name; Fields[n] is field n, as it came.
type Segment struct {
	Name   string
	fields []string
	m      *Message
}

// Parse reads one message, without the frame around it.
func Parse(b []byte) (*Message, error) {
	if len(b) > MaxMessage {
		return nil, fmt.Errorf("the message is longer than %d bytes", MaxMessage)
	}
	b = []byte(strings.TrimLeft(string(b), "\x0b\r\n \t\ufeff"))
	if len(b) < 9 || string(b[:3]) != "MSH" {
		return nil, errors.New("a message begins with MSH, and this does not")
	}
	m := &Message{field: b[3]}
	if m.field < ' ' || m.field >= 0x7f || letter(m.field) {
		return nil, errors.New("the character after MSH can not part fields")
	}
	marks := string(b[4:])
	if i := strings.IndexAny(marks, string([]byte{m.field, '\r', '\n'})); i >= 0 {
		marks = marks[:i]
	}
	if len(marks) < 2 || len(marks) > 5 {
		return nil, errors.New("MSH-2 does not say which characters part a field")
	}
	m.comp, m.rep, m.esc, m.sub = marks[0], marks[1], '\\', '&'
	if len(marks) > 2 {
		m.esc = marks[2]
	}
	if len(marks) > 3 {
		m.sub = marks[3]
	}
	if len(marks) > 4 {
		m.trunc = marks[4]
	}
	seen := map[byte]bool{m.field: true}
	for i := range len(marks) {
		if c := marks[i]; c < ' ' || c >= 0x7f || letter(c) || seen[c] {
			return nil, errors.New("MSH-2 uses a letter, or one character twice")
		} else {
			seen[c] = true
		}
	}
	text := string(b)
	// Field 18 names the letters. Those who leave it out send plain ASCII, or
	// Windows letters without saying so. Broken UTF-8 can only be the second.
	if !utf8.ValidString(text) {
		text = latin(b)
	}
	text = strings.Map(func(r rune) rune {
		if r == 0 || r == '\x0b' || r == '\x1c' {
			return -1
		}
		return r
	}, text)
	for l := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\r' || r == '\n' }) {
		f := strings.Split(l, string([]byte{m.field}))
		name := strings.TrimSpace(f[0])
		if len(name) != 3 || !letter(name[0]) {
			if n := len(m.Segments); n > 0 && n < 5000 && m.Segments[n-1].Name != "MSH" {
				// A line break inside a text. The rest belongs to the field before.
				last := &m.Segments[n-1]
				last.fields[len(last.fields)-1] += " " + f[0]
				last.fields = append(last.fields, f[1:]...)
			}
			continue
		}
		if name == "MSH" {
			if len(m.Segments) > 0 {
				return nil, errors.New("there are two messages in one")
			}
			// The mark between fields is itself field 1.
			f = append([]string{"MSH", string([]byte{m.field})}, f[1:]...)
		}
		m.Segments = append(m.Segments, Segment{Name: name, fields: f, m: m})
	}
	return m, nil
}

func letter(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// latin reads Windows-1252, which holds Latin-1.
func latin(b []byte) string {
	const high = "€\u0081‚ƒ„…†‡ˆ‰Š‹Œ\u008dŽ\u008f\u0090‘’“”•–—˜™š›œ\u009džŸ"
	table := []rune(high)
	var s strings.Builder
	for _, c := range b {
		if c >= 0x80 && c < 0xa0 {
			s.WriteRune(table[c-0x80])
		} else {
			s.WriteRune(rune(c))
		}
	}
	return s.String()
}

// First gives the first segment of a name, or an empty one.
func (m *Message) First(name string) Segment {
	for _, s := range m.Segments {
		if s.Name == name {
			return s
		}
	}
	return Segment{Name: name, m: m}
}

// Has says whether the segment is there.
func (s Segment) Has() bool { return len(s.fields) > 0 }

// Raw is a whole field as it came.
func (s Segment) Raw(field int) string {
	if field < 1 || field >= len(s.fields) {
		return ""
	}
	return s.fields[field]
}

// Reps parts a field into its repetitions.
func (s Segment) Reps(field int) []Rep {
	raw := s.Raw(field)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	if s.Name == "MSH" && field <= 2 {
		return []Rep{{raw, s.m}}
	}
	var out []Rep
	for r := range strings.SplitSeq(raw, string([]byte{s.m.rep})) {
		out = append(out, Rep{r, s.m})
	}
	return out
}

// Rep is one value of a field that may have several.
type Rep struct {
	raw string
	m   *Message
}

// At gives a component, and of it a subcomponent. Both count from 1.
func (r Rep) At(comp, sub int) string {
	if r.m == nil {
		return ""
	}
	c := nth(r.raw, r.m.comp, comp)
	return strings.TrimSpace(r.m.plain(nth(c, r.m.sub, sub)))
}

// C is component n, its first subcomponent.
func (r Rep) C(n int) string { return r.At(n, 1) }

// Whole is a component with its subcomponents as they came.
func (r Rep) Whole(n int) string {
	if r.m == nil {
		return ""
	}
	return strings.TrimSpace(r.m.plain(nth(r.raw, r.m.comp, n)))
}

func nth(s string, by byte, n int) string {
	for ; n > 1; n-- {
		i := strings.IndexByte(s, by)
		if i < 0 {
			return ""
		}
		s = s[i+1:]
	}
	if i := strings.IndexByte(s, by); i >= 0 {
		s = s[:i]
	}
	return s
}

// Get is the first component of the first repetition: what a plain field holds.
func (s Segment) Get(field int) string {
	if r := s.Reps(field); len(r) > 0 {
		return r[0].C(1)
	}
	return ""
}

// plain takes the escapes out of a text.
func (m *Message) plain(s string) string {
	if strings.IndexByte(s, m.esc) < 0 {
		return s
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, m.esc)
		if i < 0 {
			break
		}
		b.WriteString(s[:i])
		rest := s[i+1:]
		j := strings.IndexByte(rest, m.esc)
		if j < 0 || j > 80 { // a lone mark: a backslash somebody typed
			b.WriteByte(m.esc)
			s = rest
			continue
		}
		code := rest[:j]
		switch {
		case code == "F":
			b.WriteByte(m.field)
		case code == "S":
			b.WriteByte(m.comp)
		case code == "T":
			b.WriteByte(m.sub)
		case code == "R":
			b.WriteByte(m.rep)
		case code == "E":
			b.WriteByte(m.esc)
		case code == "P" && m.trunc != 0:
			b.WriteByte(m.trunc)
		case code == "H" || code == "N": // bold on and off
		case strings.HasPrefix(code, ".br") || strings.HasPrefix(code, ".sp") || code == ".ce":
			b.WriteByte(' ')
		case strings.HasPrefix(code, "."):
		case len(code) > 1 && (code[0] == 'X' || code[0] == 'C' || code[0] == 'M' || code[0] == 'Z'):
			if code[0] == 'X' {
				var raw []byte
				ok := len(code)%2 == 1
				for k := 1; ok && k < len(code); k += 2 {
					n, err := strconv.ParseUint(code[k:k+2], 16, 8)
					ok = err == nil
					raw = append(raw, byte(n))
				}
				if ok {
					t := string(raw)
					if !utf8.ValidString(t) {
						t = latin(raw)
					}
					b.WriteString(strings.Map(func(r rune) rune {
						if r < ' ' {
							return ' '
						}
						return r
					}, t))
				}
			}
		default: // not an escape, only two backslashes
			b.WriteByte(m.esc)
			b.WriteString(code)
			s = rest[j:]
			continue
		}
		s = rest[j+1:]
	}
	b.WriteString(s)
	return b.String()
}

// Head is what the first line says about the message.
type Head struct {
	FromApp, FromPlace string
	Type, Event        string // ADT and A04
	Control            string // the sender's number for this message
	Version            string
	Mode               string // P for real, T for a test, D for debugging
	Sent               time.Time
}

// Head reads the first line. zone is where the hospital is, for times without one.
func (m *Message) Head(zone *time.Location) Head {
	s := m.First("MSH")
	h := Head{FromApp: s.Get(3), FromPlace: s.Get(4), Control: s.Get(10), Mode: strings.ToUpper(s.Get(11)), Version: s.Get(12)}
	if r := s.Reps(9); len(r) > 0 {
		h.Type, h.Event = strings.ToUpper(r[0].C(1)), strings.ToUpper(r[0].C(2))
	}
	if h.Event == "" { // before version 2.3 the event stood in EVN alone
		h.Event = strings.ToUpper(m.First("EVN").Get(1))
	}
	h.Sent, _, _ = Time(s.Get(7), zone)
	return h
}

// Time reads a time: YYYY, YYYYMM, YYYYMMDD, and so on down to parts of a second, with
// or without a zone. day says whether at least the day is known, clock the hour too.
func Time(s string, zone *time.Location) (t time.Time, day, clock bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == Null {
		return
	}
	at := zone
	if i := strings.LastIndexAny(s, "+-"); i >= 8 {
		z := s[i+1:]
		if len(z) == 4 {
			h, e1 := strconv.Atoi(z[:2])
			m, e2 := strconv.Atoi(z[2:])
			if e1 != nil || e2 != nil || h > 14 || m > 59 {
				return
			}
			n := (h*60 + m) * 60
			if s[i] == '-' {
				n = -n
			}
			at = time.FixedZone("", n)
		}
		s = s[:i]
	}
	s, part, _ := strings.Cut(s, ".")
	for _, c := range s + part {
		if c < '0' || c > '9' {
			return
		}
	}
	const all = "20060102150405"
	if len(s) < 8 || len(s) > 14 || len(s)%2 == 1 {
		return
	}
	v, err := time.ParseInLocation(all[:len(s)], s, at)
	if err != nil || v.Year() < 1850 || v.Year() > 2200 {
		return
	}
	// Midnight to the second is how many systems write "the day is known, the hour is not".
	return v, true, len(s) > 8 && strings.Trim(s[8:], "0") != ""
}

// Answer codes.
const (
	Accept = "AA" // taken in and kept
	Error  = "AE" // this message is wrong; sending it again will not help
	Reject = "AR" // not for us
)

// Ack writes the answer to a message. m may be nil when it could not be read.
func Ack(m *Message, code, text, id string, now time.Time) []byte {
	app, place, control, version, event := "", "", "", "2.5.1", ""
	mode := "P"
	var theirApp, theirPlace string
	if m != nil {
		s := m.First("MSH")
		theirApp, theirPlace, app, place = s.clean(3), s.clean(4), s.clean(5), s.clean(6)
		control = s.Get(10)
		if v := s.Get(12); v != "" {
			version = v
		}
		if v := s.Get(11); v != "" {
			mode = v
		}
		if r := s.Reps(9); len(r) > 0 {
			event = r[0].C(2)
		}
	}
	typ := "ACK"
	if event != "" {
		typ += "^" + write(event)
		if version >= "2.4" {
			typ += "^ACK"
		}
	}
	out := []string{
		strings.Join([]string{"MSH", `^~\&`, app, place, theirApp, theirPlace, now.Format("20060102150405-0700"), "", typ, write(id), write(mode), write(version)}, "|"),
		strings.Join([]string{"MSA", code, write(control), write(text)}, "|"),
	}
	if code != Accept {
		out = append(out, "ERR||||E||||"+write(text))
	}
	return []byte(strings.Join(out, "\r") + "\r")
}

// clean gives a field with its components, written with the usual marks.
func (s Segment) clean(field int) string {
	r := s.Reps(field)
	if len(r) == 0 {
		return ""
	}
	parts := []string{}
	for n := 1; n <= 3; n++ {
		parts = append(parts, write(r[0].C(n)))
	}
	return strings.TrimRight(strings.Join(parts, "^"), "^")
}

func write(s string) string { return Escape(s) }

// Escape makes a text safe to stand in a field with the usual marks.
func Escape(s string) string {
	return strings.NewReplacer(`\`, `\E\`, "|", `\F\`, "^", `\S\`, "&", `\T\`, "~", `\R\`, "\r", " ", "\n", " ", "\x0b", " ", "\x1c", " ").Replace(s)
}

// Shape shows how a message is built without saying what is in it: every letter becomes
// x or X and every digit 9. It helps to set up a hospital without a look at its patients.
func (m *Message) Shape() string {
	var b strings.Builder
	for _, s := range m.Segments {
		if s.Name == "MSH" {
			b.WriteString("MSH" + string([]byte{m.field}) + s.Raw(2))
			for i := 3; i < len(s.fields); i++ {
				b.WriteString(string([]byte{m.field}) + s.fields[i])
			}
		} else {
			for i, f := range s.fields {
				if i > 0 {
					b.WriteByte(m.field)
				}
				if i == 0 || i == 1 && (s.Name == "EVN" || len(f) < 3) || f == Null || s.Name == "PV1" && i == 2 {
					b.WriteString(f)
					continue
				}
				b.WriteString(strings.Map(func(r rune) rune {
					switch {
					case r >= '0' && r <= '9':
						return '9'
					case r < 0x80 && !letter(byte(r)):
						return r
					case r >= 'a' && r <= 'z':
						return 'x'
					}
					return 'X'
				}, f))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
