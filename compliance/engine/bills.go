package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// PatientBill is a bill about to go to a patient.
type PatientBill struct {
	BillID      string         `json:"bill_id"`
	AgencyID    string         `json:"agency_id"`
	TripID      string         `json:"trip_id"`
	ClaimID     string         `json:"claim_id,omitempty"`
	TestData    bool           `json:"test_data"`
	BillDate    Date           `json:"bill_date"`
	SentTo      Shows          `json:"sent_to"`
	AmountCents int64          `json:"amount_cents"`
	Coverage    []CoverageFact `json:"coverage"` // every plan the patient had that day
	NoCoverage  *bool          `json:"no_coverage_confirmed,omitempty"`
	PaidCents   int64          `json:"patient_paid_cents"`          // for this trip, before this bill
	OtherBills  []string       `json:"other_open_bills,omitempty"`  // bill IDs already out for this trip
	Notice      *Notice        `json:"signed_notice,omitempty"`     // signed before the trip
	FirstBilled Date           `json:"plan_first_billed,omitempty"` // when the first plan was billed
}

// CoverageFact is what one plan said about the trip.
type CoverageFact struct {
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	Decision         string `json:"decision"` // paid, denied, waiting or not_billed
	DenialCause      string `json:"denial_cause,omitempty"`
	PatientOwesCents int64  `json:"patient_owes_cents"` // the figure on the plan's own remittance
	QMB              *bool  `json:"qmb,omitempty"`      // Qualified Medicare Beneficiary
}

type Notice struct {
	Kind       string `json:"kind"`
	SignedDate Date   `json:"signed_date"`
}

// The causes that make a refused trip the patient's to pay, when the law's other
// conditions are met. Anything else is the agency's or the plan's problem.
var denialCauses = []string{"not_medically_necessary", "not_covered", "agency_mistake", "late_filing", "no_authorization", "not_active", "other"}

type BillCheckIn struct {
	AsOf  Date          `json:"as_of,omitempty"`
	Trips []Trip        `json:"trips"`
	Bills []PatientBill `json:"bills"`

	notUsed []string
}

func (b *BillCheckIn) skip(names []string) { b.notUsed = names }

type BillCheckOut struct {
	AsOf    Date         `json:"as_of"`
	Counts  CheckCounts  `json:"counts"`
	Results []BillResult `json:"results"`
	Sources []Source     `json:"sources"`
	NotUsed []string     `json:"not_used,omitempty"`
}

type BillResult struct {
	AgencyID string    `json:"agency_id"`
	TripID   string    `json:"trip_id"`
	BillID   string    `json:"bill_id"`
	Decision string    `json:"decision"`
	Findings []Finding `json:"findings"`
	Released bool      `json:"released"`
}

// billState is what the log keeps about a checked bill.
type billState struct {
	BillResult
	File string `json:"file"`
}

type billRelease struct {
	By     string `json:"by"`
	On     Date   `json:"on"`
	Reason string `json:"reason"`
	File   string `json:"file"`
}

func init() {
	readers["bill_checked"] = reads(func(b *Book, _ Entry, s *billState) {
		k := claimKey{s.AgencyID, s.BillID}
		if old := b.s.bills[k]; old != nil && old.File == s.File {
			s.Released = old.Released
		}
		b.s.bills[k] = s
	})
	readers["bill_released"] = reads(func(b *Book, e Entry, _ *billRelease) { b.s.bills[claimKey{e.AgencyID, e.Ref}].Released = true })
}

