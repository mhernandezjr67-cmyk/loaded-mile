// Package paper lays out plain pages: headings, facts, tables, paragraphs and drawn signatures.
// The same content always gives the same bytes, so a fingerprint means something.
package paper

import (
	"bytes"
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"codeberg.org/go-pdf/fpdf"
	"golang.org/x/image/font/sfnt"
)

//go:embed regular.ttf
var regular []byte

//go:embed bold.ttf
var bold []byte

const (
	left, right, top, bottom = 18.0, 18.0, 30.0, 20.0 // millimeters
	wide                     = 215.9 - left - right
	line                     = 4.6
)

// Paper is one document being laid out.
type Paper struct {
	f       *fpdf.Fpdf
	Unknown []string // characters the font does not have. They are printed as [U+XXXX], never dropped
	seen    map[rune]bool
	glyphs  *sfnt.Font
	buf     sfnt.Buffer
	size    float64
	Right   int // tables: from this column on, cells stand at the right, as numbers do. 0 means none
}

// New starts a document. head is printed on top of every page, note at the bottom.
func New(title string, head [2]string, note string, day time.Time) *Paper {
	p := &Paper{f: fpdf.New("P", "mm", "Letter", ""), seen: map[rune]bool{}}
	p.glyphs, _ = sfnt.Parse(regular)
	f := p.f
	f.SetCreationDate(day)
	f.SetModificationDate(day)
	f.SetCatalogSort(true)
	f.SetTitle(title, true)
	f.SetProducer("Loaded Mile packets", true)
	f.AddUTF8FontFromBytes("L", "", regular)
	f.AddUTF8FontFromBytes("L", "B", bold)
	f.SetMargins(left, top, right)
	f.SetAutoPageBreak(true, bottom)
	f.AliasNbPages("{of}")
	title, head[0], head[1], note = p.Clean(title), p.Clean(head[0]), p.Clean(head[1]), p.Clean(note)
	f.SetHeaderFunc(func() {
		f.SetY(10)
		p.font("B", 12)
		f.CellFormat(wide*0.62, 6, title, "", 0, "L", false, 0, "")
		p.font("", 8.5)
		f.CellFormat(wide*0.38, 6, note, "", 1, "R", false, 0, "")
		f.CellFormat(wide*0.62, 5, head[0], "", 0, "L", false, 0, "")
		f.CellFormat(wide*0.38, 5, head[1], "", 1, "R", false, 0, "")
		f.SetLineWidth(0.3)
		f.Line(left, 22.5, left+wide, 22.5)
		f.SetY(top - 4)
		p.font("", 9.5)
	})
	f.SetFooterFunc(func() {
		f.SetY(-14)
		p.font("", 8)
		f.CellFormat(wide, 4, fmt.Sprintf("%s, page %d of {of}", title, f.PageNo()), "", 0, "L", false, 0, "")
	})
	f.AddPage()
	return p
}

// Plain starts a letter: nothing on top, and the page number at the bottom.
func Plain(title string, day time.Time) *Paper {
	p := &Paper{f: fpdf.New("P", "mm", "Letter", ""), seen: map[rune]bool{}, size: 11}
	p.glyphs, _ = sfnt.Parse(regular)
	f := p.f
	f.SetCreationDate(day)
	f.SetModificationDate(day)
	f.SetCatalogSort(true)
	f.SetTitle(title, true)
	f.SetProducer("Loaded Mile", true)
	f.AddUTF8FontFromBytes("L", "", regular)
	f.AddUTF8FontFromBytes("L", "B", bold)
	f.SetMargins(25, 25, 25)
	f.SetAutoPageBreak(true, 25)
	f.AliasNbPages("{of}")
	f.SetFooterFunc(func() {
		f.SetY(-15)
		p.font("", 8.5)
		f.CellFormat(165, 4, fmt.Sprintf("Page %d of {of}", f.PageNo()), "", 0, "L", false, 0, "")
	})
	f.AddPage()
	return p
}

// Lines writes text over the whole width of a plain letter. An empty line stays an empty line.
func (p *Paper) Lines(style, s string) {
	p.font(style, p.size)
	for _, l := range strings.Split(p.Clean(s), "\n") {
		if strings.TrimSpace(l) == "" {
			p.f.Ln(5.4)
			continue
		}
		p.f.MultiCell(0, 5.4, l, "", "L", false)
	}
}

// Next starts a new page.
func (p *Paper) Next() { p.f.AddPage() }

func (p *Paper) font(style string, size float64) { p.f.SetFont("L", style, size) }

