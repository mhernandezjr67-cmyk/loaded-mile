package fake

import (
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"

	"loadedmile/mailroom/internal/scan"
)

// Fonts by short name: the file to use when this machine has it, a font built
// into the program when it does not, and the PDF font of the same shape.
var fontFiles = map[string]struct {
	file, pdf string
	spare     []byte
}{
	"sans":    {"liberation/LiberationSans-Regular.ttf", "Helvetica", goregular.TTF},
	"sansb":   {"liberation/LiberationSans-Bold.ttf", "Helvetica-Bold", gobold.TTF},
	"serif":   {"liberation/LiberationSerif-Regular.ttf", "Times-Roman", goregular.TTF},
	"serifb":  {"liberation/LiberationSerif-Bold.ttf", "Times-Bold", gobold.TTF},
	"mono":    {"liberation/LiberationMono-Regular.ttf", "Courier", gomono.TTF},
	"monob":   {"liberation/LiberationMono-Bold.ttf", "Courier-Bold", gomonobold.TTF},
	"narrow":  {"liberation/LiberationSansNarrow-Regular.ttf", "Helvetica", goregular.TTF},
	"narrowb": {"liberation/LiberationSansNarrow-Bold.ttf", "Helvetica-Bold", gobold.TTF},
	"dejavu":  {"dejavu/DejaVuSans.ttf", "Helvetica", goregular.TTF},
	"dejavub": {"dejavu/DejaVuSans-Bold.ttf", "Helvetica-Bold", gobold.TTF},
	"go":      {"", "Helvetica", goregular.TTF},
	"gob":     {"", "Helvetica-Bold", gobold.TTF},
}

var (
	faceMu sync.Mutex
	fonts  = map[string]*opentype.Font{}
	faces  = map[string]map[float64]font.Face{}
)

func face(name string, size float64) font.Face {
	if f := faces[name][size]; f != nil {
		return f
	}
	ft := fonts[name]
	if ft == nil {
		d := fontFiles[name]
		b, err := os.ReadFile("/usr/share/fonts/truetype/" + d.file)
		if err != nil || d.file == "" {
			b = d.spare
		}
		if ft, err = opentype.Parse(b); err != nil {
			panic(err)
		}
		fonts[name] = ft
		faces[name] = map[float64]font.Face{}
	}
	f, err := opentype.NewFace(ft, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		panic(err)
	}
	faces[name][size] = f
	return f
}

type op struct {
	font string
	size float64
	x, y float64 // baseline start
	s    string
	line []float64 // x0 y0 x1 y1 ... when not text
	wide float64
}

// Mark is where a fact was printed.
type Mark struct {
	Fact string
	Box  image.Rectangle
}

// Canvas is one sheet, letter paper at 200 dots per inch unless told otherwise.
type Canvas struct {
	W, H  int
	ops   []op
	Marks []Mark
}

func sheet() *Canvas { return &Canvas{W: 1700, H: 2200} }

func width(f string, size float64, s string) float64 {
	faceMu.Lock()
	defer faceMu.Unlock()
	return float64(font.MeasureString(face(f, size), s)) / 64
}

func (c *Canvas) Text(x, y float64, f string, size float64, s string) float64 {
	c.ops = append(c.ops, op{font: f, size: size, x: x, y: y, s: s})
	return width(f, size, s)
}

func (c *Canvas) Center(y float64, f string, size float64, s string) {
	c.Text((float64(c.W)-width(f, size, s))/2, y, f, size, s)
}

// Fact prints a value and remembers where.
func (c *Canvas) Fact(name string, x, y float64, f string, size float64, s string) float64 {
	w := c.Text(x, y, f, size, s)
	c.mark(name, x, y, w, size)
	return w
}

func (c *Canvas) mark(name string, x, y, w, size float64) {
	if name != "" {
		c.Marks = append(c.Marks, Mark{name, image.Rect(int(x), int(y-size*0.78), int(x+w), int(y+size*0.22))})
	}
}

func (c *Canvas) Line(wide float64, pts ...float64) {
	c.ops = append(c.ops, op{line: pts, wide: wide})
}

func (c *Canvas) Box(x, y, w, h float64) {
	c.Line(2, x, y, x+w, y, x+w, y+h, x, y+h, x, y)
}

