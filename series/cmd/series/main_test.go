package main

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"loadedmile/series"
)

func TestCommands(t *testing.T) {
	const cases = "../../testdata/cases.json"
	var b bytes.Buffer
	if err := run([]string{"check", "-in", cases}, &b); err != nil {
		t.Fatal(err)
	}
	var out series.Answer
	if err := json.Unmarshal(b.Bytes(), &out); err != nil || len(out.Results) != 1 {
		t.Errorf("%v %+v", err, out)
	}
	for _, args := range [][]string{nil, {"what"}, {"check"}, {"check", "-in", "main.go"}, {"serve", "-addr", "0.0.0.0:8990"}} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
