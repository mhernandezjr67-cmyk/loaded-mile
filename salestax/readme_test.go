package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"loadedmile/salestax/store"
	"loadedmile/salestax/tax"
)

// The examples in the README are what the program takes, and its answer is what it gives.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Version int         `json:"version"`
		Company tax.Company `json:"company"`
	}
	var u struct {
		Version  int          `json:"version"`
		Customer tax.Customer `json:"customer"`
	}
	var v tax.Invoice
	var a tax.Bill
	var p store.Payment
	var f struct {
		On           string `json:"on"`
		Confirmation string `json:"confirmation"`
		Tax          int64  `json:"tax_cents"`
	}
	into := map[string]any{"company": &c, "customer": &u, "invoice": &v, "bill": &a, "payment": &p, "filed": &f}
	n := 0
	for _, m := range regexp.MustCompile("(?s)```json (\\w+)\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		x := json.NewDecoder(strings.NewReader(m[2]))
		x.DisallowUnknownFields()
		if err := x.Decode(into[m[1]]); err != nil {
			t.Errorf("%s: %v", m[1], err)
		}
		n++
	}
	if n != len(into) {
		t.Fatalf("%d examples", n)
	}
	u.Customer.AgencyID = "BAY"
	if err := c.Company.Check(); err != nil {
		t.Fatal(err)
	}
	if err := u.Customer.Check(); err != nil {
		t.Fatal(err)
	}
	got, err := c.Company.Bill(&u.Customer, &v)
	if err != nil {
		t.Fatal(err)
	}
	if got.Tax != a.Tax || got.Due != a.Due || got.State != a.State || got.Taxed != a.Taxed || got.Total != a.Total || got.Statement != a.Statement || got.Local[0] != a.Local[0] || p.Cents != a.Due || f.Tax != a.Tax {
		t.Errorf("the example says %+v, the program %+v", a, got)
	}
	for _, w := range tax.Works {
		if !strings.Contains(string(b), "`"+w.ID+"`") {
			t.Errorf("the README does not name %s", w.ID)
		}
	}
	for _, k := range tax.Kinds {
		if !strings.Contains(string(b), "`"+k+"`") {
			t.Errorf("the README does not name %s", k)
		}
	}
}
