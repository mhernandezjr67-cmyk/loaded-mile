package gate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A part may say itself what its door is like, in the file gate.json in its own folder:
// {"fleet": {"name": ..., "routes": [...]}}. Take puts all of them into parts.json.

// raw is an entry with its fields as they were written.
type raw map[string]json.RawMessage

// Own reads the gate.json of every folder next to this one.
func Own(root string) (map[string]json.RawMessage, error) {
	files, err := filepath.Glob(filepath.Join(root, "*", "gate.json"))
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	var wrong error
	for _, f := range files {
		name := filepath.Base(filepath.Dir(f))
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var in map[string]json.RawMessage
		if err := json.Unmarshal(b, &in); err != nil || len(in) != 1 || in[name] == nil {
			wrong = errors.Join(wrong, fmt.Errorf(`%s: it has to be {"%s": {...}} and nothing else (%v)`, f, name, err))
			continue
		}
		var x raw
		if err := json.Unmarshal(in[name], &x); err != nil || x["place"] != nil {
			wrong = errors.Join(wrong, fmt.Errorf("%s: its place in the row is given here, not there (%v)", f, err))
			continue
		}
		out[name] = in[name]
	}
	return out, wrong
}

// Take puts the doors of others into the text of parts.json. A new part goes to the end of the row,
// because each place is a port that somebody may know.
func Take(parts []byte, own map[string]json.RawMessage) ([]byte, error) {
	var all map[string]raw
	if err := json.Unmarshal(parts, &all); err != nil {
		return nil, err
	}
	last := 0
	for id, x := range all {
		n, err := place(x)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		last = max(last, n)
	}
	for _, id := range slices.Sorted(maps.Keys(own)) {
		var x raw
		if err := json.Unmarshal(own[id], &x); err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		if old := all[id]; old != nil {
			x["place"] = old["place"]
			if x["group"] == nil {
				x["group"] = old["group"]
			}
		} else {
			last++
			x["place"] = json.RawMessage(fmt.Sprint(last))
		}
		if x["group"] == nil {
			x["group"] = json.RawMessage(`"Agencies"`)
		}
		all[id] = x
	}
	out := write(all)
	_, err := understand(out)
	return out, err
}

func place(x raw) (n int, err error) {
	if err = json.Unmarshal(x["place"], &n); err != nil || n < 1 {
		return 0, errors.New("it has no place in the row")
	}
	return n, nil
}

// write keeps one address on each line, so that a change is easy to read.
func write(all map[string]raw) []byte {
	ids := slices.SortedFunc(maps.Keys(all), func(a, b string) int {
		x, _ := place(all[a])
		y, _ := place(all[b])
		return cmp.Or(cmp.Compare(x, y), strings.Compare(a, b))
	})
	var b bytes.Buffer
	flat := func(v json.RawMessage) string {
		var x bytes.Buffer
		if json.Compact(&x, v) != nil {
			return "null"
		}
		return spaced(x.String())
	}
	b.WriteString("{\n")
	for i, id := range ids {
		x := all[id]
		fmt.Fprintf(&b, "  %q: {\n    ", id)
		first := true
		for _, f := range []string{"place", "group", "name", "text", "opens", "everywhere", "names", "keys", "home"} {
			if x[f] == nil {
				continue
			}
			if !first {
				b.WriteString(", ")
			}
			first = false
			fmt.Fprintf(&b, "%q: %s", f, flat(x[f]))
		}
		for _, f := range []string{"knows", "waits", "routes", "closed"} {
			if x[f] == nil {
				continue
			}
			fmt.Fprintf(&b, ",\n    %q: ", f)
			var list []json.RawMessage
			var shut map[string]json.RawMessage
			switch {
			case f == "routes" && json.Unmarshal(x[f], &list) == nil:
				for i, r := range list {
					b.WriteString(map[bool]string{true: "[\n      ", false: ",\n      "}[i == 0] + flat(r))
				}
				b.WriteString("\n    ]")
			case f == "closed" && json.Unmarshal(x[f], &shut) == nil:
				for i, k := range slices.Sorted(maps.Keys(shut)) {
					fmt.Fprintf(&b, "%s%s: %s", map[bool]string{true: "{\n      ", false: ",\n      "}[i == 0], quote(k), flat(shut[k]))
				}
				b.WriteString("\n    }")
			default:
				b.WriteString(flat(x[f]))
			}
		}
		for f := range x { // a field nobody knows is kept, so that understand refuses it by name
			if !slices.Contains([]string{"place", "group", "name", "text", "opens", "everywhere", "names", "keys", "home", "knows", "waits", "routes", "closed"}, f) {
				fmt.Fprintf(&b, ",\n    %s: %s", quote(f), flat(x[f]))
			}
		}
		b.WriteString("\n  }" + map[bool]string{true: "\n", false: ",\n"}[i == len(ids)-1])
	}
	b.WriteString("}\n")
	return b.Bytes()
}

