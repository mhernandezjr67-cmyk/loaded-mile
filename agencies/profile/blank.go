package profile

// Blank is where a new agency starts: what is the same for nearly every agency in Texas.
func Blank() *Profile {
	return &Profile{TimeZone: "America/Chicago", Address: Address{State: "TX"}, AcceptsAssignment: true, FormAssigns: true, FormReleases: true, PricesCents: map[string]int64{}, Fee: Fee{PercentBps: 700},
		ALSProcedures: []string{"IV, insertion", "ECG, 12 lead", "ECG, monitoring", "Cardiac monitoring", "endotracheal_intubation"},
		BLSProcedures: []string{"Splinting, general", "Oxygen via mask", "Oxygen via cannula", "Bandage", "Vital signs, NOS", "Moving patient to stretcher"},
		Payers: []Payer{
			{PayerID: "MCR", Name: "Medicare Part B", Kind: "medicare", PayDays: 30, AppealDays: 120, FilingDays: 365, DisputeDays: 40},
			{PayerID: "MCD", Name: "Texas Medicaid", Kind: "texas_medicaid", PayDays: 30, AppealDays: 120, FilingDays: 95, CorrectionDays: 120, DisputeDays: 40, AcceptsReplacement: true}}}
}
