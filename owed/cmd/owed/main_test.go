package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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
	for _, args := range [][]string{nil, {"what"}, {"check"}, {"check", "-rates", rates}, {"check", "-rates", cases, "-in", cases}, {"serve", "-rates", rates, "-addr", "0.0.0.0:8985"}} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	// Made-up rates are only for a test setup.
	for env, few := range map[string]bool{"": false, "1": true} {
		t.Setenv("LM_TEST", env)
		if x, err := table(""); err != nil || (len(x.Places) < 10) != few {
			t.Errorf("LM_TEST=%q: %v", env, err)
		}
	}
}

// A download that lost much of the list must not replace a good one.
func TestUpdate(t *testing.T) {
	head := "year,political_subdivision,res_rate,non_res_rate,code\n"
	zips, all, half, trips := "year,political_subdivision,zip_code\n", head, head, head
	for i := range 40 {
		trip, mile := fmt.Sprintf("2024,City %02d,100,100,A0427\n", i), fmt.Sprintf("2024,City %02d,10,10,A0425\n", i)
		zips += fmt.Sprintf("2024,City %02d,75%03d\n", i, i)
		all += trip + mile
		trips += trip
		if i < 20 {
			half += trip + mile
		}
	}
	files := map[string]string{"/p": all, "/z": zips, "/n": "year,political_subdivision,npi\n"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if files[r.URL.Path] == "" {
			w.WriteHeader(503)
		}
		io.WriteString(w, files[r.URL.Path])
	}))
	defer srv.Close()
	from := [3]string{srv.URL + "/p", srv.URL + "/z", srv.URL + "/n"}
	out := t.TempDir() + "/rates.json"
	if err := update(io.Discard, from, out, false); err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(out)
	for name, p := range map[string]string{"half the places": half, "no mileage": trips, "the state's site is down": ""} {
		files["/p"] = p
		if err := update(io.Discard, from, out, false); err == nil {
			t.Errorf("%s: no error", name)
		}
		if now, _ := os.ReadFile(out); !bytes.Equal(now, good) {
			t.Fatalf("%s: the good list was replaced", name)
		}
	}
	files["/p"] = trips
	if err := update(io.Discard, from, out, true); err != nil {
		t.Error(err)
	}
	if now, _ := os.ReadFile(out); bytes.Equal(now, good) {
		t.Error("accepted, and not replaced")
	}
}
