package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// ChartNote adds what the trip record has no field for. Every part is optional.
type ChartNote struct {
	AgencyID       string        `json:"agency_id"`
	TripID         string        `json:"trip_id"`
	Narrative      string        `json:"narrative,omitempty"`
	SignatureImage string        `json:"signature_image_sha256,omitempty"`
	CodedBy        string        `json:"coded_by,omitempty"`
	Changes        []ChartChange `json:"changes,omitempty"`
}

// ChartChange is one correction or late entry made to the chart.
type ChartChange struct {
	Field    string `json:"field"`
	Author   string `json:"author"`
	Date     Date   `json:"date"`
	Labelled *bool  `json:"labelled"`
	Reason   string `json:"reason"`
}

// Replacement says that a claim corrects an earlier one.
type Replacement struct {
	AgencyID string `json:"agency_id"`
	ClaimID  string `json:"claim_id"`
	Replaces string `json:"replaces_claim_id"`
}

type CheckIn struct {
	AsOf       Date          `json:"as_of,omitempty"`
	Agencies   []Agency      `json:"agencies"`
	Trips      []Trip        `json:"trips"`
	Claims     []Claim       `json:"claims"`
	ChartNotes []ChartNote   `json:"chart_notes,omitempty"`
	Replaces   []Replacement `json:"replaces,omitempty"`
	History    []PriorClaim  `json:"history,omitempty"`
	// Dropped are claims checked earlier that never went out and never will, such as
	// one that was made again under another number.
	Dropped []ClaimRef `json:"dropped,omitempty"`
	// NeverLeft are claims that passed the last gate and then stayed here after all,
	// because the file for them was never made. They may be checked again.
	NeverLeft []Stayed `json:"never_left,omitempty"`

	notUsed []string // names in the shared records that nobody here knows
}

func (c *CheckIn) skip(names []string) { c.notUsed = names }

type CheckOut struct {
	AsOf    Date          `json:"as_of"`
	Counts  CheckCounts   `json:"counts"`
	Results []ClaimResult `json:"results"`
	Sources []Source      `json:"sources"`
	// NotUsed names what came in the shared records and was not read here.
	NotUsed []string `json:"not_used,omitempty"`
}

type CheckCounts struct {
	Clear  int `json:"clear"`
	Review int `json:"review"`
	Stop   int `json:"stop"`
}

type ClaimResult struct {
	AgencyID string    `json:"agency_id"`
	TripID   string    `json:"trip_id"`
	ClaimID  string    `json:"claim_id"`
	Decision string    `json:"decision"`
	Findings []Finding `json:"findings"`
	Released bool      `json:"released"` // a person already released this exact claim and chart
}

// kept is the exact claim and chart that were checked, stored under their hash.
type kept struct {
	Agency   Agency       `json:"agency"`
	Trip     Trip         `json:"trip"`
	Claim    Claim        `json:"claim"`
	Note     ChartNote    `json:"chart_note"`
	Replaces string       `json:"replaces_claim_id,omitempty"`
	History  []PriorClaim `json:"history,omitempty"`
}

// ClaimState is what the log says about one claim.
type ClaimState struct {
	AgencyID  string    `json:"agency_id"`
	TripID    string    `json:"trip_id"`
	ClaimID   string    `json:"claim_id"`
	TestData  bool      `json:"test_data"`
	File      string    `json:"file"`       // the claim and chart that were checked
	ClaimHash string    `json:"claim_hash"` // the claim alone, to compare when it is sent
	CheckedOn Date      `json:"checked_on"`
	Decision  string    `json:"decision"`
	Passed    []string  `json:"passed,omitempty"`
	Findings  []Finding `json:"findings"` // everything that did not simply pass
	Facts     Facts     `json:"facts"`
	CodedBy   string    `json:"coded_by,omitempty"`
	Loaded    bool      `json:"loaded,omitempty"` // an old claim loaded for its history, never checked

	Release  *Release  `json:"-"`
	SentOn   Date      `json:"-"`
	Finished *Finished `json:"-"`
	Dropped  Date      `json:"-"` // given up before it was sent

	// What really left. A later check of the same claim never replaces these, so a
	// chart changed afterwards cannot take the place of the one that was billed.
	sentFile  string
	sentFacts Facts
}

