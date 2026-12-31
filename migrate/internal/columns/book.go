package columns

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"loadedmile/migrate/internal/table"
	"loadedmile/migrate/internal/value"
)

// ErrAnswer is an approval that leaves something open or makes no sense.
var ErrAnswer = errors.New("cannot approve")

// Book holds every mapping, by layout.
type Book struct {
	Mappings []*Mapping `json:"mappings"`
	Agencies []Agency   `json:"-"` // from the settings
}

// Load reads a book. A missing file is an empty book.
func Load(path string) (*Book, error) {
	b := &Book{}
	x, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(x, b); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return b, nil
}

// Of finds a layout's mapping.
func (b *Book) Of(layout string) *Mapping {
	for _, m := range b.Mappings {
		if m.Layout == layout {
			return m
		}
	}
	return nil
}

// Group puts tables with the same headings together, in a steady order.
func Group(ts []*table.Table) (order []string, by map[string][]*table.Table) {
	by = map[string][]*table.Table{}
	for _, t := range ts {
		if len(t.Columns) == 0 {
			continue
		}
		l := LayoutOf(t)
		if by[l] == nil {
			order = append(order, l)
		}
		by[l] = append(by[l], t)
	}
	return order, by
}

// Plan returns the mappings for these tables. What was approved before is used
// again; only what is new is asked.
func (b *Book) Plan(ts []*table.Table) []*Mapping {
	order, by := Group(ts)
	var out []*Mapping
	for _, l := range order {
		m := Guess(by[l], b.Agencies)
		if m.Status == Standard {
			out = append(out, m)
			b.put(m)
			continue
		}
		if old := b.Of(l); old != nil && old.Holds == Nothing && old.ApprovedBy != "" {
			old.Tables = m.Tables
			out = append(out, old)
			continue
		} else if old != nil && old.ApprovedBy != "" {
			m.Holds, m.Holding, m.CreditsNegative, m.Without = old.Holds, 1, old.CreditsNegative, old.Without
			for i := range m.Columns {
				if i < len(old.Columns) && old.Columns[i].Name == m.Columns[i].Name {
					was := old.Columns[i]
					c := &m.Columns[i]
					c.Field, c.Order = was.Field, was.said()
					if c.State != Private {
						c.State, c.Sure, c.Why = Sure, 1, "Approved before by "+old.ApprovedBy+"."
						if c.Field == "" {
							c.State = Unused
						}
					}
				}
			}
			m.settle(by[l], old)
			m.ApprovedBy, m.ApprovedOn = old.ApprovedBy, old.ApprovedOn
			if len(m.Ask) == 0 {
				m.Status = Approved
			}
		} else if near := b.near(m); near != nil {
			names := map[string]Column{}
			for _, c := range near.Columns {
				names[strings.ToLower(c.Name)] = c
			}
			taken := map[string]bool{}
			m.Holds, m.Holding, m.CreditsNegative = near.Holds, 1, near.CreditsNegative
			for i := range m.Columns {
				if was, ok := names[strings.ToLower(m.Columns[i].Name)]; ok && m.Columns[i].State != Private {
					c := &m.Columns[i]
					c.Field, c.Order, c.State, c.Sure, c.Why = was.Field, was.said(), Sure, 1, "Same heading as in a layout "+near.ApprovedBy+" approved."
					if c.Field == "" {
						c.State = Unused
					}
					taken[c.Field] = true
				}
			}
			for i := range m.Columns {
				c := &m.Columns[i]
				if _, ok := names[strings.ToLower(c.Name)]; !ok && c.Field != "" && (taken[c.Field] || !Allowed(m.Holds, c.Field)) {
					c.Field, c.State, c.Why = "", Check, "A new column. Its best meaning is already taken."
				}
			}
			m.settle(by[l], near)
		}
		out = append(out, m)
		b.put(m)
	}
	return out
}

// said is the date order somebody or the dates themselves settled. A guess is not one, or
// the question would go away because it was asked.
func (c Column) said() value.Order {
	if c.Open {
		return ""
	}
	return c.Order
}

