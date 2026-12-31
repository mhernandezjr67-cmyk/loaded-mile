// Package scan opens what arrives (PDF, TIFF fax, picture, email) and gives
// back page images. Everything runs on this machine: PDFs go through poppler's
// command line tools, and nothing is sent over a network.
package scan

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/tiff"
)

const (
	MaxPages  = 200
	maxPixels = 60_000_000
	longSide  = 2200 // letter paper at 200 dots per inch
)

// Word is one printed word in page pixels.
type Word struct {
	Text string
	Conf float64 // 0 to 1
	Box  image.Rectangle
}

// Page is one page exactly as it arrived, before straightening.
type Page struct {
	Img   *image.Gray
	Words []Word // from the PDF itself, when it holds real text that is visible on the page
	Err   string // why this page could not be opened
}

// Part is one file: the file itself, or one attachment of an email.
type Part struct {
	Name  string
	Pages []Page
	Err   string // why nothing in it could be opened
}

// Open sorts out what the bytes are by looking at them, not at the file name.
func Open(ctx context.Context, name string, b []byte) []Part { return open(ctx, name, b, 0) }

func open(ctx context.Context, name string, b []byte, depth int) []Part {
	one := func(pages []Page, err error) []Part {
		p := Part{Name: name, Pages: pages}
		if err != nil {
			p.Err = err.Error()
		} else if len(pages) == 0 {
			p.Err = "the file has no pages"
		}
		return []Part{p}
	}
	head := b[:min(len(b), 1024)]
	switch {
	case len(b) == 0:
		return one(nil, errors.New("the file is empty"))
	case bytes.Contains(head, []byte("%PDF-")):
		return one(openPDF(ctx, b))
	case bytes.HasPrefix(b, []byte("II*\x00")), bytes.HasPrefix(b, []byte("MM\x00*")):
		return one(openTIFF(b))
	case bytes.HasPrefix(b, []byte("\x89PNG")), bytes.HasPrefix(b, []byte("\xff\xd8\xff")), bytes.HasPrefix(b, []byte("GIF8")):
		return one(openPicture(b))
	case looksLikeEmail(head):
		if depth > 3 {
			return one(nil, errors.New("emails are nested too deeply"))
		}
		return openEmail(ctx, name, b, depth)
	}
	return one(nil, errors.New("this is not a PDF, TIFF, JPEG, PNG, GIF or email"))
}

func fit(src image.Image) (*image.Gray, error) {
	r := src.Bounds()
	if r.Dx() < 40 || r.Dy() < 40 {
		return nil, errors.New("the picture is too small to be a page")
	}
	return fitTo(src, r.Dx(), r.Dy()), nil
}

// fitTo brings a page of w by h square units to the working size.
func fitTo(src image.Image, w, h int) *image.Gray {
	l := max(w, h)
	if l < 1800 || l > 2600 {
		w, h = max(1, w*longSide/l), max(1, h*longSide/l)
	}
	dst := image.NewGray(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Rect, image.White, image.Point{}, draw.Src)
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h {
		draw.Draw(dst, dst.Rect, src, src.Bounds().Min, draw.Over)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Rect, src, src.Bounds(), draw.Over, nil)
	}
	return dst
}

func openPicture(b []byte) ([]Page, error) {
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("the picture is damaged: %v", err)
	}
	if c.Width*c.Height > maxPixels {
		return nil, errors.New("the picture is too large")
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("the picture is damaged: %v", err)
	}
	g, err := fit(img)
	if err != nil {
		return nil, err
	}
	return []Page{{Img: g}}, nil
}

// openTIFF reads every page. The library reads only the first, so each page is
// decoded from a copy whose header points at that page. Faxes often have
// pixels that are not square, so the resolution tags set the true shape.
func openTIFF(b []byte) ([]Page, error) {
	var bo binary.ByteOrder = binary.LittleEndian
	if b[0] == 'M' {
		bo = binary.BigEndian
	}
	if len(b) < 8 {
		return nil, errors.New("the fax file is cut short")
	}
	var pages []Page
	seen := map[uint32]bool{}
	for off := bo.Uint32(b[4:]); off != 0; {
		if seen[off] || int64(off)+2 > int64(len(b)) {
			pages = append(pages, Page{Err: "the fax file is damaged after this point"})
			break
		}
		if len(pages) == MaxPages {
			return nil, fmt.Errorf("the file has more than %d pages", MaxPages)
		}
		seen[off] = true
		n := int64(bo.Uint16(b[off:]))
		end := int64(off) + 2 + n*12
		if end+4 > int64(len(b)) {
			pages = append(pages, Page{Err: "the fax file is cut short"})
			break
		}
		var w, h int
		xr, yr := 1.0, 1.0
		for i := int64(0); i < n; i++ {
			e := b[int64(off)+2+i*12:]
			val := bo.Uint32(e[8:])
			if bo.Uint16(e[2:]) == 3 {
				val = uint32(bo.Uint16(e[8:]))
			}
			switch bo.Uint16(e) {
			case 256:
				w = int(val)
			case 257:
				h = int(val)
			case 282, 283:
				if int64(val)+8 <= int64(len(b)) {
					num, den := bo.Uint32(b[val:]), bo.Uint32(b[val+4:])
					if num > 0 && den > 0 {
						if r := float64(num) / float64(den); bo.Uint16(e) == 282 {
							xr = r
						} else {
							yr = r
						}
					}
				}
			}
		}
		if w <= 0 || h <= 0 || int64(w)*int64(h) > maxPixels {
			pages = append(pages, Page{Err: "the fax page has no usable size"})
		} else {
			cp := bytes.Clone(b)
			bo.PutUint32(cp[4:], off)
			if img, err := tiff.Decode(bytes.NewReader(cp)); err != nil {
				pages = append(pages, Page{Err: "the fax page is damaged: " + err.Error()})
			} else {
				if ratio := xr / yr; ratio > 0.2 && ratio < 5 {
					h = int(float64(h) * ratio)
				}
				pages = append(pages, Page{Img: lightPaper(fitTo(img, w, h))})
			}
		}
		off = bo.Uint32(b[end:])
	}
	return pages, nil
}

