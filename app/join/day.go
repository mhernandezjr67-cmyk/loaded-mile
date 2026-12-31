package join

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
)

// Texas Medicaid wants every ride a patient took on one day on one claim, and
// refuses the second claim of a day. Core, compliance, payments and the books all
// think of one claim for one trip, and they still do: each ride keeps a claim of
// its own here. Only the file carries them together, under the number of the
// first one, and the payer's answer is taken apart again before anything reads it.
//
// The filing that gives its number is called the lead. The others name it in
// "joined" and follow whatever happens to it.

// dayWait is how long a claim waits for another ride of the same day that is not
// billed yet. The ride home from a morning treatment is often charted a day later.
const dayWait = 10

// known is the number under which the payer has this claim.
func (f *filing) known() string { return or(f.Joined, f.ID) }

func (t *Tx) texas(payer string) bool {
	p := t.Agency.Payer(payer)
	return p != nil && p.Kind == engine.TexasMedicaid
}

// ofDay lists the other rides of a trip's patient that day.
const ofDay = "SELECT trip_id FROM trips WHERE agency_id=$1 AND person=$2 AND service_date=$3 AND trip_id<>$4 AND person<>''"

func (tr *Trip) otherRides() ([]string, error) {
	return rowsOf[string](tr.t, ofDay+" ORDER BY trip_id", tr.t.Agency.AgencyID, tr.Person, tr.ServiceDate, tr.ID)
}

// apartFrom lists the trips whose claims the claims rules must not hold against
// this one: the ride itself, and for Texas Medicaid the other rides of its day,
// because they will share its claim.
func (tr *Trip) apartFrom(payer string) ([]string, error) {
	ids := []string{tr.ID}
	if !tr.t.texas(payer) {
		return ids, nil
	}
	more, err := tr.otherRides()
	return append(ids, more...), err
}

// wholeDays keeps back claims for Texas Medicaid until the other rides of the day
// can go with them. When a ride turns up after the day was billed, it asks for the
// whole day to go again as a replacement.
func (t *Tx) wholeDays(list []*filing, trips map[string]*Trip) (out []*filing, err error) {
	inLine := map[string]bool{}
	for _, f := range list {
		inLine[f.ID] = true
	}
	for _, f := range list {
		if !t.texas(f.Payer) {
			out = append(out, f)
			continue
		}
		go1, err := t.dayReady(f, trips, inLine)
		if err != nil {
			return nil, err
		}
		if go1 {
			out = append(out, f)
		}
	}
	return out, nil
}

