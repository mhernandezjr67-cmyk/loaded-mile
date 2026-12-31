package load

import (
	"slices"
	"sort"
	"strings"

	"loadedmile/migrate/internal/value"
)

// Pair is two patient records a person should compare.
type Pair struct {
	ID     string   `json:"pair_id"`
	A      Brief    `json:"a"`
	B      Brief    `json:"b"`
	Same   []string `json:"same"`   // what agrees
	Differ []string `json:"differ"` // what does not
	Answer string   `json:"answer"` // same, different, or "" while open
	// Choose says that the two are written differently, so that "same" is only half an
	// answer: one of the two spellings goes on the claims.
	Choose bool   `json:"choose"`
	Right  string `json:"right,omitempty"` // record_id of the one that is written right
}

// Brief is enough of a patient to compare.
type Brief struct {
	RecordID  string      `json:"record_id"`
	OldNumber string      `json:"old_number"`
	Name      string      `json:"name"`
	BirthDate string      `json:"birth_date"`
	Sex       string      `json:"sex"`
	Phone     string      `json:"phone"`
	Address   Address     `json:"address"`
	Insurance []Insurance `json:"insurance"`
	Trips     int         `json:"trips"`
}

// PairID names a pair the same way whichever comes first.
func PairID(a, b *Patient) string {
	x, y := a.key, b.key
	if y < x {
		x, y = y, x
	}
	return "pair-" + Hash(x+"\x00"+y)
}

// RecordID names one old patient record the same way every month.
func RecordID(p *Patient) string { return "rec-" + Hash(p.key) }

// written says whether two records are written alike where an insurer looks.
func written(p, q *Patient) bool {
	return value.Key(p.LastName) == value.Key(q.LastName) && value.Key(p.FirstName) == value.Key(q.FirstName) && (p.BirthDate == q.BirthDate || p.BirthDate == "" || q.BirthDate == "")
}

// Judge compares two records. It joins them only with the same full name, the
// same birth date and the same Social Security or insurance number, and nothing
// that speaks against it. ask is true when a person should look.
func Judge(p, q *Patient) (certain, ask bool, same, differ []string) {
	last, first := value.Key(p.LastName) == value.Key(q.LastName) && p.LastName != "", value.Key(p.FirstName) == value.Key(q.FirstName) && p.FirstName != ""
	birth := p.BirthDate == q.BirthDate && p.BirthDate != ""
	yes := func(ok bool, s string) bool {
		if ok {
			same = append(same, s)
		}
		return ok
	}
	no := func(ok bool, s string) bool {
		if ok {
			differ = append(differ, s)
		}
		return ok
	}
	yes(last && first, "name")
	no(!(last && first), "name")
	yes(birth, "birth date")
	no(!birth && p.BirthDate != "" && q.BirthDate != "", "birth date")
	ssn := yes(p.ssn != "" && p.ssn == q.ssn, "Social Security number")
	against := no(p.ssn != "" && q.ssn != "" && p.ssn != q.ssn, "Social Security number")
	member, clash := false, false
	for _, x := range p.Insurance {
		for _, y := range q.Insurance {
			a, c := value.Key(x.MemberID), value.Key(y.MemberID)
			if len(a) < 6 || len(c) < 6 {
				continue
			}
			if a == c {
				member = true
			} else if x.PayerKind == "medicare" && y.PayerKind == "medicare" {
				clash = true // Medicare gives each person one number
			}
		}
	}
	yes(member, "insurance member number")
	against = no(clash && !member, "Medicare number") || against
	against = no(p.Sex != "" && q.Sex != "" && p.Sex != q.Sex && p.Sex != "U" && q.Sex != "U", "sex") || against
	against = no(p.Suffix != q.Suffix && (p.Suffix != "" && q.Suffix != "" || p.Suffix == "JR" || q.Suffix == "JR"), "Jr or Sr") || against
	m, n := value.Key(p.MiddleName), value.Key(q.MiddleName)
	against = no(m != "" && n != "" && !strings.HasPrefix(m, n) && !strings.HasPrefix(n, m), "middle name") || against
	against = no(p.DeathDate != "" && q.DeathDate != "" && p.DeathDate != q.DeathDate, "date of death") || against
	home := yes(p.Address.Street != "" && value.Key(p.Address.Street) == value.Key(q.Address.Street) && zip5(p.Address.Zip) == zip5(q.Address.Zip), "home address")
	ph := value.Digits(p.Phone)
	phone := yes(len(ph) >= 10 && ph[len(ph)-10:] == lastTen(q.Phone), "phone")

	certain = last && first && birth && (ssn || member) && !against
	nearBirth := !birth && close1(p.BirthDate, q.BirthDate)
	nearFirst := !first && alike(p.FirstName, q.FirstName)
	nearLast := !last && alike(p.LastName, q.LastName)
	switch {
	case certain:
	case last && first && birth: // the same name and day, with no number to prove it or with something against it
		ask = true
	case ssn:
		ask = true
	case last && first && nearBirth && (member || home || phone):
		ask = true
	case last && birth && nearFirst && (member || home || phone):
		ask = true
	case first && birth && (nearLast && (member || home || phone) || member && !clash || home && phone): // a new last name, or a slip
		ask = true
	case last && first && member:
		ask = true
	}
	return certain, ask, same, differ
}

