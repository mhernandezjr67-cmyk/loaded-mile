package room

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/read"
)

// Decision is what a person says about a paper that was held for them.
type Decision struct {
	Action  string         `json:"action"` // release sends it on; handled closes it without sending it on
	By      string         `json:"by"`
	Note    string         `json:"note"`
	Kind    string         `json:"kind"`     // set only to correct it
	TripID  string         `json:"trip_id"`  // set only to correct it
	ReplyBy string         `json:"reply_by"` // set only to correct it
	Facts   map[string]any `json:"facts"`    // corrected values by fact name; cents as whole numbers
	// Signature is what the person sees where a signature goes. It is set only when
	// they looked and say so.
	Signature *Signed `json:"signature"`
}

// Signed is a person's word on whether a paper is signed.
type Signed struct {
	Present  string `json:"present"`   // yes or no
	SignedOn string `json:"signed_on"` // the date beside it; empty when there is none
	Who      string `json:"who"`       // patient, representative or crew; on a patient signature form
}

// ErrInput marks a decision that cannot be taken as given.
var ErrInput = errors.New("not accepted")

func refuse(s string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(s, a...)) }

func isDate(s string) bool { _, err := time.Parse(read.Day, s); return err == nil }

// Decide applies a person's decision. What they changed is kept beside what
// the mailroom read.
func (r *Room) Decide(id string, x Decision) (*Document, error) {
	r.Store.mu.Lock()
	defer r.Store.mu.Unlock()
	d, err := r.Store.Get(id)
	if err != nil {
		return nil, err
	}
	if d.Status != "review" {
		return nil, refuse("this paper is not waiting for a person")
	}
	if x.By = strings.TrimSpace(x.By); x.By == "" || len(x.By) > 100 || len(x.Note) > 2000 {
		return nil, refuse("say who decided, and keep the note under 2000 letters")
	}
	if x.Action != "release" && x.Action != "handled" {
		return nil, refuse("the action must be release or handled")
	}
	rv := &Reviewed{By: x.By, At: time.Now().UTC().Format(time.RFC3339), Note: x.Note, Changes: []Change{}}
	if x.Kind != "" && x.Kind != d.Kind {
		if !has(read.Kinds, x.Kind) {
			return nil, refuse("there is no kind %q", x.Kind)
		}
		rv.Changes = append(rv.Changes, Change{"kind", d.Kind, x.Kind})
		d.Kind = x.Kind
	}
	for name, v := range x.Facts {
		at := -1
		for i := range d.Facts {
			if d.Facts[i].Name == name {
				at = i
			}
		}
		typ := "text"
		switch {
		case at >= 0:
			typ = d.Facts[at].Type
		case strings.HasSuffix(name, "_cents"):
			typ = "money"
		case strings.HasSuffix(name, "_date"), name == "patient_dob", name == "valid_from", name == "valid_to":
			typ = "date"
		}
		if factNames[name] == "" && at < 0 {
			return nil, refuse("there is no fact %q", name)
		}
		switch typ {
		case "money":
			n, ok := v.(float64)
			if !ok || n != float64(int64(n)) || n < 0 || n > 1e11 {
				return nil, refuse("%s must be whole cents", name)
			}
			v = int64(n)
		default:
			s, ok := v.(string)
			if s = strings.TrimSpace(s); !ok || s == "" || len(s) > 300 || typ == "date" && !isDate(s) {
				return nil, refuse("%s is not a usable value", name)
			}
			v = s
		}
		if at < 0 {
			rv.Changes = append(rv.Changes, Change{name, nil, v})
			d.Facts = append(d.Facts, Fact{Name: name, Type: typ, Value: v, Confidence: 1, Checked: "person"})
			continue
		}
		if fmt.Sprint(d.Facts[at].Value) != fmt.Sprint(v) {
			rv.Changes = append(rv.Changes, Change{name, d.Facts[at].Value, v})
			d.Facts[at].Value = v
		}
		d.Facts[at].Checked, d.Facts[at].Confidence = "person", 1
	}
	if x.ReplyBy != "" {
		if !isDate(x.ReplyBy) {
			return nil, refuse("the reply date must be YYYY-MM-DD")
		}
		if d.Deadline == nil {
			d.Deadline = &Deadline{For: "reply"}
		}
		if d.Deadline.ReplyBy != x.ReplyBy {
			rv.Changes = append(rv.Changes, Change{"reply_by", d.Deadline.ReplyBy, x.ReplyBy})
			d.Deadline.ReplyBy, d.Deadline.How = x.ReplyBy, "person"
		}
	}
	if x.Signature != nil {
		if err := d.signed(*x.Signature, rv); err != nil {
			return nil, err
		}
	}
	var trip *match.Trip
	want := x.TripID
	if want == "" {
		want = d.Match.TripID
	}
	book := r.Book()
	for i := range book.Trips {
		if book.Trips[i].TripID == want {
			trip = &book.Trips[i]
		}
	}
	if x.TripID != "" {
		if trip == nil {
			return nil, refuse("trip %q is not in the trip list", x.TripID)
		}
		if d.Match.TripID != x.TripID {
			rv.Changes = append(rv.Changes, Change{"trip_id", d.Match.TripID, x.TripID})
		}
		d.Match = Match{Status: "trip", AgencyID: trip.AgencyID, TripID: trip.TripID, ClaimID: trip.ClaimID, Patient: &match.Patient{Name: trip.Patient.Name, DOB: trip.Patient.DOB},
			TripIDs: []string{trip.TripID}, Agreed: []string{"person"}, Differs: []string{}}
	}
	if x.Action == "release" {
		// The rules a person's word does not lift.
		if d.Kind == read.Legal {
			return nil, refuse("a legal letter is closed as handled, not sent on")
		}
		if d.Kind == read.Other && (x.Signature == nil || x.Signature.Present != "yes") {
			return nil, refuse("a paper of no known kind goes on only when you say it is signed; choose its kind, or close it as handled")
		}
		if d.Kind == read.Form || d.Kind == read.PCS {
			switch {
			case d.Signature == nil || d.Signature.Present == "unclear":
				return nil, refuse("say whether the form is signed")
			case d.Kind == read.Form && d.Signature.Present == "yes" && d.Signature.Who == "":
				return nil, refuse("say who signed: the patient, somebody for the patient, or the crew")
			}
		}
		if d.Match.AgencyID == "" {
			return nil, refuse("choose the trip first")
		}
		if (d.Kind == read.Denial || d.Kind == read.Records) && d.Deadline == nil {
			return nil, refuse("give the date an answer is due")
		}
	}
	d.Reviewed = rv
	d.Status = map[string]string{"release": "clear", "handled": "handled"}[x.Action]
	if d.Kind == read.Records && trip != nil && len(d.Requested) > 0 && len(rv.Changes) > 0 {
		// A draft for another patient's trip must not live on.
		if err := r.draft(d, trip); err != nil {
			return nil, err
		}
	}
	return d, r.Store.Put(d)
}

