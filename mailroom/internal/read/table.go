package read

import "sort"

// Row is one claim on a payment statement.
type Row struct {
	Claim, Name, Date           *Fact
	Billed, Allowed, Paid, Owes *Fact
	Page                        *Page
	Words                       []int
}

var columns = func() map[string][][]string {
	in := map[string][]string{
		"claim":   {"your acct", "acct", "pt account", "patient acct", "pt acct", "account", "claim ref", "claim reference", "control no", "provider claim no", "your claim no", "claim no", "claim id", "acct no", "account no", "patient control no", "patient account", "claim"},
		"name":    {"pt name", "insured", "enrollee", "beneficiary", "recipient", "patient name", "member name", "patient", "member", "subscriber", "name"},
		"date":    {"date of svc", "serv date", "date", "service", "dates", "service dates", "service date", "date of service", "dos", "dates of service", "svc date", "from date"},
		"billed":  {"chg amt", "charge amt", "chg", "charge amount", "submitted charge", "charged", "total billed", "bill amount", "gross", "billed amount", "billed", "charges", "charge", "submitted", "amount billed", "billed amt", "total charge"},
		"allowed": {"eligible", "covered", "allowable", "contracted", "approved amount", "allowed amount", "allowed amt", "allowed", "approved", "contract amount"},
		"paid":    {"amt paid", "payment amount", "we paid", "check amount", "benefit", "net payment", "amount paid", "paid amount", "payment", "paid", "net paid", "plan paid", "benefit paid", "paid amt"},
		"owes":    {"pt owes", "pt share", "member share", "member pays", "patient pays", "you owe", "mbr resp", "patient liability", "patient due", "pt liability", "pt balance", "patient owes", "patient share", "pt resp", "patient resp", "patient responsibility", "member owes", "you may bill", "member resp", "patient balance"},
		"other":   {"adjusted", "adj", "adjustments", "disallowed", "savings", "withheld", "denied", "adjustment", "not covered", "discount", "deductible", "copay", "coinsurance", "reason", "remark", "write off", "contractual"},
	}
	out := map[string][][]string{}
	for k, v := range in {
		for _, s := range v {
			out[k] = append(out[k], split(s))
		}
	}
	return out
}()

type column struct {
	kind   string
	x0, x1 int
}

func (p *Page) header(l []int) []column {
	var out []column
	for a := 0; a < len(l); {
		kind, n := "", 0
		for k, phs := range columns {
			for _, ph := range phs {
				if m := p.phraseAt(l[a], ph); m > n || m == n && m > 0 && k < kind {
					kind, n = k, m
				}
			}
		}
		if n == 0 {
			a++
			continue
		}
		b := p.box(seq(l[a], n))
		out = append(out, column{kind, b.Min.X, b.Max.X})
		a += n
	}
	return out
}

func full(c []column) bool {
	for _, x := range c {
		if x.kind == "paid" {
			return len(c) >= 4
		}
	}
	return false
}

// stacked reads a heading set on two lines, "Plan" over "Paid".
func (p *Page) stacked(k int) []column {
	ws := append(append([]int{}, p.Lines[k]...), p.Lines[k+1]...)
	if p.box(p.Lines[k+1]).Min.Y-p.box(p.Lines[k]).Max.Y > p.high*2 {
		return nil
	}
	sort.SliceStable(ws, func(i, j int) bool { return p.W[ws[i]].Box.Min.X < p.W[ws[j]].Box.Min.X })
	var out []column
	for a := 0; a < len(ws); {
		x0, x1 := p.W[ws[a]].Box.Min.X, p.W[ws[a]].Box.Max.X
		b := a + 1
		for b < len(ws) && p.W[ws[b]].Box.Min.X < x1+p.high*9/10 {
			x1 = max(x1, p.W[ws[b]].Box.Max.X)
			b++
		}
		cell := append([]int{}, ws[a:b]...)
		sort.Ints(cell) // back to reading order: upper line first
		var got []string
		for _, w := range cell {
			if p.low[w] != "" {
				got = append(got, p.low[w])
			}
		}
		a = b
		kind, n := "", 0
		for c, phs := range columns {
			for _, ph := range phs {
				if len(ph) > n && len(ph) == len(got) {
					ok := true
					for i := range ph {
						ok = ok && near(got[i], ph[i])
					}
					if ok {
						kind, n = c, len(ph)
					}
				}
			}
		}
		if n > 0 {
			out = append(out, column{kind, x0, x1})
		}
	}
	return out
}

