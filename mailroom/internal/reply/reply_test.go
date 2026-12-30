package reply

import (
	"strings"
	"testing"

	"loadedmile/mailroom/internal/match"
)

func TestOnlyWhatWasAsked(t *testing.T) {
	trip := &match.Trip{AgencyID: "BAY", TripID: "T1", Patient: match.Patient{Name: "Jessup, Otis", DOB: "1948-03-09"}, ServiceDate: "2026-11-02", MemberID: "0AB12345678",
		Records: []match.Record{{Type: "patient_care_report", File: "a.pdf"}, {Type: "itemized_bill", File: "b.pdf"}, {Type: "ecg_strips", File: "c.pdf"}}}
	d := Write("d-1", "Gulfstar Advantage", "RR-1", "2027-01-05", "2026-12-30", trip, "Bayline EMS", []Ask{{"patient_care_report", "run report"}, {"mileage_log", "mileage log"}}, nil)
	if len(d.Enclosures) != 1 || d.Enclosures[0].File != "a.pdf" {
		t.Errorf("enclosures %+v", d.Enclosures)
	}
	if len(d.NotOnFile) != 1 || len(d.OnFileNotAsked) != 2 {
		t.Errorf("not on file %v, not asked %v", d.NotOnFile, d.OnFileNotAsked)
	}
	for _, s := range []string{"Itemized", "ECG", "b.pdf", "1948", "0AB12345678"} {
		if strings.Contains(d.Letter, s) {
			t.Errorf("the letter gives away %q, which was not asked for:\n%s", s, d.Letter)
		}
	}
	if d = Write("d-1", "x", "", "", "2026-12-30", trip, "Bayline EMS", []Ask{{"", "vehicle history"}, {"ecg_strips", "EKG"}}, nil); d.Status != "hold" {
		t.Error("an item nobody recognized must hold the reply")
	}
}
