package desk

import (
	"os"
	"strings"
	"testing"

	"loadedmile/learning"
)

func example(t *testing.T) string {
	raw, err := os.ReadFile("../examples/input.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(raw), `"agencies": [`, `"agencies": [{"agency_id":"CFA","name":"C"},{"agency_id":"NLM","name":"N"},`, 1)
}

func TestLookApproveAndAnswer(t *testing.T) {
	book := example(t)
	r, err := Look(book, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Predictions.Claims) != 1 || r.Predictions.Claims[0].ClaimID != "C2" {
		t.Fatalf("it should predict the app's one unsent claim and nothing from the history: %+v", r.Predictions.Claims)
	}
	if len(r.Answers.Answers) != 0 {
		t.Fatal("a rule answered before anyone approved it")
	}
	var id string
	for _, x := range r.Rules.Rules {
		if x.AgencyID == "BAY" && x.Topic == "authorization" && x.Status == learning.Proposed {
			id = x.RuleID
		}
	}
	rules, err := Text(r.Rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Change(rules, id, "autopilot", "2026-12-18", "", true); err == nil {
		t.Error("software approved a rule")
	}
	on, err := Text(Change(rules, id, "Pat Sample", "2026-12-18", "", true))
	if err != nil {
		t.Fatal(err)
	}
	if r, err = Look(book, on); err != nil {
		t.Fatal(err)
	}
	if len(r.Answers.Answers) != 1 || r.Answers.Answers[0].QuestionID != "Q1" {
		t.Errorf("the approved rule did not answer: %+v", r.Answers)
	}
	if _, err := Look(book, strings.Replace(on, "request_late_authorization", "send_without_authorization", 1)); err == nil {
		t.Error("a changed rule was accepted")
	}
}
