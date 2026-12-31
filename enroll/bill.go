package enroll

import (
	"errors"
	"slices"
	"time"
)

// Trip is one trip and the payer it would go to.
type Trip struct {
	AgencyID    string `json:"agency_id"`
	TripID      string `json:"trip_id"`
	ClaimID     string `json:"claim_id,omitempty"`
	PayerID     string `json:"payer_id"`
	ServiceDate string `json:"service_date"`
	PickupState string `json:"pickup_state"`
	VehicleID   string `json:"vehicle_id,omitempty"`
	PaidCents   int64  `json:"paid_cents,omitempty"`
}

// Answer says whether the trip may be billed. Anything but "yes" also means the
// patient is not to be billed in the payer's place.
type Answer struct {
	AgencyID            string   `json:"agency_id"`
	TripID              string   `json:"trip_id"`
	ClaimID             string   `json:"claim_id,omitempty"`
	PayerID             string   `json:"payer_id"`
	AsOf                string   `json:"as_of"`
	RecordVersion       int      `json:"record_version"`
	MayBill             string   `json:"may_bill"`
	Patient             string   `json:"patient"`
	Reasons             []Reason `json:"reasons"`
	Notes               []Reason `json:"notes"`
	FileBy              string   `json:"file_by,omitempty"`
	FileByWhy           string   `json:"file_by_why,omitempty"`
	OverpaymentToReview int64    `json:"overpayment_to_review_cents"`
}

// Reason is one thing in the way (or worth knowing) and what to do about it.
type Reason struct {
	Code string `json:"code"`
	Say  string `json:"say"`
	Do   string `json:"do"`
}

const (
	yes  = "yes"
	hold = "hold"
	no   = "no"
)

func (a *Answer) block(result, code, say, do string) {
	if a.MayBill != no {
		a.MayBill = result
	}
	for _, r := range a.Reasons {
		if r.Code == code {
			return
		}
	}
	a.Reasons = append(a.Reasons, Reason{code, say, do})
}

func (a *Answer) note(code, say, do string) {
	a.Notes = append(a.Notes, Reason{code, say, do})
}

func (a *Answer) by(date, why string) {
	if a.FileBy == "" || date < a.FileBy {
		a.FileBy, a.FileByWhy = date, why
	}
}

// Check answers for one trip, as things stand on the day asOf.
func (r *Record) Check(t Trip, asOf string) (*Answer, error) {
	switch _, ok := day(t.ServiceDate); {
	case !ok:
		return nil, errors.New("service_date must be a date like 2026-12-30")
	case t.AgencyID != r.AgencyID:
		return nil, errors.New("the trip belongs to another agency")
	case t.TripID == "" || t.PayerID == "":
		return nil, errors.New("trip_id and payer_id must be filled in")
	case !state(t.PickupState):
		return nil, errors.New("pickup_state must be two capital letters")
	case t.PaidCents < 0:
		return nil, errors.New("paid_cents must not be below zero")
	}
	if _, ok := day(asOf); !ok {
		return nil, errors.New("as_of must be a date like 2026-12-30")
	}
	a := &Answer{AgencyID: t.AgencyID, TripID: t.TripID, ClaimID: t.ClaimID, PayerID: t.PayerID, AsOf: asOf,
		RecordVersion: r.Version, MayBill: yes, Patient: "as_usual", Reasons: []Reason{}, Notes: []Reason{}}
	r.licensed(a, t, asOf)
	p := r.payer(t.PayerID)
	if p == nil {
		a.block(hold, "payer_unknown", "Nothing is recorded about this agency and this payer.", "Find out whether the agency is enrolled, and record it.")
	} else {
		p.enrolled(a, t.ServiceDate, asOf)
		for _, id := range p.AlsoNeeds {
			// The other payer's own filing day is not this claim's.
			b := &Answer{MayBill: yes}
			r.payer(id).enrolled(b, t.ServiceDate, asOf)
			for _, x := range b.Reasons {
				a.block(b.MayBill, id+":"+x.Code, "This payer also needs "+id+". "+x.Say, x.Do)
			}
		}
		p.fileBy(a, t.ServiceDate)
	}
	if t.ServiceDate > asOf && a.MayBill == no {
		a.MayBill = hold // the trip has not happened; things can still be put right
	}
	if a.FileBy != "" && a.FileBy < asOf && a.MayBill == yes && t.PaidCents == 0 {
		a.block(hold, "filing_day_passed", "The last day to file was "+a.FileBy+".", "Look for proof that it was filed in time, or for an exception. Do not write it off without a person's approval.")
	}
	if a.MayBill != yes {
		a.Patient = "do_not_bill"
	}
	if a.MayBill == no && t.PaidCents > 0 {
		a.OverpaymentToReview = t.PaidCents
		a.block(no, "paid_but_not_allowed", "The payer has paid for a trip it did not owe.", "Have compliance look at it now. Medicare and Medicaid money must be reported and returned within 60 days once it is known to be an overpayment.")
	}
	return a, nil
}

