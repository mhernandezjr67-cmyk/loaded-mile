package auth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/coverage/check"
	"loadedmile/coverage/x12"
)

// Waiting is a request without a final word from the payer.
type Waiting struct {
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
	PayerID  string `json:"payer_id"`
	From     string `json:"from"`
	To       string `json:"to"`
	CanAsk   bool   `json:"can_ask"` // the payer takes the 278 inquiry
	Result   Result `json:"result"`
}

func open(status string) bool {
	return status == "pending" || status == "unsure" || status == "needs_person"
}

// Waiting lists the requests of an agency, or of all, that nobody has decided,
// with the rides that come first at the top.
func (d *Desk) Waiting(agency string) []Waiting {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []Waiting{}
	for _, id := range d.order {
		f := d.asked[id]
		if !open(f.res.Status) || agency != "" && f.req.AgencyID != agency {
			continue
		}
		p := d.payer(f.req.PayerID)
		out = append(out, Waiting{f.req.AgencyID, f.req.TripID, f.req.PayerID, f.req.From, f.req.To, p != nil && p.Auth != nil && p.Auth.Inquiry != "", f.res})
	}
	slices.SortStableFunc(out, func(a, b Waiting) int { return strings.Compare(a.From, b.From) })
	return out
}

func (d *Desk) payer(id string) *check.Payer {
	for i := range d.Config.Payers {
		if d.Config.Payers[i].PayerID == id {
			return &d.Config.Payers[i]
		}
	}
	return nil
}

// Again asks the payer where a request stands. It opens nothing at the payer, so
// it may be asked again whatever happens. Only a case that is surely this
// request changes what is on file.
func (d *Desk) Again(ctx context.Context, id string) (*Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.asked[id]
	if f == nil {
		return nil, fmt.Errorf("%w: no request %s is on file", ErrConflict, id)
	}
	if !open(f.res.Status) {
		return nil, fmt.Errorf("%w: it is already %s", ErrConflict, f.res.Status)
	}
	p := d.payer(f.req.PayerID)
	if p == nil || p.Auth == nil || p.Auth.Inquiry == "" {
		return nil, bad("this payer does not say by computer where a request stands; call it")
	}
	if t, err := time.Parse(time.RFC3339, f.res.LookedAt); err == nil && d.Now().Sub(t) < time.Hour {
		out := f.res
		return &out, nil
	}
	var ag check.Agency
	for _, x := range d.Config.Agencies {
		if x.AgencyID == f.req.AgencyID {
			ag = x
		}
	}
	next := d.Trace
	if next == nil {
		next = check.NewTrace
	}
	trace, control := next()
	r := &f.req
	q := x12.AuthInquiry{Envelope: x12.Envelope{Test: d.Config.Test, SenderID: d.Config.SenderID, ReceiverID: p.Auth.ReceiverID, Control: control, Now: d.Now(), Separators: p.Separators},
		Purpose: p.Auth.Inquiry, PayerName: p.Name, PayerNumber: p.Auth.AskAs, ProviderName: ag.Name, NPI: ag.NPI, Trace: trace, LastName: r.LastName, FirstName: r.FirstName, MemberID: r.MemberID, BirthDate: r.BirthDate,
		Number: f.res.PayerRef, NumberKind: "NT", From: r.From, To: r.To}
	if r.Sex == "M" || r.Sex == "F" {
		q.Sex = r.Sex
	}
	if q.Number == "" {
		q.Purpose = "28" // without a number there is only the search
	}
	raw, err := q.Write()
	if err != nil {
		return nil, bad("%v", err)
	}
	if d.Keep != nil {
		if err := d.Keep(trace, raw, nil); err != nil {
			return nil, fmt.Errorf("nothing was asked, because it could not be saved first: %v", err)
		}
	}
	got, err := d.Carrier.ExchangeInquiry(ctx, p, raw)
	if errors.Is(err, check.ErrNotSent) || errors.Is(err, check.ErrSetup) {
		return nil, err
	}
	if len(got) > 0 && d.Keep != nil {
		if e := d.Keep(trace, raw, got); e != nil {
			return nil, fmt.Errorf("the answer came and could not be saved, so it does not count: %v", e)
		}
	}
	res := f.res
	if err != nil {
		res.Looked = "No usable answer: " + err.Error()
	} else if a, e := x12.ReadInquiry(got); e != nil {
		res.Looked = "The answer could not be read: " + e.Error()
	} else if c, why := d.mine(f, p, a, trace); c == nil {
		res.Looked = why
	} else {
		now := decide(r, p, &x12.AuthAnswer{Kind: "278", Traces: []string{trace}, Whole: c.Whole, Lines: c.Lines}, trace)
		if now.PayerRef == "" {
			now.PayerRef = res.PayerRef
		}
		now.RequestID, now.AskedOn, now.Trace, now.DecidedBy = r.RequestID, res.AskedOn, res.Trace, p.Name
		res, res.Looked = now, "The payer said where it stands"
	}
	res.LookedAt, res.LookedTrace = d.stamp(), trace
	if err := d.Log(Entry{At: d.stamp(), Event: "again", Result: &res}); err != nil {
		return nil, fmt.Errorf("the answer came and could not be saved, so it does not count: %v", err)
	}
	f.res = res
	out := res
	return &out, nil
}

