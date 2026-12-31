package world

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"loadedmile/claims/engine"
)

// Texas Medicaid takes one claim for all the rides of a patient's day. A second
// claim for the same day is denied, and a ride found later comes in only on a
// replacement that carries them all. This file is that payer.

// part is one ride on a claim for a whole day.
type part struct {
	t    *Truth
	c    claim
	paid int64
}

// rides takes a claim apart. Every base rate starts a ride, and the miles after it are its own.
func rides(c claim) (out []claim) {
	for _, l := range c.Lines {
		if l.Code != "A0425" || len(out) == 0 {
			x := c
			x.Lines, x.Cents = nil, 0
			out = append(out, x)
		}
		x := &out[len(out)-1]
		x.Lines, x.Cents = append(x.Lines, l), x.Cents+l.Cents
	}
	return out
}

// dayOf finds the rides on a claim to Texas Medicaid as the first payer.
func (w *World) dayOf(c claim) (whole []part) {
	if c.OA == oaMedicaid {
		for _, x := range rides(c) {
			if t := w.find(x); t != nil && t.first() == oaMedicaid {
				whole = append(whole, part{t: t, c: x})
			}
		}
	}
	return
}

// takeDay is Texas Medicaid's front door saying yes to a claim.
func (w *World) takeDay(list []part, whole claim) {
	for _, old := range list[0].t.Taken {
		if old.ClaimID == whole.ID {
			return
		}
	}
	k := key(whole.OA, whole.Member, whole.Day)
	for _, p := range list {
		if t := p.t; t.PayerPaid[whole.OA] > 0 && !(whole.Freq == "7" && whole.Original != "") {
			w.Problems = append(w.Problems, fmt.Sprintf("trip %s was billed to %s again after it had paid", t.TripID, whole.OA))
		}
		p.t.Taken = append(p.t.Taken, Taken{OA: whole.OA, ClaimID: whole.ID, Frequency: whole.Freq, Cents: p.c.Cents, On: w.today()})
	}
	if len(list) > 1 {
		w.WholeDays++
	}
	w.byClaim[whole.ID] = claimRef{t: list[0].t, oa: whole.OA, c: whole, day: list}
	// After a denial, whoever may send no replacement by file sends a new claim.
	if open := w.days[k]; open != nil && whole.Freq != "7" && !(open.last != nil && open.last.status == "4" && len(open.list) == len(list)) {
		names := []string{}
		for _, p := range list {
			names = append(names, p.t.TripID)
		}
		w.Problems = append(w.Problems, fmt.Sprintf("Texas Medicaid got a second claim for %s, for trip %s. It wants one for the whole day", whole.Day, strings.Join(names, " and ")))
	}
	w.days[k] = &day{list: list, c: whole}
	if list[0].t.Payer == "silent" {
		return
	}
	wait := 12 + w.r.IntN(8)
	if list[0].t.Payer == "very_late" {
		wait = 190
	}
	w.later(wait, func() { w.decideDay(k) })
}

type day struct {
	list   []part
	c      claim
	last   *answer // what the payer said, and has not taken back
	appeal bool    // somebody explained why the rides were needed
}