// billed is the stored claim and chart as they were sent, or as last checked when
// the claim has not gone out.
func (c *ClaimState) billed() string { return orElse(c.sentFile, c.File) }

type Release struct {
	By     string   `json:"by"`
	On     Date     `json:"on"`
	Reason string   `json:"reason"`
	File   string   `json:"file"`
	What   []string `json:"what"` // each point the person released
}

type Finished struct {
	On        Date   `json:"on"`
	Outcome   string `json:"outcome"`
	PaidCents int64  `json:"paid_cents"`
}

// Stayed is a claim that was cleared to go and did not.
type Stayed struct {
	ClaimRef
	Why string `json:"why"`
}

func init() {
	readers["claim_checked"] = reads(func(b *Book, _ Entry, c *ClaimState) { b.s.putClaim(c) })
	readers["old_claim_loaded"] = readers["claim_checked"]
	readers["claim_released"] = reads(func(b *Book, e Entry, r *Release) { b.s.claims[claimKey{e.AgencyID, e.ClaimID}].Release = r })
	readers["claim_sent"] = reads(func(b *Book, e Entry, v *struct {
		On Date `json:"on"`
	}) {
		c := b.s.claims[claimKey{e.AgencyID, e.ClaimID}]
		c.SentOn, c.sentFile, c.sentFacts = v.On, c.File, c.Facts
	})
	readers["claim_dropped"] = reads(func(b *Book, e Entry, v *struct {
		On Date `json:"on"`
	}) {
		b.s.claims[claimKey{e.AgencyID, e.ClaimID}].Dropped = v.On
	})
	readers["claim_never_left"] = reads(func(b *Book, e Entry, v *struct {
		On  Date   `json:"on"`
		Why string `json:"why"`
	}) {
		c := b.s.claims[claimKey{e.AgencyID, e.ClaimID}]
		c.SentOn, c.sentFile, c.sentFacts = "", "", Facts{}
	})
	readers["claim_finished"] = reads(func(b *Book, e Entry, f *Finished) { b.s.claims[claimKey{e.AgencyID, e.ClaimID}].Finished = f })
}

var readers = map[string]func(*Book, Entry) error{}

func (s *state) putClaim(c *ClaimState) {
	k := claimKey{c.AgencyID, c.ClaimID}
	if old := s.claims[k]; old != nil {
		c.SentOn, c.Finished, c.sentFile, c.sentFacts = old.SentOn, old.Finished, old.sentFile, old.sentFacts
		if old.Release != nil && old.Release.File == c.File {
			c.Release = old.Release
		}
		s.unindex(old)
		s.order[slices.Index(s.order, old)] = c
	} else {
		s.order = append(s.order, c)
	}
	s.claims[k] = c
	for _, w := range c.whereabouts() {
		s.near[w] = append(s.near[w], c)
	}
	t := claimKey{c.AgencyID, c.TripID}
	s.byTrip[t] = append(s.byTrip[t], c)
}

func (s *state) unindex(old *ClaimState) {
	gone := func(c *ClaimState) bool { return c == old }
	for _, w := range old.whereabouts() {
		s.near[w] = slices.DeleteFunc(s.near[w], gone)
	}
	t := claimKey{old.AgencyID, old.TripID}
	s.byTrip[t] = slices.DeleteFunc(s.byTrip[t], gone)
}

// whereabouts are the keys under which a claim can clash with another: its trip,
// its patient, its crew that day, and its signature image. The agency is part of
// every key, so one agency's records are never used on another's.
func (c *ClaimState) whereabouts() []string {
	f, a := c.Facts, c.AgencyID+"|"
	out := []string{a + "trip|" + c.TripID}
	if f.Person != "" {
		out = append(out, a+"person|"+f.Person+"|"+string(f.Date))
	}
	if f.Member != "" {
		out = append(out, a+"member|"+f.Member+"|"+string(f.Date))
	}
	for _, m := range f.Crew {
		if m != "" {
			out = append(out, a+"crew|"+m+"|"+string(f.Date))
		}
	}
	if f.SignImage != "" {
		out = append(out, a+"image|"+f.SignImage)
	}
	return out
}

