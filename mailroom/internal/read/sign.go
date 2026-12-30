package read

import (
	"image"
	"strings"
)

// Signature says whether the paper is signed. Present is yes, no or unclear.
type Signature struct {
	Present string
	How     string // ink or electronic
	Page    *Page
	Box     image.Rectangle // the ink, or the empty place where it belongs
	Date    *Fact
}

var signLabels = func() map[string][][]string {
	in := map[string][]string{
		PCS:     {"signature of physician or authorized clinician", "signature of physician", "physician signature", "physicians signature", "signature of attending physician", "signature of practitioner", "provider signature", "clinician signature", "signature of certifying clinician", "signed by", "signature", "signed"},
		Records: {"signature of patient", "patient signature", "signature of patient or representative", "authorized representative signature", "signature of requester", "signature"},
		Check:   {"authorized signature", "authorized signer", "signature", "authorized by"},
	}
	out := map[string][][]string{}
	for k, v := range in {
		for _, s := range v {
			out[k] = append(out[k], split(s))
		}
	}
	return out
}()

// sign looks for ink where a signature belongs. It does not judge whose
// signature it is.
func (s *Sheet) sign(g *Group) {
	labels := signLabels[g.Kind]
	if labels == nil {
		return
	}
	for _, p := range g.Pages {
		flat := strings.ReplaceAll(p.Text, "\n", " ")
		if m := eSigned.FindStringSubmatchIndex(flat); m != nil && g.Kind == PCS {
			if d, ok := ParseDate(flat[m[4]:m[5]]); ok {
				ws := p.span(m[0], m[1])
				s.Sign = &Signature{Present: "yes", How: "electronic", Page: p, Box: p.box(ws), Date: p.fact("signature_date", "date", valueAt{p.span(m[4], m[5]), d})}
				name := strings.TrimSpace(flat[m[2]:m[3]])
				if i := strings.IndexByte(name, ','); i > 0 {
					name = name[:i]
				}
				if n, ok := ParseName(name); ok {
					s.Put(p.fact("signer_name", "signer", valueAt{p.span(m[2], m[2]+len(name)), n}))
				}
				s.Put(s.Sign.Date)
				return
			}
		}
	}
	for _, p := range g.Pages {
		for _, l := range labels {
			at, n := -1, 0
			for i := len(p.W) - 1; i >= 0; i-- { // the last one on the page
				if m := p.phraseAt(i, l); m > 0 {
					first := i == p.Lines[p.line[i]][0] || p.gapBefore(i) > p.high*2
					next := i + m
					ends := next >= len(p.W) || p.line[next] != p.line[i] || strings.HasSuffix(p.W[next-1].Text, ":") || p.gapBefore(next) > p.high*3/2
					if first && ends || p.form(i, m) >= 2 {
						at, n = i, m
						break
					}
				}
			}
			if at < 0 {
				continue
			}
			s.Sign = p.signedAt(at, n)
			if s.Sign.Date != nil {
				s.Put(s.Sign.Date)
			}
			return
		}
	}
}

