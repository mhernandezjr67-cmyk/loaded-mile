// Package golive says what is still missing before real claims can go out: from each
// agency's record, from each payer's terms, from the connection and from the office
// file. It sends flawless made-up rides through the real rules and lists what stops
// them, so it can never want something the rules do not want.
package golive

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"loadedmile/claims/engine"
	"loadedmile/claims/oa"
	"loadedmile/claims/paper"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

// Need is one thing that is missing.
type Need struct {
	AgencyID  string          `json:"agency_id,omitempty"`
	PayerID   string          `json:"office_ally_payer_id,omitempty"`
	PayerName string          `json:"payer_name,omitempty"`
	Stops     string          `json:"stops"` // which claims wait for it: everything, or a kind of ride
	What      string          `json:"what"`
	Trips     int             `json:"trips_of_this_payer,omitempty"` // in the batch, whatever kind of ride they were
	Sources   []engine.Source `json:"sources,omitempty"`
}

// What a need can stop.
const (
	Everything   = "every claim"
	Emergencies  = "emergencies"
	Planned      = "planned rides"
	Shared       = "shared rides"
	NoRide       = "calls without a ride"
	OnPaper      = "claims on paper"
	WorthHaving  = "nothing, but it is worth money"
	WrongPayer   = "nothing, but claims may go to the wrong payer"
	Ending       = "nothing, but the checks get weaker"
	AllAtOnce    = "nothing, but a mistake in the setup would come back on every claim"
	pretendMBI   = "1EG4-TE5-MK73" // CMS prints this one as its example
	pretendState = "512345678"
)

var baseCodes = []string{"A0425", "A0426", "A0427", "A0428", "A0429", "A0433", "A0434"}

// ride is a flawless emergency on the batch's own day.
func ride(b *engine.Batch, a *engine.Agency) engine.Trip {
	var t engine.Trip
	for _, x := range sample.Batch().Trips {
		if x.TripID == "2001" {
			t = x
		}
	}
	day := b.AsOf.Add(-1)
	t.AgencyID, t.TripID, t.DateOfService, t.Draft, t.Payers = a.AgencyID, "GOLIVE", day, nil, nil
	t.Care = engine.Care{Procedures: []engine.Procedure{}, Medications: []engine.Medication{}}
	yes, no := true, false
	t.Signature = &engine.Signature{Kind: "patient", SignedDate: day, AuthorizesBilling: &yes, AssignsBenefits: &yes, ReleasesInformation: &yes}
	t.Diagnoses, t.EmergencyCode, t.Accident = []string{"R07.9"}, "", nil
	t.NearestAppropriate, t.PatientsOnBoard = &yes, 1
	miles := engine.Quantity(9300)
	t.Mileage = engine.Mileage{Charted: &miles}
	t.Patient.MedicareBasis, t.Patient.DeathDate = "age", ""
	t.Call = engine.Call{EmergencyLine: &yes, ImmediateResponse: &yes, Repetitive: &no}
	return t
}

// planned turns the ride into a trip home from the hospital, with every paper it needs.
func planned(t engine.Trip) engine.Trip {
	yes, no := true, false
	t.Call = engine.Call{EmergencyLine: &no, Scheduled: &yes, Repetitive: &no}
	t.Origin, t.Destination = t.Destination, t.Origin
	t.Destination.IsPatientsHome, t.TransportReason = &yes, "nearest_facility"
	t.Patient.UnderPhysicianCare, t.Patient.FacilityResident = &yes, &no
	t.PCS = &engine.PCS{SignerName: "Ana Example", SignerRole: "attending_physician", SignerEmployer: "treating_facility", SignedDate: t.DateOfService, CertifiesNecessity: &yes}
	t.Attending = &engine.Attending{LastName: "Example", FirstName: "Ana", NPI: "1234567893"}
	for _, kind := range []string{"texas_medicaid", "va"} { // whether a plan wants one is a question to ask
		t.Authorizations = append(t.Authorizations, engine.Authorization{Kind: kind, Number: "PRETEND1", Decision: "approved", ValidFrom: t.DateOfService, ValidTo: t.DateOfService, RequestedBy: "facility"})
	}
	return t
}

