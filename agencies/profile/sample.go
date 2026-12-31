package profile

import "fmt"

// Sample is a made-up agency without a mistake. n makes its numbers differ from another's.
func Sample(id string, n int) *Profile {
	yes, no := true, false
	npi := ""
	for d := range 10 {
		if s := fmt.Sprintf("9%08d%d", n, d); GoodNPI(s) {
			npi = s
		}
	}
	p := &Profile{AgencyID: id, Name: fmt.Sprintf("Sample EMS %d (made up)", n), NPI: npi, TaxID: fmt.Sprintf("00-%07d", n), TimeZone: "America/Chicago", Phone: "555-010-0142",
		Address: Address{fmt.Sprintf("%d Dock Street", 10+n), "Tyler", "TX", "75701-0001"}, Contact: Contact{"Pat Example", "pat@agency.example.com", "555-010-0143"},
		License: fmt.Sprintf("TX-%06d", n), StateNumbers: []string{fmt.Sprintf("%06d", 900000+n)}, MedicareNumber: fmt.Sprintf("MADEUP%03d", n), FirstDay: "2027-01-01", AcceptsAssignment: true,
		ALSProcedures: []string{"IV, insertion", "ECG, 12 lead", "Cardiac monitoring"}, BLSProcedures: []string{"Splinting, general", "Oxygen via mask", "Bandage"}, ALSCalls: []string{"2301021", "2301013"},
		PricesCents: map[string]int64{"A0425": 2200, "A0426": 110000, "A0427": 165000, "A0428": 87500, "A0429": 115000, "A0433": 195000, "A0434": 230000},
		FormAssigns: true, FormReleases: true, HomeReason: "near_family", Fee: Fee{PercentBps: 700}}
	p.Payers = []Payer{
		{PayerID: "MCR", Name: "Medicare Part B", Kind: "medicare", OfficeAllyID: "T0001", RemitIDs: []string{"R0001"}, PayDays: 30, AppealDays: 120, FilingDays: 365, DisputeDays: 40},
		{PayerID: "MCD", Name: "Texas Medicaid", Kind: "texas_medicaid", OfficeAllyID: "T0002", RemitIDs: []string{"R0002"}, PayDays: 30, AppealDays: 120, FilingDays: 95, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 120},
		{PayerID: "GPH", Name: "Gulf Prairie Health", Kind: "commercial", OfficeAllyID: "T0004", RemitIDs: []string{"R0004"}, PayDays: 30, AppealDays: 180, FilingDays: 180, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 180,
			InNetwork: &yes, AuthNonEmergency: &yes, PCSNonEmergency: &no, ContractID: "GPH-2026", PercentBps: 6000, FilingCode: "CI", Fax: "555-010-0111", Mail: []string{"Appeals", "PO Box 1", "Dallas, TX 75201"}},
	}
	p.Crew = []Person{{UserID: id + "-101", Name: "Jude Okafor", Level: "paramedic", BirthDate: "1980-01-15", CertNumber: "P-001", CertFrom: "2024-01-01", CertTo: "2029-12-31"}, {UserID: id + "-102", Name: "Tilda Amador", Level: "emt", BirthDate: "1985-02-15", CertNumber: "E-002", CertFrom: "2024-01-01", CertTo: "2029-12-31"}}
	p.Places = []Place{{PlaceID: "PLC-" + id + "-1", Kind: "hospital", Name: "St. Brendan Medical Center", Address: Address{"4100 Heron Bay Lane", "Tyler", "TX", "75701"}}}
	return p
}
