package scan

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func pgm(g *image.Gray) []byte {
	w, h := g.Rect.Dx(), g.Rect.Dy()
	b := bytes.NewBuffer(make([]byte, 0, w*h+32))
	fmt.Fprintf(b, "P5\n%d %d\n255\n", w, h)
	for y := 0; y < h; y++ {
		b.Write(g.Pix[y*g.Stride : y*g.Stride+w])
	}
	return b.Bytes()
}

func parseTSV(b []byte) map[int][]Word {
	out := map[int][]Word{}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.SplitN(l, "\t", 12)
		if len(f) < 12 || f[0] != "5" {
			continue
		}
		text := strings.TrimSpace(f[11])
		if text == "" {
			continue
		}
		n := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
		c, _ := strconv.ParseFloat(f[10], 64)
		out[n(1)] = append(out[n(1)], Word{Text: text, Conf: max(0, c/100), Box: image.Rect(n(6), n(7), n(6)+n(8), n(7)+n(9))})
	}
	return out
}

// quality is the number of letters read with confidence, and their share.
func quality(ws []Word) (float64, float64) {
	good, all := 0.0, 0.0
	for _, w := range ws {
		n := 0.0
		for _, r := range w.Text {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				n++
			}
		}
		all += float64(len(w.Text))
		if n >= 3 && w.Conf > 0.7 {
			good += n
		}
	}
	if all == 0 {
		return 0, 0
	}
	return good, good / all
}

func ocr(ctx context.Context, g *image.Gray, psm string) ([]Word, error) {
	b, err := Run(ctx, bytes.NewReader(pgm(g)), "tesseract", "stdin", "stdout", "-l", "eng", "--oem", "1", "--dpi", "200", "--psm", psm, "tsv")
	if err != nil {
		return nil, err
	}
	return parseTSV(b)[1], nil
}

// Reading is a page once it has been turned upright and read.
type Reading struct {
	*Upright
	Words []Word
	Typed bool // words came from the PDF itself, not from reading a picture
	Blank bool
}

// Read finds which way up the page is and reads it.
func Read(ctx context.Context, p Page) (*Reading, error) {
	if len(p.Words) > 0 {
		return &Reading{Upright: Straighten(p.Img, 0, false), Words: p.Words, Typed: true}, nil
	}
	turn := 0
	if Sideways(p.Img) {
		turn = 1
	}
	try := func(t int) (*Reading, error) {
		u := Straighten(p.Img, t, true)
		if u.Ink < 0.0008 {
			return &Reading{Upright: u, Blank: true}, nil
		}
		ws, err := ocr(ctx, u.Clean, "4")
		return &Reading{Upright: u, Words: ws}, err
	}
	best, err := try(turn)
	if err != nil || best.Blank {
		return best, err
	}
	n, share := quality(best.Words)
	if share < 0.6 {
		for _, t := range []int{turn + 2, turn + 1, turn + 3} {
			r, err := try(t)
			if err != nil {
				return nil, err
			}
			m, s := quality(r.Words)
			if m > n {
				best, n, share = r, m, s
			}
			if share >= 0.6 {
				break
			}
		}
	}
	if n < 8 && best.Ink < 0.004 {
		best.Blank = true
		return best, nil
	}
	// Words can be passed over beside boxes and stains, so the page is read once
	// more looking for scattered text, and what was missed is added.
	more, err := ocr(ctx, best.Clean, "11")
	if err != nil {
		return nil, err
	}
	best.merge(more)
	return best, nil
}

// merge adds words that cover ground no confident word has.
func (r *Reading) merge(more []Word) {
	area := func(b image.Rectangle) int { return b.Dx() * b.Dy() }
	for _, m := range more {
		if m.Conf < 0.4 {
			continue
		}
		ok := true
		var keep []Word
		for _, w := range r.Words {
			if o := area(w.Box.Intersect(m.Box)); o*4 > min(area(w.Box), area(m.Box)) {
				if w.Conf >= 0.3 || w.Conf >= m.Conf {
					ok = false
					break
				}
				continue // the new word replaces a doubtful one
			}
			keep = append(keep, w)
		}
		if ok {
			r.Words = append(keep, m)
		}
	}
}

// Look reads small areas of a page again, each alone and enlarged. It is a
// second, separate reading to hold against the first.
func (r *Reading) Look(ctx context.Context, areas []image.Rectangle) ([][]Word, error) {
	out := make([][]Word, len(areas))
	if len(areas) == 0 {
		return out, nil
	}
	dir, err := os.MkdirTemp("", "mailroom-look-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	var list strings.Builder
	soft := r.Img
	if !r.Typed {
		soft = r.Clean
	}
	for i, a := range areas {
		const k, pad = 2, 24
		a = a.Inset(-6).Intersect(soft.Rect)
		c := White(a.Dx()*k+2*pad, a.Dy()*k+2*pad)
		if !a.Empty() {
			m := Affine{1.0 / k, 0, float64(a.Min.X) - pad/float64(k), 0, 1.0 / k, float64(a.Min.Y) - pad/float64(k)}
			big := warp(soft, m, c.Rect.Dx(), c.Rect.Dy())
			for y := pad; y < c.Rect.Dy()-pad; y++ {
				copy(c.Pix[y*c.Stride+pad:(y+1)*c.Stride-pad], big.Pix[y*big.Stride+pad:(y+1)*big.Stride-pad])
			}
		}
		f := filepath.Join(dir, strconv.Itoa(i)+".pgm")
		if err := os.WriteFile(f, pgm(c), 0o600); err != nil {
			return nil, err
		}
		fmt.Fprintln(&list, f)
	}
	lf := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(lf, []byte(list.String()), 0o600); err != nil {
		return nil, err
	}
	b, err := Run(ctx, nil, "tesseract", lf, "stdout", "-l", "eng", "--oem", "1", "--dpi", "300", "--psm", "7", "tsv")
	if err != nil {
		return nil, err
	}
	for p, ws := range parseTSV(b) {
		if p >= 1 && p <= len(out) {
			out[p-1] = ws
		}
	}
	return out, nil
}
