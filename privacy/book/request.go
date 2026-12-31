// Package book works out where things stand: what a patient asked for, what is due and
// by when, who may be told what, how long papers are kept, and what a breach asks of us.
// It reads what is given to it and keeps nothing.
package book

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"loadedmile/privacy/law"
)

// Refusal says in plain words why something cannot be taken as given.
type Refusal struct {
	Code string
	Text string
}

func (r Refusal) Error() string { return r.Text }

func no(code, f string, a ...any) error { return Refusal{code, fmt.Sprintf(f, a...)} }

// Patient is who the records are about.
type Patient struct {
	Name string `json:"name"`
	DOB  string `json:"dob"`
	Died string `json:"died_on,omitempty"`
}

// Same says whether two entries are one person: the same birth date, and names that can be
// one name. Without a birth date nobody is the same.
func (p Patient) Same(q Patient) bool {
	return p.DOB != "" && p.DOB == q.DOB && oneName(p.Name, q.Name)
}

var titles = []string{"dr", "mr", "mrs", "ms", "jr", "sr", "ii", "iii"}

// parts takes "Doe-Smith, Jane A." apart: jane, a and doe, smith.
func parts(name string) (first string, middle []string, last string) {
	if l, f, ok := strings.Cut(name, ","); ok {
		name = f + " " + l
	}
	f := strings.Fields(strings.ToLower(strings.NewReplacer(".", " ", "-", " ", "'", "", "’", "").Replace(name)))
	if left := slices.DeleteFunc(slices.Clone(f), func(w string) bool { return slices.Contains(titles, w) }); len(left) > 0 {
		f = left
	}
	switch len(f) {
	case 0:
		return "", nil, ""
	case 1:
		return "", nil, f[0]
	}
	return f[0], f[1 : len(f)-1], f[len(f)-1]
}

// oneName says whether two ways of writing a name can be one person. First and last name
// are the same, and middle names, where both have them, do not speak against it. Twins
// called Maria Ana and Maria Eva stay two people.
func oneName(a, b string) bool {
	f1, m1, l1 := parts(a)
	f2, m2, l2 := parts(b)
	if l1 == "" || f1 != f2 || l1 != l2 {
		return false
	}
	if len(m1) == 0 || len(m2) == 0 {
		return true
	}
	for _, x := range m1 {
		for _, y := range m2 {
			if x == y || len(x) == 1 && strings.HasPrefix(y, x) || len(y) == 1 && strings.HasPrefix(x, y) {
				return true
			}
		}
	}
	return false
}

// Kinds of request, in the words people use.
var Kinds = map[string]string{
	"copy":    "A copy of the record",
	"send":    "A copy sent to someone else",
	"correct": "A correction",
	"list":    "A list of who got the record",
	"limit":   "A limit on who is told",
	"reach":   "Another way to be reached",
}

// Request is one thing a patient asked for. Its head never changes; what happens is added.
type Request struct {
	AgencyID   string   `json:"agency_id"`
	RequestID  string   `json:"request_id"`
	Kind       string   `json:"kind"`
	Patient    Patient  `json:"patient"`
	TripIDs    []string `json:"trip_ids"` // empty: everything
	AskedBy    string   `json:"asked_by"` // patient, parent, representative or other
	AskerName  string   `json:"asker_name,omitempty"`
	ReceivedOn string   `json:"received_on"`
	Written    bool     `json:"written"`
	Electronic bool     `json:"electronic"` // we hold it on a computer and can give it that way
	What       string   `json:"what"`       // in their words

	To      string `json:"to,omitempty"`         // send: who gets it
	Address string `json:"address,omitempty"`    // send, reach: where, or the number
	Signed  bool   `json:"signed,omitempty"`     // send: the patient signed it
	Since   string `json:"since,omitempty"`      // list: from this day on
	Plan    string `json:"plan,omitempty"`       // limit: the health plan that is not to be told. Empty: someone else
	PaidAll bool   `json:"paid_in_full"`         // limit: someone other than the plan paid it in full
	NotTold string `json:"who_is_not,omitempty"` // limit: who else is not to be told

	Events []Event `json:"events"`
}

