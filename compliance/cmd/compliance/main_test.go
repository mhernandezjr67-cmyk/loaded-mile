package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

func call(t *testing.T, dir, name, in string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run([]string{"-data", dir, name}, strings.NewReader(in), &out)
	return out.String(), err
}

func TestDemoRunsFromStartToFinish(t *testing.T) {
	dir := t.TempDir()
	out, err := call(t, dir, "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"let 7 of 9 go", "Due 2027-05-04", "AU-1 is due 2027-05-20", "Nothing changed: true"} {
		if !strings.Contains(out, want) {
			t.Errorf("the demo should say %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "made-up-packet.pdf")); err != nil {
		t.Error("the demo made no packet")
	}
	if _, err := call(t, dir, "demo", ""); err == nil {
		t.Error("the demo ran again over a folder in use")
	}
	if out, err := call(t, dir, "verify", "{}"); err != nil || !strings.Contains(out, `"ok": true`) {
		t.Errorf("verify says %v:\n%s", err, out)
	}
}

func TestCommandLine(t *testing.T) {
	dir := t.TempDir()
	in, err := json.Marshal(sample.Batch())
	if err != nil {
		t.Fatal(err)
	}
	out, err := call(t, dir, "check", string(in))
	if err != nil {
		t.Fatal(err)
	}
	var got engine.CheckOut
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Results) != 9 {
		t.Errorf("check printed %d results: %v", len(got.Results), err)
	}
	for want, args := range map[string][]string{
		"use: compliance":      {},
		"is not an action":     {"-data", dir, "fly"},
		"give the data folder": {"check"},
		"the input is empty":   {"-data", dir, "check"},
	} {
		var out bytes.Buffer
		if err := run(args, strings.NewReader(""), &out); err == nil || !strings.Contains(err.Error(), want) || out.Len() > 0 {
			t.Errorf("%v: the error is %v and should mention %q", args, err, want)
		}
	}

	// A broken log stops every action, and verify explains why.
	path := filepath.Join(dir, "log.jsonl")
	raw, err := os.ReadFile(path) //nolint:gosec // our own temporary folder
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(raw, []byte(`"stop"`), []byte(`"pass"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, dir, "today", "{}"); err == nil || !strings.Contains(err.Error(), "the log is broken") {
		t.Errorf("a changed log was used: %v", err)
	}
	if out, err := call(t, dir, "verify", "{}"); err == nil || !strings.Contains(out, "changed after it was written") {
		t.Errorf("verify says %v:\n%s", err, out)
	}
}
