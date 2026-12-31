package fhir

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/hospital/fake"
	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

func setup(t *testing.T) (*fake.Server, *Client, *visit.Hospital, *match.Trip) {
	k, err := KeyFile(filepath.Join(t.TempDir(), "a", "fhir.pem"))
	if err != nil {
		t.Fatal(err)
	}
	s := fake.NewServer("loaded-mile", k.JWKS())
	t.Cleanup(s.Close)
	s.Add(
		`{"resourceType":"Patient","id":"p1","meta":{"security":[{"code":"R"}]},"identifier":[{"type":{"coding":[{"code":"SS"}]},"value":"123-45-6789"},{"type":{"coding":[{"code":"MR"}]},"value":"778812"}],"name":[{"use":"maiden","family":"Soto","given":["Minerva"]},{"use":"official","family":"Ravenel","given":["Minerva","Jo"]}],"telecom":[{"system":"email","value":"a@b"},{"system":"phone","value":"+1 (713) 555-0142"}],"gender":"female","birthDate":"1943-06-19","address":[{"line":["12 Oak St","Apt 3"],"city":"Houston","state":"tx","postalCode":"77002"}]}`,
		`{"resourceType":"Patient","id":"p2","name":[{"family":"Ravenel","given":["Marisol"]}],"birthDate":"1943-06-19"}`,
		`{"resourceType":"Patient","id":"p3","name":[{"family":"Ravenelli","given":["Ida"]}],"birthDate":"1943-06-19"}`,
		`{"resourceType":"Encounter","id":"e1","identifier":[{"type":{"coding":[{"code":"VN"}]},"value":"V100"}],"status":"finished","subject":{"reference":"Patient/p1"},"class":{"code":"IMP"},"classHistory":[{"class":{"code":"EMER"},"period":{"start":"2026-12-20T14:28:00-06:00","end":"2026-12-20T19:00:00-06:00"}},{"class":{"code":"IMP"},"period":{"start":"2026-12-20T19:00:00-06:00"}}],"period":{"start":"2026-12-20T20:28:00Z","end":"2026-12-22T16:45:00Z"},"hospitalization":{"dischargeDisposition":{"coding":[{"code":"snf"}]}}}`,
		`{"resourceType":"Encounter","id":"e0","status":"finished","subject":{"reference":"Patient/p1"},"class":{"code":"EMER"},"period":{"start":"2026-03-01T10:00:00Z","end":"2026-03-01T12:00:00Z"}}`,
		`{"resourceType":"Coverage","id":"c2","status":"active","beneficiary":{"reference":"Patient/p1"},"subscriberId":"PS55","payor":[{"display":"Pelican Medicare Supplement"}],"order":2,"relationship":{"coding":[{"code":"self"}]}}`,
		`{"resourceType":"Coverage","id":"c1","status":"active","beneficiary":{"reference":"Patient/p1"},"subscriberId":"1EG4-TE5-MK73","payor":[{"reference":"Organization/o1"}],"order":1}`,
		`{"resourceType":"Coverage","id":"c0","status":"cancelled","beneficiary":{"reference":"Patient/p1"},"subscriberId":"OLD","payor":[{"display":"Old Plan"}]}`,
		`{"resourceType":"Organization","id":"o1","name":"Medicare Part B"}`,
	)
	h := &visit.Hospital{HospitalID: "STB", Name: "St. Brendan", FHIR: &visit.FHIR{URL: s.URL + "/r4", ClientID: "loaded-mile"}}
	trip := &match.Trip{AgencyID: "BAY", TripID: "T1", HospitalID: "STB", Way: "to", Date: "2026-12-20", At: "2026-12-20T14:20:00-06:00", Patient: match.Patient{Last: "Ravenel", First: "Minerva", DOB: "1943-06-19", Sex: "F"}}
	return s, New(k), h, trip
}

func TestAsk(t *testing.T) {
	s, c, h, trip := setup(t)
	es, err := c.Ask(context.Background(), h, trip)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := match.Choose(trip, visit.All("STB", h.Place(), es), h.Place())
	if f == nil {
		t.Fatalf("no visit in %d events", len(es))
	}
	v := f.Visit
	if v.Number != "V100" || v.MRN != "778812" || v.Person.Middle != "Jo" || v.Person.Phone != "713-555-0142" || !v.Person.Private || v.Status != "left" || v.LeftTo != "nursing home" || v.Discharge != "2026-12-22T10:45:00-06:00" {
		t.Fatalf("%+v", v)
	}
	if len(v.Spells) != 2 || v.Spells[0].Kind != "emergency" || v.Spells[1].Kind != "inpatient" || v.Spells[1].From != "2026-12-20T19:00:00-06:00" {
		t.Fatalf("%+v", v.Spells)
	}
	if len(v.Cards) != 2 || v.Cards[0].Kind != "medicare" || v.Cards[0].Member != "1EG4TE5MK73" || v.Cards[1].Kind != "medicare_supplement" {
		t.Fatalf("%+v", v.Cards)
	}
	if s.Tokens != 1 {
		t.Error("signed in", s.Tokens, "times")
	}
	// Only the patient of the trip is asked about. Those who share the name and the day of
	// birth are looked at for visits, and no further.
	for _, a := range s.Asked {
		if strings.Contains(a, "Coverage") && !strings.Contains(a, "patient=p1") {
			t.Error("asked for a stranger's insurance:", a)
		}
	}
}

func TestTrouble(t *testing.T) {
	s, c, h, trip := setup(t)
	ctx := context.Background()
	s.Busy = 1
	_, err := c.Ask(ctx, h, trip)
	var b Busy
	if !errors.As(err, &b) || b.Wait != 2*time.Minute {
		t.Fatal(err)
	}
	s.Forget = true // the token stops working early
	if _, err := c.Ask(ctx, h, trip); err != nil || s.Tokens != 2 {
		t.Fatal(err, s.Tokens)
	}
	s.Elsewhere = "https://evil.example/r4/Patient?from=2"
	if _, err := c.Ask(ctx, h, trip); err == nil || !strings.Contains(err.Error(), "another server") {
		t.Fatal(err)
	}
	s.Elsewhere = ""
	h.FHIR.ClientID = "somebody else"
	if _, err := c.Ask(ctx, h, trip); err == nil || !strings.Contains(err.Error(), "signing in") || strings.Contains(err.Error(), "Ravenel") {
		t.Fatal(err)
	}
	s.Close()
	h.FHIR.ClientID = "loaded-mile"
	if _, err := New(c.Key).Ask(ctx, h, trip); err == nil || strings.Contains(err.Error(), "Ravenel") {
		t.Fatal("an error may not name the patient:", err)
	}
	trip.Patient.DOB = ""
	if es, err := c.Ask(ctx, h, trip); err != nil || es != nil {
		t.Fatal("asked without a birth date")
	}
}

func TestKeyStays(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k.pem")
	a, err := KeyFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := KeyFile(p)
	if err != nil || a.ID != b.ID {
		t.Fatal(err, a.ID, b.ID)
	}
}
