package owed

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The state's own lists, as they really look: other spellings, a price of nothing,
// two prices, a place with several lists.
func TestStateLists(t *testing.T) {
	const prices = `"year","date_submitted","political_subdivision","res_rate","non_res_rate","code"
"2024","2024-01-02T00:00:00.000","City of A","1000","1200.5","A0427"
"2024","2024-01-02T00:00:00.000","City of A","0","20","a 0425"
"2024","2024-01-02T00:00:00.000","City of A","0","0","A0429"
"2024","2024-01-02T00:00:00.000","City of A","7","7","No Code"
"2024","2024-01-02T00:00:00.000","City of A","50","50","J3490"
"2024","2024-01-02T00:00:00.000","City of A","60","60","j3490"
"2025","2025-08-02T00:00:00.000","City of A","1024","1024","A0427"
"2024","2024-01-02T00:00:00.000","City of  B","900","900","A0427"
"2024","2024-01-02T00:00:00.000","City of C","900","900","A0427"
`
	const zips = `"year","date_submitted","political_subdivision","zip_code"
"2024","","City of A","75002"
"2024","","City of A","75001"
"2024","","City of A","75001"
"2025","","City of A","75001"
"2024","","City of B","75001"
`
	const npis = `"year","date_submitted","political_subdivision","npi"
"2024","","City of A","1000000004"
`
	read := func(p, z, n string) (*Table, *Report, error) {
		return ReadState(strings.NewReader(p), strings.NewReader(z), strings.NewReader(n), today)
	}
	got, rep, err := read(prices, zips, npis)
	if err != nil {
		t.Fatal(err)
	}
	type m = map[string]int64
	want := []Place{
		{Name: "City of A", Lists: []Rates{
			{AppliesFrom: "2024-01-01", ZIPs: []string{"75001", "75002"}, NPIs: []string{"1000000004"}, Cents: m{"A0427": 100000, "A0425": 0, "J3490": 5000}, Other: m{"A0427": 120050, "A0425": 2000}},
			{AppliesFrom: "2025-09-01", ZIPs: []string{"75001"}, Cents: m{"A0427": 102400}, Other: m{}}}},
		{Name: "City of B", Lists: []Rates{{AppliesFrom: "2024-01-01", ZIPs: []string{"75001"}, Cents: m{"A0427": 90000}, Other: m{}}}},
	}
	if !reflect.DeepEqual(got.Places, want) || got.Complete != "2025-12-31" || rep.Places != 2 || rep.Prices != 5 || len(rep.LeftOut) != 4 {
		t.Errorf("got %+v\n%+v", got, rep)
	}
	b, _ := json.Marshal(got)
	if _, err := ReadTable(bytes.NewReader(b)); err != nil {
		t.Error(err)
	}
	for name, x := range map[string][3]string{
		"column gone":   {strings.Replace(prices, "non_res_rate", "nonres", 1), zips, npis},
		"cut off":       {prices[:len(prices)-20], zips, npis},
		"not a number":  {strings.Replace(prices, `"1000"`, `"NaN"`, 1), zips, npis},
		"below zero":    {strings.Replace(prices, `"1000"`, `"-5"`, 1), zips, npis},
		"two prices":    {prices + `"2024","","City of C","901","901","A0427"` + "\n", zips, npis},
		"bad ZIP":       {prices, strings.Replace(zips, "75002", "7500", 1), npis},
		"bad NPI":       {prices, zips, strings.Replace(npis, "1000000004", "1", 1)},
		"bad year":      {strings.Replace(prices, `"2025"`, `"20250"`, 1), zips, npis},
		"no ZIPs":       {prices, zips[:strings.Index(zips, "\n")+1], npis},
		"an error page": {"<html>", zips, npis},
		"nothing":       {"", zips, npis},
	} {
		if _, _, err := read(x[0], x[1], x[2]); err == nil {
			t.Errorf("%s: read all the same", name)
		}
	}
	next, _, err := read(strings.Replace(prices, `"1024","1024"`, `"1030","1030"`, 1), strings.Replace(zips, "City of B", "City of C", 1), npis)
	if err != nil {
		t.Fatal(err)
	}
	changes, lost := Compare(got, next)
	if want := []string{"changed: City of A, from 2025-09-01, A0427: $1,024.00 to $1,030.00", "gone: City of B", "new place: City of C"}; !reflect.DeepEqual(changes, want) || lost != 1 {
		t.Errorf("%q, %d lost", changes, lost)
	}
}

// The list the program is built with is the state's, and it is whole.
func TestStateRates(t *testing.T) {
	x, err := ReadTable(bytes.NewReader(StateRates))
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Places) < 300 || x.Prices() < 5000 || !strings.Contains(x.Source, "Texas Department of Insurance") {
		t.Errorf("%d places, %d prices, %s", len(x.Places), x.Prices(), x.Source)
	}
}
