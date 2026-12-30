// Package sample holds one made-up batch, used by the demo and the tests.
// Everyone in it is invented. The Medicare numbers start with 0 and the NPIs
// with 9, which no real ones do.
package sample

import (
	"bytes"
	_ "embed"

	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
)

//go:embed batch.json
var raw []byte

// Batch is a fresh copy each time.
func Batch() *engine.Batch {
	b, err := engine.ReadBatch(bytes.NewReader(raw))
	if err != nil {
		panic(err)
	}
	return b
}

// JSON is the batch as it sits on disk.
func JSON() []byte { return raw }

// Members is who the pretend payers cover. Two of them differ from the trip
// records on purpose, so the demo has something to correct and something to stop.
func Members() []pretend.Member {
	out := []pretend.Member{}
	for _, t := range Batch().Trips {
		for _, p := range t.Payers {
			m := pretend.Member{PayerID: p.OfficeAllyID, MemberID: p.MemberID, LastName: t.Patient.LastName, FirstName: t.Patient.FirstName, BirthDate: string(t.Patient.BirthDate), Sex: t.Patient.Sex}
			switch t.TripID {
			case "2002":
				m.LastName = "Broussard-Hale" // the payer has the married name
			case "2003":
				m.BirthDate = "1951-01-22"
			}
			out = append(out, m)
		}
	}
	return out
}

// WithEligibility is the batch after the payer's own answer for trip 2002 came in.
func WithEligibility() *engine.Batch {
	b := Batch()
	for i := range b.Trips {
		if b.Trips[i].TripID == "2002" {
			p := &b.Trips[i].Payers[0]
			p.Eligibility = &engine.Eligibility{CheckedDate: "2026-12-29", MemberID: p.MemberID, LastName: "Broussard-Hale", FirstName: b.Trips[i].Patient.FirstName, BirthDate: b.Trips[i].Patient.BirthDate, Sex: b.Trips[i].Patient.Sex}
		}
	}
	return b
}