// nearby finds other claims that share any of those keys, also looking one day
// each side for trips that run past midnight.
func nearby(me *ClaimState, maps ...map[string][]*ClaimState) []*ClaimState {
	var keys []string
	for _, w := range me.whereabouts() {
		keys = append(keys, w)
		if day := string(me.Facts.Date); day != "" && strings.HasSuffix(w, "|"+day) {
			stem := strings.TrimSuffix(w, day)
			keys = append(keys, stem+string(me.Facts.Date.Add(-1)), stem+string(me.Facts.Date.Add(1)))
		}
	}
	seen := map[*ClaimState]bool{me: true}
	var out []*ClaimState
	for _, m := range maps {
		for _, k := range keys {
			for _, c := range m[k] {
				if !seen[c] {
					seen[c] = true
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// pack matches each claim to its trip, agency and notes, and refuses input that
// could be read two ways.
func pack(in CheckIn) ([]kept, error) {
	agencies, trips, notes, repl := map[string]Agency{}, map[claimKey]Trip{}, map[claimKey]ChartNote{}, map[claimKey]string{}
	for _, a := range in.Agencies {
		if _, twice := agencies[a.AgencyID]; twice || blank(a.AgencyID) {
			return nil, fmt.Errorf("agency_id %q is missing or given twice", a.AgencyID)
		}
		agencies[a.AgencyID] = a
	}
	for _, t := range in.Trips {
		k := claimKey{t.AgencyID, t.TripID}
		if _, twice := trips[k]; twice || blank(t.TripID) {
			return nil, fmt.Errorf("trip_id %q is missing or given twice", t.TripID)
		}
		if t.DateOfService == "" {
			return nil, fmt.Errorf("trip %s has no date_of_service", t.TripID)
		}
		trips[k] = t
	}
	for _, n := range in.ChartNotes {
		k := claimKey{n.AgencyID, n.TripID}
		if _, twice := notes[k]; twice {
			return nil, fmt.Errorf("trip %s has two chart_notes", n.TripID)
		}
		if _, ok := trips[k]; !ok {
			return nil, fmt.Errorf("chart_notes name trip %q, which is not in trips", n.TripID)
		}
		notes[k] = n
	}
	for _, r := range in.Replaces {
		repl[claimKey{r.AgencyID, r.ClaimID}] = r.Replaces
	}
	if len(in.Claims) == 0 {
		return nil, errors.New("no claims were given")
	}
	seen := map[claimKey]bool{}
	out := make([]kept, 0, len(in.Claims))
	for _, c := range in.Claims {
		k := claimKey{c.AgencyID, c.ClaimID}
		if seen[k] || blank(c.ClaimID) {
			return nil, fmt.Errorf("claim_id %q is missing or given twice", c.ClaimID)
		}
		seen[k] = true
		a, ok := agencies[c.AgencyID]
		if !ok {
			return nil, fmt.Errorf("claim %s names agency %q, which is not in agencies", c.ClaimID, c.AgencyID)
		}
		if !has(payerKinds, c.Payer.Kind) {
			return nil, fmt.Errorf("claim %s has payer kind %q. Use one of: %s", c.ClaimID, c.Payer.Kind, strings.Join(payerKinds, ", "))
		}
		if c.DateOfService == "" {
			return nil, fmt.Errorf("claim %s has no date_of_service", c.ClaimID)
		}
		item := kept{Agency: a, Trip: trips[claimKey{c.AgencyID, c.TripID}], Claim: c, Note: notes[claimKey{c.AgencyID, c.TripID}], Replaces: repl[k]}
		for _, h := range in.History {
			if h.AgencyID == c.AgencyID && (h.TripID == c.TripID || h.ClaimID == c.ClaimID || plain(h.MemberID) == plain(c.Payer.MemberID) && h.DateOfService == c.DateOfService) {
				item.History = append(item.History, h)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (k kept) state(asOf Date) *ClaimState {
	c := &ClaimState{AgencyID: k.Claim.AgencyID, TripID: k.Claim.TripID, ClaimID: k.Claim.ClaimID, TestData: k.Claim.TestData, ClaimHash: sum(toJSON(k.Claim)), CheckedOn: asOf, CodedBy: k.Note.CodedBy, Findings: []Finding{}}
	c.Facts = factsOf(k.Trip, k.Claim, k.Note)
	if k.Trip.TripID == "" {
		c.Facts.Date = k.Claim.DateOfService
	}
	return c
}

// examine runs every check on one claim against everything on file.
func (b *Book) examine(k kept, me *ClaimState, asOf Date, batch map[string][]*ClaimState, before map[*ClaimState]bool, newer map[claimKey]bool) []Finding {
	x := &exam{asOf: asOf, agency: k.Agency, t: k.Trip, c: k.Claim, n: k.Note, replaces: k.Replaces, facts: me.Facts, history: k.History}
	if k.Trip.TripID == "" {
		x.say("right_chart", stop, "There is no chart for trip "+k.Claim.TripID+". A claim may not go out without one.", "keep-records", "before-billing", x.lie())
		return x.out
	}
	if b.s.staffLoaded[k.Claim.AgencyID] {
		x.staff = b.s.staffByName[k.Claim.AgencyID]
	}
	x.screen = func(id string) *Screen { return b.s.screens[claimKey{k.Claim.AgencyID, id}] }
	for _, o := range nearby(me, batch, b.s.near) {
		same := o.AgencyID == me.AgencyID && o.ClaimID == me.ClaimID
		if o.Dropped != "" {
			continue
		}
		if inBatch, listed := before[o]; listed {
			x.others = append(x.others, other{o, inBatch && o.Decision != stop})
		} else if o.SentOn != "" || !same && !newer[claimKey{o.AgencyID, o.ClaimID}] {
			x.others = append(x.others, other{o, o.SentOn != "" || o.Loaded || o.Decision != stop})
		}
	}
	x.openAudit = b.openCase(k.Claim.AgencyID, k.Claim.ClaimID)
	x.changed, x.lastCheck = b.chartDiff(k, me)
	return x.run()
}

// chartFields are the parts of a chart that support payment. Papers that may come
// in later, such as a certification or a facility's proof, are left out.
var chartFields = []string{"date_of_service", "pickup_time", "dropoff_time", "vehicle", "outcome", "patients_on_board", "call", "crew", "care", "origin", "destination", "nearest_appropriate", "transport_reason", "mileage", "necessity", "narrative"}

func (b *Book) chartDiff(k kept, me *ClaimState) (changed []string, on Date) {
	var last *ClaimState
	for _, c := range b.s.byTrip[claimKey{me.AgencyID, me.TripID}] {
		if !c.Loaded && c.File != "" && c != me {
			last = c
		}
	}
	if last == nil {
		return nil, ""
	}
	var old kept
	if err := b.fetch(last.File, &old); err != nil || old.Trip.TripID == "" {
		return nil, ""
	}
	fields := func(k kept) map[string]any {
		m := map[string]any{}
		_ = json.Unmarshal(toJSON(k.Trip), &m) // our own JSON always reads back
		m["narrative"] = k.Note.Narrative
		return m
	}
	was, is := fields(old), fields(k)
	for _, f := range chartFields {
		if !reflect.DeepEqual(was[f], is[f]) {
			changed = append(changed, f)
		}
	}
	return changed, last.CheckedOn
}

// Check compares claims with their charts before they go out. Every result is
// logged, including the ones that pass.
func (b *Book) Check(in CheckIn) (CheckOut, error) {
	return do(b, func() (CheckOut, error) {
		items, err := pack(in)
		if err != nil {
			return CheckOut{}, err
		}
		for _, r := range in.NeverLeft {
			if blank(r.Why) {
				return CheckOut{}, fmt.Errorf("claim %s: say why it never left", r.ClaimID)
			}
		}
		asOf := b.day(in.AsOf)
		for _, r := range in.Dropped {
			c := b.s.claims[claimKey{r.AgencyID, r.ClaimID}]
			if c == nil || c.Dropped != "" || c.SentOn != "" || c.Loaded {
				continue // never checked, told twice, or it went out and so it still counts
			}
			b.write(software, "claim_dropped", ids{agency: c.AgencyID, trip: c.TripID, claim: c.ClaimID}, struct {
				On Date `json:"on"`
			}{asOf})
		}
		for _, r := range in.NeverLeft {
			c := b.s.claims[claimKey{r.AgencyID, r.ClaimID}]
			if c == nil || c.SentOn == "" || c.Loaded || c.Finished != nil {
				continue // told twice, or a payer has decided it, so it did leave
			}
			b.write(software, "claim_never_left", ids{agency: c.AgencyID, trip: c.TripID, claim: c.ClaimID}, struct {
				On  Date   `json:"on"`
				Why string `json:"why"`
			}{asOf, r.Why})
		}
		out := CheckOut{AsOf: asOf, Results: []ClaimResult{}, NotUsed: in.notUsed}
		batch, before := map[string][]*ClaimState{}, map[*ClaimState]bool{}
		states := make([]*ClaimState, len(items))
		inBatch := map[claimKey]bool{}
		for i, k := range items {
			states[i] = k.state(asOf)
			before[states[i]] = false
			inBatch[claimKey{states[i].AgencyID, states[i].ClaimID}] = true
			for _, w := range states[i].whereabouts() {
				batch[w] = append(batch[w], states[i])
			}
		}
		var used []string
		all := make([][]Finding, len(items))
		for i, k := range items {
			me := states[i]
			if old := b.s.claims[claimKey{me.AgencyID, me.ClaimID}]; old != nil && old.SentOn != "" && k.Replaces != me.ClaimID {
				all[i] = []Finding{{"duplicate", stop, "Claim " + me.ClaimID + " was already sent on " + string(old.SentOn) + ". Sending it again bills twice.", []string{"duplicates", "duplicate-paid"}, nil}}
			} else {
				all[i] = b.examine(k, me, asOf, batch, before, inBatch)
			}
			me.Decision, before[me] = decide(all[i]), true
		}
		files, err := b.storeAll(items)
		if err != nil {
			return CheckOut{}, err
		}
		for i, me := range states {
			me.File = files[i]
			for _, f := range all[i] {
				used = append(used, f.Sources...)
				if f.Result == pass || f.Result == notNeeded {
					me.Passed = append(me.Passed, f.Check)
				} else {
					me.Findings = append(me.Findings, f)
				}
			}
			b.write(software, "claim_checked", ids{agency: me.AgencyID, trip: me.TripID, claim: me.ClaimID}, me)
			now := b.s.claims[claimKey{me.AgencyID, me.ClaimID}]
			switch me.Decision {
			case clear:
				out.Counts.Clear++
			case review:
				out.Counts.Review++
			default:
				out.Counts.Stop++
			}
			out.Results = append(out.Results, ClaimResult{me.AgencyID, me.TripID, me.ClaimID, me.Decision, all[i], now.Release != nil})
		}
		out.Sources = cited(used)
		return out, nil
	})
}

type ClaimRef struct {
	AgencyID string `json:"agency_id"`
	ClaimID  string `json:"claim_id"`
}

type ReleaseIn struct {
	Signer
	ClaimRef
	AsOf   Date   `json:"as_of,omitempty"`
	Reason string `json:"reason"`
}

type ReleaseOut struct {
	ClaimRef
	Released []string `json:"released"`
}

func open(fs []Finding, result string) []string {
	out := []string{}
	for _, f := range fs {
		if f.Result == result {
			out = append(out, f.Check+": "+f.Why)
		}
	}
	return out
}

// Release lets a person send a claim that a check asked them to look at. It
// covers this exact claim and chart, and only the points raised. Nobody can
// release a claim that was stopped.
func (b *Book) Release(in ReleaseIn) (ReleaseOut, error) {
	return do(b, func() (ReleaseOut, error) {
		c := b.s.claims[claimKey{in.AgencyID, in.ClaimID}]
		if c == nil {
			return ReleaseOut{}, fmt.Errorf("claim %q was never checked", in.ClaimID)
		}
		who, err := b.sign(in.Signer, mayClaims)
		if err != nil {
			return ReleaseOut{}, err
		}
		switch {
		case c.Decision == stop:
			return ReleaseOut{}, fmt.Errorf("claim %s was stopped, and nobody can release it. Fix it and check it again: %s", c.ClaimID, strings.Join(open(c.Findings, stop), " | "))
		case c.Decision != review:
			return ReleaseOut{}, fmt.Errorf("claim %s has nothing waiting for a person", c.ClaimID)
		case len(strings.Fields(in.Reason)) < 3:
			return ReleaseOut{}, errors.New("say in \"reason\" what you looked at and why the claim is right")
		}
		r := Release{By: in.By, On: b.day(in.AsOf), Reason: in.Reason, File: c.File, What: open(c.Findings, review)}
		b.write(who, "claim_released", ids{agency: c.AgencyID, trip: c.TripID, claim: c.ClaimID}, r)
		return ReleaseOut{in.ClaimRef, r.What}, nil
	})
}

type SendIn struct {
	AsOf   Date    `json:"as_of,omitempty"`
	Claims []Claim `json:"claims"`

	notUsed []string
}

func (s *SendIn) skip(names []string) { s.notUsed = names }

type SendOut struct {
	AsOf    Date         `json:"as_of"`
	Results []SendResult `json:"results"`
	NotUsed []string     `json:"not_used,omitempty"`
}

type SendResult struct {
	AgencyID string   `json:"agency_id"`
	TripID   string   `json:"trip_id"`
	ClaimID  string   `json:"claim_id"`
	MayGo    bool     `json:"may_go"`
	Why      []string `json:"why_not"`
}

// Send is the last gate. Give it each claim exactly as it is about to leave. It
// says yes only if that very claim was cleared or released, and it checks once
// more against everything learned since. A yes is logged as sent.
func (b *Book) Send(in SendIn) (SendOut, error) {
	return do(b, func() (SendOut, error) {
		if len(in.Claims) == 0 {
			return SendOut{}, errors.New("no claims were given")
		}
		out := SendOut{AsOf: b.day(in.AsOf), Results: []SendResult{}, NotUsed: in.notUsed}
		for _, c := range in.Claims {
			r := SendResult{AgencyID: c.AgencyID, TripID: c.TripID, ClaimID: c.ClaimID, Why: []string{}}
			var err error
			if r.Why, err = b.whyNot(c, out.AsOf); err != nil {
				return SendOut{}, err
			}
			r.MayGo = len(r.Why) == 0
			action, data := "claim_sent", any(struct {
				On Date `json:"on"`
			}{out.AsOf})
			if !r.MayGo {
				action, data = "claim_refused_at_the_gate", r
			}
			b.write(software, action, ids{agency: c.AgencyID, trip: c.TripID, claim: c.ClaimID}, data)
			out.Results = append(out.Results, r)
		}
		return out, nil
	})
}

func (b *Book) whyNot(c Claim, asOf Date) ([]string, error) {
	s := b.s.claims[claimKey{c.AgencyID, c.ClaimID}]
	switch {
	case s == nil || s.Loaded:
		return []string{"This claim was never checked."}, nil
	case s.Dropped != "":
		return []string{"This claim was given up on " + string(s.Dropped) + ". Check it again before it goes."}, nil
	case sum(toJSON(c)) != s.ClaimHash:
		return []string{"This is not the claim that was checked. Something in it changed, so check it again."}, nil
	}
	var k kept
	if err := b.fetch(s.File, &k); err != nil {
		return nil, fmt.Errorf("claim %s: %w", c.ClaimID, err)
	}
	if s.SentOn != "" && k.Replaces != c.ClaimID {
		return []string{"This claim was already sent on " + string(s.SentOn) + "."}, nil
	}
	now := b.examine(k, s, asOf, nil, nil, nil)
	why := open(now, stop)
	released := []string{}
	if s.Release != nil {
		released = s.Release.What
	}
	for _, r := range open(now, review) {
		if !has(released, r) {
			why = append(why, "Waiting for a person. "+r)
		}
	}
	return why, nil
}

type FinishIn struct {
	Claims []FinishClaim `json:"claims"`
}

type FinishClaim struct {
	ClaimRef
	FinishedDate Date   `json:"finished_date"`
	Outcome      string `json:"outcome"` // paid, denied or closed
	PaidCents    int64  `json:"paid_cents"`
}

type FinishOut struct {
	Recorded int `json:"recorded"`
}

// Finish records that the payer decided a claim. Monthly samples are drawn from
// finished claims.
func (b *Book) Finish(in FinishIn) (FinishOut, error) {
	return do(b, func() (FinishOut, error) {
		for _, f := range in.Claims {
			c := b.s.claims[claimKey{f.AgencyID, f.ClaimID}]
			switch {
			case c == nil:
				return FinishOut{}, fmt.Errorf("claim %q is not on file. Check it first, or load it with history_load", f.ClaimID)
			case c.SentOn == "" && !c.Loaded:
				return FinishOut{}, fmt.Errorf("claim %s was never marked as sent, so it cannot be finished", f.ClaimID)
			case f.FinishedDate == "" || f.PaidCents < 0 || !has([]string{"paid", "denied", "closed"}, f.Outcome):
				return FinishOut{}, fmt.Errorf("claim %s needs a finished_date, an outcome (paid, denied or closed) and paid_cents", f.ClaimID)
			}
			b.write(software, "claim_finished", ids{agency: c.AgencyID, trip: c.TripID, claim: c.ClaimID}, Finished{f.FinishedDate, f.Outcome, f.PaidCents})
		}
		return FinishOut{len(in.Claims)}, nil
	})
}

type HistoryOut struct {
	Loaded  int      `json:"loaded"`
	NotUsed []string `json:"not_used,omitempty"`
}

// HistoryLoad files claims sent before this program was in use. They are not
// checked. They give patterns something to compare with and catch old copies.
func (b *Book) HistoryLoad(in CheckIn) (HistoryOut, error) {
	return do(b, func() (HistoryOut, error) {
		items, err := pack(in)
		if err != nil {
			return HistoryOut{}, err
		}
		for _, k := range items {
			if k.Trip.TripID == "" {
				return HistoryOut{}, fmt.Errorf("claim %s has no trip in trips", k.Claim.ClaimID)
			}
			if b.s.claims[claimKey{k.Claim.AgencyID, k.Claim.ClaimID}] != nil {
				return HistoryOut{}, fmt.Errorf("claim %s is already on file", k.Claim.ClaimID)
			}
		}
		files, err := b.storeAll(items)
		if err != nil {
			return HistoryOut{}, err
		}
		for i, k := range items {
			c := k.state(b.day(in.AsOf))
			c.File, c.Loaded = files[i], true
			b.write(software, "old_claim_loaded", ids{agency: c.AgencyID, trip: c.TripID, claim: c.ClaimID}, c)
		}
		return HistoryOut{len(items), in.notUsed}, nil
	})
}

// storeAll writes many files at once, since each must reach the disk before the
// log may name it.
func (b *Book) storeAll(items []kept) ([]string, error) {
	files, errs := make([]string, len(items)), make([]error, len(items))
	each(len(items), func(i int) { files[i], errs[i] = b.store(items[i]) })
	return files, errors.Join(errs...)
}
