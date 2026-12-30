package fake

import (
	"image"
	"math"
	"math/rand/v2"

	"loadedmile/mailroom/internal/scan"
)

// proj maps a point on the drawn sheet to the damaged page.
type proj [9]float64

func (p proj) at(x, y float64) (float64, float64) {
	w := p[6]*x + p[7]*y + p[8]
	return (p[0]*x + p[1]*y + p[2]) / w, (p[3]*x + p[4]*y + p[5]) / w
}

func (p proj) mul(q proj) (o proj) {
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			for k := 0; k < 3; k++ {
				o[i*3+j] += p[i*3+k] * q[k*3+j]
			}
		}
	}
	return
}

func (p proj) inv() proj {
	a, b, c, d, e, f, g, h, i := p[0], p[1], p[2], p[3], p[4], p[5], p[6], p[7], p[8]
	return proj{e*i - f*h, c*h - b*i, b*f - c*e, f*g - d*i, a*i - c*g, c*d - a*f, d*h - e*g, b*g - a*h, a*e - b*d}
}

func tilt(deg, w, h float64) proj {
	s, c := math.Sincos(deg * math.Pi / 180)
	return proj{c, -s, w/2 - c*w/2 + s*h/2, s, c, h/2 - s*w/2 - c*h/2, 0, 0, 1}
}

// Damages lists the ways a page can arrive.
var Damages = []string{"clean", "crooked", "faded", "fax", "coarse_fax", "turned", "photo", "stained"}

type shot struct {
	img *image.Gray
	to  proj
	bit bool    // send as a one-bit fax page
	yk  float64 // vertical squeeze of a coarse fax
}

func gauss(r *rand.Rand) float64 { return r.NormFloat64() }

