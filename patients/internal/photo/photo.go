// Package photo makes a phone's picture safe to keep. It is decoded and drawn again,
// so nothing else that was in the file stays: not where or when it was taken, and
// nothing hidden behind it.
package photo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"sync"
)

var (
	ErrKind = errors.New("not a JPEG or PNG picture")
	ErrBig  = errors.New("the picture is too large")
)

const (
	maxPixels = 64_000_000 // more than any phone's
	longSide  = 2200       // enough to read the small print on a card
)

// One at a time: a large picture needs a lot of memory while it is drawn.
var one sync.Mutex

// Clean gives the picture as an upright JPEG, no longer than 2,200 pixels a side.
func Clean(data []byte) ([]byte, error) {
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || kind != "jpeg" && kind != "png" || cfg.Width < 1 || cfg.Height < 1 {
		return nil, ErrKind
	}
	if cfg.Width > maxPixels/cfg.Height { // before any memory is taken for it
		return nil, ErrBig
	}
	one.Lock()
	defer one.Unlock()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrKind
	}
	turn := 1
	if kind == "jpeg" {
		turn = orientation(data)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, draw(img, turn), &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// draw shrinks by a whole number, taking the middle of the pixels it puts together,
// turns the picture upright, and puts white behind anything see-through.
func draw(src image.Image, turn int) image.Image {
	b := src.Bounds()
	f := (max(b.Dx(), b.Dy()) + longSide - 1) / longSide
	w, h := max(1, b.Dx()/f), max(1, b.Dy()/f)
	at := func(x, y int) color.RGBA64 { return color.RGBA64Model.Convert(src.At(x, y)).(color.RGBA64) }
	if fast, ok := src.(image.RGBA64Image); ok {
		at = fast.RGBA64At
	}
	outW, outH := w, h
	if turn >= 5 {
		outW, outH = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	for y := range h {
		for x := range w {
			var r, g, bl, n uint64
			for j := y * f; j < (y+1)*f && j < b.Dy(); j++ {
				for i := x * f; i < (x+1)*f && i < b.Dx(); i++ {
					c := at(b.Min.X+i, b.Min.Y+j)
					white := uint64(0xffff - c.A)
					r, g, bl, n = r+uint64(c.R)+white, g+uint64(c.G)+white, bl+uint64(c.B)+white, n+1
				}
			}
			// Where a point of the stored picture belongs in the upright one.
			X, Y := x, y
			switch turn {
			case 2:
				X = w - 1 - x
			case 3:
				X, Y = w-1-x, h-1-y
			case 4:
				Y = h - 1 - y
			case 5:
				X, Y = y, x
			case 6:
				X, Y = h-1-y, x
			case 7:
				X, Y = h-1-y, w-1-x
			case 8:
				X, Y = y, w-1-x
			}
			dst.SetRGBA(X, Y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 255})
		}
	}
	return dst
}

// orientation reads which way up the phone held the camera: 1 to 8, as in the EXIF
// standard. A file that says nothing, or nonsense, is taken as upright.
func orientation(data []byte) int {
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		mark, size := data[i+1], int(data[i+2])<<8|int(data[i+3])
		if mark == 0xda || size < 2 || i+2+size > len(data) {
			break
		}
		if part := data[i+4 : i+2+size]; mark == 0xe1 && bytes.HasPrefix(part, []byte("Exif\x00\x00")) {
			return fromTIFF(part[6:])
		}
		i += 2 + size
	}
	return 1
}

func fromTIFF(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var o binary.ByteOrder = binary.BigEndian
	if t[0] == 'I' {
		o = binary.LittleEndian
	}
	at := uint64(o.Uint32(t[4:]))
	if at+2 > uint64(len(t)) {
		return 1
	}
	for n, i := uint64(o.Uint16(t[at:])), uint64(0); i < n; i++ {
		e := at + 2 + 12*i
		if e+12 > uint64(len(t)) {
			break
		}
		if o.Uint16(t[e:]) == 0x0112 {
			if v := int(o.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			break
		}
	}
	return 1
}
