package join

import (
	"strings"
	"testing"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
)

// What the first hospital lacked is asked once, with the crew's reason beside it,
// and never taken from the crew's reason.
func TestWhatTheFirstHospitalLacked(t *testing.T) {
	tr := &Trip{t: &Tx{Agency: &parts.Agency{AgencyID: "BAY"}}}
	h := engine.Hold{Rule: "authorization", Reason: "The plan needs an authorization.", Ask: &engine.Ask{What: engine.AskLacked}}
	q := tr.lackedAsk(&Facts{MovedFor: "Cardiac Specialty"}, h)
	if q == nil || q.Code != "service_lacked" || !strings.Contains(q.Why, "reason for the move: Cardiac Specialty.") {
		t.Fatalf("asked %+v", q)
	}
	if q = tr.lackedAsk(&Facts{}, h); q == nil || strings.Contains(q.Why, "reason for the move") {
		t.Errorf("without a reason on the chart: %+v", q)
	}
	tr.Rec.Asked = []string{"service_lacked"}
	if q = tr.lackedAsk(&Facts{}, h); q != nil {
		t.Errorf("asked twice: %+v", q)
	}
	tr.Rec.Asked = nil
	if q = tr.lackedAsk(&Facts{}, engine.Hold{Rule: "authorization", Reason: "x"}); q != nil {
		t.Errorf("asked about something else: %+v", q)
	}
}

// The day Medicaid was given is asked only when it could still save the claim.
func TestWhenMedicaidWasGiven(t *testing.T) {
	yes := true
	ag := &parts.Agency{AgencyID: "BAY", Payers: []parts.Payer{{PayerID: "MCD", OfficeAllyID: "T0002", Kind: engine.TexasMedicaid}, {PayerID: "STAR", OfficeAllyID: "T0007", Kind: engine.OtherMedicaid, TexasPlan: &yes}, {PayerID: "UNI", OfficeAllyID: "T0005", Kind: engine.Commercial}}}
	late := engine.Hold{Rule: "filing_deadline", Reason: "The filing deadline was 2026-06-01."}
	for _, c := range []struct {
		name   string
		covers []parts.Cover
		rule   string
		known  string
		want   bool
	}{
		{"the state itself", []parts.Cover{{OfficeAllyID: "T0002"}}, "filing_deadline", "", true},
		{"a health plan of the state", []parts.Cover{{OfficeAllyID: "T0007"}}, "filing_deadline", "", true},
		{"any other plan", []parts.Cover{{OfficeAllyID: "T0005"}}, "filing_deadline", "", false},
		{"coverage said the day", []parts.Cover{{OfficeAllyID: "T0002", AddedOn: "2026-05-01"}}, "filing_deadline", "", false},
		{"a person said the day", []parts.Cover{{OfficeAllyID: "T0002"}}, "filing_deadline", "2026-05-01", false},
		{"another payer went first", []parts.Cover{{OfficeAllyID: "T0005"}, {OfficeAllyID: "T0002"}}, "filing_deadline", "", false},
		{"something else is wrong", []parts.Cover{{OfficeAllyID: "T0002"}}, "claim_data", "", false},
	} {
		tr := &Trip{t: &Tx{Agency: ag}, Rec: Record{Coverage: &parts.Coverage{Covers: c.covers}, AddedOn: c.known}}
		h := late
		h.Rule = c.rule
		if got := tr.addedAsk(h) != nil; got != c.want {
			t.Errorf("%s: asked %v", c.name, got)
		}
	}
}
