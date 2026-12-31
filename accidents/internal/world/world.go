// Package world is a made-up town with accidents whose right ending is written down before
// the program sees them. It shares no rule with the program: every story says by itself
// which bills must go out, in which order, who pays, and whether a lien is filed. The
// town reacts to what the program says, as insurers, patients, lawyers and a county clerk would.
package world

import (
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/accidents/internal/desk"
	"loadedmile/accidents/internal/pays"
)

// Plan is how big the town is.
type Plan struct {
	Seed     uint64
	Agencies int
	Months   int
	Trips    int    // accidents a month at each agency
	First    string // YYYY-MM
}

// Reply is what a payer does with a bill.
type Reply struct {
	After   int // days
	Status  string
	Reason  string
	Percent int64 // of what is open; the rest stays open
	Cents   int64 // instead of Percent, at most this much
	Off     int64 // percent of what is then left that a contract takes away
	// OffLater is how many days the books take to let go of the rest. Until then it looks open.
	OffLater int
}

// Truth is one trip and everything about it that the program has to find out.
type Truth struct {
	Story, Agency, Case string // Case is one accident of one patient
	Arrives             string
	Trip                desk.Trip
	Wrong               *desk.Trip     // what came first, under the wrong patient
	Say                 map[string]any // what the patient answers, by question
	Stage               int            // the letter that is answered; 0 is never
	Pay                 map[string]Reply
	Path                []string // the bills that must go out, in order
	Lien                bool     // a lien is filed for this accident
	Poor                bool     // has Medicaid beside something else: no bill to the patient, and the plan's leftover stays open for Medicaid
	End                 string   // where it stands when everything is over
	Choice              string
	OfferAt             int   // days after the claim; the other side pays only a part
	OfferPercent        int64 // of what is owed
	SettledAt           int   // days after the trip, the patient is paid and we are not
	Quiet               bool  // nobody may ever write to this patient
	Tell                bool  // Texas Medicaid has to hear about the other insurance
	Draft               bool  // a lien may be drafted, and nobody signs it
}

// World is the whole town.
type World struct {
	Plan     Plan
	Agencies []desk.Agency
	Truths   []*Truth
	First    string // the first day
	LastDay  string // the last day anything can still happen
}