func shared(t engine.Trip) engine.Trip {
	t.PatientsOnBoard, t.OtherPatients = 2, []engine.OtherPatient{{Name: "ANN EXAMPLE", MedicaidNumber: pretendState}}
	return t
}

func noRide(t engine.Trip) engine.Trip {
	t.Outcome, t.NoTransportReason, t.Destination, t.Mileage = engine.NoTransport, "stable_after_care", engine.Place{}, engine.Mileage{}
	t.Care.Medications = []engine.Medication{{Name: "Oxygen", Route: "inhaled", Administrations: 1, DoneBy: t.Crew[0].Name}}
	return t
}

func check(b *engine.Batch, a engine.Agency, t engine.Trip) engine.Result {
	one := engine.Batch{AsOf: b.AsOf, OnPaper: true, Agencies: []engine.Agency{a}, Trips: []engine.Trip{t}}
	return one.Check().Results[0]
}

// Records lists what the agencies' records and the payers' terms lack. The payers are
// those that the batch's own trips name.
func Records(b *engine.Batch) []Need {
	out := []Need{}
	if b.TestData {
		out = append(out, Need{Stops: Everything, What: "The batch is marked as test data (test_data). Real claims need a batch without that mark."})
	}
	for _, what := range engine.Ending(b.AsOf) {
		out = append(out, Need{Stops: Ending, What: what})
	}
	out = append(out, mixedPayers(b)...)
	if len(b.Agencies) == 0 {
		return append(out, Need{Stops: Everything, What: "The batch has no agency."})
	}
	for i := range b.Agencies {
		out = append(out, agency(b, &b.Agencies[i])...)
		out = append(out, lowPrices(&b.Agencies[i])...)
	}
	return out
}

func agency(b *engine.Batch, a *engine.Agency) []Need {
	out := []Need{}
	need := func(stops, what string, src ...engine.Source) {
		out = append(out, Need{AgencyID: a.AgencyID, Stops: stops, What: what, Sources: src})
	}
	// The rides are tried with a full price list, so that a missing price shows once.
	full := *a
	full.PricesCents = map[string]int64{}
	missing := []string{}
	for _, c := range baseCodes {
		if full.PricesCents[c] = a.PricesCents[c]; full.PricesCents[c] <= 0 {
			full.PricesCents[c] = 10000
			missing = append(missing, c)
		}
	}
	yes := true
	medicare := engine.Payer{Kind: engine.Medicare, Name: "Medicare Part B", OfficeAllyID: "MEDICARE", MemberID: pretendMBI, Active: &yes}
	for _, f := range []func(engine.Trip) engine.Trip{func(t engine.Trip) engine.Trip { return t }, planned} {
		t := f(ride(b, a))
		t.Payers = []engine.Payer{medicare}
		for _, h := range check(b, full, t).Holds {
			why := strings.Replace(h.Reason, ", and this batch is not marked as test data", "", 1)
			if !slices.ContainsFunc(out, func(n Need) bool { return n.What == why }) {
				need(Everything, why, h.Sources...)
			}
		}
	}
	if len(missing) > 0 {
		need(Everything, "There is no price for "+strings.Join(missing, ", ")+" (prices_cents). A claim with such a line waits.")
	}
	if len(a.ALSProcedures) == 0 {
		need(Everything, "The list of care that the agency keeps for ALS staff (als_procedures) is empty. A trip with charted care waits until its care is on a list.")
	}
	if len(a.BLSProcedures) == 0 {
		need(Everything, "The list of basic care (bls_procedures) is empty. A trip with charted care waits until its care is on a list.")
	}
	texas := false
	type key struct{ kind, id string }
	seen, order, count := map[key]engine.Payer{}, []key{}, map[key]int{}
	for i := range b.Trips {
		if b.Trips[i].AgencyID != a.AgencyID {
			continue
		}
		for _, p := range b.Trips[i].Payers {
			p.OfficeAllyID = engine.PayerID(p.OfficeAllyID)
			k := key{p.Kind, p.OfficeAllyID}
			if _, ok := seen[k]; !ok {
				seen[k] = p
				order = append(order, k)
			}
			count[k]++
			texas = texas || p.Kind == engine.TexasMedicaid
		}
	}
	if texas && a.Taxonomy == "" {
		need(WorthHaving, "Texas Medicaid compares the claim with the taxonomy code that the agency enrolled with. Add taxonomy.")
	}
	if texas {
		extra := []string{}
		for _, c := range []string{"A0382", "A0398", "A0422", "A0424", "A0420"} {
			if a.PricesCents[c] <= 0 {
				extra = append(extra, c)
			}
		}
		if len(extra) > 0 {
			need(WorthHaving, "Texas Medicaid pays supplies, oxygen, an extra attendant and waiting on lines of their own. There is no price for "+strings.Join(extra, ", ")+".")
		}
	}
	for _, k := range order {
		out = append(out, terms(b, full, a, seen[k], count[k])...)
	}
	return out
}

