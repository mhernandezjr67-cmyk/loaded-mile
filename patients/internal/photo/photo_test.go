package photo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

// corner makes a picture that is black with one red corner, at the top left.
func corner(w, h int) image.Image {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{A: 255}
			if x < w/4 && y < h/4 {
				c.R = 255
			}
			m.SetRGBA(x, y, c)
		}
	}
	return m
}

func withEXIF(t *testing.T, img image.Image, turn uint16, order binary.ByteOrder, extra string) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08")
	if order == binary.LittleEndian {
		tiff = []byte("II\x2a\x00\x08\x00\x00\x00")
	}
	put := func(v any) { var x bytes.Buffer; binary.Write(&x, order, v); tiff = append(tiff, x.Bytes()...) }
	put(uint16(1))
	put(uint16(0x0112))
	put(uint16(3))
	put(uint32(1))
	put(turn)
	put(uint16(0))
	put(uint32(0))
	part := append([]byte("Exif\x00\x00"), append(tiff, extra...)...)
	head := []byte{0xff, 0xd8, 0xff, 0xe1, byte((len(part) + 2) >> 8), byte(len(part) + 2)}
	return append(append(head, part...), b.Bytes()[2:]...)
}

func TestTurnsUpright(t *testing.T) {
	// For each way of holding the phone, where the stored top left corner belongs.
	for turn, want := range map[uint16]string{0: "left top", 1: "left top", 2: "right top", 3: "right bottom", 4: "left bottom", 5: "left top", 6: "right top", 7: "right bottom", 8: "left bottom", 99: "left top"} {
		for _, order := range []binary.ByteOrder{binary.BigEndian, binary.LittleEndian} {
			out, err := Clean(withEXIF(t, corner(320, 160), turn, order, "GPS 29.7604 N"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(out, []byte("Exif")) || bytes.Contains(out, []byte("GPS")) {
				t.Fatal("where it was taken is still in the file")
			}
			m, err := jpeg.Decode(bytes.NewReader(out))
			if err != nil {
				t.Fatal(err)
			}
			w, h := m.Bounds().Dx(), m.Bounds().Dy()
			if sideways := turn >= 5 && turn <= 8; sideways != (h > w) {
				t.Errorf("turn %d: %d by %d", turn, w, h)
			}
			got := ""
			for name, p := range map[string]image.Point{"left top": {8, 8}, "right top": {w - 9, 8}, "left bottom": {8, h - 9}, "right bottom": {w - 9, h - 9}} {
				if r, _, _, _ := m.At(p.X, p.Y).RGBA(); r > 0x8000 {
					got += name
				}
			}
			if got != want {
				t.Errorf("turn %d: the corner is at %q, want %q", turn, got, want)
			}
		}
	}
}

func TestShrinksAndPutsWhiteBehind(t *testing.T) {
	var b bytes.Buffer
	png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 5000, 300))) // see-through
	out, err := Clean(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	m, _ := jpeg.Decode(bytes.NewReader(out))
	if r, _, _, _ := m.At(10, 10).RGBA(); m.Bounds().Dx() != 1666 || m.Bounds().Dy() != 100 || r < 0xf000 {
		t.Error(m.Bounds(), r)
	}
}

func TestRefuses(t *testing.T) {
	var small bytes.Buffer
	png.Encode(&small, corner(8, 8))
	bomb := bytes.Clone(small.Bytes()) // says it is 60,000 by 60,000
	binary.BigEndian.PutUint32(bomb[16:], 60000)
	binary.BigEndian.PutUint32(bomb[20:], 60000)
	fixCRC(bomb)
	if _, err := Clean(bomb); !errors.Is(err, ErrBig) {
		t.Error("a huge picture:", err)
	}
	for name, x := range map[string][]byte{"nothing": nil, "text": []byte("hello"), "a page": []byte("<html><script>alert(1)</script>"), "PDF": []byte("%PDF-1.7\n"), "GIF": []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), "half a picture": small.Bytes()[:40]} {
		if _, err := Clean(x); !errors.Is(err, ErrKind) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Broken notes about the camera never stop a good picture.
	good := withEXIF(t, corner(64, 64), 6, binary.BigEndian, "")
	for i := 2; i < 60; i++ {
		x := bytes.Clone(good)
		x[i] ^= 0xff
		Clean(x) // must not panic
	}
}

func fixCRC(png []byte) { binary.BigEndian.PutUint32(png[29:], crc32.ChecksumIEEE(png[12:29])) }