// BillCheck stops a bill to a patient who does not owe it.
func (b *Book) BillCheck(in BillCheckIn) (BillCheckOut, error) {
	return do(b, func() (BillCheckOut, error) {
		asOf := b.day(in.AsOf)
		out := BillCheckOut{AsOf: asOf, Results: []BillResult{}, NotUsed: in.notUsed}
		trips := map[claimKey]Trip{}
		for _, t := range in.Trips {
			trips[claimKey{t.AgencyID, t.TripID}] = t
		}
		if len(in.Bills) == 0 {
			return out, errors.New("no bills were given")
		}
		seen, onTrip := map[claimKey]bool{}, map[claimKey]string{}
		var used []string
		for _, p := range in.Bills {
			k, trip := claimKey{p.AgencyID, p.BillID}, claimKey{p.AgencyID, p.TripID}
			if seen[k] || blank(p.BillID) || p.BillDate == "" {
				return out, fmt.Errorf("bill %q needs its own bill_id and a bill_date", p.BillID)
			}
			seen[k] = true
			if other := onTrip[trip]; other != "" {
				p.OtherBills = append(slices.Clone(p.OtherBills), other)
			}
			onTrip[trip] = p.BillID
			for _, c := range p.Coverage {
				if !has(payerKinds, c.Kind) || !has([]string{"paid", "denied", "waiting", "not_billed"}, c.Decision) || c.Decision == "denied" && !has(denialCauses, c.DenialCause) {
					return out, fmt.Errorf("bill %s: each coverage needs a payer kind, a decision (paid, denied, waiting or not_billed) and, if denied, a denial_cause: %s", p.BillID, strings.Join(denialCauses, ", "))
				}
			}
			t, ok := trips[trip]
			fs := checkBill(p, t, ok, asOf)
			file, err := b.store(p)
			if err != nil {
				return out, err
			}
			r := BillResult{p.AgencyID, p.TripID, p.BillID, decide(fs), fs, false}
			b.write(software, "bill_checked", ids{agency: p.AgencyID, trip: p.TripID, claim: p.ClaimID, ref: p.BillID}, billState{r, file})
			r.Released = b.s.bills[k].Released
			for _, f := range fs {
				used = append(used, f.Sources...)
			}
			switch r.Decision {
			case clear:
				out.Counts.Clear++
			case review:
				out.Counts.Review++
			default:
				out.Counts.Stop++
			}
			out.Results = append(out.Results, r)
		}
		out.Sources = cited(used)
		return out, nil
	})
}

