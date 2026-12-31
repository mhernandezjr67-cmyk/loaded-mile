// Package papers prints the forms of a deployment and packs them with the receipts.
package papers

import (
	"bytes"
	"fmt"
	"strings"
)

// Widths of Helvetica, in thousandths of the type size, for the characters from space to ~.
var widths = [...]int{278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556, 1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556, 333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584}

func width(s string, size float64) float64 {
	w := 0
	for _, r := range s {
		if r >= ' ' && r <= '~' {
			w += widths[r-' ']
		} else {
			w += 556
		}
	}
	return float64(w) * size / 1000
}

func wrap(text string, size, max float64) []string {
	var out []string
	for para := range strings.SplitSeq(strings.ReplaceAll(text, "\r", ""), "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			for width(word, size) > max {
				r := []rune(word)
				cut := len(r)
				for cut > 1 && width(string(r[:cut]), size) > max {
					cut--
				}
				if line != "" {
					out, line = append(out, line), ""
				}
				out, word = append(out, string(r[:cut])), string(r[cut:])
			}
			if line != "" && width(line+" "+word, size) > max {
				out, line = append(out, line), word
			} else {
				line = strings.TrimSpace(line + " " + word)
			}
		}
		out = append(out, line)
	}
	return out
}

// doc is a PDF of letter size. y counts from the top.
type doc struct {
	pages []*strings.Builder
}

func (d *doc) page() { d.pages = append(d.pages, &strings.Builder{}) }

func (d *doc) now() *strings.Builder { return d.pages[len(d.pages)-1] }

func (d *doc) text(x, y, size float64, bold bool, s string) {
	f := "F1"
	if bold {
		f = "F2"
	}
	fmt.Fprintf(d.now(), "BT /%s %g Tf %.2f %.2f Td (%s) Tj ET\n", f, size, x, 792-y, escape(s))
}

func (d *doc) box(x, y, w, h float64) {
	fmt.Fprintf(d.now(), "0.6 w %.2f %.2f %.2f %.2f re S\n", x, 792-y-h, w, h)
}

func (d *doc) line(x, y, w float64) {
	fmt.Fprintf(d.now(), "0.3 w %.2f %.2f m %.2f %.2f l S\n", x, 792-y, x+w, 792-y)
}

func (d *doc) bytes() []byte {
	var b bytes.Buffer
	var at []int
	obj := func(body string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), body)
	}
	b.WriteString("%PDF-1.4\n")
	kids := make([]string, len(d.pages))
	for i := range d.pages {
		kids[i] = fmt.Sprintf("%d 0 R", 5+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(d.pages), strings.Join(kids, " ")))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	for i, p := range d.pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", 6+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", p.Len(), p.String()))
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, x := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", x)
	}
	fmt.Fprintf(&b, "trailer << /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return b.Bytes()
}

// escape writes text for a PDF string in the WinAnsi alphabet.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r >= ' ' && r <= '~':
			b.WriteRune(r)
		case r >= 0xA0 && r <= 0xFF:
			fmt.Fprintf(&b, "\\%03o", r)
		case r == '’' || r == '‘':
			b.WriteByte('\'')
		case r == '“' || r == '”':
			b.WriteByte('"')
		case r == '–' || r == '—':
			b.WriteByte('-')
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}
