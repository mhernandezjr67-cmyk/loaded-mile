package care

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/intake/nemsis"
)

var bay = &Agency{AgencyID: "BAY", State: "TX", TimeZone: "America/Chicago", Staff: []Person{{Numbers: []string{"1"}, Name: "Ana Ruiz", Level: "9925007"}, {Numbers: []string{"2"}, Name: "Bo Tan", Level: "9925005"}}}

// chart reads a report with only the elements a test needs.
func chart(t *testing.T, a *Agency, inside string) *Chart {
	t.Helper()
	f, faults, err := nemsis.Read([]byte(`<EMSDataSet><Header><DemographicGroup><dAgency.02>9</dAgency.02></DemographicGroup><PatientCareReport UUID="A"><eRecord><eRecord.01>R1</eRecord.01></eRecord>` + inside + `</PatientCareReport></Header></EMSDataSet>`))
	if err != nil || len(faults) > 0 {
		t.Fatal(err, faults)
	}
	c, err := ReadChart(a, "T1", f.Reports[0])
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *Chart) codes() string {
	out := []string{}
	for _, q := range c.Questions {
		out = append(out, q.Code)
	}
	return strings.Join(out, " ")
}

const who1 = `<ePatient.02>A</ePatient.02><ePatient.03>B</ePatient.03>`
const carried = `<eDisposition.30>4230001</eDisposition.30><eDisposition.21>4221003</eDisposition.21>`

func TestTimesGoIntoTheAgencysOwnClock(t *testing.T) {
	c := chart(t, bay, carried+who1+`<eTimes.09>2026-07-05T04:30:00Z</eTimes.09><eTimes.11>2026-07-05T05:10:00Z</eTimes.11>`)
	if c.Trip.DateOfService != "2026-07-04" || c.Trip.PickupTime != "23:30" || c.Trip.DropoffTime != "00:10" || c.codes() != "" {
		t.Errorf("got %s %s %s %s", c.Trip.DateOfService, c.Trip.PickupTime, c.Trip.DropoffTime, c.codes())
	}
	c = chart(t, bay, carried+who1+`<eTimes.09>2026-07-04T23:30:00-06:00</eTimes.09>`) // winter's offset in summer moves the day
	if c.codes() != "time_offset" || !c.Questions[0].Stops {
		t.Errorf("a wrong offset that moves the day must stop: %v", c.Questions)
	}
	c = chart(t, bay, carried+who1+`<eTimes.09>2026-07-04T13:30:00-06:00</eTimes.09>`)
	if c.codes() != "time_offset" || c.Questions[0].Stops {
		t.Errorf("a wrong offset at noon is only pointed out: %v", c.Questions)
	}
}

func TestCareThatDoesNotCount(t *testing.T) {
	med := func(inside string) string {
		return "<eMedications.MedicationGroup>" + inside + "</eMedications.MedicationGroup>"
	}
	c := chart(t, bay, carried+med(`<eMedications.02>9923001</eMedications.02><eMedications.03>703</eMedications.03><eMedications.04>9927023</eMedications.04><eMedications.09>1</eMedications.09>`)+
		med(`<eMedications.02>9923003</eMedications.02><eMedications.03>1191</eMedications.03>`)+ // before this unit came
		med(`<eMedications.02>9923001</eMedications.02><eMedications.03 PN="8801019">161</eMedications.03>`)+ // refused
		med(`<eMedications.03>296</eMedications.03><eMedications.13>9923003</eMedications.13>`)+ // by another unit
		`<eProcedures.ProcedureGroup><eProcedures.03 PN="8801023">232674004</eProcedures.03></eProcedures.ProcedureGroup>`) // not possible
	if m := c.Trip.Care.Medications; len(m) != 1 || m[0].Name != "Amiodarone (Cordarone)" || m[0].Route != "iv_push" || m[0].DoneBy != "Ana Ruiz" || m[0].FullProtocolDose != nil {
		t.Errorf("medications: %+v", m)
	}
	if len(c.Trip.Care.Procedures) != 0 {
		t.Errorf("a procedure that was not done is on the trip: %+v", c.Trip.Care.Procedures)
	}
}

