package engine

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Texas Medicaid wants every trip a patient took on one day on one claim. With
// JoinTexasDays the engine makes that claim. The first trip of the day carries
// it, and the results of the others say so.

// lastCall is how close to the filing deadline a finished trip stops waiting for
// another trip of the same day.
const lastCall = 14

// maxLines is how many lines of one claim Texas Medicaid's system reads.
const maxLines = 28

// holdOn adds a hold after the trip had already passed.
func (r *Result) holdOn(rule, why string, ask *Ask, src ...string) {
	r.Status, r.Claim, r.PaperOnly = Held, nil, false
	r.Holds = append(r.Holds, Hold{rule, why, Src(src...), ask})
	for i := range r.Checks {
		if r.Checks[i].Rule == rule {
			r.Checks[i] = Check{rule, "held", why}
		}
	}
}

// texasLater remembers a trip that goes to Texas Medicaid once another payer has
// answered. Medicare passes its claims on by itself, so those are not meant.
func (x *run) texasLater() {
	if x.payer == nil || x.medicare() {
		return
	}
	for _, p := range x.ordered[x.at+1:] {
		if p.Kind == TexasMedicaid {
			x.r.texasNext, x.r.with = x.texasKey(p), x.payer.Name
		}
	}
}

func (x *run) texasKey(p Payer) string {
	return strings.Join([]string{x.t.AgencyID, MemberKey(p.MemberID), string(x.t.DateOfService)}, "|")
}

func joinDays(b *Batch, rep *Report) {
	days, order, later := map[string][]int{}, []string{}, map[string]string{}
	for i, r := range rep.Results {
		if r.texasNext != "" && r.Status != NotBillable && later[r.texasNext] == "" {
			later[r.texasNext] = "Trip " + r.TripID + " of the same day goes to " + r.with + " first."
		}
		if r.texasDay == "" || r.Status == NotBillable {
			continue
		}
		if days[r.texasDay] == nil {
			order = append(order, r.texasDay)
		}
		days[r.texasDay] = append(days[r.texasDay], i)
	}
	for _, k := range order {
		if len(days[k]) > 1 || later[k] != "" {
			joinDay(b, rep, days[k], later[k])
		}
	}
}

