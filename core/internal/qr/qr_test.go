package qr

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// Codes of every length, two of each. All 426 were read back right by another
// program (ZXing) on 2026-12-31, and 29 of them with a stain. If this sum changes,
// the pictures have changed: have them read again before you put in the new one.
func TestEveryLength(t *testing.T) {
	r, sum := rand.New(rand.NewPCG(1, 2)), sha256.New()
	for n := 1; n <= 213; n++ {
		for range 2 {
			var b strings.Builder
			for b.Len() < n {
				b.WriteByte("ABCdef0123:/?&=.-_%~xyz"[r.IntN(23)])
			}
			m, err := encode(b.String())
			if err != nil {
				t.Fatal(n, err)
			}
			for _, row := range m {
				for _, on := range row {
					fmt.Fprint(sum, map[bool]int{true: 1}[on])
				}
			}
		}
	}
	if got := fmt.Sprintf("%x", sum.Sum(nil))[:16]; got != "5b2b6f7c899ed109" {
		t.Errorf("the pictures are different: %s", got)
	}
	if _, err := SVG(strings.Repeat("x", 214), ""); !errors.Is(err, ErrLong) {
		t.Error(err)
	}
}

func TestSVG(t *testing.T) {
	s, err := SVG("https://bill.example.com/?code=ABCDEFGHJK&lang=es", `<"label">`)
	if err != nil || !strings.HasPrefix(string(s), `<svg class="qr" role="img" aria-label="&lt;&#34;label&#34;&gt;"`) || strings.Contains(string(s), "bill.example") {
		t.Error(err, s)
	}
}
