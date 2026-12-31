package book

import (
	"fmt"
	"slices"

	"loadedmile/privacy/law"
)

// Keeping is an agency's own rule for how long papers are kept. Until a person has set
// it, with a lawyer's name, nothing is ever offered for destruction.
type Keeping struct {
	Years    int    `json:"years"`     // from the day of service. 7 is the least it takes
	Age      int    `json:"until_age"` // a patient who was a child: until this age, plus the years
	Lawyer   string `json:"checked_with"`
	SetBy    string `json:"set_by"`
	SetOn    string `json:"set_on"`
	StateLaw string `json:"state_law"` // what the state's own law asks for, in the lawyer's words
}

// Check says whether it can be taken.
func (k Keeping) Check() error {
	switch {
	case k.Years < 7 || k.Years > 100:
		return no("years", "Medicare papers are kept 7 years (42 CFR 424.516(f)), so it cannot be fewer. 10 is the usual choice.")
	case k.Age < 18 || k.Age > 30:
		return no("until_age", "until_age has to be from 18 to 30.")
	}
	if err := words("The lawyer or compliance person who checked it", k.Lawyer, true); err != nil {
		return err
	}
	return words("What the state's own law asks for", k.StateLaw, true)
}

// Hold stops papers from being destroyed.
type Hold struct {
	HoldID   string   `json:"hold_id"`
	AgencyID string   `json:"agency_id"`
	TripIDs  []string `json:"trip_ids"` // empty: every trip of the agency
	Why      string   `json:"why"`
	From     string   `json:"from"`
	By       string   `json:"by"`
	EndedOn  string   `json:"ended_on,omitempty"`
	EndedBy  string   `json:"ended_by,omitempty"`
	EndedWhy string   `json:"ended_why,omitempty"`
}

// Stops says whether it holds a trip now.
func (h Hold) Stops(trip string) bool {
	return h.EndedOn == "" && (len(h.TripIDs) == 0 || slices.Contains(h.TripIDs, trip))
}

// Kept says until when a trip's papers are kept, and why.
type Kept struct {
	Until string   `json:"until"` // empty: nobody can say yet
	Why   []string `json:"why"`
	Held  []string `json:"held_by"` // what stops it now, whatever the day
}

// Until works it out. The latest day of all counts.
func Until(t Trip, k *Keeping, holds []Hold, mine []*Request, breaches []*Breach, state, today string) Kept {
	out := Kept{Why: []string{}, Held: []string{}}
	for _, h := range holds {
		if h.AgencyID == t.AgencyID && h.Stops(t.TripID) {
			out.Held = append(out.Held, h.Why+" ("+h.HoldID+")")
		}
	}
	for _, r := range mine {
		if r.Covers(t.Patient, t.TripID) && r.Look(state, today).State == "open" {
			out.Held = append(out.Held, "An open request of the patient ("+r.RequestID+")")
		}
	}
	for _, b := range breaches {
		if b.Closed() == "" && slices.ContainsFunc(b.People, func(p Person) bool { return p.AgencyID == t.AgencyID && slices.Contains(p.TripIDs, t.TripID) }) {
			out.Held = append(out.Held, "An open breach ("+b.BreachID+")")
		}
	}
	if k == nil || k.SetOn == "" {
		out.Why = append(out.Why, "Nobody has set how long this agency keeps its papers.")
		return out
	}
	longer := func(day, why string) {
		if day > out.Until {
			out.Until = day
		}
		out.Why = append(out.Why, day+": "+why)
	}
	longer(law.AddYears(t.Service, k.Years), fmt.Sprintf("%d years after the trip, as set by %s", k.Years, k.SetBy))
	if t.Medicare {
		longer(law.AddYears(t.Service, 7), "7 years, 42 CFR 424.516(f)(1)")
	}
	if t.Money != "" {
		longer(law.AddYears(t.Money, 6), "6 years after the last payment or refund, 42 CFR 401.305(f)")
	}
	if !t.Closed {
		out.Until = ""
		out.Why = append(out.Why, "Its books are not closed, or nobody has said so.")
		return out
	}
	if t.Patient.DOB == "" {
		out.Until = ""
		out.Why = append(out.Why, "The birth date is not known, so nobody can say whether this was a child.")
		return out
	}
	if grown := law.AddYears(t.Patient.DOB, 18); t.Service < grown {
		longer(law.AddYears(t.Patient.DOB, k.Age+k.Years), fmt.Sprintf("the patient was a child: until age %d, and %d years more", k.Age, k.Years))
	}
	return out
}

// Batch is one lot of papers to destroy. Nothing in this program deletes them. It says
// which, two people agree, somebody does it, and the proof is kept.
type Batch struct {
	AgencyID string   `json:"agency_id"`
	BatchID  string   `json:"batch_id"`
	MadeOn   string   `json:"made_on"`
	MadeBy   string   `json:"made_by"`
	TripIDs  []string `json:"trip_ids"`
	Approved string   `json:"approved_on"`
	By       string   `json:"approved_by"`
	DoneOn   string   `json:"done_on"`
	DoneBy   string   `json:"done_by"`
	How      string   `json:"how"`   // shredded, wiped, and by whom
	Proof    string   `json:"proof"` // the number of the certificate
	Stopped  string   `json:"stopped_on"`
	Kept     []string `json:"kept_after_all"` // trips that a hold took out again
}

// State of a batch.
func (b *Batch) State() string {
	switch {
	case b.Stopped != "":
		return "stopped"
	case b.DoneOn != "":
		return "done"
	case b.Approved != "":
		return "approved"
	}
	return "waiting"
}

// Approve takes the second person's word.
func (b *Batch) Approve(by, today string) error {
	if b.State() != "waiting" {
		return no("state", "This lot is not waiting for approval.")
	}
	if err := words("The name", by, true); err != nil {
		return err
	}
	if oneName(by, b.MadeBy) {
		return no("same_person", "%s made this lot. Someone else has to approve it.", b.MadeBy)
	}
	b.Approved, b.By = today, by
	return nil
}
