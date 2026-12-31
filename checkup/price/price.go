// Package price knows Medicare's own price for a ground ambulance ride from a Texas ZIP
// Code. The lists are those CMS published, taken over from the part rulebook, which reads
// them from CMS and has each checked by a person.
package price

import (
	"embed"
	"encoding/csv"
	"strconv"
	"strings"
)

//go:embed *.csv
var files embed.FS

type rate struct{ urban, rural, super, first17 int64 }

type place struct{ locality, area, from string }

var (
	rates = map[string]map[string]rate{} // by year, then locality and code
	zips  = map[string]map[string]place{}
)

func init() {
	table := func(name string) [][]string {
		b, err := files.ReadFile(name)
		if err != nil {
			panic(err)
		}
		r, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
		if err != nil {
			panic(name + ": " + err.Error())
		}
		return r[1:]
	}
	n := func(s string) int64 {
		x, err := strconv.ParseInt(s, 10, 64)
		if err != nil && s != "" {
			panic(err)
		}
		return x
	}
	for _, y := range []string{"2024", "2025", "2026", "2027"} {
		rates[y] = map[string]rate{}
		for _, r := range table("medicare_rates_" + y + ".csv") {
			rates[y][r[0]+r[1]] = rate{n(r[5]), n(r[6]), n(r[7]), n(r[8])}
		}
	}
	for _, y := range []string{"2024", "2027"} {
		zips[y] = map[string]place{}
		for _, r := range table("medicare_zips_" + y + ".csv") {
			zips[y][r[0]] = place{r[1], r[2], r[3]}
		}
	}
	zips["2025"], zips["2026"] = zips["2024"], zips["2024"]
}

// Line is one line to price. Units are thousandths.
type Line struct {
	Code  string
	Units int64
}

// Ground says whether a code is the base of a ground ride.
func Ground(code string) bool {
	switch code {
	case "A0426", "A0427", "A0428", "A0429", "A0433", "A0434":
		return true
	}
	return false
}

// Medicare gives the price of each line in cents, for a ride of one patient. It gives ok
// only when it is sure: a ground ride from a Texas ZIP Code since 2024, one base line. dialysis takes off
// the 23 percent of planned BLS rides to and from dialysis (42 CFR 414.610(c)(8)).
func Medicare(day, zip string, lines []Line, dialysis bool) (cents []int64, ok bool) {
	if len(day) < 4 || len(zip) < 5 || rates[day[:4]] == nil {
		return nil, false
	}
	p, ok := zips[day[:4]][zip[:5]]
	if !ok || p.from > day {
		return nil, false
	}
	base := ""
	for _, l := range lines {
		if Ground(l.Code) {
			if base != "" {
				return nil, false
			}
			base = l.Code
		} else if l.Code != "A0425" {
			return nil, false
		}
	}
	if base == "" {
		return nil, false
	}
	keep := int64(100)
	if dialysis && base == "A0428" {
		keep = 77
	}
	for _, l := range lines {
		r, ok := rates[day[:4]][p.locality+l.Code]
		if !ok {
			return nil, false
		}
		var c int64
		if l.Code == "A0425" {
			if p.area == "urban" {
				c = whole(r.urban*l.Units, 1000)
			} else {
				first := min(l.Units, 17_000)
				c = whole(r.first17*first+r.rural*(l.Units-first), 1000)
			}
		} else {
			c = map[string]int64{"urban": r.urban, "rural": r.rural, "super_rural": r.super}[p.area]
		}
		cents = append(cents, whole(c*keep, 100))
	}
	return cents, true
}

// whole divides and rounds half up.
func whole(a, by int64) int64 { return (a + by/2) / by }
