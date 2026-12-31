package owed

import (
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// StateFiles are the three public lists of the Texas Department of Insurance.
var StateFiles = [3]string{
	"https://data.texas.gov/resource/ipyh-z9mx.csv?$limit=500000&$order=:id", // prices
	"https://data.texas.gov/resource/iyci-uypg.csv?$limit=500000&$order=:id", // ZIP codes
	"https://data.texas.gov/resource/w2yx-y2ra.csv?$limit=500000&$order=:id", // ambulance providers
}

// Report says what the state's lists held and what was left out.
type Report struct {
	Places     int      `json:"places"`
	Prices     int      `json:"prices"`
	NewestYear int      `json:"newest_year"`
	LeftOut    []string `json:"left_out"`
}

// ReadState turns the state's lists into a Table. asOf is the day they were
// downloaded. A list that was cut off or changed its columns is an error.
func ReadState(prices, zips, npis io.Reader, asOf string) (*Table, *Report, error) {
	type key struct {
		place string
		year  int
	}
	lists := map[key]*Rates{}
	rep := &Report{LeftOut: []string{}}
	at := func(row map[string]string) (*Rates, error) {
		y, err := strconv.Atoi(row["year"])
		if err != nil || y < 2024 || y > 2099 {
			return nil, fmt.Errorf("year %q", row["year"])
		}
		name := strings.Join(strings.Fields(row["political_subdivision"]), " ")
		if name == "" {
			return nil, errors.New("no political_subdivision")
		}
		k := key{name, y}
		if lists[k] == nil {
			from := fmt.Sprintf("%d-01-01", y)
			if y == 2025 {
				from = lawAnew // asked for in August 2025, for trips from September on
			}
			lists[k] = &Rates{AppliesFrom: from, ZIPs: []string{}, Cents: map[string]int64{}, Other: map[string]int64{}}
		}
		rep.NewestYear = max(rep.NewestYear, y)
		return lists[k], nil
	}
	left := func(row map[string]string, why string) {
		rep.LeftOut = append(rep.LeftOut, fmt.Sprintf("%s, %s, %q: %s", row["political_subdivision"], row["year"], row["code"], why))
	}
	exact := map[string]bool{} // written properly in the list, not put right by us
	err := rows(prices, []string{"year", "political_subdivision", "res_rate", "non_res_rate", "code"}, func(row map[string]string) error {
		x, err := at(row)
		if err != nil {
			return err
		}
		home, e1 := cents(row["res_rate"])
		other, e2 := cents(row["non_res_rate"])
		if e := errors.Join(e1, e2); e != nil {
			return e
		}
		code := strings.ToUpper(strings.ReplaceAll(row["code"], " ", ""))
		switch {
		case !hcpcs.MatchString(code):
			left(row, "not a billing code")
			return nil
		case home == 0 && other == 0:
			left(row, "a price of nothing for everybody")
			return nil
		}
		id := row["political_subdivision"] + "\x1f" + row["year"] + "\x1f" + code
		if _, twice := x.Cents[code]; twice {
			if x.Cents[code] == home && cmp.Or(x.Other[code], x.Cents[code]) == cmp.Or(other, home) {
				return nil
			}
			if exact[id] && code == row["code"] {
				return fmt.Errorf("%s has two prices for %s in %s", row["political_subdivision"], code, row["year"])
			}
			left(row, "a second price for the same code, written differently")
			if exact[id] {
				return nil
			}
		}
		exact[id] = code == row["code"]
		x.Cents[code] = home
		delete(x.Other, code)
		if other != home {
			x.Other[code] = other
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("the prices: %w", err)
	}
	err = rows(zips, []string{"year", "political_subdivision", "zip_code"}, func(row map[string]string) error {
		x, err := at(row)
		if err == nil && !zip.MatchString(row["zip_code"]) {
			err = fmt.Errorf("ZIP code %q", row["zip_code"])
		}
		if err == nil && !slices.Contains(x.ZIPs, row["zip_code"]) {
			x.ZIPs = append(x.ZIPs, row["zip_code"])
		}
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("the ZIP codes: %w", err)
	}
	err = rows(npis, []string{"year", "political_subdivision", "npi"}, func(row map[string]string) error {
		x, err := at(row)
		if err == nil && !npi.MatchString(row["npi"]) {
			err = fmt.Errorf("NPI %q", row["npi"])
		}
		if err == nil && !slices.Contains(x.NPIs, row["npi"]) {
			x.NPIs = append(x.NPIs, row["npi"])
		}
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("the ambulance providers: %w", err)
	}

	byName := map[string]*Place{}
	for k, x := range lists {
		if len(x.ZIPs) == 0 || len(x.Cents) == 0 {
			rep.LeftOut = append(rep.LeftOut, fmt.Sprintf("%s, %d: it has no usable prices, or no ZIP codes", k.place, k.year))
			continue
		}
		slices.Sort(x.ZIPs)
		slices.Sort(x.NPIs)
		if byName[k.place] == nil {
			byName[k.place] = &Place{Name: k.place}
		}
		byName[k.place].Lists = append(byName[k.place].Lists, *x)
		rep.Prices += len(x.Cents)
	}
	t := &Table{Source: "Texas Department of Insurance, Emergency Services Billing Rates (data.texas.gov ipyh-z9mx, iyci-uypg, w2yx-y2ra), downloaded " + asOf, Complete: fmt.Sprintf("%d-12-31", rep.NewestYear)}
	for _, p := range byName {
		slices.SortFunc(p.Lists, func(a, b Rates) int { return cmp.Compare(a.AppliesFrom, b.AppliesFrom) })
		t.Places = append(t.Places, *p)
	}
	slices.SortFunc(t.Places, func(a, b Place) int { return cmp.Compare(a.Name, b.Name) })
	slices.Sort(rep.LeftOut)
	rep.Places = len(t.Places)
	if rep.Places == 0 {
		return nil, nil, errors.New("the lists are empty")
	}
	return t, rep, nil
}

func rows(r io.Reader, need []string, each func(map[string]string) error) error {
	c := csv.NewReader(r)
	head, err := c.Read()
	if err != nil {
		return fmt.Errorf("no header line: %w", err)
	}
	for _, n := range need {
		if !slices.Contains(head, n) {
			return fmt.Errorf("the column %s is gone; the state changed its list", n)
		}
	}
	for n := 2; ; n++ {
		line, err := c.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		row := map[string]string{}
		for i, h := range head {
			row[h] = strings.TrimSpace(line[i])
		}
		if err := each(row); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
	}
}

func cents(s string) (int64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(v >= 0 && v <= 100_000) { // also catches NaN
		return 0, fmt.Errorf("a price of %q", s)
	}
	return int64(math.Round(v * 100)), nil
}

// Prices counts the prices in a table.
func (t *Table) Prices() (n int) {
	for _, p := range t.Places {
		for _, x := range p.Lists {
			n += len(x.Cents)
		}
	}
	return n
}

// Compare lists what is new in b, for a person to read before it is used.
func Compare(a, b *Table) (changes []string, lost int) {
	old := map[string]*Place{}
	for i := range a.Places {
		old[a.Places[i].Name] = &a.Places[i]
	}
	for i := range b.Places {
		p := &b.Places[i]
		o := old[p.Name]
		delete(old, p.Name)
		if o == nil {
			changes = append(changes, "new place: "+p.Name)
			continue
		}
		for _, x := range p.Lists {
			was := o.on(x.AppliesFrom)
			if was == nil || was.AppliesFrom != x.AppliesFrom {
				changes = append(changes, "new list: "+p.Name+", from "+x.AppliesFrom)
				continue
			}
			for code, c := range x.Cents {
				if v, ok := was.Cents[code]; !ok || v != c || was.Other[code] != x.Other[code] {
					changes = append(changes, fmt.Sprintf("changed: %s, from %s, %s: %s to %s", p.Name, x.AppliesFrom, code, dollars(v), dollars(c)))
				}
			}
			for code := range was.Cents {
				if _, ok := x.Cents[code]; !ok {
					changes = append(changes, fmt.Sprintf("gone: %s, from %s, %s", p.Name, x.AppliesFrom, code))
				}
			}
			if !slices.Equal(was.ZIPs, x.ZIPs) || !slices.Equal(was.NPIs, x.NPIs) {
				changes = append(changes, "other ZIP codes or providers: "+p.Name+", from "+x.AppliesFrom)
			}
		}
	}
	for name := range old {
		changes = append(changes, "gone: "+name)
		lost++
	}
	slices.Sort(changes)
	return changes, lost
}