// table reads the claims on a payment statement.
func (s *Sheet) table(g *Group) {
	// The clearest heading serves every page, in case it is damaged on one.
	var best []column
	for _, p := range g.Pages {
		for k, l := range p.Lines {
			if c := p.header(l); len(c) > len(best) && full(c) {
				best = c
			}
			if k+1 < len(p.Lines) {
				if c := p.stacked(k); len(c) > len(best) && full(c) {
					best = c
				}
			}
		}
	}
	for _, p := range g.Pages {
		var cols []column
		at := -1
		for k, l := range p.Lines {
			c := p.header(l)
			has := map[string]bool{}
			for _, x := range c {
				has[x.kind] = true
			}
			if len(has) >= 3 && (has["date"] || has["claim"]) && len(c) > len(cols) {
				cols, at = c, k
			}
		}
		if at < 0 || best == nil {
			continue
		}
		if len(cols) < len(best) || !full(cols) {
			cols = best
		}
		for k := at + 1; k < len(p.Lines); k++ {
			l := p.Lines[k]
			if p.low[l[0]] == "total" || p.low[l[0]] == "totals" {
				break
			}
			r := &Row{Page: p, Words: l}
			var names []int
			type sum struct {
				ws []int
				v  int64
			}
			var sums []sum
			used := map[int]bool{}
			for i, w := range l {
				if used[w] {
					continue
				}
				if v, ok := ParseMoney(p.W[w].Text); ok {
					sums = append(sums, sum{[]int{w}, v})
					continue
				}
				hit := false
				for _, n := range []int{1, 3} {
					if i+n <= len(l) && r.Date == nil {
						if v, ok := ParseDate(p.join(l[i : i+n])); ok {
							r.Date = p.fact("service_date", "date", valueAt{l[i : i+n], v})
							for _, u := range l[i : i+n] {
								used[u] = true
							}
							hit = true
							break
						}
					}
				}
				if hit {
					continue
				}
				if v, ok := ParseID(p.W[w].Text); ok && len(v) >= 6 && r.Claim == nil {
					r.Claim = p.fact("claim_id", "id", valueAt{[]int{w}, v})
					continue
				}
				if len(sums) == 0 {
					names = append(names, w)
				}
			}
			if len(sums) < 2 || r.Claim == nil && r.Date == nil {
				continue
			}
			if v, ok := p.parse("name", names); ok {
				r.Name = p.fact("patient_name", "name", v)
			}
			var money []column
			for _, c := range cols {
				switch c.kind {
				case "billed", "allowed", "paid", "owes", "other":
					money = append(money, c)
				}
			}
			put := func(kind string, z sum) {
				f := p.fact(kind+"_cents", "money", valueAt{z.ws, z.v})
				switch kind {
				case "billed":
					r.Billed = f
				case "allowed":
					r.Allowed = f
				case "paid":
					r.Paid = f
				case "owes":
					r.Owes = f
				}
			}
			for i, z := range sums {
				if len(sums) == len(money) {
					put(money[i].kind, z)
					continue
				}
				b := p.box(z.ws)
				best, kind := 1<<30, ""
				for _, c := range money {
					d := min(abs(b.Min.X-c.x0), abs(b.Max.X-c.x1))
					if d < best {
						best, kind = d, c.kind
					}
				}
				put(kind, z)
			}
			s.Rows = append(s.Rows, r)
		}
	}
	s.NoTable = len(s.Rows) == 0
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Total adds up what the rows say was paid. It fails when a row has no paid
// amount that could be read.
func (s *Sheet) Total() (int64, bool) {
	var n int64
	for _, r := range s.Rows {
		if r.Paid == nil {
			return 0, false
		}
		n += r.Paid.Cents()
	}
	return n, len(s.Rows) > 0
}