func (w *World) decideDay(k string) {
	d := w.days[k]
	now := answer{status: "4", c: d.c, t: d.list[0].t}
	for _, p := range d.list {
		var one answer
		no := map[string]string{"necessity": "50", "records": "252", "necessity_upheld": "50", "not_covered": "204"}[p.t.Payer]
		if no != "" && (!d.appeal || p.t.Payer == "necessity_upheld" || p.t.Payer == "not_covered") {
			for _, l := range p.c.Lines {
				one.lines = append(one.lines, answerLine{s: l, adj: []adj{{"CO", no, l.Cents}}})
			}
		} else {
			one = w.price(p.t, p.c, 0)
			now.status = "1"
		}
		now.lines = append(now.lines, one.lines...)
		now.day = append(now.day, part{p.t, p.c, one.adds()})
		now.paid += one.adds()
		p.t.decided[d.c.OA]++
	}
	now.icn = w.newICN(d.c.OA)
	w.byICN[now.icn] = d.list[0].t
	at := d.c.OA + "|" + d.list[0].t.Agency
	if old := d.lastOf(w, k); old != nil {
		back := *old
		back.status, back.paid, back.lines, back.day = "22", -old.paid, nil, nil
		for _, l := range old.lines {
			x := answerLine{s: l.s, paid: -l.paid}
			x.s.Cents = -l.s.Cents
			for _, j := range l.adj {
				x.adj = append(x.adj, adj{j.group, j.reason, -j.cents})
			}
			back.lines = append(back.lines, x)
		}
		for _, p := range old.day {
			back.day = append(back.day, part{p.t, p.c, -p.paid})
		}
		w.answers[at] = append(w.answers[at], back)
	}
	w.answers[at] = append(w.answers[at], now)
	d.last = &now
	w.said[k] = &now
}

// lastOf is the standing answer for the day, from this claim or the one it replaces.
func (d *day) lastOf(w *World, k string) *answer {
	if d.last != nil {
		return d.last
	}
	return w.said[k]
}

// letterAboutDay reads an appeal or a question about a claim with several rides.
func (w *World) letterAboutDay(ref claimRef, appeal bool) {
	k := key(ref.c.OA, ref.c.Member, ref.c.Day)
	d := w.days[k]
	if d == nil || !appeal && d.last != nil {
		return // it answered already; the letters crossed
	}
	d.appeal = d.appeal || appeal
	w.later(25+w.r.IntN(8), func() { w.decideDay(k) })
}

// aboutTrip finds which ride a letter names, on a claim that carries several.
func (r claimRef) aboutTrip(text string) *Truth {
	for _, p := range r.day {
		if strings.Contains(text, p.t.TripID) {
			return p.t
		}
	}
	return r.t
}

// postForm prints a claim, reads it as the payer's mail room will, and mails it.
func (w *World) postForm(ctx context.Context, k work) error {
	var d struct {
		Claim string `json:"claim_id"`
		Form  string `json:"form"`
	}
	if err := json.Unmarshal(k.Detail, &d); err != nil {
		return err
	}
	var in struct {
		PDF   string        `json:"pdf_base64"`
		Claim *engine.Claim `json:"claim"`
	}
	if err := w.call(ctx, "GET", w.At.App+d.Form, w.as(k.AgencyID, "biller"), nil, &in); err != nil {
		return fmt.Errorf("the form for claim %s: %w", d.Claim, err)
	}
	pdf, err := base64.StdEncoding.DecodeString(in.PDF)
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF")) || in.Claim == nil || in.Claim.ClaimID != d.Claim {
		return fmt.Errorf("claim %s did not print", d.Claim)
	}
	p := in.Claim.Payer
	freq := in.Claim.Frequency
	if freq == "" {
		freq = "1"
	}
	c := claim{ID: d.Claim, Freq: freq, Original: in.Claim.OriginalNumber, OA: p.OfficeAllyID, Member: p.MemberID, Last: in.Claim.Patient.LastName, First: in.Claim.Patient.FirstName, Day: string(in.Claim.DateOfService), NPI: in.Claim.Agency.NPI, Cents: in.Claim.TotalCents}
	for i, l := range in.Claim.Lines {
		c.Lines = append(c.Lines, svc{Code: l.HCPCS, Mods: strings.Join(l.Modifiers, ":"), ID: fmt.Sprintf("%s-%d", d.Claim, i+1), Tenths: int64(l.Units) / 100, Cents: l.ChargeCents})
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.find(c)
	if t == nil {
		return fmt.Errorf("paper claim %s is about nobody: %+v", d.Claim, c)
	}
	w.Paper++
	whole := w.dayOf(c)
	w.later(4, func() {
		if len(whole) > 0 {
			w.takeDay(whole, c)
		} else {
			w.take(t, c)
		}
	})
	return nil
}
