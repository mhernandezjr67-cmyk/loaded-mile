package flow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

// fixable lists the refusals that may be corrected without a person, and the
// only claim fields each one may change. The codes are X12's public claim status
// codes. A code that is not here always goes to a person.
var fixable = map[string][]string{
	"157": {"payer.subscriber.sex", "patient.sex"},
	"158": {"payer.subscriber.birth_date", "patient.birth_date"},
	"164": {"payer.member_id"},
	"178": {"lines", "total_cents"},
	"252": {"authorization"},
	"254": {"diagnoses"},
	"255": {"diagnoses"},
	"400": {"lines", "total_cents"},
	"453": {"lines", "total_cents"},
	"454": {"lines", "total_cents"},
	"476": {"lines", "total_cents", "ambulance.miles"},
	"500": zips("zip"),
	"501": zips("state"),
	"502": zips("city"),
	"503": zips("street"),
	"504": {"payer.subscriber.last_name", "patient.last_name"},
	"505": {"payer.subscriber.first_name", "patient.first_name"},
}

// These only say "look at the other code".
var pointers = map[string]bool{"21": true, "511": true, "512": true, "732": true}

func zips(part string) []string {
	out := []string{}
	for _, p := range []string{"agency.address", "patient.address", "payer.subscriber.address", "ambulance.origin.address", "ambulance.destination.address"} {
		out = append(out, p+"."+part)
	}
	return out
}

