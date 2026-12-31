// Package desk holds the rules of the phone desk: who is calling, what may be said to them, and what an insurer said.
// Nothing here reads or writes anything.
package desk

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/calls/books"
)

// Refusal is an answer that says what is wrong.
type Refusal struct {
	Status     int
	Code, Text string
}

func (r Refusal) Error() string { return r.Text }

func no(code, f string, a ...any) error { return Refusal{400, code, fmt.Sprintf(f, a...)} }

// How much may be said.
const (
	All     = "all"     // their own rides, bills and claims
	Money   = "money"   // what is owed and why. No places, no care
	Claims  = "claim"   // what stands on the claim
	Nothing = "nothing" // not even that we know the patient
)

// Kind is one sort of caller.
type Kind struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Level string `json:"level"` // once everything is in order
	Needs string `json:"needs"` // what has to be there beside the check: "", "minor", "paper" or "yes"
	Asks  string `json:"asks"`  // the question about it
	Firm  bool   `json:"firm"`  // the caller works somewhere, and says where
	Tell  string `json:"tell"`  // what to do when nothing may be said
	Rule  string `json:"rule"`
}

// Kinds are all callers. The rules are from general knowledge of 45 CFR part 164; the README says so.
var Kinds = []Kind{
	{ID: "patient", Name: "The patient", Level: All, Tell: "Say that you could not match the answers, and that this protects patients. Offer to mail a copy of the bill to the address we have, or to call back at the phone number we have.", Rule: "45 CFR 164.514(h): check who somebody is before saying anything."},
	{ID: "parent", Name: "A child's parent", Level: All, Needs: "minor", Asks: "They are the child's parent or legal guardian, and said so", Tell: "The patient is grown up now, or our books do not know the birth date. Speak with the patient, or treat the caller as family.", Rule: "45 CFR 164.502(g)(3): a parent usually acts for a child."},
	{ID: "holder", Name: "Holds legal papers", Level: All, Needs: "paper", Asks: "We have the paper, such as a power of attorney. Where does it lie?", Tell: "Ask them to send the paper first, and say where to. Until it is here, nothing may be said.", Rule: "45 CFR 164.502(g)(2): a person with legal authority is treated like the patient."},
	{ID: "family", Name: "Family or a friend", Level: Money, Needs: "yes", Asks: "The patient said yes to this. When and how?", Tell: "Ask to speak with the patient for a moment. They only have to say yes. Without that you may still write down what the caller tells you, such as an insurance card.", Rule: "45 CFR 164.510(b): only what this person needs for helping, and only when the patient does not object."},
	{ID: "estate", Name: "Settles the estate", Level: Money, Needs: "paper", Asks: "We have the court paper that names them. Where does it lie?", Tell: "Ask them to send the court paper first. Say that nobody in the family has to pay from their own money because of this call.", Rule: "45 CFR 164.502(g)(4): the one who settles an estate acts for the patient who died."},
	{ID: "insurer", Name: "An insurer", Level: Claims, Firm: true, Tell: "Ask for the member number, the patient's name and the birth date. An insurer that has the claim has all three.", Rule: "45 CFR 164.506(c)(3): what a payer needs to pay, and no more (164.502(b))."},
	{ID: "provider", Name: "A hospital or doctor", Level: Claims, Firm: true, Tell: "Ask for the patient's name, birth date and the day of the ride.", Rule: "45 CFR 164.506(c): for treating the patient, or for their own bill."},
	{ID: "agency", Name: "Our ambulance agency", Level: All, Firm: true, Tell: "Ask for the patient's name, birth date and the day of the ride. When in doubt, call back at the agency's number.", Rule: "We work for them under a contract (45 CFR 164.504(e))."},
	{ID: "lawyer", Name: "A lawyer", Level: Nothing, Firm: true, Tell: "Say neither yes nor no about the patient. Ask for the request in writing with the patient's signed permission. Then it belongs in Privacy.", Rule: "45 CFR 164.508: this takes the patient's signed permission."},
	{ID: "officer", Name: "Police, court, office", Level: Nothing, Firm: true, Tell: "Say neither yes nor no about the patient. Write down the name, the office and a number, and give it to the privacy officer today.", Rule: "45 CFR 164.512: allowed only in named cases, and the privacy officer decides."},
	{ID: "other", Name: "Somebody else", Level: Nothing, Tell: "Say nothing about any patient. If letters or calls for a patient reach the wrong person, write that down, so that the address can be put right.", Rule: "45 CFR 164.502(a): what no rule allows may not be said."},
}

// KindOf finds one.
func KindOf(id string) *Kind {
	for i := range Kinds {
		if Kinds[i].ID == id {
			return &Kinds[i]
		}
	}
	return nil
}

// Caller is who is on the line, as they say.
type Caller struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Firm     string `json:"firm"`
	Relation string `json:"relation"`
	Phone    string `json:"phone"`
}

// Tidy checks what was typed.
func (c *Caller) Tidy() error {
	c.Name, c.Firm, c.Relation = short(c.Name), short(c.Firm), short(c.Relation)
	k := KindOf(c.Kind)
	switch {
	case k == nil:
		return no("kind", "Say who is calling.")
	case k.Firm && c.Firm == "":
		return no("firm", "Ask where they work, and write it down.")
	case k.Firm && c.Name == "":
		return no("name", "Ask for their name.")
	}
	if c.Phone != "" {
		d := books.Digits(c.Phone)
		if len(d) != 10 {
			return no("phone", "A phone number has ten digits.")
		}
		c.Phone = d
	}
	return nil
}

func short(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	return string(r[:min(len(r), 200)])
}

// May is what may be said to somebody, and why.
type May struct {
	Level string `json:"level"`
	Tell  string `json:"tell"`           // what to do, when it is nothing
	Rule  string `json:"rule"`           // where it stands
	Needs string `json:"needs"`          // what is still missing: "check", "paper", "yes", "minor" or nothing
	Asks  string `json:"asks,omitempty"` // the question about it
}

// Decide says what may be said. passed means that the caller's answers matched. proof is what the person at the desk
// wrote about the paper, or about the patient's yes.
func Decide(kind string, passed bool, proof string, p *books.Person, today string) May {
	k := KindOf(kind)
	if k == nil {
		return May{Level: Nothing}
	}
	m := May{Level: Nothing, Tell: k.Tell, Rule: k.Rule}
	proof = strings.TrimSpace(proof)
	switch {
	case k.Level == Nothing:
		return m
	case !passed || p == nil:
		m.Needs = "check"
		return m
	case k.Needs == "minor" && !child(p.Born, today):
		m.Needs = "minor"
		return m
	case k.Needs != "" && proof == "":
		m.Needs, m.Asks = k.Needs, k.Asks
		return m
	case k.ID == "patient" && p.Died:
		m.Tell = "Our books say that this patient died. Do not say so. Hand the call to a manager: either the books are wrong, or somebody uses this name."
		return m
	}
	m.Level, m.Tell = k.Level, ""
	return m
}

func child(born, today string) bool {
	b, err := time.Parse(time.DateOnly, born)
	t, err2 := time.Parse(time.DateOnly, today)
	return err == nil && err2 == nil && t.Before(b.AddDate(18, 0, 0))
}
