package nemsis

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"strconv"
	"strings"
)

// Picture draws a stored signature as a PNG. Strokes are "x,y x,y;x,y ..." on
// a 1000 by 1000 grid, drawn at 3 to 1 as on the tablet. It returns nil when
// there is nothing to draw.
func Picture(strokes string) []byte {
	const w, h = 480, 160
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.White, color.Black})
	drew := false
	dot := func(x, y float64) {
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				p := image.Pt(int(x)+dx, int(y)+dy)
				if p.In(img.Rect) {
					img.SetColorIndex(p.X, p.Y, 1)
					drew = true
				}
			}
		}
	}
	for _, stroke := range strings.Split(strokes, ";") {
		px, py, started := 0.0, 0.0, false
		for _, pt := range strings.Fields(stroke) {
			a, b, _ := strings.Cut(pt, ",")
			xi, err1 := strconv.Atoi(a)
			yi, err2 := strconv.Atoi(b)
			if err1 != nil || err2 != nil {
				continue
			}
			x, y := float64(min(xi, 1000))*(w-1)/1000, float64(min(yi, 1000))*(h-1)/1000
			if !started {
				px, py, started = x, y, true
			}
			n := math.Max(1, math.Ceil(math.Hypot(x-px, y-py)))
			for i := 0.0; i <= n; i++ {
				dot(px+(x-px)*i/n, py+(y-py)*i/n)
			}
			px, py = x, y
		}
	}
	if !drew {
		return nil
	}
	var b bytes.Buffer
	if png.Encode(&b, img) != nil {
		return nil
	}
	return b.Bytes()
}
