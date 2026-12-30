package scan

import (
	"image"
	"math"
	"sort"
)

// Affine maps a point on the straightened page to the page as it arrived.
type Affine struct{ A, B, C, D, E, F float64 }

func (m Affine) At(x, y float64) (float64, float64) {
	return m.A*x + m.B*y + m.C, m.D*x + m.E*y + m.F
}

// then returns the map that applies n first and m second.
func (m Affine) after(n Affine) Affine {
	return Affine{
		m.A*n.A + m.B*n.D, m.A*n.B + m.B*n.E, m.A*n.C + m.B*n.F + m.C,
		m.D*n.A + m.E*n.D, m.D*n.B + m.E*n.E, m.D*n.C + m.E*n.F + m.F,
	}
}

func quarter(k, w, h int) (Affine, int, int) {
	switch k & 3 {
	case 1: // turn the page a quarter clockwise
		return Affine{0, 1, 0, -1, 0, float64(h)}, h, w
	case 2:
		return Affine{-1, 0, float64(w), 0, -1, float64(h)}, w, h
	case 3:
		return Affine{0, -1, float64(w), 1, 0, 0}, h, w
	}
	return Affine{1, 0, 0, 0, 1, 0}, w, h
}

func warp(src *image.Gray, m Affine, w, h int) *image.Gray {
	dst := White(w, h)
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	for y := 0; y < h; y++ {
		fx, fy := m.At(0.5, float64(y)+0.5)
		row := dst.Pix[y*dst.Stride:]
		for x := 0; x < w; x++ {
			px, py := fx-0.5, fy-0.5
			fx += m.A
			fy += m.D
			x0, y0 := int(math.Floor(px)), int(math.Floor(py))
			if x0 < 0 || y0 < 0 || x0+1 >= sw || y0+1 >= sh {
				if x0 >= -1 && y0 >= -1 && x0 < sw && y0 < sh {
					cx, cy := min(max(x0, 0), sw-1), min(max(y0, 0), sh-1)
					row[x] = src.Pix[cy*src.Stride+cx]
				}
				continue
			}
			ax, ay := px-float64(x0), py-float64(y0)
			i := y0*src.Stride + x0
			a, b := float64(src.Pix[i]), float64(src.Pix[i+1])
			c, d := float64(src.Pix[i+src.Stride]), float64(src.Pix[i+src.Stride+1])
			row[x] = uint8(a*(1-ax)*(1-ay) + b*ax*(1-ay) + c*(1-ax)*ay + d*ax*ay + 0.5)
		}
	}
	return dst
}

// Upright is a page after straightening and cleaning.
type Upright struct {
	Img    *image.Gray // what a person is shown
	Clean  *image.Gray // even background, strong ink, no ruled lines: for reading
	Rules  []image.Rectangle
	Back   Affine // from Img to the page as it arrived
	Skew   float64
	W0, H0 int     // size of the page as it arrived
	Turn   int     // quarter turns clockwise that were needed
	Ink    float64 // share of the page that is ink
}

// Straighten turns the page by the given quarter turns, removes any tilt and
// evens out the lighting.
func Straighten(src *image.Gray, turn int, level bool) *Upright {
	w0, h0 := src.Rect.Dx(), src.Rect.Dy()
	src = dropEdges(src)
	q, w, h := quarter(turn, w0, h0)
	ink := inkPoints(even(shrinkWarp(src, q, w, h, 3)))
	deg := 0.0
	if level {
		deg = bestAngle(ink, w/3, h/3)
	}
	m := q
	W, H := w, h
	if math.Abs(deg) >= 0.15 {
		s, c := math.Sincos(deg * math.Pi / 180)
		W, H = int(float64(w)*c+float64(h)*math.Abs(s)), int(float64(h)*c+float64(w)*math.Abs(s))
		rot := Affine{c, -s, float64(w)/2 - c*float64(W)/2 + s*float64(H)/2, s, c, float64(h)/2 - s*float64(W)/2 - c*float64(H)/2}
		m = q.after(rot)
	} else {
		deg = 0
	}
	u := &Upright{Back: m, Skew: deg, Turn: turn & 3, W0: w0, H0: h0}
	u.Img = warp(src, m, W, H)
	u.Clean = even(u.Img)
	if n := specks(u.Clean); n > 0.35 {
		u.Clean = median(u.Clean)
	}
	u.Rules = dropRules(u.Clean)
	n := 0
	for _, p := range u.Clean.Pix {
		if p < 128 {
			n++
		}
	}
	u.Ink = float64(n) / float64(len(u.Clean.Pix))
	return u
}

