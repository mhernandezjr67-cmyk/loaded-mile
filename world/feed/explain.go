package main

import (
	"encoding/json"
	"fmt"
	"io"

	"loadedmile/world"
)

// explain runs one agency's year and prints all that happened to one trip: the
// hidden answer, what each payer did, and what the software made of it.
func explain(out io.Writer, w *world.World, trip, dir, until string, every, pay int) error {
	t := w.Trip(trip)
	if t == nil {
		return fmt.Errorf("there is no trip %s in this world", trip)
	}
	o, err := newOffice(w, t.Agency.AgencyID, dir, func(string, string, string) {})
	if err != nil {
		return err
	}
	defer o.close()
	if err := o.year(until, every, pay); err != nil {
		return err
	}
	f, last := o.byID[trip], o.last
	show := func(what string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(out, "%-18s %s\n", what, b)
	}
	show("answer key", t.Key)
	show("office", map[string]any{"state": f.state, "last_hold": f.why, "claim_id": f.claimID, "first_sent": f.firstSent, "person_needed_for": o.touched[trip], "patient_paid_cents": o.patientMoney[trip], "patient_billed_cents": o.billed[trip]})
	for _, p := range w.Payers {
		if state, denial := o.h.Standing(t, p.PayerID); state != "never" {
			show("payer", map[string]any{"payer_id": p.PayerID, "state": state, "denial": denial, "paid_cents": o.h.Got[trip+"|"+p.PayerID]})
		}
	}
	for _, m := range o.stores {
		for id, rec := range m.run.Store.Claims {
			if rec.TripID == trip {
				show("claim "+id, map[string]any{"status": rec.Status, "reason": rec.Reason, "attempts": len(rec.Attempts), "answers": rec.Attempts[len(rec.Attempts)-1].Answers})
			}
		}
	}
	for _, p := range last.State.Postings {
		if p.TripID == trip {
			show("posted", p)
		}
	}
	for _, x := range last.Claims {
		if x.ClaimID == f.claimID {
			show("books", x)
		}
	}
	for _, x := range last.Denials {
		if x.ClaimID == f.claimID {
			show("denial", x)
		}
	}
	for _, x := range last.Approvals {
		if x.ClaimID == f.claimID {
			show("waits for approval", x)
		}
	}
	for _, x := range last.State.Actions {
		if x.ClaimID == f.claimID {
			show("done", x)
		}
	}
	for _, x := range last.Missing {
		if x.ClaimID == f.claimID || x.ClaimID == "" {
			show("not here yet", x)
		}
	}
	for _, x := range last.Exceptions {
		if x.ClaimID == f.claimID {
			show("exception", x)
		}
	}
	return nil
}
