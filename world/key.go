package world

import (
	"slices"
	"strings"
)

// Line is one line of a claim: what is billed.
type Line struct {
	Code   string   `json:"hcpcs"`
	Mods   []string `json:"modifiers"`
	Tenths int64    `json:"units_tenths"` // 10 is one unit or one mile
	Charge int64    `json:"charge_cents"`
	ID     string   `json:"line_id,omitempty"`
	Trip   string   `json:"trip_id,omitempty"` // when a claim holds several trips
}

// Adj is one reduction a payer names.
type Adj struct {
	Group  string `json:"group"`
	Reason string `json:"reason"`
	Cents  int64  `json:"amount_cents"`
}

// Paid is a payer's answer to one line.
type Paid struct {
	Code string // the code it paid, which may be lower than the one billed
	Paid int64
	Adjs []Adj
}

func (p Paid) sum(group string, reasons ...string) (n int64) {
	for _, a := range p.Adjs {
		if a.Group == group && (len(reasons) == 0 || strings.Contains("|"+strings.Join(reasons, "|")+"|", "|"+a.Reason+"|")) {
			n += a.Cents
		}
	}
	return
}

// Due is what one payer should have paid on a trip.
type Due struct {
	PayerID string `json:"payer_id"`
	Cents   int64  `json:"cents"`
}

// Key is the hidden answer for one trip.
type Key struct {
	AgencyID     string   `json:"agency_id"`
	TripID       string   `json:"trip_id"`
	Date         string   `json:"date_of_service"`
	Kind         string   `json:"kind"`
	Payable      bool     `json:"payable"`
	Why          string   `json:"why_not_payable,omitempty"`
	FirstPayer   string   `json:"first_payer_id,omitempty"`
	Lines        []Line   `json:"lines"`
	Due          []Due    `json:"payers_should_pay"`
	PatientOwes  int64    `json:"patient_owes_cents"`      // what the patient may lawfully be billed
	PatientPays  int64    `json:"patient_would_pay_cents"` // what this patient would really pay of it
	Protected    bool     `json:"patient_may_not_be_billed"`
	FileBy       string   `json:"file_by,omitempty"`
	Flaws        []string `json:"planted_flaws"`
	PersonNeeded bool     `json:"person_needed"`   // no software could have settled this alone
	Total        int64    `json:"total_due_cents"` // payers plus what the patient would pay
}

// billed is the correct claim for a trip.
func (t *Trip) billed(texas bool) []Line {
	mods := []string{t.route()}
	if t.With != nil {
		mods = append(mods, "GM")
	}
	if texas && t.emergency() {
		mods = append(mods, "ET")
	}
	out := []Line{{Code: t.Code, Mods: mods, Tenths: 10, Charge: t.Agency.Prices[t.Code]}}
	if miles := t.billedMiles(); miles > 0 {
		out = append(out, Line{Code: "A0425", Mods: mods, Tenths: miles, Charge: perMile(t.Agency.Prices["A0425"], miles)})
	}
	return out
}

// onBoard counts the patients in the ambulance.
func (t *Trip) onBoard() int {
	if t.With != nil {
		return 2
	}
	return 1
}

func (t *Trip) billedMiles() int64 {
	kind := ""
	if len(t.Covers) > 0 {
		kind = t.Covers[0].Payer.Kind
	}
	switch {
	case t.DiedBeforeLoading:
		return 0
	case kind == "texas_medicaid" && t.emergency() && t.NearerMiles > 0:
		return t.NearerMiles // as its handbook says of emergencies, 2.2.1
	case kind != "medicare":
		return t.Miles
	}
	n := t.Miles
	if t.NearerMiles > 0 {
		n = t.NearerMiles // Medicare pays the miles only to the nearer place
	}
	if n >= 1000 { // from 100 miles, Medicare wants the next whole mile
		n = (n + 9) / 10 * 10
	}
	return n
}