// Size is the width and height of the page as it arrived.
func (u *Upright) Size() (float64, float64) { return float64(u.W0), float64(u.H0) }

// Sideways reports whether the lines of text run up the page.
func Sideways(src *image.Gray) bool {
	src = dropEdges(src)
	w, h := src.Rect.Dx(), src.Rect.Dy()
	id, _, _ := quarter(0, w, h)
	small := even(shrinkWarp(src, id, w, h, 3))
	up := inkPoints(small)
	side := make([]pt, len(up))
	for i, p := range up {
		side[i] = pt{p.y, p.x}
	}
	w3, h3 := w/3, h/3
	return profile(side, bestAngle(side, h3, w3), h3, w3)*float64(w3)/float64(h3) > 1.35*profile(up, bestAngle(up, w3, h3), w3, h3)
}

func shrinkWarp(src *image.Gray, m Affine, w, h, k int) *image.Gray {
	full := src
	if m != (Affine{1, 0, 0, 0, 1, 0}) {
		full = warp(src, m, w, h)
	}
	W, H := w/k, h/k
	out := image.NewGray(image.Rect(0, 0, W, H))
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			s := 0
			for j := 0; j < k; j++ {
				for i := 0; i < k; i++ {
					s += int(full.Pix[(y*k+j)*full.Stride+x*k+i])
				}
			}
			out.Pix[y*out.Stride+x] = uint8(s / (k * k))
		}
	}
	return out
}

type pt struct{ x, y int }

func inkPoints(g *image.Gray) []pt {
	var out []pt
	w, h := g.Rect.Dx(), g.Rect.Dy()
	for y := 4; y < h-4; y++ {
		for x := 4; x < w-4; x++ {
			if g.Pix[y*g.Stride+x] < 140 {
				out = append(out, pt{x, y})
			}
		}
	}
	return out
}

// profile is high when ink falls into sharp rows at this tilt.
func profile(ink []pt, deg float64, w, h int) float64 {
	t := math.Tan(deg * math.Pi / 180)
	rows := make([]float64, h+w+2)
	off := float64(w) / 2
	for _, p := range ink {
		if r := int(float64(p.y) - t*(float64(p.x)-off) + float64(w)/2); r >= 0 && r < len(rows) {
			rows[r]++
		}
	}
	s := 0.0
	for i := 1; i < len(rows); i++ {
		d := rows[i] - rows[i-1]
		s += d * d
	}
	return s
}

func bestAngle(ink []pt, w, h int) float64 {
	if len(ink) < 200 {
		return 0
	}
	if len(ink) > 60000 {
		step := len(ink)/60000 + 1
		var few []pt
		for i := 0; i < len(ink); i += step {
			few = append(few, ink[i])
		}
		ink = few
	}
	best, at := -1.0, 0.0
	for d := -14.0; d <= 14; d += 0.5 {
		if s := profile(ink, d, w, h); s > best {
			best, at = s, d
		}
	}
	for _, step := range []float64{0.1} {
		c := at
		for d := c - 0.5; d <= c+0.5; d += step {
			if s := profile(ink, d, w, h); s > best {
				best, at = s, d
			}
		}
	}
	return at
}