func TestWhatIsNotKnownStaysOut(t *testing.T) {
	c := chart(t, bay, carried)
	b, _ := json.Marshal(c.Trip)
	x := c.Trip
	if x.Signature != nil || x.PCS != nil || x.Draft != nil || x.NearestAppropriate != nil || x.Patient.FacilityResident != nil || x.Necessity.CannotWalk != nil || x.Mileage.OdometerAtPickup != nil || x.Call.EmergencyLine != nil {
		t.Errorf("something was made up: %s", b)
	}
	if c.codes() != "no_date no_name" {
		t.Errorf("questions: %s", c.codes())
	}
}

func TestSignatures(t *testing.T) {
	sig := func(who, reason, status string) string {
		return "<eOther.SignatureGroup><eOther.12>" + who + "</eOther.12><eOther.13>" + reason + "</eOther.13><eOther.15>" + status + "</eOther.15><eOther.20>Doe</eOther.20></eOther.SignatureGroup>"
	}
	for _, x := range []struct{ name, in, kind, codes string }{
		{"the patient", sig("4512015", "4513005", "4515031"), "patient", ""},
		{"for something else", sig("4512015", "4513001", "4515031"), "", ""},
		{"not signed", sig("4512015", "4513005", "4515019"), "", ""},
		{"somebody else in the patient's place", sig("4512015", "4513005", "4515033"), "", "who_signed"},
		{"crew when the patient could not", sig("4512015", "4513005", "4515023") + sig("4512003", "4513005", "4515031"), "crew", ""},
		{"a doctor's signature on a drug form", sig("4512011", "4513011", "4515031"), "", ""},
	} {
		c := chart(t, bay, carried+`<eTimes.09>2026-07-05T04:30:00Z</eTimes.09><ePatient.02>A</ePatient.02><ePatient.03>B</ePatient.03>`+x.in)
		kind := ""
		if s := c.Trip.Signature; s != nil {
			kind = s.Kind
			if kind == "crew" && (s.WhyPatientCouldNot != "Unconscious" || s.NobodyElseCouldSign != nil || s.FacilityProof != "" || s.AuthorizesBilling != nil) {
				t.Errorf("%s: %+v", x.name, s)
			}
		}
		if kind != x.kind || c.codes() != x.codes {
			t.Errorf("%s: kind %q, questions %q", x.name, kind, c.codes())
		}
	}
}

func TestDeath(t *testing.T) {
	at := `<eTimes.03>2026-07-05T04:30:00Z</eTimes.03>`
	for _, x := range []struct{ name, in, outcome, codes string }{
		{"tried", `<eDisposition.30>4230013</eDisposition.30><eArrest.03>3003005</eArrest.03><eArrest.18>3018003</eArrest.18>`, engine.DiedBeforeLoading, "no_name"},
		{"not tried", `<eDisposition.30>4230013</eDisposition.30><eArrest.03>3003007</eArrest.03><eArrest.18>3018003</eArrest.18>`, "", "when_pronounced"},
		{"old, tried", `<eDisposition.12>4212019</eDisposition.12>`, engine.DiedBeforeLoading, "no_name"},
		{"old, not tried", `<eDisposition.12>4212015</eDisposition.12>`, "", "when_pronounced"},
		{"old, carried", `<eDisposition.12>4212017</eDisposition.12>`, "", "body_carried"},
	} {
		if c := chart(t, bay, at+x.in); c.Trip.Outcome != x.outcome || c.codes() != x.codes {
			t.Errorf("%s: outcome %q, questions %q", x.name, c.Trip.Outcome, c.codes())
		}
	}
}

