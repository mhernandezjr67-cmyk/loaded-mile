package flow_test

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

// Trips stuck behind a service that is down must not hold up the others.
func TestOutageDoesNotHoldUpOtherTrips(t *testing.T) {
	w := setup(t, pretend.Faults{})
	gone := httptest.NewServer(nil)
	gone.Close()
	dead, err := NewRemote(gone.URL, gone.URL, nil)
	w.ok(err)
	line := &noLine{Partners: w.Out, dead: dead}
	line.off.Store(true)
	w.Out, w.Tune.Cool = line, time.Hour
	for i := range 60 {
		w.take(fmt.Sprint("A", i), "TEST-PAID", nil)
	}
	w.idle()
	w.now = w.now.Add(48 * time.Hour) // all of them are due again
	if n := w.count("SELECT count(*) FROM trips WHERE agency_id=$1 AND status='moving' AND stage='transmission'"); n != 60 {
		t.Fatalf("%d of 60 wait for the clearinghouse", n)
	}
	w.take("NEW", "TEST-PAID", nil)
	for range 6 { // eligibility and the like are asked in steps of their own
		if _, err := w.Step(w.ctx, w.agency); err != nil {
			t.Fatal(err)
		}
	}
	w.at("NEW", "transmission")
	line.off.Store(false)
	w.ForgetOutages()
	w.days(2)
	w.at("NEW", "awaiting_payment")
	w.at("A7", "awaiting_payment")
}

func TestFind(t *testing.T) {
	w := setup(t, pretend.Faults{})
	name := func(first, last string) func(obj) {
		return func(o obj) { o["patient"].(obj)["first_name"], o["patient"].(obj)["last_name"] = first, last }
	}
	w.take("T-1", "TEST-PAID", name("José", "Ñúñez-Example"))
	w.take("T-2", "TEST-PAID", name("Ann", "Smithson"))
	w.take("T-3", "TEST-PAID", name("Ann Marie", "Smith"))
	w.take("T-4", "TEST-PAID", name("Smith", "100%_Real"))
	w.idle()
	other := setup(t, pretend.Faults{})
	other.take("T-9", "TEST-PAID", name("Ann", "Smith"))
	claim := w.see("T-2").Claims[0].ClaimID
	for q, want := range map[string]string{
		"T-1": "T-1", "t-1": "", "T-9": "", "smith": "T-2 T-3 T-4", " SMITH ": "T-2 T-3 T-4", "Smith, Ann": "T-3", "smithson,ann": "T-2",
		"ann": "T-2 T-3", "Ann Marie S": "T-3", "ñúñez": "T-1", "José Ñ": "T-1", "100%": "T-4", "%": "", "_": "", "mith": "", strings.ToLower(claim): "T-2", claim: "T-2", "": "T-1 T-2 T-3 T-4",
	} {
		got, err := w.Find(w.ctx, w.agency, q)
		w.ok(err)
		var ids []string
		for _, f := range got {
			ids = append(ids, f.TripID)
		}
		if g := strings.Join(ids, " "); g != want {
			t.Errorf("%q found %q, want %q", q, g, want)
		}
	}
}
