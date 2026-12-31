package join

import (
	"testing"

	"loadedmile/claims/engine"
)

func TestReadTerm(t *testing.T) {
	say := func(value, words string, more ...string) Reply {
		f := map[string]string{"value": value}
		for i := 0; i+1 < len(more); i += 2 {
			f[more[i]] = more[i+1]
		}
		return Reply{Fields: f, Words: words}
	}
	for _, x := range []struct {
		what string
		r    Reply
		ok   bool
	}{
		{engine.AskAuth, say("Yes", "contract, page 4"), true},
		{engine.AskAuth, say("maybe", "contract, page 4"), false},
		{engine.AskAuth, say("yes", ""), false}, // nobody can point to it
		{engine.AskShared, say(" GM ", "a call to the plan"), true},
		{engine.AskShared, say("yes", "a call to the plan"), false},
		{engine.AskDeadline, say("180", "contract, page 9"), true},
		{engine.AskDeadline, say("0", "contract, page 9"), false},
		{engine.AskDeadline, say("half a year", "contract, page 9"), false},
		{engine.AskFilingCode, say("bl", "its website"), true},
		{engine.AskFilingCode, say("??", "its website"), false},
		{engine.AskAuth, say("no", "contract", "from", "2026-01-01", "to", "2026-06-30"), true},
		{engine.AskAuth, say("no", "contract", "from", "2026-07-01", "to", "2026-06-30"), false},
		{engine.AskAuth, say("no", "contract", "from", "July"), false},
	} {
		if p, err := readTerm(x.what, "P1", "Bea", "2026-03-02", x.r); (err == nil) != x.ok {
			t.Errorf("%s, %v: %+v, %v", x.what, x.r.Fields, p, err)
		}
	}
}

// A term counts for the plan and the days it was given for, says where it comes
// from, and never overrules the setup.
func TestTermOnPayer(t *testing.T) {
	p, err := readTerm(engine.AskAuth, "P1", "Bea", "2026-03-02", Reply{Fields: map[string]string{"value": "yes", "from": "2026-01-01"}, Words: "page 4"})
	if err != nil {
		t.Fatal(err)
	}
	on := func(x engine.Payer, day engine.Date) *bool {
		p.onPayer(&x, day)
		if x.Contract == nil {
			return nil
		}
		if x.Contract.AuthForNonEmergency != nil && x.Contract.Per(engine.AskAuth) == "" {
			t.Error("nobody can point to where the term stands")
		}
		return x.Contract.AuthForNonEmergency
	}
	set := &engine.Contract{Source: "contract 7", AuthForNonEmergency: ptr(false)}
	if got := on(engine.Payer{OfficeAllyID: "P1"}, "2026-03-02"); !yes(got) {
		t.Error("the term did not count")
	}
	if on(engine.Payer{OfficeAllyID: "P2"}, "2026-03-02") != nil || on(engine.Payer{OfficeAllyID: "P1"}, "2025-12-31") != nil {
		t.Error("the term counted for another plan or another day")
	}
	if got := on(engine.Payer{OfficeAllyID: "P1", Contract: set}, "2026-03-02"); got == nil || *got {
		t.Error("the term overruled the setup")
	}
	if yes(set.AuthForNonEmergency) || set.TermSources != nil {
		t.Error("the setup itself was changed")
	}
}
