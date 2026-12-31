package world

// Payer is one made-up insurer, or the made-up office of a public program.
type Payer struct {
	PayerID     string // our name for it
	Name        string
	Kind        string // medicare, medicare_advantage, texas_medicaid, commercial, medicare_supplement, auto_no_fault, workers_comp
	ClearingID  string // the number on claim files
	RemitID     string // the number on payment files
	FilingCode  string
	FilingDays  int // 0: one calendar year (Medicare)
	AppealDays  int
	DisputeDays int  // to argue about a takeback
	Replacement bool // takes a corrected claim as a replacement
	AuthNeeded  bool // for non-emergency trips
	PCSNeeded   bool // wants a physician certification for non-emergency trips
	Method      string
	PercentBps  int64            // percent_of_charge
	RateBps     int64            // fee_schedule as a share of Medicare's urban fee
	Rates       map[string]int64 // fee_schedule
	Coinsurance int64
	Copay       int64  // flat
	Lag         [2]int // days from receipt to decision
	Payday      int    // weekday
	Trouble     trouble
}

// trouble is how often a payer does something wrong or awkward, in 10,000ths of its claims.
type trouble struct{ late, lost, denial, short, downcode, takeback, double, refuse int }

// Texas says whether the payer follows Texas Medicaid's rules and fees: the state
// itself, or a health plan that runs it.
func (p *Payer) Texas() bool { return p.Kind == "texas_medicaid" || p.Kind == "medicaid_plan" }

// OutKind is the payer's kind in the words the other parts use.
func (p *Payer) OutKind() string {
	if p.Kind == "medicaid_plan" {
		return "other_medicaid"
	}
	return p.Kind
}

