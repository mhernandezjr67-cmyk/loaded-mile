package read

import (
	"context"
	"image"
	"strings"

	"loadedmile/mailroom/internal/scan"
)

// Again looks at each fact a second time, alone and enlarged, and notes
// whether the two readings agree. Text from the PDF itself is not in doubt.
func (s *Sheet) Again(ctx context.Context, k Known) {
	by := map[*Page][]*Fact{}
	add := func(f *Fact) {
		if f == nil || f.Type == "text" || f.Box.Empty() {
			return
		}
		if f.Page.Typed {
			f.Again = "same"
			return
		}
		by[f.Page] = append(by[f.Page], f)
	}
	for _, n := range s.Order {
		add(s.Facts[n])
	}
	for _, r := range s.Rows {
		for _, f := range []*Fact{r.Claim, r.Name, r.Date, r.Billed, r.Allowed, r.Paid, r.Owes} {
			add(f)
		}
	}
	for _, d := range append([]*Deadline{s.Deadline}, s.Others...) {
		if d != nil && d.How == "stated" {
			add(d.Quote)
		} else if d != nil {
			add(d.Count)
		}
	}
	for p, fs := range by {
		var areas []image.Rectangle
		for _, f := range fs {
			areas = append(areas, f.Box)
		}
		got, err := p.Look(ctx, areas)
		if err != nil {
			continue // Again stays empty, so nothing counts as read twice
		}
		for i, f := range fs {
			f.compare(got[i], p, k)
		}
	}
}

func (f *Fact) compare(ws []scan.Word, p *Page, k Known) {
	f.Again = "unread"
	q := &Page{Reading: p.Reading}
	c := 1.0
	for _, w := range ws {
		q.W = append(q.W, w)
		q.low = append(q.low, norm(w.Text))
		q.line = append(q.line, 0)
		c = min(c, w.Conf)
	}
	if len(ws) == 0 {
		return
	}
	all := seq(0, len(q.W))
	var v any
	ok := false
	if f.Name == "amount_in_words_cents" {
		q.setLines()
		v, _, ok = anyMoney(q)
	} else if at, o := q.parse(f.Type, all); o {
		v, ok = at.val, true
	} else if f.Type == "id" {
		if x, o := ParseID(strings.ReplaceAll(q.join(all), " ", "")); o {
			v, ok = x, true
		}
	} else if f.Name == "denial_code" {
		if m := denyShape.FindStringSubmatch(q.join(all)); m != nil {
			v, ok = strings.ToUpper(strings.NewReplacer("0", "O").Replace(m[1]))+"-"+digitFix.Replace(m[2]), true
		}
	}
	if !ok {
		return
	}
	if v == f.Value {
		f.Again = "same"
		return
	}
	f.Again, f.Other = "different", v
	// When only one of the two is a number we know, that one is right.
	if f.Type == "id" {
		a, b := k.IDs[Canon(f.Str())], k.IDs[Canon(v.(string))]
		if a == f.Name && Canon(f.Str()) == Canon(v.(string)) {
			f.Again = "same"
		} else if a != f.Name && b == f.Name {
			f.Value, f.Other = v, f.Value
			f.Again = "same"
		}
	}
}

func anyMoney(q *Page) (any, []int, bool) {
	c, ws, ok := q.AmountInWords()
	return c, ws, ok
}