func (t *Tx) dayReady(f *filing, trips map[string]*Trip, inLine map[string]bool) (bool, error) {
	tr := trips[f.Trip]
	others, err := tr.otherRides()
	if err != nil || len(others) == 0 {
		return true, err
	}
	var late bool // a ride of that day that has no claim for this payer yet, and may still get one
	if err := t.QueryRow(t.ctx, `SELECT EXISTS (SELECT 1 FROM trips x WHERE x.agency_id=$1 AND x.trip_id = ANY($2) AND x.stage IN ('waiting_for_chart','preparing','in_core')
			AND NOT EXISTS (SELECT 1 FROM filings y WHERE y.agency_id=$1 AND y.trip_id=x.trip_id))
		AND (SELECT queued_at FROM filings WHERE agency_id=$1 AND filing_id=$3) > $4::timestamptz`, t.Agency.AgencyID, others, f.ID, t.Now.AddDate(0, 0, -dayWait)).Scan(&late); err != nil {
		return false, err
	}
	if late {
		return false, nil
	}
	list, err := t.filings(`trip_id = ANY($2) AND payer_id=$3 AND status NOT IN ('replaced','given_up','crossed_over')
		AND attempt=(SELECT max(attempt) FROM filings x WHERE x.agency_id=filings.agency_id AND x.trip_id=filings.trip_id AND x.payer_id=filings.payer_id)`, others, f.Payer)
	if err != nil {
		return false, err
	}
	ready := true
	number := ""
	for _, o := range list {
		if o.Status == "queued" {
			ready = ready && inLine[o.ID]
			continue
		}
		if o.gaveUp() {
			continue // the payer never had it
		}
		var mail bool // a form in the mail carries one ride, and nothing in a file can join it
		if err := t.QueryRow(t.ctx, "SELECT EXISTS (SELECT 1 FROM asks WHERE agency_id=$1 AND trip_id=$2 AND code='mail_claim' AND subject=$3)", t.Agency.AgencyID, o.Trip, "filing:"+o.ID).Scan(&mail); err != nil {
			return false, err
		}
		if mail {
			continue
		}
		ready = false
		if len(o.Answer) == 0 && o.Status != "answered" {
			continue // the payer has not decided it yet, and changes nothing before it has
		}
		no, err := t.renew(o, trips)
		if err != nil {
			return false, err
		}
		if no.why != "" {
			f.Status = "needs_person"
			return false, joinErr(t.saveFiling(f), tr.filingAsk(f, "Texas Medicaid wants this ride on one claim with trip "+o.Trip+" of the same day, which it has already decided. "+no.why), tr.save())
		}
		number = or(number, no.number)
	}
	if number != "" && f.Frequency != "7" {
		f.Frequency, f.PayerNo = "7", number
		return false, t.exec("UPDATE filings SET frequency='7', replaces_payer_no=$3 WHERE agency_id=$1 AND filing_id=$2", t.Agency.AgencyID, f.ID, number)
	}
	return ready, nil
}

// byMail takes out of the line the whole days that must go again to a payer that
// takes no replacement by file. Each becomes one form with every ride of the day.
func (t *Tx) byMail(list []*filing, trips map[string]*Trip) (rest []*filing, err error) {
	days := map[string][]*filing{}
	for _, f := range list {
		p := t.Agency.Payer(f.Payer)
		if f.Frequency != "7" || p.AcceptsReplacement || !t.texas(f.Payer) {
			rest = append(rest, f)
			continue
		}
		k := trips[f.Trip].Person + "|" + trips[f.Trip].ServiceDate + "|" + f.Payer
		days[k] = append(days[k], f)
	}
	for _, k := range slices.Sorted(maps.Keys(days)) {
		group := days[k]
		lead, c, why, err := t.dayClaim(group, trips)
		if err != nil {
			return nil, err
		}
		if c == nil {
			for _, f := range group {
				f.Status = "needs_person"
				if err := joinErr(t.saveFiling(f), trips[f.Trip].filingAsk(f, why), trips[f.Trip].save()); err != nil {
					return nil, err
				}
			}
			continue
		}
		names := []string{}
		for _, f := range group {
			if f != lead {
				names = append(names, f.Trip)
			}
		}
		why = t.Agency.Payer(lead.Payer).Name + " wants every ride of the day on one claim, and takes no replacement by file."
		if len(names) > 0 {
			why += " The form carries trip " + strings.Join(names, " and ") + " too."
		}
		if err := joinErr(trips[lead.Trip].toMail(lead, c, why), trips[lead.Trip].save()); err != nil {
			return nil, err
		}
		for _, f := range group {
			if f == lead {
				continue
			}
			f.Status, f.Joined, f.Rec, f.Refusals = "needs_person", lead.ID, nil, []string{} // the question is on the lead's trip
			if err := joinErr(t.saveFiling(f), trips[f.Trip].step("claims", "claim.on_paper", map[string]any{"claim_id": f.ID, "on_claim": lead.ID}), trips[f.Trip].save()); err != nil {
				return nil, err
			}
		}
	}
	return rest, nil
}

