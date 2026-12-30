package engine_test

import (
	"fmt"
	"slices"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

// month files one month of trips for one agency. als is how many of them are ALS.
func month(t *testing.T, b *engine.Book, who, ym string, trips, als int, change func(n int, i *sample.Item)) {
	t.Helper()
	var items []sample.Item
	for n := range trips {
		id := fmt.Sprintf("%s-%s-%03d", who, ym, n)
		i := sample.Emergency(id)
		on := engine.Date(fmt.Sprintf("%s-%02d", ym, 1+n%28))
		i.Trip.AgencyID, i.Claim.AgencyID, i.Note.AgencyID = who, who, who
		i.Trip.DateOfService, i.Claim.DateOfService = on, on
		i.Claim.Patient.FirstName = id // everyone is a different patient
		i.Claim.Payer.MemberID = id
		i.Note.Narrative = fmt.Sprintf("Call number %s was different from every other call that day.", id)
		i.Claim.Ambulance.Miles = engine.Quantity(5000 + 100*int64(n%50) + 100)
		if n >= als {
			i.Claim.Lines[0].HCPCS = "A0429"
		}
		if change != nil {
			change(n, &i)
		}
		items = append(items, i)
	}
	in := sample.Input(items...)
	in.Agencies[0].AgencyID = who
	must[engine.HistoryOut](t)(b.HistoryLoad(in))
}

func pattern(t *testing.T, b *engine.Book, who, ym string) engine.AgencyPattern {
	t.Helper()
	return must[engine.PatternsOut](t)(b.Patterns(engine.PatternsIn{AgencyID: who, Month: ym})).Agencies[0]
}

func flags(p engine.AgencyPattern) []string {
	out := []string{}
	for _, f := range p.Flags {
		out = append(out, f.Measure)
	}
	return out
}

func TestSteadyAgencyRaisesNoFlag(t *testing.T) {
	b := empty(t)
	for m, als := range []int{48, 52, 50, 47, 53, 49, 51, 54} {
		month(t, b, "BAY", fmt.Sprintf("2026-%02d", m+1), 100, als, nil)
	}
	if f := flags(pattern(t, b, "BAY", "2026-08")); len(f) != 0 {
		t.Errorf("an ordinary month was flagged: %v", f)
	}
}

func TestJumpInALSIsFlaggedAgainstTheAgencysOwnPast(t *testing.T) {
	b := staffed(t)
	for m := 1; m <= 6; m++ {
		ym := fmt.Sprintf("2026-%02d", m)
		month(t, b, "BAY", ym, 100, 50, nil)
		month(t, b, "ELM", ym, 100, 80, nil) // always high, so 80 is normal here
	}
	month(t, b, "BAY", "2026-07", 100, 80, nil)
	month(t, b, "ELM", "2026-07", 100, 80, nil)
	bay := pattern(t, b, "BAY", "2026-07")
	if !slices.Equal(flags(bay), []string{"als_share"}) || bay.Flags[0].Usual != 50 || bay.Flags[0].ThisMonth != 80 || len(bay.Flags[0].Claims) != 80 {
		t.Errorf("50%% to 80%% should be one flag naming the 80 claims: %+v", bay.Flags)
	}
	if f := flags(pattern(t, b, "ELM", "2026-07")); len(f) != 0 {
		t.Errorf("80%% is this agency's own normal, so nothing should show: %v", f)
	}

	// A person answers it, and the answer stays with the flag.
	in := engine.PatternAnswerIn{FlagID: bay.Flags[0].FlagID, Explanation: "Two new paramedic crews began on the 1st.", Action: "none needed"}
	_, err := b.PatternAnswer(in)
	refused(t, err, "a person must do this")
	in.Signer = sample.Sign("maria")
	must[engine.Flag](t)(b.PatternAnswer(in))
	if f := pattern(t, b, "BAY", "2026-07").Flags[0]; f.Answer == nil || f.Answer.By != "maria" {
		t.Errorf("the answer was lost: %+v", f)
	}
	if n := len(must[engine.LogOut](t)(b.Log(engine.LogIn{Action: "pattern_flagged"})).Entries); n != 1 {
		t.Errorf("one flag was logged %d times", n)
	}
}

// Five points a month never looks sudden. Against the first months it does.
func TestSlowClimbIsFlagged(t *testing.T) {
	b := empty(t)
	for m := range 12 {
		month(t, b, "BAY", fmt.Sprintf("2026-%02d", m+1), 100, 30+4*m, nil)
	}
	p := pattern(t, b, "BAY", "2026-12")
	if !slices.Contains(flags(p), "als_share") || p.Flags[0].Compared != "its first months on file" {
		t.Errorf("30%% to 74%% over a year was missed: %+v", p.Flags)
	}
}

func TestTooLittleHistorySaysSo(t *testing.T) {
	b := empty(t)
	month(t, b, "BAY", "2026-01", 100, 10, nil)
	month(t, b, "BAY", "2026-02", 100, 90, nil)
	p := pattern(t, b, "BAY", "2026-02")
	if len(p.Flags) != 0 || p.Measured[0].Result != "not_enough_history" {
		t.Errorf("one earlier month is not enough to judge by: %+v", p.Measured[0])
	}
}

// Every measure must be able to raise its own flag.
func TestEachMeasureCanBeFlagged(t *testing.T) {
	calm := func(n int, i *sample.Item) {
		i.Trip.PCS = &engine.PCS{SignerName: fmt.Sprintf("Dr. Number %d", n%20)}
		i.Trip.Origin.Kind, i.Trip.Origin.Name, i.Claim.Lines[0].Modifiers = "hospital", fmt.Sprintf("Hospital %d", n%10), []string{"HH"}
	}
	for want, now := range map[string]func(n int, i *sample.Item){
		"emergency_share": func(n int, i *sample.Item) { calm(n, i) },
		"highest_levels_share": func(n int, i *sample.Item) {
			calm(n, i)
			if n < 40 {
				i.Claim.Lines[0].HCPCS = "A0433"
			}
		},
		"unlikely_level_share": func(n int, i *sample.Item) {
			calm(n, i)
			if n < 40 {
				i.Claim.Lines[0].Modifiers = []string{"RP"}
			}
		},
		"average_miles":       func(n int, i *sample.Item) { calm(n, i); i.Claim.Ambulance.Miles += 9000 },
		"whole_mile_share":    func(n int, i *sample.Item) { calm(n, i); i.Claim.Ambulance.Miles = engine.Quantity(1000 * (5 + n%5)) },
		"trips_per_patient":   func(n int, i *sample.Item) { calm(n, i); i.Claim.Patient.FirstName = fmt.Sprint(n % 25) },
		"dialysis_share":      func(n int, i *sample.Item) { calm(n, i); i.Claim.Lines[0].Modifiers = []string{"HJ"} },
		"crew_signed_share":   func(n int, i *sample.Item) { calm(n, i); i.Trip.Signature = &engine.Signature{Kind: "crew"} },
		"one_certifier_share": func(n int, i *sample.Item) { calm(n, i); i.Trip.PCS.SignerName = "Dr. Always" },
		"one_pickup_share":    func(n int, i *sample.Item) { calm(n, i); i.Trip.Origin.Name = "Hospital 1" },
		"repeated_story_share": func(n int, i *sample.Item) {
			calm(n, i)
			i.Note.Narrative = "Patient found in bed, bed confined, moved by draw sheet to stretcher."
		},
		"bed_confined_share": func(n int, i *sample.Item) {
			calm(n, i)
			i.Trip.Necessity.CannotGetUpAlone, i.Trip.Necessity.CannotWalk, i.Trip.Necessity.CannotSit = sample.Yes(), sample.Yes(), sample.Yes()
		},
	} {
		t.Run(want, func(t *testing.T) {
			b := empty(t)
			quiet := calm
			if want == "emergency_share" || want == "bed_confined_share" {
				quiet = func(n int, i *sample.Item) {
					calm(n, i)
					if n%2 == 0 || want == "bed_confined_share" {
						i.Claim.Lines[0].HCPCS = "A0428"
					}
				}
			}
			for m := 1; m <= 4; m++ {
				month(t, b, "BAY", fmt.Sprintf("2026-%02d", m), 100, 50, quiet)
			}
			month(t, b, "BAY", "2026-05", 100, 50, func(n int, i *sample.Item) {
				now(n, i)
				if want == "bed_confined_share" {
					i.Claim.Lines[0].HCPCS = "A0428"
				}
			})
			if f := flags(pattern(t, b, "BAY", "2026-05")); !slices.Contains(f, want) {
				t.Errorf("%s was not flagged, only %v", want, f)
			}
		})
	}
}
