// Package letter prints a letter as a PDF, with nothing but the standard library.
package letter

import (
	"bytes"
	"fmt"
	"strings"
)

type Sheet struct {
	From    []string // the sender's name, address and phone
	To      []string
	Date    string
	Subject string
	About   [][2]string // reference lines such as claim numbers
	Text    string
	Fax     bool // adds a cover page
}

// Widths of Helvetica, in thousandths of the type size, for the characters from space to ~.
var widths = [...]int{278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556, 1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556, 333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584}

const (
	size, lead  = 11.0, 15.0
	left, right = 72.0, 540.0
	top, bottom = 720.0, 72.0
)

func width(s string) float64 {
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

func wrap(text string, max float64) []string {
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			for width(word) > max { // a word longer than the page
				cut := len([]rune(word))
				for cut > 1 && width(string([]rune(word)[:cut])) > max {
					cut--
				}
				if line != "" {
					out, line = append(out, line), ""
				}
				out, word = append(out, string([]rune(word)[:cut])), string([]rune(word)[cut:])
			}
			if line != "" && width(line+" "+word) > max {
				out, line = append(out, line), word
			} else {
				line = strings.TrimSpace(line + " " + word)
			}
		}
		out = append(out, line)
	}
	return out
}

// PDF returns the document and its number of pages. The same sheet always gives the same bytes.
func (s Sheet) PDF() ([]byte, int) {
	var body []string
	body = append(body, s.From...)
	body = append(body, "", s.Date, "")
	body = append(body, s.To...)
	body = append(body, "", "Re: "+s.Subject)
	for _, a := range s.About {
		if a[1] != "" {
			body = append(body, a[0]+": "+a[1])
		}
	}
	body = append(body, "")
	body = append(body, s.Text)
	lines := wrap(strings.Join(body, "\n"), right-left)
	const per = 44 // lines from top to bottom at this spacing
	var pages [][]string
	for len(lines) > 0 {
		n := min(per, len(lines))
		pages, lines = append(pages, lines[:n]), lines[n:]
	}
	if s.Fax {
		cover := []string{"FAX", ""}
		cover = append(cover, "To:")
		cover = append(cover, s.To...)
		cover = append(cover, "", "From:")
		cover = append(cover, s.From...)
		cover = append(cover, "", "Date: "+s.Date, fmt.Sprintf("Pages, with this one: %d", len(pages)+1), "")
		cover = append(cover, wrap("Private health information. This fax is only for the person or office named above. If it reached you by mistake, call the sender at once, and destroy it. Do not read, copy or share it.", right-left)...)
		pages = append([][]string{cover}, pages...)
	}
	var b bytes.Buffer
	var at []int
	obj := func(body string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), body)
	}
	b.WriteString("%PDF-1.4\n")
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(pages), strings.Join(kids, " ")))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	for i, p := range pages {
		var c strings.Builder
		fmt.Fprintf(&c, "BT /F1 %g Tf %g TL %g %g Td\n", size, lead, left, top)
		for _, l := range p {
			fmt.Fprintf(&c, "(%s) Tj T*\n", escape(l))
		}
		fmt.Fprintf(&c, "ET\nBT /F1 9 Tf %g 40 Td (Page %d of %d) Tj ET", left, i+1, len(pages))
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", c.Len(), c.String()))
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, x := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", x)
	}
	fmt.Fprintf(&b, "trailer << /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return b.Bytes(), len(pages)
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
