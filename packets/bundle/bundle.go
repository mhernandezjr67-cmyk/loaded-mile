// Package bundle checks files that people add and binds everything into one PDF with an index.
package bundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // the pictures that are taken
	_ "image/png"
	"io"
	"strings"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"loadedmile/packets/paper"
)

func rules() *model.Configuration {
	c := model.NewStatelessConfiguration() // touches nothing in the user's own folders
	c.ValidationMode = model.ValidationRelaxed
	c.WriteObjectStream, c.WriteXRefStream = false, false // plain PDFs, which old fax machines' programs read too
	return c
}

// ToPDF takes a PDF, a JPEG or a PNG and gives a PDF that opens, with its number of pages.
func ToPDF(raw []byte) (pdf []byte, pages int, err error) {
	defer func() { // the library is not made for hostile files
		if e := recover(); e != nil {
			pdf, pages, err = nil, 0, errors.New("the file is damaged")
		}
	}()
	ctx := context.Background()
	switch {
	case bytes.HasPrefix(raw, []byte("%PDF-")):
		n, err := api.PageCount(ctx, bytes.NewReader(raw), rules())
		if err != nil || n == 0 {
			return nil, 0, errors.New("the PDF could not be opened. It may be damaged or need a password. Save it again without one")
		}
		return raw, n, nil
	case bytes.HasPrefix(raw, []byte("\xff\xd8\xff")), bytes.HasPrefix(raw, []byte("\x89PNG")):
		c, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || c.Width*c.Height > 120e6 || c.Width < 50 || c.Height < 50 {
			return nil, 0, errors.New("the picture is damaged, or too large or too small to be a page")
		}
		imp, err := api.Import("form:Letter, pos:c, scale:0.9 rel", types.POINTS)
		if err != nil {
			return nil, 0, err
		}
		var out bytes.Buffer
		if err := api.ImportImages(ctx, nil, &out, []io.Reader{bytes.NewReader(raw)}, imp, rules()); err != nil {
			return nil, 0, errors.New("the picture could not be put on a page")
		}
		return out.Bytes(), 1, nil
	}
	return nil, 0, errors.New("only PDF, JPEG and PNG files can be added")
}

// Part is one paper in the bundle.
type Part struct {
	Title  string
	Date   string
	Source string // where it came from, in words
	PDF    []byte
	Pages  int
}

// Item is one line of the index.
type Item struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Date   string `json:"date"`
	Source string `json:"source"`
	From   int    `json:"from_page"`
	To     int    `json:"to_page"`
	SHA256 string `json:"sha256"`
}

func Sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// Bind puts an index in front, joins the papers and writes the same number and "page x of y" on every page.
func Bind(id, title string, about []paper.Fact, parts []Part, madeUp bool, day time.Time) ([]byte, []Item, int, error) {
	if len(parts) == 0 {
		return nil, nil, 0, errors.New("there is nothing to bind")
	}
	items := make([]Item, len(parts))
	index := func(front int) ([]byte, int, error) {
		p := paper.New(title, [2]string{"Papers sent with a letter", id}, "", day)
		p.Facts(about)
		p.Heading("Index")
		at := front
		var rows [][]string
		for i, x := range parts {
			items[i] = Item{i + 1, x.Title, x.Date, x.Source, at + 1, at + x.Pages, Sum(x.PDF)}
			pages := fmt.Sprint(at + 1)
			if x.Pages > 1 {
				pages = fmt.Sprintf("%d to %d", at+1, at+x.Pages)
			}
			rows = append(rows, []string{fmt.Sprint(i + 1), x.Title, x.Date, pages, x.Source, items[i].SHA256[:16]})
			at += x.Pages
		}
		p.Table([]string{"No.", "Paper", "Date", "Pages", "Where it comes from", "Fingerprint"}, rows)
		p.Text("The fingerprint is the first 16 characters of the SHA-256 of each paper before it was numbered.")
		return p.Done()
	}
	_, front, err := index(1)
	if err != nil {
		return nil, nil, 0, err
	}
	first, n, err := index(front)
	if err != nil || n != front {
		return nil, nil, 0, fmt.Errorf("the index does not settle (%v)", err)
	}
	total := items[len(items)-1].To
	files := []io.ReadSeeker{bytes.NewReader(first)}
	for _, x := range parts {
		files = append(files, bytes.NewReader(x.PDF))
	}
	stamp := id + "   page %p of %P"
	if madeUp {
		stamp = "MADE-UP DATA   " + stamp
	}
	out, err := joinAndNumber(files, stamp)
	if err != nil {
		return nil, nil, 0, err
	}
	if n, err := Pages(out); err != nil || n != total {
		return nil, nil, 0, fmt.Errorf("the bundle has %d pages and its index says %d", n, total)
	}
	return out, items, total, nil
}

func joinAndNumber(files []io.ReadSeeker, stamp string) (raw []byte, err error) {
	defer func() {
		if e := recover(); e != nil {
			raw, err = nil, fmt.Errorf("one of the papers is damaged: %v", e)
		}
	}()
	ctx := context.Background()
	var whole, out bytes.Buffer
	if err := api.MergeRaw(ctx, files, &whole, false, rules()); err != nil {
		return nil, fmt.Errorf("the papers could not be joined: %w", err)
	}
	wm, err := api.TextWatermark(ctx, strings.ToValidUTF8(stamp, "?"), "font:Helvetica, points:8, scale:1 abs, pos:br, off:-40 14, rot:0, fillcol:#000000, op:1", true, false, types.POINTS, rules())
	if err == nil {
		err = api.AddWatermarks(ctx, bytes.NewReader(whole.Bytes()), &out, nil, wm, rules())
	}
	if err != nil {
		return nil, fmt.Errorf("the pages could not be numbered: %w", err)
	}
	return out.Bytes(), nil
}

func Pages(raw []byte) (int, error) {
	return api.PageCount(context.Background(), bytes.NewReader(raw), rules())
}

// Join puts one PDF behind the other.
func Join(first, second []byte) (raw []byte, err error) {
	defer func() {
		if e := recover(); e != nil {
			raw, err = nil, fmt.Errorf("a paper is damaged: %v", e)
		}
	}()
	var out bytes.Buffer
	if err := api.MergeRaw(context.Background(), []io.ReadSeeker{bytes.NewReader(first), bytes.NewReader(second)}, &out, false, rules()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