// Wait keeps an approved layout open because a column was given dates to hold, and nobody
// has looked yet whether they can be read both ways.
func (b *Book) Wait(layout string) {
	m := b.Of(layout)
	if m == nil {
		return
	}
	for _, c := range m.Columns {
		if f := byName[c.Field]; c.Open && f != nil && f.Type == "date" {
			m.Status = Waiting
			m.Ask = append(m.Ask, "dates: "+c.Name+" now holds dates; read the files again (plan) to see whether they can be read two ways")
		}
	}
}

// Asking says whether an approved layout has a question that came up with the answers.
func (m *Mapping) Asking() bool {
	for _, c := range m.Columns {
		if f := byName[c.Field]; c.Open && f != nil && f.Type == "date" {
			return true
		}
	}
	return false
}

// Again redoes one waiting layout for the kind of table a person says it is.
func (b *Book) Again(layout, holds string, ts []*table.Table) (*Mapping, error) {
	if !contains(Kinds, holds) {
		return nil, fmt.Errorf("%w: holds must be one of %s", ErrAnswer, strings.Join(Kinds, ", "))
	}
	_, by := Group(ts)
	if by[layout] == nil || by[layout][0].Fixed {
		return nil, fmt.Errorf("%w: there is no such layout to change", ErrAnswer)
	}
	m := GuessAs(by[layout], holds, b.Agencies)
	b.put(m)
	return m, nil
}

func (b *Book) near(m *Mapping) *Mapping {
	var best *Mapping
	top := 0.7
	for _, o := range b.Mappings {
		if o.Status != Approved || o.Layout == m.Layout {
			continue
		}
		have := map[string]bool{}
		for _, c := range o.Columns {
			have[strings.ToLower(c.Name)] = true
		}
		n := 0
		for _, c := range m.Columns {
			if have[strings.ToLower(c.Name)] {
				n++
			}
		}
		if s := float64(n) / float64(max(len(m.Columns), len(o.Columns))); s > top {
			best, top = o, s
		}
	}
	return best
}

func (b *Book) put(m *Mapping) {
	for i, o := range b.Mappings {
		if o.Layout == m.Layout {
			b.Mappings[i] = m
			return
		}
	}
	b.Mappings = append(b.Mappings, m)
}

// Answer is what a person says about one layout. Everything in the mapping's ask
// list has to be covered. Naming a column with the field already proposed
// confirms it.
type Answer struct {
	Layout          string                       `json:"layout_id"`
	Person          string                       `json:"person"`
	Date            string                       `json:"date"`
	Holds           string                       `json:"holds,omitempty"`
	Columns         map[string]string            `json:"columns,omitempty"`    // column: field, or "" to keep it beside the record
	DateOrder       map[string]value.Order       `json:"date_order,omitempty"` // column: month_first or day_first
	Words           map[string]map[string]string `json:"words,omitempty"`      // field: word: meaning
	CreditsNegative *bool                        `json:"credits_negative,omitempty"`
	Without         []string                     `json:"without,omitempty"` // facts from the ask list this file does not hold, as they stand there after "missing: "
}

