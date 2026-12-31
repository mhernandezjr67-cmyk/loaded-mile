// Package fake fills an empty database with made-up agencies and patients, so that the
// screen has something on it. Every name, place and number is invented.
package fake

import (
	"context"
	"errors"
	"fmt"

	"loadedmile/privacy/book"
	"loadedmile/privacy/law"
	"loadedmile/privacy/store"
)

// Demo adds two agencies with requests in every state, a breach, and old papers.
func Demo(ctx context.Context, s *store.Store) error {
	have, err := s.Agencies(ctx)
	if err != nil {
		return err
	}
	if len(have) > 0 {
		return errors.New("this database has agencies already. Use an empty one")
	}
	const by = "R. Example (made up)"
	bay := book.Agency{AgencyID: "BAY", Name: "Bayline EMS (made up)", Address: "100 Example Road, Sampleton, TX 75000", State: "TX", Zone: "America/Chicago", Contact: "Privacy office, 555-010-0142", TellDays: 10, WeTell: true,
		Keeping: book.Keeping{Years: 10, Age: 21, Lawyer: "L. Example, lawyer (made up)", StateLaw: "Made up for the demo. A real lawyer has to say."}}
	cdr := book.Agency{AgencyID: "AGY-CEDAR", Name: "Cedar Fork EMS (made up)", Address: "7 Sample Lane, Exampleville, OK 73000", State: "OK", Zone: "America/Chicago"}
	for _, a := range []book.Agency{bay, cdr} {
		if err := s.SaveAgency(ctx, by, a); err != nil {
			return err
		}
	}
	today := s.Today(bay)
	first, last := []string{"Pat", "Lee", "Kim", "Sam", "Jo", "Ray", "Dana", "Alex"}, []string{"Madeup", "Sample", "Invented", "Example", "Pretend", "Testwood"}
	who := func(i int) book.Patient {
		return book.Patient{Name: first[i%len(first)] + " " + last[i/len(first)%len(last)], DOB: law.Add("1938-02-11", i*487)}
	}
	trips := []book.Trip{}
	for i := range 240 {
		day := law.Add(today, -4600+i*19)
		trips = append(trips, book.Trip{TripID: fmt.Sprintf("BAY-%s-%03d", day[2:4], i+1), Patient: who(i % 48), Service: day, Medicare: i%3 > 0, Closed: i < 230, Money: law.Add(day, 60)})
	}
	if err := s.SaveTrips(ctx, "BAY", trips); err != nil {
		return err
	}
	send := func(n int, on, to, address, what, why, basis string) error {
		_, err := s.AddSent(ctx, &book.Sent{AgencyID: "BAY", TripID: trips[n].TripID, On: on, To: to, Address: address, What: what, Why: why, Basis: basis, By: by, Source: "typed"})
		return err
	}
	ago := func(n int) string { return law.Add(today, -n) }
	for _, err := range []error{
		send(192, ago(300), "County health office (made up)", "1 Sample Square", "Run report", "Report of a contagious illness", "public_health"),
		send(192, ago(280), "District court (made up)", "2 Sample Square", "Run report and times", "Subpoena 12-345", "court"),
		send(192, ago(250), "Gulf Plan (made up)", "", "Run report", "Appeal of a claim", "care_pay_run"),
		send(192, ago(30), "555-010-0199, a fax number typed wrongly", "", "Face sheet", "Meant for the hospital", "mistake"),
	} {
		if err != nil {
			return err
		}
	}
	add := func(r book.Request, events ...book.Event) error {
		r.AgencyID = "BAY"
		if r.AskedBy == "" {
			r.AskedBy = "patient"
		}
		if err := s.AddRequest(ctx, by, &r); err != nil {
			return fmt.Errorf("%s: %w", r.Kind, err)
		}
		for _, e := range events {
			e.By = by
			if _, err := s.Happened(ctx, "BAY", r.RequestID, e); err != nil {
				return fmt.Errorf("%s, %s: %w", r.Kind, e.Type, err)
			}
		}
		return nil
	}
	id := func(n int) book.Event {
		return book.Event{Type: "who", On: ago(n), Text: "Called the number on file and asked for the birth date"}
	}
	for _, err := range []error{
		add(book.Request{Kind: "copy", Patient: who(0), ReceivedOn: ago(18), Written: true, Electronic: true, What: "My whole record, by email"}, id(17)),
		add(book.Request{Kind: "copy", Patient: who(1), ReceivedOn: ago(34), Written: false, Electronic: true, What: "The report from my last ride", AskedBy: "representative", AskerName: "Terry Sample"}),
		add(book.Request{Kind: "send", Patient: who(2), ReceivedOn: ago(6), Written: true, Electronic: true, Signed: true, What: "The run report", To: "A. Example, lawyer (made up)", Address: "9 Sample Street"}),
		add(book.Request{Kind: "correct", Patient: who(3), ReceivedOn: ago(50), Written: true, What: "It says I could walk. I could not."}, id(49)),
		add(book.Request{Kind: "correct", Patient: who(4), ReceivedOn: ago(120), Written: true, What: "I did not refuse oxygen."}, id(119), book.Event{Type: "refused", On: ago(100), Ground: "right", Text: "Two crew members wrote it down at the time."}, book.Event{Type: "disagrees", On: ago(90), Text: "I asked for it twice."}),
		add(book.Request{Kind: "list", Patient: who(0), ReceivedOn: ago(3), Written: true, What: "Who has my record?"}),
		add(book.Request{Kind: "limit", Patient: who(5), ReceivedOn: ago(9), Written: true, What: "I paid it myself. Do not tell my plan.", Plan: "Gulf Plan (made up)", PaidAll: true, TripIDs: []string{trips[197].TripID}}),
		add(book.Request{Kind: "reach", Patient: who(6), ReceivedOn: ago(40), Written: true, What: "Do not write to my home.", Address: "PO Box 12, Sampleton, TX 75000"}, id(39), book.Event{Type: "granted", On: ago(38)}),
		add(book.Request{Kind: "copy", Patient: who(7), ReceivedOn: ago(70), Written: true, Electronic: true, What: "All of it"}, id(69), book.Event{Type: "refused", On: ago(60), Ground: "danger", Judge: "Dr. A. One (made up)", Text: "One page could lead to harm."}, book.Event{Type: "ask_review", On: ago(4)}),
	} {
		if err != nil {
			return err
		}
	}
	if err := s.AddHold(ctx, &book.Hold{AgencyID: "BAY", TripIDs: []string{trips[2].TripID, trips[3].TripID}, Why: "Lawsuit Example against Bayline (made up)", By: by}); err != nil {
		return err
	}
	b := &book.Breach{Title: "Letters in the wrong envelopes", What: "A machine put 14 bills in the wrong envelopes. Each person got someone else's bill.", HappenedOn: ago(16), FoundOn: ago(12), Doing: "The machine was repaired, and every tenth envelope is now opened and checked."}
	for i := range 14 {
		p := book.Person{AgencyID: "BAY", Patient: who(i + 8), State: "TX", Address: fmt.Sprintf("%d Example Road, Sampleton, TX 75000", 200+i), TripIDs: []string{trips[200+i].TripID}, What: []string{"name", "address", "day of the ride", "amount owed"}}
		if i > 11 {
			p.State, p.Address = "", ""
		}
		b.People = append(b.People, p)
	}
	return s.AddBreach(ctx, by, b)
}
