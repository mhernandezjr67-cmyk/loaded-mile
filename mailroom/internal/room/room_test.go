package room_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/mailroom/internal/fake"
	"loadedmile/mailroom/internal/room"
	"loadedmile/mailroom/internal/scan"
	"loadedmile/mailroom/internal/score"
	"loadedmile/mailroom/internal/web"
)

// TestWholeRun makes 24 papers, reads them, and holds the result to the rules
// that must never bend.
func TestWholeRun(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	if err := scan.Ready(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	if err := fake.Build(dir, "first", 24, 7); err != nil {
		t.Fatal(err)
	}
	book, err := room.LoadBook(filepath.Join(dir, "trips.json"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	st, err := room.OpenStore(out)
	if err != nil {
		t.Fatal(err)
	}
	r := room.New(book, st, "2026-12-30")
	if err := r.Folder(context.Background(), filepath.Join(dir, "inbox"), nil, nil); err != nil {
		t.Fatal(err)
	}
	rep, err := score.Run(filepath.Join(dir, "truth.json"), out)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Unaccounted != 0 {
		t.Errorf("%d pages lost", rep.Unaccounted)
	}
	if rep.WrongTrip != 0 {
		t.Errorf("%d papers tied to a wrong trip", rep.WrongTrip)
	}
	if rep.NeedsPerson.Right != rep.NeedsPerson.All {
		t.Errorf("papers that needed a person and reached one: %v", rep.NeedsPerson)
	}
	if rep.Kind.Right*100 < rep.Kind.All*85 {
		t.Errorf("right kind: %v", rep.Kind)
	}

	// The same files again must change nothing.
	before, _ := st.List("")
	if err := r.Folder(context.Background(), filepath.Join(dir, "inbox"), nil, nil); err != nil {
		t.Fatal(err)
	}
	if after, _ := st.List(""); len(after) != len(before) {
		t.Errorf("reading the files twice made %d documents of %d", len(after), len(before))
	}

	// Every document is whole JSON with its lists present, and a clear one has
	// no reasons, a kind and an agency.
	for _, d := range before {
		b, _ := json.Marshal(d)
		if strings.Contains(string(b), `"facts":null`) || strings.Contains(string(b), `"reasons":null`) || strings.Contains(string(b), `"trip_ids":null`) {
			t.Errorf("%s has a null list", d.DocID)
		}
		if d.Status == "clear" && (len(d.Reasons) > 0 || d.Kind == "other" || d.Kind == "legal_letter" || d.Match.AgencyID == "") {
			t.Errorf("%s went on and should not have: %s %v", d.DocID, d.Kind, d.Reasons)
		}
	}
	decide(t, r, before)
	guard(t, r)
}

func decide(t *testing.T, r *room.Room, docs []*room.Document) {
	for _, d := range docs {
		if d.Status != "review" {
			continue
		}
		if _, err := r.Decide(d.DocID, room.Decision{Action: "release"}); !errors.Is(err, room.ErrInput) {
			t.Error("a decision with no name was taken")
		}
		if _, err := r.Decide(d.DocID, room.Decision{Action: "release", By: "Pat", TripID: "no-such-trip"}); !errors.Is(err, room.ErrInput) {
			t.Error("a trip that does not exist was taken")
		}
		if d.Kind == "legal_letter" {
			if _, err := r.Decide(d.DocID, room.Decision{Action: "release", By: "Pat"}); !errors.Is(err, room.ErrInput) {
				t.Error("a legal letter was sent on")
			}
		}
		x, err := r.Decide(d.DocID, room.Decision{Action: "handled", By: "Pat", Facts: map[string]any{"patient_dob": "1950-01-02"}})
		if err != nil {
			t.Fatal(err)
		}
		if x.Status != "handled" || x.Reviewed == nil || len(x.Reviewed.Changes) == 0 {
			t.Errorf("the decision was not kept: %+v", x.Reviewed)
		}
		if _, err := r.Decide(d.DocID, room.Decision{Action: "handled", By: "Pat"}); !errors.Is(err, room.ErrInput) {
			t.Error("one paper was decided twice")
		}
	}
}

func guard(t *testing.T, r *room.Room) {
	h := web.Handler(r, "127.0.0.1:8787")
	ask := func(method, host, path, mark string) int {
		q := httptest.NewRequest(method, path, strings.NewReader("{}"))
		q.Host = host
		if mark != "" {
			q.Header.Set("X-Mailroom", mark)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code
	}
	for _, c := range []struct {
		method, host, path, mark string
		want                     int
	}{
		{"GET", "127.0.0.1:8787", "/api/documents", "", http.StatusOK},
		{"GET", "evil.example", "/api/documents", "", http.StatusForbidden},
		{"POST", "127.0.0.1:8787", "/api/intake?name=a.pdf", "", http.StatusForbidden},
		{"GET", "127.0.0.1:8787", "/pages/..%2findex.json", "", http.StatusNotFound},
		{"GET", "127.0.0.1:8787", "/api/documents/..%2f..%2fx", "", http.StatusNotFound},
		{"POST", "127.0.0.1:8787", "/api/documents/d-000000000000-1/decision", "1", http.StatusNotFound},
	} {
		if got := ask(c.method, c.host, c.path, c.mark); got != c.want {
			t.Errorf("%s %s%s gave %d, want %d", c.method, c.host, c.path, got, c.want)
		}
	}
	if err := web.Serve(context.Background(), "0.0.0.0:0", r); err == nil {
		t.Error("the screen agreed to be open to other computers")
	}
}

func TestBadTripList(t *testing.T) {
	f := filepath.Join(t.TempDir(), "trips.json")
	os.WriteFile(f, []byte(`{"trips":[{"agency_id":"A","trip_id":"T","patient":{"name":"X, Y"}},{"agency_id":"A","trip_id":"T","patient":{"name":"X, Y"}}]}`), 0o600)
	if _, err := room.LoadBook(f); err == nil {
		t.Error("a trip listed twice was accepted")
	}
}
