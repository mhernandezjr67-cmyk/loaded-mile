package engine_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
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

// The claims engine learns new fields. One of them must not stop a day's work, and
// a typing mistake anywhere else must still be caught.
func TestSkipsWhatOnlyTheClaimsEngineReads(t *testing.T) {
	raw := must[[]byte](t)(os.ReadFile("../testdata/from_claims_engine.json"))
	read := func(raw []byte) (in engine.CheckIn, err error) {
		err = engine.Read(bytes.NewReader(raw), &in)
		return in, err
	}
	var whole map[string]any
	if err := json.Unmarshal(raw, &whole); err != nil {
		t.Fatal(err)
	}
	trip := whole["trips"].([]any)[0].(map[string]any)
	trip["other_patients"] = []any{map[string]any{"member_id": "1"}}
	trip["destination"].(map[string]any)["npi"] = "9000000049"
	whole["claims"].([]any)[0].(map[string]any)["newer"] = 1
	newer := must[[]byte](t)(json.Marshal(whole))

	before, after := must[engine.CheckIn](t)(read(raw)), must[engine.CheckIn](t)(read(newer))
	a, b := must[engine.CheckOut](t)(ready(t).Check(before)), must[engine.CheckOut](t)(ready(t).Check(after))
	if want := []string{"claims.newer", "trips.destination.npi", "trips.other_patients"}; !slices.Equal(b.NotUsed, want) || a.NotUsed != nil {
		t.Errorf("not used: %v and %v, want none and %v", a.NotUsed, b.NotUsed, want)
	}
	if !reflect.DeepEqual(a.Results, b.Results) {
		t.Error("fields nobody reads changed a decision")
	}

	for _, x := range []struct {
		want   string
		change func()
	}{
		{`unknown field "trip"`, func() { whole["trip"] = []any{} }},
		{`unknown field "narative"`, func() { delete(whole, "trip"); whole["chart_notes"] = []any{map[string]any{"narative": "x"}} }},
		{"cannot unmarshal string", func() { delete(whole, "chart_notes"); trip["patients_on_board"] = "one" }},
	} {
		x.change()
		if _, err := read(must[[]byte](t)(json.Marshal(whole))); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("got %v, want %s", err, x.want)
		}
	}
}