// terms tries every kind of ride with one payer, and lists what only that payer's own
// terms can settle.
func terms(b *engine.Batch, full engine.Agency, a *engine.Agency, p engine.Payer, trips int) []Need {
	yes := true
	p.Subscriber, p.Eligibility, p.Adjudication, p.PhoneDenial, p.GroupPlan, p.BilledOn, p.Active, p.CoversThisInjury = nil, nil, nil, nil, nil, "", &yes, &yes
	p.MemberID = map[string]string{engine.Medicare: pretendMBI, engine.TexasMedicaid: pretendState, engine.VA: "1234567890V123456"}[p.Kind]
	if p.MemberID == "" {
		p.MemberID = "PRETEND1"
	}
	out := []Need{}
	for _, try := range []struct {
		stops string
		make  func(engine.Trip) engine.Trip
	}{{Emergencies, func(t engine.Trip) engine.Trip { return t }}, {Planned, planned}, {Shared, shared}, {NoRide, noRide}} {
		t := try.make(ride(b, a))
		switch p.Kind {
		case engine.WorkersComp:
			t.Accident = &engine.Accident{Kind: "work", Date: t.DateOfService}
			if p.Employer == nil {
				p.Employer = &engine.Employer{Name: "Pretend Pipe", Address: t.Patient.Address}
			}
		case engine.AutoNoFault, engine.Liability:
			t.Accident = &engine.Accident{Kind: "auto", Date: t.DateOfService, State: "TX"}
		}
		t.Payers = []engine.Payer{p}
		if p.Kind == engine.MedicareSupp { // it comes after Medicare, which has answered
			if try.stops == NoRide {
				continue
			}
			first := engine.Payer{Kind: engine.Medicare, Name: "Medicare Part B", OfficeAllyID: "MEDICARE", MemberID: pretendMBI, Active: &yes}
			t.Payers = []engine.Payer{first}
			c := check(b, full, t).Claim
			if c == nil {
				continue // the agency's own record is not ready, and says so above
			}
			first.Adjudication = &engine.Adjudication{Date: b.AsOf}
			for _, l := range c.Lines {
				first.Adjudication.Lines = append(first.Adjudication.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, Adjustments: []engine.Adjustment{{Group: "PR", Reason: "2", AmountCents: l.ChargeCents}}})
			}
			t.Payers = []engine.Payer{first, p}
		}
		// Each answer uncovers the next question, so go on until none is left.
		for range 8 {
			asked := false
			for _, h := range check(b, full, t).Holds {
				own := h.Ask != nil && h.Ask.PayerID == p.OfficeAllyID && h.Ask.PayerName == p.Name
				if !own && !(p.OfficeAllyID == "" && strings.Contains(h.Reason, "Office Ally payer ID")) {
					continue
				}
				if !slices.ContainsFunc(out, func(n Need) bool { return n.What == h.Reason }) {
					out = append(out, Need{AgencyID: a.AgencyID, PayerID: p.OfficeAllyID, PayerName: p.Name, Stops: try.stops, What: h.Reason, Trips: trips, Sources: h.Sources})
				}
				if own {
					asked = settle(&t.Payers[len(t.Payers)-1], h.Ask.What) || asked
				}
			}
			if !asked {
				break
			}
		}
	}
	return out
}

