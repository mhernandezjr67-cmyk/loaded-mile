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
		if f == nil || f.Type == "text" || f.Type == "relation" || f.Box.Empty() {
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
	defer s.amountsAgree()
	for p, fs := range by {
		var areas []image.Rectangle
		from := make([]int, len(fs)+1)
		for i, f := range fs {
			for _, r := range f.Parts {
				areas = append(areas, p.roomy(r))
			}
			if f.Parts == nil {
				areas = append(areas, p.roomy(f.Box))
			}
			from[i+1] = len(areas)
		}
		got, err := p.Look(ctx, areas)
		if err != nil {
			continue // Again stays empty, so nothing counts as read twice
		}
		for i, f := range fs {
			var ws []scan.Word
			for _, g := range got[from[i]:from[i+1]] {
				ws = append(ws, g...)
			}
			f.compare(ws, p, k)
		}
	}
}

// roomy widens a box to its neighbours, so that letters the first reading cut
// off are seen by the second.
func (p *Page) roomy(b image.Rectangle) image.Rectangle {
	l, r := b.Min.X-2*p.high, b.Max.X+2*p.high
	for _, w := range p.W {
		if w.Conf < 0.3 || w.Box.Max.Y < b.Min.Y+b.Dy()/3 || w.Box.Min.Y > b.Max.Y-b.Dy()/3 {
			continue
		}
		if w.Box.Max.X <= b.Min.X+2 {
			l = max(l, w.Box.Max.X+4)
		}
		if w.Box.Min.X >= b.Max.X-2 {
			r = min(r, w.Box.Min.X-4)
		}
	}
	return image.Rect(min(l, b.Min.X), b.Min.Y, max(r, b.Max.X), b.Max.Y)
}

func (f *Fact) compare(ws []scan.Word, p *Page, k Known) {
	f.Again = "unread"
	q := &Page{Reading: p.Reading}
	c := 1.0
	for _, w := range ws {
		// The edge of the last word or a colon often shows at the side.
		if w.Text = strings.TrimLeft(w.Text, "~:;.,|_-—–'‘’\"“”*«»()[]{}"); norm(w.Text) == "" {
			continue
		}
		q.W = append(q.W, w)
		q.low = append(q.low, norm(w.Text))
		q.line = append(q.line, 0)
		c = min(c, w.Conf)
	}
	if len(q.W) == 0 {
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
			v, ok = denyGroup(m[1])+"-"+digitFix.Replace(m[2]), true
		}
	}
	if !ok {
		return
	}
	if x, _ := v.(string); f.Name == "patient_dob" && len(x) == 10 && len(f.Str()) == 10 && x[2:] == f.Str()[2:] {
		v = f.Value // the century was settled above
	}
	if v == f.Value {
		f.Again = "same"
		f.Conf = max(f.Conf, c) // two readings agree, and the enlarged one is the clearer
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

// amountsAgree settles a check whose figures and words say the same: two
// separate prints of one amount are better proof than reading either again.
func (s *Sheet) amountsAgree() {
	a, w := s.Get("amount_cents"), s.Get("amount_in_words_cents")
	if a == nil || w == nil {
		return
	}
	for _, x := range []any{a.Value, a.Other} {
		for _, y := range []any{w.Value, w.Other} {
			if x != nil && x == y {
				a.Value, w.Value = x, x
				a.Again, w.Again = "same", "same"
				a.Conf, w.Conf = max(a.Conf, 0.9), max(w.Conf, 0.9)
				return
			}
		}
	}
}

func anyMoney(q *Page) (any, []int, bool) {
	c, ws, ok := q.AmountInWords()
	return c, ws, ok
}
