package golive

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"loadedmile/claims/engine"
)

// mixedPayers lists payer numbers that stand under different names, and names that stand
// under different numbers. One of them may send claims to the wrong payer, where they
// come back or, worse, wait. Different spellings of one name are listed too: only a
// person can tell.
func mixedPayers(b *engine.Batch) []Need {
	type count map[string]int
	names, ids, shown := map[string]count{}, map[string]count{}, map[string]string{}
	plain := func(s string) string {
		return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return ' '
		}, strings.ToUpper(s))), " ")
	}
	put := func(m map[string]count, k, v string) {
		if m[k] == nil {
			m[k] = count{}
		}
		m[k][v]++
	}
	for i := range b.Trips {
		for _, p := range b.Trips[i].Payers {
			id, name := engine.PayerID(p.OfficeAllyID), plain(p.Name)
			if id == "" || name == "" {
				continue
			}
			put(names, id, name)
			put(ids, name, id)
			if shown[name] == "" {
				shown[name] = p.Name
			}
		}
	}
	list := func(c count, word func(string) string) string {
		keys := []string{}
		for k := range c {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if c[keys[i]] != c[keys[j]] {
				return c[keys[i]] > c[keys[j]]
			}
			return keys[i] < keys[j]
		})
		out := []string{}
		for _, k := range keys[:min(len(keys), 6)] {
			out = append(out, fmt.Sprintf("%s (%s)", word(k), trips(c[k])))
		}
		if len(keys) > 6 {
			out = append(out, fmt.Sprintf("%d more", len(keys)-6))
		}
		return strings.Join(out, ", ")
	}
	total := func(c count) (n int) {
		for _, x := range c {
			n += x
		}
		return
	}
	out := []Need{}
	add := func(m map[string]count, f func(key string, c count) Need) {
		keys := []string{}
		for k, c := range m {
			if len(c) > 1 {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			out = append(out, f(k, m[k]))
		}
	}
	add(names, func(id string, c count) Need {
		return Need{PayerID: id, Stops: WrongPayer, Trips: total(c), What: "The payer number " + id + " stands under more than one name: " + list(c, func(n string) string { return shown[n] }) + ". Unless these are one payer, some claims go to the wrong one."}
	})
	add(ids, func(name string, c count) Need {
		return Need{PayerName: shown[name], Stops: WrongPayer, Trips: total(c), What: shown[name] + " stands under more than one payer number: " + list(c, func(id string) string { return id }) + ". Look up on Office Ally's payer list which one is right for ambulance claims."}
	})
	return out
}

func trips(n int) string {
	if n == 1 {
		return "1 trip"
	}
	return fmt.Sprintf("%d trips", n)
}