// even divides out the lighting and paper colour, then stretches faded ink to
// full strength.
func even(g *image.Gray) *image.Gray {
	const cell = 24
	w, h := g.Rect.Dx(), g.Rect.Dy()
	cw, ch := (w+cell-1)/cell, (h+cell-1)/cell
	paper := make([]float64, cw*ch)
	for cy := 0; cy < ch; cy++ {
		for cx := 0; cx < cw; cx++ {
			var hist [256]int
			n := 0
			for y := cy * cell; y < min(h, (cy+1)*cell); y++ {
				for _, p := range g.Pix[y*g.Stride+cx*cell : y*g.Stride+min(w, (cx+1)*cell)] {
					hist[p]++
					n++
				}
			}
			need, v := n/5, 255
			for ; v > 0 && need >= hist[v]; v-- {
				need -= hist[v]
			}
			paper[cy*cw+cx] = float64(v)
		}
	}
	// A cell full of ink borrows the paper around it.
	grown := make([]float64, len(paper))
	for cy := 0; cy < ch; cy++ {
		for cx := 0; cx < cw; cx++ {
			var near []float64
			for y := max(0, cy-2); y <= min(ch-1, cy+2); y++ {
				for x := max(0, cx-2); x <= min(cw-1, cx+2); x++ {
					near = append(near, paper[y*cw+x])
				}
			}
			sort.Float64s(near)
			grown[cy*cw+cx] = math.Max(near[len(near)*7/10], 40)
		}
	}
	out := image.NewGray(image.Rect(0, 0, w, h))
	var hist [256]int
	for y := 0; y < h; y++ {
		fy := math.Max(0, math.Min(float64(ch-1), (float64(y)+0.5)/cell-0.5))
		y0 := int(fy)
		y1 := min(ch-1, y0+1)
		ay := fy - float64(y0)
		for x := 0; x < w; x++ {
			fx := math.Max(0, math.Min(float64(cw-1), (float64(x)+0.5)/cell-0.5))
			x0 := int(fx)
			x1 := min(cw-1, x0+1)
			ax := fx - float64(x0)
			bg := (grown[y0*cw+x0]*(1-ax)+grown[y0*cw+x1]*ax)*(1-ay) + (grown[y1*cw+x0]*(1-ax)+grown[y1*cw+x1]*ax)*ay
			v := uint8(math.Min(255, float64(g.Pix[y*g.Stride+x])/bg*255))
			out.Pix[y*out.Stride+x] = v
			hist[v]++
		}
	}
	// Ink is taken as the darkest one percent or so of the page.
	need, dark := w*h/120, 0
	for ; dark < 200 && need > 0; dark++ {
		need -= hist[dark]
	}
	if dark > 225 {
		dark = 225
	}
	hi := 255 - (255-float64(dark))*0.18
	lo := float64(dark)
	if hi-lo < 12 {
		return out // nothing on the page
	}
	var lut [256]uint8
	for i := range lut {
		lut[i] = uint8(math.Max(0, math.Min(255, (float64(i)-lo)/(hi-lo)*255)))
	}
	for i, p := range out.Pix {
		out.Pix[i] = lut[p]
	}
	return out
}

// dropEdges whitens what lies around the page: the dark band a scanner leaves,
// or the table under a photographed sheet.
func dropEdges(g *image.Gray) *image.Gray {
	out := image.NewGray(g.Rect)
	copy(out.Pix, g.Pix)
	w, h := g.Rect.Dx(), g.Rect.Dy()
	var hist [256]int
	for _, p := range g.Pix {
		hist[p]++
	}
	need, paper := len(g.Pix)/5, 255
	for ; paper > 0 && need >= hist[paper]; paper-- {
		need -= hist[paper]
	}
	dark := uint8(paper * 6 / 10)
	seen := make([]bool, w*h)
	var stack []int
	push := func(x, y int) {
		if i := y*w + x; !seen[i] && g.Pix[y*g.Stride+x] < dark {
			seen[i] = true
			stack = append(stack, i)
		}
	}
	for x := 0; x < w; x++ {
		push(x, 0)
		push(x, h-1)
	}
	for y := 0; y < h; y++ {
		push(0, y)
		push(w-1, y)
	}
	lim := min(w, h) / 6
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		x, y := i%w, i/w
		if x > lim && x < w-lim && y > lim && y < h-lim {
			continue
		}
		out.Pix[i] = 255
		if x > 0 {
			push(x-1, y)
		}
		if x < w-1 {
			push(x+1, y)
		}
		if y > 0 {
			push(x, y-1)
		}
		if y < h-1 {
			push(x, y+1)
		}
	}
	return out
}

