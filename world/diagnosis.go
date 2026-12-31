package world

import (
	"slices"
	"strings"
)

// Crews pick from NEMSIS's short list, and some of its codes are only headings
// in the ICD-10-CM book. A clearinghouse takes nothing but the full code.
var fullCodes = map[string][3]string{ // right side, left side, side not written down
	"T07":    {"T07.XXXA", "T07.XXXA", "T07.XXXA"},
	"J96.9":  {"J96.90", "J96.90", "J96.90"},
	"S79.91": {"S79.911A", "S79.912A", "S79.919A"},
	"S79":    {"S79.911A", "S79.912A", "S79.919A"}, // charted as a symptom
	"I21":    {"I21.9", "I21.9", "I21.9"},
	"S49.9":  {"S49.91XA", "S49.92XA", "S49.90XA"},
}

func undotted(code string) string { return strings.ReplaceAll(code, ".", "") }

// heading says whether a code on a claim is one that no payer takes.
func heading(code string) bool {
	for k := range fullCodes {
		if undotted(k) == undotted(code) {
			return true
		}
	}
	return false
}

// Side is the side of the body that is hurt, and whether the crew wrote it down.
// It is empty when no side matters.
func (t *Trip) Side() (side string, written bool) {
	x, ok := fullCodes[t.Problem.dx]
	if !ok || x[0] == x[1] {
		return "", true
	}
	n := number(t.TripID[len(t.TripID)-2:])
	return []string{"right", "left"}[n%2], n%10 > 1
}

// Diagnosis is the full code that a claim for this trip should carry.
func (t *Trip) Diagnosis() string {
	x, ok := fullCodes[t.Problem.dx]
	if side, _ := t.Side(); !ok {
		return t.Problem.dx
	} else if side == "left" {
		return x[1]
	}
	return x[0]
}

// why is the crew's reason for the ambulance, with the side when they wrote it.
func (t *Trip) why() string {
	side, written := t.Side()
	if side == "" || !written {
		return t.Problem.why
	}
	return strings.NewReplacer("injured hip", "injured "+side+" hip", "shoulder pain", side+" shoulder pain").Replace(t.Problem.why)
}

// badCode finds a diagnosis on a claim that is only a heading.
func badCode(c *Filed) bool { return slices.ContainsFunc(c.Diagnoses, heading) }
