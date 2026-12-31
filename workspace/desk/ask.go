package desk

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"loadedmile/workspace/records"
)

// The ask box is a fixed reader, not a language model. It knows a set of
// questions, answers them by quoting saved records, and says so when a question
// is not one it can answer. Nothing it says can come from anywhere else.

// Question is what a person typed, and the trip on their screen if there is one.
type Question struct {
	May      May    `json:"-"`
	Text     string `json:"question"`
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
}

// Reply is the answer. Every line has at least one link.
type Reply struct {
	Answered   bool   `json:"answered"`
	Understood string `json:"understood"` // the question as it was read
	Trip       *Hit   `json:"trip"`       // the trip it is about, if it is about one
	Lines      []Line `json:"lines"`
	Which      *Hits  `json:"which"`   // more than one trip fits: choose one
	Closest    []Near `json:"closest"` // when there is no answer
}

type Line struct {
	Text  string `json:"text"`
	Links []Link `json:"links"`
}

// Link goes to a record on a trip, to a list in the inbox, to a list of trips or
// to the list of what the software did.
type Link struct {
	To       string  `json:"to"` // record, inbox, trips or activity
	Label    string  `json:"label"`
	AgencyID string  `json:"agency_id,omitempty"`
	TripID   string  `json:"trip_id,omitempty"`
	RecordID string  `json:"record_id,omitempty"`
	Quote    string  `json:"quote,omitempty"`
	Filter   *Filter `json:"filter,omitempty"`
	Status   string  `json:"status,omitempty"`
	Kind     string  `json:"kind,omitempty"`
}

// Near is a record that shares words with the question.
type Near struct {
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
	records.Record
}

var splitter = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func wordsOf(s string) []string {
	return slices.DeleteFunc(splitter.Split(strings.ToLower(s), -1), func(w string) bool { return w == "" })
}

var small = set(`a about an and any anything are as at be been but by can could did do does for from get give go going gone got had has have he her here him his how i if in into is it its just let list look many me much my need no not now of on one or our out over please say says shall she should show so some still tell than that the their them then there these they thing things this those to us was we were what what's whats when where which who whose why will with would you your yet s t re ll d ve`)

