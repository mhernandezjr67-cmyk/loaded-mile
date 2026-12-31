package parts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"loadedmile/agencies/ojson"
	"loadedmile/agencies/profile"
)

func sample() *profile.Profile { return profile.Sample("NEW", 3) }

func target(t *testing.T, name, body string) *Target {
	t.Helper()
	f := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(f, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	n := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	for _, s := range Specs {
		if s.Name == name {
			return &Target{Spec: s, File: f, Now: func() time.Time { n = n.Add(time.Second); return n }}
		}
	}
	t.Fatal(name)
	return nil
}

func read(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const others = `{"made_up_data": true, "secret_of_that_part": {"x": 1.50}, "agencies": [{"agency_id": "BAY", "name": "Bayline", "weird": [1, 2]}]}`

func TestFiles(t *testing.T) {
	ctx, p := context.Background(), sample()
	for _, s := range Specs {
		if s.Web {
			continue
		}
		x := target(t, s.Name, others)
		if found, _, err := x.Look(ctx, p); found || err != nil {
			t.Fatal(s.Name, found, err)
		}
		if changed, err := x.Write(ctx, p); !changed || err != nil {
			t.Fatal(s.Name, changed, err)
		}
		found, diffs, err := x.Look(ctx, p)
		if !found || len(diffs) > 0 || err != nil {
			t.Fatal(s.Name, diffs, err)
		}
		first := read(t, x.File)
		if changed, err := x.Write(ctx, p); changed || err != nil || read(t, x.File) != first {
			t.Fatalf("%s: writing again changed something: %v", s.Name, err)
		}
		// What the other agency and the part itself had is still there.
		was, _ := ojson.Parse([]byte(others))
		now, _ := ojson.Parse([]byte(first))
		for _, path := range []string{"made_up_data", "secret_of_that_part", "agencies[agency_id=BAY]"} {
			a, _ := ojson.Get(was, path)
			b, ok := ojson.Get(now, path)
			if !ok || !ojson.Same(a, b) {
				t.Errorf("%s lost %s", s.Name, path)
			}
		}
		olds, _ := filepath.Glob(x.File + ".before-*")
		if len(olds) != 1 || read(t, olds[0]) != others {
			t.Errorf("%s: no copy of the old file", s.Name)
		}
		if info, _ := os.Stat(x.File); info.Mode().Perm() != 0o640 {
			t.Errorf("%s: the file's rights changed to %v", s.Name, info.Mode())
		}
		// The part's own fields of our agency survive a later change.
		if s.Once != nil {
			own := s.Once(p)[0].Path
			_ = ojson.Put(now, "agencies[agency_id=NEW]."+own, ojson.From([]string{"filled in there"}))
			if err := os.WriteFile(x.File, ojson.Bytes(now), 0o600); err != nil {
				t.Fatal(err)
			}
			q := *p
			q.Name = "Renamed EMS"
			if changed, err := x.Write(ctx, &q); !changed || err != nil {
				t.Fatal(s.Name, err)
			}
			if b := read(t, x.File); !strings.Contains(b, "filled in there") || !strings.Contains(b, "Renamed EMS") {
				t.Errorf("%s lost its own %s", s.Name, own)
			}
		}
	}
}

// A contract that changes from one way of paying to another leaves nothing of the old one, or app refuses the whole file.
func TestContractChanges(t *testing.T) {
	ctx, p := context.Background(), sample()
	x := target(t, "app", others)
	for _, f := range []func(*profile.Payer){func(y *profile.Payer) { y.PercentBps, y.MedicareBps, y.RatesCents = 6000, 0, nil }, func(y *profile.Payer) { y.PercentBps, y.RatesCents = 0, map[string]int64{"A0425": 900, "A0428": 30000} }, func(y *profile.Payer) { y.RatesCents, y.MedicareBps = nil, 12000 }} {
		f(&p.Payers[len(p.Payers)-1])
		if _, err := x.Write(ctx, p); err != nil {
			t.Fatal(err)
		}
		v, _ := ojson.Parse([]byte(read(t, x.File)))
		at := "agencies[agency_id=NEW].payers[payer_id=" + p.Payers[len(p.Payers)-1].PayerID + "]."
		n := 0
		for _, k := range []string{"percent_bps", "rates_cents", "medicare_share_bps"} {
			if _, ok := ojson.Get(v, at+k); ok {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d ways of paying", n)
		}
	}
}

func TestBrokenFiles(t *testing.T) {
	ctx, p := context.Background(), sample()
	for _, body := range []string{"", "{", "[]", `"x"`, `{"agencies": 5}`, `{"agencies": {}}`, `{"agencies": [{"agency_id": "NEW", "billing": "x"}]}`, `{"agencies": [{"agency_id":"NEW","agency_id":"NEW"}]}`} {
		x := target(t, "app", body)
		var b *Broken
		if _, err := x.Write(ctx, p); !errors.As(err, &b) {
			t.Errorf("%q gives %v", body, err)
		}
		if read(t, x.File) != body {
			t.Errorf("%q was changed", body)
		}
	}
	x := target(t, "app", others)
	x.File += ".gone"
	if _, err := x.Write(ctx, p); !errors.Is(err, ErrAway) {
		t.Error(err)
	}
}

// Somebody saves the file between our reading and our writing. Their change must not be lost.
func TestSomebodyElseSaves(t *testing.T) {
	ctx, p := context.Background(), sample()
	x := target(t, "app", others)
	n, now := 0, x.Now
	x.Now = func() time.Time { // called after reading and before the swap
		if n++; n == 1 {
			if err := os.WriteFile(x.File, []byte(strings.Replace(others, "Bayline", "Changed just now", 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return now()
	}
	if changed, err := x.Write(ctx, p); !changed || err != nil {
		t.Fatal(err)
	}
	if b := read(t, x.File); !strings.Contains(b, "Changed just now") || !strings.Contains(b, `"NEW"`) {
		t.Fatal("somebody's change was lost")
	}
	if l, _ := filepath.Glob(x.File + ".*"); len(l) != 1 {
		t.Fatalf("files left behind: %v", l)
	}
}

func TestWeb(t *testing.T) {
	ctx, p := context.Background(), sample()
	kept, fail := map[string]map[string]any{}, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/agencies/")
		if r.Header.Get("Authorization") != "Bearer key" {
			w.WriteHeader(401)
			w.Write([]byte(`{"code":"bad_key","message":"This key does not open anything."}`)) //nolint:errcheck // a test
			return
		}
		if fail > 0 {
			fail--
			w.WriteHeader(503)
			return
		}
		if r.Method == "PUT" {
			m := map[string]any{}
			if json.NewDecoder(r.Body).Decode(&m) != nil {
				w.WriteHeader(400)
				return
			}
			kept[id] = m
		}
		if kept[id] == nil {
			w.WriteHeader(404)
			w.Write([]byte(`{"code":"not_found"}`)) //nolint:errcheck // a test
			return
		}
		json.NewEncoder(w).Encode(kept[id]) //nolint:errcheck // a test
	}))
	defer srv.Close()
	for _, s := range Specs {
		if !s.Web {
			continue
		}
		clear(kept)
		x := &Target{Spec: s, URL: srv.URL + "/", Pass: "key", Now: time.Now, HTTP: srv.Client()}
		fail = 1
		if _, err := x.Write(ctx, p); err == nil {
			t.Error("a part that is down counts as written")
		}
		if changed, err := x.Write(ctx, p); !changed || err != nil {
			t.Fatal(s.Name, err)
		}
		if changed, err := x.Write(ctx, p); changed || err != nil {
			t.Fatal(s.Name, "twice", err)
		}
		if s.Once != nil { // what counts only at the start is not sent again with another value
			own := s.Once(p)[0]
			kept["NEW"][own.Path] = "theirs"
			kept["NEW"]["name"] = "Typed in there"
			_, d, err := x.Look(ctx, p)
			if err != nil || !reflect.DeepEqual(d, []Difference{{"name", "Typed in there", p.Name}}) {
				t.Fatal(d, err)
			}
			if _, err := x.Write(ctx, p); err != nil || kept["NEW"][own.Path] != "theirs" || kept["NEW"]["name"] != p.Name {
				t.Fatal(s.Name, kept["NEW"], err)
			}
		}
		x.Pass = "wrong"
		var b *Broken
		if _, _, err := x.Look(ctx, p); !errors.As(err, &b) || !strings.Contains(b.Why, "key") {
			t.Error(err)
		}
		if x.Pass = ""; true {
			if _, _, err := x.Look(ctx, p); !errors.Is(err, ErrAway) {
				t.Error(err)
			}
		}
	}
}

// The steps name a file that intake can read, and never leave a word out.
func TestSteps(t *testing.T) {
	p, seen := sample(), map[string]bool{}
	p.KeepsDrugs = true
	for _, s := range Steps(p) {
		if seen[s.ID] || s.What == "" || s.How == "" {
			t.Errorf("%+v", s)
		}
		seen[s.ID] = true
		if s.File != "" && !json.Valid([]byte(s.File)) {
			t.Errorf("%s is not JSON", s.ID)
		}
	}
	if !seen["medicaid"] || !seen["drugs"] {
		t.Error("steps are missing")
	}
	if p.Address.State = "OK"; len(Steps(p)) != len(seen)-1 {
		t.Error("Oklahoma does not need Texas Medicaid")
	}
}