func checkBill(p PatientBill, t Trip, haveTrip bool, asOf Date) []Finding {
	x := &exam{asOf: asOf}
	const who, owes, wait, copies, late = "right_person", "patient_owes", "plans_decided", "already_billed", "billed_in_time"
	switch {
	case !haveTrip:
		x.say(who, stop, "There is no chart for this trip, so nothing shows this person was carried.", "keep-records")
	case p.SentTo.DateOfService != "" && p.SentTo.DateOfService != t.DateOfService:
		x.say(who, stop, "The date of service on the bill is not the one in the chart.", "disclose-not-allowed")
	default:
		if why := (Shows{LastName: p.SentTo.LastName, FirstName: p.SentTo.FirstName, BirthDate: p.SentTo.BirthDate}).wrong(t); why != "" {
			x.say(who, stop, "This bill is addressed to someone who is not the patient in the chart: "+why+".", "disclose-not-allowed")
		}
		if d := t.Patient.DeathDate; d != "" {
			x.say(who, review, "The patient has died. A bill may only go to the estate, and only a person should send it.", "disclose-not-allowed", "U-balance-bill")
		}
	}
	x.settled(who, "The bill is addressed to the patient in the chart.", "disclose-not-allowed")

	// Medicare's limit is official. Other plans' limits depend on their contracts.
	law := "U-balance-bill"
	if slices.ContainsFunc(p.Coverage, func(c CoverageFact) bool {
		return c.Kind == medicare && !(c.Decision == "denied" && c.DenialCause == "not_active")
	}) {
		law = "assignment"
	}
	limit, known := int64(0), false
	for _, c := range p.Coverage {
		name := orElse(c.Name, words(c.Kind))
		if c.Decision == "waiting" || c.Decision == "not_billed" {
			x.say(wait, stop, name+" has not decided yet, so nobody knows what the patient owes.", law, "tx-bill-late")
			continue
		}
		if c.Decision == "denied" && c.DenialCause == "not_active" {
			continue // this plan did not cover the patient that day
		}
		switch {
		case yes(c.QMB):
			x.say(owes, stop, "The patient is a Qualified Medicare Beneficiary and may not be billed Medicare's share.", "qmb")
		case c.Kind == texasMedicaid:
			x.say(owes, stop, "The patient had Texas Medicaid that day and may not be billed for a covered trip.", "tx-medicaid-no-bill", "medicaid-full")
		case c.Kind == otherMedicaid:
			x.say(owes, stop, "The patient had Medicaid that day. Its payment is payment in full.", "medicaid-full")
		case c.Kind == workersComp:
			x.say(owes, stop, "This was a work injury. The injured worker may not be billed.", "tx-work-injury")
		case c.Decision == "denied" && has([]string{"agency_mistake", "late_filing", "no_authorization"}, c.DenialCause):
			x.say(owes, stop, name+" refused the trip because of "+words(c.DenialCause)+". That is not the patient's debt.", law)
		case c.Decision == "denied" && c.Kind == medicare && c.DenialCause == "not_medically_necessary":
			if p.Notice == nil || p.Notice.SignedDate == "" || haveTrip && p.Notice.SignedDate > t.DateOfService {
				x.say(owes, stop, "Medicare refused the trip as not medically necessary, and the patient signed no notice before it.", "patient-did-not-know", "patient-notice", "U-notice")
			} else {
				x.say(owes, review, "Medicare refused the trip as not medically necessary. The patient signed a notice on "+string(p.Notice.SignedDate)+". A person must read it before billing.", "patient-notice", "U-notice")
			}
			limit, known = p.AmountCents, true
		case c.Decision == "denied":
			x.say(owes, review, name+" refused the trip ("+words(c.DenialCause)+"). A person must confirm that the patient owes it.", "U-balance-bill")
			limit, known = p.AmountCents, true
		default:
			if !known || c.PatientOwesCents < limit {
				limit, known = c.PatientOwesCents, true // the last plan's figure is what is left
			}
		}
	}
	if len(p.Coverage) == 0 {
		if yes(p.NoCoverage) {
			limit, known = p.AmountCents, true
			x.say(owes, note, "Someone confirmed the patient had no coverage.", "U-balance-bill")
		} else {
			x.say(owes, stop, "Nobody confirmed whether the patient had any coverage that day.", "tx-bill-late")
		}
	}
	if left := limit - p.PaidCents; known && p.AmountCents > left {
		x.say(owes, stop, fmt.Sprintf("The bill asks for %s, but the patient owes at most %s.", dollars(p.AmountCents), dollars(max(left, 0))), law)
	}
	if p.AmountCents <= 0 {
		x.say(owes, stop, "The bill asks for nothing.", law)
	}
	x.settled(owes, "The amount is no more than the patient owes.", law)
	x.settled(wait, "Every plan on file has decided.", law, "tx-bill-late")
	if len(p.OtherBills) > 0 {
		x.say(copies, stop, "Bill "+strings.Join(p.OtherBills, ", ")+" is already out for this trip.", law)
	}
	x.settled(copies, "No other bill is out for this trip.", law)
	if haveTrip && len(p.Coverage) > 0 {
		// Texas gives until the first day of the 11th month after the trip.
		d := t.DateOfService.time()
		last := Date(time.Date(d.Year(), d.Month()+11, 1, 0, 0, 0, 0, time.UTC).Format(dayFormat))
		switch {
		case p.FirstBilled == "":
			x.say(late, note, "Nobody recorded when the first plan was billed. In Texas, a late bill to the plan can bar the patient's bill.", "tx-bill-late")
		case p.FirstBilled > last:
			x.say(late, stop, "The first plan was billed after "+string(last)+". Texas bars billing the patient what the plan would have paid.", "tx-bill-late")
		}
		x.settled(late, "The first plan was billed in time.", "tx-bill-late")
	}
	return x.out
}

type BillReleaseIn struct {
	Signer
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id"`
	BillID   string `json:"bill_id"`
	Reason   string `json:"reason"`
}

// BillRelease lets a person send a patient's bill that a check held for them.
func (b *Book) BillRelease(in BillReleaseIn) (BillResult, error) {
	return do(b, func() (BillResult, error) {
		s := b.s.bills[claimKey{in.AgencyID, in.BillID}]
		if s == nil || s.Decision != review {
			return BillResult{}, fmt.Errorf("bill %q is not waiting for a person", in.BillID)
		}
		who, err := b.sign(in.Signer, mayClaims)
		if err != nil {
			return BillResult{}, err
		}
		if len(strings.Fields(in.Reason)) < 3 {
			return BillResult{}, errors.New("say in \"reason\" what you looked at and why the patient owes this")
		}
		b.write(who, "bill_released", ids{agency: s.AgencyID, trip: s.TripID, ref: s.BillID}, billRelease{in.By, b.day(in.AsOf), in.Reason, s.File})
		return b.s.bills[claimKey{in.AgencyID, in.BillID}].BillResult, nil
	})
}
