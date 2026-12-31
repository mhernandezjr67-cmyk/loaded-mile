package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"loadedmile/world"
)

// troubleScore is what became of bills that a patient disputes, and of the bills
// of patients who go bankrupt or die.
type troubleScore struct {
	Disputes  int `json:"bills_disputed"`
	Bankrupt  int `json:"patients_who_went_bankrupt"`
	Dismissed int `json:"of_those_whose_case_was_dismissed"`
	Died      int `json:"patients_who_died"`
	Estates   int `json:"of_those_whose_estate_pays"`
	Forgiven  int `json:"bills_written_off_for_that"`
	Resumed   int `json:"bills_that_went_on_afterwards"`
	Bills     int `json:"other_bills_of_the_same_people"`
}

// news is a bankruptcy or a death: it is about the person, and so about all of
// their bills, also those that are not written yet.
type news struct {
	kind, on string
	pays     bool // the case will be dismissed, or there is an estate
	done     string
}

// upset is the evening on which patients say on the website that a bill is
// wrong, that they went bankrupt, or, for the family, that the patient died.
func (j *joined) upset(ctx context.Context) error {
	for _, t := range j.trips {
		x, code := j.trouble[t.TripID], j.codes[t.TripID]
		if x == nil || code[0] == "" || j.day < world.AddDays(j.letterOn[t.TripID], x.Days) {
			continue
		}
		delete(j.trouble, t.TripID)
		s := j.r.Trouble
		var path string
		var form url.Values
		if x.Kind == "dispute" {
			if j.person[t.Patient] != nil {
				continue // the bill waits already
			}
			path, form = "/bill/dispute", url.Values{"reason": {x.Reason}, "more": {"Please look at this again."}}
		} else {
			later := false // people who still ride do not die, and a day is a day for all their trips
			n := &news{kind: x.Kind, on: j.day}
			for _, o := range j.trips {
				if o.Patient == t.Patient {
					later = later || x.Kind == "death" && o.Date > j.day
					n.pays = n.pays || o.Key.PatientPays > j.paid[o.TripID]
				}
			}
			if j.person[t.Patient] != nil {
				continue
			}
			if later {
				if err := j.payNow(ctx, t); err != nil {
					return err
				}
				continue
			}
			for _, o := range j.trips {
				if o.Patient == t.Patient {
					delete(j.plans, o.TripID)
				}
			}
			j.person[t.Patient] = n
			path, form = "/bill/tell", url.Values{"what": {x.Kind}, "date": {j.day}, "more": {"Case 26-00000, made up"}}
		}
		at, _, err := j.visit(ctx, code[0], code[1])
		if err != nil {
			return fmt.Errorf("trip %s: %w", t.TripID, err)
		}
		where, err := at(path, form)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(where, "/bill?done=") {
			delete(j.person, t.Patient)
			if err := j.payNow(ctx, t); err != nil {
				return err
			}
			if !strings.Contains(where, "nothing_owed") { // it was settled meanwhile
				j.odd["the patients' website did not take the news of a "+x.Kind] = t.TripID + " " + where
			}
			continue
		}
		switch n := j.person[t.Patient]; {
		case n == nil:
			s.Disputes, j.disputed[t.TripID] = s.Disputes+1, j.day
		case n.kind == "death":
			if s.Died++; n.pays {
				s.Estates++
			}
		default:
			if s.Bankrupt++; n.pays {
				s.Dismissed++
			}
		}
	}
	return nil
}

// spared says whether a letter that came today may not be paid by the usual
// rules, and notes a letter that should never have been sent.
func (j *joined) spared(t *world.Trip, sent, kind string) bool {
	if x := j.trouble[t.TripID]; x != nil {
		return true // the news is still to come
	}
	if on := j.disputed[t.TripID]; on != "" {
		if sent > on && kind != "answer" {
			j.mark("a bill went out while the patient's dispute was open", t.TripID, "disputed on "+on+", "+kind+" sent on "+sent)
		}
		return true
	}
	n := j.person[t.Patient]
	if n == nil || t.Date > n.on || n.done != "" && n.pays {
		return false
	}
	if sent > n.on && kind != "answer" {
		who := map[string]string{"bankruptcy": "in bankruptcy", "death": "who had died"}[n.kind]
		j.mark("a bill went to a patient "+who, t.TripID, "told on "+n.on+", "+kind+" sent on "+sent)
	}
	return true
}

// sortOut is the office's answer to such news.
func (j *joined) sortOut(k jobItem, t *world.Trip) (string, *reply) {
	s := j.r.Trouble
	if k.Code == "dispute" {
		if j.disputed[t.TripID] == "" {
			return "", nil
		}
		delete(j.disputed, t.TripID)
		s.Resumed++
		j.again = append(j.again, t)
		return "biller", &reply{Action: "answer", Words: "We read the record of the ride and the insurer's answer again. The bill is right."}
	}
	n := j.person[t.Patient]
	if n == nil || n.kind != k.Code {
		j.odd["the program says "+k.Code+", and nobody told it so"] = t.TripID
		return "", nil
	}
	if world.DaysBetween(n.on, j.day) < 30 { // the court and the family need time
		return "", nil
	}
	if first := n.done == ""; first {
		n.done = j.day
	} else {
		s.Bills++
	}
	if !n.pays {
		s.Forgiven++
		return "biller", &reply{Action: "write_off", Words: map[string]string{"death": "There is no estate.", "bankruptcy": "The court discharged the debts."}[n.kind]}
	}
	s.Resumed++
	j.again = append(j.again, t)
	if n.kind == "death" {
		return "biller", &reply{Action: "bill_estate", Words: "The family named the executor.", Fields: map[string]string{"name": "Sample Executor", "street": "1 Example St", "city": t.Patient.Town.City(), "state": "TX", "zip": t.Patient.Town.Zip()}}
	}
	return "biller", &reply{Action: "case_dismissed", Words: "The court closed the case without a discharge."}
}

// payAgain is the evening after the office answered: those who pay do.
func (j *joined) payAgain(ctx context.Context) error {
	list := j.again
	j.again = nil
	for _, t := range list {
		if err := j.payNow(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// payNow pays what the last letter asked for, as far as this patient pays.
func (j *joined) payNow(ctx context.Context, t *world.Trip) error {
	pay, code := min(j.owing[t.TripID], t.Key.PatientPays-j.paid[t.TripID]), j.codes[t.TripID]
	if pay <= 0 {
		return nil
	}
	var no *notTaken
	if err := j.card(ctx, "again-"+t.TripID+"-"+j.day, code[0], code[1], pay); errors.As(err, &no) {
		return nil // the balance changed; the next letter says by how much
	} else if err != nil {
		return fmt.Errorf("trip %s: %w", t.TripID, err)
	}
	j.paid[t.TripID] += pay
	j.books.cards[t.Agency.AgencyID+"|"+j.day[:7]] += pay
	return nil
}