// Event is one thing that happened with a request.
type Event struct {
	Seq  int    `json:"seq"`
	On   string `json:"on"`
	By   string `json:"by"`
	Type string `json:"type"`

	Text   string `json:"text,omitempty"`   // the reason, the disagreement, the note, how who they are was checked
	Until  string `json:"until,omitempty"`  // more_time: the new day
	Ground string `json:"ground,omitempty"` // refused: which of the allowed reasons
	Part   bool   `json:"part,omitempty"`   // granted or refused in part
	Judge  string `json:"judge,omitempty"`  // refused: the licensed professional. reviewed: the other one
	Cents  int64  `json:"cents,omitempty"`  // fee
	To     string `json:"to,omitempty"`     // told: who was given the correction
	Copy   bool   `json:"copy,omitempty"`   // answer_back: the person was given a copy
}

// Types says what each event is, and for which kinds of request.
var Types = map[string]struct {
	Text  string
	Kinds []string
}{
	"who":         {"We checked who is asking", nil},
	"asked":       {"We asked them something", nil},
	"more_time":   {"We told them we need more time", []string{"copy", "send", "correct", "list"}},
	"fee":         {"We told them what it costs", []string{"copy", "send", "list"}},
	"granted":     {"Done as asked", nil},
	"refused":     {"Refused", []string{"copy", "send", "correct", "limit", "reach"}},
	"withdrawn":   {"They took it back", nil},
	"ask_review":  {"They want the refusal looked at again", []string{"copy", "send"}},
	"reviewed":    {"Another professional looked at it", []string{"copy", "send"}},
	"disagrees":   {"They disagree in writing", []string{"correct"}},
	"attach":      {"They want the request and refusal sent along", []string{"correct"}},
	"answer_back": {"We answered their disagreement", []string{"correct"}},
	"told":        {"We told someone about the correction", []string{"correct"}},
	"ended":       {"The limit or address ended", []string{"limit", "reach"}},
	"note":        {"Note", nil},
}

const longest = 4000

func words(name, s string, needed bool) error {
	if needed && strings.TrimSpace(s) == "" {
		return no("missing", "%s is missing.", name)
	}
	if len(s) > longest {
		return no("too_long", "%s is longer than %d letters.", name, longest)
	}
	return nil
}

// Check says whether a new request can be taken.
func (r *Request) Check(today string) error {
	if Kinds[r.Kind] == "" {
		return no("kind", "There is no kind of request called %q.", r.Kind)
	}
	if err := words("The patient's name", r.Patient.Name, true); err != nil {
		return err
	}
	if _, err := law.Parse(r.Patient.DOB); err != nil {
		return no("dob", "The birth date is missing or is not a day. Without it, two people of one name cannot be told apart.")
	}
	if _, err := law.Parse(r.ReceivedOn); err != nil {
		return no("received_on", "The day it came: %s.", err)
	}
	if r.ReceivedOn > today {
		return no("received_on", "It cannot have come on %s. Today is %s.", r.ReceivedOn, today)
	}
	if r.Patient.DOB > r.ReceivedOn {
		return no("dob", "The birth date is after the day it came.")
	}
	if r.Patient.Died != "" {
		if _, err := law.Parse(r.Patient.Died); err != nil || r.Patient.Died < r.Patient.DOB {
			return no("died_on", "The day of death is not a day, or is before the birth date.")
		}
		if r.AskedBy == "patient" {
			return no("asked_by", "The patient has died, so someone else is asking. Say who.")
		}
	}
	if !slices.Contains([]string{"patient", "parent", "representative", "other"}, r.AskedBy) {
		return no("asked_by", "asked_by has to be patient, parent, representative or other.")
	}
	if r.AskedBy != "patient" {
		if err := words("The name of who asks", r.AskerName, true); err != nil {
			return err
		}
	}
	for name, s := range map[string]string{"What they ask for": r.What, "The name": r.AskerName, "The receiver": r.To, "The address": r.Address, "The plan": r.Plan} {
		if err := words(name, s, false); err != nil {
			return err
		}
	}
	switch r.Kind {
	case "send":
		if strings.TrimSpace(r.To) == "" || strings.TrimSpace(r.Address) == "" {
			return no("to", "Say who gets it and where. The rule needs both.")
		}
	case "reach":
		if strings.TrimSpace(r.Address) == "" {
			return no("address", "Say where or how they want to be reached.")
		}
	case "correct":
		if err := words("What is to be corrected", r.What, true); err != nil {
			return err
		}
	case "limit":
		if strings.TrimSpace(r.Plan) == "" && strings.TrimSpace(r.NotTold) == "" {
			return no("limit", "Say who is not to be told: a health plan, or someone else.")
		}
	case "list":
		if r.Since != "" {
			if _, err := law.Parse(r.Since); err != nil || r.Since > r.ReceivedOn {
				return no("since", "since has to be a day before the request.")
			}
		}
	}
	return nil
}