// dayClaim works out the one claim for several rides of a day, and which filing
// carries it. No claim comes with the reason.
func (t *Tx) dayClaim(group []*filing, trips map[string]*Trip) (lead *filing, c *engine.Claim, why string, err error) {
	people, ids, in := []string{}, []string{}, []engine.Trip{}
	for _, f := range group {
		tr := trips[f.Trip]
		x, err := tr.facts()
		if err != nil {
			return nil, nil, "", err
		}
		if err := tr.adjudicate(&x.Trip, f.Cover); err != nil {
			return nil, nil, "", err
		}
		people, ids, in = append(people, tr.Person), append(ids, f.Trip), append(in, x.Trip)
	}
	past, err := t.history(people, ids)
	if err != nil {
		return nil, nil, "", err
	}
	b := t.batch(in, past)
	b.JoinTexasDays, b.OnPaper = true, true
	whys := []string{}
	for _, r := range b.Check().Results {
		if r.Claim != nil && max(1, len(r.Claim.Trips)) == len(group) {
			i := slices.IndexFunc(group, func(f *filing) bool { return f.Trip == r.TripID })
			return group[i], r.Claim, "", nil
		}
		for _, h := range r.Holds {
			whys = append(whys, h.Reason)
		}
	}
	return nil, nil, "The rides of this day do not fit on one claim. " + strings.Join(whys, " "), nil
}

// withRiders gives a claim's filing and those of the rides on it, with their trips.
func (t *Tx) withRiders(f *filing, tr *Trip) ([]*filing, map[string]*Trip, error) {
	riders, err := t.filings("joined=$2 AND status NOT IN ('answered','replaced','given_up')", f.ID)
	if err != nil {
		return nil, nil, err
	}
	trips := map[string]*Trip{tr.ID: tr}
	for _, r := range riders {
		if trips[r.Trip], err = t.trip(r.Trip); err != nil {
			return nil, nil, err
		}
	}
	return append([]*filing{f}, riders...), trips, nil
}

// neverTaken gives up a claim that no payer took. Core hears a denial that nobody
// will appeal.
func (t *Tx) neverTaken(f *filing, words string) error {
	ans := Answer{MessageID: gaveUp + f.ID, AgencyID: t.Agency.AgencyID, ClaimID: f.Core, AnsweredOn: t.Today, Result: "denied", DenialReason: "provider_error", DenialText: "The claim was never accepted. " + words}
	return t.exec("UPDATE filings SET status='accepted', joined='', answer=$3 WHERE agency_id=$1 AND filing_id=$2", t.Agency.AgencyID, f.ID, mustJSON(ans))
}

