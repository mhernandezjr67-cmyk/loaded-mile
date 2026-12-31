// Package qr draws a QR code (ISO/IEC 18004) as an SVG picture, for text up to 213
// bytes. It uses error correction level M: a fold or a coffee stain over a seventh
// of the code does no harm.
package qr

import (
	"errors"
	"fmt"
	"html/template"
	"strings"
)

// What each size holds, from size 1 up: error correction bytes in a block, blocks,
// and data bytes in the shorter blocks. The other blocks hold one byte more.
var sizes = []struct{ ec, blocks, longer, data int }{
	{10, 1, 0, 16}, {16, 1, 0, 28}, {26, 1, 0, 44}, {18, 2, 0, 32}, {24, 2, 0, 43}, {16, 4, 0, 27}, {18, 4, 0, 31}, {22, 4, 2, 38}, {22, 5, 2, 36}, {26, 5, 1, 43}}

// ErrLong means that the text does not fit.
var ErrLong = errors.New("the text is too long for a QR code")

// SVG draws text. label is what a screen reader says.
func SVG(text, label string) (template.HTML, error) {
	m, err := encode(text)
	if err != nil {
		return "", err
	}
	n := len(m) + 8 // four empty rows on every side
	var p strings.Builder
	for y, row := range m {
		for x := 0; x < len(row); x++ {
			if !row[x] {
				continue
			}
			from := x
			for x < len(row) && row[x] {
				x++
			}
			fmt.Fprintf(&p, "M%d %dh%dv1h-%dz", from+4, y+4, x-from, x-from)
		}
	}
	return template.HTML(fmt.Sprintf(`<svg class="qr" role="img" aria-label="%s" viewBox="0 0 %d %d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%dv%dH0z"/><path fill="#000" d="%s"/></svg>`,
		template.HTMLEscapeString(label), n, n, n, n, p.String())), nil
}

// ---- arithmetic of the error correction ----

var exp, log = func() (e [512]byte, l [256]byte) {
	x := 1
	for i := range 255 {
		e[i], e[i+255], l[x] = byte(x), byte(x), byte(i)
		if x <<= 1; x > 255 {
			x ^= 0x11d
		}
	}
	return
}()

func mul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return exp[int(log[a])+int(log[b])]
}

func correction(data []byte, n int) []byte {
	gen := []byte{1} // (x - 1)(x - 2)(x - 4)..., highest power first
	for i := range n {
		next := make([]byte, len(gen)+1)
		for j, g := range gen {
			next[j] ^= g
			next[j+1] ^= mul(g, exp[i])
		}
		gen = next
	}
	rest := append(append([]byte{}, data...), make([]byte, n)...)
	for i := range data {
		if f := rest[i]; f != 0 {
			for j, g := range gen {
				rest[i+j] ^= mul(g, f)
			}
		}
	}
	return rest[len(data):]
}

// ---- the picture ----