func quote(s string) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(s) //nolint:errcheck // a string is always JSON
	return strings.TrimSpace(b.String())
}

// spaced puts a space after each comma and colon that is not inside a word.
func spaced(s string) string {
	var b strings.Builder
	in, esc := false, false
	for _, c := range s {
		b.WriteRune(c)
		switch {
		case esc:
			esc = false
		case in && c == '\\':
			esc = true
		case c == '"':
			in = !in
		case !in && (c == ',' || c == ':'):
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// Row gives the parts in the order of their ports.
func Row(all map[string]*Part) []string {
	return slices.SortedFunc(maps.Keys(all), func(a, b string) int { return cmp.Compare(all[a].Place, all[b].Place) })
}

// merge puts the doors of the folders below root into the text was. One part with a mistake keeps out nobody else: its
// door stays as it was, and wrong says why.
func merge(was []byte, root string, inRow int) (now []byte, all map[string]*Part, changed []string, wrong error) {
	own, wrong := Own(root)
	now = was
	for _, id := range slices.Sorted(maps.Keys(own)) {
		next, err := Take(now, map[string]json.RawMessage{id: own[id]})
		if err != nil {
			wrong = errors.Join(wrong, fmt.Errorf("%s/gate.json: %w", id, err))
			continue
		}
		if !bytes.Equal(next, now) {
			changed = append(changed, id)
		}
		now = next
	}
	all, err := understand(now)
	if err != nil {
		return nil, nil, nil, errors.Join(wrong, err)
	}
	if len(all)+1 > inRow {
		return nil, nil, nil, errors.Join(wrong, fmt.Errorf("%d parts and the sign-in need more than the %d ports that inRow in main.go names", len(all), inRow))
	}
	return now, all, changed, wrong
}

// Now gives the doors that count for the program that starts now: those that were built in, and over them what the
// folders beside this one say today. So a part that changes its own door does not wait until somebody runs take-doors.
// Nothing is written. Without folders beside it, or when they make no sense together, those that were built in count.
func Now(root string, inRow int) (all map[string]*Part, changed []string, wrong error) {
	if root != "" {
		_, all, changed, wrong = merge(partsJSON, root, inRow)
	}
	if all == nil {
		built, err := Parts()
		return built, nil, errors.Join(wrong, err)
	}
	return all, changed, wrong
}

// TakeIn does it for the folder of access itself: it writes gate/parts.json and ops.json anew.
func TakeIn(folder, root string, inRow int) (changed []string, err error) {
	partsFile, opsFile := filepath.Join(folder, "gate", "parts.json"), filepath.Join(folder, "ops.json")
	was, err := os.ReadFile(partsFile)
	if err != nil {
		return nil, err
	}
	now, all, changed, wrong := merge(was, root, inRow)
	if all == nil {
		return nil, wrong
	}
	sites := []string{`"signin": 0`}
	for i, id := range Row(all) {
		sites = append(sites, fmt.Sprintf("%q: %d", id, i+1))
	}
	ops, err := os.ReadFile(opsFile)
	if err != nil {
		return nil, errors.Join(wrong, err)
	}
	a, b := bytes.Index(ops, []byte(`"sites": {`)), 0
	if a >= 0 {
		b = bytes.IndexByte(ops[a:], '}')
	}
	if a < 0 || b < 0 {
		return nil, errors.Join(wrong, fmt.Errorf("%s has no sites", opsFile))
	}
	ops = slices.Concat(ops[:a], []byte(`"sites": {`+strings.Join(sites, ", ")), ops[a+b:])
	return changed, errors.Join(wrong, os.WriteFile(partsFile, now, fs.FileMode(0o644)), os.WriteFile(opsFile, ops, fs.FileMode(0o644))) //nolint:gosec // code, readable by everyone
}