func joinDay(b *Batch, rep *Report, day []int, waits string) {
	sort.SliceStable(day, func(i, j int) bool {
		x, y := &b.Trips[day[i]], &b.Trips[day[j]]
		if x.PickupTime != y.PickupTime {
			return x.PickupTime < y.PickupTime
		}
		return x.TripID < y.TripID
	})
	// Two trips that look alike may be one trip entered twice.
	alike := map[string]int{}
	for _, i := range day {
		c := rep.Results[i].Claim
		if c == nil {
			continue
		}
		look := c.Lines[0].HCPCS + strings.Join(c.Lines[0].Modifiers, " ")
		j, ok := alike[look]
		if !ok {
			alike[look] = i
			continue
		}
		if a := apart(b, rep, i, j); a != nil {
			for _, k := range [][2]int{{i, j}, {j, i}} {
				r := &rep.Results[k[0]]
				r.Notes = append(r.Notes, Note{"duplicate", a.AnsweredBy + " confirmed on " + string(a.AnsweredOn) + " that this and trip " + rep.Results[k[1]].TripID + " were two trips (" + a.Basis + "). Texas Medicaid denies a line that has the same day, code, modifiers and units as another one, so the second may need an appeal with both run reports.", Src("tx-duplicate")})
			}
			continue
		}
		for _, k := range [][2]int{{i, j}, {j, i}} {
			r, other := &rep.Results[k[0]], rep.Results[k[1]].TripID
			if r.Claim != nil {
				r.holdOn("duplicate", "Trip "+other+" on the same day has the same patient, service and route. Confirm there were two trips.", &Ask{What: SeparateTrips, TripIDs: []string{r.TripID, other}}, "tx-duplicate")
			}
		}
	}
	ready := []int{}
	for _, i := range day {
		if r := &rep.Results[i]; r.Claim != nil {
			ready = append(ready, i)
		} else if waits == "" {
			waits = "Trip " + r.TripID + " of the same day is held: " + r.Holds[0].Reason
		}
	}
	if len(ready) == 0 {
		return
	}
	if waits != "" {
		if left := Days(b.AsOf, rep.Results[ready[0]].FilingDeadline); left > lastCall {
			for _, i := range ready {
				rep.Results[i].holdOn("duplicate", "Texas Medicaid wants every trip of one day on one claim, so this trip waits. "+waits, nil, "tx-one-claim")
			}
			return
		}
		for _, i := range ready {
			rep.Results[i].Notes = append(rep.Results[i].Notes, Note{"duplicate", "The filing deadline is close, so this trip no longer waits. " + waits, Src("tx-one-claim")})
		}
	}
	if len(ready) == 1 {
		return
	}
	first := &rep.Results[ready[0]]
	claim, why := first.Claim.withDay()
	for _, i := range ready[1:] {
		if why == "" {
			why = claim.add(rep.Results[i].Claim)
		}
	}
	if why == "" && len(claim.Lines) > maxLines {
		why = fmt.Sprintf("Together they have %d lines, and Texas Medicaid reads %d.", len(claim.Lines), maxLines)
	}
	if why != "" {
		for _, i := range ready {
			rep.Results[i].holdOn("duplicate", "Texas Medicaid wants the trips of this day on one claim, and they do not fit together. "+why, nil, "tx-one-claim")
		}
		return
	}
	names := []string{}
	for _, i := range ready[1:] {
		r := &rep.Results[i]
		r.Claim, r.ClaimID, r.BilledWith = nil, claim.ClaimID, first.TripID
		r.Notes = append(r.Notes, Note{"duplicate", "Texas Medicaid wants every trip of one day on one claim. This trip is on the claim of trip " + first.TripID + ".", Src("tx-one-claim")})
		names = append(names, r.TripID)
	}
	numbers := map[string]bool{}
	for _, t := range claim.Trips {
		if t.Authorization != "" {
			numbers[t.Authorization] = true
		}
	}
	if len(numbers) > 1 {
		first.Notes = append(first.Notes, Note{"authorization", "The trips of this day have different authorizations. Texas Medicaid wants the whole day on one claim, and one authorization on a claim. Each number goes beside its own trip. Ask for one number for both ways next time.", Src("tx-one-number", "tx-one-claim")})
	}
	first.Claim, first.FilingDeadline = claim, claim.FilingDeadline
	first.Notes = append(first.Notes, Note{"duplicate", "This claim also carries trip " + strings.Join(names, " and ") + " of the same day.", Src("tx-one-claim")})
}

// apart finds a person's word that two trips were two trips, on either record.
func apart(b *Batch, rep *Report, i, j int) *Answer {
	if a := b.Trips[i].answered(SeparateTrips, rep.Results[j].TripID, b.AsOf); a != nil {
		return a
	}
	return b.Trips[j].answered(SeparateTrips, rep.Results[i].TripID, b.AsOf)
}

func pointers(n, from int) []int {
	out := []int{}
	for i := range min(n, 4) {
		out = append(out, from+i+1)
	}
	return out
}

// withDay copies a one-trip claim into the shape that can hold more.
func (c *Claim) withDay() (*Claim, string) {
	x := *c
	x.Lines = append([]ClaimLine(nil), c.Lines...)
	for i := range x.Lines {
		x.Lines[i].TripID = c.TripID
	}
	x.Diagnoses = append([]string(nil), c.Diagnoses...)
	x.OtherPayers = append([]ClaimPayer(nil), c.OtherPayers...)
	for i := range x.OtherPayers {
		if a := x.OtherPayers[i].Adjudication; a != nil {
			x.OtherPayers[i].Adjudication = a.dated()
		}
	}
	x.Trips = []ClaimTrip{{c.TripID, c.Ambulance, c.Authorization, c.Note, pointers(len(c.Diagnoses), 0)}}
	return &x, ""
}

// dated writes the payer's date on each line, since each trip was answered on
// its own day.
func (a *Adjudication) dated() *Adjudication {
	x := Adjudication{Date: a.Date, Lines: append([]AdjudicatedLine(nil), a.Lines...), Dates: a.Dates}
	if len(x.Dates) == 0 {
		for range x.Lines {
			x.Dates = append(x.Dates, a.Date)
		}
	}
	return &x
}

