// Package read works out what a page is and what it says: its kind, which
// pages belong together, the key facts and where each is printed, whether it
// is signed, and when an answer is due. It uses rules only, so the same page
// always gives the same answer and every answer can be pointed to.
package read

import (
	"image"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"loadedmile/mailroom/internal/scan"
)

// Page is one page that has been read, with its words set in lines.
type Page struct {
	*scan.Reading
	No    int // page number in the file, from 1
	W     []scan.Word
	Lines [][]int // word numbers, left to right
	Text  string  // the lines, joined
	off   []int   // where each word starts in Text
	line  []int   // which line each word is on
	high  int     // usual letter height
	low   []string
}

func NewPage(r *scan.Reading, no int) *Page {
	p := &Page{Reading: r, No: no}
	if r == nil {
		return p
	}
	for _, w := range r.Words {
		letters := 0
		for _, c := range w.Text {
			if unicode.IsLetter(c) || unicode.IsDigit(c) {
				letters++
			}
		}
		if letters == 0 && !strings.ContainsAny(w.Text, "-•*#$«»+") || w.Conf < 0.12 || w.Box.Dy() > r.Img.Rect.Dy()/8 {
			continue
		}
		// "Name:Jessup" is a label and a value stuck together.
		if i := strings.IndexByte(w.Text, ':'); i > 2 && i < len(w.Text)-2 && unicode.IsLetter(rune(w.Text[i-1])) {
			x := w.Box.Min.X + w.Box.Dx()*(i+1)/len(w.Text)
			a, b := w, w
			a.Text, a.Box.Max.X = w.Text[:i+1], x
			b.Text, b.Box.Min.X = w.Text[i+1:], x
			p.W = append(p.W, a, b)
			continue
		}
		// "Renfrew,DO" is two words with the space lost.
		if m := lostSpace.FindStringSubmatchIndex(w.Text); m != nil {
			x := w.Box.Min.X + w.Box.Dx()*m[4]/len(w.Text)
			a, b := w, w
			a.Text, a.Box.Max.X = w.Text[:m[3]]+",", x-1
			b.Text, b.Box.Min.X = w.Text[m[4]:], x
			p.W = append(p.W, a, b)
			continue
		}
		// "JuanitaL" is a first name and an initial.
		if n := len(w.Text); initialOn.MatchString(w.Text) {
			x := w.Box.Max.X - w.Box.Dx()/n
			a, b := w, w
			a.Text, a.Box.Max.X = w.Text[:n-1], x-1
			b.Text, b.Box.Min.X = w.Text[n-1:], x
			p.W = append(p.W, a, b)
			continue
		}
		p.W = append(p.W, w)
	}
	p.setLines()
	return p
}

var initialOn = regexp.MustCompile(`^[A-Z][a-z]{2,}[A-Z]$`)

var lostSpace = regexp.MustCompile(`^([A-Za-z'\-]{2,}),[.]?([A-Za-z]{2,}.*)$`)

var (
	thousands = regexp.MustCompile(`^[*]*[$S]?\d{1,3}(?:,\d{3})*,$`)
	threeOn   = regexp.MustCompile(`^\d{3}(?:\.\d\d|,\d{3}\.\d\d)\D?$`)
)

// rejoin mends "$1," and "420.32", one amount that was read as two words.
func (p *Page) rejoin() {
	for i := 0; i < len(p.W); i++ {
		if !thousands.MatchString(p.W[i].Text) {
			continue
		}
		a := p.W[i].Box
		for j := i + 1; j < len(p.W); j++ {
			b := p.W[j].Box
			if b.Min.X-a.Max.X > a.Dy() {
				break
			}
			if threeOn.MatchString(p.W[j].Text) && b.Min.Y < a.Max.Y && b.Max.Y > a.Min.Y {
				p.W[i].Text += p.W[j].Text
				p.W[i].Box = a.Union(b)
				p.W[i].Conf = min(p.W[i].Conf, p.W[j].Conf)
				p.W = append(p.W[:j], p.W[j+1:]...)
				break
			}
		}
	}
}

