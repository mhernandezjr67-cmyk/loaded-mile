package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/estates/law"
	"loadedmile/estates/store"
	"loadedmile/estates/web"
)

// The examples in the README are what the program takes and gives.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var e, k web.Told
	var v law.Event
	var n store.News
	into := map[string]any{"estate": &e, "bankruptcy": &k, "event": &v, "news": &n}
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
	for _, err := range []error{e.Matter.Check(), k.Matter.Check(), e.Debts[0].Check(), k.Debts[0].Check(), v.Check(&e.Matter)} {
		if err != nil {
			t.Error(err)
		}
	}
	// The example death with the example payment, closed, gives the example news.
	e.BeganOn = "2026-03-12"
	es := []law.Event{{Kind: "claim", On: "2026-05-01", Cents: 41250}, v, {Kind: "close", On: "2026-09-01", Why: "paid"}}
	a := law.Look(&e.Matter, &law.Settings{}, e.Debts, es, "2026-09-01")
	if x := a.Bills[0]; x.May != n.MayBill || x.Why != n.Why || x.Paid != n.Paid || a.WriteOff != n.WriteOff {
		t.Errorf("the program says %+v, %d", x, a.WriteOff)
	}
	for w := range law.Closings {
		if !strings.Contains(string(b), "`"+w+"`") {
			t.Errorf("the README does not name %q", w)
		}
	}
}