// lightPaper turns a page the right way round when black and white came out
// swapped. Fax files say which is which in more than one way, and some say it
// wrongly. No paper is mostly ink.
func lightPaper(g *image.Gray) *image.Gray {
	dark := 0
	for _, p := range g.Pix {
		if p < 128 {
			dark++
		}
	}
	if dark*10 > len(g.Pix)*7 {
		for i, p := range g.Pix {
			g.Pix[i] = 255 - p
		}
	}
	return g
}

// Run starts a local program with a time limit and no way to hang the mailroom.
func Run(ctx context.Context, stdin io.Reader, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1", "LC_ALL=C.UTF-8")
	cmd.WaitDelay = 5 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %v: %s", name, err, firstLine(errb.String()))
	}
	return out.Bytes(), nil
}

// Ready says whether the programs that read pages are installed.
func Ready() error {
	for _, p := range []string{"tesseract", "pdftoppm", "pdftotext", "pdfimages", "pdfinfo"} {
		if _, err := exec.LookPath(p); err != nil {
			return fmt.Errorf("%s is not installed; see README.md", p)
		}
	}
	return nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

var (
	pdfPages = regexp.MustCompile(`(?m)^Pages:\s+(\d+)`)
	pdfWord  = regexp.MustCompile(`<word xMin="([-\d.]+)" yMin="([-\d.]+)" xMax="([-\d.]+)" yMax="([-\d.]+)">([^<]*)</word>`)
	pdfSize  = regexp.MustCompile(`<page width="([\d.]+)" height="([\d.]+)">`)
)

func openPDF(ctx context.Context, b []byte) ([]Page, error) {
	dir, err := os.MkdirTemp("", "mailroom-pdf-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "in.pdf")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		return nil, err
	}
	info, err := Run(ctx, nil, "pdfinfo", file)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "password") {
			return nil, errors.New("the PDF is locked with a password")
		}
		return nil, errors.New("the PDF is damaged and cannot be opened")
	}
	m := pdfPages.FindSubmatch(info)
	if m == nil {
		return nil, errors.New("the PDF does not say how many pages it has")
	}
	n, _ := strconv.Atoi(string(m[1]))
	if n > MaxPages {
		return nil, fmt.Errorf("the PDF has more than %d pages", MaxPages)
	}
	pages := make([]Page, n)
	for i := range pages {
		no := strconv.Itoa(i + 1)
		raw, err := Run(ctx, nil, "pdftoppm", "-gray", "-scale-to", strconv.Itoa(longSide), "-f", no, "-l", no, file)
		if err == nil {
			pages[i].Img, err = parsePGM(raw)
		}
		if err != nil {
			pages[i].Err = "the page is damaged and cannot be drawn"
			continue
		}
		// A scan can carry a hidden text layer made by someone else's software.
		// Text is trusted only on pages that are not one big picture.
		imgs, err := Run(ctx, nil, "pdfimages", "-list", "-f", no, "-l", no, file)
		if err != nil || hasLargeImage(imgs) {
			continue
		}
		if x, err := Run(ctx, nil, "pdftotext", "-bbox", "-f", no, "-l", no, file, "-"); err == nil {
			pages[i].Words = visibleWords(string(x), pages[i].Img)
		}
	}
	return pages, nil
}

func hasLargeImage(list []byte) bool {
	for _, l := range strings.Split(string(list), "\n") {
		f := strings.Fields(l)
		if len(f) > 5 {
			w, _ := strconv.Atoi(f[3])
			h, _ := strconv.Atoi(f[4])
			if w >= 600 && h >= 300 {
				return true
			}
		}
	}
	return false
}

var gluedWord = regexp.MustCompile(`^[A-Za-z&]{16,}$`)

