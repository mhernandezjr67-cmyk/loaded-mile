package ojson

import (
	"encoding/json"
	"reflect"
	"testing"
)

const file = `{"z": 1.50, "big": 12345678901234567890, "agencies": [{"agency_id": "A", "name": "Old <b> & é", "extra": {"deep": [1, 2.0, null, true]}, "payers": [{"payer_id": "P1", "name": "x", "note": "keep"}]}, {"agency_id": "B"}], "a": {}, "e": []}`

func TestPut(t *testing.T) {
	v, err := Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		path string
		v    any
	}{{"agencies[agency_id=A].name", "New"}, {"agencies[agency_id=A].payers[payer_id=P1].name", "y"}, {"agencies[agency_id=A].payers[payer_id=P2].name", "z"}, {"agencies[agency_id=C].billing.address.city", "Tyler"}, {"agencies[agency_id=C].days", 5}} {
		if err := Put(v, p.path, From(p.v)); err != nil {
			t.Fatal(p.path, err)
		}
		if got, ok := Get(v, p.path); !ok || !Same(got, From(p.v)) {
			t.Fatalf("%s reads %v", p.path, got)
		}
	}
	want := `{"z": 1.50, "big": 12345678901234567890, "agencies": [{"agency_id": "A", "name": "New", "extra": {"deep": [1, 2.0, null, true]}, "payers": [{"payer_id": "P1", "name": "y", "note": "keep"}, {"payer_id": "P2", "name": "z"}]}, {"agency_id": "B"}, {"agency_id": "C", "billing": {"address": {"city": "Tyler"}}, "days": 5}], "a": {}, "e": []}`
	w, _ := Parse([]byte(want))
	if string(Bytes(v)) != string(Bytes(w)) {
		t.Fatalf("%s", Bytes(v))
	}
	for _, bad := range []string{"z.x", "agencies.name", "agencies[agency_id=A].name.first", "big[a=b].c", "agencies[agency_id=A]", "", "a[x=1].y"} {
		before := string(Bytes(v))
		if Put(v, bad, "x") == nil {
			t.Errorf("%q went through", bad)
		}
		if string(Bytes(v)) != before {
			t.Errorf("%q changed something and failed", bad)
		}
	}
	for _, none := range []string{"nothing", "agencies[agency_id=Z]", "agencies[agency_id=A].payers[payer_id=P9].name", "z.y", "agencies.x"} {
		if _, ok := Get(v, none); ok {
			t.Errorf("%q is there", none)
		}
	}
}

// What is written reads as the same data, and writing it again gives the same letters.
func FuzzRound(f *testing.F) {
	for _, s := range []string{file, "[]", `"\u2028<>&"`, "-0.0e10", `{"a":[[],[{}]]}`, `{"a":1,"a":2}`, `{"":""}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		v, err := Parse(raw)
		if err != nil {
			return
		}
		out := Bytes(v)
		again, err := Parse(out)
		if err != nil || !Same(v, again) || string(Bytes(again)) != string(out) {
			t.Fatalf("%q became %q (%v)", raw, out, err)
		}
		var a, b any
		if json.Unmarshal(raw, &a) != nil || json.Unmarshal(out, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("%q and %q hold different data", raw, out)
		}
	})
}
