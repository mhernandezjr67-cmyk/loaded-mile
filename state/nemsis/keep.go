package nemsis

import "encoding/json"

// Keep gives groups that came without a UUID the one they had before. A program that
// sends the data without them would otherwise make every vehicle and person look new
// to the state each time. A group is the same when all of it is the same, or when its
// name is.
func Keep(before, after Record) {
	for _, s := range Sections() {
		keep(s, before[s.Name], after[s.Name])
	}
}

func uuid(v any) string {
	m, _ := v.(map[string]any)
	s, _ := m["@UUID"].(string)
	return s
}

// plain is a group's content without any UUID.
func plain(v any) string {
	var strip func(any) any
	strip = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			m := map[string]any{}
			for k, x := range v {
				if k != "@UUID" {
					m[k] = strip(x)
				}
			}
			return m
		case []any:
			l := make([]any, len(v))
			for i := range v {
				l[i] = strip(v[i])
			}
			return l
		}
		return v
	}
	b, _ := json.Marshal(strip(v)) //nolint:errcheck // it came from JSON
	return string(b)
}

func keep(def *Def, a, b any) {
	if def.Kids == nil {
		return
	}
	olds, news := list(a), list(b)
	used := make([]bool, len(olds))
	from := make([]any, len(news))
	pair := func(same func(x, y any) bool) {
		for i, y := range news {
			if from[i] != nil {
				continue
			}
			for j, x := range olds {
				if !used[j] && same(x, y) {
					from[i], used[j] = x, true
					break
				}
			}
		}
	}
	pair(func(x, y any) bool { return uuid(y) != "" && uuid(x) == uuid(y) })
	pair(func(x, y any) bool { return uuid(y) == "" && plain(x) == plain(y) })
	pair(func(x, y any) bool {
		return uuid(y) == "" && len(named[def.Name]) > 0 && label(def, x) == label(def, y)
	})
	if !def.Many() && len(olds) == 1 && len(news) == 1 && from[0] == nil {
		from[0] = olds[0]
	}
	for i, y := range news {
		ym, ok := y.(map[string]any)
		xm, had := from[i].(map[string]any)
		if !ok || !had {
			continue
		}
		if id := uuid(xm); id != "" && uuid(ym) == "" {
			ym["@UUID"] = id
		}
		for _, k := range def.Kids {
			keep(k, xm[k.Name], ym[k.Name])
		}
	}
}
