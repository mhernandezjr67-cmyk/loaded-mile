package desk

import (
	"slices"

	"loadedmile/calls/books"
)

// Wish is what a patient asked for in Privacy, as far as it matters for a call.
type Wish struct {
	Go      string   `json:"go"` // yes, ask or no
	Why     []string `json:"why"`
	Address string   `json:"use_address"`
}

// Lines is the wish in words.
func (w Wish) Lines() []string {
	out := w.Why
	if w.Address != "" {
		out = append(out[:len(out):len(out)], "Write to this address only: "+w.Address)
	}
	return out
}

// Question is what the part privacy is asked before somebody hears about a patient.
type Question struct {
	TripID  string  `json:"trip_id"`
	Patient Subject `json:"patient"`
	To      string  `json:"to"`
	Name    string  `json:"name"`
	Purpose string  `json:"purpose"`
}

// Subject is the patient in privacy's words.
type Subject struct {
	Name string `json:"name"`
	Born string `json:"dob"`
}

// Before is the question to ask about one ride before this caller hears of it.
func Before(c Caller, p *books.Person, trip string) Question {
	q := Question{TripID: trip, Patient: Subject{p.First + " " + p.Last, p.Born}, To: "other", Name: c.Name, Purpose: "payment"}
	switch c.Kind {
	case "patient", "parent", "holder", "estate":
		q.To = "patient"
	case "family":
		q.To = "family"
	case "insurer":
		q.To, q.Name = "plan", c.Firm
	case "provider":
		q.To, q.Name = "provider", c.Firm
	case "agency":
		q.Name, q.Purpose = c.Firm, "operations"
	}
	return q
}

// Words that many insurers have in their names. They say nothing about which one it is.
var common = []string{"health", "healthcare", "plan", "plans", "insurance", "insurer", "company", "inc", "llc", "corp", "group", "care", "medical", "benefit", "benefits", "the", "and", "for", "part", "services", "service", "of", "a", "b", "co", "life", "mutual", "national", "texas", "supplement", "advantage"}

// SameFirm says whether a caller's company can be an insurer in the books: they share a word that means something.
func SameFirm(said, name string) bool {
	have := Words(said)
	some := false
	for _, w := range Words(name) {
		if slices.Contains(common, w) {
			continue
		}
		some = true
		if slices.ContainsFunc(have, func(x string) bool { return near(x, w) }) {
			return true
		}
	}
	return !some && slices.Equal(have, Words(name)) // a name of common words only has to be the same
}

// Billed says whether a ride was billed to the insurer on the line, or will be, and to whom it was billed.
func Billed(firm string, t *books.Trip, a *books.Agency) (mine bool, others []string) {
	names := []string{}
	for _, c := range t.Claims {
		names = append(names, c.Payer)
	}
	for _, id := range t.Order {
		for _, p := range a.Payers {
			if p.ID == id {
				names = append(names, p.Name)
			}
		}
	}
	for _, n := range names {
		if SameFirm(firm, n) {
			return true, nil
		}
		if !slices.Contains(others, n) {
			others = append(others, n)
		}
	}
	return false, others
}
