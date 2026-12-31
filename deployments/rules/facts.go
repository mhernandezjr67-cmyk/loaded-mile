// Package rules works out what the state of Texas pays back for ambulances and crews it sent to
// a disaster, and what still has to be put right before it does.
package rules

// The source of nearly everything here: Texas Department of State Health Services, "Technical
// Guidance: Reimbursement Parameters and Allowable Costs for a Texas Emergency Medical Task
// Force State Mission Assignment", version 1.0 of June 2026.
const Guide = "DSHS Technical Guidance on EMTF reimbursement, version 1.0, June 2026"

// The hours of our own ambulances. Fuel, maintenance and all else is in the rate.
var UnitRates = map[string]int64{"bls": 4792, "als": 5492, "micu": 5792, "ambus": 6375}

// UnitWords names the kinds of vehicle.
var UnitWords = map[string]string{"bls": "Ambulance, BLS", "als": "Ambulance, ALS", "micu": "Ambulance, MICU", "ambus": "AMBUS", "other": "Other vehicle or equipment", "rental": "Rental"}

// VolunteerRates are paid for members who get no pay at home.
var VolunteerRates = map[string]int64{"paramedic": 2439, "asmt": 2439, "logistics": 2439, "aemt": 2076, "emt": 1713}

// ClinicianRates are flat: no overtime and no benefits.
var ClinicianRates = map[string]int64{"physician": 20000, "nurse_practitioner": 10000, "physician_assistant": 10000}

// RoleWords names what somebody does.
var RoleWords = map[string]string{"paramedic": "Paramedic", "aemt": "Advanced EMT", "emt": "EMT", "asmt": "Staging management team", "logistics": "Logistics", "leader": "Strike team leader", "nurse": "Nurse", "physician": "Physician", "nurse_practitioner": "Nurse practitioner", "physician_assistant": "Physician assistant"}

const (
	packetDays     = 60 // from demobilization to the packet
	correctionDays = 30 // from each request for corrections
	rounds         = 3  // corrections at most
	reviewDays     = 30 // for the state's first look
	payDays        = 45 // from the approval to the money
	splitAfter     = 21 // days: a longer deployment may be sent in parts
	laundryAfter   = 5  // days
	yearMinutes    = 2080 * 60
	volunteerWeek  = 40 * 60

	// ours is a choice made here and not a rule: the regional office has to check the packet
	// before it goes to the state.
	oursDays = 30
)

type from struct {
	day string
	n   int64
}

// The Comptroller's rates, from the day each one began. Meals and lodging are for places without
// a rate of their own (Textravel, "Current rates" and "What's new").
var (
	mealRates    = []from{{"2024-10-01", 6800}}
	lodgingRates = []from{{"2024-10-01", 11000}, {"2026-10-01", 11300}}
	mileRates    = []from{{"2024-01-01", 670}, {"2025-01-01", 700}, {"2026-01-01", 725}, {"2026-07-01", 760}} // tenths of a cent
)

// The last day each table is known to hold.
const (
	perDiemEnds = "2027-09-30"
	milesEnds   = "2026-12-31"
)

func on(l []from, day, ends string) (n int64, ok bool) {
	for _, x := range l {
		if x.day <= day {
			n = x.n
		}
	}
	return n, n > 0 && day <= ends
}

// KindWords names what a receipt can be for. The keys are also the tabs of the packet.
var KindWords = map[string]string{"lodging": "Hotel", "airfare": "Flight", "parking": "Parking", "toll": "Toll", "taxi": "Taxi", "materials": "Material", "laundry": "Laundry", "fuel": "Fuel for a rental", "rental": "Rental", "contract": "Contract work", "repair": "Repair of damage", "service": "Service during a long deployment", "group_meal": "Meal for a group"}

// notPaid are words on a receipt that the state never pays.
var notPaid = map[string][]string{
	"Tobacco":          {"tobacco", "cigarette", "cigar", "vape", "nicotine", "zyn"},
	"Alcohol":          {"beer", "wine", "vodka", "whiskey", "liquor", "tequila", "alcoholic"},
	"Personal hygiene": {"shampoo", "toothpaste", "toothbrush", "deodorant", "razor", "shaving", "body wash", "mouthwash"},
	"Extra insurance":  {"supplemental insurance", "damage waiver", "loss damage", "collision waiver"},
}