// earlierStands gives up a claim that should have taken the place of one the payer
// has decided. That one stands, with its money. A ride that came later cannot go
// without it: alone, it would wipe out what the payer paid for the first.
func (tr *Trip) earlierStands(f *filing, who, words string) (yes bool, err error) {
	t := tr.t
	group, trips, err := t.withRiders(f, tr)
	if err != nil || !slices.ContainsFunc(group, func(x *filing) bool { return x.Frequency == "7" && x.Attempt > 1 }) {
		return false, err
	}
	for _, x := range group {
		o := trips[x.Trip]
		if x.Frequency == "7" && x.Attempt > 1 {
			if err := joinErr(t.exec("UPDATE filings SET status='given_up', joined='' WHERE agency_id=$1 AND filing_id=$2", t.Agency.AgencyID, x.ID),
				t.exec("UPDATE filings SET status='accepted' WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3 AND attempt=$4 AND status='replaced' AND answer IS NOT NULL", t.Agency.AgencyID, x.Trip, x.Payer, x.Attempt-1)); err != nil {
				return false, err
			}
		} else if err := t.neverTaken(x, words); err != nil {
			return false, err
		}
		if o != tr {
			o.Rec.Money = true
			o.wake(t.Now)
			if err := joinErr(o.step(who, "claim.given_up", map[string]any{"claim_id": x.ID, "on_claim": f.ID, "words": words}), o.save()); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

type renewed struct{ number, why string }

// renew puts a ride that the payer has decided in line again, because another ride
// of its day must go on the same claim. The new claim takes the old one's place.
func (t *Tx) renew(o *filing, trips map[string]*Trip) (renewed, error) {
	no := func(why string, a ...any) (renewed, error) { return renewed{why: fmt.Sprintf(why, a...)}, nil }
	tr := trips[o.Trip]
	if tr == nil {
		var err error
		if tr, err = t.trip(o.Trip); err != nil {
			return renewed{}, err
		}
		trips[o.Trip] = tr
	}
	number, err := tr.payerNumber(o.Payer)
	if err != nil {
		return renewed{}, err
	}
	p := t.Agency.Payer(o.Payer)
	switch {
	case tr.Rec.Waiting == o.ID:
		return renewed{number: number}, nil // compliance's question about it is open
	case tr.Rec.Waiting == "no "+o.ID:
		return no("A person decided not to send that one again.")
	case number == "":
		return no("%s gave that one no number, so a new claim cannot name it. Call them.", p.Name)
	case !p.AcceptsReplacement && p.PaperAddress == nil:
		return no("%s takes no replacement by file from us. Enter where it takes paper claims (paper_address in the setup), and the form with both rides can be printed.", p.Name)
	case o.Attempt >= 4:
		return no("That one has been sent %d times.", o.Attempt)
	}
	c, why, err := tr.claimNow(o.Cover)
	if err != nil {
		return renewed{}, err
	}
	if c == nil {
		return no("The claims rules hold that one now: %s", why)
	}
	if c.TotalCents != tr.charged() {
		return no("The charge of that one changed from %s to %s.", Dollars(tr.charged()), Dollars(c.TotalCents))
	}
	x, err := tr.facts()
	if err != nil {
		return renewed{}, err
	}
	id := tr.againID(o.Payer, o.Attempt+1)
	held, err := tr.guard(x, c, id, o.ID)
	if err != nil {
		return renewed{}, err
	}
	if held != "" {
		tr.Rec.Waiting = o.ID
		return renewed{number: number}, joinErr(t.ask(tr.ID, ask{Code: "compliance_question", Subject: "filing:" + o.ID, Why: "Another ride of this day must go to " + p.Name + " on the same claim, so this one goes again with it, as a replacement. " + held,
			Actions: []string{"let_it_go", "do_not_send"}, Body: map[string]any{"claim_id": o.ID, "payer_id": o.Payer}}), tr.save())
	}
	core := id
	var a Answer
	if tr.Rec.CoreOutcome == "" && len(o.Answer) > 0 && json.Unmarshal(o.Answer, &a) == nil && a.Result == "denied" {
		core = o.Core // core still works on this denial, so the new claim goes on under its number, and so does an appeal
	}
	if o.Status != "answered" {
		o.Status = "replaced"
		if err := t.saveFiling(o); err != nil {
			return renewed{}, err
		}
	}
	return renewed{number: number}, joinErr(tr.addFiling(id, core, o.Payer, o.Cover, o.Attempt+1, "7", number, "queued", c),
		tr.step("claims", "claim.sent_again", map[string]any{"claim_id": id, "replaces": o.ID, "why": "another ride of the same day goes on the same claim"}), tr.save())
}

// alone is one ride's part of a claim that carries a whole day.
func alone(c *engine.Claim, trip string) *engine.Claim {
	i := slices.IndexFunc(c.Trips, func(x engine.ClaimTrip) bool { return x.TripID == trip })
	if i < 0 {
		return c
	}
	x, r := *c, c.Trips[i]
	x.TripID, x.Ambulance, x.Authorization, x.Trips = r.TripID, r.Ambulance, r.Authorization, nil
	x.ClaimID = engine.ClaimID(c.AgencyID, trip, c.Payer.OfficeAllyID)
	if r.Note != "" {
		x.Note = r.Note
	}
	x.Lines, x.TotalCents = nil, 0
	keep := []int{}
	for n, l := range c.Lines {
		if l.TripID == trip {
			l.TripID = ""
			x.Lines, x.TotalCents = append(x.Lines, l), x.TotalCents+l.ChargeCents
			keep = append(keep, n)
		}
	}
	x.Diagnoses = nil
	for _, d := range r.Diagnoses {
		x.Diagnoses = append(x.Diagnoses, c.Diagnoses[d-1])
	}
	x.OtherPayers = slices.Clone(c.OtherPayers)
	for k := range x.OtherPayers {
		if a := x.OtherPayers[k].Adjudication; a != nil && len(a.Lines) == len(c.Lines) {
			z := engine.Adjudication{Date: a.Date}
			for _, n := range keep {
				z.Lines = append(z.Lines, a.Lines[n])
				if n < len(a.Dates) {
					z.Date = a.Dates[n]
				}
			}
			x.OtherPayers[k].Adjudication = &z
		}
	}
	return &x
}

// follow gives the riders of a claim the state of the claim they ride on.
func (t *Tx) follow(lead *filing, trips map[string]*Trip) error {
	if lead.Joined != "" || lead.Rec == nil {
		return nil
	}
	riders, err := t.filings("joined=$2 AND status NOT IN ('answered','replaced','given_up')", lead.ID)
	if err != nil {
		return err
	}
	for _, r := range riders {
		tr := trips[r.Trip]
		if tr == nil {
			if tr, err = t.trip(r.Trip); err != nil {
				return err
			}
			trips[r.Trip] = tr
		}
		if err := t.ride(r, lead, tr); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tx) ride(r, lead *filing, tr *Trip) error {
	was := r.Status
	r.Status, r.SentOn, r.Refusals, r.Rec = lead.Status, lead.SentOn, []string{}, riding(lead.Rec, r)
	if err := t.saveFiling(r); err != nil {
		return err
	}
	if was == r.Status {
		return nil
	}
	if r.Status == "accepted" {
		tr.wake(t.Now.AddDate(0, 0, t.Agency.Payer(r.Payer).PayDays+15))
	}
	return joinErr(tr.step("claims", "claim."+r.Status, map[string]any{"claim_id": r.ID, "on_claim": lead.ID}), tr.save())
}

// riding is the lead's record as one rider sees it: the same files and replies,
// and only its own part of the claim.
func riding(lead *flow.Record, r *filing) *flow.Record {
	x := *lead
	x.ClaimID, x.TripID, x.TripIDs = r.Engine, r.Trip, nil
	x.Attempts = nil
	for _, a := range lead.Attempts {
		b := *a
		if b.Claim != nil {
			b.Claim = alone(b.Claim, r.Trip)
		}
		x.Attempts = append(x.Attempts, &b)
	}
	return &x
}

// guardAll shows compliance every ride on a claim, each against its own chart.
func (t *Tx) guardAll(f *filing, tr *Trip, c *engine.Claim, trips map[string]*Trip) (string, error) {
	x, err := tr.facts()
	if err != nil {
		return "", err
	}
	if len(c.Trips) < 2 {
		return tr.guard(x, c, f.ID, f.ID)
	}
	held, err := tr.guard(x, alone(c, tr.ID), f.ID, f.ID)
	if err != nil || held != "" {
		return held, err
	}
	riders, err := t.filings("joined=$2 AND status NOT IN ('answered','replaced','given_up')", f.ID)
	if err != nil {
		return "", err
	}
	for _, r := range riders {
		o := trips[r.Trip]
		if o == nil {
			return "", fmt.Errorf("claim %s carries trip %s, which was not loaded", f.ID, r.Trip)
		}
		if x, err = o.facts(); err != nil {
			return "", err
		}
		if held, err = o.guard(x, alone(c, o.ID), r.ID, r.ID); err != nil || held != "" {
			return strings.TrimSpace("Trip " + o.ID + ": " + held), err
		}
	}
	return "", nil
}

// gaveUp says whether a person gave this claim up before any payer took it.
func (f *filing) gaveUp() bool {
	var a Answer
	return len(f.Answer) > 0 && json.Unmarshal(f.Answer, &a) == nil && strings.HasPrefix(a.MessageID, gaveUp)
}

// freeRiders puts the other rides of a stopped claim in line again, on their own
// feet. They find each other again when the next file is made. What a person put
// right about the patient or the insurance is right for every ride of the day.
func (t *Tx) freeRiders(lead string, who string, r Reply) error {
	riders, err := t.filings("joined=$2 AND status IN ('needs_person','refused')", lead)
	if err != nil {
		return err
	}
	var all, fix map[string]json.RawMessage
	if len(r.Fix) > 0 {
		if err := json.Unmarshal(r.Fix, &all); err != nil {
			return no("bad_json", "The correction is not a JSON object.")
		}
		for _, k := range []string{"patient", "payers"} {
			if v := all[k]; v != nil {
				if fix == nil {
					fix = map[string]json.RawMessage{}
				}
				fix[k] = v
			}
		}
	}
	for _, f := range riders {
		tr, err := t.trip(f.Trip)
		if err != nil {
			return err
		}
		if fix != nil {
			if err := tr.layFix(who, Reply{Fix: mustJSON(fix), Words: r.Words}); err != nil {
				return err
			}
		}
		again := ""
		if f.SentOn != "" {
			again = f.ID
		}
		f.Joined, f.Status, f.Rec, f.Refusals, f.SentOn = "", "queued", nil, []string{}, ""
		c, _, err := tr.claimNow(f.Cover)
		if err != nil {
			return err
		}
		if c != nil { // otherwise the claims rules say why, when the file is made
			x, err := tr.facts()
			if err != nil {
				return err
			}
			if err := tr.letGo(who, r.Words); err != nil {
				return err
			}
			held, err := tr.guard(x, c, f.ID, again)
			if err != nil {
				return err
			}
			if held != "" {
				f.Status = "needs_person"
				if err := tr.filingAsk(f, "Compliance holds it. "+held); err != nil {
					return err
				}
			}
		}
		if err := joinErr(t.saveFiling(f), tr.save()); err != nil {
			return err
		}
	}
	return nil
}

// whichRide says in a letter which ride it is about, when the payer has several
// rides under the one number the letter names.
func (tr *Trip) whichRide(payer string) (string, error) {
	var shared bool
	if err := tr.t.QueryRow(tr.t.ctx, `SELECT EXISTS (SELECT 1 FROM filings f WHERE f.agency_id=$1 AND f.trip_id=$2 AND f.payer_id=$3
			AND (f.joined<>'' OR EXISTS (SELECT 1 FROM filings r WHERE r.agency_id=f.agency_id AND r.joined=f.filing_id)))`, tr.t.Agency.AgencyID, tr.ID, payer).Scan(&shared); err != nil || !shared {
		return "", err
	}
	f, err := tr.facts()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(" This claim carries more than one ride of %s. This letter is about trip %s, picked up at %s at %s.", tr.ServiceDate, tr.ID, f.PickupTime, or(f.Origin.Name, "the address on the claim")), nil
}

// ---- the payer's answer ----

// dayLine is one line of a claim that carried several rides.
type dayLine struct {
	claim      string // the number our books use for the ride
	own        int    // its place on the ride's own claim, from 1
	code, mods string
	cents      int64
}

// takeApart looks for answers about claims that carried several rides, and writes
// each as one answer for each ride. It returns the trips those rides are.
func (t *Tx) takeApart(body []byte, numbers []string) ([]byte, []string, error) {
	leads, err := t.filings("filing_id = ANY($2) AND EXISTS (SELECT 1 FROM filings r WHERE r.agency_id=filings.agency_id AND r.joined=filings.filing_id)", numbers)
	if err != nil || len(leads) == 0 {
		return body, nil, err
	}
	days, ids := map[string][]dayLine{}, []string{}
	for _, f := range leads {
		if f.Rec == nil || len(f.Rec.Attempts) == 0 {
			continue
		}
		c := f.Rec.Attempts[len(f.Rec.Attempts)-1].Claim
		if c == nil || len(c.Trips) < 2 {
			continue
		}
		own := map[string]int{}
		for _, l := range c.Lines {
			var claim string
			if ok, err := t.one("SELECT claim_id FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{t.Agency.AgencyID, l.TripID}, &claim); err != nil {
				return nil, nil, err
			} else if !ok {
				return nil, nil, fmt.Errorf("claim %s carried trip %s, which is gone", f.ID, l.TripID)
			}
			own[claim]++
			days[f.ID] = append(days[f.ID], dayLine{claim, own[claim], l.HCPCS, strings.Join(l.Modifiers, ":"), l.ChargeCents})
			ids = append(ids, l.TripID)
		}
	}
	slices.Sort(ids)
	return splitDays(body, days), slices.Compact(ids), nil
}

// splitDays rewrites a payment file. An answer that cannot be taken apart without
// guessing stays as it is, and a person gets it as held money.
func splitDays(body []byte, days map[string][]dayLine) []byte {
	s := string(body)
	at := strings.Index(s, "ISA")
	if at < 0 || len(s) < at+106 {
		return body
	}
	s = s[at:]
	el, end := s[3:4], s[105:106]
	segs := [][]string{}
	for _, x := range strings.Split(s, end) {
		if x = strings.TrimSpace(x); x != "" {
			segs = append(segs, strings.Split(x, el))
		}
	}
	out := [][]string{}
	for i := 0; i < len(segs); {
		if segs[i][0] != "CLP" || len(segs[i]) < 5 || days[segs[i][1]] == nil {
			out = append(out, segs[i])
			i++
			continue
		}
		n := i + 1
		for n < len(segs) && !slices.Contains([]string{"CLP", "LX", "TS2", "TS3", "PLB", "SE"}, segs[n][0]) {
			n++
		}
		if parts, err := splitAnswer(segs[i:n], days[segs[i][1]]); err == nil {
			out = append(out, parts...)
		} else {
			out = append(out, segs[i:n]...)
		}
		i = n
	}
	var b strings.Builder
	count := 0
	for _, x := range out {
		count++
		if x[0] == "ST" {
			count = 1
		}
		if x[0] == "SE" && len(x) > 1 {
			x[1] = strconv.Itoa(count)
		}
		b.WriteString(strings.Join(x, el) + end)
	}
	return []byte(b.String())
}

var errGuess = errors.New("this answer cannot be taken apart without guessing")

func splitAnswer(block [][]string, lines []dayLine) ([][]string, error) {
	first := len(block)
	for i, s := range block {
		if s[0] == "SVC" {
			first = i
			break
		}
	}
	clp, head := block[0], [][]string{}
	whole := [][]string{} // adjustments of the claim as one sum
	for _, s := range block[1:first] {
		switch s[0] {
		case "CAS":
			whole = append(whole, s)
		case "AMT", "QTY": // sums over the whole day, which nothing here reads
		default:
			head = append(head, s)
		}
	}
	order := []string{}
	for _, l := range lines {
		if !slices.Contains(order, l.claim) {
			order = append(order, l.claim)
		}
	}
	type share struct {
		charge, paid, patient int64
		segs                  [][]string
	}
	rides := map[string]*share{}
	for _, c := range order {
		rides[c] = &share{}
	}
	paid, err := cash(clp[4])
	if err != nil {
		return nil, err
	}
	sign := int64(1)
	if clp[2] == "22" {
		sign = -1
	}
	switch {
	case first == len(block): // decided as a whole. Only "nothing, for one reason" says what each ride got.
		if paid != 0 || len(whole) != 1 || len(whole[0]) != 4 {
			return nil, errGuess
		}
		for _, l := range lines {
			rides[l.claim].charge += sign * l.cents
		}
		for _, c := range order {
			r := rides[c]
			r.segs = [][]string{{"CAS", whole[0][1], whole[0][2], plain(r.charge)}}
			if whole[0][1] == "PR" {
				r.patient = r.charge
			}
		}
	case len(whole) > 0:
		return nil, errGuess
	default:
		used := make([]bool, len(lines))
		for i := first; i < len(block); {
			n := i + 1
			for n < len(block) && block[n][0] != "SVC" {
				n++
			}
			loop := block[i:n]
			i = n
			k, err := whichLine(loop, lines, used)
			if err != nil {
				return nil, err
			}
			used[k] = true
			r := rides[lines[k].claim]
			charge, err1 := cash(loop[0][2])
			got, err2 := cash(loop[0][3])
			if err := errors.Join(err1, err2); err != nil {
				return nil, err
			}
			r.charge, r.paid = r.charge+charge, r.paid+got
			for _, s := range loop {
				if s[0] == "CAS" && len(s) > 1 && s[1] == "PR" {
					for j := 3; j < len(s); j += 3 {
						n, err := cash(s[j])
						if err != nil {
							return nil, err
						}
						r.patient += n
					}
				}
				if s[0] == "REF" && len(s) > 2 && s[1] == "6R" {
					s = []string{"REF", "6R", fmt.Sprintf("%s-%d", lines[k].claim, lines[k].own)}
				}
				r.segs = append(r.segs, s)
			}
		}
	}
	var sum int64
	out := [][]string{}
	for _, c := range order {
		r := rides[c]
		sum += r.paid
		if len(r.segs) == 0 {
			continue // the payer has said nothing about this ride
		}
		x := slices.Clone(clp)
		x[1], x[3], x[4] = c, plain(r.charge), plain(r.paid)
		if len(x) > 5 && x[5] != "" {
			x[5] = plain(r.patient)
		}
		out = append(append(append(out, x), head...), r.segs...)
	}
	if sum != paid {
		return nil, errGuess
	}
	return out, nil
}

// whichLine finds the line a payer's answer is about: by the number we gave it, or
// by code, modifiers and charge.
func whichLine(loop [][]string, lines []dayLine, used []bool) (int, error) {
	if len(loop[0]) < 4 {
		return 0, errGuess
	}
	for _, s := range loop {
		if s[0] == "REF" && len(s) > 2 && s[1] == "6R" {
			if i := strings.LastIndex(s[2], "-"); i >= 0 {
				if n, err := strconv.Atoi(s[2][i+1:]); err == nil && n >= 1 && n <= len(lines) && !used[n-1] {
					return n - 1, nil
				}
			}
		}
	}
	charge, err := cash(loop[0][2])
	if err != nil {
		return 0, err
	}
	hit := -1
	for i, l := range lines {
		if !used[i] && strings.HasSuffix(strings.ReplaceAll(loop[0][1], ">", ":"), ":"+strings.TrimSuffix(l.code+":"+l.mods, ":")) && max(charge, -charge) == l.cents {
			if hit >= 0 {
				return 0, errGuess
			}
			hit = i
		}
	}
	if hit < 0 {
		return 0, errGuess
	}
	return hit, nil
}

// cash reads an amount as X12 writes it, without a floating point number.
func cash(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	neg := strings.HasPrefix(s, "-")
	whole, part, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	if len(part) > 2 {
		return 0, errGuess
	}
	n, err := strconv.ParseInt(or(whole, "0")+(part + "00")[:2], 10, 64)
	if err != nil || n < 0 {
		return 0, errGuess
	}
	if neg {
		n = -n
	}
	return n, nil
}

func plain(n int64) string {
	s := ""
	if n < 0 {
		s, n = "-", -n
	}
	if n%100 == 0 {
		return fmt.Sprintf("%s%d", s, n/100)
	}
	return fmt.Sprintf("%s%d.%02d", s, n/100, n%100)
}

// sameCard copies what a fresh coverage check said about one ride to another ride
// of the same day. An approval belongs to one trip and is not copied.
func sameCard(from, to *parts.Coverage) *parts.Coverage {
	if from == nil {
		return to
	}
	x := *from
	x.Covers = slices.Clone(from.Covers)
	for i := range x.Covers {
		x.Covers[i].Authorization = nil
		if to != nil {
			for _, c := range to.Covers {
				if c.OfficeAllyID == x.Covers[i].OfficeAllyID {
					x.Covers[i].Authorization = c.Authorization
				}
			}
		}
	}
	return &x
}