func add(d string, n int) string {
	t, _ := time.Parse(time.DateOnly, d)
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

var names = []string{"Ada Sample", "Ben Sample", "Cora Sample", "Dev Sample", "Elena Sample", "Finn Sample", "Gia Sample", "Hugo Sample"}
var small = []string{"Smith", "Gregg", "Lubbock", "Webb", "Nueces", "Bell County", "midland"}
var big = []string{"Harris", "El Paso County", "fort bend", "Dallas"}

// Stories is how many different stories there are.
const Stories = 36

// New builds a town. The same plan always gives the same town.
func New(p Plan) *World {
	if p.First == "" {
		p.First = "2026-01"
	}
	r := rand.New(rand.NewPCG(p.Seed, 7))
	w := &World{Plan: p, First: p.First + "-01"}
	for i := range p.Agencies {
		id := fmt.Sprintf("AG%02d", i+1)
		w.Agencies = append(w.Agencies, desk.Agency{ID: id, Name: fmt.Sprintf("Made-up EMS %d", i+1), Timezone: "America/Chicago", Address: fmt.Sprintf("%d Station Road, Tyler, TX 75701", 100+i), Phone: "903-555-0100", LienOnForm: i%3 == 2})
	}
	start, _ := time.Parse(time.DateOnly, w.First)
	days := int(start.AddDate(0, p.Months, 0).Sub(start).Hours() / 24)
	n := 0
	for _, a := range w.Agencies {
		order := []int{}
		for len(order) < p.Trips*p.Months {
			order = append(order, r.Perm(Stories)...)
		}
		for i := range p.Trips * p.Months {
			n++
			w.story(r, a.ID, n, order[i], add(w.First, r.IntN(days)))
		}
	}
	w.LastDay = add(w.First, days+560)
	return w
}

func (w *World) story(r *rand.Rand, agency string, n, k int, day string) {
	id, patient := fmt.Sprintf("T%05d", n), fmt.Sprintf("P%05d", n)
	charge := int64(90000 + r.IntN(250000))
	x := &Truth{Agency: agency, Case: patient, Arrives: add(day, 1+r.IntN(5)), Stage: 1 + r.IntN(3), Say: map[string]any{}, Pay: map[string]Reply{}, End: "done",
		Trip: desk.Trip{TripID: id, PatientID: patient, Patient: names[r.IntN(len(names))], Address: fmt.Sprintf("%d Elm Street, Tyler, TX 75701", 1+n), BirthDate: fmt.Sprintf("19%02d-05-05", 40+r.IntN(50)), SignedForm: r.IntN(2) == 0,
			Bill: pays.Trip{ServiceDate: day, ServiceTime: fmt.Sprintf("%02d:15", r.IntN(24)), State: "TX", County: small[r.IntN(len(small))], ChargeCents: charge, OpenCents: charge, Health: pays.Health{Kind: "none"}}}}
	t, b, a := &x.Trip, &x.Trip.Bill, &x.Trip.Accident
	crash := func() {
		t.Clues = pays.Clues{Codes: [][]string{{"S13.4XXA", "V43.52XA", "Y99.8"}, {"S82.201A", "V23.49XA", "Y99.8"}, {"S06.0X1A", "V03.10XA", "Y99.8"}}[r.IntN(3)], Call: "traffic_accident"}
	}
	fall := func() { t.Clues = pays.Clues{Codes: []string{"S72.001A", "W18.30XA"}, Call: "fall"} }
	health := func(kind string) {
		b.Health = pays.Health{Kind: kind, Name: "Own " + kind, Assigned: kind == "commercial"}
		if kind == "commercial" {
			b.Health.FilingDays = 180
		}
	}
	// Half of what is known is in the chart, and the patient tells the rest.
	know := func(field string, v any) {
		if r.IntN(2) == 0 {
			x.Say[field] = v
			return
		}
		switch field {
		case "auto":
			a.Auto = v.(pays.Cover)
		case "liable":
			a.Liable = v.(pays.Cover)
		case "comp":
			a.Comp = v.(pays.Cover)
		case "fault":
			a.Fault = v.(string)
		case "at_work":
			a.AtWork = v.(string)
		case "place":
			a.Place = v.(string)
		}
	}
	own := pays.Cover{Has: "yes", Name: "Own Auto Insurance", Claim: "OA-" + id, Address: "PO Box 1, Dallas, TX"}
	none := pays.Cover{Has: "no"}
	other := pays.Cover{Has: "yes", Name: "Other Side Mutual", Claim: "OS-" + id, Address: "PO Box 9, Austin, TX"}
	full := func(after int) Reply { return Reply{After: after, Status: "paid", Percent: 100} }
	share := Reply{After: 25, Status: "paid", Percent: 60, Off: 50} // the plan pays, takes its discount, and leaves the patient a share
	x.Pay["patient"] = full(20)
	otherSide := func() { know("fault", "other"); know("liable", other); a.OtherName = "Dana Driver" }
	x.Story = []string{"an illness", "at work, and the chart says so", "at work, and the patient says so", "not at work after all", "injury protection pays all of it", "injury protection pays a part", "a lawyer, and less than owed", "Medicare after 120 days", "Medicare never, the claim is kept",
		"the other side pays Medicare's patient in time", "Medicaid, nobody agreed to pay", "Medicaid, the other side agreed", "Medicaid, the other side agreed and stays silent", "a health plan", "nobody at fault, nobody insured", "nobody ever answers, Medicare", "hurt on purpose", "nobody else's business",
		"a county without liens", "two rides, one limit", "a later ride for the same injury", "the other side refuses", "the patient was paid and we were not", "the car's insurer never answers", "filed under the wrong patient", "an employer without insurance", "a slow settlement", "fell at home, Medicare",
		"nobody ever answers, no insurance", "Medicare refuses, the other side pays", "comp stays silent, Medicare", "the other side refuses Medicare's patient", "a ride days after the crash", "the patient explains bit by bit", "Medicare and Medicaid after 120 days", "a plan and Medicaid"}[k]
	switch k {
	case 0:
		t.Clues = pays.Clues{Codes: []string{"I21.3", "R07.9"}, Call: "sick_person"}
		health("medicare")
		x.End, x.Path = "none", nil
	case 1:
		t.Clues = pays.Clues{Codes: []string{"S61.411A", "W31.1XXA", "Y99.0"}, Call: "industrial_accident"}
		a.Comp = pays.Cover{Has: "yes", Name: "Comp Carrier", Claim: "WC-" + id}
		health([]string{"none", "medicare", "commercial"}[r.IntN(3)])
		x.Pay["workers_comp"] = Reply{After: 30, Status: "paid", Percent: 45, OffLater: 21}
		x.Path = []string{"workers_comp"}
	case 2:
		fall()
		x.Say["at_work"], x.Say["place"], x.Say["fault"] = "yes", "work", "nobody"
		x.Say["comp"] = pays.Cover{Has: "yes", Name: "Comp Carrier", Claim: "WC-" + id}
		health([]string{"none", "medicaid"}[r.IntN(2)])
		x.Pay["workers_comp"] = Reply{After: 40, Status: "paid", Percent: 45, OffLater: 21}
		x.Path = []string{"workers_comp"}
	case 3:
		fall()
		a.AtWork, a.Comp, a.Fault, a.Place = "yes", pays.Cover{Has: "yes", Name: "Comp Carrier"}, "nobody", "business"
		health("commercial")
		x.Pay["workers_comp"] = Reply{After: 30, Status: "denied", Reason: "not_work"}
		x.Pay["health"] = share
		x.Path = []string{"workers_comp", "health", "patient"}
	case 4:
		crash()
		b.ChargeCents, b.OpenCents = 200000, 200000
		know("auto", own)
		know("fault", []string{"other", "nobody", "self"}[r.IntN(3)])
		health([]string{"none", "medicare", "medicaid", "commercial"}[r.IntN(4)])
		a.Auto, x.Say["auto"] = own, own // a health plan would not wait for the answer
		x.Pay["auto_no_fault"] = full(20)
		x.Path, x.Draft = []string{"auto_no_fault"}, true
	case 5:
		crash()
		b.ChargeCents = 260000 + int64(r.IntN(200000))
		b.OpenCents = b.ChargeCents
		know("auto", own)
		otherSide()
		x.Pay["auto_no_fault"] = Reply{After: 25, Status: "paid", Cents: 150000}
		x.Pay["liability"] = full(130)
		x.Path, x.Lien = []string{"auto_no_fault", "liability"}, true
	case 6:
		crash()
		know("auto", none)
		otherSide()
		a.Attorney = pays.Cover{Has: "yes", Name: "L. Stone, Attorney", Address: "9 Court Square, Tyler, TX"}
		x.OfferAt, x.OfferPercent = 60+r.IntN(60), 30+r.Int64N(60)
		x.Path, x.Lien = []string{"liability"}, true
	case 7:
		crash()
		know("auto", none)
		otherSide()
		health("medicare")
		x.Choice = "medicare"
		x.Pay["health"] = share
		x.Path, x.Lien = []string{"liability", "health", "patient"}, true
	case 8:
		crash()
		know("auto", none)
		otherSide()
		health("medicare")
		x.Choice = "keep_claim"
		x.Pay["liability"] = full(280)
		x.Path, x.Lien = []string{"liability"}, true
	case 9:
		crash()
		know("auto", none)
		otherSide()
		health("medicare")
		x.Stage = 1
		x.Pay["liability"] = full(50)
		x.Path, x.Lien = []string{"liability"}, true
	case 10:
		crash()
		a.Auto, a.Fault, a.Liable = none, "other", other
		health("medicaid")
		x.Pay["health"] = Reply{After: 20, Status: "paid", Percent: 40, Off: 100}
		x.Path, x.Tell = []string{"health"}, true
	case 11:
		crash()
		other.Accepted = true
		a.Auto, a.Fault, a.Liable = none, "other", other
		health("medicaid")
		x.Pay["liability"] = full(60)
		x.Path, x.Lien, x.Tell = []string{"liability"}, true, true
	case 12:
		crash()
		other.Accepted = true
		a.Auto, a.Fault, a.Liable = none, "other", other
		health("medicaid")
		x.Pay["health"] = Reply{After: 20, Status: "paid", Percent: 40, Off: 100}
		x.Path, x.Lien, x.Tell = []string{"liability", "health"}, true, true
	case 13:
		crash()
		if r.IntN(2) == 0 {
			a.Fault = "other"
		}
		health([]string{"commercial", "medicare_advantage", "federal"}[r.IntN(3)])
		x.Pay["health"] = share
		x.Path = []string{"health", "patient"}
	case 14:
		fall()
		x.Say["at_work"], x.Say["place"], x.Say["fault"] = "no", "own_home", "nobody"
		x.Path = []string{"patient"}
	case 15:
		fall()
		x.Stage = 0
		health("medicare")
		x.Pay["health"] = share
		x.Path = []string{"health", "patient"}
	case 16:
		t.Clues = pays.Clues{Codes: []string{"S01.01XA", "Y04.0XXA", "Y99.8"}, Call: "assault"}
		know("fault", "other")
		know("place", "street")
		x.Path = []string{"patient"}
	case 17:
		t.Clues = pays.Clues{Codes: []string{[]string{"T39.1X2A", "T14.91XA"}[r.IntN(2)]}, Call: "injury"}
		x.End, x.Quiet = "none", true
	case 18:
		crash()
		b.County = big[r.IntN(len(big))]
		know("auto", none)
		otherSide()
		x.Pay["liability"] = full(100)
		x.Path = []string{"liability"}
	case 19, 20:
		crash()
		a.Auto, a.Fault, a.Liable = none, "other", other
		x.Pay["liability"] = full(150)
		x.Path, x.Lien = []string{"liability"}, true
		y := *x
		y.Trip.TripID, y.Say, y.Pay = id+"-2", map[string]any{}, x.Pay
		if k == 20 {
			y.Trip.Bill.ServiceDate = add(day, 9+r.IntN(20))
			y.Trip.Clues = pays.Clues{Codes: []string{"S13.4XXD", "V43.52XD"}, Call: "transfer"}
			y.Trip.Accident = pays.Accident{}
			y.Say["date"], y.Stage = day, 1+r.IntN(3)
			y.Arrives = add(y.Trip.Bill.ServiceDate, 1)
			if r.IntN(3) == 0 { // the first ride's paper comes later than the second's
				x.Arrives = add(y.Arrives, 1+r.IntN(3))
			}
		}
		w.Truths = append(w.Truths, &y)
	case 21:
		crash()
		know("auto", none)
		otherSide()
		x.Pay["liability"] = Reply{After: 60, Status: "denied", Reason: "other"}
		x.Pay["patient"] = full(40)
		x.Path, x.Lien = []string{"liability", "patient"}, true
	case 22:
		crash()
		know("auto", none)
		a.Fault, a.Liable = "other", other
		if x.Say["auto"] != nil {
			x.Stage = 1
		}
		x.SettledAt = 120
		x.Path, x.Lien, x.End = []string{"liability"}, true, "person"
	case 23:
		crash()
		know("auto", own)
		know("fault", "nobody")
		x.Path = []string{"auto_no_fault", "patient"}
	case 24:
		crash()
		a.Auto, a.Fault, a.Liable = none, "other", other
		x.Pay["liability"] = full(90)
		x.Path, x.Lien = []string{"liability"}, true
		wrong := x.Trip
		wrong.PatientID = patient + "X"
		x.Wrong = &wrong
	case 25:
		fall()
		a.Kind, a.AtWork, a.Place, a.Fault, a.OtherName = "fall", "yes", "work", "other", "Made-up Roofing"
		x.Say["comp"], x.Say["liable"] = none, pays.Cover{Has: "yes", Name: "Made-up Roofing", Address: "3 Mill Road, Tyler, TX"}
		x.Stage = 1
		x.Pay["liability"] = full(100)
		x.Path, x.Lien = []string{"liability"}, true
	case 26:
		crash()
		a.Auto, a.Fault, a.Liable = none, "other", other
		x.Pay["liability"] = full(400)
		x.Pay["patient"] = Reply{} // waits for the settlement too
		x.Path, x.Lien = []string{"liability", "patient"}, true
	case 27:
		fall()
		know("at_work", "no")
		know("place", "own_home")
		know("fault", "self")
		health("medicare")
		x.Pay["health"] = share
		x.Path = []string{"health", "patient"}
	case 28:
		t.Clues = pays.Clues{Codes: []string{"S72.001A"}, Call: "injury"}
		x.Stage, x.End = 0, "none"
	case 29:
		crash()
		a.Auto, a.Fault, a.Liable = none, "other", other
		health("medicare")
		x.Choice = "medicare"
		x.Pay["health"] = Reply{After: 20, Status: "denied", Reason: "other"}
		x.Pay["liability2"] = full(60) // asked a second time, after Medicare
		x.Path, x.Lien = []string{"liability", "health", "liability"}, true
	case 30:
		fall()
		a.AtWork, a.Comp, a.Fault, a.Place = "yes", pays.Cover{Has: "yes", Name: "Comp Carrier"}, "nobody", "work"
		health("medicare")
		x.Pay["health"] = Reply{After: 20, Status: "paid", Percent: 60, Off: 100}
		x.Path = []string{"workers_comp", "health"}
	case 31:
		crash()
		know("auto", none)
		a.Fault, a.Liable = "other", other
		if x.Say["auto"] != nil {
			x.Stage = 1
		}
		health("medicare")
		x.Pay["liability"] = Reply{After: 40, Status: "denied", Reason: "no_coverage"}
		x.Pay["health"] = share
		x.Path, x.Lien = []string{"liability", "health", "patient"}, true
	}
	if k == 32 { // too late for a lien, and still the other side's bill
		crash()
		a.Auto, a.Fault, a.Liable, a.Date = none, "other", other, add(day, -4-r.IntN(5))
		x.Pay["liability"] = full(80)
		x.Path = []string{"liability"}
	}
	if k == 33 { // each answer raises a question no letter has asked before
		t.Clues = pays.Clues{Codes: []string{"S82.201A"}, Call: "injury"}
		x.Stage = 1
		x.Say = map[string]any{"happened": "yes", "at_work": "no", "kind": "vehicle", "auto": own, "fault": "nobody", "place": "street"}
		x.Pay["auto_no_fault"] = full(20)
		x.Path = []string{"auto_no_fault"}
	}
	if k == 34 { // what Medicare leaves over is Medicaid's, never the patient's
		crash()
		know("auto", none)
		otherSide()
		health("medicare_and_medicaid")
		x.Choice, x.Poor = "medicare", true
		x.Pay["health"] = share
		x.Path, x.Lien = []string{"liability", "health"}, true
	}
	if k == 35 {
		fall()
		know("at_work", "no")
		know("place", "own_home")
		know("fault", "self")
		health([]string{"medicare_advantage", "commercial"}[r.IntN(2)])
		b.Health.Medicaid, x.Poor = true, true
		x.Pay["health"] = share
		x.Path = []string{"health"}
	}
	if t.Clues.Call == "traffic_accident" && r.IntN(4) == 0 && !x.Quiet {
		t.Clues.Codes = nil // the coder has not seen it yet, and the call says enough
		a.AtWork = "no"
	}
	w.Truths = append(w.Truths, x)
}
