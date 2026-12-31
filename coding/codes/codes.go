// Package codes holds the official lists of diagnosis codes (ICD-10-CM), HCPCS
// codes and ZIP codes, and says whether a code was in force on a given day.
// The tables are built from the files CMS and CDC publish; see cmd/build-tables.
package codes

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed data
var data embed.FS

// Row is one code during the time its meaning stayed the same.
type Row struct {
	Code     string `json:"code"`
	Title    string `json:"title"`
	From     string `json:"from"`
	To       string `json:"to"` // empty while it is still in force
	Billable bool   `json:"billable"`
	State    string `json:"state,omitempty"` // ZIP codes only
	Area     string `json:"area,omitempty"`  // ZIP codes only: urban, rural, super_rural
}

type table struct {
	rows  map[string][]Row
	order []string // every code, sorted
	first string   // the day the oldest edition starts
	upTo  string   // the day after which nothing is known
}

func lines(name string) (head string, out [][]string) {
	raw, err := data.ReadFile("data/" + name + ".tsv.gz")
	if err != nil {
		panic(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		panic(err)
	}
	s := bufio.NewScanner(z)
	s.Buffer(nil, 1<<20)
	s.Scan()
	head = s.Text()
	for s.Scan() {
		out = append(out, strings.Split(s.Text(), "\t"))
	}
	if s.Err() != nil {
		panic(s.Err())
	}
	return
}

func load(name, upTo string, fill func(*Row, []string)) *table {
	head, list := lines(name)
	t := &table{rows: map[string][]Row{}, first: head[strings.LastIndex(head, " ")+1:], upTo: upTo}
	for _, l := range list {
		r := Row{Code: l[0], From: l[1], To: l[2]}
		fill(&r, l[3:])
		if _, ok := t.rows[r.Code]; !ok {
			t.order = append(t.order, r.Code)
		}
		t.rows[r.Code] = append(t.rows[r.Code], r)
	}
	return t
}

// How far each list reaches. The editions end when CMS brings out the next one.
var (
	icd = sync.OnceValue(func() *table {
		return load("icd10cm", "2027-09-30", func(r *Row, f []string) { r.Billable, r.Title = f[0] == "1", f[1] })
	})
	hcpcs = sync.OnceValue(func() *table {
		return load("hcpcs", "2027-03-31", func(r *Row, f []string) { r.Billable, r.Title = true, f[0] })
	})
	zips = sync.OnceValue(func() *table {
		return load("zip", "2027-12-31", func(r *Row, f []string) { r.Billable, r.State, r.Area = true, f[0], f[1] })
	})
)

// Answer says whether a code may be used on a day. When it may not, Why says so
// in plain words. Known is false when the day lies outside the lists, and then
// nothing else can be said.
type Answer struct {
	Code  string `json:"code"`
	Day   string `json:"day"`
	Known bool   `json:"known"`
	Valid bool   `json:"valid"`
	Why   string `json:"why,omitempty"`
	Row   *Row   `json:"row,omitempty"`
	More  []Row  `json:"more,omitempty"` // more exact codes under a heading
}

func (t *table) at(code, day string) *Row {
	for i := range t.rows[code] {
		r := &t.rows[code][i]
		if r.From <= day && (r.To == "" || day <= r.To) {
			return r
		}
	}
	return nil
}

func (t *table) check(code, day, what string) Answer {
	a := Answer{Code: code, Day: day}
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		a.Why = "the day must look like 2027-01-31"
		return a
	}
	if day < t.first || day > t.upTo {
		a.Why = fmt.Sprintf("the %s list here covers %s to %s", what, t.first, t.upTo)
		return a
	}
	a.Known = true
	if a.Row = t.at(code, day); a.Row == nil {
		all := t.rows[code]
		switch {
		case len(all) == 0:
			a.Why = fmt.Sprintf("%s is not on the official %s list", code, what)
		case day < all[0].From:
			a.Why = fmt.Sprintf("%s is only in force from %s", code, all[0].From)
		default:
			a.Why = fmt.Sprintf("%s ended on %s", code, all[len(all)-1].To)
		}
		return a
	}
	if !a.Row.Billable {
		a.Why = code + " is a heading, and a claim needs one of the codes under it"
		a.More = t.under(code, day)
		return a
	}
	a.Valid = true
	return a
}

