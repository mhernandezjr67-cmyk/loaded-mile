// Package calc spreads what a month cost an ambulance agency over the rides of that month,
// to the cent, and says what that means for prices and contracts. It keeps nothing and asks nobody.
package calc

// What makes a cost grow, so what it is spread by.
const (
	ByHours  = "hours"  // the hours an ambulance with its crew is on duty
	ByMiles  = "miles"  // every mile driven, with a patient or without
	ByRides  = "rides"  // patients carried
	ByCalls  = "calls"  // every call an ambulance went to, also when nobody was carried
	ByCharge = "charge" // what was charged, such as a billing fee in percent
	Spread   = "spread" // in proportion to everything else
)

// When a cost goes away.
const (
	WithRide  = "ride"  // it would not be there without the ride
	WithShift = "shift" // it goes away only with an ambulance's hours on duty
	Stays     = "stays" // it stays, whatever the agency drives
)

// The groups of Medicare's ground ambulance data collection (sections 7 to 11 of its form).
var Groups = []string{"labor_response", "labor_other", "facilities", "vehicles", "equipment", "supplies", "other"}

// Kind is one kind of cost, or of money that is not for a ride.
type Kind struct {
	Key, Words, Group, By, Goes string
	Monthly                     bool // every agency has it every month, so a month without it is asked about
	Lasting                     bool // bought once and used for years
}

// Kinds are all costs, in the order people see them.
var Kinds = []Kind{
	{"crew_pay", "Crews' pay", "labor_response", ByHours, WithShift, true, false},
	{"crew_benefits", "Crews' payroll taxes and benefits", "labor_response", ByHours, WithShift, true, false},
	{"dispatch_pay", "Dispatchers", "labor_other", ByCalls, Stays, false, false},
	{"office_pay", "Office and management", "labor_other", Spread, Stays, false, false},
	{"medical_director", "Medical director", "labor_other", Spread, Stays, false, false},
	{"mechanic_pay", "Mechanics", "labor_other", ByMiles, Stays, false, false},
	{"station", "Stations: rent or what they lose in value", "facilities", ByHours, Stays, false, true},
	{"station_running", "Stations: power, water, insurance, repairs", "facilities", ByHours, Stays, false, false},
	{"ambulance", "Ambulances: lease or what they lose in value", "vehicles", ByHours, WithShift, true, true},
	{"ambulance_insurance", "Ambulances: insurance, license, registration", "vehicles", ByHours, WithShift, false, false},
	{"fuel", "Fuel", "vehicles", ByMiles, WithRide, true, false},
	{"repairs", "Repairs, tires and service", "vehicles", ByMiles, WithRide, false, false},
	{"other_vehicles", "Other vehicles", "vehicles", Spread, Stays, false, true},
	{"equipment", "Monitors, stretchers, radios", "equipment", ByHours, WithShift, false, true},
	{"medical_supplies", "Medical supplies", "supplies", ByRides, WithRide, true, false},
	{"drugs", "Drugs", "supplies", ByRides, WithRide, false, false},
	{"uniforms", "Uniforms, linen, cleaning", "supplies", ByHours, WithShift, false, false},
	{"billing", "Billing fee", "other", ByCharge, WithRide, false, false},
	{"training", "Training and certificates", "other", ByHours, WithShift, false, false},
	{"liability", "Liability insurance", "other", Spread, Stays, false, false},
	{"software", "Software and phones", "other", Spread, Stays, false, false},
	{"other", "Everything else", "other", Spread, Stays, false, false},
}

// Incomes is money that does not come from a ride.
var Incomes = []Kind{
	{Key: "in_city", Words: "City, county or district"},
	{Key: "in_members", Words: "Memberships"},
	{Key: "in_grants", Words: "Grants and gifts"},
	{Key: "in_events", Words: "Standing by at events"},
	{Key: "in_state", Words: "State programs"},
	{Key: "in_other", Words: "Other income"},
}

var kinds, incomes = index(Kinds), index(Incomes)

func index(l []Kind) map[string]Kind {
	m := map[string]Kind{}
	for _, k := range l {
		m[k.Key] = k
	}
	return m
}

// KindOf finds a kind of cost.
func KindOf(key string) (Kind, bool) { k, ok := kinds[key]; return k, ok }

// IncomeOf finds a kind of income.
func IncomeOf(key string) (Kind, bool) { k, ok := incomes[key]; return k, ok }

// Levels are the billing codes of a ride, by what they cost as a rule.
var Levels = []string{"A0428", "A0429", "A0426", "A0427", "A0433", "A0434", "A0130"}

// LevelWords say them plainly.
var LevelWords = map[string]string{"A0428": "BLS, planned", "A0429": "BLS, emergency", "A0426": "ALS, planned", "A0427": "ALS, emergency", "A0433": "ALS, level 2", "A0434": "Specialty care", "A0130": "Wheelchair van", "": "Nobody carried"}
