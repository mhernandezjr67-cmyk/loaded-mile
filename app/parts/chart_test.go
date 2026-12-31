package parts

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"loadedmile/claims/engine"
)

type m = map[string]any

func code(c string) m { return m{"code": c, "label": "label of " + c} }

var testAgency = &Agency{AgencyID: "BAY", FormAssigns: true, FormReleases: true, Crew: []Crew{{UserID: "BAY-101", Name: "Jude Okafor", Level: "paramedic"}, {UserID: "BAY-102", Name: "Tilda Amador", Level: "emt"}}}

// plain is a finished chart of an emergency from a street to a hospital.
func plain() m {
	return m{
		"service_date": "2026-03-02", "loaded_miles": 9.4, "needs_review": []string{},
		"trip":       m{"service_type": code("2205001"), "response_mode": code("2223001")},
		"crew":       []m{{"user_id": "BAY-101", "level": code("9925007")}, {"user_id": "BAY-102", "level": code("9925005")}},
		"times":      m{"left_scene": "2026-03-02T14:20:00-06:00", "at_destination": "2026-03-02T14:38:00-06:00"},
		"patient":    m{"last_name": "Sample", "first_name": "Pat", "birth_date": "1950-01-01", "address": "1 Elm St", "home_zip": "77089"},
		"situation":  m{"impression": m{"code": "R07.9", "label": "Chest pain"}},
		"exams":      []m{{"could_sit": code("no"), "could_stand": code("no"), "could_walk": code("no")}},
		"transport":  m{"outcome": code("4230001"), "pickup_type": code("Y92.480"), "destination_type": code("4221003"), "destination_name": "St. Brendan", "destination_reason": []m{code("4220001")}},
		"signatures": []m{},
	}
}

func set(d m, path string, v any) m {
	at := d
	keys := strings.Split(path, "/")
	for _, k := range keys[:len(keys)-1] {
		at = at[k].(m)
	}
	at[keys[len(keys)-1]] = v
	return d
}