// visibleWords keeps the PDF's own words only where ink shows on the page. If
// many do not show, none are trusted and the page is read from its picture.
//
// The same goes for a page whose words run together, "topaytheambulance", because
// the program that made it left the spaces out.
func visibleWords(x string, img *image.Gray) []Word {
	s := pdfSize.FindStringSubmatch(x)
	if s == nil {
		return nil
	}
	f := func(v string) float64 { n, _ := strconv.ParseFloat(v, 64); return n }
	sx, sy := float64(img.Rect.Dx())/f(s[1]), float64(img.Rect.Dy())/f(s[2])
	var out []Word
	hidden, glued := 0, 0
	for _, m := range pdfWord.FindAllStringSubmatch(x, -1) {
		r := image.Rect(int(f(m[1])*sx), int(f(m[2])*sy), int(f(m[3])*sx+1), int(f(m[4])*sy+1)).Intersect(img.Rect)
		text := strings.TrimSpace(html.UnescapeString(m[5]))
		if text == "" {
			continue
		}
		if gluedWord.MatchString(text) {
			glued++
		}
		ink := 0
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for px := r.Min.X; px < r.Max.X; px++ {
				if img.GrayAt(px, y).Y < 170 {
					ink++
				}
			}
		}
		if r.Empty() || ink*50 < r.Dx()*r.Dy() && ink < 6 {
			hidden++
			continue
		}
		// Letters sit in the middle of the font's full height.
		t := r.Dy() / 6
		r.Min.Y, r.Max.Y = r.Min.Y+t, r.Max.Y-t/2
		out = append(out, Word{Text: text, Conf: 0.99, Box: r})
	}
	if len(out) < 12 || hidden*10 > len(out) || glued*25 > len(out) {
		return nil
	}
	return out
}

func parsePGM(b []byte) (*image.Gray, error) {
	var w, h, m int
	r := bytes.NewReader(b)
	if _, err := fmt.Fscanf(r, "P5\n%d %d\n%d\n", &w, &h, &m); err != nil || m != 255 || w < 1 || h < 1 || w*h > maxPixels {
		return nil, errors.New("unreadable page picture")
	}
	g := image.NewGray(image.Rect(0, 0, w, h))
	if _, err := io.ReadFull(r, g.Pix); err != nil {
		return nil, err
	}
	return g, nil
}

var headerLine = regexp.MustCompile(`(?im)^(from|received|return-path|mime-version|subject|date|to|message-id|delivered-to): `)

func looksLikeEmail(head []byte) bool {
	return len(headerLine.FindAll(head, -1)) >= 2
}

func openEmail(ctx context.Context, name string, b []byte, depth int) []Part {
	m, err := mail.ReadMessage(bytes.NewReader(b))
	if err != nil {
		return []Part{{Name: name, Err: "the email is damaged: " + err.Error()}}
	}
	var out []Part
	walkMIME(ctx, m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), m.Header.Get("Content-Disposition"), m.Body, &out, depth, 0)
	if len(out) == 0 {
		return []Part{{Name: name, Err: "the email has no attachment that is a document"}}
	}
	return out
}

func walkMIME(ctx context.Context, ctype, enc, disp string, r io.Reader, out *[]Part, depth, level int) {
	if len(*out) >= 50 || level > 8 {
		return
	}
	mt, params, err := mime.ParseMediaType(ctype)
	if err != nil {
		mt = "text/plain"
	}
	if strings.HasPrefix(mt, "multipart/") {
		mr := multipart.NewReader(r, params["boundary"])
		for {
			p, err := mr.NextRawPart()
			if err != nil {
				if err != io.EOF {
					*out = append(*out, Part{Name: "attachment", Err: "the email is cut short, so an attachment may be missing"})
				}
				return
			}
			walkMIME(ctx, p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p.Header.Get("Content-Disposition"), p, out, depth, level+1)
		}
	}
	d, dp, _ := mime.ParseMediaType(disp)
	fname := dp["filename"]
	if fname == "" {
		fname = params["name"]
	}
	if strings.HasPrefix(mt, "text/") && d != "attachment" && fname == "" {
		return // the message itself
	}
	switch strings.ToLower(strings.TrimSpace(enc)) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r) // skips line breaks itself
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	b, err := io.ReadAll(io.LimitReader(r, 100<<20))
	if fname == "" {
		fname = "attachment"
	}
	if err != nil {
		*out = append(*out, Part{Name: fname, Err: "the attachment is damaged"})
		return
	}
	if d == "inline" && strings.HasPrefix(mt, "image/") && len(b) < 20_000 {
		return // a logo in someone's signature
	}
	*out = append(*out, open(ctx, fname, b, depth+1)...)
}

// White is a blank page of the given size.
func White(w, h int) *image.Gray {
	g := image.NewGray(image.Rect(0, 0, w, h))
	draw.Draw(g, g.Rect, image.NewUniform(color.Gray{Y: 255}), image.Point{}, draw.Src)
	return g
}
