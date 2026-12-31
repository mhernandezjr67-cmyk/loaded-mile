package nemsis

import (
	"fmt"
	"slices"
)

// Compose makes a part of any NEMSIS file from JSON in the shape of a Record, in the
// order the schema wants. What the schema needs and v does not have is written as "not
// recorded", or "not applicable" where that is the only choice. The problems name what
// has to have a value and has none, and what does not belong.
func Compose(def *Def, v any) (*Node, []Problem) {
	c := &checker{d: D()}
	return c.compose(def, v, def.Name), c.out
}

func (c *checker) compose(def *Def, v any, path string) *Node {
	n := &Node{Name: def.Name, At: path}
	m, _ := v.(map[string]any)
	if def.Kids == nil {
		if m == nil {
			n.Text, _ = text(v)
		} else {
			n.Text, _ = text(m["value"])
		}
	}
	for _, k := range sorted(m) {
		if k[0] == '@' {
			s, _ := text(m[k])
			n.Set(k[1:], s)
		} else if def.Kids == nil && k != "value" || def.Kids != nil && def.Kid(k) == nil {
			c.add(in(path, k), k, "structure", bad, "This does not belong in %s.", c.d.Title(def.Name))
		}
	}
	if def.Kids == nil {
		if n.Text == "" {
			n.Nil = true
			if !n.has("NV") && !n.has("PN") {
				codes := def.attr("NV").codes(c.d)
				switch {
				case slices.ContainsFunc(codes, func(x [2]string) bool { return x[0] == NotRecorded }):
					n.Set("NV", NotRecorded)
				case len(codes) > 0:
					n.Set("NV", codes[0][0])
				default:
					n.Nil = false
					c.add(path, def.Name, "structure", bad, "It is blank and must be given.")
				}
			}
		}
		return n
	}
	for _, k := range def.Kids {
		vals := list(m[k.Name])
		if len(vals) == 0 && k.Min > 0 {
			vals = []any{nil}
		}
		for i, x := range vals {
			kp := in(path, k.Name)
			if k.Many() {
				kp = fmt.Sprintf("%s[%d]", kp, i+1)
			}
			n.Kids = append(n.Kids, c.compose(k, x, kp))
		}
	}
	return n
}
