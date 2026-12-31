package main

import (
	"fmt"

	"loadedmile/learning"
	"loadedmile/world"
)

type learnScore struct {
	Trips        int                    `json:"trips"`
	Claims       int                    `json:"claims"`
	Denials      int                    `json:"denials"`
	AsOf         string                 `json:"lost_money_as_of"`
	Lost         map[string]*foundScore `json:"lost_money"`
	LostCents    int64                  `json:"lost_money_cents"`
	TrainedTo    string                 `json:"prediction_trained_to"`
	Accuracy     *learning.Accuracy     `json:"prediction"`
	PredictError string                 `json:"prediction_error,omitempty"`
}

// foundScore compares what the finder listed with what is really there.
type foundScore struct {
	Real   int               `json:"really_there"`
	Found  int               `json:"found"`
	Extra  int               `json:"listed_but_not_there"`
	Sample map[string]string `json:"examples,omitempty"`
}

func strp(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// learn turns the year that just happened into the learning part's history.
func learn(w *world.World, offices []*office) (*learnScore, error) {
	last := offices[0].day
	b := &learning.Book{MadeUp: true, AsOf: last, Questions: []learning.Question{}, Decisions: []learning.Decision{}}
	for _, p := range w.Payers {
		kind := map[string]string{"texas_medicaid": "medicaid", "medicaid_plan": "medicaid", "medicare_supplement": "commercial", "auto_no_fault": "auto", "workers_comp": "commercial"}[p.Kind]
		if kind == "" {
			kind = p.Kind
		}
		days := p.FilingDays
		if days == 0 {
			days = 365
		}
		b.Payers = append(b.Payers, learning.Payer{PayerID: p.PayerID, Name: p.Name, Kind: kind, FilingLimitDays: days, AppealLimitDays: p.AppealDays})
	}
	b.Payers = append(b.Payers, learning.Payer{PayerID: "SELF", Name: "Self pay", Kind: "self_pay"})
	short := map[string]string{} // trips paid too little, and when
	for _, o := range offices {
		b.Agencies = append(b.Agencies, learning.Agency{AgencyID: o.id, Name: o.a.Name})
		for _, f := range o.trips {
			t := f.t
			x := learning.Trip{TripID: t.TripID, AgencyID: o.id, ServiceDate: t.Date, PayerID: "SELF", BaseCode: t.Code, Emergency: t.Kind == world.Emergency, Repetitive: t.Kind == world.Dialysis, MilesTenths: int(t.Miles), CrewID: t.Crew[0].UserID, ChartDoneOn: strp(t.ChartDone)}
			x.Origin, x.Destination = t.Origin.Letter(), t.Dest.Letter()
			if !t.Key.Payable {
				x.NotBillableReason = t.Key.Why
			}
			allowed := w.Allowed(t)
			if len(t.Covers) > 0 {
				x.PayerID = t.Covers[0].Payer.PayerID
				x.ExpectedAllowedCents = &allowed
			}
			b.Trips = append(b.Trips, x)
			if f.sentOn == "" || f.claimID == "" || len(t.Covers) == 0 {
				continue
			}
			facts := learning.Facts{Authorization: "not_needed", Certification: "not_needed", Signature: "on_file", Eligibility: "active", PickupAddress: "complete", RunReport: "attached"}
			if t.Auth != nil {
				facts.Authorization = "on_file"
			}
			if t.PCS != nil {
				facts.Certification = "on_file"
			}
			if t.Has("old_coverage") || t.Has("unchecked_typo") {
				facts.Eligibility = "unchecked"
			}
			var charge int64
			if c := o.claim(f.claimID); c != nil {
				for _, l := range c.Lines {
					if l.TripID == t.TripID || l.TripID == "" && f.with == nil {
						charge += l.ChargeCents
					}
				}
			}
			b.Claims = append(b.Claims, learning.Claim{ClaimID: f.ticket(f.claimID), TripID: t.TripID, AgencyID: o.id, PayerID: x.PayerID, CreatedOn: f.firstSent, SentOn: strp(f.firstSent), ChargeCents: charge, ExpectedAllowedCents: x.ExpectedAllowedCents, Facts: facts})
		}
		o.answers(b, short)
	}
	s := &learnScore{Trips: len(b.Trips), Claims: len(b.Claims), Denials: len(b.Denials), Lost: map[string]*foundScore{}, AsOf: fmt.Sprintf("%d-12-31", w.Year), TrainedTo: fmt.Sprintf("%d-08-31", w.Year)}
	if err := b.Prepare(); err != nil {
		return nil, err
	}
	then := b.At(s.AsOf)
	lost := learning.FindLost(then)
	listed := map[string]string{}
	for _, a := range lost.Agencies {
		s.LostCents += a.CollectibleCents + a.LikelyLostCents
		for _, i := range a.Items {
			listed[i.TripID] = i.Kind
		}
	}
	real := map[string]string{}
	for _, o := range offices {
		for _, f := range o.trips {
			t := f.t
			if !t.Key.Payable || len(t.Covers) == 0 {
				continue
			}
			switch by := t.Covers[0].Payer.FileBy(t.Date); {
			case f.firstSent == "" || f.firstSent > s.AsOf:
				if by < s.AsOf {
					real[t.TripID] = learning.MissedDeadline
				} else if world.DaysBetween(t.ChartDone, s.AsOf) > 3 || t.ChartDone > s.AsOf && world.DaysBetween(t.Date, s.AsOf) > 3 {
					real[t.TripID] = learning.Unbilled
				}
			case short[t.TripID] != "" && short[t.TripID] <= s.AsOf:
				real[t.TripID] = learning.Underpaid
			}
		}
	}
	for _, k := range []string{learning.Unbilled, learning.MissedDeadline, learning.Underpaid} {
		x := &foundScore{Sample: map[string]string{}}
		s.Lost[k] = x
		for id, kind := range real {
			if kind != k {
				continue
			}
			x.Real++
			if listed[id] == k {
				x.Found++
			} else if e := x.Sample["not found"]; e == "" || id < e {
				x.Sample["not found"] = id
			}
		}
		for id, kind := range listed {
			if kind == k && real[id] != k {
				x.Extra++
				if e := x.Sample["not there"]; e == "" || id < e {
					x.Sample["not there"] = id
				}
			}
		}
	}
	acc, err := learning.Measure(b, s.TrainedTo)
	if err != nil {
		s.PredictError = err.Error()
	} else {
		acc.Bands, acc.ByAgency, acc.ByPayer = nil, nil, nil
		s.Accuracy = acc
	}
	return s, nil
}

// ticket is a claim's number here. The learning part takes one trip for each
// claim, so the second ride of a Texas Medicaid day gets a number of its own.
func (f *file) ticket(claimID string) string {
	if f.with != nil {
		return claimID + "/" + f.t.TripID
	}
	return claimID
}

// answers reads the payments software's ledger: every payment and denial of a
// first payer, on the day it came.
func (o *office) answers(b *learning.Book, short map[string]string) {
	type sum struct {
		f                               *file
		date, claim, reason             string
		paid, allowed, share, seq, open int64
		undone                          bool
	}
	by, order := map[string]*sum{}, []string{}
	undone := map[string]bool{}
	for _, p := range o.last.State.Postings {
		if p.Reverses != "" {
			undone[p.Reverses] = true
		}
	}
	for _, p := range o.last.State.Postings {
		f := o.byNo[p.ClaimID]
		if g := o.byID[p.TripID]; g != nil && g.with != nil { // a ride on the claim of its day
			f = g
		}
		if p.Reverses != "" || f == nil || len(f.t.Covers) == 0 || p.PayerID != f.t.Covers[0].Payer.PayerID {
			continue
		}
		key := p.AnswerID + "|" + p.TripID
		x := by[key]
		if x == nil {
			x = &sum{f: f, date: p.Date, claim: f.ticket(p.ClaimID), undone: undone[p.AnswerID]}
			by[key] = x
			order = append(order, key)
		}
		x.paid += p.PaidCents
		allowed := p.ChargeCents
		for _, a := range p.Adjustments {
			switch {
			case a.Group == "PR":
				x.share += a.AmountCents
			case a.Reason == "45":
				allowed -= a.AmountCents
			case a.Reason == "253":
				x.seq += a.AmountCents
			default:
				allowed -= a.AmountCents
				x.reason = a.Group + "-" + a.Reason
				x.open += a.AmountCents
			}
		}
		x.allowed += allowed
	}
	paid := map[string]bool{}
	for i, id := range order {
		x := by[id]
		f := x.f
		if x.reason != "" {
			worked := world.AddDays(x.date, 14)
			b.Denials = append(b.Denials, learning.Denial{DenialID: fmt.Sprintf("%s-N%d", o.id, i), ClaimID: x.claim, TripID: f.t.TripID, AgencyID: o.id, DeniedOn: x.date, ReasonCode: x.reason, AmountCents: x.open, WorkedOn: &worked})
			continue
		}
		if x.undone || paid[x.claim] { // taken back, or the same ride paid twice
			continue
		}
		paid[x.claim] = true
		b.Payments = append(b.Payments, learning.Payment{PaymentID: fmt.Sprintf("%s-Y%d", o.id, i), ClaimID: x.claim, TripID: f.t.TripID, AgencyID: o.id, PaidOn: x.date, AllowedCents: x.allowed, PaidCents: x.paid, PatientCents: x.share, SequestrationCents: x.seq})
		if o.w.Allowed(f.t)-x.allowed > 100 {
			short[f.t.TripID] = x.date
		}
	}
}

func (l *learnScore) line() string {
	real, found, extra := 0, 0, 0
	for _, x := range l.Lost {
		real, found, extra = real+x.Real, found+x.Found, extra+x.Extra
	}
	out := fmt.Sprintf("Found %s of %s places where money was lost, %d false", n(found), n(real), extra)
	if a := l.Accuracy; a != nil && a.Model.Caught == 0 {
		out += ". It flagged no claim as likely to be denied, because nothing known before sending told denied claims from paid ones"
	} else if a != nil {
		out += fmt.Sprintf(". Its denial flags caught %d of %d, and %.1f%% of flags were right", a.Model.Caught, a.TestDenied, a.Model.Precision*100)
	}
	return out
}
