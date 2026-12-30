package engine_test

import (
	"os"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
)

// testdata/from_claims_engine.json is the claims engine's own sample batch and the
// claims it made from it, copied as they came. Both programs must read one record
// the same way.
func TestReadsWhatTheClaimsEngineWrites(t *testing.T) {
	f := must[*os.File](t)(os.Open("../testdata/from_claims_engine.json"))
	defer func() { _ = f.Close() }()
	var in engine.CheckIn
	if err := engine.Read(f, &in); err != nil {
		t.Fatal(err)
	}
	if len(in.Claims) != 4 {
		t.Fatalf("the claims engine made 4 claims and %d were read", len(in.Claims))
	}
	// Its sample puts one crew on four trips at the same hour, which is rightly
	// stopped when they are checked together.
	r := must[engine.CheckOut](t)(ready(t).Check(in)).Results[0]
	finding(t, r, "overlapping_trips", "stop", "same crew member")

	claims := in.Claims
	for _, c := range claims {
		b := ready(t)
		in.Claims = []engine.Claim{c}
		if r := must[engine.CheckOut](t)(b.Check(in)).Results[0]; r.Decision != "clear" {
			t.Errorf("claim %s is %s: %s", r.ClaimID, r.Decision, strings.Join(bad(r.Findings), " | "))
		}
		if r := must[engine.SendOut](t)(b.Send(engine.SendIn{AsOf: in.AsOf, Claims: in.Claims})).Results[0]; !r.MayGo {
			t.Errorf("claim %s could not go: %v", r.ClaimID, r.Why)
		}
	}
}