// numbers are all the numbers a case goes by.
func numbers(c *x12.AuthCase) (list []string) {
	for _, x := range append([]*x12.Decision{c.Whole}, c.Lines...) {
		for _, n := range []string{x.Ref, x.Number, x.Before} {
			if n != "" {
				list = append(list, n)
			}
		}
	}
	return
}

// mine finds the one case that is this request, or says why there is none. The
// payer's own number settles it. Without one the case must be for the same days
// and the same kind of ride, and must not belong to another request of ours.
func (d *Desk) mine(f *file, p *check.Payer, a *x12.AuthAnswer, trace string) (*x12.AuthCase, string) {
	r := &f.req
	if a.Kind != "278" {
		return nil, p.Name + "'s system refused the question itself (" + a.Kind + ")"
	}
	if !slices.Contains(a.Traces, trace) {
		return nil, "The answer belongs to another question"
	}
	if len(a.Rejects) > 0 {
		x := a.Rejects[0]
		if x.Reason == "AA" || x.Reason == "62" {
			return nil, p.Name + " finds no such request. Call before a new one goes out: it may not be in its system yet"
		}
		return nil, fmt.Sprintf("%s could not look it up (%s, code %s)", p.Name, x.Where, x.Reason)
	}
	who := a.Person
	member := func(s string) string { return strings.ReplaceAll(x12.Clean(s), " ", "") }
	switch {
	case who.BirthDate != "" && who.BirthDate != r.BirthDate, who.MemberID != "" && member(who.MemberID) != member(r.MemberID),
		who.BirthDate == "" && who.MemberID == "" && x12.Clean(who.LastName) != x12.Clean(r.LastName):
		return nil, "The answer is about another person"
	}
	taken, twin := map[string]bool{}, false
	for id, o := range d.asked {
		if id == r.RequestID || o.req.PayerID != r.PayerID {
			continue
		}
		taken[o.res.Number], taken[o.res.PayerRef] = true, true
		// One that never arrived cannot be what the payer is showing.
		twin = twin || o.res.Status != "never_arrived" && alike(&o.req, r) && o.res.Number == "" && o.res.PayerRef == ""
	}
	var hits []*x12.AuthCase
	for _, c := range a.Cases {
		list := numbers(c)
		if f.res.PayerRef != "" && slices.Contains(list, x12.Clean(f.res.PayerRef)) || f.res.PayerRef != "" && slices.Contains(list, f.res.PayerRef) {
			return c, ""
		}
		if f.res.PayerRef != "" && c.Whole.Ref != "" || slices.ContainsFunc(list, func(n string) bool { return taken[n] }) {
			continue // it says it is another one
		}
		if same(r, c) {
			hits = append(hits, c)
		}
	}
	switch {
	case len(hits) == 0:
		return nil, p.Name + " shows nothing for these days and rides. Call before a new request goes out"
	case len(hits) > 1:
		return nil, p.Name + " shows more than one request for these days. Call and ask which one is ours"
	case twin:
		return nil, "We asked about these rides more than once, so the payer's answer could be about the other request. Call"
	}
	return hits[0], ""
}

func same(r *Request, c *x12.AuthCase) bool {
	dated, coded := false, false
	for _, x := range append([]*x12.Decision{c.Whole}, c.Lines...) {
		// A plan may approve more days than were asked for. The days of the rides say
		// which request it is; without them only the same days will do.
		if from, to := cmp.Or(x.RideFrom, x.From), cmp.Or(x.RideTo, x.To); from != "" {
			if from != r.From || to != r.To {
				return false
			}
			dated = true
		}
		if x.Code != "" {
			if x.Code != r.Code {
				return false
			}
			coded = true
		}
	}
	return dated && coded
}
