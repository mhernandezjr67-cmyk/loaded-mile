package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"loadedmile/veterans/store"
	"loadedmile/veterans/way"
)

// The examples in the README are what the program takes and gives.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var trip store.Sent
	var v way.Veteran
	var s way.Stay
	var e way.Event
	var n store.News
	into := map[string]any{"trip": &trip, "veteran": &v, "stay": &s, "event": &e, "news": &n}
	for _, x := range regexp.MustCompile("(?s)```json (\\w+)\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		d := json.NewDecoder(strings.NewReader(x[2]))
		d.DisallowUnknownFields()
		if err := d.Decode(into[x[1]]); err != nil {
			t.Errorf("%s: %v", x[1], err)
		}
		delete(into, x[1])
	}
	if len(into) > 0 {
		t.Fatalf("no example for %v", into)
	}
	for _, err := range []error{trip.Check(), v.Check(), s.Check(), e.Check()} {
		if err != nil {
			t.Error(err)
		}
	}
	// The example trip with the example facts and the example payment gives the example news.
	es := []way.Event{{Kind: "claim", On: "2026-03-20", Cents: 120_000}, e}
	a := way.Look(&trip.Trip, &v, &s, es, time.Date(2026, 4, 20, 14, 0, 0, 0, time.UTC))
	if a.Stage != n.Stage || a.Bill.May != n.MayBill || a.Bill.Why != n.Why || a.Order.First != n.First || !strings.HasPrefix(a.Order.Why, n.FirstWhy) {
		t.Errorf("the program says %+v %+v", a.Bill, a.Order)
	}
	for _, m := range []map[string]string{way.Stages, way.Titles, way.Reasons} {
		for k := range m {
			if !strings.Contains(string(b), "`"+k+"`") {
				t.Errorf("the README does not name %q", k)
			}
		}
	}
}