// add puts another trip on the claim, or says why it cannot go there.
func (c *Claim) add(o *Claim) string {
	same := func(what string, a, b any) string {
		x, _ := json.Marshal(a) // what is behind a pointer counts, not the pointer
		if y, _ := json.Marshal(b); string(x) != string(y) {
			return "Trips " + c.TripID + " and " + o.TripID + " give a different " + what + "."
		}
		return ""
	}
	accident := func(a *Accident) Accident {
		if a == nil {
			return Accident{}
		}
		return *a
	}
	for _, why := range []string{same("patient name, birth date, sex or address", c.Patient, o.Patient), same("policy holder or policy", c.Payer, o.Payer), same("assignment or release answer", []any{c.AssignmentCode, c.AssignsBenefit, c.ReleaseCode}, []any{o.AssignmentCode, o.AssignsBenefit, o.ReleaseCode}),
		same("accident", accident(c.Accident), accident(o.Accident)), same("certification note", c.PCSNote, o.PCSNote), same("number of other payers", len(c.OtherPayers), len(o.OtherPayers))} {
		if why != "" {
			return why
		}
	}
	for i := range c.OtherPayers {
		p, q := c.OtherPayers[i], o.OtherPayers[i]
		a, z := p.Adjudication, q.Adjudication
		if (a == nil) != (z == nil) {
			return p.Name + " has answered one of the trips and not the other."
		}
		if d, e := p.PhoneDenial, q.PhoneDenial; d != nil && e != nil && *d != *e {
			return p.Name + " denied the trips in two calls, and the claim has room for one. Call once more about both, and enter that call on both trips."
		}
		if p.BilledOn != "" && q.BilledOn.After(p.BilledOn) {
			c.OtherPayers[i].BilledOn = q.BilledOn // by then it had both
		}
		p.Adjudication, q.Adjudication, p.BilledOn, q.BilledOn = nil, nil, "", ""
		if why := same("earlier payer", p, q); why != "" {
			return why
		}
		if a != nil {
			z = z.dated()
			sum := *a
			sum.Lines = append(append([]AdjudicatedLine(nil), a.Lines...), z.Lines...)
			sum.Dates = append(append([]Date(nil), a.Dates...), z.Dates...)
			if z.Date.After(sum.Date) {
				sum.Date = z.Date
			}
			c.OtherPayers[i].Adjudication = &sum
		}
	}
	// Texas Medicaid reads the claim's note and not the notes on its lines.
	switch both := c.Note + ". " + o.Note; {
	case o.Note == "" || o.Note == c.Note:
	case c.Note == "":
		c.Note = o.Note
	case len(both) <= tmhpNote:
		c.Note = both
	default:
		return fmt.Sprintf("Their notes do not fit in the %d characters that Texas Medicaid reads.", tmhpNote)
	}
	at := []int{}
	for _, d := range o.Diagnoses {
		i := indexOf(c.Diagnoses, d)
		if i < 0 {
			c.Diagnoses = append(c.Diagnoses, d)
			i = len(c.Diagnoses) - 1
		}
		if len(at) < 4 {
			at = append(at, i+1)
		}
	}
	if len(c.Diagnoses) > 12 {
		return "Together they have more than 12 diagnosis codes."
	}
	for _, l := range o.Lines {
		l.TripID = o.TripID
		c.Lines = append(c.Lines, l)
	}
	c.TotalCents += o.TotalCents
	if c.AdmittedOn == "" {
		c.AdmittedOn = o.AdmittedOn
	}
	if o.FilingDeadline.Before(c.FilingDeadline) {
		c.FilingDeadline = o.FilingDeadline
	}
	c.Trips = append(c.Trips, ClaimTrip{TripID: o.TripID, Ambulance: o.Ambulance, Authorization: o.Authorization, Diagnoses: at})
	return ""
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

// TripIDs lists every trip on the claim.
func (c *Claim) TripIDs() []string {
	if len(c.Trips) == 0 {
		return []string{c.TripID}
	}
	out := []string{}
	for _, t := range c.Trips {
		out = append(out, t.TripID)
	}
	return out
}
