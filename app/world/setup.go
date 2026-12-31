// Package world is everything outside the program, all of it made up: patients,
// ambulance crews, a clearinghouse, payers, a bank and a billing office. It runs
// apart from the program, keeps its own records and shares no code with the
// program's books, so its records can be held against them afterwards.
package world

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/claims/paper"
)

func ptr[T any](v T) *T { return &v }

// Key is the made-up key of a made-up person at one agency.
func Key(agency, who string) string { return "made-up-key-" + agency + "-" + who }

func hashed(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// Biller answers questions and approves appeals. Approver decides about money.
const (
	Biller   = "Bea Biller"
	Approver = "Avery Approver"
)

var agencies = []struct{ id, name, npi, tax, street, zip, phone string }{
	{"BAY", "Bayline EMS (made up)", "9000000015", "00-1234567", "12 Dock St", "77089-0001", "555-010-0142"},
	{"CFA", "Cedar Fork Fire and EMS (made up)", "9000000023", "00-2345678", "40 Station Rd", "77511-0001", "555-010-0177"},
	{"NLM", "Northline Medical Transport (made up)", "9000000031", "00-3456789", "800 Yard Ln", "77060-0001", "555-010-0199"},
}

const (
	oaMedicare   = "T0001"
	oaMedicaid   = "T0002"
	oaAdvantage  = "T0003"
	oaCommercial = "T0004"
	oaUnion      = "T0005"
	oaSupplement = "T0006"
	oaStar       = "T0007" // a health plan that runs Texas Medicaid for its members
)

const crewsEach = 5

var (
	crewFirst = []string{"Jude", "Tilda", "Rosa", "Seth", "Ngozi", "Emil"}
	crewLast  = []string{"Okafor", "Lindqvist", "Amador", "Pruitt"}
)

func crewID(agency string, i int) string { return fmt.Sprintf("%s-%d", agency, 101+i) }

// Setup writes the made-up agencies the program starts with.
func Setup() *parts.Setup {
	s := &parts.Setup{MadeUp: true, Sender: parts.Sender{ID: "LOADEDMILE", Name: "LOADED MILE BILLING", ContactName: "TEST DESK", ContactPhone: "5550100100"}}
	for _, a := range agencies {
		g := parts.Agency{AgencyID: a.id, Phone: a.phone, Timezone: "America/Chicago", PaperSigner: paper.Signer{SignatureOnFile: true, NameOnForm: "EMS OF " + a.id}, FormAssigns: true, FormReleases: true,
			Billing: engine.Agency{AgencyID: a.id, Name: a.name, NPI: a.npi, TaxID: a.tax, Address: engine.Address{Street: a.street, City: "Houston", State: "TX", Zip: a.zip},
				InstitutionBased: ptr(false), AcceptsAssignment: ptr(true),
				ALSProcedures: []string{"IV, insertion", "ECG, 12 lead", "ECG, monitoring", "Cardiac monitoring", "endotracheal_intubation"},
				BLSProcedures: []string{"Splinting, general", "Oxygen via mask", "Oxygen via cannula", "Bandage", "Vital signs, NOS", "Moving patient to stretcher"},
				PricesCents:   map[string]int64{"A0425": 2200, "A0426": 110000, "A0427": 165000, "A0428": 87500, "A0429": 115000, "A0433": 195000, "A0434": 230000}},
			HomeReason: "near_family",
			ALSCalls:   []string{"2301021", "2301013", "2301025", "2301041", "2301067", "2301077", "2301085", "2301027"},
			People: []parts.Person{{Name: Biller, Email: "biller-" + a.id + "@example.com", May: []string{"answer", "appeal"}, KeyHash: hashed(Key(a.id, "biller"))},
				{Name: Approver, Email: "approver-" + a.id + "@example.com", May: []string{"answer", "appeal", "refund", "write_off"}, KeyHash: hashed(Key(a.id, "approver"))}},
		}
		yes, no := ptr(true), ptr(false)
		g.Payers = []parts.Payer{
			{PayerID: "MCR", Name: "Medicare Part B", Kind: engine.Medicare, OfficeAllyID: oaMedicare, RemitIDs: []string{"R0001"}, PayDays: 30, AppealDays: 120, FilingDays: 365, DisputeDays: 40},
			{PayerID: "MCD", Name: "Texas Medicaid", Kind: engine.TexasMedicaid, OfficeAllyID: oaMedicaid, RemitIDs: []string{"R0002"}, PayDays: 30, AppealDays: 120, FilingDays: 95, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 120,
				PaperAddress: &paper.Address{Name: "Texas Medicaid", Street: "200 Pretend Way", City: "Austin", State: "TX", Zip: "787010002"}},
			{PayerID: "ADV", Name: "Live Oak Advantage", Kind: engine.MedicareAdvantage, OfficeAllyID: oaAdvantage, RemitIDs: []string{"R0003"}, PayDays: 30, AppealDays: 60, FilingDays: 365, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 180,
				InNetwork: yes, AuthNonEmergency: yes, PCSNonEmergency: yes, ContractID: "ADV-2026", MedicareBps: 11000, FilingCode: "16"},
			{PayerID: "GPH", Name: "Gulf Prairie Health", Kind: engine.Commercial, OfficeAllyID: oaCommercial, RemitIDs: []string{"R0004"}, PayDays: 30, AppealDays: 180, FilingDays: 180, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 180,
				InNetwork: yes, AuthNonEmergency: yes, PCSNonEmergency: no, ContractID: "GPH-2026", PercentBps: 6000, FilingCode: "CI"},
			{PayerID: "UNI", Name: "Harbor Union Plan", Kind: engine.Commercial, OfficeAllyID: oaUnion, RemitIDs: []string{"R0005"}, PayDays: 30, AppealDays: 180, FilingDays: 365, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 180,
				InNetwork: yes, ContractID: "UNI-2026", PercentBps: 7000, FilingCode: "CI"}, // nobody wrote down what it wants for planned rides
			{PayerID: "SUP", Name: "Pelican Medicare Supplement", Kind: engine.MedicareSupp, OfficeAllyID: oaSupplement, RemitIDs: []string{"R0006"}, PayDays: 30, AppealDays: 180, FilingDays: 365, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 180,
				InNetwork: yes, AuthNonEmergency: no, PCSNonEmergency: no, ContractID: "SUP-2026", FilingCode: "CI"},
			{PayerID: "STR", Name: "Coastal Star Plan", Kind: engine.OtherMedicaid, OfficeAllyID: oaStar, RemitIDs: []string{"R0007"}, PayDays: 30, AppealDays: 120, FilingDays: 95, DisputeDays: 40, AcceptsReplacement: true, CorrectionDays: 120,
				TexasPlan: yes, PercentBps: 5500},
		}
		if a.id == "CFA" { // and this one never wrote down what the supplement plan wants
			g.Payers[5].ContractID = ""
		}
		if a.id == "NLM" { // Texas Medicaid takes this agency's replacements only on paper
			g.Payers[1].AcceptsReplacement = false
		}
		for i := range 2 * crewsEach { // a paramedic and an EMT on every ambulance
			level, no := "paramedic", "P"
			if i%2 == 1 {
				level, no = "emt", "E"
			}
			g.Crew = append(g.Crew, parts.Crew{UserID: crewID(a.id, i), Name: crewFirst[i%len(crewFirst)] + " " + crewLast[i/len(crewFirst)], Level: level,
				BirthDate: fmt.Sprintf("%d-0%d-15", 1975+i, 1+i%9), CertNumber: fmt.Sprintf("%s-%s-%03d", no, a.id, i+1), CertFrom: "2024-01-01", CertTo: "2029-12-31"})
		}
		for i, p := range []struct{ kind, name, street, zip string }{
			{"hospital", "St. Brendan Medical Center", "4100 Heron Bay Ln", "77030"}, {"hospital", "Lakeshore General Hospital", "900 Cutwater Dr", "77058"}, {"hospital", "Mercy Pointe Hospital", "15 Bluebonnet Sq", "77004"},
			{"dialysis_center", "Clearwater Dialysis Center", "88 Kestrel Way", "77037"}, {"dialysis_center", "Tidewater Kidney Center", "310 Marsh Rd", "77089"},
			{"skilled_nursing", "Ridgeline Skilled Nursing", "720 Juniper Pass", "77060"}, {"skilled_nursing", "Willow Bend Skilled Nursing", "55 Larkspur Ct", "77036"},
		} {
			g.Places = append(g.Places, parts.Place{PlaceID: fmt.Sprintf("PLC-%s-%d", a.id, i+1), Kind: p.kind, Name: p.name, Address: engine.Address{Street: p.street, City: "Houston", State: "TX", Zip: p.zip}})
		}
		// Every agency in town takes people to this one, and they all call it the same.
		g.Places = append(g.Places, parts.Place{PlaceID: "PLC-SHARED-CLINIC", Kind: "physician_office", Name: "Gulf Heron Clinic", Address: engine.Address{Street: "2 Heron Bay Ln", City: "Houston", State: "TX", Zip: "77030"}})
		s.Agencies = append(s.Agencies, g)
	}
	return s
}
