// Package nemsis reads NEMSIS 3 files, the format every certified charting
// product can export: patient care reports (EMSDataSet) and an agency's own lists
// of people and places (DEMDataSet). Versions 3.4 and 3.5.
package nemsis

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// Node is one element with what is inside it.
type Node struct {
	Name string            `json:"n"`
	Text string            `json:"t,omitempty"`
	NV   string            `json:"nv,omitempty"` // why there is no value, such as 7701003 for Not Recorded
	PN   string            `json:"pn,omitempty"` // why it was not done, such as 8801019 for Refused
	Attr map[string]string `json:"a,omitempty"`
	Line int               `json:"l"`
	Kids []*Node           `json:"k,omitempty"`
}

// The reasons a value is absent. NotRecorded means it could have been known.
const (
	NotApplicable = "7701001"
	NotRecorded   = "7701003"
	NotReporting  = "7701005"
)

// All returns every element of that name below this one, in order.
func (n *Node) All(name string) []*Node {
	var out []*Node
	if n == nil {
		return nil
	}
	for _, k := range n.Kids {
		if k.Name == name {
			out = append(out, k)
		}
		out = append(out, k.All(name)...)
	}
	return out
}

// One returns the first element of that name that has a value, or nil.
func (n *Node) One(name string) *Node {
	for _, k := range n.All(name) {
		if k.Text != "" {
			return k
		}
	}
	return nil
}

// Get returns the first value of that name, or "".
func (n *Node) Get(name string) string {
	if k := n.One(name); k != nil {
		return k.Text
	}
	return ""
}

// Values returns every value of that name.
func (n *Node) Values(name string) []string {
	var out []string
	for _, k := range n.All(name) {
		if k.Text != "" {
			out = append(out, k.Text)
		}
	}
	return out
}

// Fault is something wrong with a file, and where.
type Fault struct {
	Line    int    `json:"line"`
	Element string `json:"element"`
	Text    string `json:"text"`
}

// Report is one patient care report.
type Report struct {
	UUID   string
	Number string // eRecord.01
	Root   *Node
	Hash   string // of the content, however it is laid out
	Faults []Fault
}

// File is what one file holds.
type File struct {
	Kind     string // EMSDataSet or DEMDataSet
	Version  string // from the schema the file names, such as 3.5.1, or ""
	Agency   string // dAgency.02, the number its state gave the agency
	Reports  []*Report
	Agencies []*Node // DemographicReport elements of a DEMDataSet
	Software string
}

// ErrFile is a file that can not be used at all.
var ErrFile = errors.New("this is not a usable NEMSIS file")

const maxDepth = 60

// windows are the letters old Windows programs write where Latin-1 has none, such
// as long dashes and curly quotation marks.
var windows = []rune("\u20ac\ufffd\u201a\u0192\u201e\u2026\u2020\u2021\u02c6\u2030\u0160\u2039\u0152\ufffd\u017d\ufffd\ufffd\u2018\u2019\u201c\u201d\u2022\u2013\u2014\u02dc\u2122\u0161\u203a\u0153\ufffd\u017e\u0178")

