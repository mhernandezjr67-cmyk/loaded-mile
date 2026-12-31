package nemsis

import (
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Node is one element of a file.
type Node struct {
	Name  string
	Text  string // only where there are no kids
	Nil   bool   // xsi:nil="true"
	Attrs []Attr
	Kids  []*Node
	Line  int  // where it began in the file it was read from
	Mixed bool // words between elements, which the schemas never allow
	Space string
	At    string // where it is in the record it was built from
}

// at is where a part is: in the record it was built from, or in the file.
func (n *Node) at(path string) string {
	if n.At != "" {
		return n.At
	}
	return path
}

// Attr is one attribute.
type Attr struct{ Name, Value string }

// Attr gives an attribute's value, or "".
func (n *Node) Attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name == name {
			return a.Value
		}
	}
	return ""
}

func (n *Node) has(name string) bool {
	for _, a := range n.Attrs {
		if a.Name == name {
			return true
		}
	}
	return false
}

// Set adds or changes an attribute.
func (n *Node) Set(name, value string) {
	for i := range n.Attrs {
		if n.Attrs[i].Name == name {
			n.Attrs[i].Value = value
			return
		}
	}
	n.Attrs = append(n.Attrs, Attr{name, value})
}

// All gives the parts found by walking down the names.
func (n *Node) All(names ...string) []*Node {
	if n == nil {
		return nil
	}
	if len(names) == 0 {
		return []*Node{n}
	}
	var out []*Node
	for _, k := range n.Kids {
		if k.Name == names[0] {
			out = append(out, k.All(names[1:]...)...)
		}
	}
	return out
}

// One gives the first of All, or nil.
func (n *Node) One(names ...string) *Node {
	if a := n.All(names...); len(a) > 0 {
		return a[0]
	}
	return nil
}

// Value gives the text of the first of All, or "".
func (n *Node) Value(names ...string) string {
	if f := n.One(names...); f != nil {
		return f.Text
	}
	return ""
}

// Walk visits this element and everything in it.
func (n *Node) Walk(f func(*Node)) {
	f(n)
	for _, k := range n.Kids {
		k.Walk(f)
	}
}

// ErrNotXML says the file could not be read at all.
var ErrNotXML = errors.New("this is not a readable XML file")

const (
	xsi     = "http://www.w3.org/2001/XMLSchema-instance"
	deepest = 40
	mostXML = 2_000_000 // elements
)

// Read reads a file into a tree without judging it. Outside entities and document
// types are refused, so a file cannot make this program open anything else.
func Read(r io.Reader) (*Node, error) {
	d := xml.NewDecoder(r)
	d.CharsetReader = func(name string, in io.Reader) (io.Reader, error) {
		return nil, fmt.Errorf("the file is written in %s; UTF-8 is needed", name)
	}
	var stack []*Node
	var top *Node
	count := 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			line, _ := d.InputPos()
			return nil, fmt.Errorf("%w: line %d: %v", ErrNotXML, line, err)
		}
		switch t := t.(type) {
		case xml.StartElement:
			line, _ := d.InputPos()
			n := &Node{Name: t.Name.Local, Space: t.Name.Space, Line: line}
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns" || a.Name.Local == "xmlns" && a.Name.Space == "":
				case a.Name.Space == xsi && a.Name.Local == "nil":
					n.Nil = strings.TrimSpace(a.Value) == "true" || strings.TrimSpace(a.Value) == "1"
				case a.Name.Space == xsi: // where the schema is
				case a.Name.Space != "":
					n.Attrs = append(n.Attrs, Attr{a.Name.Space + ":" + a.Name.Local, a.Value})
				default:
					n.Attrs = append(n.Attrs, Attr{a.Name.Local, a.Value})
				}
			}
			if count++; count > mostXML || len(stack) > deepest {
				return nil, fmt.Errorf("%w: it is too large or too deep", ErrNotXML)
			}
			if len(stack) == 0 {
				if top != nil {
					return nil, fmt.Errorf("%w: it has two outer elements", ErrNotXML)
				}
				top = n
			} else {
				up := stack[len(stack)-1]
				up.Kids = append(up.Kids, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			n := stack[len(stack)-1]
			if len(n.Kids) > 0 {
				n.Mixed = strings.TrimSpace(n.Text) != ""
				n.Text = ""
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(t)
			} else if strings.TrimSpace(strings.TrimPrefix(string(t), "\ufeff")) != "" {
				return nil, fmt.Errorf("%w: there are words outside it", ErrNotXML)
			}
		case xml.Directive:
			return nil, fmt.Errorf("%w: it has a document type, which NEMSIS files never have", ErrNotXML)
		}
	}
	if top == nil || len(stack) > 0 {
		return nil, fmt.Errorf("%w: it is empty or cut short", ErrNotXML)
	}
	return top, nil
}

// Write writes a tree as a NEMSIS file. With head, it starts with the XML line and
// says where the schema is; without, it can go inside another message.
func Write(w io.Writer, n *Node, head bool) error {
	b := bufio.NewWriter(w)
	if head {
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	}
	write(b, n, 0, true)
	return b.Flush()
}

func write(b *bufio.Writer, n *Node, deep int, top bool) {
	pad := strings.Repeat("  ", deep)
	b.WriteString(pad + "<" + n.Name)
	if top {
		fmt.Fprintf(b, ` xmlns="%s" xmlns:xsi="%s" xsi:schemaLocation="%s https://nemsis.org/media/nemsis_v3/%s/XSDs/NEMSIS_XSDs/%s_v3.xsd"`, Space, xsi, Space, D().Version, n.Name)
	}
	for _, a := range n.Attrs {
		b.WriteString(" " + a.Name + `="`)
		xml.EscapeText(b, []byte(a.Value)) //nolint:errcheck // Flush gives the error
		b.WriteString(`"`)
	}
	if n.Nil {
		b.WriteString(` xsi:nil="true"`)
	}
	switch {
	case len(n.Kids) > 0:
		b.WriteString(">\n")
		for _, k := range n.Kids {
			write(b, k, deep+1, false)
		}
		b.WriteString(pad + "</" + n.Name + ">\n")
	case n.Text == "":
		b.WriteString("/>\n")
	default:
		b.WriteString(">")
		xml.EscapeText(b, []byte(n.Text)) //nolint:errcheck // Flush gives the error
		b.WriteString("</" + n.Name + ">\n")
	}
}