// Due is one thing with a day on it.
type Due struct {
	On     string `json:"on"`
	What   string `json:"what"`
	Source string `json:"source"` // a rule in law.Sources, or "ours" for a day we chose
	Kind   string `json:"kind"`   // must, or ours
	State  string `json:"state"`  // open, met, late (done after the day) or missed (not done, and the day is over)
	DoneOn string `json:"done_on,omitempty"`
}

func due(on, what, source, done, today string) Due {
	d := Due{On: on, What: what, Source: source, Kind: "must", DoneOn: done, State: "open"}
	if source == "ours" {
		d.Kind = "ours"
	}
	switch {
	case done != "" && done <= on:
		d.State = "met"
	case done != "":
		d.State = "late"
	case today > on:
		d.State = "missed"
	}
	return d
}

// Open says whether a person still has to do something for it.
func (d Due) Open() bool { return d.DoneOn == "" }

// View is where a request stands today.
type View struct {
	State  string   `json:"state"` // open, done, part, refused, withdrawn
	Closed string   `json:"closed_on,omitempty"`
	Due    []Due    `json:"due"`
	Next   string   `json:"next_due,omitempty"`
	Do     []string `json:"to_do"`
	Know   []string `json:"good_to_know"`
	Letter []string `json:"letters"` // which letters can be written now
	Force  bool     `json:"in_force"`
}

// soon is a day we choose where the law gives none.
const soon = 10

func (r *Request) clocks(state string) []law.Clock {
	switch r.Kind {
	case "copy", "send":
		return law.Access(r.ReceivedOn, state, r.Written, r.Electronic)
	case "correct":
		return law.Amend(r.ReceivedOn)
	case "list":
		return law.List(r.ReceivedOn)
	}
	return []law.Clock{{On: law.Add(r.ReceivedOn, soon), Source: "ours"}}
}

func (r *Request) last(typ string) *Event {
	for i := len(r.Events) - 1; i >= 0; i-- {
		if r.Events[i].Type == typ {
			return &r.Events[i]
		}
	}
	return nil
}

// answered is the event that answered the request.
func (r *Request) answered() *Event {
	for i := range r.Events {
		switch r.Events[i].Type {
		case "granted", "refused", "withdrawn":
			return &r.Events[i]
		}
	}
	return nil
}

// refusal is the answer that said no, to all of it or to a part.
func (r *Request) refusal() *Event {
	if e := r.answered(); e != nil && (e.Type == "refused" || e.Type == "granted" && e.Part) {
		return e
	}
	return nil
}