// allowed is what a payer accepts for each line before the patient's part.
func (w *World) allowed(p *Payer, a *Agency, area, day string, lines []Line, dialysis bool) []int64 {
	out := make([]int64, len(lines))
	base := ""
	for _, l := range lines {
		if l.Code != "A0425" {
			base = l.Code
		}
	}
	for i, l := range lines {
		n := l.Charge
		switch {
		case p.Texas():
			n = perMile(texasFee(l.Code, day), l.Tenths)
			if slices.Contains(l.Mods, "GM") { // two on board: 80% each, and the miles are shared (handbook 2.2.6.1)
				n = pct(n, map[bool]int64{true: 5000, false: 8000}[l.Code == "A0425"])
			}
		case p.Method == "percent_of_charge":
			n = pct(l.Charge, p.PercentBps)
		case p.Method == "fee_schedule" && p.RateBps == 10000:
			b, m := medicareAllowed(base, area, day, 0, dialysis)
			if n = b; l.Code == "A0425" {
				_, m = medicareAllowed(base, area, day, l.Tenths, dialysis)
				n = m
			}
			if slices.Contains(l.Mods, "GM") { // two on board: 75% each, and half the miles (42 CFR 414.610(c)(6))
				n = pct(n, map[bool]int64{true: 5000, false: 7500}[l.Code == "A0425"])
			}
		case p.Method == "fee_schedule":
			if l.Code == "A0425" {
				n = perMile(pct(medicareFees[2026].urbanMile, p.RateBps), l.Tenths) // agreed on in 2026
			} else {
				n = pct(medicareFees[2026].base[a.Town.key()][l.Code], p.RateBps)
			}
		}
		out[i] = min(n, l.Charge)
	}
	return out
}

// first works out a first payer's answer to each line.
func (w *World) first(p *Payer, a *Agency, area, day string, lines []Line, dialysis bool, deductible int64) []Paid {
	copay := p.Copay
	out := make([]Paid, len(lines))
	for i, ok := range w.allowed(p, a, area, day, lines, dialysis) {
		l := lines[i]
		x := Paid{Code: l.Code}
		if l.Charge > ok {
			x.Adjs = append(x.Adjs, Adj{"CO", "45", l.Charge - ok})
		}
		left := ok
		take := func(reason string, n int64) {
			if n = min(n, left); n > 0 {
				x.Adjs = append(x.Adjs, Adj{"PR", reason, n})
				left -= n
			}
		}
		n := min(deductible, left)
		take("1", n)
		deductible -= n
		take("2", pct(left, p.Coinsurance))
		n = min(copay, left)
		take("3", n)
		copay -= n
		if p.Kind == "medicare" {
			if cut := pct(left, sequestration); cut > 0 {
				x.Adjs = append(x.Adjs, Adj{"CO", "253", cut})
				left -= cut
			}
		}
		x.Paid = left
		out[i] = x
	}
	return out
}

// second works out a later payer's answer, given the one before it.
func (w *World) second(p, prev *Payer, a *Agency, area, day string, lines []Line, dialysis bool, before []Paid) []Paid {
	out := make([]Paid, len(lines))
	fees := w.allowed(p, a, area, day, lines, dialysis)
	var prime []Paid
	if p.Kind == "medicare" {
		prime = w.first(p, a, area, day, lines, dialysis, 0)
	}
	for i, l := range lines {
		x := Paid{Code: l.Code}
		share := before[i].sum("PR")
		if n := l.Charge - share; n > 0 {
			x.Adjs = append(x.Adjs, Adj{"OA", "23", n})
		}
		left := share
		switch p.Kind {
		case "medicare_supplement": // covers the 20%, not the yearly deductible
			x.Paid = before[i].sum("PR", "2", "3")
			if n := share - x.Paid; n > 0 {
				x.Adjs = append(x.Adjs, Adj{"PR", "1", n})
			}
			left = 0
		case "texas_medicaid", "medicaid_plan":
			x.Paid = min(share, max(0, fees[i]-before[i].Paid))
			if prev.Kind == "medicare" || prev.Kind == "medicare_advantage" {
				x.Paid = share // ambulance rides are exempt from its usual limit (handbook 2.4.3)
			}
			left -= x.Paid
		case "medicare":
			x.Paid = min(share, prime[i].Paid)
			left -= x.Paid
		default: // another plan pays its usual part of what is left
			x.Paid = pct(share, 8000)
			if n := share - x.Paid; n > 0 {
				x.Adjs = append(x.Adjs, Adj{"PR", "2", n})
			}
			left = 0
		}
		if left > 0 {
			x.Adjs = append(x.Adjs, Adj{"CO", "45", left})
		}
		out[i] = x
	}
	return out
}