// Clean keeps every character the font can print and spells out the rest.
func (p *Paper) Clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteRune(r)
			continue
		case r == '\t', r == '\r', r == '\u00a0':
			b.WriteByte(' ')
			continue
		case unicode.Is(unicode.Cf, r): // marks that change how other letters look, such as right-to-left tricks
			b.WriteString(p.spell(r))
			continue
		}
		if i, err := p.glyphs.GlyphIndex(&p.buf, r); err != nil || i == 0 || r > 0xffff {
			b.WriteString(p.spell(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (p *Paper) spell(r rune) string {
	s := fmt.Sprintf("[U+%04X]", r)
	if !p.seen[r] {
		p.seen[r] = true
		p.Unknown = append(p.Unknown, s)
	}
	return s
}

// room starts a new page when less than so many millimeters are left.
func (p *Paper) Room(mm float64) { p.room(mm) }

func (p *Paper) room(mm float64) {
	if p.f.GetY()+mm > 279.4-bottom {
		p.f.AddPage()
	}
}

func (p *Paper) Heading(s string) {
	p.room(18)
	p.f.Ln(2.5)
	p.font("B", 10.5)
	p.f.SetFillColor(235, 235, 235)
	p.f.CellFormat(wide, 6, p.Clean(s), "", 1, "L", true, 0, "")
	p.f.Ln(1)
	p.font("", 9.5)
}

func (p *Paper) Small(s string) {
	p.room(14)
	p.f.Ln(1)
	p.font("B", 9.5)
	p.f.MultiCell(wide, line, p.Clean(s), "", "L", false)
	p.font("", 9.5)
}

func (p *Paper) Text(s string) {
	p.font("", 9.5)
	p.f.MultiCell(wide, line, p.Clean(s), "", "L", false)
	p.f.Ln(1)
}

// Fact is a name with its value.
type Fact struct{ Name, Value string }

// Facts prints names with values in two columns. A long value takes the whole width.
func (p *Paper) Facts(list []Fact) {
	const name = 36.0
	half := wide / 2
	col := 0
	y := p.f.GetY()
	low := y
	cell := func(x, w float64, f Fact) float64 {
		p.f.SetXY(x, y)
		p.font("", 8)
		n := p.split(p.Clean(f.Name), name-2)
		for i, s := range n {
			p.f.SetXY(x, y+0.4+float64(i)*3.6)
			p.f.CellFormat(name, line-0.6, s, "", 0, "L", false, 0, "")
		}
		p.font("B", 9)
		v := p.split(p.Clean(f.Value), w-name-3)
		for i, s := range v {
			p.f.SetXY(x+name, y+float64(i)*line)
			p.f.CellFormat(w-name, line, s, "", 0, "L", false, 0, "")
		}
		return max(float64(len(v))*line, float64(len(n))*3.6+0.4) + 0.5
	}
	height := func(w float64, f Fact) float64 {
		p.font("B", 9)
		v := len(p.split(p.Clean(f.Value), w-name-3))
		p.font("", 8)
		return max(float64(v)*line, float64(len(p.split(p.Clean(f.Name), name-2)))*3.6+0.4) + 0.5
	}
	for i, f := range list {
		p.font("B", 9)
		long := len(p.split(p.Clean(f.Value), half-name-3)) > 2
		if long && col == 1 {
			y, col = low, 0
		}
		w := half
		if long {
			w = wide
		}
		if col == 0 {
			h := height(w, f)
			if !long && i+1 < len(list) {
				h = max(h, height(half, list[i+1]))
			}
			if h > 279.4-top-bottom-10 { // a value longer than a page flows as text
				p.f.SetY(low)
				p.Small(f.Name)
				p.Text(f.Value)
				y = p.f.GetY()
				low = y
				continue
			}
			if y+h > 279.4-bottom {
				p.f.AddPage()
				y = p.f.GetY()
				low = y
			}
		}
		h := cell(left+float64(col)*half, w, f)
		low = max(low, y+h)
		if long || col == 1 {
			y, col = low, 0
		} else {
			col = 1
		}
	}
	p.f.SetXY(left, low)
	p.font("", 9.5)
}

func (p *Paper) split(s string, w float64) []string {
	var out []string
	for _, part := range strings.Split(s, "\n") {
		if part == "" {
			out = append(out, "")
			continue
		}
		out = append(out, p.f.SplitText(part, w)...)
	}
	return out
}

// Table prints rows under column names. Columns that are empty in every row are left out, which is said by the caller.
func (p *Paper) Table(names []string, rows [][]string) {
	keep := []int{}
	for i := range names {
		if slices.ContainsFunc(rows, func(r []string) bool { return r[i] != "" }) {
			keep = append(keep, i)
		}
	}
	if len(keep) == 0 {
		return
	}
	// Each column gets what its longest word needs, and the rest by how much text it holds.
	need, want := make([]float64, len(keep)), make([]float64, len(keep))
	sum, all := 0.0, 0.0
	for k, i := range keep {
		for n, s := range append([]string{names[i]}, column(rows, i)...) {
			style := ""
			if n == 0 {
				style = "B"
			}
			p.font(style, 8)
			s = p.Clean(s)
			for _, word := range strings.Fields(s) {
				need[k] = max(need[k], min(p.f.GetStringWidth(word)+4.4, 45))
			}
			want[k] = max(want[k], min(p.f.GetStringWidth(s)+4.4, 90))
		}
		sum += need[k]
		all += want[k] - need[k]
	}
	w := make([]float64, len(keep))
	for k := range w {
		if sum >= wide {
			w[k] = need[k] * wide / sum
		} else if all > 0 {
			w[k] = need[k] + (want[k]-need[k])*min(1, (wide-sum)/all)
		} else {
			w[k] = need[k]
		}
	}
	const h = 3.9
	row := func(cells []string, style string) {
		p.font(style, 8)
		lines, most := make([][]string, len(keep)), 1
		for k, i := range keep {
			lines[k] = p.hard(p.Clean(cells[i]), w[k]-1.6)
			most = max(most, len(lines[k]))
		}
		for at := 0; at < most; { // a row taller than a page goes on over the next one
			fit := int((279.4 - bottom - p.f.GetY() - 1) / h)
			if fit < 1 || fit < most-at && at == 0 && most*4 < 230 {
				p.f.AddPage()
				p.font(style, 8)
				fit = int((279.4 - bottom - p.f.GetY() - 1) / h)
			}
			n, y, x := min(fit, most-at), p.f.GetY(), left
			for k := range keep {
				for j := range n {
					if at+j < len(lines[k]) {
						p.f.SetXY(x, y+0.4+float64(j)*h)
						side := "L"
						if p.Right > 0 && keep[k] >= p.Right {
							side = "R"
						}
						p.f.CellFormat(w[k], h, lines[k][at+j], "", 0, side, false, 0, "")
					}
				}
				x += w[k]
			}
			at += n
			p.f.SetLineWidth(0.1)
			p.f.Line(left, y+float64(n)*h+0.8, x, y+float64(n)*h+0.8)
			p.f.SetXY(left, y+float64(n)*h+1)
		}
	}
	p.room(12)
	row(names, "B")
	for _, r := range rows {
		row(r, "")
	}
	p.f.Ln(1)
	p.font("", 9.5)
}

// hard breaks also inside a word that is wider than its column.
func (p *Paper) hard(s string, w float64) []string {
	var out []string
	for _, l := range p.split(s, w) {
		for p.f.GetStringWidth(l) > w {
			r := []rune(l)
			n := len(r) - 1
			for n > 1 && p.f.GetStringWidth(string(r[:n])) > w {
				n--
			}
			out, l = append(out, string(r[:n])), string(r[n:])
		}
		out = append(out, l)
	}
	return out
}

func column(rows [][]string, i int) []string {
	out := make([]string, len(rows))
	for n, r := range rows {
		out[n] = r[i]
	}
	return out
}

// Signature draws strokes as the tablet stored them: "x,y x,y;x,y ..." on a grid of 1000 by 1000, shown three times as wide as high.
// It reports false when nothing is drawn, so nobody can take an empty box for a signature.
func (p *Paper) Signature(strokes string) bool {
	type pt struct{ x, y float64 }
	var all [][]pt
	for _, s := range strings.Split(strokes, ";") {
		var one []pt
		for _, xy := range strings.Fields(s) {
			a, b, _ := strings.Cut(xy, ",")
			x, err1 := strconv.Atoi(a)
			y, err2 := strconv.Atoi(b)
			if err1 != nil || err2 != nil || x < 0 || y < 0 || x > 1000 || y > 1000 {
				return false
			}
			one = append(one, pt{float64(x), float64(y)})
		}
		if len(one) > 0 {
			all = append(all, one)
		}
	}
	if len(all) == 0 {
		return false
	}
	const w, h = 72.0, 24.0
	p.room(h + 6)
	x0, y0 := left+2, p.f.GetY()+1
	p.f.SetLineCapStyle("round")
	p.f.SetLineWidth(0.45)
	for _, s := range all {
		if len(s) == 1 {
			s = append(s, pt{s[0].x + 1, s[0].y})
		}
		for i := 1; i < len(s); i++ {
			p.f.Line(x0+s[i-1].x*w/1000, y0+s[i-1].y*h/1000, x0+s[i].x*w/1000, y0+s[i].y*h/1000)
		}
	}
	p.f.SetLineWidth(0.15)
	p.f.Line(left, y0+h+1, left+w+4, y0+h+1)
	p.f.SetXY(left, y0+h+2)
	return true
}

// Done gives the finished PDF and its number of pages.
func (p *Paper) Done() ([]byte, int, error) {
	n := p.f.PageCount()
	var b bytes.Buffer
	if err := p.f.Output(&b); err != nil {
		return nil, 0, err
	}
	return b.Bytes(), n, nil
}