// Read reads a whole file. When faults is not empty nothing in it may be used. A
// report with faults of its own may not be used, but the others may.
func Read(b []byte) (*File, []Fault, error) {
	at := &lines{b: b}
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Entity = map[string]string{} // no made-up or outside entities
	d.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "utf-8", "us-ascii", "ascii":
			return in, nil
		case "iso-8859-1", "windows-1252", "latin1":
			x, err := io.ReadAll(in)
			if err != nil {
				return nil, err
			}
			r := make([]rune, len(x))
			for i, c := range x {
				if r[i] = rune(c); c >= 0x80 && c < 0xa0 {
					r[i] = windows[c-0x80]
				}
			}
			return strings.NewReader(string(r)), nil
		}
		return nil, fmt.Errorf("the letters are written as %q, which is not known", charset)
	}
	var stack []*Node
	var text []*strings.Builder
	var root *Node
	for {
		where := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			line := at.of(d.InputOffset())
			var s *xml.SyntaxError
			if errors.As(err, &s) {
				line = s.Line
				err = errors.New(s.Msg)
			}
			return nil, []Fault{{line, "", "The XML is broken: " + err.Error()}}, nil
		}
		switch e := tok.(type) {
		case xml.Directive:
			if bytes.HasPrefix(bytes.ToUpper(bytes.TrimSpace(e)), []byte("DOCTYPE")) {
				return nil, []Fault{{at.of(where), "", "A NEMSIS file has no DOCTYPE"}}, nil
			}
		case xml.StartElement:
			if len(stack) >= maxDepth {
				return nil, []Fault{{at.of(where), e.Name.Local, "Too many elements inside each other"}}, nil
			}
			n := &Node{Name: e.Name.Local, Line: at.of(where)}
			for _, a := range e.Attr {
				switch a.Name.Local {
				case "NV":
					n.NV = a.Value
				case "PN":
					n.PN = a.Value
				case "xmlns", "nil", "xsi", "nem":
				default:
					if a.Name.Space != "xmlns" {
						if n.Attr == nil {
							n.Attr = map[string]string{}
						}
						n.Attr[a.Name.Local] = a.Value
					}
				}
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.Kids = append(p.Kids, n)
			} else {
				root = n
			}
			stack, text = append(stack, n), append(text, &strings.Builder{})
		case xml.CharData:
			if len(text) > 0 {
				text[len(text)-1].Write(e)
			}
		case xml.EndElement:
			n := stack[len(stack)-1]
			if len(n.Kids) == 0 {
				n.Text = strings.TrimSpace(text[len(text)-1].String())
			}
			stack, text = stack[:len(stack)-1], text[:len(text)-1]
		}
	}
	if root == nil {
		return nil, nil, fmt.Errorf("%w: it is empty", ErrFile)
	}
	f := &File{Kind: root.Name, Version: version(root)}
	var faults []Fault
	switch root.Name {
	case "EMSDataSet":
		seen := map[string]int{}
		for _, h := range root.Kids {
			if h.Name != "Header" {
				continue
			}
			agency := ""
			if g := h.One("dAgency.02"); g != nil {
				agency = g.Text
			}
			if f.Agency == "" {
				f.Agency = agency
			} else if agency != "" && agency != f.Agency {
				faults = append(faults, Fault{h.Line, "dAgency.02", "The file holds reports of two agencies. Send each by itself"})
			}
			for _, p := range h.Kids {
				if p.Name != "PatientCareReport" {
					continue
				}
				r := &Report{UUID: strings.ToLower(p.Attr["UUID"]), Number: p.Get("eRecord.01"), Root: p, Hash: Hash(p)}
				if f.Software == "" {
					f.Software = strings.TrimSpace(p.Get("eRecord.03") + " " + p.Get("eRecord.04"))
				}
				if r.Number == "" {
					r.Faults = append(r.Faults, Fault{p.Line, "eRecord.01", "The report has no number"})
				}
				key := r.UUID + "|" + r.Number
				if l, ok := seen[key]; ok {
					r.Faults = append(r.Faults, Fault{p.Line, "PatientCareReport", fmt.Sprintf("Report %s is already in this file, at line %d", r.Number, l)})
				}
				seen[key] = p.Line
				f.Reports = append(f.Reports, r)
			}
		}
		if len(f.Reports) == 0 && len(faults) == 0 {
			faults = append(faults, Fault{root.Line, "PatientCareReport", "The file holds no patient care report"})
		}
	case "DEMDataSet":
		f.Agencies = root.All("DemographicReport")
		if len(f.Agencies) == 0 {
			faults = append(faults, Fault{root.Line, "DemographicReport", "The file holds no agency"})
		} else {
			f.Agency = f.Agencies[0].Get("dAgency.02")
		}
	default:
		return nil, nil, fmt.Errorf("%w: it starts with <%s>, not with EMSDataSet or DEMDataSet", ErrFile, root.Name)
	}
	return f, faults, nil
}

// version reads "3.5.1" out of the schema address, where one is named.
func version(n *Node) string {
	s := n.Attr["schemaLocation"]
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == ' ' || r == '\n' }) {
		if len(p) >= 5 && p[0] == '3' && p[1] == '.' && p[3] == '.' {
			return p[:5]
		}
	}
	return ""
}

type lines struct {
	b    []byte
	at   int64
	line int
}

// of gives the line number for a place in the file. Places only go forward.
func (l *lines) of(at int64) int {
	if l.line == 0 || at < l.at {
		l.line, l.at = 1, 0
	}
	at = min(at, int64(len(l.b)))
	l.line += bytes.Count(l.b[l.at:at], []byte{'\n'})
	l.at = at
	return l.line
}

// Hash is the same for two reports that say the same, whatever spaces and
// comments the files have. UUIDs do not count: some products make new ones for
// every export.
func Hash(n *Node) string {
	h := sha256.New()
	var walk func(*Node)
	walk = func(n *Node) {
		fmt.Fprintf(h, "<%s|%q|%s|%s", n.Name, n.Text, n.NV, n.PN)
		keys := make([]string, 0, len(n.Attr))
		for k := range n.Attr {
			if k != "UUID" && k != "CorrelationID" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(h, "|%s=%q", k, n.Attr[k])
		}
		for _, k := range n.Kids {
			walk(k)
		}
		io.WriteString(h, ">")
	}
	walk(n)
	return hex.EncodeToString(h.Sum(nil))
}

//go:embed codes.json
var codesJSON []byte

var lists = func() (c struct {
	Codes  map[string]map[string]string `json:"codes"`
	Titles map[string]string            `json:"titles"`
}) {
	if err := json.Unmarshal(codesJSON, &c); err != nil {
		panic(err)
	}
	return c
}()

// private are the elements billing has no use for and nobody should keep: the
// Social Security number and the driver's license number.
var private = regexp.MustCompile(`(<(?:[A-Za-z_][\w.-]*:)?ePatient\.(?:12|21)(?:\s[^<>]*)?>)[^<]*(</)`)

// Blank takes the private numbers out of a file. Lines stay where they are.
func Blank(b []byte) []byte { return private.ReplaceAll(b, []byte("$1$2")) }

// Label says what a code means, from the official lists. An unknown code comes
// back as it is.
func Label(element, code string) string {
	if l := lists.Codes[element][code]; l != "" {
		return l
	}
	return code
}

// Known says whether the official list for this element has the code.
func Known(element, code string) bool { _, ok := lists.Codes[element][code]; return ok }

// Title is the official name of an element, such as "Unit Left Scene Date/Time".
func Title(element string) string {
	if t := lists.Titles[element]; t != "" {
		return t
	}
	return element
}