func damage(r *rand.Rand, c *Canvas, how string) shot {
	src := c.Draw()
	W, H := float64(c.W), float64(c.H)
	m := tilt(gauss(r)*0.25, W, H)
	w, h := c.W, c.H
	paper, ink, noise := 250.0, 25.0, 2.0
	blur := 0
	switch how {
	case "crooked":
		a := 2 + r.Float64()*7
		if r.IntN(2) == 0 {
			a = -a
		}
		// The page is a little larger than the sheet so corners stay on it.
		k := 0.93
		m = proj{k, 0, W * (1 - k) / 2, 0, k, H * (1 - k) / 2, 0, 0, 1}.mul(tilt(a, W, H))
	case "faded":
		paper, ink, noise = 238, 165+r.Float64()*35, 5
		m = tilt(gauss(r)*0.6, W, H)
	case "fax", "coarse_fax":
		noise = 9
		m = tilt(gauss(r)*0.8, W, H)
	case "turned":
		switch r.IntN(3) {
		case 0:
			m = proj{0, -1, H, 1, 0, 0, 0, 0, 1}.mul(m)
			w, h = h, w
		case 1:
			m = proj{-1, 0, W, 0, -1, H, 0, 0, 1}.mul(m)
		case 2:
			m = proj{0, 1, 0, -1, 0, W, 0, 0, 1}.mul(m)
			w, h = h, w
		}
	case "photo":
		blur = 1
		paper, ink, noise = 226, 45, 5
		px, py := (r.Float64()-0.5)*5e-5, (r.Float64()-0.5)*5e-5
		k := 0.9
		m = proj{k, 0, W * (1 - k) / 2, 0, k, H * (1 - k) / 2, 0, 0, 1}.mul(tilt((r.Float64()-0.5)*6, W, H)).mul(proj{1, 0, 0, 0, 1, 0, px, py, 1})
	case "stained":
		noise = 4
		m = tilt(gauss(r)*0.8, W, H)
	}
	inv := m.inv()
	out := scan.White(w, h)
	gx, gy := (r.Float64()-0.5)*70, (r.Float64()-0.5)*70
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sx, sy := inv.at(float64(x)+0.5, float64(y)+0.5)
			v := sample(src, sx-0.5, sy-0.5)
			off := sx < 0 || sy < 0 || sx > W || sy > H
			p := paper
			if how == "photo" {
				p += gx*(float64(x)/float64(w)-0.5) + gy*(float64(y)/float64(h)-0.5)
				if off {
					p = 95 // the table under the page
				}
			}
			if how == "crooked" && off {
				p = 236
			}
			g := ink + (p-ink)*v/255 + gauss(r)*noise
			out.Pix[y*out.Stride+x] = uint8(max(0, min(255, g)))
		}
	}
	for ; blur > 0; blur-- {
		out = soften(out)
	}
	s := shot{img: out, to: m, yk: 1}
	switch how {
	case "faded": // bands where the toner ran low
		for b := 0; b < 3; b++ {
			y0 := r.IntN(h)
			for y := y0; y < min(h, y0+30+r.IntN(60)); y++ {
				for x := 0; x < w; x++ {
					i := y*out.Stride + x
					out.Pix[i] = uint8(238 - (238-float64(out.Pix[i]))*0.62)
				}
			}
		}
	case "stained":
		for b := 0; b < 2; b++ { // coffee
			cx, cy, rad := r.Float64()*float64(w), r.Float64()*float64(h), 90+r.Float64()*130
			for y := max(0, int(cy-rad)); y < min(h, int(cy+rad)); y++ {
				for x := max(0, int(cx-rad)); x < min(w, int(cx+rad)); x++ {
					if d := math.Hypot(float64(x)-cx, float64(y)-cy); d < rad {
						i := y*out.Stride + x
						k := 0.72
						if d > rad*0.92 {
							k = 0.5
						}
						out.Pix[i] = uint8(float64(out.Pix[i]) * k)
					}
				}
			}
		}
		edge := 14 + r.IntN(40) // dark scanner edge
		for y := 0; y < h; y++ {
			for x := 0; x < edge; x++ {
				out.Pix[y*out.Stride+x] = uint8(10 + r.IntN(20))
			}
		}
		for _, py := range []float64{0.2, 0.5, 0.8} { // punched holes
			cy := int(py * float64(h))
			for y := -22; y <= 22; y++ {
				for x := -22; x <= 22; x++ {
					if x*x+y*y < 480 && cy+y >= 0 && cy+y < h {
						out.Pix[(cy+y)*out.Stride+70+x] = 15
					}
				}
			}
		}
	case "fax", "coarse_fax":
		s.bit = true
		cut := 120 + r.Float64()*45
		if how == "coarse_fax" {
			s.yk = 0.5
		}
		fh := int(float64(h) * s.yk)
		f := scan.White(w, fh)
		streak := -1
		if r.IntN(3) == 0 {
			streak = 100 + r.IntN(w-200)
		}
		for y := 0; y < fh; y++ {
			for x := 0; x < w; x++ {
				v := float64(out.Pix[int(float64(y)/s.yk)*out.Stride+x])
				if s.yk < 1 {
					v = (v + float64(out.Pix[min(h-1, int(float64(y)/s.yk)+1)*out.Stride+x])) / 2
				}
				b := v > cut
				if r.IntN(700) == 0 {
					b = !b
				}
				if x == streak && r.IntN(8) != 0 {
					b = false
				}
				if !b {
					f.Pix[y*f.Stride+x] = 0
				}
			}
		}
		s.img = f
	}
	return s
}

func sample(g *image.Gray, x, y float64) float64 {
	x0, y0 := int(math.Floor(x)), int(math.Floor(y))
	at := func(x, y int) float64 {
		if x < 0 || y < 0 || x >= g.Rect.Dx() || y >= g.Rect.Dy() {
			return 255
		}
		return float64(g.Pix[y*g.Stride+x])
	}
	ax, ay := x-float64(x0), y-float64(y0)
	return (at(x0, y0)*(1-ax)+at(x0+1, y0)*ax)*(1-ay) + (at(x0, y0+1)*(1-ax)+at(x0+1, y0+1)*ax)*ay
}

func soften(g *image.Gray) *image.Gray {
	w, h := g.Rect.Dx(), g.Rect.Dy()
	out := image.NewGray(g.Rect)
	copy(out.Pix, g.Pix)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			i := y*g.Stride + x
			s := 4*int(g.Pix[i]) + 2*(int(g.Pix[i-1])+int(g.Pix[i+1])+int(g.Pix[i-g.Stride])+int(g.Pix[i+g.Stride])) +
				int(g.Pix[i-g.Stride-1]) + int(g.Pix[i-g.Stride+1]) + int(g.Pix[i+g.Stride-1]) + int(g.Pix[i+g.Stride+1])
			out.Pix[i] = uint8(s / 16)
		}
	}
	return out
}