// corrections decides every refused claim: send it again corrected, or stop it.
func (r *Runner) corrections(b *engine.Batch) []outgoing {
	out := []outgoing{}
	ids := []string{}
	for id, rec := range r.Store.Claims {
		if rec.Status == WasRejected {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		rec := r.Store.Claims[id]
		o, why := r.correct(b, rec)
		if o == nil {
			rec.stop(rec.Reason+" "+why, "status-codes")
			r.Store.note(r.now(), id, "stopped for a person: "+why)
			continue
		}
		r.Store.note(r.now(), id, "corrected: "+o.why)
		out = append(out, *o)
	}
	return out
}

func (r *Runner) correct(b *engine.Batch, rec *Record) (*outgoing, string) {
	last := rec.last()
	if n := len(rec.round()); n >= MaxAttempts {
		return nil, fmt.Sprintf("It has been sent %d times, which is the limit without a person.", n)
	}
	codes, reused := []string{}, false
	for _, a := range last.Answers {
		if a.Status != x12.Rejected {
			continue
		}
		if a.Kind == "999" {
			return nil, "The 999 found a format problem at " + where(a.Errors) + ". That points to the software, not to the trip."
		}
		for _, c := range a.Codes {
			switch {
			case c.Category == "TA1" && c.Code == "025":
				reused = true
			case c.Category == "TA1":
				return nil, "The whole file was refused with note code " + c.Code + "."
			case !slices.Contains([]string{"A3", "A6", "A7", "A8"}, c.Category):
				return nil, "Status " + c.Category + ":" + c.Code + " is not a plain refusal."
			case pointers[c.Code]:
			case !slices.Contains(codes, c.Code):
				codes = append(codes, c.Code)
			}
		}
	}
	// The same number was used before, so the file was never opened. The claim
	// itself is fine and goes again in a new file.
	if reused && len(codes) == 0 {
		return &outgoing{claim: last.Claim, why: "the file number had been used before, so the same claim goes in a new file", correction: last.Correction, approvedBy: last.ApprovedBy}, ""
	}
	if len(codes) == 0 {
		return nil, "The reply gives no standard code, so nothing can be corrected safely."
	}
	for _, c := range codes {
		if fixable[c] == nil {
			return nil, "Status code " + c + " is not one that may be corrected without a person."
		}
	}
	now := r.fresh(b, rec)
	if now == nil {
		return nil, "The trip is not in today's records."
	}
	if now.Claim == nil {
		why := "it is not ready"
		if len(now.Holds) > 0 {
			why = now.Holds[0].Reason
		}
		return nil, "Today's records hold the trip: " + why
	}
	if now.Claim.ClaimID != rec.ClaimID {
		return nil, "Today's records bill a different payer, so this would be a new claim."
	}
	changes := Compare(last.Claim, now.Claim)
	if len(changes) == 0 {
		return nil, "The records still show the same values, so there is no proof of what is right."
	}
	allowed := []string{}
	for _, c := range codes {
		hit := false
		for _, ch := range changes {
			hit = hit || within(ch.Field, fixable[c])
		}
		if !hit {
			return nil, "Nothing in the records changes the part that status code " + c + " refused."
		}
		allowed = append(allowed, fixable[c]...)
	}
	names := []string{}
	for _, ch := range changes {
		if !within(ch.Field, allowed) {
			return nil, "The records also changed " + strings.ReplaceAll(ch.Field, "_", " ") + ", which the payer did not ask about."
		}
		names = append(names, fmt.Sprintf("%s from %s to %s", ch.Field, ch.Before, ch.After))
	}
	for _, a := range rec.Attempts {
		if len(Compare(a.Claim, now.Claim)) == 0 {
			return nil, "The corrected claim is the same as one that was already refused."
		}
	}
	return &outgoing{claim: now.Claim, changes: changes, why: strings.Join(names, "; "), correction: last.Correction, approvedBy: last.ApprovedBy}, ""
}

const neverCame = "the clearinghouse said the file never came"

// Release sends a stopped claim again because a person says so. The person has
// fixed the records or, with notReceived, has heard from Office Ally that the
// file never came. That second kind also takes a claim still marked sent, once
// it has been silent for a day. The engine still checks the trip.
func (r *Runner) Release(b *engine.Batch, claimID string, notReceived bool) (*SendResult, error) {
	rec := r.Store.Claims[claimID]
	if rec == nil {
		return nil, fmt.Errorf("claim %s is not in the state file", claimID)
	}
	last := rec.last()
	if rec.Status != NeedsPerson && !(notReceived && rec.Status == Sent) {
		return nil, fmt.Errorf("claim %s is marked %s, so it is not waiting for a person", claimID, rec.Status)
	}
	if notReceived && len(last.Answers) == 0 && last.SentAt != "never" {
		if err := r.lost(last.FileName, rec.Status == Sent); err != nil {
			return nil, err
		}
	}
	refused := last.SentAt == "never"
	if len(last.Answers) > 0 {
		status, _, _ := judge(last)
		refused = status == WasRejected
		notReceived = false // it was answered, so it did arrive
	}
	for _, a := range rec.round() {
		for _, n := range a.Answers {
			if n.Status == x12.Accepted && n.From == x12.FromPayer {
				return nil, fmt.Errorf("the payer accepted claim %s at some point, so sending it again could bill twice", claimID)
			}
		}
	}
	if !refused && !notReceived {
		return nil, fmt.Errorf("claim %s was not refused. Send it again only if Office Ally says the file never came", claimID)
	}
	now := r.fresh(b, rec)
	if now == nil {
		return nil, fmt.Errorf("trip %s is not in the batch", rec.TripID)
	}
	res := &SendResult{Report: &engine.Report{AsOf: b.AsOf, Results: []engine.Result{*now}}, Files: []*x12.Output{}}
	if now.Claim == nil {
		return res, fmt.Errorf("the trip is still held: %s", now.Holds[0].Reason)
	}
	if now.Claim.ClaimID != claimID {
		return res, fmt.Errorf("the records now bill a different payer, so this is a new claim. Use send")
	}
	why := "released by a person"
	if !refused {
		why = neverCame
	}
	r.Store.note(r.now(), claimID, why)
	return res, r.dispatch([]outgoing{{claim: now.Claim, changes: Compare(last.Claim, now.Claim), why: why, correction: last.Correction, approvedBy: last.ApprovedBy}}, res)
}

// lost checks what we know ourselves before believing that a file never came.
func (r *Runner) lost(name string, silent bool) error {
	s := r.Store.Files[name]
	if s == nil {
		return fmt.Errorf("file %s is not in the state file", name)
	}
	if s.FileID != "" {
		return fmt.Errorf("Office Ally gave file %s its own number, %s, so it did arrive", name, s.FileID)
	}
	for _, a := range r.sent().byFile[name] {
		if len(a.Answers) > 0 {
			return fmt.Errorf("a reply came for claim %s in file %s, so the file did arrive", a.Claim.ClaimID, name)
		}
		if at, err := time.Parse(time.RFC3339, a.SentAt); silent && err == nil && r.now().Sub(at) < OverdueAfter {
			return fmt.Errorf("file %s went out less than a day ago. Replies can take that long", name)
		}
	}
	return nil
}

// FileResult is what ReleaseFile reports.
type FileResult struct {
	SendResult
	Kept []Waiting `json:"kept"` // claims that did not go again, and why
}

// ReleaseFile sends every claim of a file again after Office Ally said the file
// never came. A claim whose trip no longer passes waits for a person.
func (r *Runner) ReleaseFile(b *engine.Batch, name string) (*FileResult, error) {
	res := &FileResult{SendResult{&engine.Report{AsOf: b.AsOf, Results: []engine.Result{}}, []*x12.Output{}}, []Waiting{}}
	if err := r.lost(name, true); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, a := range r.sent().byFile[name] {
		if rec := r.Store.Claims[a.Claim.ClaimID]; rec != nil && rec.last() == a && (rec.Status == Sent || rec.Status == NeedsPerson) {
			ids = append(ids, rec.ClaimID)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("no claim is still waiting on file %s. They were sent again already", name)
	}
	sort.Strings(ids)
	again := []outgoing{}
	for _, id := range ids {
		rec := r.Store.Claims[id]
		last, now := rec.last(), r.fresh(b, rec)
		why := ""
		switch {
		case now == nil:
			why = "The file with this claim never came, and the trip is not in today's records."
		case now.Claim == nil:
			why = "The file with this claim never came, and the trip is now held: " + now.Holds[0].Reason
		case now.Claim.ClaimID != id:
			why = "The file with this claim never came, and the records now bill a different payer."
		}
		if now != nil {
			res.Report.Results = append(res.Report.Results, *now)
		}
		if why != "" {
			rec.stop(why, "office-ally")
			res.Kept = append(res.Kept, Waiting{rec.AgencyID, rec.TripID, rec.TripIDs, id, rec.Reason, rec.Sources})
			r.Store.note(r.now(), id, "stopped for a person: "+why)
			continue
		}
		r.Store.note(r.now(), id, neverCame)
		again = append(again, outgoing{claim: now.Claim, changes: Compare(last.Claim, now.Claim), why: neverCame, correction: last.Correction, approvedBy: last.ApprovedBy})
	}
	return res, r.dispatch(again, &res.SendResult)
}

// fresh checks the one trip again with today's records.
func (r *Runner) fresh(b *engine.Batch, rec *Record) *engine.Result {
	if b == nil {
		return nil
	}
	c := *b
	last := rec.last()
	if last.Correction != "" && last.Claim.FilingDeadline != "" { // the payer's own day still holds
		c.Refile = map[string]engine.Date{rec.TripID: last.Claim.FilingDeadline}
	}
	c.Trips = nil
	ids := last.Claim.TripIDs()
	for _, t := range b.Trips {
		if t.AgencyID == rec.AgencyID && slices.Contains(ids, t.TripID) {
			c.Trips = append(c.Trips, t)
		}
	}
	if len(c.Trips) != len(ids) {
		return nil
	}
	c.JoinTexasDays = len(ids) > 1
	c.History = slices.DeleteFunc(slices.Clone(b.History), func(h engine.PriorClaim) bool { return h.ClaimID == rec.ClaimID })
	all := r.check(&c, rec.ClaimID).Results
	res := &all[0]
	for i := range all { // the one that carries the claim, or else the one that stops it
		if all[i].Claim != nil {
			res = &all[i]
			break
		}
		if all[i].Status == engine.Held && res.Status != engine.Held {
			res = &all[i]
		}
	}
	if res.Claim != nil && !slices.Equal(res.Claim.TripIDs(), ids) {
		stopped := *res
		stopped.Claim, stopped.Status = nil, engine.Held
		stopped.Holds = append(stopped.Holds, engine.Hold{Rule: "duplicate", Reason: "The trips on this claim were " + strings.Join(ids, " and ") + ", and today's records would put different ones on it.", Sources: engine.Src("tx-one-claim")})
		return &stopped
	}
	if res.Claim != nil && res.Claim.ClaimID == rec.ClaimID { // a refused replacement is still a replacement
		res.Claim.Frequency, res.Claim.OriginalNumber = last.Claim.Frequency, last.Claim.OriginalNumber
	}
	return res
}

func where(es []x12.FieldError) string {
	if len(es) == 0 {
		return "an unnamed place"
	}
	e := es[0]
	s := e.Loop + " " + e.Segment
	if e.Element != "" {
		s += fmt.Sprintf(", element %s", e.Element)
	}
	return strings.TrimSpace(s)
}

// onTrip is the front of a field that belongs to one of several trips on a claim.
var onTrip = regexp.MustCompile(`^trips\[\d+\]\.`)

func within(field string, allowed []string) bool {
	if onTrip.MatchString(field) { // the same facts, said for that trip
		field = strings.Replace(onTrip.ReplaceAllString(field, ""), "diagnosis_pointers", "diagnoses", 1)
	}
	for _, a := range allowed {
		if field == a || strings.HasPrefix(field, a+".") || strings.HasPrefix(field, a+"[") {
			return true
		}
	}
	return false
}

// Compare lists every field that differs between two versions of a claim. The
// filing deadline is left out because it is not part of the claim file.
func Compare(a, b *engine.Claim) []Change {
	flat := func(c *engine.Claim) map[string]string {
		raw, _ := json.Marshal(c)
		var v map[string]any
		d := json.NewDecoder(strings.NewReader(string(raw)))
		d.UseNumber()
		d.Decode(&v)
		delete(v, "filing_deadline")
		out := map[string]string{}
		flatten("", v, out)
		return out
	}
	x, y := flat(a), flat(b)
	keys := map[string]bool{}
	for k := range x {
		keys[k] = true
	}
	for k := range y {
		keys[k] = true
	}
	out := []Change{}
	for k := range keys {
		if x[k] != y[k] {
			out = append(out, Change{k, x[k], y[k]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

func flatten(at string, v any, out map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			p := k
			if at != "" {
				p = at + "." + k
			}
			flatten(p, x, out)
		}
	case []any:
		for i, x := range t {
			flatten(fmt.Sprintf("%s[%d]", at, i), x, out)
		}
	default:
		out[at] = fmt.Sprint(t)
	}
}
