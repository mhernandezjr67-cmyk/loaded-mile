package cases

import (
	"fmt"

	"loadedmile/audits/rules"
)

// Own is the agency's look at its own claims, with the duty to give money back.
type Own struct {
	State         string `json:"state"` // new, looking, disclosed, returning or returned
	FoundOn       string `json:"found_on,omitempty"`
	ReturnBy      string `json:"return_by,omitempty"` // empty while a disclosure stops the days
	DaysUsed      int    `json:"days_used"`
	OverCents     int64  `json:"over_cents"` // found in the claims themselves
	TooOldCents   int64  `json:"too_old_cents"`
	ReturnedCents int64  `json:"returned_cents"`
	Report        string `json:"report,omitempty"` // how a sample was drawn and projected, for the report
}

func (l *looker) own() {
	o := &Own{State: "new"}
	l.v.Own = o
	for _, e := range l.c.Events {
		if e.Type == "returned" {
			o.ReturnedCents += e.Cents
		}
	}
	found := l.first("found")
	if found == nil {
		for _, k := range l.v.Claims {
			if k.OverCents > 0 {
				l.say("act", "say_found", "own.return", "Money was found that the agency should not have. Write down the day somebody first knew it: the 60 days count from then.")
				break
			}
		}
		return
	}
	o.FoundOn, o.State = found.On, "returning"
	r := rules.Get("own.return")
	limit := rules.Get("own.look").Days
	look, ended := l.first("look_started"), l.c.last("look_ended")
	lookMost := rules.Add(found.On, limit)

	// Walk the days: those of a prompt look, and those of a disclosure, do not count.
	stopped := func(day string) bool {
		if look != nil && look.On <= rules.Add(found.On, r.Days) && day >= look.On && day < lookMost && (ended == nil || day < ended.On) {
			return true
		}
		in := false
		for _, e := range l.c.Events {
			if e.On > day {
				break
			}
			switch e.Type {
			case "disclosed":
				in = true
			case "disclosure_ended":
				in = e.Outcome == "settled"
			}
		}
		return in
	}
	day, used := found.On, 0
	for n := 0; used < r.Days && n < 4000; n++ {
		if !stopped(day) {
			used++
			if day < l.today {
				o.DaysUsed++
			}
		}
		day = rules.Add(day, 1)
	}
	if used == r.Days {
		o.ReturnBy = day
	}

	settled := false
	for _, e := range l.c.Events {
		settled = settled || e.Type == "disclosure_ended" && e.Outcome == "settled"
	}
	back := l.c.last("returned")
	done := ""
	if back != nil {
		done = back.On
	}
	switch {
	case settled:
		o.State = "returned"
		l.say("know", "settled", "own.return", "The case was settled with the government, which stands in the place of a report.")
	case o.ReturnBy == "":
		o.State = "disclosed"
		l.say("know", "disclosed", "own.return", "The 60 days stand still while the disclosure is open.")
	default:
		d := l.due("must", "return", "own.return", "Report and return the money", o.ReturnBy, done)
		if look != nil && ended == nil && back == nil && l.today < lookMost {
			o.State = "looking"
			d.What = "Report and return the money, if the look lasts as long as it may"
			l.due("must", "look_ends", "own.look", "The look for more of the same must end", lookMost, "")
		}
	}
	if look != nil && look.On > rules.Add(found.On, r.Days) {
		l.say("act", "look_too_late", "own.look", "The look began after the 60 days were over, so it stopped nothing.")
	} else if look == nil && back == nil {
		l.say("know", "look", "own.look", "If the same mistake may be in other claims, begin the look now and write the day down. %s", rules.Get("own.look").Text)
	}

	since := rules.Add(found.On, 0)
	if t, err := rules.Parse(found.On); err == nil {
		since = t.AddDate(-rules.Get("own.years").Years, 0, 0).Format(rules.Day)
	}
	old, noDay := 0, 0
	for _, k := range l.v.Claims {
		if k.OverCents == 0 {
			continue
		}
		if k.ReceivedOn == "" {
			noDay++
		}
		if k.ReceivedOn != "" && k.ReceivedOn < since {
			o.TooOldCents += k.OverCents
			old++
			continue
		}
		o.OverCents += k.OverCents
	}
	if old > 0 {
		l.say("know", "too_old", "own.years", "%d claims were paid before %s, which is more than 6 years before the money was found. They are left out of the sum.", old, since).Cents = o.TooOldCents
	}
	if noDay > 0 {
		l.say("act", "no_received_day", "own.years", "%d claims do not say when their money came, so nobody can tell whether they are older than 6 years. They are counted.", noDay)
	}
	if ended != nil && ended.Sample != nil {
		l.v.Check = l.checkSample(ended.Sample, 0)
		if e := l.v.Check.Now; e != nil {
			o.Report = l.report(ended.Sample, e)
			l.say("know", "projected", "own.return", "Projected over all claims, %s was paid too much, and at least %s with 90 percent certainty. The rule asks for a sound method and for its description in the report, and does not say which of the two figures to use. A person, with a lawyer, decides.", Dollars(e.PointCents), Dollars(e.LowerCents))
		}
	}
	if back != nil {
		o.State = "returned"
		if ended == nil || ended.Sample == nil {
			if d := o.OverCents - o.ReturnedCents; d != 0 {
				word := "less"
				if d < 0 {
					word, d = "more", -d
				}
				l.say("act", "returned_differs", "own.return", "%s was returned, which is %s %s than the findings add up to.", Dollars(o.ReturnedCents), Dollars(d), word).Cents = d
			}
		}
	}
}

func (l *looker) first(typ string) *Event {
	for i := range l.c.Events {
		if l.c.Events[i].Type == typ {
			return &l.c.Events[i]
		}
	}
	return nil
}

// report describes the sample the way 42 CFR 401.305(d) asks for.
func (l *looker) report(s *Sample, e *Estimate) string {
	units, paid := 0, int64(0)
	for _, p := range s.Strata {
		units += p.Units
		paid += p.PaidCents
	}
	t := fmt.Sprintf("The amount was projected from a random sample. The list held %d claims, for which %s was paid", units, Dollars(paid))
	if len(s.Strata) > 1 {
		t += fmt.Sprintf(", in %d parts that were sampled separately", len(s.Strata))
	}
	t += fmt.Sprintf(". %d claims were drawn by chance and each was reviewed.", l.v.Check.Units)
	if s.RandomSeed != "" {
		t += fmt.Sprintf(" The draw can be repeated: the claims were put in order by claim number, each was given the first 8 bytes of the SHA-256 of \"%s|claim number\", and the lowest were taken.", s.RandomSeed)
	}
	return t + fmt.Sprintf(" The claims reviewed were overpaid by %s on balance, with underpaid claims counted against overpaid ones. By the mean for each claim, the whole list was overpaid by %s. The lower limit of a one-sided 90 percent interval, by Student's t and with the correction for a limited number, is %s.", Dollars(l.v.Check.SampleOverCents), Dollars(e.PointCents), Dollars(e.LowerCents))
}