// dropStrokes takes out single characters that are really bits of a form's
// ruled lines. They stand taller or far thinner than the letters around them
// and would tie two lines of text together.
func (p *Page) dropStrokes() {
	var hs []int
	for _, w := range p.W {
		if len(w.Text) > 2 {
			hs = append(hs, w.Box.Dy())
		}
	}
	if len(hs) == 0 {
		return
	}
	sort.Ints(hs)
	h := hs[len(hs)/2]
	keep := p.W[:0]
	for _, w := range p.W {
		if len([]rune(w.Text)) == 1 && w.Conf < 0.7 && (w.Box.Dy() > h*5/4 || w.Box.Dx() < h/4) {
			continue
		}
		keep = append(keep, w)
	}
	p.W = keep
}

func (p *Page) setLines() {
	if len(p.W) == 0 {
		return
	}
	sort.SliceStable(p.W, func(i, j int) bool { return p.W[i].Box.Min.X < p.W[j].Box.Min.X })
	p.rejoin()
	p.dropStrokes()
	var hs []int
	for _, w := range p.W {
		if len(w.Text) > 2 {
			hs = append(hs, w.Box.Dy())
		}
	}
	if len(hs) == 0 {
		hs = []int{p.W[0].Box.Dy()}
	}
	sort.Ints(hs)
	p.high = max(8, hs[len(hs)/2])
	// Each word joins the line whose last word it best stands beside, which
	// follows lines that bend a little in a photograph.
	var lines [][]int
	for i, w := range p.W {
		best, at := 0.0, -1
		for k, l := range lines {
			q := p.W[l[len(l)-1]].Box
			lo, hi := max(w.Box.Min.Y, q.Min.Y), min(w.Box.Max.Y, q.Max.Y)
			if s := float64(hi-lo) / float64(max(1, min(w.Box.Dy(), q.Dy()))); s > best {
				best, at = s, k
			}
		}
		if best >= 0.5 {
			lines[at] = append(lines[at], i)
		} else {
			lines = append(lines, []int{i})
		}
	}
	mid := func(l []int) int {
		s := 0
		for _, i := range l {
			s += p.W[i].Box.Min.Y + p.W[i].Box.Max.Y
		}
		return s / len(l)
	}
	sort.SliceStable(lines, func(i, j int) bool { return mid(lines[i]) < mid(lines[j]) })
	var ws []scan.Word
	var t strings.Builder
	for k, l := range lines {
		var nl []int
		for _, i := range l {
			if t.Len() > 0 && len(nl) > 0 {
				t.WriteByte(' ')
			}
			nl = append(nl, len(ws))
			ws = append(ws, p.W[i])
			p.off = append(p.off, t.Len())
			p.line = append(p.line, k)
			t.WriteString(p.W[i].Text)
		}
		t.WriteByte('\n')
		p.Lines = append(p.Lines, nl)
	}
	p.W, p.Text = ws, t.String()
	for _, w := range ws {
		p.low = append(p.low, norm(w.Text))
	}
}

// span gives the words that cover a stretch of Text.
func (p *Page) span(a, b int) []int {
	var out []int
	for i, o := range p.off {
		if o < b && o+len(p.W[i].Text) > a {
			out = append(out, i)
		}
	}
	return out
}

func (p *Page) box(ws []int) image.Rectangle {
	var r image.Rectangle
	for i, w := range ws {
		if i == 0 {
			r = p.W[w].Box
		} else {
			r = r.Union(p.W[w].Box)
		}
	}
	return r
}

func (p *Page) conf(ws []int) float64 {
	c := 1.0
	for _, w := range ws {
		c = min(c, p.W[w].Conf)
	}
	return c
}

func (p *Page) join(ws []int) string {
	var s []string
	for _, w := range ws {
		s = append(s, p.W[w].Text)
	}
	return strings.Join(s, " ")
}

