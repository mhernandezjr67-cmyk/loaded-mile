package match

import "testing"

func book() *Book {
	p := func(n, d string) Patient { return Patient{Name: n, DOB: d} }
	return &Book{
		Agencies: []Agency{{"BAY", "Bayline EMS"}, {"CFA", "Cedar Fork Fire & EMS"}},
		Trips: []Trip{
			{AgencyID: "BAY", TripID: "T1", ClaimID: "LM20417733", Patient: p("Ashcombe, Lorena", "1951-02-03"), ServiceDate: "2026-10-01", MemberID: "0AB12345678", Payer: "Gulfstar Advantage"},
			{AgencyID: "BAY", TripID: "T2", ClaimID: "LM20417739", Patient: p("Ashcombe, Loretta", "1951-02-03"), ServiceDate: "2026-10-01", MemberID: "0CD87654321", Payer: "Gulfstar Advantage"},
			{AgencyID: "CFA", TripID: "T3", ClaimID: "LM55500011", Patient: p("Tremaine, Walter", "1941-03-08"), ServiceDate: "2026-09-09", Payer: "Meridian Health Plan"},
			{AgencyID: "CFA", TripID: "T4", ClaimID: "LM55500022", Patient: p("Tremaine, Walter", "1968-08-03"), ServiceDate: "2026-09-09", Payer: "Meridian Health Plan"},
			{AgencyID: "BAY", TripID: "T5", ClaimID: "LM70000001", Patient: p("Jessup, Otis", "1948-03-09"), ServiceDate: "2026-11-02", Origin: "Willow Bend Nursing & Rehab", Destination: "St. Brendan Medical Center"},
			{AgencyID: "BAY", TripID: "T6", ClaimID: "LM70000002", Patient: p("Jessup, Otis", "1948-03-09"), ServiceDate: "2026-11-02", Origin: "St. Brendan Medical Center", Destination: "Willow Bend Nursing & Rehab"},
		},
	}
}

func TestFind(t *testing.T) {
	for _, c := range []struct {
		what         string
		c            Clues
		status, trip string
	}{
		{"claim and name", Clues{ClaimID: "LM20417733", Name: "Ashcombe, Lorena"}, "trip", "T1"},
		{"the letter O for a zero", Clues{ClaimID: "LM2O417733", Name: "Ashcombe, Lorena"}, "trip", "T1"},
		{"twins told apart by name", Clues{Name: "Ashcombe, Loretta", DOB: "1951-02-03", Service: "2026-10-01"}, "trip", "T2"},
		{"father and son, no birth date", Clues{Name: "Tremaine, Walter", Service: "2026-09-09"}, "unsure", ""},
		{"father and son, birth date", Clues{Name: "Tremaine, Walter", DOB: "1968-08-03", Service: "2026-09-09"}, "trip", "T4"},
		{"there and back in one day", Clues{Name: "Jessup, Otis", DOB: "1948-03-09", Service: "2026-11-02"}, "patient", ""},
		{"there and back, direction given", Clues{Name: "Jessup, Otis", DOB: "1948-03-09", Service: "2026-11-02", Origin: "St. Brendan Medical Center", Dest: "Willow Bend Nursing & Rehab"}, "trip", "T6"},
		{"a name alone", Clues{Name: "Ashcombe, Lorena"}, "none", ""},
		{"nobody we know", Clues{Name: "Zellweger, Ambrose", DOB: "1950-04-17"}, "none", ""},
		{"another agency's mailbox", Clues{ClaimID: "LM20417733", Name: "Ashcombe, Lorena", AgencyID: "CFA"}, "unsure", ""},
	} {
		r := book().Find(c.c)
		if r.Status != c.status || c.trip != "" && (r.Trip == nil || r.Trip.TripID != c.trip) {
			id := ""
			if r.Trip != nil {
				id = r.Trip.TripID
			}
			t.Errorf("%s: got %s %s, want %s %s", c.what, r.Status, id, c.status, c.trip)
		}
	}
	// A claim number and a name that belong to different people never match clean.
	if r := book().Find(Clues{ClaimID: "LM20417733", Name: "Jessup, Otis"}); r.Status == "trip" && len(r.Differs) == 0 {
		t.Error("a claim of one patient was tied to the name of another")
	}
}
