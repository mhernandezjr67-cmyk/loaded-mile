package pretend

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

// Made is one made-up trip and what should become of it when no person helps.
type Made struct {
	Trip    map[string]any
	Kind    string
	Outcome string         // how it should finish ("a or b" when both are right), or
	Reason  string         // why a person should be asked
	Later   map[string]any // a newer chart that arrives when a paper is asked for
	Payers  int            // claims that should reach a payer and be accepted
}

// Right says whether a trip ended as it should.
func (m Made) Right(outcome, reason string) bool {
	return reason == m.Reason && slices.Contains(strings.Split(m.Outcome, " or "), outcome)
}

type obj = map[string]any

var firsts = []string{"Ada", "Ben", "Cora", "Dale", "Elsa", "Finn", "Gwen", "Hal", "Iris", "Jude", "Kira", "Leo", "Mara", "Ned", "Opal", "Pia", "Quinn", "Rosa", "Seth", "Tess"}

// kinds lists every sort of trip with how many in 1,000 there should be.
var kinds = []struct {
	name            string
	weight          int
	outcome, reason string
	claims          int
	change          func(t obj, n int)
}{
	{"medicare", 250, "paid_by_patient", "", 1, func(t obj, n int) {}},
	{"commercial", 180, "paid_by_patient", "", 1, func(t obj, n int) { t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-PAID", n)) }},
	{"medicaid", 110, "paid_by_insurance", "", 1, func(t obj, n int) { t["payers"] = list(payer("texas_medicaid", "Texas Medicaid", "TEST-PAID", n)) }},
	{"medicare and supplement", 70, "paid_by_insurance", "", 2, func(t obj, n int) {
		t["payers"] = list(payer("medicare_supplement", "Example Supplement", "TEST-SUPP", n), payer("medicare", "Medicare Part B", "TEST-PAID", n))
	}},
	{"Medicare passes the claim on", 15, "paid_by_insurance", "", 1, func(t obj, n int) {
		t["payers"] = list(payer("medicare", "Medicare Part B", "TEST-FORWARD", n), payer("medicare_supplement", "Example Supplement", "TEST-SUPP", n))
	}},
	{"passed on and never answered", 5, "", "forwarded_silent", 1, func(t obj, n int) {
		t["payers"] = list(payer("medicare", "Medicare Part B", "TEST-FORGETS", n), payer("medicare_supplement", "Example Supplement", "TEST-SUPP", n))
	}},
	{"no coverage", 60, "paid_by_patient", "", 0, func(t obj, n int) { t["payers"] = []any{} }},
	{"coverage found by search", 25, "paid_by_patient", "", 1, func(t obj, n int) { t["payers"] = []any{}; name(t, "Findable") }},
	{"wrong member number", 20, "paid_by_patient", "", 1, func(t obj, n int) { t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-WRONGID", n)) }},
	{"first plan inactive", 25, "paid_by_insurance", "", 1, func(t obj, n int) {
		t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-INACTIVE", n), payer("texas_medicaid", "Texas Medicaid", "TEST-PAID", n))
	}},
	{"denied, coverage had ended", 20, "paid_by_patient", "", 1, func(t obj, n int) { t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-GONE", n)) }},
	{"planned Medicaid trip", 25, "paid_by_insurance", "", 1, func(t obj, n int) {
		t["payers"] = list(payer("texas_medicaid", "Texas Medicaid", "TEST-PAID", n))
		planned(t)
	}},
	{"slow authorization", 15, "paid_by_insurance", "", 1, func(t obj, n int) {
		t["payers"] = list(payer("texas_medicaid", "Texas Medicaid", "TEST-SLOWAUTH", n))
		planned(t)
	}},
	{"signature comes late", 25, "paid_by_patient", "", 1, func(t obj, n int) { delete(t, "signature") }},
	{"patient adds insurance later", 20, "patient_owes_nothing", "", 1, func(t obj, n int) { t["payers"] = []any{}; name(t, "Lateinsured") }},
	{"patient adds a second card while the claim is out", 10, "paid_by_insurance or patient_owes_nothing", "", 2, func(t obj, n int) {
		t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-TWOCARDS", n))
	}},
	{"patient adds a card and takes it back", 5, "paid_by_patient", "", 1, func(t obj, n int) {
		t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-NOCARD", n))
	}},
	{"planned Medicare trip", 20, "paid_by_patient", "", 1, func(t obj, n int) {
		planned(t)
		t["pcs"] = obj{"signer_name": "Dr. Sample", "signer_role": "attending_physician", "signed_date": t["date_of_service"], "certifies_necessity": true}
	}},
	{"level 2 procedure", 10, "paid_by_patient", "", 1, func(t obj, n int) {
		t["care"] = obj{"procedures": []any{obj{"name": "endotracheal_intubation", "done_by": "J. Example"}}, "medications": []any{}}
	}},
	{"crew signed for the patient", 10, "paid_by_patient", "", 1, func(t obj, n int) {
		on := t["date_of_service"]
		t["signature"] = obj{"kind": "crew", "crew_member": "J. Example", "crew_statement_date": on, "why_patient_could_not_sign": "unconscious", "nobody_else_could_sign": true,
			"receiving_facility": "Example Medical Center", "received_date": on, "received_time": "10:05", "facility_proof": "facility_statement", "facility_proof_date": on}
	}},
	{"nobody transported", 45, "nobody_transported", "", 0, func(t obj, n int) { t["outcome"] = "no_transport" }},

	{"sent twice under two numbers", 10, "", "possible_duplicate", 0, nil},
	{"missing facts", 15, "", "missing_facts", 0, func(t obj, n int) { t["necessity"] = obj{}; delete(t, "mileage") }},
	{"miles disagree", 8, "", "miles_disagree", 0, func(t obj, n int) {
		t["mileage"] = obj{"charted_miles": 9.4, "odometer_at_pickup": 48210.2, "odometer_at_destination": 48249.6}
	}},
	{"certified by the wrong person", 5, "", "missing_paper", 0, func(t obj, n int) {
		planned(t)
		t["pcs"] = obj{"signer_name": "J. Example", "signer_role": "registered_nurse", "signer_employer": "ambulance_company", "signed_date": t["date_of_service"], "certifies_necessity": true}
	}},
	{"a nearer hospital", 5, "", "miles_disagree", 0, func(t obj, n int) { t["nearest_appropriate"] = false }},
	{"signature never comes", 10, "", "missing_paper", 0, func(t obj, n int) { delete(t, "signature") }},
	{"authorization refused", 7, "", "authorization_denied", 0, func(t obj, n int) {
		t["payers"] = list(payer("texas_medicaid", "Texas Medicaid", "TEST-NOAUTH", n))
		planned(t)
	}},
	{"two plans, no order", 6, "", "payer_order", 0, func(t obj, n int) {
		t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-PAID-A", n), payer("commercial", "Sample Mutual", "TEST-PAID-B", n))
	}},
	{"many medications", 8, "", "check_level", 0, func(t obj, n int) {
		t["care"] = obj{"als_assessment_by": "J. Example", "procedures": []any{}, "medications": []any{obj{"name": "Example drug", "administrations": 3}}}
	}},
	{"too late to file", 6, "", "too_late_to_file", 0, func(t obj, n int) {
		t["payers"] = list(payer("texas_medicaid", "Texas Medicaid", "TEST-PAID", n))
		d, _ := time.Parse(time.DateOnly, t["date_of_service"].(string))
		t["date_of_service"] = d.AddDate(0, 0, -130).Format(time.DateOnly)
	}},
	{"refused by the clearinghouse", 10, "", "claim_rejected", 0, func(t obj, n int) { t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-REJECT", n)) }},
	{"payer never answers", 8, "", "payer_silent", 1, func(t obj, n int) { t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-SILENT", n)) }},
	{"amounts do not add up", 6, "", "answer_unclear", 1, func(t obj, n int) { t["payers"] = list(payer("commercial", "Example Health Plan", "TEST-ODD", n)) }},
	{"denied", 16, "", "denied", 1, func(t obj, n int) { t["payers"] = list(payer("medicare", "Medicare Part B", "TEST-DENYWIN", n)) }},
}

func list(v ...any) []any { return v }

func payer(kind, name, member string, n int) any {
	return obj{"kind": kind, "name": name, "office_ally_payer_id": "TEST", "member_id": fmt.Sprintf("%s-%06d", member, n)}
}

func name(t obj, last string) {
	p := maps.Clone(t["patient"].(obj))
	p["last_name"] = last + p["last_name"].(string)
	t["patient"] = p
}

// planned makes a trip that was not an emergency.
func planned(t obj) {
	t["call"] = obj{"immediate_response": false, "scheduled": true, "repetitive": false}
	t["origin"], t["destination"] = t["destination"], t["origin"]
}

// Trips makes n trips with made-up people. The same seed gives the same trips.
func Trips(agency string, n int, seed uint64, today time.Time) []Made {
	r := rand.New(rand.NewPCG(seed, 7))
	sum := 0
	for _, k := range kinds {
		sum += k.weight
	}
	out := make([]Made, 0, n)
	for len(out) < n {
		i := len(out)
		pick, k := r.IntN(sum), kinds[0]
		// The first trips cover every kind once, so even a small set has all.
		if i < len(kinds) {
			k = kinds[i]
		} else {
			for _, x := range kinds {
				if pick < x.weight {
					k = x
					break
				}
				pick -= x.weight
			}
		}
		id := fmt.Sprintf("%s-%06d", agency, i+1)
		home := obj{"street": fmt.Sprintf("%d Example Street", 10+i%900), "city": "Pecan", "state": "TX", "zip": "75000"}
		t := obj{
			"agency_id": agency, "trip_id": id, "outcome": "transported", "vehicle": "ground", "patients_on_board": 1,
			"date_of_service": today.AddDate(0, 0, -1-r.IntN(5)).Format(time.DateOnly),
			"pickup_time":     fmt.Sprintf("%02d:%02d", r.IntN(24), r.IntN(60)),
			"patient": obj{"first_name": firsts[r.IntN(len(firsts))], "last_name": fmt.Sprintf("Sample%06d", i+1), "birth_date": fmt.Sprintf("%d-%02d-%02d", 1935+r.IntN(60), 1+r.IntN(12), 1+r.IntN(28)),
				"sex": "F", "address": home, "language": []string{"en", "es"}[r.IntN(2)]},
			"call":                obj{"immediate_response": true, "emergency_line": true},
			"care":                obj{"procedures": []any{obj{"name": []string{"Splinting", "IV access"}[r.IntN(2)], "done_by": "J. Example"}}, "medications": []any{}},
			"crew":                []any{obj{"name": "J. Example", "level": "paramedic"}},
			"origin":              obj{"kind": "residence", "name": "Residence", "address": home},
			"destination":         obj{"kind": "hospital", "name": "Example Medical Center", "address": obj{"street": "1 Example Way", "city": "Pecan", "state": "TX", "zip": "75000"}},
			"nearest_appropriate": true,
			"mileage":             obj{"charted_miles": float64(10+r.IntN(300)) / 10},
			"necessity":           obj{"why_other_transport_unsafe": "hip pain after a fall, unable to stand"},
			"diagnoses":           []any{"M25.551"},
			"signature":           obj{"kind": "patient", "signed_date": today.Format(time.DateOnly), "authorizes_billing": true},
			"payers":              list(payer("medicare", "Medicare Part B", "TEST-PAID", i+1)),
		}
		m := Made{Trip: t, Kind: k.name, Outcome: k.outcome, Reason: k.reason, Payers: k.claims}
		if k.name == "sent twice under two numbers" {
			// The same ride as an earlier clean trip, typed in again.
			from := out[0]
			for j := len(out) - 1; j >= 0; j-- {
				if out[j].Kind == "medicare" || out[j].Kind == "commercial" {
					from = out[j]
					break
				}
			}
			m.Trip = maps.Clone(from.Trip)
			m.Trip["trip_id"] = id
		} else {
			full := maps.Clone(t)
			k.change(t, i+1)
			if k.name == "signature comes late" {
				m.Later = full
			}
		}
		out = append(out, m)
	}
	return out
}
