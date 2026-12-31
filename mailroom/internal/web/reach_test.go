package web

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/pass"
	"loadedmile/mailroom/internal/room"
)

// Behind the gate, a person sees, opens, decides and finds only what belongs to their agencies.
func TestBehindTheGate(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	st, err := room.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	trip := func(agency, id, name string) match.Trip {
		return match.Trip{AgencyID: agency, TripID: id, ClaimID: "C-" + id, Patient: match.Patient{Name: name, DOB: "1950-01-01"}, ServiceDate: "2026-03-01"}
	}
	r := room.New(&match.Book{Trips: []match.Trip{trip("BAY", "BAY-26-001", "Pat Madeup"), trip("CDR", "CDR-26-001", "Pat Invented"), trip("BAY", "BAY-26-002", "Lee Sample"), trip("BAY", "SAME-1", "Kim Sample"), trip("CDR", "SAME-1", "Kay Sample")}}, st, "2026-03-10")
	cents := int64(100)
	put := func(id string, change func(*room.Document)) {
		d := &room.Document{Schema: "loadedmile.mailroom.document/1", DocID: id, Status: "review", Kind: "denial_letter", Facts: []room.Fact{}, PaymentLines: []room.Line{}, Requested: []room.Requested{}, Related: []string{}, Reasons: []room.Reason{}, Pages: []room.PageOut{}, NotFound: []string{}}
		change(d)
		if err := st.Put(d); err != nil {
			t.Fatal(err)
		}
		for name, b := range map[string]string{"pages/" + id + "-1.jpg": "a picture", "replies/" + id + ".json": `{"letter":"x"}`} {
			if err := os.WriteFile(filepath.Join(st.Dir, name), []byte(b), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	const bay, cdr, unknown, mixed, near, loose = "d-000000000001-1", "d-000000000002-1", "d-000000000003-1", "d-000000000004-1", "d-000000000005-1", "d-000000000006-1"
	put(bay, func(d *room.Document) { d.Match = room.Match{Status: "trip", AgencyID: "BAY", TripID: "BAY-26-001"} })
	put(cdr, func(d *room.Document) { d.Match = room.Match{Status: "trip", AgencyID: "CDR", TripID: "CDR-26-001"} })
	put(unknown, func(d *room.Document) {})
	put(mixed, func(d *room.Document) {
		d.Match.AgencyID = "BAY"
		d.PaymentLines = []room.Line{{AgencyID: "BAY", TripID: "BAY-26-001", Matched: true, PaidCents: &cents}, {AgencyID: "CDR", TripID: "CDR-26-001", Matched: true}}
	})
	put(near, func(d *room.Document) {
		d.Match.AgencyID = "BAY"
		d.Reasons = []room.Reason{{Code: "two_trips", Message: "It could be BAY-26-001 or CDR-26-001."}}
	})
	put(loose, func(d *room.Document) {
		d.Match.AgencyID = "BAY"
		d.PaymentLines = []room.Line{{PatientName: "Nobody Known"}}
	})
	h := Handler(r, "127.0.0.1:8787")
	type may = map[string][]string
	ask := func(method, at, body string, m may) (int, string) {
		t.Helper()
		q := httptest.NewRequest(method, at, strings.NewReader(body))
		q.Host = "127.0.0.1:8787"
		q.Header.Set("X-Mailroom", "1")
		if m != nil {
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "mailroom", UserID: "U1", Name: "Rae Real (made up)", May: m, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code, w.Body.String()
	}
	mine, all := may{"BAY": {look, work}}, may{"*": {look, work}}
	count := func(m may) int {
		_, out := ask("GET", "/api/documents", "", m)
		var x struct {
			Documents []room.Document `json:"documents"`
			You       string          `json:"you"`
		}
		if err := json.Unmarshal([]byte(out), &x); err != nil || x.You != "Rae Real (made up)" {
			t.Error(out, err)
		}
		return len(x.Documents)
	}
	if a, b, c := count(all), count(mine), count(may{"BAY": {"trips.look"}}); a != 6 || b != 1 || c != 0 {
		t.Errorf("the lists hold %d, %d and %d papers, want 6, 1 and 0", a, b, c)
	}
	for _, at := range []string{"/", "/api/documents", "/api/documents/" + bay, "/api/trips?q=pat", "/pages/" + bay + "-1.jpg", "/api/replies/" + bay} {
		if code, out := ask("GET", at, "", nil); code != 401 || !strings.Contains(out, "no_pass") {
			t.Errorf("%s without a pass: %d", at, code)
		}
	}
	for _, id := range []string{bay, cdr, unknown, mixed, near, loose} {
		want := 404
		if id == bay {
			want = 200
		}
		for _, at := range []string{"/api/documents/" + id, "/pages/" + id + "-1.jpg", "/api/replies/" + id} {
			if code, _ := ask("GET", at, "", mine); code != want {
				t.Errorf("%s: %d, want %d", at, code, want)
			}
			if code, _ := ask("GET", at, "", all); code != 200 {
				t.Errorf("%s with every agency: %d", at, code)
			}
		}
	}
	if _, out := ask("GET", "/api/trips?q=pat", "", mine); !strings.Contains(out, "BAY-26-001") || strings.Contains(out, "Invented") {
		t.Error("the trip search:", out)
	}
	yes := `{"action":"handled","by":"Someone Else","trip_id":"%"}`
	for _, c := range []struct {
		id, trip string
		m        may
		want     int
	}{
		{cdr, "CDR-26-001", mine, 404},
		{bay, "CDR-26-001", mine, 403},
		{bay, "SAME-1", mine, 403}, // two agencies use that number, and the mailroom would pick one
		{bay, "BAY-26-002", may{"BAY": {look}}, 403},
		{bay, "BAY-26-002", mine, 200},
	} {
		if code, out := ask("POST", "/api/documents/"+c.id+"/decision", strings.Replace(yes, "%", c.trip, 1), c.m); code != c.want {
			t.Errorf("deciding %s for %s: %d, want %d: %s", c.id, c.trip, code, c.want, out)
		}
	}
	if d, err := st.Get(bay); err != nil || d.Reviewed == nil || d.Reviewed.By != "Rae Real (made up) (U1)" {
		t.Errorf("the decision has to carry the name in the pass: %+v %v", d.Reviewed, err)
	}
	for _, at := range []string{"/api/intake?name=a.txt", "/api/intake?name=a.txt&agency_id=CDR", "/api/intake?name=a.txt&agency_id=*"} {
		if code, _ := ask("POST", at, "x", mine); code != 403 {
			t.Errorf("%s: %d, want 403", at, code)
		}
	}
	os.Setenv("LM_ACCESS_KEYS", filepath.Join(t.TempDir(), "none")) //nolint:errcheck // t.Setenv puts it back
	h = Handler(r, "127.0.0.1:8787")
	if code, _ := ask("GET", "/api/documents", "", all); code != 401 {
		t.Error("without the gate's keys, nothing may be shown:", code)
	}
}
