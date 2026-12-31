package world

import (
	"strings"
	"testing"
)

func TestCareless(t *testing.T) {
	w := Make(4, 20000)
	o := w.Careless("LNC")
	if len(o.Claims) < 40 || len(o.Pays) < 40 {
		t.Fatalf("%d claim files and %d payment files", len(o.Claims), len(o.Pays))
	}
	var due, got int64
	short := 0
	for _, r := range o.Rides {
		d, g := int64(0), int64(0)
		for _, n := range r.Due {
			d += n
		}
		for _, n := range r.Got {
			g += n
		}
		if due, got = due+d, got+g; g < d {
			short++
		}
	}
	if got >= due || got < due/2 || short == 0 {
		t.Errorf("got %s of %s, %d trips short", dollars(got), dollars(due), short)
	}
	for _, f := range o.Claims {
		x, err := read837(f.Body)
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		if x.sender != "LNCBILL" || strings.Contains(f.Body, "\n") {
			t.Errorf("%s: sender %q", f.Name, x.sender)
		}
	}
	if y := w.Careless("LNC"); len(y.Bills) != len(o.Bills) || y.Claims[7].Body != o.Claims[7].Body {
		t.Error("the same office came out twice in different ways")
	}
	t.Logf("%d claims, %d payment files, got %s of %s, %d of %d trips short, %v", len(o.Bills), len(o.Pays), dollars(got), dollars(due), short, len(o.Rides), o.Clerked)
}
