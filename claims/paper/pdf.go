package paper

import (
	"bytes"
	"fmt"
	"strings"
)

// Offset moves everything on the sheet, in hundredths of an inch, to line it up
// with one printer. Right and down are positive.
type Offset struct {
	Right int `json:"right_hundredths"`
	Down  int `json:"down_hundredths"`
}

// The left edge of the first print position is 0.3 inches in.
const left = 0.3

// PDF writes the sheets as black letters only, to be printed at full size on the
// red form. Payers' scanners do not read copies of the form itself.
func PDF(pages []Page, off Offset) []byte {
	var out bytes.Buffer
	at := []int{}
	obj := func(s string) {
		at = append(at, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(at), s)
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	kids := []string{}
	for i := range pages {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
	}
	obj("<< /Type /Catalog /Pages 2 0 R /ViewerPreferences << /PrintScaling /None >> >>") // printed at full size, not shrunk to fit
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>")
	for i, p := range pages {
		var text strings.Builder
		text.WriteString("BT /F1 12 Tf\n") // 12 point Courier is ten letters to the inch
		for _, b := range p.Boxes {
			x := (left+float64(b.Col-1)/10)*72 + float64(off.Right)*.72
			y := 792 - (float64(b.Line)/6*72 - 3) - float64(off.Down)*.72
			fmt.Fprintf(&text, "1 0 0 1 %.2f %.2f Tm (%s) Tj\n", x, y, strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(b.Value))
		}
		text.WriteString("ET")
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", text.Len(), text.String()))
	}
	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, n := range at {
		fmt.Fprintf(&out, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return out.Bytes()
}

// Aligner is a sheet with an X in every box that takes one, and the ends of the
// long ones, to line a printer up before real forms go in.
func Aligner() Page {
	p := Page{}
	for name, s := range spots {
		if s.width == 1 {
			p.Boxes = append(p.Boxes, Box{name, "X", s.line + down, s.col})
		} else {
			p.Boxes = append(p.Boxes, Box{name, strings.Repeat("9", s.width), s.line + down, s.col})
		}
	}
	return p
}
