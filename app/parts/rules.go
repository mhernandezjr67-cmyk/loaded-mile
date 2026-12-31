package parts

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"loadedmile/claims/engine"
	"loadedmile/rulebook"
)

// Rules gives a second opinion on a coded claim and the official price: the
// rulebook part. It answers only for Medicare and Texas Medicaid.
type Rules interface {
	Look(a *Agency, t *engine.Trip, c *engine.Claim) (*Opinion, error)
}

// Opinion is what the rulebook says about one claim.
type Opinion struct {
	Status string           `json:"status"` // answered, needs_person, refused or not_covered
	Code   string           `json:"code,omitempty"`
	Miles  string           `json:"miles,omitempty"`
	Rates  map[string]int64 `json:"rates,omitempty"` // price of one unit, by code
	Fees   map[string]Fee   `json:"fees,omitempty"`  // the exact price of each line, by code
	Why    []string         `json:"why,omitempty"`
	Used   []string         `json:"used,omitempty"` // rule versions
}

// Fee is what a payer allows for one line. Miles do not all cost the same: the
// first 17 from a rural place pay more, and a dialysis ride pays less. So the
// whole line is kept, and never worked out again from an average.
type Fee struct {
	Tenths int64 `json:"units_tenths"`
	Cents  int64 `json:"cents"`
}

// Rulebook asks the rulebook part directly.
type Rulebook struct{ Book *rulebook.Book }

// OpenRulebook reads the rulebook with any changes approved in dir.
func OpenRulebook(dir string) (*Rulebook, error) {
	if dir == "" {
		b, err := rulebook.BuiltIn()
		return &Rulebook{b}, err
	}
	s, err := rulebook.Open(dir, nil)
	if err != nil {
		return nil, err
	}
	b, err := s.Book()
	return &Rulebook{b}, err
}

var letters = map[string]string{"diagnostic_site": "D", "custodial_facility": "E", "hospital_dialysis": "G", "hospital": "H", "transfer_point": "I",
	"dialysis_center": "J", "skilled_nursing": "N", "physician_office": "P", "residence": "R", "scene": "S", "physician_stop": "X"}

// PlaceLetter is the Medicare letter for a kind of place.
func PlaceLetter(kind string) string { return letters[kind] }

func yes(b *bool) bool { return b != nil && *b }

// RulebookPayer is the rulebook's name for a payer, or "" when it has no rules for it.
func RulebookPayer(kind string) string {
	switch kind {
	case engine.Medicare, engine.TexasMedicaid:
		return kind
	}
	return ""
}

func (r *Rulebook) Look(a *Agency, t *engine.Trip, c *engine.Claim) (*Opinion, error) {
	if p := a.PayerByOA(c.Payer.OfficeAllyID); p != nil && p.MedicareBps > 0 && (t.Outcome == engine.Transported || t.Outcome == engine.DiedAfterLoading) {
		// The plan has rules of its own. Only the price is Medicare's.
		o, err := r.look(a, t, c, engine.Medicare)
		if err != nil {
			return nil, err
		}
		out := &Opinion{Status: "not_covered", Rates: map[string]int64{}, Fees: map[string]Fee{}, Used: o.Used}
		for code, n := range o.Rates {
			out.Rates[code] = (n*p.MedicareBps + 5000) / 10000
		}
		for code, f := range o.Fees {
			out.Fees[code] = Fee{f.Tenths, (f.Cents*p.MedicareBps + 5000) / 10000}
		}
		return out, nil
	}
	payer := RulebookPayer(c.Payer.Kind)
	if payer == "" || t.Outcome != engine.Transported && t.Outcome != engine.DiedAfterLoading {
		return &Opinion{Status: "not_covered"}, nil
	}
	return r.look(a, t, c, payer)
}

