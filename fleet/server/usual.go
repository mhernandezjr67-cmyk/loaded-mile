package server

// The starting lists. The numbers are only a place to begin: the maker's manual, the
// state and the medical director say what is right, and the screens say so.

// UsualServices are services most ambulances need.
var UsualServices = []Service{
	{Name: "Engine oil and filter", EveryMiles: 5000, EveryDays: 180, WarnMiles: 500, WarnDays: 14},
	{Name: "Turn the tires", EveryMiles: 7500, WarnMiles: 750},
	{Name: "Brake inspection", EveryMiles: 10000, EveryDays: 180, WarnMiles: 1000, WarnDays: 14},
	{Name: "Transmission fluid", EveryMiles: 30000, WarnMiles: 2000},
	{Name: "Heat and air conditioning in the back", EveryDays: 180, WarnDays: 21},
	{Name: "Stretcher and its mount, by the maker's list", EveryDays: 365, WarnDays: 30},
	{Name: "Monitor check by the maker", EveryDays: 365, WarnDays: 30},
}

// UsualPapers are papers with an end date.
var UsualPapers = []string{"Registration", "Insurance card", "State EMS vehicle permit", "DOT inspection", "Fire extinguisher inspection", "CLIA certificate (glucose meter)"}

// UsualItems are supplies, with the codes that a chart uses for them. Controlled drugs
// are left out: their count is kept in the drug log.
var UsualItems = []Item{
	{Name: "Aspirin 81 mg, bottle", Unit: "bottle", Dated: true, WantVehicle: 1, WantShelf: 4, LeastShelf: 1}, // one bottle serves many patients, so no code
	{Name: "Nitroglycerin 0.4 mg, bottle", Unit: "bottle", Dated: true, WantVehicle: 1, WantShelf: 4, LeastShelf: 1},
	{Name: "Albuterol 2.5 mg", Unit: "vial", Codes: []string{"435"}, Dated: true, WantVehicle: 6, WantShelf: 30, LeastShelf: 10},
	{Name: "Albuterol with ipratropium", Unit: "vial", Codes: []string{"214199"}, Dated: true, WantVehicle: 4, WantShelf: 20, LeastShelf: 6},
	{Name: "Epinephrine 1 mg/mL, 1 mL", Unit: "vial", Codes: []string{"328316"}, Dated: true, WantVehicle: 4, WantShelf: 12, LeastShelf: 4},
	{Name: "Epinephrine 0.1 mg/mL, 10 mL", Unit: "syringe", Codes: []string{"317361"}, Dated: true, WantVehicle: 6, WantShelf: 18, LeastShelf: 6},
	{Name: "Naloxone 2 mg", Unit: "syringe", Codes: []string{"7242"}, Dated: true, WantVehicle: 4, WantShelf: 12, LeastShelf: 4},
	{Name: "Dextrose 10%, 250 mL", Unit: "bag", Codes: []string{"1795477"}, Dated: true, WantVehicle: 2, WantShelf: 8, LeastShelf: 2},
	{Name: "Glucagon 1 mg", Unit: "kit", Codes: []string{"4832"}, Dated: true, WantVehicle: 1, WantShelf: 3, LeastShelf: 1},
	{Name: "Oral glucose", Unit: "tube", Codes: []string{"4850"}, Dated: true, WantVehicle: 2, WantShelf: 8, LeastShelf: 2},
	{Name: "Ondansetron 4 mg", Unit: "vial", Codes: []string{"26225"}, Dated: true, WantVehicle: 4, WantShelf: 20, LeastShelf: 6},
	{Name: "Adenosine 6 mg", Unit: "vial", Codes: []string{"296"}, Dated: true, WantVehicle: 3, WantShelf: 6, LeastShelf: 3},
	{Name: "Amiodarone 150 mg", Unit: "vial", Codes: []string{"703"}, Dated: true, WantVehicle: 3, WantShelf: 9, LeastShelf: 3},
	{Name: "Atropine 1 mg", Unit: "syringe", Codes: []string{"1223"}, Dated: true, WantVehicle: 3, WantShelf: 9, LeastShelf: 3},
	{Name: "Diphenhydramine 50 mg", Unit: "vial", Codes: []string{"3498"}, Dated: true, WantVehicle: 2, WantShelf: 8, LeastShelf: 2},
	{Name: "Normal saline, 1,000 mL", Unit: "bag", Codes: []string{"313002"}, Dated: true, WantVehicle: 4, WantShelf: 24, LeastShelf: 8},
	{Name: "IV start kit", Unit: "kit", Codes: []string{"392230005"}, Dated: true, WantVehicle: 10, WantShelf: 50, LeastShelf: 20},
	{Name: "Bone needle", Unit: "each", Codes: []string{"430824005"}, Dated: true, WantVehicle: 2, WantShelf: 4, LeastShelf: 1},
	{Name: "12-lead electrodes, set", Unit: "set", Codes: []string{"268400002"}, Dated: true, WantVehicle: 6, WantShelf: 40, LeastShelf: 12},
	{Name: "Defibrillation pads, adult", Unit: "set", Codes: []string{"426220008"}, Dated: true, WantVehicle: 2, WantShelf: 6, LeastShelf: 2},
	{Name: "Glucose test strip", Unit: "strip", Codes: []string{"33747003"}, Dated: true, WantVehicle: 25, WantShelf: 100, LeastShelf: 50},
	{Name: "Nasal cannula, adult", Unit: "each", Codes: []string{"371907003"}, WantVehicle: 8, WantShelf: 50, LeastShelf: 15},
	{Name: "Non-rebreather mask, adult", Unit: "each", Codes: []string{"371908008"}, WantVehicle: 6, WantShelf: 30, LeastShelf: 10},
	{Name: "CPAP mask", Unit: "each", Codes: []string{"47545007"}, WantVehicle: 2, WantShelf: 6, LeastShelf: 2},
	{Name: "Bag-valve mask, adult", Unit: "each", Codes: []string{"425447009"}, WantVehicle: 2, WantShelf: 6, LeastShelf: 2},
	{Name: "Tourniquet", Unit: "each", Codes: []string{"20655006"}, WantVehicle: 4, WantShelf: 8, LeastShelf: 2},
	{Name: "Gloves, medium", Unit: "box", WantVehicle: 2, WantShelf: 20, LeastShelf: 6},
	{Name: "Stretcher sheet", Unit: "each", WantVehicle: 12, WantShelf: 100, LeastShelf: 40},
}

func init() {
	for i := range UsualItems {
		UsualItems[i].Active, UsualItems[i].GTINs = true, []string{}
		if UsualItems[i].Codes == nil {
			UsualItems[i].Codes = []string{}
		}
	}
	for i := range UsualServices {
		UsualServices[i].Active, UsualServices[i].Vehicles = true, []string{}
	}
}