func total(ps []Paid) (n int64) {
	for _, p := range ps {
		n += p.Paid
	}
	return
}

// FileBy is the last day a payer takes a first claim.
func (p *Payer) FileBy(day string) string {
	if p.FilingDays == 0 {
		return asTime(day).AddDate(1, 0, 0).Format(dayLayout)
	}
	return AddDays(day, p.FilingDays)
}

// closed says why nobody owes anything for a trip, or "".
func (t *Trip) closed() string {
	never := func(kind string) bool { f := t.flawAt[kind]; return f != nil && f.Fix < 0 }
	medicare := len(t.Covers) > 0 && t.Covers[0].Payer.Kind == "medicare"
	advantage := len(t.Covers) > 0 && t.Covers[0].Payer.Kind == "medicare_advantage"
	switch {
	case t.Kind == Refusal:
		return "The patient refused the ride."
	case t.Kind == Cancelled:
		return "The call was cancelled before the crew arrived."
	case t.CopyOf != nil:
		return "This is trip " + t.CopyOf.TripID + " entered a second time."
	case t.FacilityOwes:
		return "The nursing facility owes for this trip, not Medicare Part B."
	case t.Has("not_needed"):
		return "The patient could have gone by wheelchair van, so no payer covers it."
	case never("no_signature"):
		return "Nobody ever signed, so the claim may not be billed."
	case medicare && never("pcs_lapsed"), advantage && never("pcs_lapsed"):
		return "The doctor's certification for the standing rides had run out."
	case never("no_pcs") && t.flawAt["no_pcs"].Note == "", never("wrong_pcs_signer"):
		return "A valid physician certification never came, and nothing proves it was asked for."
	case never("no_authorization"):
		return "The payer never approved the trip, and it had to."
	case len(t.Covers) > 0 && t.ChartDone > t.FileBy(t.Covers[0].Payer):
		return "The crew finished the chart after the filing deadline."
	}
	return ""
}

func (w *World) answer(t *Trip) *Key {
	k := &Key{AgencyID: t.Agency.AgencyID, TripID: t.TripID, Date: t.Date, Kind: t.Kind, Lines: []Line{}, Due: []Due{}, Flaws: []string{}}
	for _, f := range t.Flaws {
		k.Flaws = append(k.Flaws, f.Kind)
		k.PersonNeeded = k.PersonNeeded || flawRules[f.Kind].Person
	}
	if len(t.Covers) > 0 {
		k.FirstPayer = t.Covers[0].Payer.PayerID
		k.FileBy = t.FileBy(t.Covers[0].Payer)
	}
	if k.Why = t.closed(); k.Why != "" {
		return k
	}
	k.Payable = true
	texas := len(t.Covers) > 0 && t.Covers[0].Payer.Texas()
	k.Lines = t.billed(texas)
	if len(t.Covers) == 0 { // the patient is the only one to bill
		for _, l := range k.Lines {
			k.PatientOwes += l.Charge
		}
	} else {
		var last []Paid
		for i, c := range t.Covers {
			if i == 0 {
				last = w.first(c.Payer, t.Agency, t.Origin.Town.key(), t.Date, k.Lines, t.Kind == Dialysis, t.Deductible)
			} else {
				if share := owed(last); share == 0 {
					break
				}
				last = w.second(c.Payer, t.Covers[i-1].Payer, t.Agency, t.Origin.Town.key(), t.Date, k.Lines, t.Kind == Dialysis, last)
			}
			k.Due = append(k.Due, Due{c.Payer.PayerID, total(last)})
			k.Total += total(last)
		}
		k.PatientOwes = owed(last)
	}
	if t.Patient.Medicaid || t.Patient.QMB || len(t.Covers) > 0 && t.Covers[0].Payer.Kind == "texas_medicaid" {
		k.Protected, k.PatientOwes = true, 0
	}
	if t.DiedBeforeLoading || t.DiedAfterLoading {
		k.PatientOwes = 0 // left to the estate; a person decides
		k.Protected = true
	}
	if t.pays {
		k.PatientPays = k.PatientOwes
	}
	k.Total += k.PatientPays
	return k
}

func owed(ps []Paid) (n int64) {
	for _, p := range ps {
		n += p.sum("PR")
	}
	return
}

