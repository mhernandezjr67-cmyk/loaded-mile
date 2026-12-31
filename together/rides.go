package main

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/app/world"
	"loadedmile/coverage/auth"
)

// ride is one planned trip a plan has to approve, and where that stands.
type ride struct {
	req    auth.Request
	number string // what the payer gives it
	tries  int
	status string
	since  string // the day it was asked
}

// approval does what a scheduler does before a planned ride: it asks the plan,
// through the coverage part (278). Rides booked in dispatch are asked about by the
// approvals part (approve.go). This is for rides that a crew charted and nobody
// booked: no part sees them before they are driven.
// It returns an error when the question has to wait.
func (f *front) approval(q parts.CoverageQuestion, c parts.Cover) error {
	if f.schedule != nil && f.schedule.has(q.TripID, f.payerID(q.AgencyID, c.OfficeAllyID)) {
		return nil // approvals asked before the ride
	}
	f.mu.Lock()
	x := f.rides[q.TripID]
	f.mu.Unlock()
	if x == nil {
		t := f.trip(q.TripID)
		if t == nil {
			return nil
		}
		x = &ride{number: c.Authorization.Number, tries: 1, req: auth.Request{RequestID: "ride-" + t.TripID, AgencyID: t.Agency, TripID: t.TripID, PayerID: f.payerID(t.Agency, c.OfficeAllyID),
			LastName: c.LastName, FirstName: c.FirstName, BirthDate: c.BirthDate, Sex: c.Sex, MemberID: c.MemberID, Code: "A0428", From: t.Day, To: t.Day, Rides: 1, MilesTenths: int64(t.Miles),
			Diagnoses: []string{t.Dx}, Reason: "Cannot sit up or walk after the hospital stay", Stretcher: true, BedConfined: true, Origin: end(t.From), Destination: end(t.To),
			Certification: auth.Certification{DocumentID: "PCS-" + t.TripID, SignerName: "Lola Oyelaran", SignedOn: t.PCSDay, Certifies: true}}}
	}
	if x.status != "" {
		return nil // asked; pending and unclear ones wait for a person
	}
	return f.askRide(x, q.ServiceDate)
}

func (f *front) askRide(x *ride, today string) error {
	var got auth.Result
	if err := post(f.coverage+"/v1/authorizations", x.req, &got); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	x.status, x.since = got.Status, today
	f.rides[x.req.TripID] = x
	f.Rides[got.Status]++
	return nil
}

// settleRides is the same scheduler, days later: the letter about a pending ride
// has come, or the payer said on the phone whether it ever got the question.
func (f *front) settleRides(p *payers, today string, did map[string]int) (n int, err error) {
	f.mu.Lock()
	list := []*ride{}
	for _, x := range f.rides {
		if x.status == "pending" && today >= later(x.since, 4) || x.status == "unsure" {
			list = append(list, x)
		}
	}
	f.mu.Unlock()
	for _, x := range list {
		d := auth.Decision{RequestID: x.req.RequestID, Decision: "approved", Number: x.number, ValidFrom: x.req.From, ValidTo: x.req.To, Person: "D. Clerk", Date: today, Reason: "The payer's letter"}
		p.mu.Lock()
		got := p.approved[f.trip(x.req.TripID).N]
		p.mu.Unlock()
		if x.status == "unsure" && !got {
			d = auth.Decision{RequestID: x.req.RequestID, Decision: "never_arrived", Person: "D. Clerk", Date: today, Reason: "They have nothing on file"}
		}
		if err := post(f.coverage+"/v1/authorizations/decisions", d, nil); err != nil {
			return n, fmt.Errorf("trip %s: the plan's decision: %w", x.req.TripID, err)
		}
		n++
		did["rides: "+x.status+", then "+strings.ReplaceAll(d.Decision, "_", " ")]++
		x.status = d.Decision
		if d.Decision == "never_arrived" {
			x.tries++
			x.req.RequestID = fmt.Sprintf("ride-%s-%d", x.req.TripID, x.tries)
			if err := f.askRide(x, today); err != nil {
				x.status = "" // asked again with the next question about this trip
				return n, err
			}
		}
	}
	return n, nil
}

func (f *front) trip(id string) *world.Truth {
	for _, t := range f.w.Trips {
		if id != "" && t.TripID == id { // a ride booked for later has no number yet
			return t
		}
	}
	return nil
}

func (f *front) payer(agency, oa string) *parts.Payer {
	for i := range f.w.Set.Agencies {
		a := &f.w.Set.Agencies[i]
		for j := range a.Payers {
			if a.AgencyID == agency && a.Payers[j].OfficeAllyID == oa {
				return &a.Payers[j]
			}
		}
	}
	return nil
}

func (f *front) payerID(agency, oa string) string {
	if p := f.payer(agency, oa); p != nil {
		return p.PayerID
	}
	return ""
}

func end(p parts.Place) auth.Place {
	letter := map[string]string{"hospital": "H", "skilled_nursing": "N", "dialysis_center": "J", "residence": "R"}[p.Kind]
	return auth.Place{Letter: letter, Name: p.Name, Street: p.Address.Street, City: p.Address.City, State: p.Address.State, Zip: p.Address.Zip}
}

// approve is the plan's side: it gives the number its claims computer will look
// for later. One ride in six goes to a nurse first, and the answer comes by letter.
func (p *payers) approve(q string) []string {
	e, term := q[3:4], q[105:106]
	number, day := "", ""
	lines := []string{}
	for _, s := range strings.Split(q, term) {
		f := strings.Split(strings.TrimSpace(s), e)
		switch {
		case f[0] == "NM1" && len(f) > 9 && (f[1] == "IL" || f[1] == "QC"):
			number = f[9]
		case f[0] == "DTP" && len(f) > 3 && day == "":
			day = f[3]
		case f[0] == "SV1" || f[0] == "SV2":
			lines = append(lines, strings.NewReplacer(e, "*", q[104:105], ":").Replace(s))
		}
	}
	for i, t := range p.w.Trips {
		if t.AuthNo == "" || strings.ReplaceAll(t.Day, "-", "") != strings.SplitN(day, "-", 2)[0] {
			continue
		}
		for _, c := range t.Covers {
			if public(c.OA) || !mine(c.OA, number, c) {
				continue
			}
			p.mu.Lock()
			p.approved[t.N] = true
			p.mu.Unlock()
			if i%6 == 0 {
				return []string{"HCR*A4", fmt.Sprintf("REF*NT*CASE%d", t.N)}
			}
			out := []string{"HCR*A1*" + t.AuthNo}
			for n, l := range lines {
				out = append(out, fmt.Sprintf("HL*%d*4*SS*0", 5+n), l)
			}
			return out
		}
	}
	return []string{"HCR*A3**0T"} // not a member of ours
}

func later(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}
