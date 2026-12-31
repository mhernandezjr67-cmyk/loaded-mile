// Package ojson changes single values in a JSON file and leaves everything else as it
// was: other fields, their order, and numbers digit for digit. Files of other parts hold
// things this part knows nothing about, and those must survive.
package ojson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Value is a JSON value: *Object, *List, or a plain one as it stood in the file.
type Value any

// Object keeps its fields in order.
type Object struct {
	Keys []string
	Vals map[string]Value
}

// List is a JSON array.
type List struct{ Items []Value }

// Parse reads one JSON value.
func Parse(raw []byte) (Value, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := read(d)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is something after the JSON")
	}
	return v, nil
}

func read(d *json.Decoder) (Value, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		o := New()
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return nil, err
			}
			v, err := read(d)
			if err != nil {
				return nil, err
			}
			if _, twice := o.Vals[k.(string)]; twice {
				return nil, fmt.Errorf("the field %q is there twice", k)
			}
			o.Set(k.(string), v)
		}
		_, err := d.Token()
		return o, err
	case json.Delim('['):
		l := &List{}
		for d.More() {
			v, err := read(d)
			if err != nil {
				return nil, err
			}
			l.Items = append(l.Items, v)
		}
		_, err := d.Token()
		return l, err
	}
	return t, nil
}

// New makes an empty object.
func New() *Object { return &Object{Vals: map[string]Value{}} }

// Set puts a field at the end, or changes it where it is.
func (o *Object) Set(k string, v Value) {
	if _, ok := o.Vals[k]; !ok {
		o.Keys = append(o.Keys, k)
	}
	o.Vals[k] = v
}

// Bytes writes the value with one space of indent for each level.
func Bytes(v Value) []byte {
	var b bytes.Buffer
	write(&b, v, "\n")
	b.WriteByte('\n')
	return b.Bytes()
}

func plain(v Value) bool {
	switch v.(type) {
	case *Object, *List:
		return false
	}
	return true
}

func write(b *bytes.Buffer, v Value, nl string) {
	in := nl + "  "
	switch x := v.(type) {
	case *Object:
		if len(x.Keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteByte('{')
		for i, k := range x.Keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(in)
			text(b, k)
			b.WriteString(": ")
			write(b, x.Vals[k], in)
		}
		b.WriteString(nl + "}")
	case *List:
		short := true
		for _, y := range x.Items {
			short = short && plain(y)
		}
		b.WriteByte('[')
		for i, y := range x.Items {
			switch {
			case !short:
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(in)
			case i > 0:
				b.WriteString(", ")
			}
			write(b, y, in)
		}
		if !short {
			b.WriteString(nl)
		}
		b.WriteByte(']')
	case json.Number:
		b.WriteString(x.String())
	default:
		text(b, x)
	}
}

func text(b *bytes.Buffer, v any) {
	e := json.NewEncoder(b)
	e.SetEscapeHTML(false)
	e.Encode(v) //nolint:errcheck // texts, booleans and null always turn into JSON
	b.Truncate(b.Len() - 1)
}

// From turns a Go value into one of ours.
func From(v any) Value {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain data always turns into JSON
	}
	out, err := Parse(b)
	if err != nil {
		panic(err)
	}
	return out
}

// Same compares two values: fields in any order, numbers by their digits.
func Same(a, b Value) bool {
	switch x := a.(type) {
	case *Object:
		y, ok := b.(*Object)
		if !ok || len(x.Keys) != len(y.Keys) {
			return false
		}
		for k, v := range x.Vals {
			w, ok := y.Vals[k]
			if !ok || !Same(v, w) {
				return false
			}
		}
		return true
	case *List:
		y, ok := b.(*List)
		if !ok || len(x.Items) != len(y.Items) {
			return false
		}
		for i := range x.Items {
			if !Same(x.Items[i], y.Items[i]) {
				return false
			}
		}
		return true
	}
	switch b.(type) {
	case *Object, *List:
		return false
	}
	return a == b
}

// step is one part of a path: a field, or an item of a list picked by one of its fields.
type step struct{ field, key, want string }

// split reads paths such as billing.address.city and payers[payer_id=MCR].name.
func split(path string) []step {
	var out []step
	for path != "" {
		if path[0] == '[' {
			in, rest, _ := strings.Cut(path[1:], "]")
			k, v, _ := strings.Cut(in, "=")
			out = append(out, step{key: k, want: v})
			path = strings.TrimPrefix(rest, ".")
			continue
		}
		i := strings.IndexAny(path, ".[")
		if i < 0 {
			i = len(path)
		}
		out = append(out, step{field: path[:i]})
		path = strings.TrimPrefix(path[i:], ".")
	}
	return out
}

func (l *List) pick(s step) *Object {
	for _, v := range l.Items {
		if o, ok := v.(*Object); ok && o.Vals[s.key] == Value(s.want) {
			return o
		}
	}
	return nil
}

// Get reads the value at a path, and says whether there is one.
func Get(v Value, path string) (Value, bool) {
	for _, s := range split(path) {
		switch x := v.(type) {
		case *Object:
			y, ok := x.Vals[s.field]
			if !ok || s.key != "" {
				return nil, false
			}
			v = y
		case *List:
			o := x.pick(s)
			if o == nil {
				return nil, false
			}
			v = o
		default:
			return nil, false
		}
	}
	return v, true
}

// Put sets the value at a path. Objects, lists and items on the way are made when they are
// missing. A plain value that stands where an object should be is an error, and changes nothing.
func Put(root Value, path string, v Value) error {
	steps := split(path)
	if len(steps) == 0 || steps[len(steps)-1].key != "" {
		return fmt.Errorf("%q does not end in a field", path)
	}
	at := root
	for i, s := range steps {
		last := i == len(steps)-1
		switch x := at.(type) {
		case *Object:
			if s.key != "" {
				return fmt.Errorf("%s: a list was expected", path)
			}
			if last {
				x.Set(s.field, v)
				return nil
			}
			next := x.Vals[s.field]
			if next == nil {
				if next = Value(New()); steps[i+1].key != "" {
					next = &List{}
				}
				x.Set(s.field, next)
			}
			at = next
		case *List:
			if s.key == "" {
				return fmt.Errorf("%s: an object was expected", path)
			}
			o := x.pick(s)
			if o == nil {
				o = New()
				o.Set(s.key, s.want)
				x.Items = append(x.Items, o)
			}
			at = o
		default:
			return fmt.Errorf("%s: there is something else at %s%s", path, s.field, s.key)
		}
	}
	return nil
}
