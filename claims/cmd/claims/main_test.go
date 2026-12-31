package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"loadedmile/claims/desk"
	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/claims/oa"
	"loadedmile/claims/paper"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

func call(t *testing.T, into any, args ...string) {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, bytes.NewReader(sample.JSON()), &out); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	if into != nil {
		if err := json.Unmarshal(out.Bytes(), into); err != nil {
			t.Fatalf("%v did not print JSON: %v", args, err)
		}
	}
}

func TestCommands(t *testing.T) {
	var rep engine.Report
	call(t, &rep, "check", "-in", "-")
	if rep.Counts != (engine.Counts{Ready: 4, Held: 1, NotBillable: 1}) {
		t.Errorf("%+v", rep.Counts)
	}
	call(t, &engine.Batch{}, "sample")
	call(t, &map[string]any{}, "rules")
	call(t, nil)
	var d struct {
		Third flow.PollResult `json:"3_poll"`
	}
	call(t, &d, "demo")
	if c := d.Third.Summary.Counts; c[flow.PayerTook] != 3 || c[flow.NeedsPerson] != 1 {
		t.Errorf("demo: %+v", d.Third.Summary)
	}

	// The same loop through files and settings, as a person would run it.
	dir := t.TempDir()
	srv, err := pretend.Start(filepath.Join(dir, "house"), "pretend", "made-up", &pretend.House{User: "pretend", Members: sample.Members()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	t.Setenv("PW", "made-up")
	settings := filepath.Join(dir, "settings.json")
	raw, _ := json.Marshal(map[string]any{"state_file": filepath.Join(dir, "state.json"),
		"sender":    map[string]any{"submitter_id": "PRETENDBILL", "submitter_name": "Pretend Billing", "contact_name": "Pat Example", "contact_phone": "5555550100"},
		"connector": map[string]any{"host": "127.0.0.1", "port": srv.Port, "username": "pretend", "password_env": "PW", "host_key": srv.HostKey, "inbound": "inbound", "outbound": "outbound", "test": true}})
	os.WriteFile(settings, raw, 0o600)
	var o x12.Output
	call(t, &o, "write", "-in", "-", "-out", dir, "-settings", settings)
	if b, err := os.ReadFile(filepath.Join(dir, o.Name)); err != nil || !strings.Contains(o.Name, "OATEST") || !strings.HasPrefix(string(b), "ISA*") {
		t.Error("no preview file", err)
	}
	call(t, &oa.Trial{}, "connect", "-settings", settings)
	call(t, nil, "send", "-in", "-", "-settings", settings)
	made, err := srv.Work()
	if err != nil || len(made) != 5 {
		t.Fatal(made, err)
	}
	var p flow.PollResult
	call(t, &p, "poll", "-in", "-", "-settings", settings)
	var s flow.Summary
	call(t, &s, "status", "-settings", settings)
	if s.Counts[flow.PayerTook] != 2 || s.Counts[flow.NeedsPerson] != 2 {
		t.Errorf("%+v", s.Counts)
	}
	for _, a := range [][]string{{"-send-by", "soon"}, {"-send-by", "2027-01-01"}} { // no such claim, and no such day
		if err := run(append([]string{"add-trips", "-in", "-", "-settings", settings, "-claim", "LMX", "-payer-number", "1", "-approved-by", "Pat"}, a...), bytes.NewReader(sample.JSON()), &bytes.Buffer{}); err == nil {
			t.Error("added trips to a claim that is not there")
		}
	}
	for _, n := range made {
		call(t, &x12.Reply{}, "read", "-file", filepath.Join(dir, "house", "outbound", n))
	}
}

// Print, line up, mail, and never send it again.
func TestPaper(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	raw, _ := json.Marshal(map[string]any{"state_file": filepath.Join(dir, "state.json")})
	os.WriteFile(settings, raw, 0o600)
	var rep engine.Report
	call(t, &rep, "check", "-in", "-")
	ids := []string{}
	for _, r := range rep.Results {
		ids = append(ids, r.ClaimID)
	}
	const office = "../../paper/office.example.json"
	var p Printed
	call(t, &p, "print", "-in", "-", "-settings", settings, "-office", office, "-claim", strings.Join(ids, ","), "-out", dir)
	if len(p.Forms) != 4 || len(p.NotPrinted) != 1 {
		t.Fatalf("%+v", p)
	}
	for _, f := range p.Forms {
		if b, err := os.ReadFile(f.PDF); err != nil || !strings.HasPrefix(string(b), "%PDF") || f.Sheets != 1 {
			t.Error(f, err)
		}
	}
	call(t, nil, "print", "-align", "-office", office, "-out", dir)
	if _, err := os.Stat(filepath.Join(dir, "align.pdf")); err != nil {
		t.Error(err)
	}
	var s flow.Summary
	call(t, &s, "mailed", "-settings", settings, "-file", p.Forms[0].Form, "-approved-by", "Pat Example")
	if s.Counts[flow.Mailed] != 1 {
		t.Errorf("%+v", s)
	}
	call(t, &p, "print", "-in", "-", "-settings", settings, "-office", office, "-claim", p.Forms[0].ClaimID, "-out", dir)
	if len(p.Forms) != 0 || !strings.Contains(p.NotPrinted[0].Reason, "mailed on") {
		t.Errorf("printed again: %+v", p)
	}
	for _, a := range [][]string{
		{"print", "-in", "-", "-settings", settings, "-office", office, "-out", dir}, {"print", "-in", "-", "-settings", settings, "-claim", "X", "-out", dir},
		{"print", "-in", "-", "-settings", settings, "-office", office, "-claim", "X"}, {"print", "-in", "-", "-office", office, "-claim", "X", "-out", dir},
		{"print", "-align", "-office", office}, {"mailed", "-settings", settings, "-file", settings, "-approved-by", "Pat"}, {"mailed", "-settings", settings, "-file", "/nope", "-approved-by", "Pat"},
	} {
		if err := run(a, bytes.NewReader(sample.JSON()), &bytes.Buffer{}); err == nil {
			t.Errorf("%v worked", a)
		}
	}
}

func TestBadCommands(t *testing.T) {
	for _, a := range [][]string{{"nope"}, {"check"}, {"check", "-in", "/nope"}, {"check", "-wat"}, {"send", "-in", "-"}, {"write", "-in", "-"}, {"pretend"}, {"read", "-file", "/nope"}, {"check", "-in", "-", "extra"}} {
		if err := run(a, bytes.NewReader(sample.JSON()), &bytes.Buffer{}); err == nil {
			t.Errorf("%v worked", a)
		}
	}
}

// The README must name every field that goes in or comes out, every source, every
// unverified item and every command, so it cannot fall behind the code.
func TestReadmeIsComplete(t *testing.T) {
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(raw)
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(ty reflect.Type) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Map {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct || seen[ty] || !strings.HasPrefix(ty.PkgPath(), "loadedmile/") && ty.PkgPath() != "main" {
			return
		}
		seen[ty] = true
		for i := 0; i < ty.NumField(); i++ {
			f := ty.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name != "" && name != "-" && !strings.Contains(readme, "`"+name+"`") {
				t.Errorf("README does not explain %s (%s.%s)", name, ty.Name(), f.Name)
			}
			walk(f.Type)
		}
	}
	for _, v := range []any{engine.Batch{}, engine.Report{}, x12.Reply{}, x12.Output{}, flow.State{}, flow.SendResult{}, flow.PollResult{}, flow.FileResult{}, flow.CorrectResult{}, flow.ReopenResult{}, flow.Proof{}, flow.Summary{}, desk.Page{}, desk.Detail{}, desk.Effect{}, Settings{}, Printed{}, paper.Office{}, paper.Form{}, oa.Trial{}} {
		walk(reflect.TypeOf(v))
	}
	for _, s := range engine.AllSources() {
		if s.URL != "" && !strings.Contains(readme, s.URL) {
			t.Errorf("README does not link %s", s.URL)
		}
	}
	for _, u := range engine.Unverified {
		if !strings.Contains(readme, u.ID+" | "+u.Topic+" | "+u.WhatWeDo) {
			t.Errorf("README is missing or out of date on %s", u.ID)
		}
	}
	for _, r := range engine.AllRules {
		if !strings.Contains(readme, "`"+r+"`") {
			t.Errorf("README does not explain the %s check", r)
		}
	}
}

func TestMissingAndExplain(t *testing.T) {
	name := filepath.Join(t.TempDir(), "batch.json")
	if err := os.WriteFile(name, sample.JSON(), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"missing", "-in", name}, nil, &out); err != nil || !strings.Contains(out.String(), `"ready": false`) || !strings.Contains(out.String(), "made-up test number") {
		t.Errorf("%v %s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"explain", "-in", name, "-trip", "2001"}, nil, &out); err != nil || !strings.HasPrefix(out.String(), "Trip 2001 of BAY") || strings.Contains(out.String(), "2002") {
		t.Errorf("%v %s", err, out.String())
	}
	if err := run([]string{"explain", "-in", name, "-trip", "none"}, nil, &out); err == nil {
		t.Error("a trip that is not there was explained")
	}
}
