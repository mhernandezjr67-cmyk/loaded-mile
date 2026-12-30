package engine

import (
	"math/bits"
	"slices"
)

// roundBP takes basis points of an amount, rounding half a cent up.
func roundBP(c Cents, bp int) Cents { return roundDiv(int64(c)*int64(bp), 10000) }

func roundDiv(n, d int64) Cents {
	if n < 0 {
		return -roundDiv(-n, d)
	}
	return Cents((2*n + d) / (2 * d))
}

// share cuts total into parts in proportion to weights. The parts always add
// back to total exactly: leftover cents go to the largest remainders first.
func share(total Cents, weights []Cents) []Cents {
	out := make([]Cents, len(weights))
	var sum int64
	for _, w := range weights {
		sum += int64(w)
	}
	if len(out) == 0 || total == 0 {
		return out
	}
	if total < 0 {
		for i, v := range share(-total, weights) {
			out[i] = -v
		}
		return out
	}
	if sum <= 0 {
		out[0] = total
		return out
	}
	type rest struct {
		i int
		r int64
	}
	rests := make([]rest, len(weights))
	left := int64(total)
	for i, w := range weights {
		// A 128-bit product, so no total can overflow.
		q, m := int64(total)/sum, int64(total)%sum
		hi, lo := bits.Mul64(uint64(m), uint64(w))
		quo, rem := bits.Div64(hi, lo, uint64(sum))
		out[i] = Cents(q*int64(w) + int64(quo))
		rests[i] = rest{i, int64(rem)}
		left -= int64(out[i])
	}
	slices.SortStableFunc(rests, func(a, b rest) int {
		switch {
		case a.r > b.r:
			return -1
		case a.r < b.r:
			return 1
		}
		return 0
	})
	for k := 0; left > 0; k++ {
		out[rests[k%len(rests)].i]++
		left--
	}
	return out
}

// spread hands several amounts out over rows that each have room for a fixed
// total. Every amount and every row comes out exact. It needs amounts of zero
// or more that add up to the room; ok is false otherwise.
func spread(amounts, room []Cents) (cells [][]Cents, ok bool) {
	left := slices.Clone(room)
	var a, r Cents
	for _, v := range amounts {
		if v < 0 {
			return nil, false
		}
		a += v
	}
	for _, v := range left {
		if v < 0 {
			return nil, false
		}
		r += v
	}
	if a != r {
		return nil, false
	}
	for _, v := range amounts {
		part := share(v, left)
		for i := range left {
			left[i] -= part[i]
		}
		cells = append(cells, part)
	}
	return cells, true
}