// specks is the share of ink spots that stand alone: high on a noisy fax.
func specks(g *image.Gray) float64 {
	w, h := g.Rect.Dx(), g.Rect.Dy()
	alone, edge := 0, 0
	for y := 1; y < h-1; y += 2 {
		for x := 1; x < w-1; x++ {
			i := y*g.Stride + x
			if g.Pix[i] >= 128 || g.Pix[i-1] < 128 {
				continue
			}
			edge++ // the start of a run of ink
			if g.Pix[i-g.Stride] >= 128 && g.Pix[i+g.Stride] >= 128 && g.Pix[i+1] >= 128 {
				alone++
			}
		}
	}
	if edge < 100 {
		return 0
	}
	return float64(alone) / float64(edge)
}

func median(g *image.Gray) *image.Gray {
	w, h := g.Rect.Dx(), g.Rect.Dy()
	out := image.NewGray(g.Rect)
	copy(out.Pix, g.Pix)
	var v [9]uint8
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			n := 0
			for j := -1; j <= 1; j++ {
				for i := -1; i <= 1; i++ {
					p := g.Pix[(y+j)*g.Stride+x+i]
					k := n
					for ; k > 0 && v[k-1] > p; k-- {
						v[k] = v[k-1]
					}
					v[k] = p
					n++
				}
			}
			out.Pix[y*out.Stride+x] = v[4]
		}
	}
	return out
}

// dropRules erases long thin lines (form boxes, signature lines) and reports
// the level ones, because a signature line shows where a signature belongs.
func dropRules(g *image.Gray) []image.Rectangle {
	w, h := g.Rect.Dx(), g.Rect.Dy()
	dark := func(x, y int) bool { return x >= 0 && y >= 0 && x < w && y < h && g.Pix[y*g.Stride+x] < 150 }
	type run struct{ x0, x1, y int }
	find := func(long, W, H, need int, at func(a, b int) bool) []run {
		var runs []run
		for b := 0; b < H; b++ {
			start, gap := -1, 0
			for a := 0; a <= W; a++ {
				if a < W && at(a, b) {
					if start < 0 {
						start = a
					}
					gap = 0
					continue
				}
				if start >= 0 {
					if gap++; gap > need || a == W {
						if a-gap-start+1 >= long {
							runs = append(runs, run{start, a - gap + 1, b})
						}
						start, gap = -1, 0
					}
				}
			}
		}
		return runs
	}
	const thick = 7
	erase := func(runs []run, at func(a, b int) bool, set func(a, b int)) {
		for _, r := range runs {
			for a := r.x0; a < r.x1; a++ {
				if !at(a, r.y) {
					continue
				}
				up, down := 0, 0
				for up <= thick && at(a, r.y-up-1) {
					up++
				}
				for down <= thick && at(a, r.y+down+1) {
					down++
				}
				if up+down+1 <= thick { // taller means a letter crosses here
					set(a, r.y)
				}
			}
		}
	}
	level := find(max(130, w/11), w, h, 2, dark)
	side := func(a, b int) bool { return dark(b, a) }
	upright := find(110, h, w, 2, side)
	type spot struct{ x, y int }
	var kill []spot
	erase(level, dark, func(a, b int) { kill = append(kill, spot{a, b}) })
	erase(upright, side, func(a, b int) { kill = append(kill, spot{b, a}) })
	var rules []image.Rectangle
	for _, r := range level {
		joined := false
		for i := range rules {
			if q := &rules[i]; r.y-q.Max.Y <= 3 && r.x0 < q.Max.X+20 && r.x1 > q.Min.X-20 {
				*q = q.Union(image.Rect(r.x0, r.y, r.x1, r.y+1))
				joined = true
				break
			}
		}
		if !joined {
			rules = append(rules, image.Rect(r.x0, r.y, r.x1, r.y+1))
		}
	}
	for _, k := range kill {
		g.Pix[k.y*g.Stride+k.x] = 255
	}
	// Soft grey left along an erased line.
	for _, k := range kill {
		for d := -2; d <= 2; d++ {
			if y := k.y + d; y >= 0 && y < h && g.Pix[y*g.Stride+k.x] >= 150 {
				g.Pix[y*g.Stride+k.x] = 255
			}
			if x := k.x + d; x >= 0 && x < w && g.Pix[k.y*g.Stride+x] >= 150 {
				g.Pix[k.y*g.Stride+x] = 255
			}
		}
	}
	thin := rules[:0]
	for _, r := range rules {
		if r.Dy() <= 12 {
			thin = append(thin, r)
		}
	}
	return thin
}