// Payers in a fixed order.
func makePayers() []*Payer {
	ps := []*Payer{
		{PayerID: "MEDICARE", Name: "Medicare", Kind: "medicare", ClearingID: "WMCTX", RemitID: "1990000001", FilingCode: "MB", AppealDays: 120, DisputeDays: 120, AuthNeeded: false, PCSNeeded: true, Method: "fee_schedule", RateBps: 10000, Coinsurance: partBCoinsured, Lag: [2]int{14, 21}, Payday: 4, Trouble: trouble{late: 150, lost: 60, denial: 220, short: 0, downcode: 60, takeback: 110, double: 20, refuse: 25}},
		{PayerID: "TXMEDICAID", Name: "Texas Medicaid", Kind: "texas_medicaid", ClearingID: "WTXMD", RemitID: "1990000002", FilingCode: "MC", FilingDays: 95, AppealDays: 120, DisputeDays: 120, AuthNeeded: true, Method: "fee_schedule", Lag: [2]int{7, 21}, Payday: 5, Trouble: trouble{late: 250, lost: 120, denial: 380, downcode: 80, takeback: 90, double: 30, refuse: 40}},
		{PayerID: "MESQUITE-MA", Name: "Mesquite Advantage Sample Plan", Kind: "medicare_advantage", ClearingID: "WMSQA", RemitID: "1990000003", FilingCode: "16", FilingDays: 180, AppealDays: 120, DisputeDays: 60, Replacement: true, AuthNeeded: true, PCSNeeded: true, Method: "fee_schedule", RateBps: 10000, Copay: 25000, Lag: [2]int{18, 35}, Payday: 2, Trouble: trouble{late: 450, lost: 150, denial: 700, short: 260, downcode: 220, takeback: 160, double: 40, refuse: 60}},
		{PayerID: "PECANGROVE-MA", Name: "Pecan Grove Senior Sample Plan", Kind: "medicare_advantage", ClearingID: "WPCGV", RemitID: "1990000004", FilingCode: "16", FilingDays: 365, AppealDays: 180, DisputeDays: 60, Replacement: true, AuthNeeded: true, PCSNeeded: true, Method: "fee_schedule", RateBps: 10000, Copay: 20000, Lag: [2]int{20, 40}, Payday: 3, Trouble: trouble{late: 350, lost: 120, denial: 520, short: 180, downcode: 150, takeback: 130, double: 30, refuse: 50}},
		{PayerID: "LONEPRAIRIE", Name: "Lone Prairie Health Sample", Kind: "commercial", ClearingID: "WLPHS", RemitID: "1990000005", FilingCode: "CI", FilingDays: 95, AppealDays: 180, DisputeDays: 45, Replacement: true, AuthNeeded: true, Method: "percent_of_charge", PercentBps: 6500, Coinsurance: 2000, Lag: [2]int{15, 35}, Payday: 1, Trouble: trouble{late: 400, lost: 140, denial: 560, short: 420, downcode: 120, takeback: 120, double: 40, refuse: 50}},
		{PayerID: "GULFMERIDIAN", Name: "Gulf Meridian Sample Plans", Kind: "commercial", ClearingID: "WGMSP", RemitID: "1990000006", FilingCode: "CI", FilingDays: 180, AppealDays: 180, DisputeDays: 45, Replacement: true, AuthNeeded: false, Method: "fee_schedule", RateBps: 16000, Coinsurance: 1000, Lag: [2]int{15, 40}, Payday: 2, Trouble: trouble{late: 500, lost: 160, denial: 620, short: 380, downcode: 180, takeback: 140, double: 50, refuse: 60}},
		{PayerID: "CAPROCK", Name: "Caprock Mutual Sample Health", Kind: "commercial", ClearingID: "WCAPR", RemitID: "1990000007", FilingCode: "CI", FilingDays: 365, AppealDays: 180, DisputeDays: 90, Replacement: true, AuthNeeded: true, Method: "percent_of_charge", PercentBps: 8000, Coinsurance: 2000, Lag: [2]int{12, 30}, Payday: 5, Trouble: trouble{late: 300, lost: 100, denial: 430, short: 300, downcode: 100, takeback: 100, double: 30, refuse: 40}},
		{PayerID: "SILVERMESA", Name: "Silver Mesa Supplement Sample", Kind: "medicare_supplement", ClearingID: "WSLVM", RemitID: "1990000008", FilingCode: "CI", FilingDays: 365, AppealDays: 180, DisputeDays: 60, Method: "patient_share", PercentBps: 10000, Lag: [2]int{7, 18}, Payday: 3, Trouble: trouble{late: 200, lost: 80, denial: 60}},
		{PayerID: "ROADRUNNER", Name: "Roadrunner Auto Sample", Kind: "auto_no_fault", ClearingID: "WRDRN", RemitID: "1990000009", FilingCode: "AM", FilingDays: 365, AppealDays: 365, DisputeDays: 90, Replacement: true, Method: "percent_of_charge", PercentBps: 10000, Lag: [2]int{20, 60}, Payday: 1, Trouble: trouble{late: 700, lost: 250, denial: 500, short: 200, refuse: 50}},
		{PayerID: "BRUSHCOMP", Name: "Brushland Work Injury Sample", Kind: "workers_comp", ClearingID: "WBRWC", RemitID: "1990000010", FilingCode: "WC", FilingDays: 95, AppealDays: 300, DisputeDays: 90, Replacement: true, Method: "fee_schedule", RateBps: 12500, Lag: [2]int{25, 45}, Payday: 4, Trouble: trouble{late: 600, lost: 250, denial: 700, short: 250, refuse: 60}},
		// Most people on Texas Medicaid are in a health plan, and the plan gets the claim.
		{PayerID: "BAYSTAR", Name: "Bayshore Star Sample Plan", Kind: "medicaid_plan", ClearingID: "WBSTR", RemitID: "1990000011", FilingCode: "MC", FilingDays: 95, AppealDays: 120, DisputeDays: 60, Replacement: true, AuthNeeded: true, Method: "fee_schedule", Lag: [2]int{8, 30}, Payday: 2, Trouble: trouble{late: 350, lost: 140, denial: 560, short: 150, downcode: 130, takeback: 120, double: 40, refuse: 40}},
	}
	return ps
}

// taxonomy is the code for ambulance companies.
const taxonomy = "341600000X"

// mailsChecks names the payers that still send paper checks.
var mailsChecks = map[string]bool{"LONEPRAIRIE": true, "SILVERMESA": true, "BRUSHCOMP": true}