// licensed checks the state license, and the vehicle's when the agency records those.
func (r *Record) licensed(a *Answer, t Trip, asOf string) {
	look := func(code, what string, match func(License) bool, need bool) {
		var known, running bool
		var last *License
		first := ""
		for i := range r.Licenses {
			l := &r.Licenses[i]
			if !match(*l) {
				continue
			}
			known = true
			if first == "" || l.From < first {
				first = l.From
			}
			if l.From <= t.ServiceDate && (last == nil || l.To > last.To) {
				last = l
			}
			if inside(t.ServiceDate, l.From, l.To) && !l.off(t.ServiceDate) {
				running = true
			}
		}
		switch {
		case running, !known && !need:
		case !known:
			a.block(hold, code+"_unknown", "No "+what+" for "+t.PickupState+" is recorded.", "Record the license, or the agreement that lets the agency pick up patients there.")
		case t.ServiceDate < first:
			a.block(hold, code+"_unknown", "The recorded "+what+" starts on "+first+", after the trip.", "Record the license that was in force before it.")
		case inside(t.ServiceDate, last.From, last.To):
			a.block(no, code+"_suspended", "The "+what+" was suspended on the day of the trip.", "Have compliance look at it.")
		case last.RenewalFiled != "" && last.RenewalFiled <= last.To:
			a.block(hold, code+"_renewal_open", "The "+what+" ran out on "+last.To+". Its renewal was filed on "+last.RenewalFiled+", with no answer recorded.", "Get the new license and record its first day.")
		default:
			a.block(no, code+"_lapsed", "The "+what+" ran out on "+last.To+", before the trip.", "Have compliance look at it. If it was renewed, record the new license.")
		}
	}
	look("license", "state license", func(l License) bool {
		return l.State == t.PickupState && (l.Kind == "ems_provider" || l.Kind == "agreement")
	}, true)
	if t.VehicleID != "" {
		look("vehicle", "permit of vehicle "+t.VehicleID, func(l License) bool {
			return l.Kind == "vehicle" && l.State == t.PickupState && l.VehicleID == t.VehicleID
		}, false)
	}
}

func (l *License) off(d string) bool {
	return slices.ContainsFunc(l.Suspended, func(s Span) bool { return inside(d, s.From, s.To) })
}

