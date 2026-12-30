package fake

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
)

func jpg(g *image.Gray, q int) []byte {
	var b bytes.Buffer
	jpeg.Encode(&b, g, &jpeg.Options{Quality: q})
	return b.Bytes()
}

func pngOf(g *image.Gray) []byte {
	var b bytes.Buffer
	png.Encode(&b, g)
	return b.Bytes()
}

// pdfOf wraps drawing instructions, one string per page, into a PDF.
func pdfOf(sizes [][2]float64, content []string, images [][]byte, px [][2]int) []byte {
	var b bytes.Buffer
	var off []int
	obj := func(s string) int {
		off = append(off, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(off), s)
		return len(off)
	}
	b.WriteString("%PDF-1.4\n")
	names := []string{"Helvetica", "Helvetica-Bold", "Times-Roman", "Times-Bold", "Courier", "Courier-Bold"}
	var fonts strings.Builder
	for i, n := range names {
		id := obj("<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding /BaseFont /" + n + " >>")
		fmt.Fprintf(&fonts, "/F%d %d 0 R ", i, id)
	}
	var kids []int
	root := len(names) + 1 + len(content)*2 // worked out below for the image case
	for i := range images {
		if images[i] != nil {
			root++
		}
	}
	for i := range content {
		x := ""
		if images[i] != nil {
			id := obj(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n%s\nendstream", px[i][0], px[i][1], len(images[i]), images[i]))
			x = fmt.Sprintf("/XObject << /Im %d 0 R >>", id)
		}
		s := obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content[i]), content[i]))
		kids = append(kids, obj(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %.2f %.2f] /Contents %d 0 R /Resources << /Font << %s >> %s >> >>", root, sizes[i][0], sizes[i][1], s, fonts.String(), x)))
	}
	var k strings.Builder
	for _, id := range kids {
		fmt.Fprintf(&k, "%d 0 R ", id)
	}
	obj(fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(kids), k.String()))
	cat := obj(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", root))
	at := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(off)+1)
	for _, o := range off {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(off)+1, cat, at)
	return b.Bytes()
}

// scannedPDF holds one picture per page, as an office scanner makes them.
func scannedPDF(pages []*image.Gray) []byte {
	var sz [][2]float64
	var ct []string
	var im [][]byte
	var px [][2]int
	for _, p := range pages {
		w, h := float64(p.Rect.Dx())*72/200, float64(p.Rect.Dy())*72/200
		sz = append(sz, [2]float64{w, h})
		ct = append(ct, fmt.Sprintf("q %.2f 0 0 %.2f 0 0 cm /Im Do Q", w, h))
		im = append(im, jpg(p, 78))
		px = append(px, [2]int{p.Rect.Dx(), p.Rect.Dy()})
	}
	return pdfOf(sz, ct, im, px)
}

// typedPDF holds real text, as a program makes them.
func typedPDF(cs []*Canvas) []byte {
	idx := map[string]int{"Helvetica": 0, "Helvetica-Bold": 1, "Times-Roman": 2, "Times-Bold": 3, "Courier": 4, "Courier-Bold": 5}
	esc := strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)")
	const k = 72.0 / 200
	var sz [][2]float64
	var ct []string
	for _, c := range cs {
		var b strings.Builder
		H := float64(c.H)
		for _, o := range c.ops {
			if o.line != nil {
				fmt.Fprintf(&b, "%.2f w ", o.wide*k)
				for i := 0; i+1 < len(o.line); i += 2 {
					verb := "l"
					if i == 0 {
						verb = "m"
					}
					fmt.Fprintf(&b, "%.2f %.2f %s ", o.line[i]*k, (H-o.line[i+1])*k, verb)
				}
				b.WriteString("S\n")
				continue
			}
			fmt.Fprintf(&b, "BT /F%d %.2f Tf %.2f %.2f Td (%s) Tj ET\n", idx[fontFiles[o.font].pdf], o.size*k, o.x*k, (H-o.y)*k, esc.Replace(o.s))
		}
		sz = append(sz, [2]float64{float64(c.W) * k, H * k})
		ct = append(ct, b.String())
	}
	return pdfOf(sz, ct, make([][]byte, len(cs)), make([][2]int, len(cs)))
}

// faxTIFF is a many-page one-bit fax. Coarse faxes have half the lines, which
// the resolution tags say.
func faxTIFF(pages []shot) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	b.WriteString("II*\x00")
	binary.Write(&b, le, uint32(0))
	link := 4
	put := func(at, v int) { le.PutUint32(b.Bytes()[at:], uint32(v)) }
	for _, p := range pages {
		w, h := p.img.Rect.Dx(), p.img.Rect.Dy()
		data := b.Len()
		row := make([]byte, (w+7)/8)
		for y := 0; y < h; y++ {
			clear(row)
			for x := 0; x < w; x++ {
				if p.img.Pix[y*p.img.Stride+x] < 128 {
					row[x/8] |= 0x80 >> (x % 8)
				}
			}
			b.Write(row)
		}
		size := b.Len() - data
		if b.Len()%2 == 1 {
			b.WriteByte(0)
		}
		res := b.Len()
		binary.Write(&b, le, []uint32{200, 1, uint32(200*p.yk + 0.5), 1})
		ifd := b.Len()
		put(link, ifd)
		tags := [][4]uint32{{256, 4, 1, uint32(w)}, {257, 4, 1, uint32(h)}, {258, 3, 1, 1}, {259, 3, 1, 1}, {262, 3, 1, 0},
			{273, 4, 1, uint32(data)}, {277, 3, 1, 1}, {278, 4, 1, uint32(h)}, {279, 4, 1, uint32(size)}, {282, 5, 1, uint32(res)}, {283, 5, 1, uint32(res + 8)}, {296, 3, 1, 2}}
		binary.Write(&b, le, uint16(len(tags)))
		for _, t := range tags {
			binary.Write(&b, le, uint16(t[0]))
			binary.Write(&b, le, uint16(t[1]))
			binary.Write(&b, le, t[2])
			binary.Write(&b, le, t[3])
		}
		link = b.Len()
		binary.Write(&b, le, uint32(0))
	}
	return b.Bytes()
}

type attachment struct {
	name, mime string
	data       []byte
}

func email(from, subject, body string, date string, files []attachment) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\nTo: mailroom@loadedmile.example\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"sample-boundary\"\r\n\r\n", from, subject, date)
	fmt.Fprintf(&b, "--sample-boundary\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", body)
	for _, f := range files {
		fmt.Fprintf(&b, "--sample-boundary\r\nContent-Type: %s\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: attachment; filename=\"%s\"\r\n\r\n", f.mime, f.name)
		s := base64.StdEncoding.EncodeToString(f.data)
		for len(s) > 76 {
			b.WriteString(s[:76] + "\r\n")
			s = s[76:]
		}
		b.WriteString(s + "\r\n")
	}
	b.WriteString("--sample-boundary--\r\n")
	return b.Bytes()
}
