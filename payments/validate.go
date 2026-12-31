package payments

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Decode reads input strictly. An unknown field is an error, because a
// misspelled protection such as "qmb" must not vanish and get a patient billed.
func Decode(r io.Reader) (*Input, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var in Input
	if err := d.Decode(&in); err != nil {
		return nil, fmt.Errorf("input JSON: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("input JSON: text after the end of the document")
	}
	return &in, nil
}

var payerKinds = []string{"medicare", "medicare_advantage", "medicaid", "commercial", "auto", "supplement", "workers_comp"}
var protectionKinds = []string{"qmb", "medicaid", "workers_comp", "bankruptcy", "hardship", "accident_claim", "in_custody", "membership"}
var documentKinds = []string{"run_report", "dispatch_record", "physician_certification", "signature", "prior_authorization", "authorization_not_needed", "filing_acceptance", "eligibility", "abn"}
var methods = []string{"fee_schedule", "percent_of_charge", "patient_share"}

// Validate checks the reference data. Bad reference data stops the run, since
// every later answer would rest on it. Bad payment files never do.
func (in *Input) Validate() error {
	var errs []string
	bad := func(f string, a ...any) {
		if len(errs) < 25 {
			errs = append(errs, fmt.Sprintf(f, a...))
		}
	}
	day := func(what, v string, need bool) {
		if v == "" && !need {
			return
		}
		if !validDate(v) {
			bad("%s: date %q is not YYYY-MM-DD", what, v)
		}
	}
	one := func(what, v string, seen map[string]bool) {
		if strings.TrimSpace(v) == "" {
			bad("%s is empty", what)
		} else if seen[v] {
			bad("%s %q appears twice", what, v)
		}
		seen[v] = true
	}
	const big = 100_000_000_000
	cents := func(what string, v int64) {
		if v < 0 || v > big {
			bad("%s: %d cents is out of range", what, v)
		}
	}
	day("as_of", in.AsOf, true)
	agencies, payers, patients, trips, claims := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]*Trip{}, map[string]*Claim{}
	owner := map[string]string{}
	for _, a := range in.Agencies {
		one("agency_id", a.AgencyID, agencies)
		for _, n := range a.PayeeIDs {
			if o, ok := owner["pe"+n]; ok && o != a.AgencyID {
				bad("payee id %q belongs to two agencies", n)
			}
			owner["pe"+n] = a.AgencyID
		}
	}
	for _, p := range in.Payers {
		one("payer_id", p.PayerID, payers)
		if !has(payerKinds, p.Kind) {
			bad("payer %s: kind %q is not known", p.PayerID, p.Kind)
		}
		for _, n := range p.RemitIDs {
			if o, ok := owner["pr"+n]; ok && o != p.PayerID {
				bad("remit id %q belongs to two payers", n)
			}
			owner["pr"+n] = p.PayerID
		}
		for _, c := range p.Contracts {
			day("contract "+c.ContractID, c.From, true)
			day("contract "+c.ContractID, c.To, false)
			if !has(methods, c.Method) {
				bad("contract %s: method %q is not known", c.ContractID, c.Method)
			}
			own := []int64{c.PercentBps, c.CoinsuranceBps, c.SequestrationBps, c.DialysisCutBps}
			if r := c.SharedRide; r != nil {
				own = append(own, r.TwoBaseBps, r.MoreBaseBps)
				if r.TwoBaseBps == 0 || r.MoreBaseBps == 0 {
					bad("contract %s: shared_ride needs both two_base_bps and more_base_bps", c.ContractID)
				}
			}
			for _, b := range own {
				if b < 0 || b > 10000 {
					bad("contract %s: %d basis points is out of range", c.ContractID, b)
				}
			}
			for k, r := range c.RatesCents {
				cents("contract "+c.ContractID+" "+k, r)
			}
			zips := map[string]bool{}
			for _, a := range c.Areas {
				for _, z := range a.Zips {
					one("contract "+c.ContractID+": zip", z, zips)
					if len(z) != 5 {
						bad("contract %s: zip %q is not five digits", c.ContractID, z)
					}
				}
				for k, r := range a.RatesCents {
					cents("contract "+c.ContractID+" "+k, r)
				}
				cents("contract "+c.ContractID+" first_mile_cents", a.FirstMileCents)
				if a.FirstMilesTenth < 0 || a.FirstMilesTenth > 0 != (a.FirstMileCents > 0) {
					bad("contract %s: first_miles_tenths and first_mile_cents go together", c.ContractID)
				}
			}
		}
	}
	for _, p := range in.Patients {
		one("patient_id", p.PatientID, patients)
		day("patient "+p.PatientID, p.BirthDate, true)
		day("patient "+p.PatientID, p.CoverageCheckedOn, false)
		for _, x := range p.Protections {
			if !has(protectionKinds, x.Kind) {
				bad("patient %s: protection %q is not known", p.PatientID, x.Kind)
			}
			day("patient "+p.PatientID, x.From, true)
			day("patient "+p.PatientID, x.To, false)
		}
	}
	seen, docs := map[string]bool{}, map[string]bool{}
	for i := range in.Trips {
		t := &in.Trips[i]
		one("trip_id", t.TripID, seen)
		trips[t.TripID] = t
		day("trip "+t.TripID, t.ServiceDate, true)
		if !agencies[t.AgencyID] {
			bad("trip %s: agency_id %q is not known", t.TripID, t.AgencyID)
		}
		if !patients[t.PatientID] {
			bad("trip %s: patient_id %q is not known", t.TripID, t.PatientID)
		}
		for _, d := range t.Documents {
			one("document_id", d.DocumentID, docs)
			if !has(documentKinds, d.Kind) {
				bad("document %s: kind %q is not known", d.DocumentID, d.Kind)
			}
			day("document "+d.DocumentID, d.Date, true)
			day("document "+d.DocumentID, d.From, false)
			day("document "+d.DocumentID, d.To, false)
		}
	}
	seen = map[string]bool{}
	numbers := map[string]string{} // numbers payers know a claim by
	for i := range in.Claims {
		c := &in.Claims[i]
		one("claim_id", c.ClaimID, seen)
		claims[c.ClaimID] = c
		if !agencies[c.AgencyID] {
			bad("claim %s: agency_id %q is not known", c.ClaimID, c.AgencyID)
		}
		if !patients[c.PatientID] {
			bad("claim %s: patient_id %q is not known", c.ClaimID, c.PatientID)
		}
		cover := map[string]bool{}
		for _, v := range c.Coverages {
			one("claim "+c.ClaimID+": payer_id", v.PayerID, cover)
			if !payers[v.PayerID] {
				bad("claim %s: payer_id %q is not known", c.ClaimID, v.PayerID)
			}
			day("claim "+c.ClaimID, v.SubmittedOn, false)
			for id, n := range v.AllowedCents {
				cents("claim "+c.ClaimID+" allowed for line "+id, n)
				if !slices.ContainsFunc(c.Lines, func(l ClaimLine) bool { return l.LineID == id }) {
					bad("claim %s: allowed_cents names line %q, which is not on the claim", c.ClaimID, id)
				}
			}
			for _, n := range v.ClaimNumbers {
				if o, ok := numbers[n]; ok && o != c.ClaimID {
					bad("claim number %q belongs to claims %s and %s", n, o, c.ClaimID)
				}
				numbers[n] = c.ClaimID
			}
		}
		if len(c.Lines) == 0 {
			bad("claim %s has no lines", c.ClaimID)
		}
		lines := map[string]bool{}
		for _, l := range c.Lines {
			one("claim "+c.ClaimID+": line_id", l.LineID, lines)
			cents("claim "+c.ClaimID+" line "+l.LineID, l.ChargeCents)
			if l.UnitsTenths <= 0 || l.UnitsTenths > 100000 {
				bad("claim %s line %s: units_tenths %d is out of range", c.ClaimID, l.LineID, l.UnitsTenths)
			}
			t := trips[l.TripID]
			if t == nil {
				bad("claim %s line %s: trip_id %q is not known", c.ClaimID, l.LineID, l.TripID)
			} else if t.AgencyID != c.AgencyID || t.PatientID != c.PatientID {
				bad("claim %s line %s: trip %s is for another agency or patient", c.ClaimID, l.LineID, l.TripID)
			}
		}
	}
	for n, c := range numbers {
		if strings.TrimSpace(n) == "" {
			bad("claim %s: an empty claim number", c)
		} else if claims[n] != nil && n != c {
			bad("claim %s: claim number %q is another claim's claim_id", c, n)
		}
	}
	seen = map[string]bool{}
	for _, a := range in.Approvers {
		one("approver", a.Person, seen)
		if a.Person != strings.TrimSpace(a.Person) {
			bad("approver %q has spaces around the name", a.Person)
		}
		for _, k := range a.May {
			if k != "appeal" && k != "refund" && k != "write_off" {
				bad("approver %s: %q is not appeal, refund or write_off", a.Person, k)
			}
		}
	}
	for _, p := range in.Placements {
		where := "placement of " + p.ClaimRef
		c := claims[p.ClaimID]
		switch {
		case c == nil:
			bad("%s: claim_id %q is not known", where, p.ClaimID)
		case c.AgencyID != p.AgencyID:
			bad("%s: claim %s is another agency's", where, p.ClaimID)
		}
		if !payers[p.PayerID] {
			bad("%s: payer_id %q is not known", where, p.PayerID)
		}
		if p.Trace == "" || p.ClaimRef == "" && p.PayerClaimNo == "" {
			bad("%s: give the trace, and the claim_ref or payer_claim_number of the held item", where)
		}
		if !slices.ContainsFunc(in.Approvers, func(a Approver) bool { return a.Person == p.Person }) {
			bad("%s: %q is not one of the approvers", where, p.Person)
		}
		day(where, p.Date, true)
	}
	seen = map[string]bool{}
	for _, d := range in.Deposits {
		one("deposit_id", d.DepositID, seen)
		if d.Trace != "" && len(d.Traces) > 0 {
			bad("deposit %s: use trace or traces, not both", d.DepositID)
		}
		cents("deposit "+d.DepositID, max(d.AmountCents, -d.AmountCents)) // below zero: the bank took money back
		if d.AmountCents < 0 && d.Trace == "" {
			bad("deposit %s: money the bank took back needs the trace of the payment it came from", d.DepositID)
		}
		day("deposit "+d.DepositID, d.Date, true)
		if !agencies[d.AgencyID] {
			bad("deposit %s: agency_id %q is not known", d.DepositID, d.AgencyID)
		}
		if d.PayerID != "" && !payers[d.PayerID] {
			bad("deposit %s: payer_id %q is not known", d.DepositID, d.PayerID)
		}
	}
	seen = map[string]bool{}
	for _, p := range in.PatientPayments {
		one("patient_payment_id", p.PatientPaymentID, seen)
		cents("patient payment "+p.PatientPaymentID, p.AmountCents)
		day("patient payment "+p.PatientPaymentID, p.Date, true)
		if claims[p.ClaimID] == nil {
			bad("patient payment %s: claim_id %q is not known", p.PatientPaymentID, p.ClaimID)
		}
	}
	if in.State != nil {
		if in.State.Version != stateVersion {
			bad("state version %d is not %d", in.State.Version, stateVersion)
		}
		for _, p := range in.State.Postings {
			ok := false
			if c := claims[p.ClaimID]; c != nil {
				for _, l := range c.Lines {
					ok = ok || l.LineID == p.LineID && l.TripID == p.TripID
				}
			}
			if !ok {
				bad("state: posting %s needs claim %s line %s, which the input no longer has", p.PostingID, p.ClaimID, p.LineID)
			}
		}
	}
	if len(errs) > 0 {
		return errors.New("input: " + strings.Join(errs, "; "))
	}
	return nil
}
