package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"loadedmile/enroll"
)

func TestCommands(t *testing.T) {
	const rec, trips = "../../testdata/record.json", "../../testdata/trips.json"
	var b bytes.Buffer
	if err := run([]string{"check", "-record", rec, "-in", trips}, &b); err != nil {
		t.Fatal(err)
	}
	var out enroll.Response
	if err := json.Unmarshal(b.Bytes(), &out); err != nil || len(out.Answers) != 4 {
		t.Errorf("%v %+v", err, out)
	}
	b.Reset()
	if err := run([]string{"deadlines", "-record", rec, "-as-of", "2026-12-30"}, &b); err != nil || !strings.Contains(b.String(), "license_renewal") {
		t.Errorf("%v %s", err, b.String())
	}
	for _, args := range [][]string{nil, {"what"}, {"check", "-record", "none.json"}, {"check", "-record", trips}, {"deadlines", "-record", rec, "-as-of", "x"},
		{"serve", "-data", t.TempDir(), "-addr", "0.0.0.0:8980"}, {"serve", "-data", "", "-addr", "127.0.0.1:0"}} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