// enrolled checks the payer's own books, for the day of the trip and for today.
func (p *Payer) enrolled(a *Answer, d, asOf string) {
	if p.Enrollment == "not_required" {
		return
	}
	switch {
	case p.ApprovedDate == "" && p.FiledDate == "":
		a.block(hold, "not_enrolled", "The agency has not applied to this payer.", "Apply now. Medicare counts from the day it receives the application, so every day of waiting can cost trips.")
		return
	case p.ApprovedDate == "":
		a.block(hold, "enrollment_open", "The application of "+p.FiledDate+" is not approved yet.", "Hold the claim, and ask the payer how the application stands.")
		if p.Kind == "medicare" && d < plus(p.FiledDate, -30) {
			a.block(hold, "long_before_filing", "The trip is more than 30 days older than the application, which is as far back as Medicare normally lets a new supplier bill.", "Expect a no. Only a declared disaster can stretch it to 90 days.")
		}
		return
	case d < p.BillFromDate:
		a.block(no, "before_enrollment", "The trip is older than "+p.BillFromDate+", the first day the payer lets the agency bill.", "If the approval letter has an earlier day, correct the record. Otherwise a person decides whether to appeal the date.")
	}
	for _, g := range p.Gaps {
		shut := inside(asOf, g.From, g.To)
		if inside(d, g.From, g.To) {
			switch {
			case g.Kind == "stayed" && g.Restored:
				a.note("stay_restored", "Medicare had paused the agency on the day of the trip, and later lifted it in time.", "Send the claim, again if it was rejected during the pause.")
			case g.Kind == "stayed" && shut:
				a.block(hold, "stayed", "Medicare has paused the agency since "+g.From+".", "Fix what the notice asks for before the pause runs out. Then these trips can still be paid.")
			case g.Kind == "stayed":
				a.block(hold, "stay_not_restored", "The pause ended on "+g.To+", and nobody has recorded that Medicare found things in order.", "Get Medicare's notice. Without it the trip cannot be paid.")
			default:
				a.block(no, g.Kind, "The agency was shut out ("+g.Kind+") on the day of the trip.", "Do not send the claim. A person decides whether to fight the payer's decision.")
			}
			continue
		}
		if d >= g.From {
			continue
		}
		// The trip is from before the gap. A stay only stops trips made during it.
		if g.Kind == "stayed" {
			continue
		}
		if g.Kind == "revoked" && p.Kind == "medicare" {
			a.by(plus(g.From, 60), "Medicare takes claims from before a revocation for 60 days")
		} else if shut && g.Kind != "revoked" {
			a.block(hold, "shut_out_now", "The trip was in good time, but the payer is not taking the agency's claims now ("+g.Kind+" since "+g.From+").", "Get the enrollment going again, then send the claim. Mind the last filing day.")
		} else if shut {
			a.block(hold, "shut_out_now", "The payer has shut the agency out since "+g.From+".", "Ask the payer how to send claims for trips before that day.")
		}
	}
	due, filed := p.RevalidationDue, p.RevalidationFiled
	if due == "" || due >= asOf || filed != "" && filed <= due {
		return
	}
	if d > due || p.Kind != "medicare" {
		a.block(hold, "revalidation_missed", "The enrollment had to be renewed by "+due+", and that did not happen in time.", "Renew it today and ask the payer from which day it counts. Record any gap.")
	} else {
		a.note("revalidation_missed", "The enrollment had to be renewed by "+due+", and that did not happen in time.", "Renew it today. The payer may stop payments.")
	}
}

// fileBy works out the last day the payer takes the claim.
func (p *Payer) fileBy(a *Answer, d string) {
	t, _ := day(d)
	switch {
	case p.Kind == "medicare":
		last := t.AddDate(1, 0, 0)
		if t.Month() == time.February && t.Day() == 29 {
			last = last.AddDate(0, 0, -1) // AddDate goes on to March 1
		}
		a.by(last.Format(time.DateOnly), "Medicare: one calendar year after the trip")
	case p.Kind == "texas_medicaid":
		last, why := plus(d, 95), "Texas Medicaid: 95 days after the trip"
		if p.NumberIssuedDate > d {
			last, why = plus(p.NumberIssuedDate, 95), "Texas Medicaid: 95 days after the new provider number was issued"
		}
		if end := plus(d, 365); end < last {
			last, why = end, "Texas Medicaid: never more than 365 days after the trip"
		}
		a.by(last, why)
	case p.FilingLimitDays > 0:
		a.by(plus(d, p.FilingLimitDays), "The payer's filing limit in the record")
	default:
		a.note("filing_limit_unknown", "No filing limit is recorded for this payer.", "Look it up in the contract and record it.")
	}
}
