// Package parts knows what each other part of Loaded Mile keeps about an agency, writes it
// there, and reads it back. It touches only what it names here and leaves the rest alone.
package parts

import (
	"encoding/json"
	"strings"
	"time"

	"loadedmile/agencies/profile"
)

// Put is one value of one part. A nil Val means the field must not be there.
type Put struct {
	Path string
	Val  any
}

// Spec is one part that keeps its agencies in a file, or takes them at an address.
type Spec struct {
	Name string
	Does string // for people
	Web  bool   // takes agencies at PUT /v1/agencies/ID; otherwise it is a file
	// Key is the setting with the key of a web part.
	Key string
	// Must are kept the same as the profile. Once are written when the agency is new there, and are the part's own after that.
	Must func(p *profile.Profile) []Put
	Once func(p *profile.Profile) []Put
	// Wants says whether this agency belongs there at all.
	Wants func(p *profile.Profile) bool
	// Restart says that the part reads its file only when it starts.
	Restart bool
}

func some(s string) any { // empty means not there
	if s == "" {
		return nil
	}
	return s
}

func deref(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

func num(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func list(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func cityLine(a profile.Address) string { return a.City + ", " + a.State + " " + a.Zip }

// monthBefore is the month before the first day we bill, as YYYY-MM.
func monthBefore(day string) string {
	d, _ := time.Parse(time.DateOnly, day)
	return time.Date(d.Year(), d.Month()-1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
}

func dayBefore(day string) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, -1).Format(time.DateOnly)
}

func always(*profile.Profile) bool { return true }

// Specs are the parts that are written by this program, in the order they are written.
var Specs = []Spec{
	{Name: "app", Does: "The joined program: trips, claims, payments and the books. Reports, rounds, privacy, approvals and the monthly statements read the agency from here", Restart: true, Wants: always, Must: app,
		Once: func(*profile.Profile) []Put { return []Put{{"people", []string{}}} }},
	{Name: "coverage", Does: "Asks insurers whether a patient is covered", Restart: true, Wants: always,
		Must: func(p *profile.Profile) []Put { return []Put{{"name", p.Name}, {"npi", p.NPI}} }},
	{Name: "gateway", Does: "Sends letters and reads the bank's files", Restart: true, Wants: always, Must: gateway,
		Once: func(*profile.Profile) []Put {
			return []Put{{"accounts", []string{}}, {"paper_requests_to", map[string]string{}}}
		}},
	{Name: "packets", Does: "Puts together the papers an insurer asks for", Restart: true, Wants: always,
		Must: func(p *profile.Profile) []Put {
			a := p.Address
			return []Put{{"name", p.Name}, {"npi", p.NPI}, {"time_zone", p.TimeZone}, {"phone", p.Phone}, {"address", []string{a.Street, cityLine(a)}}, {"street", a.Street}, {"city", a.City}, {"state", a.State}, {"zip", a.Zip}}
		}},
	{Name: "collections", Does: "Old patient debts and collection agencies", Restart: true, Wants: always,
		Must: func(p *profile.Profile) []Put {
			return []Put{{"name", p.Name}, {"address", p.Remit().Line()}, {"phone", p.Phone}, {"time_zone", p.TimeZone}}
		},
		Once: func(*profile.Profile) []Put {
			return []Put{{"days_since_first_statement", 120}, {"days_since_last_statement", 30}, {"statements", 3}, {"smallest_cents", 2500}, {"years_to_sue", 4}, {"collectors", []string{}}}
		}},
	{Name: "drugs", Does: "The controlled drug log", Restart: true, Wants: func(p *profile.Profile) bool { return p.KeepsDrugs },
		Must: func(p *profile.Profile) []Put { return []Put{{"name", p.Name}, {"time_zone", p.TimeZone}} },
		Once: func(*profile.Profile) []Put {
			return []Put{{"charting_id", ""}, {"count_every_hours", 24}, {"places", []string{}}, {"people", []string{}}, {"items", []string{}}, {"standing_orders", []string{}}}
		}},
	{Name: "clients", Does: "The agency's own page, monthly statements and our invoices", Web: true, Key: "LM_CLIENTS_KEY", Wants: always,
		Must: func(p *profile.Profile) []Put {
			return []Put{{"name", p.Name}, {"contact", p.Contact.Name}, {"email", p.Contact.Email}, {"timezone", p.TimeZone}}
		},
		Once: func(p *profile.Profile) []Put { return []Put{{"closed_through", monthBefore(p.FirstDay)}} }},
	{Name: "facilities", Does: "Bills hospitals and nursing homes for the trips they owe", Web: true, Key: "LM_FACILITIES_KEY", Wants: always,
		Must: func(p *profile.Profile) []Put {
			return []Put{{"name", p.Name}, {"timezone", p.TimeZone}, {"remit_to", p.Remit().Line()}, {"phone", p.Phone}}
		},
		Once: func(p *profile.Profile) []Put { return []Put{{"billed_through", dayBefore(p.FirstDay)}} }},
	{Name: "accidents", Does: "Finds who pays after an accident, and files liens", Web: true, Key: "LM_ACCIDENTS_KEY", Wants: always,
		Must: func(p *profile.Profile) []Put {
			return []Put{{"name", p.Name}, {"timezone", p.TimeZone}, {"address", p.Address.Line()}, {"phone", p.Phone}, {"lien_on_form", p.FormLien}}
		}},
	{Name: "costs", Does: "What a ride costs, and which contracts carry their share", Web: true, Key: "LM_COSTS_KEY", Wants: always,
		Must: func(p *profile.Profile) []Put { return []Put{{"name", p.Name}, {"timezone", p.TimeZone}} }},
	{Name: "orders", Does: "Rides that nursing homes and hospitals order online, with the certification signed before the ride", Web: true, Key: "LM_ORDERS_KEY", Wants: always,
		Must: func(p *profile.Profile) []Put {
			return []Put{{"name", p.Name}, {"timezone", p.TimeZone}, {"phone", p.Phone}}
		}},
}

func app(p *profile.Profile) []Put {
	b := "billing."
	out := []Put{{"phone", p.Phone}, {"timezone", p.TimeZone}, {b + "agency_id", p.AgencyID}, {b + "name", p.Name}, {b + "npi", p.NPI}, {b + "tax_id", p.TaxID}, {b + "taxonomy", some(p.Taxonomy)},
		{b + "address.street", p.Address.Street}, {b + "address.city", p.Address.City}, {b + "address.state", p.Address.State}, {b + "address.zip", p.Address.Zip},
		{b + "institution_based", false}, {b + "accepts_assignment", p.AcceptsAssignment}, {b + "als_procedures", list(p.ALSProcedures)}, {b + "bls_procedures", list(p.BLSProcedures)}, {b + "prices_cents", p.PricesCents},
		{b + "texas_medicaid_enrolled_on", some(p.MedicaidSince)},
		{"als_calls", list(p.ALSCalls)}, {"form_assigns_benefits", p.FormAssigns}, {"form_releases_information", p.FormReleases}, {"bills_no_transport", p.BillsNoTransport}, {"reason_for_rides_home", some(p.HomeReason)}}
	for _, x := range p.Payers {
		at := "payers[payer_id=" + x.PayerID + "]."
		out = append(out, Put{at + "name", x.Name}, Put{at + "kind", x.Kind}, Put{at + "office_ally_payer_id", x.OfficeAllyID}, Put{at + "remit_ids", list(x.RemitIDs)}, Put{at + "claim_filing_code", some(x.FilingCode)},
			Put{at + "pay_days", x.PayDays}, Put{at + "appeal_days", x.AppealDays}, Put{at + "filing_days", x.FilingDays}, Put{at + "correction_days", x.CorrectionDays}, Put{at + "takeback_dispute_days", x.DisputeDays},
			Put{at + "accepts_replacement", x.AcceptsReplacement}, Put{at + "in_network", deref(x.InNetwork)}, Put{at + "authorization_for_non_emergency", deref(x.AuthNonEmergency)}, Put{at + "pcs_for_non_emergency", deref(x.PCSNonEmergency)},
			Put{at + "contract_id", some(x.ContractID)}, Put{at + "percent_bps", num(x.PercentBps)}, Put{at + "medicare_share_bps", num(x.MedicareBps)})
		if len(x.RatesCents) > 0 {
			out = append(out, Put{at + "rates_cents", x.RatesCents})
		} else {
			out = append(out, Put{at + "rates_cents", nil})
		}
	}
	for _, x := range p.Crew {
		at := "crew[user_id=" + x.UserID + "]."
		out = append(out, Put{at + "name", x.Name}, Put{at + "level", x.Level}, Put{at + "birth_date", some(x.BirthDate)}, Put{at + "certificate_number", some(x.CertNumber)}, Put{at + "certificate_from", some(x.CertFrom)}, Put{at + "certificate_to", some(x.CertTo)})
	}
	for _, x := range p.Places {
		at := "places[place_id=" + x.PlaceID + "]."
		out = append(out, Put{at + "kind", x.Kind}, Put{at + "name", x.Name}, Put{at + "address", x.Address})
	}
	return out
}

func gateway(p *profile.Profile) []Put {
	out := []Put{{"name", p.Name}, {"npi", p.NPI}, {"phone", p.Phone}, {"address", []string{p.Remit().Street, cityLine(p.Remit())}}}
	for _, x := range p.Payers {
		if x.OfficeAllyID == "" {
			continue
		}
		at := "payers[office_ally_payer_id=" + x.OfficeAllyID + "]."
		out = append(out, Put{at + "name", x.Name})
		// A fax number or an address the gateway already has is kept when the profile has none.
		if x.Fax != "" {
			out = append(out, Put{at + "fax", x.Fax})
		}
		if len(x.Mail) > 0 {
			out = append(out, Put{at + "mail", x.Mail})
		}
	}
	return out
}

// Step is something a person has to do in another part, with what to type or to upload.
type Step struct {
	ID   string `json:"id"`
	What string `json:"what"`
	How  string `json:"how"`
	File string `json:"file,omitempty"` // a finished file for that part
}

var nemsisLevel = map[string]string{"aemt": "9925001", "emr": "9925003", "emt": "9925005", "paramedic": "9925007"}

// Steps lists what only people can do, or what a part takes only from a person.
func Steps(p *profile.Profile) []Step {
	out := []Step{
		{"papers", "The billing contract and the privacy agreement (HIPAA business associate agreement) are signed", "Keep both. No patient's name comes here before", ""},
		{"exclusion", "The agency and its owners are not on the federal exclusion list", "Search exclusions.oig.hhs.gov and print the answer", ""},
		{"npi", "The NPI, the name and the address are the same in the national NPI list", "Search npiregistry.cms.hhs.gov. A claim with another address can come back", ""},
		{"license", "A copy of the state's license is here, and its last day is known", "Ask the agency", ""},
		{"medicare", "Medicare knows the agency, and pays it by bank transfer", "The enrollment letter shows its number", ""},
		{"claims_office", "Office Ally has the agency, and each insurer sends its payment files to us", "Some insurers take weeks. Start here first", ""},
		{"prices", "The agency has signed its price list", "Its owner signs it, not we", ""},
		{"bank", "The bank sends its files to the gateway", "Put the account in the gateway's setup, under accounts", ""},
		{"form", "The paper that patients sign says what this profile says", "Read the paper itself: benefits, information, and the lien", ""},
		{"access", "The agency's people can sign in", "The owner opens the sign-in part and gives each person their own access", ""},
		{"terms", "Our fee is in the clients part, approved by two people", "Clients, Contracts: " + feeWords(p.Fee), ""},
		{"intake", "The intake part knows the agency, if it uses other charting software", "Run: intake setup " + p.AgencyID + ".json", string(intakeFile(p))},
		{"state", "The state part knows the agency, if we send its reports to the state", "Run: state agency " + p.AgencyID + " \"" + strings.ReplaceAll(p.Name, `"`, "'") + "\". Then fill in the agency's data there", ""},
		{"orders", "Nursing homes and hospitals can order rides online, if the agency wants that", "Online orders, Settings: a dispatcher's staff ID that is only for this. Then add each facility and one person there who leads", ""},
		{"trial", "Ten trips went through, and a person read each claim", "Pick different kinds: an emergency, a planned ride, dialysis, a refusal", ""},
	}
	if p.Address.State == "TX" {
		out = append(out[:5], append([]Step{{"medicaid", "Texas Medicaid knows the agency", "The enrollment letter shows its number and the day it began. Trips before that day have a later last day to bill", ""}}, out[5:]...)...)
	}
	if p.KeepsDrugs {
		out = append(out, Step{"drugs", "The safes, the people and the drugs are in the drugs part", "Put them in its setup, and write down the first inventory", ""})
	}
	return out
}

func feeWords(f profile.Fee) string {
	var l []string
	if f.PercentBps > 0 {
		l = append(l, strings.TrimSuffix(strings.TrimRight(fmtBps(f.PercentBps), "0"), ".")+" percent of what came in")
	}
	if f.PerTripCents > 0 {
		l = append(l, money(f.PerTripCents)+" a trip")
	}
	if f.MinimumCents > 0 {
		l = append(l, "at least "+money(f.MinimumCents)+" a month")
	}
	if len(l) == 0 {
		return "no fee"
	}
	return strings.Join(l, ", ")
}

func intakeFile(p *profile.Profile) []byte {
	type person struct {
		Numbers []string `json:"numbers"`
		Name    string   `json:"name"`
		Level   string   `json:"level"`
	}
	type place struct {
		Codes   []string        `json:"codes"`
		Name    string          `json:"name"`
		Kind    string          `json:"kind"`
		Address profile.Address `json:"address"`
	}
	staff, places := []person{}, []place{}
	for _, x := range p.Crew {
		if l := nemsisLevel[x.Level]; l != "" {
			staff = append(staff, person{[]string{x.UserID}, x.Name, l})
		}
	}
	for _, x := range p.Places {
		places = append(places, place{[]string{x.PlaceID}, x.Name, x.Kind, x.Address})
	}
	b, _ := json.MarshalIndent(map[string]any{"agencies": []any{map[string]any{"agency_id": p.AgencyID, "name": p.Name, "state": p.Address.State, "state_numbers": list(p.StateNumbers), "time_zone": p.TimeZone,
		"als_calls": list(p.ALSCalls), "form_assigns": p.FormAssigns, "form_releases": p.FormReleases, "staff": staff, "places": places}}}, "", "  ") // plain data
	return append(b, '\n')
}