func (t *table) under(code, day string) []Row {
	var out []Row
	i, _ := slices.BinarySearch(t.order, code)
	for ; i < len(t.order) && strings.HasPrefix(t.order[i], strings.TrimSuffix(code, ".")); i++ {
		if r := t.at(t.order[i], day); r != nil && r.Billable {
			out = append(out, *r)
		}
	}
	return out
}

var icdShape = regexp.MustCompile(`^[A-Z][0-9A][0-9A-Z][0-9A-Z]{0,4}$`)

// Dotted writes a diagnosis code the usual way: S72002A becomes S72.002A.
func Dotted(code string) string {
	c := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), ".", ""))
	if icdShape.MatchString(c) && len(c) > 3 {
		return c[:3] + "." + c[3:]
	}
	return c
}

// Diagnosis checks an ICD-10-CM code, with or without its dot.
func Diagnosis(code, day string) Answer { return icd().check(Dotted(code), day, "ICD-10-CM") }

// HCPCS checks a service code such as A0429, or a modifier such as GM.
func HCPCS(code, day string) Answer {
	return hcpcs().check(strings.ToUpper(strings.TrimSpace(code)), day, "HCPCS")
}

// ZIP checks the first five digits of a ZIP code.
func ZIP(zip, day string) Answer {
	zip = strings.TrimSpace(zip)
	if len(zip) > 5 {
		zip = zip[:5]
	}
	return zips().check(zip, day, "ZIP code")
}

// ---- the instructions printed with each code ----

type instruction struct{ code, kind, words string }

var notes = sync.OnceValue(func() map[string][]instruction {
	out := map[string][]instruction{}
	_, list := lines("notes")
	for _, l := range list {
		out[l[0]] = append(out[l[0]], instruction{l[0], l[1], l[2]})
	}
	return out
})

// above gives a code and every heading over it: S72.002A, S72.002, S72.00, S72.0, S72.
func above(code string) []string {
	out := []string{code}
	for c := code; len(c) > 3; {
		c = strings.TrimSuffix(c[:len(c)-1], ".")
		out = append(out, c)
	}
	return out
}

var refs = regexp.MustCompile(`([A-Z][0-9A][0-9A-Z](?:\.[0-9A-Z]{1,4})?)(-)?(?:\s*-\s*([A-Z][0-9A][0-9A-Z](?:\.[0-9A-Z]{1,4})?))?`)

// points says whether words such as "stroke (I60-I63, G45.-)" name a code.
func points(words, code string) bool {
	flat := strings.ReplaceAll(code, ".", "")
	for _, m := range refs.FindAllStringSubmatch(words, -1) {
		a, b := strings.ReplaceAll(m[1], ".", ""), strings.ReplaceAll(m[3], ".", "")
		if b != "" {
			if flat >= a && (flat <= b || strings.HasPrefix(flat, b)) {
				return true
			}
		} else if strings.HasPrefix(flat, a) {
			return true
		}
	}
	return false
}

// NeverTogether looks for an "Excludes1" instruction between two codes: the book
// says they may not be on one claim for the same problem. It gives the book's words.
func NeverTogether(a, b string) (string, bool) {
	a, b = Dotted(a), Dotted(b)
	for _, x := range [][2]string{{a, b}, {b, a}} {
		for _, c := range above(x[0]) {
			for _, n := range notes()[c] {
				if n.kind == "never_with" && points(n.words, x[1]) && !points(n.words, x[0]) {
					return fmt.Sprintf("under %s the book excludes: %s", c, n.words), true
				}
			}
		}
	}
	return "", false
}

// Instructions are the book's notes for a code and the headings over it.
type Instructions struct {
	CodeFirst  []string `json:"code_first,omitempty"`
	AddCode    []string `json:"add_code,omitempty"`
	AlsoCalled []string `json:"also_called,omitempty"`
}

func Notes(code string) (out Instructions) {
	for _, c := range above(Dotted(code)) {
		for _, n := range notes()[c] {
			switch n.kind {
			case "code_first":
				out.CodeFirst = append(out.CodeFirst, n.words)
			case "add_code":
				out.AddCode = append(out.AddCode, n.words)
			case "also_called":
				if c == Dotted(code) {
					out.AlsoCalled = append(out.AlsoCalled, n.words)
				}
			}
		}
	}
	return
}

