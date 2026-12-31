package join

import (
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
)

// Texas Medicaid can be given after a trip and still count for it. The 95 days to
// file then start on the day the state added the patient (1 TAC 354.1003). The
// payer's answer rarely says that day, but the state's website shows it, so a person
// is asked when the usual days are over.

// texas says whether the state's own filing days hold for this payer.
func texas(p *parts.Payer) bool {
	return p != nil && (p.Kind == engine.TexasMedicaid || yes(p.TexasPlan))
}

// wantsAddedDay says whether the day Medicaid was given could still save the claim.
func (tr *Trip) wantsAddedDay() bool {
	list := tr.Rec.covers()
	return len(list) == 1 && list[0].AddedOn == "" && tr.Rec.AddedOn == "" && texas(tr.t.Agency.PayerByOA(list[0].OfficeAllyID))
}

const addedHow = " If the state gave the patient Medicaid after the trip, the 95 days start on the day it was added. TexMedConnect shows that day. Answer added_on with the day in \"added_on\", and say in \"words\" where you saw it."

// addedAsk turns a missed filing day into a question a person can settle.
func (tr *Trip) addedAsk(h engine.Hold) *ask {
	if h.Rule != "filing_deadline" || !tr.wantsAddedDay() {
		return nil
	}
	return &ask{Code: "medicaid_added", Subject: "added", Actions: []string{"added_on", "close"}, Why: h.Reason + addedHow}
}

// addedOn takes the day, when the claim may still go by it.
func (tr *Trip) addedOn(who string, r Reply) error {
	d := strings.TrimSpace(r.Fields["added_on"])
	if _, err := time.Parse(time.DateOnly, d); err != nil || d > tr.t.Today {
		return no("bad_date", "Write in \"added_on\" the day the state added the patient, like 2026-01-31.")
	}
	if len(strings.Fields(r.Words)) < 2 {
		return no("need_words", "Say in \"words\" where you saw the day.")
	}
	tr.Rec.AddedOn = d
	f, err := tr.facts()
	if err != nil {
		return err
	}
	if d <= string(f.DateOfService) {
		return no("not_later", "Medicaid was there on the day of the trip already, so the days were counted right.")
	}
	x := f.Trip
	if last := tr.t.batch([]engine.Trip{x}, nil).Check().Results[0].FilingDeadline; last != "" && string(last) < tr.t.Today {
		return no("still_late", "Even counted from %s, the last day to file was %s.", d, last)
	}
	return tr.step(who, "person.medicaid_added", map[string]any{"on": d, "words": r.Words})
}