// settle answers a question about a plan for the sake of the next one. It says false
// for a question it does not know, so that nobody goes round for ever.
func settle(p *engine.Payer, what string) bool {
	yes, no, days := true, false, 365
	c := engine.Contract{}
	if p.Contract != nil {
		c = *p.Contract
	}
	if c.Source == "" {
		c.Source = "a pretend answer"
	}
	switch what {
	case engine.AskFilingCode:
		p.FilingCode = "CI"
		return true
	case engine.AskNoTransport:
		c.PaysNoTransport = &yes
	case engine.AskLetters:
		c.LettersNoTransport = engine.NoLetters
	case engine.AskForm:
		c.ClaimForm = engine.Professional
	case engine.AskAuth:
		c.AuthForNonEmergency = &no
	case engine.AskPCS:
		c.PCSForNonEmergency = &no
	case engine.AskDeadline:
		c.FilingLimitDays = &days
	case engine.AskShared:
		c.SharedRide = engine.SharedGM
	default:
		return false
	}
	p.Contract = &c
	return true
}

// Connection lists what the settings lack. It connects to nothing.
func Connection(s x12.Sender, c oa.Config, stateFile string, firstClaims int) []Need {
	out := []Need{}
	need := func(what string) { out = append(out, Need{Stops: Everything, What: what}) }
	if err := s.Check(); err != nil {
		need("Settings, sender: " + err.Error() + ".")
	}
	if err := c.Check(); err != nil {
		need("Settings, connector: " + err.Error() + ".")
	}
	if c.Host != "" && !strings.EqualFold(c.Host, oa.OfficeAllyHost) {
		need(fmt.Sprintf("Settings, connector: the host is %s. Office Ally's is %s.", c.Host, oa.OfficeAllyHost))
	}
	if c.Test {
		need("Settings, connector: test is on, so every file says that it is a test, and no payer sees it. Turn it off when Office Ally has passed your test files.")
	}
	if c.PasswordEnv != "" && os.Getenv(c.PasswordEnv) == "" {
		need("The environment variable " + c.PasswordEnv + ", which holds the password, is empty here.")
	}
	if c.KeyFile != "" {
		if _, err := os.Stat(c.KeyFile); err != nil {
			need("Settings, connector: the key file " + c.KeyFile + " cannot be read.")
		}
	}
	if firstClaims <= 0 {
		out = append(out, Need{Stops: AllAtOnce, What: "Settings: first_claims is not set, so everything that is ready goes at once. With 5, each payer gets five claims first, and the rest follow once it has accepted one."})
	}
	if strings.TrimSpace(stateFile) == "" {
		need("Settings: state_file is missing. Without it nobody knows what was sent.")
	}
	return out
}

// Paper lists the payers without a mailing address, and the agencies that cannot sign.
func Paper(b *engine.Batch, o *paper.Office) []Need {
	out := []Need{}
	seen := map[string]bool{}
	for i := range b.Trips {
		for _, p := range b.Trips[i].Payers {
			if a, ok := o.Mail(p.OfficeAllyID); !seen[engine.PayerID(p.OfficeAllyID)] && (!ok || a.Street == "" || a.City == "") {
				seen[engine.PayerID(p.OfficeAllyID)] = true
				out = append(out, Need{PayerID: p.OfficeAllyID, PayerName: p.Name, Stops: OnPaper, What: "There is no mailing address for paper claims to " + p.Name + " in the office file."})
			}
		}
	}
	for _, a := range b.Agencies {
		s := o.Agencies[a.AgencyID]
		if !s.SignatureOnFile {
			out = append(out, Need{AgencyID: a.AgencyID, Stops: OnPaper, What: "The office file does not say that " + a.Name + " lets the billing office sign box 31, so every form needs a signature by hand."})
		}
		if len(strings.TrimFunc(s.Phone, func(r rune) bool { return r < '0' || r > '9' })) < 10 {
			out = append(out, Need{AgencyID: a.AgencyID, Stops: OnPaper, What: "The office file has no phone number for " + a.Name + "."})
		}
	}
	return out
}

// Sort puts what stops everything first, then what stops the most trips.
func Sort(list []Need) {
	rank := map[string]int{Everything: 0, Emergencies: 1, Planned: 2, Shared: 3, NoRide: 4, OnPaper: 5, WrongPayer: 6, AllAtOnce: 7, Ending: 8, WorthHaving: 9}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if rank[a.Stops] != rank[b.Stops] {
			return rank[a.Stops] < rank[b.Stops]
		}
		return a.Trips > b.Trips
	})
}