// Look works out where a request stands. state is the agency's own state, such as TX.
func (r *Request) Look(state, today string) View {
	v := View{State: "open", Due: []Due{}, Do: []string{}, Know: []string{}, Letter: []string{}}
	end := r.answered()
	done := ""
	if end != nil {
		done, v.Closed = end.On, end.On
		v.State = map[string]string{"granted": "done", "refused": "refused", "withdrawn": "withdrawn"}[end.Type]
		if end.Part {
			v.State = "part"
		}
	}
	more := r.last("more_time")
	for _, c := range r.clocks(state) {
		on, what := c.On, map[string]string{"copy": "Give them the copy, or refuse in writing", "send": "Send the copy, or refuse in writing", "correct": "Make the correction, or refuse in writing",
			"list": "Give them the list", "limit": "Answer whether we agree", "reach": "Change how we reach them"}[r.Kind]
		if c.Source == "access-texas" {
			what = "Give them the electronic record (Texas)"
		}
		if more != nil && c.More != "" {
			on = more.Until
		} else if done == "" && c.More != "" && today <= on {
			v.Know = append(v.Know, fmt.Sprintf("If it cannot be done by %s, tell them why in writing before then. That gives until %s at most, and only once.", c.On, c.More))
		}
		v.Due = append(v.Due, due(on, what, c.Source, done, today))
	}
	slices.SortStableFunc(v.Due, func(a, b Due) int { return cmp.Compare(a.On, b.On) })

	open := end == nil
	if open && r.last("who") == nil {
		v.Do = append(v.Do, "Check who is asking. It does not stop the clock, and may not be harder for them than it has to be.")
	}
	if open && r.AskedBy != "patient" && r.last("who") != nil {
		v.Know = append(v.Know, "Keep a copy of what shows that "+r.AskerName+" may ask for the patient.")
	}
	switch r.Kind {
	case "copy", "send":
		r.lookCopy(&v, open, today)
	case "correct":
		r.lookCorrect(&v, end)
	case "limit":
		r.lookLimit(&v, open)
	case "reach":
		if open {
			v.Know = append(v.Know, "A reasonable request has to be granted. Nobody may ask why.")
		}
	case "list":
		if open {
			v.Letter = append(v.Letter, "list")
		}
	}
	if open && slices.ContainsFunc(v.Due, func(d Due) bool { return d.State == "missed" && d.Kind == "must" }) {
		v.Do = append([]string{"The day is over. Answer now, and tell whoever is in charge of privacy."}, v.Do...)
	}
	if more != nil {
		v.Letter = append(v.Letter, "more_time")
	}
	if r.refusal() != nil {
		v.Letter = append(v.Letter, "refused")
	}
	if end != nil && end.Type == "granted" {
		v.Letter = append(v.Letter, "granted")
		if r.Kind == "list" {
			v.Letter = append(v.Letter, "list")
		}
	}
	if (r.Kind == "limit" || r.Kind == "reach") && end != nil && end.Type == "granted" {
		v.Force = r.last("ended") == nil
	}
	for _, d := range v.Due {
		if d.Open() && (v.Next == "" || d.On < v.Next) {
			v.Next = d.On
		}
	}
	return v
}