// ---- looking a code up by words ----

type entry struct {
	code  string
	words map[string]bool
	n     int
	shown string
}

type finder struct {
	entries []entry
	has     map[string][]int32 // word -> entries
}

var small = map[string]bool{"of": true, "the": true, "and": true, "or": true, "with": true, "in": true, "to": true, "a": true, "by": true, "for": true, "on": true, "due": true, "without": true, "not": true, "elsewhere": true, "classified": true, "nos": true, "nec": true}

func wordsOf(s string) []string {
	f := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
	out := f[:0]
	for _, w := range f {
		if !small[w] {
			out = append(out, stem(w))
		}
	}
	return out
}

func stem(w string) string {
	if len(w) > 4 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "is") && !strings.HasSuffix(w, "us") {
		return w[:len(w)-1]
	}
	return w
}

// Words in brackets are other ways to say it and do not make an entry longer.
var brackets = regexp.MustCompile(`\([^)]*\)`)

var find = sync.OnceValue(func() *finder {
	f := &finder{has: map[string][]int32{}}
	add := func(code, words string) {
		e := entry{code: code, words: map[string]bool{}, shown: words}
		for _, w := range wordsOf(words) {
			if !e.words[w] {
				e.words[w] = true
				f.has[w] = append(f.has[w], int32(len(f.entries)))
			}
		}
		e.n = len(wordsOf(brackets.ReplaceAllString(words, " ")))
		f.entries = append(f.entries, e)
	}
	_, list := lines("index")
	for _, l := range list {
		add(l[1], l[0])
	}
	for _, c := range icd().order {
		if r := icd().rows[c]; r[len(r)-1].Billable {
			add(c, r[len(r)-1].Title)
		}
	}
	return f
})

// Hit is a code that fits the words someone looked for.
type Hit struct {
	Row
	Matched string `json:"matched"` // the index entry or title that fits
}

// Search finds codes in force on a day by words, using the official alphabetic
// index and the titles. Every word must be there; the shortest entry comes first.
func Search(words, day string, most int) []Hit {
	f := find()
	want := wordsOf(words)
	out := []Hit{}
	if len(want) == 0 {
		return out
	}
	var rare []int32
	for i, w := range want {
		l := f.has[w]
		if len(l) == 0 && len(w) >= 3 { // the start of a word is enough
			for k, v := range f.has {
				if strings.HasPrefix(k, w) {
					l = append(l, v...)
				}
			}
			want[i] = w + "*"
		}
		if i == 0 || len(l) < len(rare) {
			rare = l
		}
	}
	type hit struct {
		e   *entry
		row *Row
	}
	var hits []hit
	for _, i := range rare {
		e := &f.entries[i]
		ok := true
		for _, w := range want {
			if p, cut := strings.CutSuffix(w, "*"); cut {
				ok = ok && func() bool {
					for x := range e.words {
						if strings.HasPrefix(x, p) {
							return true
						}
					}
					return false
				}()
			} else {
				ok = ok && e.words[w]
			}
		}
		if ok {
			if r := icd().at(e.code, day); r != nil {
				hits = append(hits, hit{e, r})
			}
		}
	}
	weight := func(h hit) int {
		core := wordsOf(brackets.ReplaceAllString(h.e.shown, " "))
		for _, w := range want { // a word found only in brackets is a weaker match
			if !slices.ContainsFunc(core, func(c string) bool { return strings.HasPrefix(c, strings.TrimSuffix(w, "*")) }) {
				return h.e.n + 6
			}
		}
		if n := len(h.row.Code); n == 8 && (h.row.Code[7] == 'A' || h.row.Code[7] == 'B') {
			return h.e.n
		} else if n == 8 {
			return h.e.n + 20 // a later visit or an after-effect, which an ambulance rarely codes
		}
		return h.e.n
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if x, y := weight(a), weight(b); x != y {
			return x - y
		}
		return strings.Compare(a.e.code, b.e.code)
	})
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.e.code] {
			seen[h.e.code] = true
			if out = append(out, Hit{*h.row, h.e.shown}); len(out) == most {
				break
			}
		}
	}
	return out
}
