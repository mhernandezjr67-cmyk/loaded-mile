// Package fake makes the test mail: made-up agencies, patients and trips, and
// the papers that would arrive about them. Nothing here is real. Phone numbers
// use the 555-01 range, member numbers start with 0, and every page says it is
// a sample.
package fake

import (
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/mailroom/internal/match"
)

type World struct {
	match.Book
	r *rand.Rand
}

const day = "2006-01-02"

var (
	first = []string{"Otis", "Yolanda", "Ernest", "Juanita", "Emmett", "Delphine", "Marisol", "Harlan", "Beatrix", "Clifton", "Rosalind", "Thaddeus", "Imelda", "Leopold", "Winifred", "Desmond", "Corazon", "Alistair", "Philippa", "Octavio", "Geneva", "Lionel", "Magdalena", "Rufus", "Ottilie", "Barnaby", "Consuelo", "Hollis", "Minerva", "Percival"}
	last  = []string{"Jessup", "Ibarra", "Kowalczyk", "Galindo", "Yarbrough", "Nwosu", "Thibodeaux", "Castellano", "Oyelaran", "Fenwick", "Abernathy", "Quintanilla", "Sorensen", "Whitcomb", "Delacroix", "Marchetti", "Pemberton", "Villalobos", "Haverford", "Okonkwo", "Lindqvist", "Broussard", "Zamorano", "Killebrew", "Ravenel", "Stavros", "Dunleavy", "McAllister", "Vandermeer", "Ochoa"}

	Hospitals = []string{"St. Brendan Medical Center", "Lakeshore General Hospital", "Harbor Point Heart Hospital", "Coastal Trauma Center"}
	Homes     = []string{"Willow Bend Nursing & Rehab", "Ridgeline Skilled Nursing", "Magnolia Court Assisted Living"}
	Dialysis  = []string{"Clearwater Dialysis Center", "Pinecrest Kidney Center"}
	Payers    = []string{"Gulfstar Advantage", "Meridian Health Plan", "Pelican Mutual Auto", "Saltgrass Community Health", "Tidewater Benefit Trust"}
	Doctors   = []string{"Anneliese Corrigan, MD", "Tobias Renfrew, DO", "Priyanka Deshmukh, MD", "Marcus Ellingboe, MD", "Lucinda Farrow, NP", "Gideon Achterberg, MD"}

	recordKinds = []string{"patient_care_report", "dispatch_record", "physician_certification", "signature_form", "itemized_bill", "claim_form", "mileage_log", "crew_certifications", "ecg_strips", "hospital_face_sheet"}
)

func pick[T any](r *rand.Rand, s []T) T { return s[r.IntN(len(s))] }

func digits(r *rand.Rand, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('0' + r.IntN(10))
	}
	if b[0] == '0' {
		b[0] = '4'
	}
	return string(b)
}

func member(r *rand.Rand, payer string) string {
	const letters = "ACDEFGHJKMNPQRTUVWXY"
	l := func() string { return string(letters[r.IntN(len(letters))]) }
	switch payer {
	case "Gulfstar Advantage":
		return "0" + l() + l() + digits(r, 8)
	case "Meridian Health Plan":
		return "0" + digits(r, 9)
	case "Pelican Mutual Auto":
		return "0-" + digits(r, 3) + "-" + digits(r, 5)
	case "Saltgrass Community Health":
		return "0" + digits(r, 8)
	}
	return "0" + l() + digits(r, 7) + "-01"
}

// NewWorld makes the trip list the mailroom matches against, traps included:
// twins, a father and son with one name, same-day round trips and patients
// with many trips.
func NewWorld(seed uint64) *World {
	w := &World{r: rand.New(rand.NewPCG(seed, 77))}
	r := w.r
	w.Agencies = []match.Agency{{AgencyID: "BAY", Name: "Bayline EMS"}, {AgencyID: "CFA", Name: "Cedar Fork Fire & EMS"}, {AgencyID: "NLM", Name: "Northline Medical Transport"}}
	seq := 1041
	add := func(ag string, p match.Patient, payer, mem, on, from, to string, repeat bool) *match.Trip {
		seq += 1 + r.IntN(9)
		t := match.Trip{AgencyID: ag, TripID: fmt.Sprintf("%s-26-%05d", ag, seq), ClaimID: "LM" + digits(r, 8), Patient: p,
			ServiceDate: on, Origin: from, Destination: to, Payer: payer, MemberID: mem, PayerClaimNumber: digits(r, 13),
			AuthNumber: "PA" + digits(r, 7), Repetitive: repeat, ChargeCents: int64(60000 + r.IntN(140000))}
		for _, k := range recordKinds {
			if r.IntN(100) < 82 {
				t.Records = append(t.Records, match.Record{Type: k, File: "charts/" + t.TripID + "/" + k + ".pdf"})
			}
		}
		w.Trips = append(w.Trips, t)
		return &w.Trips[len(w.Trips)-1]
	}
	dob := func() string {
		return time.Date(1932+r.IntN(60), time.Month(1+r.IntN(12)), 1+r.IntN(28), 0, 0, 0, 0, time.UTC).Format(day)
	}
	trip := func() string {
		return time.Date(2026, 9, 1+r.IntN(100), 0, 0, 0, 0, time.UTC).Format(day)
	}
	used := map[string]bool{}
	name := func() string {
		for {
			n := pick(r, last) + ", " + pick(r, first)
			if r.IntN(3) == 0 {
				n += " " + string(rune('A'+r.IntN(20)))
			}
			if key := n[:len(n)-1]; !used[key] {
				used[key] = true
				return n
			}
		}
	}
	for i := 0; i < 78; i++ {
		ag := w.Agencies[i%3].AgencyID
		p := match.Patient{Name: name(), DOB: dob()}
		payer := pick(r, Payers)
		mem := member(r, payer)
		switch {
		case ag == "NLM" && i%2 == 0: // dialysis, many trips
			d := time.Date(2026, 10, 1+r.IntN(20), 0, 0, 0, 0, time.UTC)
			home, unit := pick(r, Homes), pick(r, Dialysis)
			for k := 0; k < 4; k++ {
				add(ag, p, payer, mem, d.AddDate(0, 0, k*2).Format(day), home, unit, true)
			}
		case i%7 == 3: // there and back on one day
			on, home, hosp := trip(), pick(r, Homes), pick(r, Hospitals)
			add(ag, p, payer, mem, on, home, hosp, false)
			add(ag, p, payer, mem, on, hosp, home, false)
		default:
			add(ag, p, payer, mem, trip(), pick(r, append(Homes, "Residence")), pick(r, Hospitals), false)
		}
	}
	// Twins, and a father and son with the same name.
	tw := dob()
	on := trip()
	add("BAY", match.Patient{Name: "Ashcombe, Lorena", DOB: tw}, Payers[0], member(r, Payers[0]), on, "Residence", Hospitals[0], false)
	add("BAY", match.Patient{Name: "Ashcombe, Loretta", DOB: tw}, Payers[0], member(r, Payers[0]), on, "Residence", Hospitals[0], false)
	on = trip()
	add("CFA", match.Patient{Name: "Tremaine, Walter", DOB: "1941-03-08"}, Payers[1], member(r, Payers[1]), on, "Residence", Hospitals[1], false)
	add("CFA", match.Patient{Name: "Tremaine, Walter", DOB: "1968-08-03"}, Payers[1], member(r, Payers[1]), on, "Residence", Hospitals[1], false)
	return w
}
