package main

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"loadedmile/owed"
)

func TestCommands(t *testing.T) {
	t.Setenv("LM_TEST", "")
	t.Setenv("OWED_RATES", "")
	const rates, cases = "../../testdata/rates.json", "../../testdata/cases.json"
	var b bytes.Buffer
	if err := run([]string{"check", "-rates", rates, "-in", cases}, &b); err != nil {
		t.Fatal(err)
	}
	var out owed.Response
	if err := json.Unmarshal(b.Bytes(), &out); err != nil || len(out.Results) != 3 {
		t.Errorf("%v %+v", err, out)
	}
	for _, args := range [][]string{nil, {"what"}, {"check", "-in", cases}, {"serve"}, {"check", "-rates", rates}, {"check", "-rates", cases, "-in", cases}, {"serve", "-rates", rates, "-addr", "0.0.0.0:8985"}} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	// Made-up rates are only for a test setup.
	t.Setenv("LM_TEST", "1")
	if x, err := table(""); err != nil || len(x.Places) == 0 {
		t.Error(err)
	}
}
