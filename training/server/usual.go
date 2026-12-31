package server

import "loadedmile/training/need"

// Usual is what a new agency starts with. Which of them keep somebody from working is the
// agency's own choice, apart from the state's certificate.
func Usual() []need.Kind {
	field, medics := []string{"eca", "emt", "aemt", "paramedic"}, []string{"paramedic"}
	all := need.Levels
	return []need.Kind{
		{ID: "state", Name: "State EMS certificate", Levels: field, Months: 48, Warn: 120, Stops: true, Check: true, Role: "state", Active: true,
			Why: "Whose certificate has ended may not work as one until it is renewed (25 TAC 157.34(a)). Medicare wants two people on board who meet the state's rules (42 CFR 410.41(b))."},
		{ID: "clearance", Name: "Cleared by the medical director", Levels: field, Months: 12, Warn: 30, Stops: true, Active: true,
			Why: "In Texas crews treat patients under a physician's delegation. How often to renew it is the medical director's choice."},
		{ID: "license", Name: "Driver's license", Levels: all, Warn: 60, Stops: true, Check: true, Active: true, Why: "Type in the last day from the card."},
		{ID: "cpr", Name: "CPR for health care", Levels: all, Months: 24, Warn: 60, Stops: true, Active: true, Why: "Most cards count for two years. Whether it stops work is the agency's choice."},
		{ID: "acls", Name: "Advanced cardiac life support", Levels: medics, Months: 24, Warn: 60, Active: true, Why: "The agency's or the medical director's choice."},
		{ID: "pals", Name: "Pediatric advanced life support", Levels: medics, Months: 24, Warn: 60, Active: true, Why: "The agency's or the medical director's choice."},
		{ID: "driving", Name: "Emergency driving class", Levels: all, Months: 24, Grace: 90, Warn: 60, Active: true, Why: "The agency's or its insurer's choice."},
		{ID: "bloodborne", Name: "Bloodborne pathogens class", Levels: all, Months: 12, Warn: 30, Active: true, Why: "Before the first work with a risk of blood, and every year (29 CFR 1910.1030(g)(2)). Records are kept for 3 years."},
		{ID: "hepatitis", Name: "Hepatitis B vaccine offered", Levels: all, Grace: 14, Warn: 0, Private: true, Decline: true, Active: true, Why: "Offered within 10 working days. Who says no signs that (29 CFR 1910.1030(f)(2))."},
		{ID: "mask", Name: "N95 mask fit test", Levels: field, Months: 12, Grace: 14, Warn: 30, Private: true, Active: true, Why: "Before the first use of a tight mask, and every year (29 CFR 1910.134(f)(2))."},
		{ID: "hazmat", Name: "Hazardous materials awareness", Levels: field, Months: 12, Grace: 90, Warn: 30, Active: true, Why: "For those who may be first at a spill, with a refresher every year (29 CFR 1910.120(q))."},
		{ID: "privacy", Name: "Patient privacy training", Levels: all, Months: 12, Grace: 30, Warn: 30, Active: true, Why: "Within a reasonable time after someone starts, and when the rules change (45 CFR 164.530(b)). Every year is the agency's choice."},
		{ID: "law", Name: "Test on the state's EMS rules", Levels: []string{}, Role: "law", Active: true, Why: "Texas wants it passed before each renewal of the state's certificate."},
		{ID: "registry", Name: "National Registry", Levels: []string{}, Months: 24, Warn: 90, Check: true, Role: "registry", Active: true, Why: "One of the ways to renew the state's certificate (25 TAC 157.34(b))."},
	}
}