func set(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// notNames are English words that are also names.
var notNames = set("may will grace pearl opal dale bill mark sent unit case")

// Ask answers one question.
func (d *Desk) Ask(q Question, me string) (*Reply, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	text := strings.ToLower(strings.TrimSpace(q.Text))
	if text == "" {
		return nil, refuse("Type a question first.")
	}
	if len(text) > 500 {
		return nil, refuse("That is too long for one question.")
	}
	at, which, named := d.whichTrip(text, q)
	if !named {
		if r := d.askBook(q.May, text, me, at >= 0); r != nil {
			return r, nil
		}
	}
	if which != nil {
		return &Reply{Understood: "A question about one trip", Lines: []Line{}, Which: which, Closest: []Near{}}, nil
	}
	if at < 0 {
		return &Reply{Understood: "", Lines: []Line{}, Closest: []Near{}}, nil
	}
	p, err := d.page(d.trips[at].AgencyID, d.trips[at].TripID)
	if err != nil {
		return nil, err
	}
	r := d.askTrip(text, p)
	h := d.hit(at)
	r.Trip = &h
	return r, nil
}

// whichTrip finds the trip a question is about: a number in it, a name in it, or
// the trip on the screen.
func (d *Desk) whichTrip(text string, q Question) (at int32, which *Hits, named bool) {
	here := int32(-1)
	if n, ok := d.byID[key(q.AgencyID, q.TripID)]; ok && q.May.ok(q.AgencyID) {
		here = n
	}
	find := []string{}
	name := false
	for _, w := range strings.Fields(text) {
		w = strings.Trim(w, `.,?!;:'"()`)
		w = strings.TrimSuffix(strings.TrimSuffix(w, "'s"), "’s")
		if s := searchWords(w); usDate.MatchString(w) || isDay(w) {
			find = append(find, s...)
			continue
		}
		if len(w) >= 6 && strings.ContainsAny(w, "0123456789") {
			for i := range d.trips {
				if !q.May.ok(d.trips[i].AgencyID) {
					continue
				}
				if d.trips[i].TripID == w || strings.EqualFold(d.trips[i].ClaimID, w) {
					return int32(i), nil, true
				}
			}
		}
		if len(w) > 2 && d.names[w] && !small[w] && !notNames[w] && !d.isUser(w) {
			find, name = append(find, " "+w), true
		}
	}
	if !name {
		return here, nil, false
	}
	if here >= 0 && d.trips[here].has(find) {
		return here, nil, true
	}
	hits := &Hits{Rows: []Hit{}}
	last := int32(-1)
	need, rest := []Hit{}, []Hit{} // trips that need a person are the likelier ones
	for i := range d.trips {
		if q.May.ok(d.trips[i].AgencyID) && d.trips[i].has(find) {
			last = int32(i)
			hits.Total++
			if d.is(&d.trips[i], "needs_person") {
				if len(need) < 8 {
					need = append(need, d.hit(last))
				}
			} else if len(rest) < 8 {
				rest = append(rest, d.hit(last))
			}
		}
	}
	hits.Rows = append(need, rest...)
	hits.Rows = hits.Rows[:min(8, len(hits.Rows))]
	switch hits.Total {
	case 0:
		return here, nil, false
	case 1:
		return last, nil, true
	}
	return -1, hits, true
}

func isDay(w string) bool { return len(w) == 10 && addDays(w, 0) == w }

func (d *Desk) isUser(w string) bool {
	for _, u := range d.about.Users {
		if slices.Contains(wordsOf(u.Name), w) {
			return true
		}
	}
	return false
}

// tripAsk is one kind of question about a trip.
type tripAsk struct {
	name string
	is   *regexp.Regexp
	say  func(a *asked)
}

type asked struct {
	d *Desk
	p *TripPage
	r *Reply
	q string
}

func (a *asked) link(id, quote string) Link {
	title, _, ok := a.p.Text(id)
	if !ok {
		title = "The trip"
	}
	return Link{To: "record", Label: title, AgencyID: a.p.AgencyID, TripID: a.p.TripID, RecordID: id, Quote: quote}
}

func (a *asked) line(text string, links ...Link) { a.r.Lines = append(a.r.Lines, Line{text, links}) }

// quote says a whole record in its own words.
func (a *asked) quote(before, id string) {
	_, text, ok := a.p.Text(id)
	if ok {
		a.line(before+text, a.link(id, ""))
	}
}

func (a *asked) section(id string) { a.quote("", id) }

func (a *asked) papers(kind, none string) {
	found := false
	for _, x := range a.p.Papers {
		if x.Kind == kind {
			found = true
			state := map[string]string{"on_file": "On file. ", "problem": "On file, with a problem. ", "missing": "Missing. "}[x.State]
			a.line(state+x.Text, a.link(x.RecordID, ""))
		}
	}
	if !found {
		a.line(none, a.link(a.p.Claim.RecordID, ""))
	}
}

func (a *asked) events(kinds ...string) {
	for _, e := range a.p.History {
		if slices.Contains(kinds, e.Kind) {
			a.event(e)
		}
	}
}

func (a *asked) event(e records.Event) {
	links := []Link{a.link(e.RecordID, "")}
	for _, p := range e.Proof {
		links = append(links, a.link(p.RecordID, p.Quote))
	}
	text := e.Did + " on " + nice(e.At[:10]) + "."
	if e.Reason != "" {
		text += " Reason: " + e.Reason
	}
	a.line(text, links...)
}

func (a *asked) stand() {
	for _, it := range a.p.Open {
		switch s := it.State; s.State {
		case "open":
			a.line("It needs a person now: "+it.Title+". "+it.Item.Why, a.proof(it)...)
		case "parked":
			a.line("It is parked until "+nice(s.Until)+": "+it.Title+".", a.proof(it)...)
		case "waiting":
			a.line(fmt.Sprintf("%s answered \"%s\": %s. It comes back on %s if nothing arrives.", a.d.userName(s.By), it.Title, s.Says, nice(s.Until)), a.proof(it)...)
		case "done":
			a.line(fmt.Sprintf("%s answered \"%s\": %s. %s", a.d.userName(s.By), it.Title, s.Says, s.Next), a.proof(it)...)
		}
	}
}

func (a *asked) proof(it Detail) []Link {
	out := []Link{}
	for _, p := range it.Item.Proof {
		out = append(out, a.link(p.RecordID, p.Quote))
	}
	return out
}

func (a *asked) newest() {
	if n := len(a.p.History); n > 0 {
		e := a.p.History[n-1]
		a.line("The last thing on record: "+e.Did+", on "+nice(e.At[:10])+".", a.link(e.RecordID, ""))
	}
}

var tripAsks = []tripAsk{
	{"What is the deadline?", re(`\b(deadline|due|last day|how long|time left|appeal by|too late)\b`), func(a *asked) {
		for _, it := range a.p.Open {
			if it.Due != "" && it.State.State != "done" {
				a.line(fmt.Sprintf("%s: the last day is %s. %s", it.Title, nice(it.Due), it.Item.DueWhy), a.proof(it)...)
			}
		}
		if len(a.r.Lines) == 0 {
			a.line("No deadline is recorded on this trip.", a.link(a.p.Claim.RecordID, ""))
		}
	}},
	{"Why was it denied or refused?", re(`\b(den(y|ied|ial|ials)|reject\w*|refus\w*|turned down|not paid|n't paid|won't pay|bounced?|sent back|not pay|n't pay)\b`), func(a *asked) {
		for _, x := range a.p.Payments {
			if x.Kind == "denial" || x.Kind == "takeback" {
				did := " denied it on "
				if x.Kind == "takeback" {
					did = " took its payment back on "
				}
				a.line(fmt.Sprintf("%s%s%s, code %s. The payer's words: %s", x.From, did, nice(x.On), x.Code, x.Text), a.link(x.RecordID, x.Text))
			}
		}
		for _, x := range a.p.Claim.Replies {
			if strings.Contains(x.Text, "refused the claim") {
				a.line("It was refused on "+nice(x.On)+" before the payer looked at it: "+x.Text, a.link(x.RecordID, ""))
			}
		}
		if len(a.r.Lines) == 0 {
			a.line("No denial or refusal is on record for this trip. It stands at: "+a.p.StatusNow.Text+".", a.link(a.p.Claim.RecordID, ""))
			return
		}
		a.events("corrected")
		a.stand()
	}},
	{"What did the patient get billed?", re(`\b(statements?|mailed|bill(ed)? the patient|patient'?s? bills?|hardship|patient (say|said|wrote|asked?))\b`), func(a *asked) {
		for _, x := range a.p.Payments {
			if x.Kind == "statement" {
				a.line(nice(x.On)+": "+x.Text, a.link(x.RecordID, ""))
			}
		}
		for _, x := range a.p.Papers {
			if x.Kind == "hardship" || x.Kind == "dispute" {
				a.quote("", x.RecordID)
			}
		}
		if len(a.r.Lines) == 0 {
			a.line("No statement has gone to the patient.", a.link(a.p.Claim.RecordID, ""))
		}
	}},
	{"What is still owed?", re(`\b(owed?|owes|owing|balance|left to pay|outstanding)\b`), func(a *asked) {
		links := []Link{a.link(a.p.Claim.RecordID, "")}
		for _, x := range a.p.Payments {
			if x.Kind != "statement" {
				links = append(links, a.link(x.RecordID, ""))
			}
		}
		a.line(fmt.Sprintf("The balance is %s, from a charge of %s.", records.Money(a.p.BalanceCents), records.Money(a.p.ChargeCents)), links...)
		a.line("It stands at: "+a.p.StatusNow.Text+".", links[0])
	}},
	{"What was paid?", re(`\b(pa(y|ys|id|yment|yments|ying)|money|allowed|short|took back|takeback|refund|adjust\w*|charged?|cost|price)\b`), func(a *asked) {
		for _, x := range a.p.Payments {
			if x.Kind == "statement" {
				continue
			}
			text := x.Text
			if x.Kind == "adjustment" {
				text = records.Money(x.AmountCents) + " written down. " + x.Text
			}
			a.line(nice(x.On)+", "+records.PaymentNames[x.Kind]+", "+x.From+": "+text, a.link(x.RecordID, ""))
		}
		if len(a.r.Lines) == 0 {
			a.line("No payment is on record.", a.link(a.p.Claim.RecordID, ""))
		}
		a.line(fmt.Sprintf("The charge is %s and the balance is %s.", records.Money(a.p.ChargeCents), records.Money(a.p.BalanceCents)), a.link(a.p.Claim.RecordID, ""))
	}},
	{"How many miles?", re(`\b(miles?|mileage|odometer|how far)\b`), func(a *asked) {
		a.section("chart-miles")
		for _, l := range a.p.Claim.Lines {
			if l.HCPCS == "A0425" {
				a.quote("Billed as: ", l.RecordID)
			}
		}
	}},
	{"Is there a signature?", re(`\b(sign(ed|ature|atures)?)\b`), func(a *asked) {
		a.papers("signature", "No signature is on file.")
		if strings.Contains(a.q, "doctor") || strings.Contains(a.q, "physician") {
			a.papers("pcs", "No physician certification is on file.")
		}
	}},
	{"What does the certification say?", re(`\b(pcs|certif\w*|medical(ly)? necess\w*|bed.?confined|confined)\b`), func(a *asked) {
		a.papers("pcs", "No physician certification is on file.")
		a.section("chart-story")
	}},
	{"Is there an authorization?", re(`\b(auth|authoriz\w*|authoris\w*|approval|approved)\b`), func(a *asked) { a.papers("auth", "No authorization is on file.") }},
	{"How was it coded?", re(`\b(level|a04\d\d|als|bls|cod(e|ed|es|ing)|hcpcs|modifiers?|diagnos\w*|icd\S*)\b`), func(a *asked) {
		a.section(a.p.Claim.RecordID)
		for _, l := range a.p.Claim.Lines {
			a.quote("", l.RecordID)
		}
		a.events("coded")
		a.stand()
	}},
	{"When was the claim sent?", re(`\b(sent|submitted|filed|send|claim number|clearinghouse|transmi\w*)\b`), func(a *asked) {
		if a.p.Claim.SentOn == "" {
			a.line("The claim has not been sent.", a.link(a.p.Claim.RecordID, "It has not been sent"))
		} else {
			a.line(fmt.Sprintf("Claim %s was sent on %s.", a.p.ClaimID, nice(a.p.Claim.SentOn)), a.link(a.p.Claim.RecordID, "Sent on "+a.p.Claim.SentOn))
		}
		for _, x := range a.p.Claim.Replies {
			a.line(nice(x.On)+": "+x.Text, a.link(x.RecordID, ""))
		}
		a.stand()
	}},
	{"Who covers this patient?", re(`\b(cover\w*|insur\w*|payers?|member|eligib\w*|plan|plans|medicare|medicaid|who pays)\b`), func(a *asked) {
		a.papers("eligibility", "No eligibility answer is on file.")
		a.papersIf("retro")
		a.events("coverage")
	}},
	{"Who is the patient?", re(`\b(birth\w*|born|dob|address|phone|how old|lives?)\b`), func(a *asked) {
		address := cmp.Or(a.p.Patient.Address, "no address on file")
		a.line(fmt.Sprintf("%s, born %s, %s, %s.", a.p.PatientName, nice(a.p.BirthDate), address, a.p.Patient.Phone), a.link("chart-dispatch", ""))
	}},
	{"Who was the crew?", re(`\b(crew|crews|paramedics?|medics?|emts?|unit|ambulance|who (went|responded|drove|wrote))\b`), func(a *asked) {
		a.line(fmt.Sprintf("%s, with %s.", a.p.Chart.Unit, strings.Join(a.p.Chart.Crew, " and ")), a.link("chart-dispatch", ""))
		a.section("chart-story")
	}},
	{"What were the vital signs?", re(`\b(vitals?|blood pressure|pulse|oxygen|breathing rate)\b`), func(a *asked) { a.section("chart-vitals") }},
	{"Where did they go?", re(`\b(hospital|destination|origin|pick(ed)? ?up|taken|where (did|was) (they|he|she|the patient)|from where)\b`), func(a *asked) {
		a.line(fmt.Sprintf("From %s to %s.", a.p.Chart.From, a.p.Chart.To), a.link("chart-miles", ""))
	}},
	{"What notes are there?", re(`\b(notes?)\b`), func(a *asked) {
		for _, n := range a.p.Notes {
			a.line(fmt.Sprintf("%s, %s: %s", a.d.userName(n.UserID), nice(n.At[:10]), n.Text), a.link(n.ChangeID, ""))
		}
		if len(a.p.Notes) == 0 {
			a.line("Nobody has added a note.", a.link(a.p.Claim.RecordID, ""))
		}
	}},
	{"What did the software do?", re(`\b(software|autopilot|history|automatic\w*|who (did|changed|answered)|what happened to (the|this) claim)\b`), func(a *asked) {
		for _, e := range a.p.History {
			a.event(e)
		}
		a.stand()
	}},
	{"Where does it stand?", re(`\b(status|stand|stands|stuck|waiting|wait|next|happening|where is|why .*(here|stop\w*|person|hold|held))\b`), func(a *asked) {
		a.line("It stands at: "+a.p.StatusNow.Text+".", a.link(a.p.Claim.RecordID, ""))
		a.stand()
		a.newest()
	}},
	{"What did the crew find?", re(`\b(happened|story|chart\w*|complain\w*|narrative|found|condition|walk\w*|pain|wrong with|care|treat\w*)\b`), func(a *asked) {
		a.section("chart-dispatch")
		a.section("chart-story")
		a.section("chart-care")
	}},
}

func (a *asked) papersIf(kind string) {
	for _, x := range a.p.Papers {
		if x.Kind == kind {
			a.papers(kind, "")
			return
		}
	}
}

func re(s string) *regexp.Regexp { return regexp.MustCompile(s) }

func (d *Desk) askTrip(text string, p *TripPage) *Reply {
	text = strings.ReplaceAll(text, "’", "'")
	r := &Reply{Lines: []Line{}, Closest: []Near{}}
	a := &asked{d, p, r, text}
	for _, t := range tripAsks {
		if t.is.MatchString(text) {
			t.say(a)
			r.Answered, r.Understood = len(r.Lines) > 0, t.name
			return r
		}
	}
	// Not a question it knows. Show the records that share the most words.
	type scored struct {
		n int
		records.Record
	}
	best := []scored{}
	words := slices.DeleteFunc(wordsOf(text), func(w string) bool { return small[w] || len(w) < 3 })
	for _, rec := range p.All() {
		n, have := 0, " "+strings.Join(wordsOf(rec.Title+" "+rec.Text), " ")
		for _, w := range words {
			if strings.Contains(have, " "+w) {
				n++
			}
		}
		if n > 0 {
			best = append(best, scored{n, rec})
		}
	}
	slices.SortStableFunc(best, func(a, b scored) int { return cmp.Compare(b.n, a.n) })
	for _, b := range best[:min(4, len(best))] {
		r.Closest = append(r.Closest, Near{p.AgencyID, p.TripID, b.Record})
	}
	return r
}

var queueWords = []struct {
	queue string
	is    *regexp.Regexp
}{
	{"denials", re(`\b(denials?|denied|appeals?)\b`)},
	{"papers", re(`\b(papers?|paperwork|certifications?|pcs|authorizations?|signatures?)\b`)},
	{"coverage", re(`\b(coverage|no insurance)\b`)},
	{"details", re(`\b(patient details|missing details|demographics|addresses|birth dates?)\b`)},
	{"coding", re(`\b(coding)\b`)},
	{"sentback", re(`\b(sent back|rejected|rejections?|refused|refusals?)\b`)},
	{"money", re(`\b(money queue|short payments?|underpaid|takebacks?|refunds?|overpaid)\b`)},
	{"patients", re(`\b(patient bills|hardships?|patient requests?)\b`)},
	{"quiet", re(`\b(gone quiet|quiet|no answer|unanswered)\b`)},
	{"odd", re(`\b(second looks?)\b`)},
}

var statusWords = []struct {
	status string
	is     *regexp.Regexp
}{
	{"with_payer", re(`\bwith (the )?(payers?|insurance|insurers?)\b`)},
	{"with_patient", re(`\bwith (the )?patients?\b`)},
	{"with_agency", re(`\bwith (the )?agenc(y|ies)\b`)},
	{"closed", re(`\b(closed|paid in full|finished)\b`)},
	{"sending", re(`\b(going out|being sent)\b`)},
}

var (
	measure  = re(`\b(how many|how much|count|total|number of)\b`)
	topOne   = re(`\b(biggest|largest|most money|oldest)\b`)
	whoTop   = re(`\bwhich agenc(y|ies)\b`)
	software = re(`\b(software|autopilot)\b`)
	aboutAll = re(`\b(items?|inbox|open|all|everything|trips|claims|assigned|unassigned|today|this week|mine|agenc(y|ies))\b`)
	bookOK   = set(`items item inbox open all everything trips trip claims claim waiting worth assigned total number count person people need needs needing agency agencies most has have biggest largest money oldest software autopilot dollars currently right there are left work queue`)
)

// askBook answers questions about the whole book. It returns nil when the
// question is not one of those.
func (d *Desk) askBook(may May, text, me string, onTrip bool) *Reply {
	if !measure.MatchString(text) && !topOne.MatchString(text) && !whoTop.MatchString(text) && !(software.MatchString(text) && strings.Contains(text, "today")) && !re(`\b(assigned|due (today|this week))\b`).MatchString(text) {
		return nil
	}
	if onTrip && !aboutAll.MatchString(text) && !re(`\b(denials|refunds|rejections|hardships|takebacks|signatures|certifications)\b`).MatchString(text) {
		return nil
	}
	r := &Reply{Lines: []Line{}, Closest: []Near{}}
	left := text
	use := func(x *regexp.Regexp) bool {
		if !x.MatchString(left) {
			return false
		}
		left = x.ReplaceAllString(left, " ")
		return true
	}
	f := Filter{May: may, State: "open"}
	said := []string{}
	for _, a := range d.about.Agencies {
		if !may.ok(a.AgencyID) {
			continue
		}
		if use(re(`\b`+regexp.QuoteMeta(strings.ToLower(a.Name))+`\b`)) || use(re(`\b`+strings.ToLower(regexp.QuoteMeta(wordsOf(a.Name)[0]))+`\b`)) {
			f.AgencyID = a.AgencyID
			said = append(said, "at "+a.Name)
			break
		}
	}
	for _, s := range statusWords {
		if re(`\b(trips?|claims?)\b`).MatchString(text) && use(s.is) {
			if d.extra(left) != "" {
				return d.cannot(r, left)
			}
			n, cents := 0, int64(0)
			for i := range d.trips {
				if t := &d.trips[i]; may.ok(t.AgencyID) && (f.AgencyID == "" || t.AgencyID == f.AgencyID) && d.is(t, s.status) {
					n++
					cents += t.BalanceCents
				}
			}
			name := records.Statuses[s.status]
			r.Answered, r.Understood = true, strings.Join(append([]string{"Trips: " + strings.ToLower(name)}, said...), " ")
			line := fmt.Sprintf("%s.", count(n, "trip"))
			if cents != 0 {
				line = fmt.Sprintf("%s, with %s still owed.", count(n, "trip"), records.Money(cents))
			}
			r.Lines = append(r.Lines, Line{line, []Link{{To: "trips", Label: name, AgencyID: f.AgencyID, Status: s.status}}})
			return r
		}
	}
	if software.MatchString(text) {
		if !strings.Contains(text, "today") {
			return nil
		}
		if use(re(`\btoday\b`)); d.extra(left) != "" {
			return d.cannot(r, left)
		}
		kinds, n := map[string]int{}, 0
		for _, x := range d.recent {
			t := &d.trips[x.trip]
			if e := t.Recent[x.n]; e.At[:10] == d.about.AsOf && may.ok(t.AgencyID) && (f.AgencyID == "" || t.AgencyID == f.AgencyID) {
				kinds[e.Kind]++
				n++
			}
		}
		r.Answered, r.Understood = true, strings.Join(append([]string{"What the software did today"}, said...), " ")
		r.Lines = append(r.Lines, Line{fmt.Sprintf("It did %s today.", count(n, "thing")), []Link{{To: "activity", Label: "Done for you", AgencyID: f.AgencyID}}})
		for _, k := range ActivityKinds {
			if kinds[k.Kind] > 0 {
				r.Lines = append(r.Lines, Line{fmt.Sprintf("%s: %d.", k.Name, kinds[k.Kind]), []Link{{To: "activity", Label: k.Name, AgencyID: f.AgencyID, Kind: k.Kind}}})
			}
		}
		return r
	}
	what := "Items that need a person"
	for _, q := range queueWords {
		if use(q.is) {
			f.Queue = q.queue
			for _, x := range records.Queues {
				if x.Queue == q.queue {
					what = x.Name + " that need a person"
				}
			}
			break
		}
	}
	for _, u := range d.about.Users {
		w := wordsOf(u.Name)
		if use(re(`\b` + regexp.QuoteMeta(w[len(w)-1]) + `\b`)) {
			f.Owner = u.UserID
			said = append(said, "assigned to "+u.Name)
		}
	}
	if use(re(`\b(mine|assigned to me|do i have|i have|my)\b`)) {
		f.Owner = me
		said = append(said, "assigned to you")
	} else if use(re(`\b(unassigned|nobody|not assigned)\b`)) {
		f.Owner = "none"
		said = append(said, "assigned to nobody")
	}
	switch {
	case use(re(`\bdue today\b`)):
		f.Due = d.about.AsOf
		said = append(said, "due today")
	case use(re(`\bdue (this week|in the next (7|seven) days|next (7|seven) days)\b`)):
		f.Due = addDays(d.about.AsOf, 7)
		said = append(said, "due by "+nice(f.Due))
	}
	for word, name := range d.payers {
		if use(re(`\b` + regexp.QuoteMeta(word) + `\b`)) {
			f.Payer = name
			said = append(said, "with "+name)
			break
		}
	}
	if use(re(`\bparked\b`)) {
		f.State = "parked"
		what = strings.Replace(what, "that need a person", "that are parked", 1)
	}
	if d.extra(left) != "" {
		return d.cannot(r, left)
	}
	r.Answered, r.Understood = true, strings.Join(append([]string{what}, said...), " ")
	n, cents := 0, int64(0)
	by := map[string]Count{}
	var top *item
	old := re(`\boldest\b`).MatchString(text)
	for _, it := range d.order {
		s := d.state(it)
		rest, q, a, st := d.match(it, s, f, me, nil)
		if !rest || !q || !a || !st {
			continue
		}
		n++
		cents += it.AmountCents
		c := by[d.trips[it.trip].AgencyID]
		c.Items, c.AmountCents = c.Items+1, c.AmountCents+it.AmountCents
		by[d.trips[it.trip].AgencyID] = c
		if top == nil || old && it.Since < top.Since || !old && it.AmountCents > top.AmountCents {
			top = it
		}
	}
	link := func(f Filter, label string) Link { return Link{To: "inbox", Label: label, Filter: &f} }
	r.Lines = append(r.Lines, Line{fmt.Sprintf("%s, worth %s.", count(n, "item"), records.Money(cents)), []Link{link(f, "Show them in the inbox")}})
	if whoTop.MatchString(text) && n > 0 {
		r.Lines = r.Lines[:0]
		ids := []string{}
		for id := range by {
			ids = append(ids, id)
		}
		money := re(`\bmoney\b`).MatchString(text)
		slices.SortFunc(ids, func(a, b string) int {
			if money {
				return cmp.Or(cmp.Compare(by[b].AmountCents, by[a].AmountCents), strings.Compare(a, b))
			}
			return cmp.Or(cmp.Compare(by[b].Items, by[a].Items), strings.Compare(a, b))
		})
		for _, id := range ids[:min(5, len(ids))] {
			g := f
			g.AgencyID = id
			r.Lines = append(r.Lines, Line{fmt.Sprintf("%s: %s, worth %s.", d.agencyName(id), count(by[id].Items, "item"), records.Money(by[id].AmountCents)), []Link{link(g, d.agencyName(id))}})
		}
	} else if topOne.MatchString(text) && top != nil {
		t := &d.trips[top.trip]
		r.Lines = append(r.Lines, Line{fmt.Sprintf("%s at %s: %s, %s, waiting since %s.", t.PatientName, d.agencyName(t.AgencyID), top.Title, records.Money(top.AmountCents), nice(top.Since)),
			[]Link{{To: "record", Label: "Open the trip", AgencyID: t.AgencyID, TripID: t.TripID, RecordID: top.Item.Proof[0].RecordID, Quote: top.Item.Proof[0].Quote}}})
	}
	return r
}

// extra is the first word of a question nothing accounted for. A count that
// quietly ignored a word would be a wrong answer.
func (d *Desk) extra(left string) string {
	for _, w := range wordsOf(left) {
		if !small[w] && !bookOK[w] {
			return w
		}
	}
	return ""
}

func (d *Desk) cannot(r *Reply, left string) *Reply {
	r.Understood = "A count that uses the word \"" + d.extra(left) + "\", which is not something it can count by"
	return r
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strings.TrimPrefix(strings.TrimSuffix(records.Money(int64(n)*100), ".00"), "$") + " " + what + "s"
}

// Kind is a sort of thing the software does.
type Kind struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// ActivityKinds in the order they happen to a trip.
var ActivityKinds = []Kind{{"coded", "Coded trips"}, {"coverage", "Checked coverage"}, {"sent", "Sent claims and read replies"}, {"posted", "Posted payments"}, {"corrected", "Corrected and sent again"}, {"chased", "Asked for the status"}, {"billed", "Billed patients"}, {"handed", "Handed to the agency"}, {"stopped", "Stopped and asked a person"}}