func encode(text string) ([][]bool, error) {
	version := 0
	for v, s := range sizes {
		room := s.blocks*s.data + s.longer - 2
		if v+1 >= 10 {
			room--
		}
		if len(text) <= room {
			version = v + 1
			break
		}
	}
	if version == 0 {
		return nil, ErrLong
	}
	s := sizes[version-1]
	total := s.blocks*s.data + s.longer

	var bits []bool
	put := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, v>>i&1 == 1)
		}
	}
	put(4, 4) // bytes
	if version < 10 {
		put(len(text), 8)
	} else {
		put(len(text), 16)
	}
	for i := range len(text) {
		put(int(text[i]), 8)
	}
	put(0, min(4, total*8-len(bits)))
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	for pad := 0xec; len(bits) < total*8; pad ^= 0xec ^ 0x11 {
		put(pad, 8)
	}
	data := make([]byte, total)
	for i, b := range bits {
		if b {
			data[i/8] |= 0x80 >> (i % 8)
		}
	}

	// Take turns between the blocks, so a stain hits a little of each.
	blocks, checks, at := make([][]byte, s.blocks), make([][]byte, s.blocks), 0
	for i := range blocks {
		size := s.data
		if i >= s.blocks-s.longer {
			size++
		}
		blocks[i] = data[at : at+size]
		checks[i], at = correction(blocks[i], s.ec), at+size
	}
	var all []byte
	for i := range s.data + 1 {
		for _, b := range blocks {
			if i < len(b) {
				all = append(all, b[i])
			}
		}
	}
	for i := range s.ec {
		for _, c := range checks {
			all = append(all, c[i])
		}
	}

	n := 17 + 4*version
	base, fixed := grid(n), grid(n) // fixed marks what is not data
	set := func(x, y int, on bool) { base[y][x], fixed[y][x] = on, true }
	finder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				if x, y := cx+dx, cy+dy; x >= 0 && y >= 0 && x < n && y < n {
					d := max(abs(dx), abs(dy))
					set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	finder(3, 3)
	finder(n-4, 3)
	finder(3, n-4)
	for i := 8; i < n-8; i++ {
		set(i, 6, i%2 == 0)
		set(6, i, i%2 == 0)
	}
	if version > 1 {
		centers := []int{6, n - 7}
		if version >= 7 {
			centers = []int{6, (n-7+6)/2 + (n-7+6)/2%2, n - 7}
		}
		for i, y := range centers {
			for j, x := range centers {
				if last := len(centers) - 1; i == 0 && j == 0 || i == 0 && j == last || i == last && j == 0 {
					continue // the large corners are there
				}
				for dy := -2; dy <= 2; dy++ {
					for dx := -2; dx <= 2; dx++ {
						set(x+dx, y+dy, max(abs(dx), abs(dy)) != 1)
					}
				}
			}
		}
	}
	if version >= 7 { // the size, written out twice
		v := version<<12 | remainder(version<<12, 0x1f25)
		for i := range 18 {
			on := v>>i&1 == 1
			set(n-11+i%3, i/3, on)
			set(i/3, n-11+i%3, on)
		}
	}
	format := func(m [][]bool, mask int) {
		f := (mask<<10 | remainder(mask<<10, 0x537)) ^ 0x5412 // level M is 00
		for i := range 15 {
			on := f>>i&1 == 1
			switch { // around the top left corner
			case i < 6:
				m[i][8] = on
			case i < 8:
				m[i+1][8] = on
			case i == 8:
				m[8][7] = on
			default:
				m[8][14-i] = on
			}
			if i < 8 { // and once more along the other two
				m[8][n-1-i] = on
			} else {
				m[n-15+i][8] = on
			}
		}
		m[n-8][8] = true
	}
	for i := range 9 {
		fixed[8][i], fixed[i][8] = true, true
		if i < 8 {
			fixed[8][n-1-i], fixed[n-1-i][8] = true, true
		}
	}

	// Data goes up and down in columns two wide, from the bottom right.
	i := 0
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right--
		}
		for k := range n {
			y := k
			if (right+1)&2 == 0 {
				y = n - 1 - k
			}
			for _, x := range []int{right, right - 1} {
				if !fixed[y][x] {
					base[y][x] = i < len(all)*8 && all[i/8]>>(7-i%8)&1 == 1
					i++
				}
			}
		}
	}

	var best [][]bool
	least := -1
	for mask := range 8 {
		m := grid(n)
		for y := range n {
			for x := range n {
				m[y][x] = base[y][x] != (!fixed[y][x] && flips(mask, x, y))
			}
		}
		format(m, mask)
		if p := penalty(m); least < 0 || p < least {
			best, least = m, p
		}
	}
	return best, nil
}

func grid(n int) [][]bool {
	g := make([][]bool, n)
	for i := range g {
		g[i] = make([]bool, n)
	}
	return g
}

func abs(x int) int { return max(x, -x) }

func remainder(v, poly int) int {
	top := func(x int) (n int) {
		for ; x > 0; x >>= 1 {
			n++
		}
		return
	}
	for top(v) >= top(poly) {
		v ^= poly << (top(v) - top(poly))
	}
	return v
}

func flips(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (y/2+x/3)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	}
	return ((x+y)%2+x*y%3)%2 == 0
}

// penalty says how hard a pattern is to read, by the standard's four rules.
func penalty(m [][]bool) (sum int) {
	n, dark := len(m), 0
	for _, across := range []bool{true, false} {
		at := func(i, j int) bool {
			if across {
				return m[i][j]
			}
			return m[j][i]
		}
		for i := range n {
			run := 0
			for j := range n {
				if j > 0 && at(i, j) == at(i, j-1) {
					run++
				} else {
					run = 1
				}
				if run == 5 {
					sum += 3
				} else if run > 5 {
					sum++
				}
				if j >= 10 { // looks like a corner: 1011101 with 0000 on one side
					w := 0
					for k := range 11 {
						w <<= 1
						if at(i, j-10+k) {
							w |= 1
						}
					}
					if w == 0b10111010000 || w == 0b00001011101 {
						sum += 40
					}
				}
			}
		}
	}
	for y := range n {
		for x := range n {
			if m[y][x] {
				dark++
			}
			if x > 0 && y > 0 && m[y][x] == m[y][x-1] && m[y][x] == m[y-1][x] && m[y][x] == m[y-1][x-1] {
				sum += 3
			}
		}
	}
	return sum + abs(dark*20-n*n*10)/(n*n)*10
}
