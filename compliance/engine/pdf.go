package engine

import (
	"bytes"
	"fmt"
	"strings"
)

// A small PDF writer for plain pages of text: the index, printed claims and text
// records. Records that are already PDFs or pictures are never redrawn.

const (
	pageW, pageH = 612, 792 // US letter, in points
	margin       = 54
	fontSize     = 10
	lineStep     = 13
	linesPerPage = (pageH - 2*margin - 24) / lineStep
	charsPerLine = (pageW - 2*margin) * 1000 / (600 * fontSize) // Courier is 600 wide
)

// latin turns text into the one-byte letters the built-in PDF fonts have.
func latin(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\u2018', '\u2019':
			r = '\''
		case '\u201c', '\u201d':
			r = '"'
		case '\u2013', '\u2014':
			r = '-'
		case '\t':
			r = ' '
		}
		if r < 32 || r > 126 && r < 161 || r > 255 {
			r = '?'
		}
		b.WriteByte(byte(r)) //nolint:gosec // checked just above
	}
	return b.String()
}

// wrap breaks long lines at spaces, keeping any indent.
func wrap(text string) []string {
	var out []string
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(latin(line), " ")
		indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
		for len(line) > charsPerLine {
			cut := strings.LastIndexByte(line[:charsPerLine+1], ' ')
			if cut <= len(indent) {
				cut = charsPerLine
			}
			out = append(out, line[:cut])
			line = indent + "  " + strings.TrimLeft(line[cut:], " ")
		}
		out = append(out, line)
	}
	return out
}

func pagesOf(text string) int { return (len(wrap(text)) + linesPerPage - 1) / linesPerPage }

// textPDF prints text on as many letter pages as it needs. A line that starts
// with "# " is printed bold.
func textPDF(text string) []byte {
	lines := wrap(text)
	var pages [][]string
	for len(lines) > linesPerPage {
		pages, lines = append(pages, lines[:linesPerPage]), lines[linesPerPage:]
	}
	pages = append(pages, lines)

	var b bytes.Buffer
	var at []int
	obj := func(body string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), body)
	}
	b.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 5+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Courier-Bold /Encoding /WinAnsiEncoding >>")
	for i, page := range pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", pageW, pageH, 6+2*i))
		var c strings.Builder
		fmt.Fprintf(&c, "BT %d TL %d %d Td\n", lineStep, margin, pageH-margin-fontSize)
		for _, l := range page {
			font := "F1"
			if rest, bold := strings.CutPrefix(l, "# "); bold {
				font, l = "F2", rest
			}
			l = strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(l)
			fmt.Fprintf(&c, "/%s %d Tf (%s) Tj T*\n", font, fontSize, l)
		}
		c.WriteString("ET")
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", c.Len(), c.String()))
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, o := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return b.Bytes()
}