func (r *Rulebook) look(a *Agency, t *engine.Trip, c *engine.Claim, payer string) (*Opinion, error) {
	miles, err := rulebook.ParseMiles(c.Ambulance.Miles.String())
	if err != nil {
		return nil, err
	}
	emergency := yes(t.Call.EmergencyLine) && yes(t.Call.ImmediateResponse)
	als, als2, iv := false, []string{}, 0
	for _, p := range t.Care.Procedures {
		for _, n := range a.Billing.ALSProcedures {
			als = als || n == p.Name
		}
		for _, n := range alsTwo {
			if n == p.Name {
				als2 = append(als2, p.Name)
			}
		}
	}
	for _, m := range t.Care.Medications {
		if m.Route == "iv_push" || m.Route == "iv_infusion" {
			iv += m.Administrations
		}
	}
	charges := map[string]int64{}
	for _, l := range c.Lines {
		charges[l.HCPCS] = l.ChargeCents
	}
	q := rulebook.Request{Question: "claim", Payer: payer, AgencyID: t.AgencyID, TripID: t.TripID, ClaimID: c.ClaimID, TripDate: rulebook.Date(t.DateOfService), Trip: rulebook.Trip{
		Vehicle: "ground", EmergencyResponse: ptr(emergency), EmergencyCondition: ptr(emergency), ALSIntervention: ptr(als), IVMedicationDoses: &iv, ALS2Procedures: &als2,
		ALSAssessment: ptr(t.Care.ALSAssessmentBy != "" && yes(t.Call.ALSAssessmentNeededByCall)), SpecialtyCare: ptr(t.Care.SpecialtyCare != nil),
		Origin: PlaceLetter(t.Origin.Kind), Destination: PlaceLetter(t.Destination.Kind), NearestAppropriate: t.NearestAppropriate, LoadedMiles: &miles, ESRD: t.Patient.ESRD,
		HospitalInpatient: ptr(t.InpatientStay != nil), PatientsOnBoard: t.PatientsOnBoard, PickupZip: t.Origin.Address.Zip, ChargesCents: charges,
		CMSDataPenalty: ptr(false), InstitutionBased: a.Billing.InstitutionBased, Repetitive: t.Call.Repetitive, OutOfStateTrip: ptr(false), OutOfStateProvider: ptr(false), PaperClaim: ptr(false),
		FacilityResident: t.Patient.FacilityResident, UnderPhysicianCare: t.Patient.UnderPhysicianCare, Signature: &rulebook.Signature{Signer: "patient"},
	}}
	home := yes(t.Origin.IsPatientsHome) || yes(t.Destination.IsPatientsHome)
	q.Trip.PatientsHome = &home
	if t.SNFStay != nil {
		q.Trip.SNFPartAStay = t.SNFStay.PartA
	}
	ans := r.Book.Ask(q)
	o := &Opinion{Status: ans.Status, Why: ans.Why, Rates: map[string]int64{}, Fees: map[string]Fee{}}
	if v, ok := ans.Result["hcpcs"].(string); ok {
		o.Code = v
	}
	if v := ans.Result["miles"]; v != nil {
		o.Miles = fmt.Sprint(v)
	}
	for _, u := range ans.Rules {
		o.Used = append(o.Used, u.Version)
	}
	// The price comes with its lines. The rate for one unit is what payments wants.
	if p := ans.Parts["price"]; p != nil {
		raw, err := json.Marshal(p.Result["lines"])
		if err != nil {
			return nil, err
		}
		var lines []struct {
			HCPCS string `json:"hcpcs"`
			Units string `json:"units"`
			Fee   int64  `json:"fee_schedule_cents"`
		}
		if err := json.Unmarshal(raw, &lines); err != nil {
			return nil, err
		}
		for _, l := range lines {
			u, err := engine.ParseQuantity(l.Units)
			if err != nil || u <= 0 {
				continue
			}
			o.Rates[l.HCPCS] = int64(math.Round(float64(l.Fee) * 1000 / float64(u)))
			o.Fees[l.HCPCS] = Fee{int64(u) / 100, l.Fee}
		}
	}
	return o, nil
}

var alsTwo = []string{"manual_defibrillation_cardioversion", "endotracheal_intubation", "central_venous_line", "cardiac_pacing", "chest_decompression", "surgical_airway", "intraosseous_line", "prehospital_blood_transfusion"}

// Disagrees names what two coders see differently, or "".
func (o *Opinion) Disagrees(c *engine.Claim) string {
	if o.Status == "not_covered" || len(c.Lines) == 0 {
		return ""
	}
	why := []string{}
	if o.Code != "" && o.Code != c.Lines[0].HCPCS {
		why = append(why, "the claims rules say "+c.Lines[0].HCPCS+" and the rulebook says "+o.Code)
	}
	if o.Miles != "" {
		if m, err := engine.ParseQuantity(o.Miles); err == nil && m != c.Ambulance.Miles {
			why = append(why, "the claims rules say "+c.Ambulance.Miles.String()+" miles and the rulebook says "+o.Miles)
		}
	}
	return strings.Join(why, "; ")
}
