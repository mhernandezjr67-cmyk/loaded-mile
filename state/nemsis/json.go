package nemsis

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Record is an agency's data as JSON: one object for each section, with NEMSIS's own
// names. A part that may appear once is a value; one that may repeat is a list. A
// value is text, or an object when it carries more: {"value": "817-555-0142",
// "@PhoneNumberType": "9913005"}, or {"@NV": "7701003"} for "not recorded".
type Record map[string]any

// Sections lists the parts of a record in order.
func Sections() []*Def {
	d := D().Agency
	out := []*Def{}
	for _, k := range d.Kid("DemographicReport").Kids {
		out = append(out, k)
	}
	return append(out, d.Kid("dCustomConfiguration"))
}

func section(name string) *Def {
	for _, s := range Sections() {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// Software goes into every file this program writes.
var Software = [3]string{"Loaded Mile", "Loaded Mile State Reporting", "1.0"}

type builder struct {
	*checker
	fresh bool // give new UUIDs where there are none
}

// Build turns a record into a file. It fills in what only the program knows: the
// software's name, the time, and "not recorded" for a required answer left blank.
// The problems are parts it could not place; Structure and Rules find the rest.
func Build(rec Record, now time.Time) (*Node, []Problem) {
	d := D()
	b := &builder{checker: &checker{d: d}}
	report := &Node{Name: "DemographicReport", Attrs: []Attr{{"timeStamp", now.Format("2006-01-02T15:04:05-07:00")}}}
	top := &Node{Name: d.Agency.Name, Space: Space}
	for _, k := range sorted(rec) {
		if section(k) == nil && k != "@UUID" {
			b.add(k, k, "structure", bad, "There is no part with this name.")
		}
	}
	for _, s := range Sections() {
		var n *Node
		if s.Name == "dRecord" {
			g := &Node{Name: "dRecord.SoftwareApplicationGroup"}
			for i, v := range Software {
				g.Kids = append(g.Kids, &Node{Name: fmt.Sprintf("dRecord.%02d", i+1), Text: v})
			}
			n = &Node{Name: s.Name, Kids: []*Node{g}}
		} else if n = b.part(s, rec[s.Name], "", rec); n == nil {
			if s.Min == 0 {
				continue
			}
			n = &Node{Name: s.Name, At: s.Name}
		}
		if s.Name == "dCustomConfiguration" {
			top.Kids = append(top.Kids, n)
		} else {
			report.Kids = append(report.Kids, n)
		}
	}
	top.Kids = append(top.Kids, report)
	return top, b.out
}

func sorted(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// part makes one element, or nil when there is nothing in it.
func (b *builder) part(def *Def, v any, path string, rec Record) *Node {
	if path == "" {
		path = def.Name
	}
	if def.Kids == nil {
		return b.value(def, v, path)
	}
	m, ok := v.(map[string]any)
	if r, is := v.(Record); is {
		m, ok = r, true
	}
	if !ok {
		if v != nil {
			b.add(path, def.Name, "structure", bad, "It should be a group of answers.")
		}
		return nil
	}
	n := &Node{Name: def.Name, At: path}
	filled := false
	for _, k := range sorted(m) {
		if a, is := strings.CutPrefix(k, "@"); is {
			s, isText := m[k].(string)
			if def.attr(a) == nil || !isText {
				b.add(path, def.Name, "structure", bad, "%s does not belong on it.", quoted(a))
			} else if s != "" {
				n.Set(a, s)
				filled = filled || a != "UUID"
			}
		} else if def.Kid(k) == nil {
			b.add(in(path, k), k, "structure", bad, "This does not belong in %s.", b.d.Title(def.Name))
		}
	}
	var blank []*Def
	for _, k := range def.Kids {
		kp := in(path, k.Name)
		before := len(n.Kids)
		switch v := m[k.Name].(type) {
		case nil:
		case []any:
			if !k.Many() {
				b.add(kp, k.Name, "structure", bad, "It may be given only once here.")
				break
			}
			for i, x := range v {
				if one := b.part(k, x, fmt.Sprintf("%s[%d]", kp, i+1), rec); one != nil {
					n.Kids = append(n.Kids, one)
				}
			}
		default:
			if k.Many() {
				kp += "[1]"
			}
			if one := b.part(k, v, kp, rec); one != nil {
				n.Kids = append(n.Kids, one)
			}
		}
		if len(n.Kids) > before {
			filled = true
		} else if k.Min > 0 && k.Kids == nil && k.Nillable {
			blank = append(blank, k)
			n.Kids = append(n.Kids, nil) // keeps its place
		}
	}
	if !filled {
		return nil
	}
	for i, k := range n.Kids {
		if k == nil {
			why := NotRecorded
			if blank[0].Name == "dAgency.26" && deep(rec, "dAgency", "dAgency.13") != fireDepartment {
				why = NotApplicable
			}
			n.Kids[i] = &Node{Name: blank[0].Name, At: in(path, blank[0].Name), Nil: true, Attrs: []Attr{{"NV", why}}}
			blank = blank[1:]
		}
	}
	return n
}

func deep(m map[string]any, names ...string) string {
	var v any = m
	for _, k := range names {
		x, ok := v.(map[string]any)
		if !ok {
			if r, is := v.(Record); is {
				x = r
			} else {
				return ""
			}
		}
		v = x[k]
	}
	s, _ := v.(string)
	return s
}

func text(v any) (string, bool) {
	switch v := v.(type) {
	case nil:
		return "", true
	case string:
		return strings.TrimSpace(v), true
	case json.Number:
		return v.String(), true
	}
	return "", false
}

func (b *builder) value(def *Def, v any, path string) *Node {
	n := &Node{Name: def.Name, At: path}
	if m, ok := v.(map[string]any); ok {
		for _, k := range sorted(m) {
			s, isText := text(m[k])
			a, isAttr := strings.CutPrefix(k, "@")
			switch {
			case !isText || !isAttr && k != "value" || isAttr && def.attr(a) == nil:
				b.add(path, def.Name, "structure", bad, "%s does not belong on it.", quoted(k))
			case isAttr && s != "":
				n.Set(a, s)
			case !isAttr:
				n.Text = s
			}
		}
		if n.has("NV") {
			if n.Text != "" {
				b.add(path, def.Name, "structure", bad, "It has an answer and also says there is none.")
			}
			n.Nil = true
		} else if n.has("PN") && n.Text == "" {
			n.Nil = true
		}
		if !n.Nil && n.Text == "" {
			return nil
		}
		return n
	}
	s, ok := text(v)
	if !ok {
		b.add(path, def.Name, "structure", bad, "It should be one piece of text.")
		return nil
	}
	if s == "" {
		return nil
	}
	n.Text = s
	return n
}

// ToRecord turns one agency's report from a file into a record. top is the whole
// file, for the state's own questions kept beside the reports.
func ToRecord(top, report *Node) Record {
	rec := Record{}
	d := D().Agency
	for _, s := range report.Kids {
		if def := d.Kid("DemographicReport").Kid(s.Name); def != nil && s.Name != "dRecord" {
			rec[s.Name] = toJSON(def, s)
		}
	}
	if c := top.One("dCustomConfiguration"); c != nil {
		rec["dCustomConfiguration"] = toJSON(d.Kid("dCustomConfiguration"), c)
	}
	return rec
}

// ToJSON gives any part of a file as JSON, in the shape Compose reads.
func ToJSON(def *Def, n *Node) any { return toJSON(def, n) }

func toJSON(def *Def, n *Node) any {
	if def.Kids == nil {
		if len(n.Attrs) == 0 {
			return n.Text
		}
		m := map[string]any{}
		if n.Text != "" {
			m["value"] = n.Text
		}
		for _, a := range n.Attrs {
			m["@"+a.Name] = a.Value
		}
		return m
	}
	m := map[string]any{}
	for _, a := range n.Attrs {
		m["@"+a.Name] = a.Value
	}
	for _, k := range n.Kids {
		kd := def.Kid(k.Name)
		if kd == nil {
			continue
		}
		v := toJSON(kd, k)
		if kd.Many() {
			l, _ := m[k.Name].([]any)
			m[k.Name] = append(l, v)
		} else {
			m[k.Name] = v
		}
	}
	return m
}

// SetupJSON gives a state's setup file as JSON in the same shape as a record.
func SetupJSON(n *Node) map[string]any {
	m, _ := toJSON(D().Setup, n).(map[string]any)
	return m
}

// NewUUID makes a random one.
func NewUUID() string {
	var b [16]byte
	rand.Read(b[:]) //nolint:errcheck // it never fails
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Mark gives every group its UUID, once. States match parts of an agency's data by
// them from one file to the next, so they are kept with the record.
func Mark(rec Record) {
	for _, s := range Sections() {
		mark(s, rec[s.Name])
	}
}

func mark(def *Def, v any) {
	if l, ok := v.([]any); ok {
		for _, x := range l {
			mark(def, x)
		}
		return
	}
	m, ok := v.(map[string]any)
	if !ok || def.Kids == nil {
		return
	}
	if a := def.attr("UUID"); a != nil && a.Required {
		if s, _ := m["@UUID"].(string); s == "" {
			m["@UUID"] = NewUUID()
		}
	}
	for _, k := range def.Kids {
		mark(k, m[k.Name])
	}
}
