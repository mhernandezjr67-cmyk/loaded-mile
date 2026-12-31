package load

import "sort"

// Kind describes one sort of problem. A stopping kind has to be accepted by a
// named person before going live; the others are for looking at.
type Kind struct {
	Name  string `json:"kind"`
	Stops bool   `json:"stops"`
	Title string `json:"title"`
	Do    string `json:"what_to_do"`
}

// ProblemKinds in the order a person should work them.
var ProblemKinds = []Kind{
	{"file_unreadable", true, "A file can not be read", "Export it again, or take it out of the folder."},
	{"file_damaged", true, "A file is damaged or cut off", "Export it again. What could be read is brought in."},
	{"no_headings", true, "A sheet has no row of column headings", "Usually a cover page. If it holds records, add headings and export again."},
	{"total_wrong", true, "A total printed in a file is not what its rows add up to", "Rows may be missing from the export. Export it again."},
	{"money_unreadable", true, "Rows set aside: an amount can not be read", "Fix the row in the old system and export again."},
	{"number_damaged", true, "Rows set aside: Excel cut digits off a number", "Export again as CSV, or set the column to Text before saving."},
	{"row_broken", true, "Rows set aside: the row is broken", "Export again. A quotation mark or a line break inside a value is the usual cause."},
	{"no_number", true, "Rows set aside: the number that ties the row to a record is empty", "Look the row up in the old system."},
	{"same_number_other_facts", true, "Rows set aside: the number is already used by a different record", "Decide which one is right in the old system and export again."},
	{"charge_without_claim", true, "Rows set aside: a charge whose claim is not in the files", "Ask for the missing claims."},
	{"not_in_old_ledger", true, "Rows set aside: an 835 shows money the old ledger does not have", "Post it in the old system and export again, or post it here after going live."},
	{"payment_without_claim", true, "Money that belongs to no claim in the files", "It is brought in and counted. Ask for the missing claims, or attach it by hand later."},
	{"does_not_add_up", true, "Claims where charge, payments and balance do not add up", "The old system's own numbers disagree. The entries are kept as they are."},
	{"paid_differs", true, "Claims whose paid total is not the sum of their payments", "Some payments may be missing from the export."},
	{"balance_differs", true, "Claims with one balance in the claim list and another in the aging list", "The two exports may be from different days. Export both on the same day."},
	{"claim_without_trip", true, "Claims whose trip is not in the files", "They are brought in. Ask for the missing trips."},
	{"no_agency", true, "Trips or claims that do not say which agency they belong to", "The export needs a column with the agency, or export each agency into its own folder."},
	{"gone_from_old_system", true, "Records from the last import that are not in this export", "Every export must hold everything. They leave the books and stay in the earlier version."},
	{"patient_differs", true, "Claims that name another patient than their trip", "Find out who rode. The claim keeps the patient it names."},
	{"maybe_paid_twice", true, "The same payment appears twice and has no number of its own", "Both are kept. Check the old system."},
	{"possible_same_patient", false, "Two records may be the same person", "Say same or different. Until then they stay apart."},
	{"spelling_not_settled", false, "One person, written in two ways, and nobody said which is right", "Look at the insurance card. An insurer refuses a claim with the wrong spelling or birth date."},
	{"no_patient", false, "Trips or claims with no patient", "They are brought in. Fill in the patient by hand."},
	{"name_differs", false, "The same patient number has two different names", "The patient list's name is kept."},
	{"facts_differ", false, "Two rows for one record disagree on a detail", "The first is kept and the other is listed."},
	{"value_unreadable", false, "A date, ZIP or other detail can not be read", "The record is brought in without it. The original text is kept."},
	{"row_odd", false, "Rows that were read but look odd", "Compare them with the old system."},
	{"empty_here", false, "A column that is nearly always filled is empty in a few rows", "Look those rows up in the old system."},
	{"no_birth_date", false, "Patients with no birth date", "Fill it in before billing."},
	{"name_not_split", false, "A full name that can not be split for certain", "It is kept whole as the last name."},
	{"dates_impossible", false, "Dates that can not be right", "A trip before birth, after death or in the future."},
	{"lines_differ", false, "Claims whose lines do not add up to the charge", "The claim's own charge is used."},
	{"closed_but_owed", false, "Closed claims that still have a balance", "Close them properly or work them."},
	{"trip_number_shared", false, "One trip number used for two patients", "Kept as two trips. Usual when two people ride together."},
	{"note_without_record", false, "Notes that belong to nothing in the files", "They are brought in."},
}

var kindAt = func() map[string]int {
	m := map[string]int{}
	for i, k := range ProblemKinds {
		m[k.Name] = i
	}
	return m
}()

// KindOf returns the description of a kind.
func KindOf(n string) Kind { return ProblemKinds[kindAt[n]] }

// Problem is one thing a person should know about.
type Problem struct {
	ID     string `json:"problem_id"`
	Kind   string `json:"kind"`
	Table  string `json:"table,omitempty"`
	Row    int    `json:"row,omitempty"`
	Record string `json:"record,omitempty"` // the old number, so it can be looked up
	Text   string `json:"text"`
	Amount int64  `json:"amount_cents"`
	Cells  string `json:"row_text,omitempty"` // for rows set aside
}

// Group sums one kind of problem.
type Group struct {
	Kind
	Count  int   `json:"count"`
	Amount int64 `json:"amount_cents"`
}

// Groups adds the problems up by kind.
func Groups(ps []Problem) []Group {
	by := map[string]*Group{}
	for _, p := range ps {
		g := by[p.Kind]
		if g == nil {
			g = &Group{Kind: KindOf(p.Kind)}
			by[p.Kind] = g
		}
		g.Count++
		g.Amount += p.Amount
	}
	out := []Group{}
	for _, g := range by {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return kindAt[out[i].Name] < kindAt[out[j].Name] })
	return out
}