func (r *Request) lookCopy(v *View, open bool, today string) {
	changed := r.ReceivedOn >= law.NewAccess
	if open {
		if changed {
			v.Know = append(v.Know, "Looking at the record, and getting it through a portal or an app, is free. Otherwise only copying labor, supplies and postage may be charged.")
		} else {
			v.Know = append(v.Know, "Only copying labor, supplies, postage, and a summary they agreed to may be charged. Never searching for it.")
		}
		if r.Kind == "send" {
			switch {
			case !r.Written || !r.Signed:
				v.Do = append(v.Do, "Get it in writing and signed by the patient. Without that, it needs an authorization form.")
			case changed && !r.Electronic:
				v.Do = append(v.Do, "Get an authorization form. Since July 19, 2027, only an electronic copy from an electronic record can go to someone else on a plain request.")
			}
		}
	}
	if x := r.refusal(); x != nil {
		g, _ := law.Find(law.NoCopy, x.Ground)
		ask, rev := r.last("ask_review"), r.last("reviewed")
		switch {
		case ask != nil && rev == nil:
			v.Due = append(v.Due, due(law.Add(ask.On, soon), "Have another licensed professional look at the refusal", "ours", "", today))
			v.Do = append(v.Do, "Give it to a licensed professional who had no part in the refusal. The rule says promptly.")
		case ask != nil:
			v.Due = append(v.Due, due(law.Add(ask.On, soon), "Have another licensed professional look at the refusal", "ours", rev.On, today))
			v.Letter = append(v.Letter, "reviewed")
		case g.Review:
			v.Know = append(v.Know, "They may ask that another professional looks at it.")
		}
	}
}

func (r *Request) lookCorrect(v *View, end *Event) {
	if end == nil {
		return
	}
	if end.Type == "granted" && r.last("told") == nil {
		v.Do = append(v.Do, "Ask the patient who else needs the correction, and tell them and everyone who works with the old one, such as the payer.")
	}
	if r.refusal() == nil {
		return
	}
	switch d, b := r.last("disagrees"), r.last("answer_back"); {
	case d != nil:
		v.Force = true
		v.Know = append(v.Know, "Their disagreement goes out with this record from now on.")
		if b != nil && !b.Copy {
			v.Do = append(v.Do, "Give the patient a copy of what we answered to their disagreement.")
		}
	case r.last("attach") != nil:
		v.Force = true
		v.Know = append(v.Know, "Their request and our refusal go out with this record from now on.")
	default:
		v.Know = append(v.Know, "They may disagree in writing, or ask that the request and the refusal go out with the record.")
	}
}

func (r *Request) lookLimit(v *View, open bool) {
	if !open {
		return
	}
	if r.MustAgree() {
		v.Do = append(v.Do, "Agree to it. The care was paid in full by someone else, so the health plan may not be told.")
	} else {
		v.Know = append(v.Know, "We may say no. If we agree, we have to keep to it, except in an emergency.")
	}
}

// MustAgree says whether a limit has to be agreed to (45 CFR 164.522(a)(1)(vi)).
func (r *Request) MustAgree() bool {
	return r.Kind == "limit" && r.PaidAll && strings.TrimSpace(r.Plan) != ""
}