func read(t *testing.T, d m) *Charted {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	c, err := TranslateChart(testAgency, "T1", raw)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func line(signer, status string, more m) m {
	x := m{"signer": code(signer), "status": code(status), "reasons": []m{code("4513005")}, "last_name": "Sample", "first_name": "Ann", "time": "2026-03-02T14:41:00-06:00"}
	for k, v := range more {
		x[k] = v
	}
	return x
}

func TestWhoMaySignForThePatient(t *testing.T) {
	confused := m{"signer": code("4512015"), "status": code("4515013")}
	for _, c := range []struct {
		name, person string
		own          m // the patient's own line
		want, why    string
	}{
		{"wife", "4514051", confused, "arranges_care", "mental status or impairment"},
		{"sister", "4514045", confused, "arranges_care", "mental status or impairment"},
		{"grandmother", "4514017", confused, "arranges_care", "mental status or impairment"},
		{"other relative", "4514041", confused, "arranges_care", "mental status or impairment"},
		{"guardian", "4514019", confused, "legal_guardian", "mental status or impairment"},
		{"a friend", "4514013", confused, "", "mental status or impairment"},
		{"a police officer", "4514023", confused, "", "mental status or impairment"},
		{"a child's mother", "4514027", m{"signer": code("4512015"), "status": code("4515015")}, "arranges_care", "a child"},
		{"patient refused", "4514051", m{"signer": code("4512015"), "status": code("4515019")}, "arranges_care", ""},
		{"tablet broke", "4514051", m{"signer": code("4512015"), "status": code("4515007")}, "arranges_care", ""},
	} {
		s := read(t, set(plain(), "signatures", []m{c.own, line("4512017", "4515033", m{"relationship": code(c.person), "notes": "a note"})})).Trip.Signature
		if s == nil || s.Kind != "representative" || s.Relationship != c.want || s.WhyPatientCouldNot != c.why {
			t.Errorf("%s: %+v", c.name, s)
		}
	}
	s := read(t, set(plain(), "signatures", []m{line("4512017", "4515033", m{"relationship": code("4514051"), "notes": "Too confused to sign"})})).Trip.Signature
	if s.WhyPatientCouldNot != "Too confused to sign" {
		t.Errorf("without a line for the patient, the signer's note counts: %+v", s)
	}
}

func TestACrewMemberSigned(t *testing.T) {
	out := m{"signer": code("4512015"), "status": code("4515023")}
	crew := line("4512001", "4515033", m{"user_id": "BAY-102", "others_able": code("9923001")})
	took := m{"signer": code("4512005"), "status": code("4515033"), "reasons": []m{code("4513007")}, "time": "2026-03-02T14:44:00-06:00"}
	s := read(t, set(plain(), "signatures", []m{out, crew, took})).Trip.Signature
	if s == nil || s.Kind != "crew" || s.CrewMember != "Tilda Amador" || s.CrewStatementDate != "2026-03-02" || s.WhyPatientCouldNot != "unconscious" || !yes(s.NobodyElseCouldSign) {
		t.Fatalf("%+v", s)
	}
	if s.ReceivingFacility != "St. Brendan" || s.ReceivedTime != "14:38" || s.FacilityProof != "signed_trip_report" || s.FacilityProofDate != "2026-03-02" {
		t.Errorf("the hospital's part: %+v", s)
	}
	crew["others_able"] = nil // nobody answered the question
	if s := read(t, set(plain(), "signatures", []m{out, crew})).Trip.Signature; s.NobodyElseCouldSign != nil || s.FacilityProof != "" {
		t.Errorf("a fact nobody gave was made up: %+v", s)
	}
	wife := line("4512017", "4515033", m{"relationship": code("4514051")})
	if s := read(t, set(plain(), "signatures", []m{out, crew, wife})).Trip.Signature; s.Kind != "representative" {
		t.Errorf("someone who may sign counts for more than the crew: %+v", s)
	}
}

// The words on the chart must never explain an ambulance that the findings do not.
func TestWhyAnAmbulance(t *testing.T) {
	planned := func(sit, stand, walk string) m {
		d := set(plain(), "trip", m{"service_type": code("2205005"), "response_mode": code("2223005")})
		return set(d, "exams", []m{{"could_sit": code(sit), "could_stand": code(stand), "could_walk": code(walk), "notes": "Assessed by the crew."}})
	}
	n := read(t, planned("yes_helped", "yes_helped", "yes_helped")).Trip.Necessity
	if n.Reason != "" {
		t.Errorf("a patient who can sit, stand and walk got the reason %q", n.Reason)
	}
	if !yes(n.CannotGetUpAlone) || yes(n.CannotWalk) || yes(n.CannotSit) {
		t.Errorf("needing help to stand means they cannot get up without help: %+v", n)
	}
	if n := read(t, planned("yes_alone", "no", "no")).Trip.Necessity; !strings.Contains(n.Reason, "could not stand or walk") || !strings.Contains(n.Reason, "Assessed by the crew.") {
		t.Errorf("the findings are the reason: %q", n.Reason)
	}
	if n := read(t, planned("not_observed", "not_observed", "not_observed")).Trip.Necessity; n.Reason != "" || n.CannotWalk != nil {
		t.Errorf("nothing was found and something was said: %+v", n)
	}
	asleep := set(planned("not_observed", "not_observed", "not_observed"), "vitals", []m{{"avpu": code("3326007")}})
	if n := read(t, asleep).Trip.Necessity; !yes(n.Unconscious) || !strings.Contains(n.Reason, "did not respond") {
		t.Errorf("an unresponsive patient: %+v", n)
	}
	if n := read(t, set(plain(), "exams", []m{})).Trip.Necessity; !strings.Contains(n.Reason, "Chest pain") {
		t.Errorf("an emergency rests on what the crew found: %q", n.Reason)
	}
}

func TestCriticalCareIsAsked(t *testing.T) {
	d := set(set(plain(), "trip/service_type", code("2205005")), "transport/care_level", code("4232009"))
	d = set(d, "transport/pickup_type", code("Y92.23"))
	c := read(t, d).Trip.Care.SpecialtyCare
	if c == nil || c.BeyondParamedicScope != nil || c.Provider != "" {
		t.Errorf("between hospitals it must be open, for a person to fill in: %+v", c)
	}
	if c := read(t, set(plain(), "transport/care_level", code("4232009"))).Trip.Care.SpecialtyCare; c != nil {
		t.Errorf("from a street it cannot be specialty care transport: %+v", c)
	}
}

func TestARideHome(t *testing.T) {
	d := set(set(plain(), "transport/pickup_type", code("Y92.23")), "transport/destination_type", code("4221001"))
	d = set(d, "transport/destination_address", "1 Elm St")
	if r := read(t, d).Trip.TransportReason; r != "" {
		t.Errorf("the claim form's word was guessed: %q", r)
	}
	testAgency.HomeReason = "near_family"
	defer func() { testAgency.HomeReason = "" }()
	if r := read(t, d).Trip.TransportReason; r != "near_family" {
		t.Errorf("the coder's word was not used: %q", r)
	}
	if r := read(t, plain()).Trip.TransportReason; r != "" {
		t.Errorf("a hospital got the word for homes: %q", r)
	}
	if r := read(t, set(d, "transport/destination_reason", []m{code("4220021")})).Trip.TransportReason; r != "specialized_care" {
		t.Errorf("the crew's own reason comes first: %q", r)
	}
}

func TestNewChartFacts(t *testing.T) {
	d := set(plain(), "trip", m{"service_type": code("2205007"), "standing_order": code("9923001")})
	d = set(d, "transport/destination_type", code("4221025"))
	d = set(d, "medications", []m{{"medication": code("1"), "route": code("9927023"), "full_dose": code("9923003")}, {"medication": code("2")}})
	for k, v := range map[string]any{"pcs": code("9922005"), "pcs_date": "2026-03-01", "pcs_received_date": "2026-03-04", "pcs_signer_type": code("2605009"), "pcs_signer_employer": code("treating_facility"), "pcs_signer_knows_patient": code("9923003"), "pcs_physician_could_sign": code("9923001")} {
		set(d, "transport/"+k, v)
	}
	x := read(t, d).Trip
	if yes(x.Call.Repetitive) || x.Call.Repetitive == nil {
		t.Error("the crew said it was no standing order, and dialysis overruled them")
	}
	if p := x.PCS; p == nil || p.ObtainedDate != "2026-03-04" || !yes(p.KnowsPatient) || !yes(p.PhysicianUnavailable) || p.SignerRole != "registered_nurse" {
		t.Errorf("certification: %+v", x.PCS)
	}
	if v := x.Care.Medications; !yes(v[0].FullProtocolDose) || v[1].FullProtocolDose != nil {
		t.Errorf("doses: %+v", v)
	}
}

func TestLateEntriesKeepTheirAuthor(t *testing.T) {
	d := set(plain(), "amendments", []m{{"user_name": "Jude Okafor", "made_at": "2026-03-05T09:00:00-06:00", "reason": "Read the wrong line", "changes": []m{{"path": "mileage/odo_scene"}, {"path": "mileage/odo_destination"}, {"path": "signatures/ffff01/notes"}}}})
	got := read(t, d).Changes
	if !slices.Equal(got, []Late{{"mileage", "Jude Okafor", "2026-03-05", "Read the wrong line"}}) {
		t.Errorf("%+v", got)
	}
	// Every section that feeds the claim has a field, so compliance never finds a change nobody named.
	for _, p := range []string{"trip/service_type", "times/left_scene", "crew/a/level", "mileage/odo_scene", "narrative/text", "treatments/a/procedure", "medications/a/route", "exams/a/could_sit", "vitals/a/avpu", "transport/pickup_zip", "transport/destination_reason", "transport/moved_to_ambulance", "transport/outcome", "patient/address"} {
		if len(lateFields(p)) == 0 {
			t.Errorf("%s feeds the claim and has no name", p)
		}
	}
	if engine.SeparateTrips == "" {
		t.Error("the claims rules no longer take an answer about two trips")
	}
}

// A blank crew level comes from the agency's own list, or a person is asked. It
// never quietly becomes the lower level.
func TestBlankCrewLevel(t *testing.T) {
	for name, x := range map[string]struct {
		user  string
		level any
		want  string
		asked bool
	}{
		"on the list":        {"BAY-101", nil, "paramedic", false},
		"an empty code":      {"BAY-101", m{"code": "", "label": ""}, "paramedic", false},
		"the chart decides":  {"BAY-101", code("9925005"), "emt", false},
		"a driver, on paper": {"BAY-102", code("9925021"), "other", false},
		"nobody knows":       {"BAY-900", nil, "other", true},
	} {
		c := read(t, set(plain(), "crew", []m{{"user_id": x.user, "level": x.level}}))
		if got := c.Trip.Crew[0].Level; got != x.want || (len(c.Review) > 0) != x.asked {
			t.Errorf("%s: %s, review %v", name, got, c.Review)
		}
	}
	old := *testAgency
	old.Crew = []Crew{{UserID: "BAY-101", Name: "Jude Okafor", Level: "paramedic", CertTo: "2026-01-31"}}
	if got := old.certified("BAY-101", "2026-03-02"); got != "" {
		t.Errorf("a certificate that had ended counts as %s", got)
	}
}

// A death before loading is billed, a death on the way is an ordinary ride, and
// a call where the crew found nobody or did nothing is neither.
func TestDeaths(t *testing.T) {
	for _, x := range []struct {
		name, outcome, acuity, contact string
		want                           string
		died                           engine.Date
		rode                           bool
	}{
		{"dead at the scene", "4230013", "4219009", "4227001", engine.DiedBeforeLoading, "2026-03-02", true},
		{"dead on the way", "4230001", "4219007", "4227001", engine.DiedAfterLoading, "2026-03-02", true},
		{"an ordinary ride", "4230001", "4219003", "4227001", engine.Transported, "", true},
		{"nobody was found", "4230013", "4219009", "4227003", "", "", false},
		{"a refusal", "4230009", "4219003", "4227001", "", "", false},
	} {
		d := plain()
		set(set(set(d, "transport/outcome", code(x.outcome)), "transport/final_acuity", code(x.acuity)), "transport/contact", code(x.contact))
		c := read(t, d)
		if Rode(c.Trip.Outcome) != x.rode || x.want != "" && c.Trip.Outcome != x.want || c.Trip.Patient.DeathDate != x.died && x.rode {
			t.Errorf("%s: outcome %q, death %q", x.name, c.Trip.Outcome, c.Trip.Patient.DeathDate)
		}
	}
	// Nobody is carried, so the tablet asks for no count, and Texas pays the miles there.
	d := plain()
	set(set(set(d, "transport/outcome", code("4230013")), "transport/final_acuity", code("4219009")), "transport/contact", code("4227001"))
	d["mileage"] = m{"odo_start": 40100.3, "odo_scene": 40104.5}
	if c := read(t, d); c.Trip.PatientsOnBoard != 1 || c.Trip.Mileage.ToPickup == nil || c.Trip.Mileage.ToPickup.String() != "4.2" {
		t.Errorf("%d on board, %v miles to the pickup", c.Trip.PatientsOnBoard, c.Trip.Mileage.ToPickup)
	}
}
