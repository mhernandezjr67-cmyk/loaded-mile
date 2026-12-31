// Package ask puts one list of questions to several parts, so that their answers can be laid side by side.
//
// This file uses only the standard library and is copied, as it is, next to the code that is asked.
package ask

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

// Q is one question. Which fields count depends on the kind.
type Q struct {
	Kind string `json:"kind"`
	Day  string `json:"day,omitempty"`  // of the trip, or of the notice
	Then string `json:"then,omitempty"` // another day, such as the first payer's answer
	Code string `json:"code,omitempty"`
	Zip  string `json:"zip,omitempty"`
	N    int64  `json:"n,omitempty"` // thousandths of a mile
	Yes  bool   `json:"yes,omitempty"`
	Text string `json:"text,omitempty"`
}

func (q Q) String() string {
	s := ""
	for _, x := range []string{q.Day, q.Then, q.Code, q.Zip, q.Text} {
		if x != "" {
			s += " " + x
		}
	}
	if q.N != 0 {
		s += fmt.Sprintf(" %d.%03d miles", q.N/1000, q.N%1000)
	}
	if q.Yes {
		s += " dialysis"
	}
	return s
}

// Answer lets a part answer the questions whose kind it knows. An empty answer means it has nothing to say.
func Answer(t *testing.T, knows map[string]func(Q) string) {
	b, err := os.ReadFile(os.Getenv("LM_ASK"))
	if err != nil {
		t.Skip("run by stress agree")
	}
	var list []Q
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	said := map[int]string{}
	for i, q := range list {
		if f := knows[q.Kind]; f != nil {
			func() {
				defer func() {
					if p := recover(); p != nil {
						said[i] = fmt.Sprintf("crash: %v", p)
					}
				}()
				if a := f(q); a != "" {
					said[i] = a
				}
			}()
		}
	}
	b, _ = json.Marshal(said)
	if err := os.WriteFile(os.Getenv("LM_SAY"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Cents writes amounts one after the other.
func Cents(l ...int64) string { return fmt.Sprint(l) }