// Take adds an event, or says why it cannot be.
func (r *Request) Take(e Event, state, today string) error {
	t, ok := Types[e.Type]
	if !ok {
		return no("type", "There is no event called %q.", e.Type)
	}
	if t.Kinds != nil && !slices.Contains(t.Kinds, r.Kind) {
		return no("type", "%q does not go with this kind of request.", t.Text)
	}
	if _, err := law.Parse(e.On); err != nil {
		return no("on", "The day: %s.", err)
	}
	if e.On > today {
		return no("on", "%s is not here yet.", e.On)
	}
	if e.On < r.ReceivedOn {
		return no("on", "The request came on %s, so nothing can have happened before.", r.ReceivedOn)
	}
	if err := words("The name of who did it", e.By, true); err != nil {
		return err
	}
	if err := words("The text", e.Text, slices.Contains([]string{"who", "asked", "more_time", "refused", "disagrees", "answer_back", "ended", "note"}, e.Type)); err != nil {
		return err
	}
	end := r.answered()
	if end != nil && slices.Contains([]string{"granted", "refused", "withdrawn", "more_time", "fee"}, e.Type) {
		return no("answered", "This request was answered on %s.", end.On)
	}
	refused := r.refusal() != nil
	if end != nil && e.On < end.On && slices.Contains([]string{"ask_review", "reviewed", "disagrees", "attach", "answer_back", "told", "ended"}, e.Type) {
		return no("on", "That cannot have been before the answer of %s.", end.On)
	}
	switch e.Type {
	case "more_time":
		if r.last("more_time") != nil {
			return no("once", "More time can be taken only once.")
		}
		c := r.clocks(state)[0]
		if e.On > c.On {
			return no("too_late", "They had to be told by %s. After that, no more time can be taken.", c.On)
		}
		if _, err := law.Parse(e.Until); err != nil {
			return no("until", "The new day: %s.", err)
		}
		if e.Until <= e.On || e.Until > c.More {
			return no("until", "The new day has to be after %s and no later than %s.", e.On, c.More)
		}
	case "fee":
		if e.Cents < 0 || e.Cents > 100_000_00 {
			return no("cents", "cents has to be whole cents, such as 650.")
		}
	case "granted":
		if e.Part {
			if r.Kind != "copy" && r.Kind != "send" && r.Kind != "correct" {
				return no("part", "This kind of request cannot be answered in part.")
			}
			if err := words("Why the rest is refused", e.Text, true); err != nil {
				return err
			}
			if err := r.reason(e); err != nil {
				return err
			}
		}
		if r.Kind == "send" && (!r.Written || !r.Signed) {
			return no("signed", "It has to be in writing and signed by the patient before it goes to someone else.")
		}
		if r.last("who") == nil {
			return no("who", "Write down first how you checked who is asking.")
		}
	case "refused":
		if r.MustAgree() {
			return no("must_agree", "This one has to be agreed to: someone other than the plan paid it in full (45 CFR 164.522(a)(1)(vi)).")
		}
		if r.Kind != "limit" && r.Kind != "reach" {
			if err := r.reason(e); err != nil {
				return err
			}
		}
	case "ask_review":
		if g, _ := law.Find(law.NoCopy, ground(r)); !refused || !g.Review {
			return no("review", "Only a refusal for danger or serious harm can be looked at again.")
		}
	case "reviewed":
		if r.last("ask_review") == nil {
			return no("review", "Nobody asked for that yet.")
		}
		if err := words("The name of the other professional", e.Judge, true); err != nil {
			return err
		}
		if oneName(e.Judge, end.Judge) {
			return no("judge", "%s made the refusal. It has to be someone else.", end.Judge)
		}
	case "disagrees", "attach":
		if !refused {
			return no("not_refused", "The correction was not refused.")
		}
	case "answer_back":
		if r.last("disagrees") == nil {
			return no("no_disagreement", "They did not disagree in writing.")
		}
	case "told":
		if end == nil || end.Type != "granted" {
			return no("not_granted", "There is no correction to tell about.")
		}
		if err := words("Who was told", e.To, true); err != nil {
			return err
		}
	case "ended":
		if end == nil || end.Type != "granted" || r.last("ended") != nil {
			return no("not_in_force", "It is not in force.")
		}
		if r.MustAgree() && e.To != "patient" {
			return no("must_agree", "Only the patient can end this one. Say to: patient, and how they said so.")
		}
	}
	e.Seq = len(r.Events) + 1
	r.Events = append(r.Events, e)
	return nil
}

func ground(r *Request) string {
	if x := r.refusal(); x != nil {
		return x.Ground
	}
	return ""
}

// reason checks why something is refused against the reasons the rules allow.
func (r *Request) reason(e Event) error {
	grounds := law.NoCopy
	if r.Kind == "correct" {
		grounds = law.NoAmend
	}
	g, ok := law.Find(grounds, e.Ground)
	if !ok {
		return no("ground", "Choose one of the reasons the rule allows. There are no others.")
	}
	if g.Clinic {
		return words("The name of the licensed professional who decided it", e.Judge, true)
	}
	return nil
}

// Covers says whether a request is about a trip.
func (r *Request) Covers(p Patient, trip string) bool {
	return r.Patient.Same(p) && (len(r.TripIDs) == 0 || trip == "" || slices.Contains(r.TripIDs, trip))
}
