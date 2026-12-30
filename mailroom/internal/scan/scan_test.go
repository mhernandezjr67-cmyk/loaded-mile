package scan

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

func need(t *testing.T) {
	t.Helper()
	if err := Ready(); err != nil {
		t.Skip(err)
	}
}

func TestJunkNeverPanics(t *testing.T) {
	need(t)
	for name, b := range map[string][]byte{
		"empty": nil, "text": []byte("hello"), "pdf": []byte("%PDF-1.7 nonsense"), "tif": []byte("II*\x00\xff\xff\xff\xff"),
		"loop": append([]byte("II*\x00\x08\x00\x00\x00"), 0, 0, 8, 0, 0, 0), "png": []byte("\x89PNG\r\n\x1a\nxx"), "jpg": []byte("\xff\xd8\xff\xe0"),
	} {
		for _, p := range Open(context.Background(), name, b) {
			bad := p.Err != ""
			for _, q := range p.Pages {
				bad = bad || q.Err != ""
			}
			if !bad {
				t.Errorf("%s opened without a complaint", name)
			}
		}
	}
}

func TestGroup4Fax(t *testing.T) {
	need(t)
	for _, f := range []string{"testdata/group4.tif", "testdata/group4-white0.tif"} {
		fax(t, f)
	}
}

// Fax files mark white as 0 or as 1.
func fax(t *testing.T, f string) {
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	p := Open(context.Background(), "a.tif", b)
	if len(p) != 1 || len(p[0].Pages) != 1 || p[0].Pages[0].Img == nil {
		t.Fatalf("got %+v", p)
	}
	r, err := Read(context.Background(), p[0].Pages[0])
	if err != nil {
		t.Fatal(err)
	}
	var s string
	for _, w := range r.Words {
		s += w.Text + " "
	}
	if !strings.Contains(s, "LM12345678") {
		t.Errorf("%s: read %q", f, s)
	}
}

func TestEmail(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 200, 200))
	for i := range g.Pix {
		g.Pix[i] = uint8(i * 7)
	}
	var b bytes.Buffer
	png.Encode(&b, g)
	att := base64.StdEncoding.EncodeToString(b.Bytes())
	msg := "From: a@example.com\r\nTo: b@example.com\r\nSubject: x\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=q\r\n\r\n" +
		"--q\r\nContent-Type: text/plain\r\n\r\nhi\r\n--q\r\nContent-Type: image/png\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: attachment; filename=\"../../evil.png\"\r\n\r\n" + att + "\r\n--q--\r\n"
	p := Open(context.Background(), "m.eml", []byte(msg))
	if len(p) != 1 || len(p[0].Pages) != 1 || p[0].Err != "" {
		t.Fatalf("got %+v", p)
	}
	none := Open(context.Background(), "m.eml", []byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: x\r\n\r\nno papers here"))
	if len(none) != 1 || none[0].Err == "" {
		t.Error("an email with no attachment must be reported, not dropped")
	}
	cut := Open(context.Background(), "m.eml", []byte(msg[:len(msg)-40]))
	bad := false
	for _, q := range cut {
		bad = bad || q.Err != ""
	}
	if !bad {
		t.Error("a cut-off email must be reported")
	}
}

// A point on the straightened page must map back to where it was.
func TestTiltAndBack(t *testing.T) {
	src := White(1700, 2200)
	for row := 0; row < 25; row++ { // lines of "text" on a page tilted by 5 degrees
		for i := 0; i < 1200; i++ {
			if i%18 < 11 {
				x := 250 + i
				y := 300 + row*60 + i*875/10000
				for k := 0; k < 18; k++ {
					src.SetGray(x, y+k, color.Gray{Y: 20})
				}
			}
		}
	}
	u := Straighten(src, 0, true)
	if u.Skew < 4.5 || u.Skew > 5.5 {
		t.Fatalf("tilt read as %.1f, should be 5", u.Skew)
	}
	for turn := 0; turn < 4; turn++ {
		u := Straighten(src, turn, true)
		w, h := u.Size()
		x, y := u.Back.At(float64(u.Img.Rect.Dx())/2, float64(u.Img.Rect.Dy())/2)
		if dx, dy := x-w/2, y-h/2; dx*dx+dy*dy > 9 {
			t.Errorf("turn %d: the middle moved to %.0f,%.0f", turn, x, y)
		}
	}
}
