package world

// Trouble is something that happens to a patient after the bill came, and that
// stops the bill for a while or for good.
type Trouble struct {
	Kind   string // dispute, bankruptcy, death
	Reason string // of a dispute
	Days   int    // after the first letter
}

// TroubleOf is what happens to the patient of a trip once the first letter is
// there. The answer key does not change: a bill that was right stays right, an
// estate or a patient whose case was dismissed pays what would have been paid,
// and only a bill nobody would have paid is forgiven.
func (w *World) TroubleOf(t *Trip) *Trouble {
	if t.CopyOf != nil || t.Added != "" || t.Key.PatientOwes == 0 || w.NeedOf(t) != nil {
		return nil
	}
	d := Roll(w.Seed, "trouble", t.TripID)
	switch n := d.N(1000); {
	case n < 50:
		return &Trouble{"dispute", []string{"not_me", "already_paid", "insurance_should_pay", "wrong_amount", "did_not_happen", "other"}[d.N(6)], d.Between(0, 14)}
	case n < 70:
		return &Trouble{Kind: "bankruptcy", Days: d.Between(1, 25)}
	case n < 95:
		return &Trouble{Kind: "death", Days: d.Between(1, 25)}
	}
	return nil
}