// signed writes down what a person says about the signature, beside what the
// mailroom made of it.
func (d *Document) signed(x Signed, rv *Reviewed) error {
	x.SignedOn = strings.TrimSpace(x.SignedOn)
	switch {
	case x.Present != "yes" && x.Present != "no":
		return refuse("the signature must be yes or no")
	case x.SignedOn != "" && !isDate(x.SignedOn):
		return refuse("the date beside the signature must be YYYY-MM-DD")
	case x.Present == "no" && (x.SignedOn != "" || x.Who != ""):
		return refuse("a paper that is not signed has no signer and no date of signing")
	case x.Who != "" && !has([]string{"patient", "representative", "crew"}, x.Who):
		return refuse("who signed must be patient, representative or crew")
	case x.Who != "" && d.Kind != read.Form:
		return refuse("who signed is asked only for a patient signature form")
	case x.SignedOn > time.Now().Add(24*time.Hour).Format(read.Day):
		return refuse("the date beside the signature is in the future")
	}
	was := d.Signature
	if was == nil {
		was = &Signature{}
	}
	set := func(name, from, to string) {
		if from != to {
			rv.Changes = append(rv.Changes, Change{name, from, to})
		}
	}
	set("signature_present", was.Present, x.Present)
	set("signed_on", was.SignedOn, x.SignedOn)
	if d.Kind == read.Form {
		set("signed_by", was.Who, x.Who)
	}
	d.Signature = &Signature{Present: x.Present, How: "person", SignedOn: x.SignedOn, Who: x.Who, Box: was.Box}
	return nil
}