func (p *Page) signedAt(at, n int) *Signature {
	var words []int
	for _, i := range seq(at, n) {
		if p.W[i].Conf >= 0.4 || n == 1 { // not pen strokes caught between the words
			words = append(words, i)
		}
	}
	if words == nil {
		words = seq(at, n)
	}
	lab := p.box(words)
	h := max(p.high, lab.Dy())
	W := p.Img.Rect.Dx()
	// Where is the line to sign on: after the label, or above it?
	var over, beside *image.Rectangle
	for i := range p.Rules {
		r := p.Rules[i]
		if r.Min.Y > lab.Min.Y && r.Max.Y < lab.Max.Y+h && r.Max.X > lab.Max.X+2*h && r.Min.X < lab.Max.X+4*h && r.Max.X-lab.Max.X > W/9 {
			if beside == nil {
				beside = &r
			}
		} else if r.Max.Y <= lab.Min.Y+h/4 && r.Min.Y > lab.Min.Y-2*h && r.Min.X < lab.Max.X && r.Max.X > lab.Min.X {
			over = &r
		}
	}
	var place image.Rectangle
	switch {
	case beside != nil:
		place = image.Rect(lab.Max.X+h/3, beside.Min.Y-3*h, beside.Max.X, beside.Max.Y+h/2)
	case over != nil:
		place = image.Rect(over.Min.X, over.Min.Y-3*h, over.Max.X, over.Max.Y+h/3)
	default:
		if strings.HasSuffix(p.W[at+n-1].Text, ":") {
			place = image.Rect(lab.Max.X+h/3, lab.Min.Y-2*h, min(W, lab.Max.X+W*35/100), lab.Max.Y+h/2)
		} else {
			place = image.Rect(max(0, lab.Min.X-2*h), lab.Min.Y-3*h, min(W, max(lab.Max.X+2*h, lab.Min.X+W*30/100)), lab.Min.Y-h/6)
		}
	}
	place = place.Intersect(p.Clean.Rect)
	s := &Signature{Page: p, Box: place, How: "ink"}
	ink, box := p.scrawl(place)
	switch {
	case box.Dx() > W*8/100 && box.Dy() > h*8/10 && ink > h*8:
		s.Present, s.Box = "yes", box
	case box.Dx() > 2*h && box.Dy() > h/2 && ink > h*4:
		s.Present, s.Box = "unclear", box
	default:
		s.Present, s.How = "no", ""
	}
	s.Date = p.dateNear(lab, place, at+n)
	return s
}

// scrawl measures ink in an area that is not printed words, in points of a
// pen stroke, and the box around the largest cluster.
func (p *Page) scrawl(a image.Rectangle) (int, image.Rectangle) {
	w, h := a.Dx(), a.Dy()
	if w <= 0 || h <= 0 {
		return 0, image.Rectangle{}
	}
	dark := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dark[y*w+x] = p.Clean.Pix[(y+a.Min.Y)*p.Clean.Stride+x+a.Min.X] < 150
		}
	}
	for i, wd := range p.W {
		b := wd.Box.Inset(-2).Intersect(a)
		if b.Empty() || wd.Conf < 0.6 || len(p.low[i]) < 3 || wd.Box.Dy() > p.high*17/10 {
			continue
		}
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				dark[(y-a.Min.Y)*w+x-a.Min.X] = false
			}
		}
	}
	// Join strokes that nearly touch, then take the largest piece.
	seen := make([]bool, w*h)
	bestN := 0
	var best image.Rectangle
	reach := max(3, p.high/4)
	var stack []int
	for i := range dark {
		if !dark[i] || seen[i] {
			continue
		}
		n := 0
		r := image.Rect(i%w, i/w, i%w+1, i/w+1)
		stack = append(stack[:0], i)
		seen[i] = true
		for len(stack) > 0 {
			q := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			n++
			x, y := q%w, q/w
			r = r.Union(image.Rect(x, y, x+1, y+1))
			for dy := -reach; dy <= reach; dy++ {
				for dx := -reach; dx <= reach; dx++ {
					nx, ny := x+dx, y+dy
					if nx >= 0 && ny >= 0 && nx < w && ny < h && dark[ny*w+nx] && !seen[ny*w+nx] {
						seen[ny*w+nx] = true
						stack = append(stack, ny*w+nx)
					}
				}
			}
		}
		if n > bestN && r.Dx() > p.high {
			bestN, best = n, r
		}
	}
	return bestN, best.Add(a.Min)
}

// dateNear finds the date written beside a signature.
func (p *Page) dateNear(lab, place image.Rectangle, after int) *Fact {
	zone := image.Rect(lab.Min.X, min(place.Min.Y, lab.Min.Y)-p.high, p.Img.Rect.Dx(), max(place.Max.Y, lab.Max.Y)+p.high*3/2)
	for _, m := range anyDate.FindAllStringIndex(p.Text, -1) {
		ws := p.span(m[0], m[1])
		if b := p.box(ws); len(ws) > 0 && b.Overlaps(zone) && b.Min.X > lab.Min.X+p.high*4 {
			if v, ok := ParseDate(p.Text[m[0]:m[1]]); ok {
				return p.fact("signature_date", "date", valueAt{ws, v})
			}
		}
	}
	return nil
}
