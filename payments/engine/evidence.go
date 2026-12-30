package engine

import (
	"fmt"
	"slices"
	"strings"
)

// Evidence is one fact with the document and the exact words behind it.
type Evidence struct {
	DocID string `json:"doc_id"`
	Kind  string `json:"kind"`
	Date  string `json:"date,omitempty"`
	Field string `json:"field"`
	Value string `json:"value"`
	Quote string `json:"quote"`
}

// Kinds of document.
const (
	DocRunReport     = "run_report"
	DocDispatch      = "dispatch_record"
	DocPCS           = "pcs"
	DocAuthorization = "authorization"
	DocEligibility   = "eligibility"
	DocAcceptance    = "acceptance_report"
	DocABN           = "abn"
	DocAdmission     = "admission_record"
)

var docWords = map[string]string{
	DocRunReport: "run report", DocDispatch: "dispatch record", DocPCS: "physician certification statement", DocAuthorization: "authorization",
	DocEligibility: "eligibility answer", DocAcceptance: "payer acceptance report", DocABN: "advance beneficiary notice", DocAdmission: "hospital admission record",
}

// proof looks up one fact for a trip. It believes a fact only when the quoted
// words are really in the document, and gives up when two documents disagree.
func (e *engine) proof(tripID, kind, field string) (ev Evidence, ok bool, trouble string) {
	for _, d := range e.docs[tripID] {
		if d.Kind != kind {
			continue
		}
		for _, f := range d.Facts {
			if f.Field != field || f.Value == "" {
				continue
			}
			if strings.TrimSpace(f.Quote) == "" || !strings.Contains(d.Text, f.Quote) {
				trouble = fmt.Sprintf("document %s does not contain the words quoted for %s", d.DocID, field)
				continue
			}
			if ok && ev.Value != f.Value {
				return Evidence{}, false, fmt.Sprintf("documents %s and %s disagree about %s", ev.DocID, d.DocID, field)
			}
			if !ok {
				ev, ok = Evidence{d.DocID, d.Kind, d.Date, f.Field, f.Value, f.Quote}, true
			}
		}
	}
	return ev, ok, trouble
}

// signed finds a signed document of a kind for a trip.
func (e *engine) signed(tripID, kind string) *Document {
	for _, d := range e.docs[tripID] {
		if d.Kind == kind && d.SignedOn != "" {
			return d
		}
	}
	return nil
}

// certified finds a physician certification that covers the trip. Medicare
// wants it dated no more than 60 days before a scheduled trip, or within 48
// hours after an unscheduled one (42 CFR 410.40(e)).
func (e *engine) certified(t *Trip) (Evidence, bool, string) {
	d := e.signed(t.TripID, DocPCS)
	if d == nil {
		return Evidence{}, false, "a signed physician certification for trip " + t.TripID
	}
	if n := daysBetween(d.SignedOn, t.ServiceDate); n > 60 || n < -2 {
		return Evidence{}, false, fmt.Sprintf("a physician certification signed in time for trip %s (the one on file is dated %s)", t.TripID, d.SignedOn)
	}
	ev, ok, _ := e.proof(t.TripID, DocPCS, "medical_need")
	if !ok {
		return Evidence{}, false, "a physician certification for trip " + t.TripID + " that says why an ambulance was needed"
	}
	return ev, true, ""
}

func tripsOf(lines []*line) (out []string) {
	for _, l := range lines {
		if !slices.Contains(out, l.TripID) {
			out = append(out, l.TripID)
		}
	}
	return out
}
