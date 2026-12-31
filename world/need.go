package world

// Need is a patient who can not pay and says so: how many live in the home, and
// what they earn together in a year.
type Need struct {
	Household int
	Income    int64 // cents a year
	Days      int   // after the first letter
}

// The federal poverty guideline of 2026 for the 48 states, in cents: the first
// person of a home, and each one more (https://aspe.hhs.gov/poverty-guidelines).
const (
	povertyFirst = 1_596_000
	povertyMore  = 568_000
)

// Poverty is the income in percent of the guideline, rounded down.
func (n *Need) Poverty() int64 {
	return n.Income * 100 / (povertyFirst + int64(n.Household-1)*povertyMore)
}

// Forgiven is what every agency of this world forgives of a balance: all of it
// up to 200 percent of the guideline, half of it up to 300, and nothing above.
func (n *Need) Forgiven(balance int64) int64 {
	switch p := n.Poverty(); {
	case p <= 200:
		return balance
	case p <= 300:
		return balance / 2
	}
	return 0
}

// NeedOf is whether the patient of a trip asks for help with the bill. Some of
// those who would never have paid do.
func (w *World) NeedOf(t *Trip) *Need {
	if t.CopyOf != nil || t.Key.PatientPays > 0 || t.PaysBeforeMedicaid() {
		return nil
	}
	d := Roll(w.Seed, "need", t.TripID)
	often := 2500
	if t.Added != "" { // so that some are forgiven the bill, and insured by the state afterwards
		often = 6000
	}
	if !d.Chance(often) {
		return nil
	}
	n := &Need{Household: d.Between(1, 6), Days: d.Between(2, 25)}
	n.Income = (povertyFirst + int64(n.Household-1)*povertyMore) * int64(d.Between(0, 380)) / 100 / 100 * 100 // whole dollars
	return n
}