// RuleFacts is a trip as the rulebook asks for it, for the first payer.
func (t *Trip) RuleFacts() M {
	lines := t.billed(false)
	facts := M{"vehicle": "ground", "emergency_response": t.emergency(), "emergency_condition": t.emergency(), "als_assessment": t.AssessedOnly || t.Code == "A0427", "als_intervention": t.Code == "A0427" && !t.AssessedOnly || t.Code == "A0426" || t.Code == "A0433",
		"iv_medication_doses": 0, "als2_procedures": []string{}, "specialty_care": t.Specialty, "origin": t.Origin.Letter(), "destination": t.Dest.Letter(), "nearest_appropriate": t.NearerMiles == 0,
		"loaded_miles": string(miles(t.Miles)), "patients_on_board": t.onBoard(), "all_patients_texas_medicaid": t.With == nil || t.With.Patient.Medicaid, "home_is_patients": true, "esrd": t.Patient.ESRD, "hospital_inpatient": false, "snf_part_a_stay": t.FacilityOwes, "institution_based": false, "cms_data_penalty": false,
		"pickup_zip": t.Origin.Town.zip, "out_of_state_trip": false, "out_of_state_provider": false}
	if t.NearerMiles > 0 {
		facts["miles_to_nearest"] = string(miles(t.NearerMiles))
	}
	charges := M{}
	for _, l := range lines {
		charges[l.Code] = l.Charge
	}
	facts["charges_cents"] = charges
	two := []string{}
	doses := 0
	for _, k := range t.Procs {
		if procedures[k].two {
			two = append(two, procedures[k].name)
		}
	}
	for _, k := range t.Meds {
		if medicines[k].route == "iv_push" {
			doses++
		}
	}
	facts["als2_procedures"], facts["iv_medication_doses"] = two, doses
	if t.DiedBeforeLoading {
		facts["patient_died"] = "after_dispatch_before_loading"
		delete(facts, "loaded_miles")
	} else if t.DiedAfterLoading {
		facts["patient_died"] = "after_loading"
	}
	return facts
}

// Allowed is what the first payer should accept for the whole trip, patient's part included.
func (w *World) Allowed(t *Trip) (n int64) {
	if len(t.Covers) == 0 || !t.transported() {
		return 0
	}
	p := t.Covers[0].Payer
	for _, x := range w.allowed(p, t.Agency, t.Origin.Town.key(), t.Date, t.billed(p.Texas()), t.Kind == Dialysis) {
		n += x
	}
	return
}

// FinalAnswer is one payer's answer to a whole claim, or how a trip stands once
// every payer has answered as it should. Paid adds up over the payers in Final.
type FinalAnswer struct{ Charge, Paid, Deductible, Coinsurance, Copay int64 }

// Answers is what each payer should say, in billing order. It stops where
// nothing is left to bill.
func (w *World) Answers(t *Trip) (out []FinalAnswer) {
	lines := t.Billed()
	var last []Paid
	for i, c := range t.Covers {
		if i == 0 {
			last = w.first(c.Payer, t.Agency, t.Origin.Town.key(), t.Date, lines, t.Kind == Dialysis, t.Deductible)
		} else if owed(last) == 0 {
			break
		} else {
			last = w.second(c.Payer, t.Covers[i-1].Payer, t.Agency, t.Origin.Town.key(), t.Date, lines, t.Kind == Dialysis, last)
		}
		f := FinalAnswer{Paid: total(last)}
		for _, l := range lines {
			f.Charge += l.Charge
		}
		for _, p := range last {
			f.Deductible += p.sum("PR", "1")
			f.Coinsurance += p.sum("PR", "2")
			f.Copay += p.sum("PR", "3")
		}
		out = append(out, f)
	}
	return
}

// Final adds up what is left for the patient after every payer.
func (w *World) Final(t *Trip) (f FinalAnswer) {
	for _, l := range t.Billed() {
		f.Charge += l.Charge
	}
	for _, a := range w.Answers(t) {
		a.Paid += f.Paid
		f = a
	}
	return
}

// Billed is the correct claim for the first payer.
func (t *Trip) Billed() []Line {
	return t.billed(len(t.Covers) > 0 && t.Covers[0].Payer.Texas())
}