// norm makes a word comparable: small letters and digits only, and one
// spelling for the many ways to write "number".
func norm(s string) string {
	s = strings.ToLower(s)
	if s == "#" || s == "no." || s == "no.:" || s == "nbr" || s == "num" {
		return "no"
	}
	numbered := strings.HasSuffix(strings.TrimRight(s, ":"), "#")
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	t := b.String()
	if t == "number" || t == "num" || t == "nos" {
		return "no"
	}
	if numbered && t != "" {
		return t + "#"
	}
	return t
}

// near allows the slips that reading a poor page brings.
func near(got, want string) bool {
	if got == want {
		return true
	}
	n := len(want)
	if n < 4 || got == "" {
		return n >= 3 && len(got) == n && plain(got) == plain(want)
	}
	if n <= 5 && len(got) != n {
		return false // "for" is not "form"
	}
	lim := 1
	if n >= 9 {
		lim = 2
	}
	return edits(got, want, lim) <= lim
}

func plain(s string) string {
	return strings.NewReplacer("0", "o", "1", "l", "i", "l", "5", "s", "8", "b").Replace(s)
}

// edits counts single-letter changes, giving up past lim.
func edits(a, b string, lim int) int {
	if d := len(a) - len(b); d > lim || -d > lim {
		return lim + 1
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diag := prev[0]
		prev[0] = i
		for j := 1; j <= len(b); j++ {
			c := diag
			if a[i-1] != b[j-1] {
				c++
			}
			diag = prev[j]
			prev[j] = min(c, prev[j]+1, prev[j-1]+1)
		}
	}
	return prev[len(b)]
}

// phraseAt reports how many words of the page match the phrase from word i on.
var filler = map[string]bool{"this": true, "the": true, "your": true, "our": true}

func (p *Page) phraseAt(i int, phrase []string) int { return p.phrase(i, phrase, false) }

// phrase can follow a sentence onto its next line when wrap is set.
func (p *Page) phrase(i int, phrase []string, wrap bool) int {
	j, k, stray := i, 0, 0
	for k < len(phrase) {
		if j >= len(p.W) || p.line[j] != p.line[i] && !(wrap && p.line[j] == p.line[i]+1) {
			return 0
		}
		if j > i && p.line[j] == p.line[j-1] && p.W[j].Box.Min.X-p.W[j-1].Box.Max.X > p.W[i].Box.Dy()*2 {
			return 0
		}
		g := p.low[j]
		switch {
		case g == "" && k > 0: // a dash or stray mark between
			j++
			continue
		case near(g, phrase[k]):
			j, k = j+1, k+1
		case phrase[k] == "no" && k == len(phrase)-1 && k > 0 && strings.HasSuffix(p.low[j-1], "#"):
			k++
		case k+1 < len(phrase) && g == phrase[k]+phrase[k+1]:
			j, k = j+1, k+2
		case strings.HasSuffix(g, "#") && strings.TrimSuffix(g, "#") == phrase[k] && k+1 < len(phrase) && phrase[k+1] == "no":
			j, k = j+1, k+2
		case k > 0 && filler[g] && stray == 0: // "date of this notice"
			j, stray = j+1, 1
		case k > 0 && p.W[j].Conf < 0.4 && stray == 0: // pen strokes read as a word
			j, stray = j+1, 1
		default:
			return 0
		}
	}
	return j - i
}

func split(s string) []string {
	var out []string
	for _, w := range strings.Fields(s) {
		out = append(out, norm(w))
	}
	return out
}

// find looks for a phrase anywhere on the page.
func (p *Page) find(phrase string) (at, n int, ok bool) {
	ph := split(phrase)
	for i := range p.W {
		if n := p.phraseAt(i, ph); n > 0 {
			return i, n, true
		}
	}
	return 0, 0, false
}

func (p *Page) gapBefore(i int) int {
	if i == 0 || p.line[i-1] != p.line[i] {
		return 1 << 20
	}
	return p.W[i].Box.Min.X - p.W[i-1].Box.Max.X
}
