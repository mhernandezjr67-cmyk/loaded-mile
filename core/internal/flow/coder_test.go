package flow

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"
)

type obj = map[string]any

func chartOf(t *testing.T, m obj) *Chart {
	t.Helper()
	base := obj{"date_of_service": "2026-12-20", "dropoff_time": "10:00", "call": obj{"immediate_response": true},
		"crew": []any{obj{"name": "Pat Medic", "level": "paramedic"}, obj{"name": "Bo Basic", "level": "emt"}}}
	maps.Copy(base, m)
	raw, _ := json.Marshal(base)
	c := &Chart{}
	if err := json.Unmarshal(raw, c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLevelOfService(t *testing.T) {
	a := &Agency{ALS: []string{"IV access", "cardiac_monitoring"}}
	both := &Agency{ALS: a.ALS, BLS: []string{"Splinting", "oxygen"}}
	did := func(name, by string) obj { return obj{"procedures": []any{obj{"name": name, "done_by": by}}} }
	dose := func(n int, route, by string, full any) obj {
		return obj{"procedures": []any{obj{"name": "iv_access", "done_by": "Pat Medic"}}, "medications": []any{obj{"name": "fentanyl", "route": route, "administrations": n, "done_by": by, "full_protocol_dose": full}}}
	}
	planned := obj{"immediate_response": false}
	for name, x := range map[string]struct {
		a    *Agency
		care obj
		call obj
		want string // a code, or words from the question
	}{
		"basic":                         {a, did("Splinting", "Bo Basic"), nil, "A0429"},
		"basic, planned":                {a, did("Splinting", "Bo Basic"), planned, "A0428"},
		"advanced":                      {a, did("IV access", "Pat Medic"), nil, "A0427"},
		"advanced, the other spelling":  {a, did("iv_access", "Pat Medic"), planned, "A0426"},
		"advanced, nobody named":        {a, did("Cardiac Monitoring", ""), nil, "A0427"},
		"advanced, done by an EMT":      {a, did("iv_access", "Bo Basic"), nil, "reserved for ALS staff"},
		"intubated":                     {a, did("endotracheal_intubation", "Pat Medic"), nil, "A0433"},
		"intubated, planned":            {a, did("Endotracheal intubation", "Pat Medic"), planned, "A0433"},
		"manual shock":                  {a, did("manual_defibrillation_cardioversion", "Pat Medic"), nil, "A0433"},
		"intubated, by an EMT":          {a, did("endotracheal_intubation", "Bo Basic"), nil, "makes level 2"},
		"intubated, nobody named":       {a, did("endotracheal_intubation", ""), nil, "makes level 2"},
		"level 2 in other words":        {a, did("RSI and intubation", "Pat Medic"), nil, "may be a level 2"},
		"a shock of some kind":          {a, did("Defibrillation", "Pat Medic"), nil, "may be a level 2"},
		"an AED is not a manual shock":  {a, did("AED defibrillation", "Bo Basic"), nil, "A0429"},
		"three full IV doses":           {a, dose(3, "iv_push", "Pat Medic", true), nil, "A0433"},
		"two full IV doses":             {a, dose(2, "iv_push", "Pat Medic", true), nil, "A0427"},
		"three doses, size not charted": {a, dose(3, "iv_push", "Pat Medic", nil), nil, "medication doses"},
		"three part doses":              {a, dose(3, "iv_push", "Pat Medic", false), nil, "A0427"},
		"three doses by an EMT":         {a, dose(3, "iv_push", "Bo Basic", true), nil, "medication doses"},
		"one long infusion":             {a, dose(9, "iv_infusion", "Pat Medic", true), nil, "A0427"},
		"three doses by mouth":          {a, dose(3, "oral", "Pat Medic", true), nil, "A0427"},
		"salt water is not a drug":      {a, obj{"procedures": []any{obj{"name": "iv_access"}}, "medications": []any{obj{"name": "Normal Saline", "route": "iv_infusion", "administrations": 4}, obj{"name": "D10W", "route": "iv_push", "administrations": 4}}}, nil, "A0427"},
		"IV drug, no ALS procedure":     {a, obj{"medications": []any{obj{"name": "fentanyl", "route": "iv_push", "administrations": 1}}}, nil, "no procedure on the agency's ALS list"},
		"on neither list, no BLS list":  {a, did("cpap", "Pat Medic"), nil, "A0429"},
		"on neither list":               {both, did("cpap", "Pat Medic"), nil, "do not settle"},
		"on the BLS list":               {both, did("splinting", "Bo Basic"), nil, "A0429"},
		"on both lists":                 {&Agency{ALS: a.ALS, BLS: a.ALS}, did("iv_access", "Pat Medic"), nil, "do not settle"},
		"assessment the call needed":    {a, obj{"als_assessment_by": "Pat Medic"}, obj{"immediate_response": true, "als_assessment_needed_by_call": true}, "A0427"},
		"assessment it did not need":    {a, obj{"als_assessment_by": "Pat Medic"}, obj{"immediate_response": true, "als_assessment_needed_by_call": false}, "A0429"},
		"assessment, need not charted":  {a, obj{"als_assessment_by": "Pat Medic"}, nil, "does not say whether the reported problem needed one"},
		"assessment by an EMT":          {a, obj{"als_assessment_by": "Bo Basic"}, obj{"immediate_response": true, "als_assessment_needed_by_call": true}, "not charted as a paramedic"},
		"assessment on a planned trip":  {a, obj{"als_assessment_by": "Pat Medic"}, planned, "A0428"},
		"specialty care":                {a, obj{"specialty_care": obj{"provider": "R. Nurse"}}, nil, "specialty care"},
		// The app folder writes these two when it has already picked the code.
		"app says advanced":   {a, obj{"procedures": []any{obj{"name": "IV access"}}, "medications": []any{}}, nil, "A0427"},
		"app says look again": {a, obj{"procedures": []any{}, "medications": []any{obj{"name": "care that supports A0433", "administrations": 3}}}, nil, "medication doses"},
	} {
		m := obj{"care": x.care}
		if x.call != nil {
			m["call"] = x.call
		}
		code, ask := x.a.levelOf(chartOf(t, m))
		if got := code + ask; code != "" && ask != "" || !strings.Contains(got, x.want) || x.want[0] == 'A' && code != x.want {
			t.Errorf("%s: %q %q, want %q", name, code, ask, x.want)
		}
	}
}

func TestWhoMayCertify(t *testing.T) {
	today := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	doctor := obj{"signer_name": "Dr. Sample", "signer_role": "attending_physician", "signed_date": "2026-12-20", "certifies_necessity": true}
	nurse := obj{"signer_name": "R. Nurse", "signer_role": "registered_nurse", "signer_employer": "treating_facility", "signer_knows_patient": true,
		"attending_physician_could_not_sign": true, "signed_date": "2026-12-20", "certifies_necessity": true}
	with := func(m obj, kv ...any) obj {
		m = maps.Clone(m)
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	once, again := obj{"immediate_response": false, "repetitive": false}, obj{"immediate_response": false, "repetitive": true}
	for name, x := range map[string]struct {
		pcs  any
		call obj
		want string
	}{
		"doctor":                          {doctor, once, ""},
		"nurse":                           {nurse, once, ""},
		"none":                            {nil, once, "there is none"},
		"emergency needs none":            {nil, obj{"immediate_response": true}, ""},
		"no name":                         {with(doctor, "signer_name", " "), once, "not signed and dated"},
		"no date":                         {with(doctor, "signed_date", ""), once, "not signed and dated"},
		"does not certify":                {with(doctor, "certifies_necessity", false), once, "other transport was unsafe"},
		"from the future":                 {with(doctor, "signed_date", "2027-02-02"), once, "in the future"},
		"role not charted":                {with(doctor, "signer_role", ""), once, "does not say who"},
		"an EMT":                          {with(nurse, "signer_role", "emt"), once, "a emt may not sign"},
		"our own nurse":                   {with(nurse, "signer_employer", "ambulance_company"), once, "works for the ambulance company"},
		"our own medic":                   {with(nurse, "signer_name", "pat medic"), once, "works for the ambulance company"},
		"nurse from nowhere":              {with(nurse, "signer_employer", ""), once, "works for the physician or the facility"},
		"nurse who never met them":        {with(nurse, "signer_knows_patient", nil), once, "knew the patient"},
		"doctor could have signed":        {with(nurse, "attending_physician_could_not_sign", false), once, "only when the physician could not"},
		"nurse, day 21":                   {with(nurse, "signed_date", "2027-01-10"), once, ""},
		"nurse, day 22":                   {with(nurse, "signed_date", "2027-01-11"), once, "22 days after"},
		"doctor, next day":                {with(doctor, "signed_date", "2026-12-21"), once, ""},
		"doctor, 47 hours":                {with(doctor, "signed_date", "2026-12-22", "signed_time", "09:00"), once, ""},
		"doctor, 49 hours":                {with(doctor, "signed_date", "2026-12-22", "signed_time", "11:00"), once, "more than 48 hours"},
		"doctor, two days, no clock":      {with(doctor, "signed_date", "2026-12-22"), once, "times that would show"},
		"doctor, three days":              {with(doctor, "signed_date", "2026-12-23"), once, "more than 48 hours"},
		"repeating, 60 days before":       {with(doctor, "signed_date", "2026-10-21"), again, ""},
		"repeating, 61 days before":       {with(doctor, "signed_date", "2026-10-20"), again, "61 days before"},
		"repeating, signed the day after": {with(doctor, "signed_date", "2026-12-21"), again, "before the trip"},
		"repeating, nurse":                {nurse, again, "attending physician's own signature"},
	} {
		for _, kind := range []string{Medicare, Advantage} {
			m := obj{"call": x.call, "payers": []any{obj{"kind": kind}}}
			if x.pcs != nil {
				m["pcs"] = x.pcs
			}
			if got := chartOf(t, m).uncertified(today); (got == "") != (x.want == "") || !strings.Contains(got, x.want) {
				t.Errorf("%s, %s: %q, want %q", name, kind, got, x.want)
			}
		}
	}
	if got := chartOf(t, obj{"call": once, "payers": []any{obj{"kind": TexasMedicaid}}}).uncertified(today); got != "" {
		t.Error("Texas Medicaid uses its own authorization:", got)
	}
	if got := chartOf(t, obj{"call": once, "payers": []any{obj{"kind": Medicare}}, "patient": obj{"under_physician_care": false}}).uncertified(today); got != "" {
		t.Error("nobody can certify a patient with no physician:", got)
	}
}

func TestCrewSignature(t *testing.T) {
	today := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	good := obj{"kind": "crew", "crew_member": "Pat Medic", "crew_statement_date": "2026-12-20", "why_patient_could_not_sign": "unconscious", "nobody_else_could_sign": true,
		"receiving_facility": "Example Medical Center", "received_date": "2026-12-20", "received_time": "10:05", "facility_proof": "admission_sheet", "facility_proof_date": "2026-12-28"}
	if got := chartOf(t, obj{"signature": good}).unsigned(today); got != "" {
		t.Error(got)
	}
	for field, bad := range map[string]any{"crew_member": "Someone Else", "crew_statement_date": "2026-12-22", "why_patient_could_not_sign": "", "nobody_else_could_sign": nil,
		"receiving_facility": "", "received_time": "noon", "facility_proof": "phone call", "facility_proof_date": "2027-01-05"} {
		s := maps.Clone(good)
		s[field] = bad
		if got := chartOf(t, obj{"signature": s}).unsigned(today); !strings.HasPrefix(got, "the crew signed, but") {
			t.Errorf("%s = %v passed: %q", field, bad, got)
		}
	}
	late := maps.Clone(good)
	late["facility_proof"] = "facility_statement" // this one must be from the day itself
	if chartOf(t, obj{"signature": late}).unsigned(today) == "" {
		t.Error("a late facility statement passed")
	}
	for name, x := range map[string]struct {
		m    obj
		good bool
	}{
		"none":            {obj{}, false},
		"patient":         {obj{"signature": obj{"kind": "patient", "authorizes_billing": true}}, true},
		"patient, unsure": {obj{"signature": obj{"kind": "patient"}}, false},
		"patient died":    {obj{"patient": obj{"death_date": "2026-12-25"}}, true},
	} {
		if got := chartOf(t, x.m).unsigned(today); (got == "") != x.good {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestMiles(t *testing.T) {
	for name, x := range map[string]struct {
		m    obj
		want int64
		why  string
	}{
		"charted":                    {obj{"charted_miles": 9.4}, 94, ""},
		"odometer":                   {obj{"odometer_at_pickup": 48210.2, "odometer_at_destination": 48219.6}, 94, ""},
		"both agree":                 {obj{"charted_miles": 9.4, "odometer_at_pickup": 48210.2, "odometer_at_destination": 48219.6}, 94, ""},
		"a little apart":             {obj{"charted_miles": 20.1, "odometer_at_pickup": 100, "odometer_at_destination": 118}, 0, "odometer shows 18.0"},
		"part of a tenth goes up":    {obj{"charted_miles": 9.41}, 95, ""},
		"parts of a tenth, odometer": {obj{"odometer_at_pickup": 10.05, "odometer_at_destination": 20.0}, 100, ""},
		"backwards":                  {obj{"charted_miles": 5, "odometer_at_pickup": 200, "odometer_at_destination": 100}, 0, "not higher"},
		"one reading":                {obj{"charted_miles": 5, "odometer_at_pickup": 200}, 50, ""},
		"a person settled it":        {obj{"charted_miles": 5, "odometer_at_pickup": 200, "odometer_at_destination": 100, "ok": true}, 50, ""},
		"none":                       {obj{}, 0, "no miles"},
	} {
		c := chartOf(t, obj{"mileage": x.m, "core_miles_ok": x.m["ok"] == true})
		if n, why := c.miles(); n != x.want || (why == "") != (x.why == "") || !strings.Contains(why, x.why) {
			t.Errorf("%s: %d %q", name, n, why)
		}
	}
}

func TestAuthorizationNames(t *testing.T) {
	for _, x := range []struct {
		auth, payer string
		fits        bool
	}{{"medicare_rsnat", Medicare, true}, {"medicare_rsnat", Advantage, false}, {"medicare_rsnat", TexasMedicaid, false}, {"plan", Commercial, true}, {"plan", Advantage, true},
		{"plan", Medicare, false}, {"plan", TexasMedicaid, false}, {"texas_medicaid", TexasMedicaid, true}, {"commercial", Commercial, true}, {"", Medicare, false}} {
		c := chartOf(t, obj{"authorizations": []any{obj{"kind": x.auth, "number": "1", "decision": "approved", "valid_from": "2026-12-01", "valid_to": "2026-12-31"}}})
		if hasAuth(c, &Payer{Kind: x.payer}) != x.fits {
			t.Errorf("%s for %s: want %v", x.auth, x.payer, x.fits)
		}
	}
}
