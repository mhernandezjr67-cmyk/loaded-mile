package learning

import "math"

// logit is a plain logistic regression with a ridge penalty, fitted by Newton's
// method. It is small enough to explain: every feature has one weight.
type logit struct {
	w    []float64 // w[0] is the intercept
	mean []float64 // how often each feature was on in training
}

func sigmoid(z float64) float64 { return 1 / (1 + math.Exp(-z)) }

// x holds the numbers of the features that are on, starting at 1.
func (m *logit) score(x []int) float64 {
	z := m.w[0]
	for _, j := range x {
		z += m.w[j]
	}
	return z
}

func (m *logit) chance(x []int) float64 { return sigmoid(m.score(x)) }

func fitLogit(rows [][]int, y []bool, features int, ridge float64) *logit {
	k := features + 1
	m := &logit{w: make([]float64, k), mean: make([]float64, k)}
	pos := 0.0
	for i, x := range rows {
		if y[i] {
			pos++
		}
		for _, j := range x {
			m.mean[j]++
		}
	}
	n := float64(len(rows))
	for j := range m.mean {
		m.mean[j] /= n
	}
	rate := (pos + 0.5) / (n + 1)
	m.w[0] = math.Log(rate / (1 - rate))
	loss := func(w []float64) float64 {
		t := &logit{w: w}
		s := 0.0
		for i, x := range rows {
			z := t.score(x)
			if y[i] {
				z = -z
			}
			s += math.Log1p(math.Exp(-math.Abs(z))) + math.Max(z, 0)
		}
		for _, v := range w[1:] {
			s += ridge / 2 * v * v
		}
		return s
	}
	best := loss(m.w)
	for step := 0; step < 40; step++ {
		g, h := make([]float64, k), make([][]float64, k)
		for j := range h {
			h[j] = make([]float64, j+1) // the other half is the same, and solve never reads it
		}
		for i, x := range rows {
			p := m.chance(x)
			e, v := p, math.Max(p*(1-p), 1e-6)
			if y[i] {
				e--
			}
			g[0] += e
			h[0][0] += v
			for i, a := range x {
				g[a] += e
				row := h[a]
				row[0] += v
				row[a] += v
				for _, b := range x[:i] {
					switch {
					case b < a:
						row[b] += v
					case b > a:
						h[b][a] += v
					default: // the same feature twice, as when a payer and its kind share a name
						row[a] += 2 * v
					}
				}
			}
		}
		for j := 1; j < k; j++ {
			g[j] += ridge * m.w[j]
			h[j][j] += ridge
		}
		h[0][0] += 1e-9
		d := solve(h, g)
		size, moved := 1.0, false
		for try := 0; try < 20; try++ {
			next := make([]float64, k)
			for j := range next {
				next[j] = m.w[j] - size*d[j]
			}
			if l := loss(next); l < best-1e-9 {
				moved = best-l > 1e-7*(1+math.Abs(best))
				m.w, best = next, l
				break
			}
			size /= 2
		}
		if !moved {
			break
		}
	}
	return m
}

// solve finds x in a*x = b for a symmetric positive matrix (Cholesky). It overwrites a.
func solve(a [][]float64, b []float64) []float64 {
	n := len(b)
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			s := a[i][j]
			for k := 0; k < j; k++ {
				s -= a[i][k] * a[j][k]
			}
			if i == j {
				a[i][i] = math.Sqrt(math.Max(s, 1e-12))
			} else {
				a[i][j] = s / a[j][j]
			}
		}
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		s := b[i]
		for k := 0; k < i; k++ {
			s -= a[i][k] * x[k]
		}
		x[i] = s / a[i][i]
	}
	for i := n - 1; i >= 0; i-- {
		s := x[i]
		for k := i + 1; k < n; k++ {
			s -= a[k][i] * x[k]
		}
		x[i] = s / a[i][i]
	}
	return x
}