func TestMiles(t *testing.T) {
	for _, x := range []struct{ a, b, codes, miles string }{{"100.2", "112.7", "", "12.5"}, {"112", "100", "miles", ""}, {"0", "0", "miles", ""}, {"0", "9.45", "", "9.45"}, {"1", "900", "miles", ""}, {"1e3", "5", "miles", ""}, {"-4", "5", "miles", ""}} {
		c := chart(t, bay, carried+`<eTimes.09>2026-07-05T04:30:00Z</eTimes.09><ePatient.02>A</ePatient.02><ePatient.03>B</ePatient.03><eResponse.20>`+x.a+`</eResponse.20><eResponse.21>`+x.b+`</eResponse.21>`)
		miles := ""
		if m := c.Trip.Mileage; m.OdometerAtPickup != nil {
			miles = (*m.OdometerAtDestination - *m.OdometerAtPickup).String()
		}
		if c.codes() != x.codes || miles != x.miles {
			t.Errorf("%s to %s: %q miles, questions %q", x.a, x.b, miles, c.codes())
		}
	}
}

// TestOfficialSamples reads every sample report of the NEMSIS project, when its
// folder is named by NEMSIS_SAMPLES. They are random values that fit the schema.
func TestOfficialSamples(t *testing.T) {
	dir := os.Getenv("NEMSIS_SAMPLES")
	if dir == "" {
		t.Skip("NEMSIS_SAMPLES is not set")
	}
	files, reports := 0, 0
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(p, ".xml") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b[:min(len(b), 4000)]), "<EMSDataSet") {
			return err
		}
		f, faults, err := nemsis.Read(b)
		if err != nil || len(faults) > 0 {
			t.Errorf("%s: %v %v", p, faults, err)
			return nil
		}
		files++
		for _, r := range f.Reports {
			c, err := ReadChart(bay, "T", r)
			if err != nil {
				t.Errorf("%s: %v", p, err)
				continue
			}
			raw, _ := json.Marshal(c.Trip)
			var back engine.Trip
			if err := json.Unmarshal(raw, &back); err != nil { // claims reads it the same way
				t.Errorf("%s: claims can not read it: %v", p, err)
			}
			AsCharting(c, r.Root, bay.TimeZone)
			reports++
		}
		return nil
	})
	if err != nil || files == 0 {
		t.Fatalf("%d files, %v", files, err)
	}
	t.Logf("%d files, %d reports", files, reports)
}

func FuzzRead(f *testing.F) {
	f.Add([]byte(`<EMSDataSet><Header><PatientCareReport UUID="A"><eRecord.01>R1</eRecord.01><eTimes.09>2026-07-05T04:30:00Z</eTimes.09><ePatient.17>1950</ePatient.17><eResponse.20>1</eResponse.20><eResponse.21>x</eResponse.21></PatientCareReport></Header></EMSDataSet>`))
	f.Add([]byte(`<EMSDataSet><Header><PatientCareReport><eRecord.01>R1</eRecord.01>` + carried + `<ePayment.02>9922005</ePayment.02><ePayment.03>2</ePayment.03><eScene.19>7</eScene.19><eDisposition.07>1</eDisposition.07><eDisposition.01>x</eDisposition.01><eCustomResults.ResultsGroup><eCustomResults.01>4</eCustomResults.01><eCustomResults.02>m</eCustomResults.02></eCustomResults.ResultsGroup></PatientCareReport></Header></EMSDataSet>`))
	a := *bay
	a.Places = []Place{{Name: "x", Kind: "hospital"}}
	a.Custom = map[string]string{"charted_miles": "m", "pcs_received_date": "m"}
	f.Fuzz(func(t *testing.T, b []byte) {
		x, _, err := nemsis.Read(nemsis.Blank(b))
		if err != nil || x == nil {
			return
		}
		for _, r := range x.Reports {
			c, err := ReadChart(&a, "T", r)
			if err != nil {
				t.Fatal(err)
			}
			AsCharting(c, r.Root, a.TimeZone)
		}
	})
}
