package world

import "testing"

// A claim for a whole Texas Medicaid day must be paid as the sum of its trips,
// each with its own miles and authorization, and booked to each trip.
func TestWholeDayClaim(t *testing.T) {
	w := Make(1, 20000)
	tried := 0
	for _, a := range w.Agencies {
		byDay := map[string][]*Trip{}
		for _, x := range w.Of(a.AgencyID) {
			if x.CopyOf == nil && x.transported() && x.Key.Payable && len(x.Covers) == 1 && x.Covers[0].Payer.Kind == "texas_medicaid" && len(x.Flaws) == 0 {
				k := x.Patient.PatientID + x.Date
				byDay[k] = append(byDay[k], x)
			}
		}
		for _, k := range sorted(byDay) {
			day := byDay[k]
			if len(day) < 2 {
				continue
			}
			clean := true
			for _, x := range day {
				clean = clean && w.trick(x, x.Covers[0].Payer) == ""
			}
			if !clean {
				continue
			}
			h := w.Open(a.AgencyID, day[0].Date)
			c := h.Truth(day[0], 0, "DAY1", nil)
			c.auths, c.zips = map[int]string{}, map[int]string{}
			for _, x := range day[1:] {
				o := h.Truth(x, 0, "DAY1", nil)
				at := len(c.Lines)
				c.auths[at], c.zips[at] = o.Auth, o.PickupZip
				c.Lines, c.Total = append(c.Lines, o.Lines...), c.Total+o.Total
			}
			if n := len(c.rides()); n != len(day) {
				t.Fatalf("%s: %d rides on the claim of %d trips", k, n, len(day))
			}
			if s := h.take(day[0].Covers[0].Payer, c); s.refused {
				t.Fatalf("%s: refused with %s", k, s.verdict)
			}
			h.Until(AddDays(day[0].Date, 90))
			for _, x := range day {
				if got, want := h.Got[x.TripID+"|TXMEDICAID"], x.Key.Due[0].Cents; got != want {
					t.Errorf("%s: got %d, and the key says %d", x.TripID, got, want)
				}
			}
			// The same trips again are a duplicate.
			again := *c
			again.ClaimID = "DAY2"
			h.take(day[0].Covers[0].Payer, &again)
			h.Until(AddDays(h.Day, 90))
			if h.Log["denied_duplicate"] != 1 {
				t.Errorf("%s: a second claim for the same day was not denied", k)
			}
			if tried++; tried == 40 {
				return
			}
		}
	}
	if tried < 10 {
		t.Fatalf("only %d days tried", tried)
	}
}