func zip5(z string) string { return z[:min(5, len(z))] }

func lastTen(p string) string {
	d := value.Digits(p)
	if len(d) < 10 {
		return ""
	}
	return d[len(d)-10:]
}

// close1: one digit off, or the month and day swapped.
func close1(a, b string) bool {
	if len(a) != 10 || len(b) != 10 {
		return a != "" != (b != "")
	}
	if a[:4] == b[:4] && a[5:7] == b[8:] && a[8:] == b[5:7] {
		return true
	}
	n := 0
	for i := range a {
		if a[i] != b[i] {
			n++
		}
	}
	return n == 1
}

// alike: one letter off, two swapped, or a short form at the start.
func alike(x, y string) bool {
	a, b := value.Key(x), value.Key(y)
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(a) < 3 {
		return false
	}
	if strings.HasPrefix(b, a) {
		return true
	}
	if len(b)-len(a) > 1 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) == len(b) {
		return a[i+1:] == b[i+1:] || i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:]
	}
	return a[i:] == b[i+1:]
}

const maxBlock = 400

// people finds records of the same person, joins the certain ones and lists the
// rest as questions.
func (b *builder) people() {
	trips := map[string]int{}
	for _, t := range b.res.Trips {
		trips[t.patient]++
	}
	block := map[string][]int{}
	put := func(k string, i int) { block[k] = append(block[k], i) }
	for i, p := range b.order {
		l, f := value.Key(p.LastName), value.Key(p.FirstName)
		if p.ssn != "" {
			put("s"+p.ssn, i)
		}
		if l != "" && f != "" {
			put("n"+l+"|"+f, i)
		}
		if p.BirthDate != "" && l != "" {
			put("b"+p.BirthDate+l[:min(2, len(l))], i)
		}
		if p.BirthDate != "" && f != "" {
			put("f"+p.BirthDate+f, i)
		}
	}
	type link struct{ a, b int }
	seen := map[link]bool{}
	parent := make([]int, len(b.order))
	for i := range parent {
		parent[i] = i
	}
	var root func(int) int
	root = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	var asks, joins, apart []link
	keys := make([]string, 0, len(block))
	for k := range block {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	said := map[link]string{}
	for _, k := range keys {
		g := block[k]
		if len(g) > maxBlock {
			g = g[:maxBlock]
		}
		for x := 0; x < len(g); x++ {
			for y := x + 1; y < len(g); y++ {
				l := link{g[x], g[y]}
				if l.a > l.b {
					l.a, l.b = l.b, l.a
				}
				if l.a == l.b || seen[l] {
					continue
				}
				seen[l] = true
				p, q := b.order[l.a], b.order[l.b]
				certain, ask, _, _ := Judge(p, q)
				if !certain && !ask {
					continue
				}
				ans := ""
				if b.in.Same != nil {
					ans = b.in.Same(p, q)
				}
				said[l] = ans
				switch {
				case ans == "same" || certain && ans == "":
					joins = append(joins, l)
				case ans == "different":
					apart = append(apart, l)
				}
				if ask {
					asks = append(asks, l)
				}
			}
		}
	}
	for _, l := range joins {
		parent[root(l.a)] = root(l.b)
	}
	// A chain may link two records that speak against each other. Then nobody in
	// that chain is joined, except where a person said so.
	group := map[int][]int{}
	for i := range b.order {
		if r := root(i); r != i || parent[i] == i {
			group[r] = append(group[r], i)
		}
	}
	bad := map[int]bool{}
	for r, g := range group {
		for x := 0; x < len(g) && len(g) > 2 && !bad[r]; x++ {
			for y := x + 1; y < len(g); y++ {
				l := link{g[x], g[y]}
				if said[l] == "same" {
					continue
				}
				if c, _, same, differ := Judge(b.order[g[x]], b.order[g[y]]); !c && len(differ) > 0 && len(same) >= 0 {
					bad[r] = true
					break
				}
			}
		}
	}
	for _, l := range apart {
		if root(l.a) == root(l.b) {
			bad[root(l.a)] = true
		}
	}
	if len(bad) > 0 {
		var keep []link
		for _, l := range joins {
			if bad[root(l.a)] && said[l] != "same" {
				asks = append(asks, l)
			} else {
				keep = append(keep, l)
			}
		}
		joins = keep
		for i := range parent {
			parent[i] = i
		}
		for _, l := range joins {
			parent[root(l.a)] = root(l.b)
		}
	}
	brief := func(p *Patient) Brief {
		no := ""
		if len(p.OldNumbers) > 0 {
			no = p.OldNumbers[0]
		}
		return Brief{RecordID(p), no, strings.TrimSpace(strings.Join([]string{p.LastName + ",", p.FirstName, p.MiddleName, p.Suffix}, " ")), p.BirthDate, p.Sex, p.Phone, p.Address, append([]Insurance{}, p.Insurance...), trips[p.key]}
	}
	b.res.Pairs = []Pair{}
	// Ten records that may all be one person need nine questions, not forty-five:
	// a pair is asked only when it links records no other question links yet.
	linked := append([]int(nil), parent...)
	var end func(int) int
	end = func(i int) int {
		for linked[i] != i {
			linked[i] = linked[linked[i]]
			i = linked[i]
		}
		return i
	}
	sort.SliceStable(asks, func(i, j int) bool { return said[asks[i]] != "" && said[asks[j]] == "" })
	for _, l := range asks {
		p, q := b.order[l.a], b.order[l.b]
		if said[l] == "" {
			if end(l.a) == end(l.b) {
				continue
			}
			linked[end(l.a)] = end(l.b)
		}
		_, _, same, differ := Judge(p, q)
		pair := Pair{ID: PairID(p, q), A: brief(p), B: brief(q), Same: list(same), Differ: list(differ), Answer: said[l], Choose: !written(p, q)}
		if said[l] == "same" && b.in.Right != nil {
			pair.Right = b.in.Right(p, q)
		}
		b.res.Pairs = append(b.res.Pairs, pair)
		if said[l] == "" {
			x, y := brief(p), brief(q)
			b.add(Problem{Kind: "possible_same_patient", Record: x.OldNumber, Text: x.Name + " (" + x.OldNumber + ") and " + y.Name + " (" + y.OldNumber + ")"}, PairID(p, q))
		}
	}
	// Join.
	group = map[int][]int{}
	for i := range b.order {
		group[root(i)] = append(group[root(i)], i)
	}
	var out []*Patient
	for i, p := range b.order {
		g := group[root(i)]
		if len(g) == 1 {
			out = append(out, p)
			continue
		}
		best := b.rightest(g, trips)
		if best != i {
			continue
		}
		for _, j := range g {
			if j == i {
				continue
			}
			q := b.order[j]
			_, _, same, _ := Judge(p, q)
			why := "Same " + strings.Join(same, ", ") + "."
			if said[link{min(i, j), max(i, j)}] == "same" {
				why = "A person said so."
			} else if len(same) < 3 {
				why = "Both are the same person as a third record."
			}
			if !written(p, q) && !b.right[p.key] {
				b.add(Problem{Kind: "spelling_not_settled", Record: first(p.OldNumbers), Text: brief(p).Name + " " + p.BirthDate + " is kept, and " + brief(q).Name + " " + q.BirthDate + " is the same person in another record"}, PairID(p, q))
			}
			whole := *q
			whole.Joined = nil
			p.Joined = append(p.Joined, Joined{Why: why, Record: whole})
			p.OldNumbers = append(p.OldNumbers, q.OldNumbers...)
			p.From = append(p.From, q.From...)
			p.Insurance = addInsurance(p.Insurance, q.Insurance)
			p.Aging = append(p.Aging, q.Aging...)
			fill(&p.MiddleName, q.MiddleName)
			fill(&p.Suffix, q.Suffix)
			fill(&p.Sex, q.Sex)
			fill(&p.Phone, q.Phone)
			fill(&p.Email, q.Email)
			fill(&p.DeathDate, q.DeathDate)
			if p.Address.Street == "" {
				p.Address = q.Address
			}
			b.patients[q.key] = p
		}
		out = append(out, p)
	}
	b.res.Patients = out
}

// rightest is the record of one person whose name and birth date are kept: the one a
// person pointed to, or else the spelling most records share, then one other patients have
// too, then one with an insurance number, then the one with the most trips.
func (b *builder) rightest(g []int, trips map[string]int) int {
	if b.right == nil {
		b.right = map[string]bool{}
	}
	if b.in.Right != nil {
		for x, i := range g {
			for _, j := range g[x+1:] {
				id := b.in.Right(b.order[i], b.order[j])
				for _, k := range []int{i, j} {
					if id != "" && RecordID(b.order[k]) == id {
						b.right[b.order[k].key] = true
						return k
					}
				}
			}
		}
	}
	if b.common == nil {
		b.common = map[string]int{}
		for _, p := range b.order {
			b.common["l "+value.Key(p.LastName)]++
			b.common["f "+value.Key(p.FirstName)]++
		}
	}
	score := func(i int) (n [4]int) {
		p := b.order[i]
		for _, j := range g {
			if written(p, b.order[j]) {
				n[0]++
			}
		}
		// A name nobody else in the old books has is more often a slip.
		if n[1] = 1; b.common["l "+value.Key(p.LastName)] <= n[0] {
			n[1]--
		}
		if b.common["f "+value.Key(p.FirstName)] > n[0] {
			n[1]++
		}
		for _, x := range p.Insurance {
			if x.MemberID != "" {
				n[2] = 1
			}
		}
		n[3] = trips[p.key]
		return n
	}
	best := g[0]
	for _, j := range g[1:] {
		if x, y := score(j), score(best); slices.Compare(x[:], y[:]) > 0 {
			best = j
		}
	}
	return best
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func list(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
