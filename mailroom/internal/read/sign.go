package read

import (
	"image"
	"regexp"
	"sort"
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

var (
	signWord  = regexp.MustCompile(`(?i)^(?:attending|ordering|certifying)\s+(?:physician|provider|clinician):$|\b(?:signature|signed(?:\s+by)?|signer|sign\s+here)\b`)
	signNot   = regexp.MustCompile(`(?i)date\s+signed|signature\s+date|signature\s+form|signature\s+page|\bbelow\b|\bsection\b|\bwitness|on\s+file|electronically|signed\s+(?:pcs|copy|form)`)
	signOther = regexp.MustCompile(`(?i)\bpatient|\bcrew|\bbeneficiary|\brepresentative|\bguardian|\bemt\b|\bparamedic|\bdriver|\breceiving`)
	signRole  = regexp.MustCompile(`(?i)physician|clinician|practitioner|professional|provider|doctor|authorized|attending`)
)

// signPlaces finds the labels that mark where to sign, best first.
func (p *Page) signPlaces(kind string) [][]int {
	type place struct {
		ws []int
		n  float64
	}
	var all []place
	for k, l := range p.Lines {
		for a := 0; a < len(l); {
			b := a + 1
			for b < len(l) && p.gapBefore(l[b]) < p.high*3/2 && !strings.HasSuffix(p.W[l[b-1]].Text, ":") {
				b++
			}
			var ws []int
			for _, i := range l[a:b] { // not pen strokes caught between the words
				if p.W[i].Conf >= 0.4 {
					ws = append(ws, i)
				}
			}
			a = b
			t := p.join(ws)
			for _, i := range ws { // "Signattire" on a poor copy
				if g := p.low[i]; g != "signature" && len(g) >= 8 && edits(g, "signature", 2) <= 2 {
					t = strings.Replace(t, p.W[i].Text, "Signature", 1)
				}
			}
			if len(ws) == 0 || len(ws) > 11 || !signWord.MatchString(t) || signNot.MatchString(t) || strings.HasSuffix(t, ".") {
				continue
			}
			n := float64(k) * 0.01 // lower on the page is likelier
			if signRole.MatchString(t) {
				n += 2
			}
			if signOther.MatchString(t) {
				if kind == PCS && !signRole.MatchString(t) {
					continue
				}
				if kind == Records {
					n += 2
				}
			}
			all = append(all, place{ws, n})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].n > all[j].n })
	var out [][]int
	for _, x := range all {
		out = append(out, x.ws)
	}
	return out
}

// sign looks for ink where a signature belongs. It does not judge whose
// signature it is.
func (s *Sheet) sign(g *Group) {
	if g.Kind != PCS && g.Kind != Records && g.Kind != Check {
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
		if at := p.signPlaces(g.Kind); len(at) > 0 {
			s.Sign = p.signedAt(at[0])
			if s.Sign.Date != nil {
				s.Put(s.Sign.Date)
			}
			return
		}
	}
}

func (p *Page) signedAt(words []int) *Signature {
	lab := p.box(words)
	last := words[len(words)-1]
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
		} else if r.Max.Y <= lab.Min.Y+h/4 && r.Min.Y > lab.Min.Y-4*h && r.Min.X < lab.Max.X && r.Max.X > lab.Min.X {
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
		if strings.HasSuffix(p.W[last].Text, ":") {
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
	s.Date = p.dateNear(lab, place)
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
func (p *Page) dateNear(lab, place image.Rectangle) *Fact {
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