// Sign scrawls a signature that belongs to nobody.
func (c *Canvas) Sign(r *rand.Rand, x, y, w float64) {
	n := 9 + r.IntN(7)
	type p struct{ x, y float64 }
	var ps []p
	for i := 0; i <= n; i++ {
		h := 14 + r.Float64()*26
		if i == 0 || i == n/2 {
			h = 52 + r.Float64()*18
		}
		if i%2 == 1 {
			h = -4 - r.Float64()*12
		}
		ps = append(ps, p{x + w*float64(i)/float64(n) + r.Float64()*10 - 5, y - h})
	}
	var line []float64
	for i := 0; i+1 < len(ps); i++ {
		for t := 0.0; t < 1; t += 0.1 {
			s := (1 - math.Cos(t*math.Pi)) / 2
			line = append(line, ps[i].x+(ps[i+1].x-ps[i].x)*t+9*math.Sin(t*math.Pi)*float64(1-2*(i%2)), ps[i].y+(ps[i+1].y-ps[i].y)*s)
		}
	}
	c.Line(2.5+r.Float64()*1.6, line...)
	c.Marks = append(c.Marks, Mark{"signature", image.Rect(int(x), int(y-70), int(x+w), int(y+16))})
}

// Para sets text in lines no wider than w. A fact is written {name|text}.
func (c *Canvas) Para(x, y, w float64, f string, size float64, s string) float64 {
	type tok struct{ fact, s string }
	var toks []tok
	for s != "" {
		i := strings.IndexByte(s, '{')
		if i < 0 {
			i = len(s)
		}
		for _, t := range strings.Fields(s[:i]) {
			toks = append(toks, tok{"", t})
		}
		glued := i > 0 && s[i-1] != ' '
		if s = s[i:]; s == "" {
			break
		}
		j := strings.IndexByte(s, '}')
		name, val, _ := strings.Cut(s[1:j], "|")
		s = s[j+1:]
		tail := ""
		for len(s) > 0 && s[0] != ' ' && s[0] != '{' {
			tail += s[:1]
			s = s[1:]
		}
		fs := strings.Fields(val)
		for k, t := range fs {
			if k == len(fs)-1 {
				t += tail
			}
			toks = append(toks, tok{name, t})
		}
		_ = glued
	}
	space := width(f, size, " ")
	cx := x
	for _, t := range toks {
		tw := width(f, size, t.s)
		if cx+tw > x+w && cx > x {
			cx = x
			y += size * 1.38
		}
		c.Text(cx, y, f, size, t.s)
		if t.fact != "" {
			box := image.Rect(int(cx), int(y-size*0.78), int(cx+tw), int(y+size*0.22))
			if k := len(c.Marks) - 1; k >= 0 && c.Marks[k].Fact == t.fact && c.Marks[k].Box.Min.Y == box.Min.Y && float64(box.Min.X-c.Marks[k].Box.Max.X) < 2*space {
				c.Marks[k].Box = c.Marks[k].Box.Union(box)
			} else {
				c.Marks = append(c.Marks, Mark{t.fact, box})
			}
		}
		cx += tw + space
	}
	return y + size*1.38
}

// Draw makes the picture of the sheet, black on white.
func (c *Canvas) Draw() *image.Gray {
	g := scan.White(c.W, c.H)
	for _, o := range c.ops {
		if o.line != nil {
			stroke(g, o.line, o.wide)
			continue
		}
		faceMu.Lock()
		d := font.Drawer{Dst: g, Src: image.NewUniform(color.Gray{Y: 20}), Face: face(o.font, o.size),
			Dot: fixed.Point26_6{X: fixed.Int26_6(o.x * 64), Y: fixed.Int26_6(o.y * 64)}}
		d.DrawString(o.s)
		faceMu.Unlock()
	}
	return g
}

func stroke(g *image.Gray, p []float64, wide float64) {
	for i := 0; i+3 < len(p); i += 2 {
		x0, y0, x1, y1 := p[i], p[i+1], p[i+2], p[i+3]
		dx, dy := x1-x0, y1-y0
		l := math.Hypot(dx, dy)
		if l == 0 {
			continue
		}
		ux, uy := dx/l*wide/2, dy/l*wide/2
		q := [][2]float64{{x0 - ux - uy, y0 - uy + ux}, {x1 + ux - uy, y1 + uy + ux}, {x1 + ux + uy, y1 + uy - ux}, {x0 - ux + uy, y0 - uy - ux}}
		b := image.Rect(int(min(q[0][0], q[1][0], q[2][0], q[3][0]))-1, int(min(q[0][1], q[1][1], q[2][1], q[3][1]))-1,
			int(max(q[0][0], q[1][0], q[2][0], q[3][0]))+2, int(max(q[0][1], q[1][1], q[2][1], q[3][1]))+2)
		z := vector.NewRasterizer(b.Dx(), b.Dy())
		for k, v := range q {
			a, bb := float32(v[0]-float64(b.Min.X)), float32(v[1]-float64(b.Min.Y))
			if k == 0 {
				z.MoveTo(a, bb)
			} else {
				z.LineTo(a, bb)
			}
		}
		z.ClosePath()
		z.Draw(g, b, image.NewUniform(color.Gray{Y: 25}), image.Point{})
	}
}
