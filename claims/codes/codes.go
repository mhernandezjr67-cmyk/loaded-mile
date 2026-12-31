// Package codes says whether a diagnosis code (ICD-10-CM) or a ZIP code was in force
// on a given day. The two lists are copies of those the coding part builds from the
// files of CMS and CDC. A test says when the copies are old.
package codes

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"slices"
	"strings"
	"sync"
)

//go:embed icd10cm.tsv.gz
var icdFile []byte

//go:embed zip.tsv.gz
var zipFile []byte

// The last day each list speaks for. New editions come out every quarter or year.
const (
	diagnosesUpTo = "2027-09-30"
	zipsUpTo      = "2027-12-31"
)

// UpTo gives the last day that each list speaks for.
func UpTo() (diagnoses, zips string) { return diagnosesUpTo, zipsUpTo }

type span struct {
	from, to string // to is empty while it is in force
	exact    bool   // a claim may carry it, and it is no heading
	state    string // ZIP codes only
}

type list struct {
	first string
	rows  map[string][]span
	order []string
}

func load(raw []byte, fill func(*span, []string)) *list {
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		panic(err)
	}
	l := &list{rows: map[string][]span{}}
	s := bufio.NewScanner(z)
	s.Buffer(nil, 1<<20)
	s.Scan()
	l.first = s.Text()[strings.LastIndex(s.Text(), " ")+1:]
	once := map[string]string{} // the same few days and states, thousands of times
	keep := func(s string) string {
		if once[s] == "" {
			once[s] = strings.Clone(s)
		}
		return once[s]
	}
	for s.Scan() {
		f := strings.SplitN(s.Text(), "\t", 5)
		f[3] = keep(f[3])
		x := span{from: keep(f[1]), to: keep(f[2])}
		fill(&x, f[3:])
		code := strings.ReplaceAll(f[0], ".", "")
		if l.rows[code] == nil {
			l.order = append(l.order, code)
		}
		l.rows[code] = append(l.rows[code], x)
	}
	if s.Err() != nil {
		panic(s.Err())
	}
	slices.Sort(l.order)
	return l
}

var (
	diagnoses = sync.OnceValue(func() *list {
		return load(icdFile, func(x *span, f []string) { x.exact = f[0] == "1" })
	})
	zips = sync.OnceValue(func() *list {
		return load(zipFile, func(x *span, f []string) { x.exact, x.state = true, f[0] })
	})
)

func (l *list) at(code, day string) *span {
	for i := range l.rows[code] {
		if x := &l.rows[code][i]; x.from <= day && (x.to == "" || day <= x.to) {
			return x
		}
	}
	return nil
}

// Answer is what a list says. When Known is false the day lies outside the list, and
// nothing can be said.
type Answer struct {
	Known, Valid bool
	Why          string   // why not, in plain words
	Under        []string // the exact codes under a heading, without dots
	State        string   // of a ZIP code
}

// Diagnosis checks a code without its dot on a day such as 2027-01-31.
func Diagnosis(code, day string) Answer {
	l := diagnoses()
	if len(day) != 10 || day < l.first || day > diagnosesUpTo {
		return Answer{}
	}
	a := Answer{Known: true}
	switch x := l.at(code, day); {
	case x != nil && x.exact:
		a.Valid = true
	case x != nil:
		a.Why = "is a heading, and a claim needs one of the exact codes under it"
		i, _ := slices.BinarySearch(l.order, code)
		for ; i < len(l.order) && strings.HasPrefix(l.order[i], code); i++ {
			if y := l.at(l.order[i], day); y != nil && y.exact {
				a.Under = append(a.Under, l.order[i])
			}
		}
	case len(l.rows[code]) == 0:
		a.Why = "is not on the official list of diagnosis codes"
	case day < l.rows[code][0].from:
		a.Why = "is in force only from " + l.rows[code][0].from
	default:
		a.Why = "ended on " + l.rows[code][len(l.rows[code])-1].to
	}
	return a
}

// ZIP checks the first five digits of a ZIP code against the list Medicare prices
// ambulance trips with.
func ZIP(zip, day string) Answer {
	l := zips()
	if len(day) != 10 || day < l.first || day > zipsUpTo || len(zip) < 5 {
		return Answer{}
	}
	if x := l.at(zip[:5], day); x != nil {
		return Answer{Known: true, Valid: true, State: x.state}
	}
	return Answer{Known: true, Why: "is not on Medicare's list of ZIP codes"}
}