// Approve applies a person's answers. Nothing changes unless all of it is good.
func (b *Book) Approve(a Answer) (*Mapping, error) {
	fail := func(f string, x ...any) (*Mapping, error) {
		return nil, fmt.Errorf("%w: %s", ErrAnswer, fmt.Sprintf(f, x...))
	}
	old := b.Of(a.Layout)
	if old == nil {
		return fail("there is no layout %q", a.Layout)
	}
	if old.Status == Standard {
		return fail("this format defines its own columns, there is nothing to approve")
	}
	if strings.TrimSpace(a.Person) == "" || len(a.Date) != 10 {
		return fail("give the person's name and the date")
	}
	var m Mapping
	x, _ := json.Marshal(old)
	json.Unmarshal(x, &m)
	if a.Holds != "" {
		if a.Holds == Nothing {
			// A cover page or a list of codes. Its rows are counted as not records.
			m.Holds, m.Holding, m.Words = Nothing, 1, map[string]map[string]string{}
			for i := range m.Columns {
				m.Columns[i].Field, m.Columns[i].State = "", Unused
			}
			m.Status, m.ApprovedBy, m.ApprovedOn, m.Ask = Approved, a.Person, a.Date, []string{}
			b.put(&m)
			return &m, nil
		}
		if !contains(Kinds, a.Holds) {
			return fail("holds must be %s or one of %s", Nothing, strings.Join(Kinds, ", "))
		}
		m.Holds = a.Holds
	}
	at := map[string]int{}
	for i, c := range m.Columns {
		at[c.Name] = i
	}
	for n, f := range a.Columns {
		i, ok := at[n]
		if !ok {
			return fail("there is no column %q", n)
		}
		c := &m.Columns[i]
		if f != "" && byName[f] == nil {
			return fail("there is no field %q", f)
		}
		if c.State == Private && f != "" {
			return fail("column %q looks private and can not be brought in", n)
		}
		if t := byName[f]; f != c.Field && t != nil && t.Type == "date" {
			c.Order, c.Open = "", true // its dates have not been looked at as dates
		}
		c.Field, c.Sure, c.Why = f, 1, "Set by "+a.Person+"."
		if c.State != Private && c.State != Blank {
			c.State = Sure
			if f == "" {
				c.State = Unused
			}
		}
	}
	seen := map[string]string{}
	for _, c := range m.Columns {
		if c.Field == "" {
			continue
		}
		if !Allowed(m.Holds, c.Field) {
			return fail("a table of %s can not hold %q (column %q)", m.Holds, c.Field, c.Name)
		}
		if o := seen[c.Field]; o != "" {
			return fail("columns %q and %q both claim %q", o, c.Name, c.Field)
		}
		seen[c.Field] = c.Name
	}
	if miss := Missing(m.Holds, m.Columns); len(miss) > 0 {
		return fail("a table of %s still needs: %s", m.Holds, strings.Join(miss, "; "))
	}
	for n, o := range a.DateOrder {
		i, ok := at[n]
		if !ok || o != value.MonthFirst && o != value.DayFirst {
			return fail("date order for %q must be month_first or day_first", n)
		}
		m.Columns[i].Order, m.Columns[i].Open = o, false
	}
	for f, w := range a.Words {
		choices := Choices[f]
		if f == "agency" {
			for _, x := range b.Agencies {
				choices = append(choices, x.AgencyID)
			}
		}
		if choices == nil {
			return fail("%q does not hold words from a list", f)
		}
		if m.Words[f] == nil {
			m.Words[f] = map[string]string{}
		}
		for k, v := range w {
			if !contains(choices, v) {
				return fail("%q can mean only: %s", k, strings.Join(choices, ", "))
			}
			m.Words[f][k] = v
		}
	}
	if a.CreditsNegative != nil {
		m.CreditsNegative = *a.CreditsNegative
	}
	var open []string
	for _, q := range m.Ask {
		what, rest, _ := strings.Cut(q, ": ")
		switch what {
		case "holds":
			if a.Holds == "" {
				open = append(open, q)
			}
		case "column":
			if _, ok := a.Columns[rest]; !ok {
				open = append(open, q)
			}
		case "dates":
			ok := false
			for n := range a.DateOrder {
				ok = ok || strings.HasPrefix(rest, n+" ")
			}
			for n, f := range a.Columns {
				ok = ok || f == "" && strings.HasPrefix(rest, n+" ")
			}
			if !ok {
				open = append(open, q)
			}
		case "missing":
			// Settled when a column was given that meaning, when the person said that the file
			// does not have it, or when every column nobody knew was looked at one by one.
			looked := true
			for _, n := range m.NotKnown {
				_, ok := a.Columns[n]
				looked = looked && ok
			}
			if contains(Lacks(m.Holds, m.Columns), rest) && !contains(a.Without, rest) && !looked {
				open = append(open, q+" (not recognized: "+strings.Join(m.NotKnown, ", ")+")")
			}
		case "sign":
			if a.CreditsNegative == nil {
				open = append(open, q)
			}
		}
	}
	for f, w := range m.Words {
		if seen[f] == "" {
			delete(m.Words, f)
			continue
		}
		for _, u := range Unknown(w) {
			open = append(open, fmt.Sprintf("word: %s %q", f, u))
		}
	}
	if len(open) > 0 {
		sort.Strings(open)
		return fail("still open: %s", strings.Join(open, "; "))
	}
	m.Without = Lacks(m.Holds, m.Columns)
	m.NotKnown = nil
	m.Status, m.ApprovedBy, m.ApprovedOn, m.Ask = Approved, a.Person, a.Date, []string{}
	b.put(&m)
	return &m, nil
}
