// Package letters writes what goes to patients, in plain words, with everything the
// rules ask to be in it. A person reads and sends each one. Nothing is sent from here.
package letters

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/privacy/book"
	"loadedmile/privacy/law"
)

// Letter is one letter, as paragraphs.
type Letter struct {
	Title string     `json:"title"`
	To    string     `json:"to"`
	Lines []string   `json:"lines"`
	Table [][]string `json:"table,omitempty"`
	Lacks []string   `json:"lacks"` // what a person has to fill in before it goes
}

func day(s string) string {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return s
	}
	return t.Format("January 2, 2006")
}

var things = map[string]string{"copy": "a copy of your health record", "send": "a copy of your health record sent to someone else", "correct": "a correction in your health record",
	"list": "a list of who received your health record", "limit": "a limit on who is told about your care", "reach": "to be reached another way"}

// complain is what every refusal has to say (45 CFR 164.524(d)(2)(iii), 164.526(d)(1)(iv)).
func complain(a book.Agency, l *Letter) string {
	c := strings.TrimSpace(a.Contact)
	if c == "" {
		l.Lacks = append(l.Lacks, "The name or title and the telephone number of the agency's privacy contact")
		c = "[privacy contact and telephone number]"
	}
	return "You can complain to us: " + c + ". You can also complain to the Secretary of Health and Human Services, Office for Civil Rights, at www.hhs.gov/ocr/complaints. Nobody may treat you worse because you complained."
}

// ForRequest writes one of: more_time, granted, refused, reviewed, list.
func ForRequest(which string, a book.Agency, r *book.Request, list book.List) (Letter, error) {
	who := r.Patient.Name
	if r.AskedBy != "patient" {
		who = r.AskerName
	}
	l := Letter{To: who, Lacks: []string{}, Lines: []string{"Dear " + who + ",", fmt.Sprintf("On %s we received your request for %s.", day(r.ReceivedOn), things[r.Kind])}}
	if r.AskedBy != "patient" {
		l.Lines[1] = fmt.Sprintf("On %s we received your request about the health record of %s: %s.", day(r.ReceivedOn), r.Patient.Name, strings.ToLower(book.Kinds[r.Kind]))
	}
	say := func(s ...string) { l.Lines = append(l.Lines, s...) }
	var end, more, rev *book.Event
	for i := range r.Events {
		switch e := &r.Events[i]; e.Type {
		case "granted", "refused":
			end = e
		case "more_time":
			more = e
		case "reviewed":
			rev = e
		}
	}
	none := book.Refusal{Code: "no_letter", Text: "There is nothing to write about yet."}
	switch which {
	case "more_time":
		if more == nil {
			return l, none
		}
		l.Title = "We need more time"
		say("We cannot finish it in the usual time. The reason: "+more.Text, "You will have our answer by "+day(more.Until)+".")
	case "granted":
		if end == nil || end.Type != "granted" {
			return l, none
		}
		l.Title = "Your request is done"
		switch r.Kind {
		case "copy":
			say("Your copy is enclosed, or on its way in the form you asked for.")
		case "send":
			say("We sent the copy to " + r.To + ", " + r.Address + ".")
		case "correct":
			say("We made the correction and marked the old entry.", "Tell us who else should have it, and that you agree. We will also tell those we know still work with the old entry.")
		case "list":
			say("The list is enclosed.")
		case "limit":
			who := cmp.Or(r.Plan, r.NotTold)
			say("We agree. We will not tell "+who+", except in an emergency or where a law requires it.", "It stays that way until you tell us otherwise.")
			if !r.MustAgree() {
				l.Lines[len(l.Lines)-1] = "If we ever have to end it, we will tell you first, and it will count only for care after that day."
			}
		case "reach":
			say("From now on we will reach you here: " + r.Address)
		}
		if end.Part {
			say("One part we could not give. A separate letter says why.")
		}
	case "refused":
		if end == nil || end.Type == "granted" && !end.Part {
			return l, none
		}
		l.Title = "We cannot do what you asked"
		if end.Part {
			l.Title = "One part of your request we cannot do"
		}
		var g law.Ground
		switch r.Kind {
		case "correct":
			g, _ = law.Find(law.NoAmend, end.Ground)
		case "copy", "send":
			g, _ = law.Find(law.NoCopy, end.Ground)
		}
		if g.Text != "" {
			say("The reason: " + g.Text)
		}
		say(end.Text)
		if g.Review {
			say("You have the right to have another licensed professional look at this, someone who had no part in the decision. Write to us or call us, and we will arrange it and tell you the result in writing.")
		}
		if r.Kind == "correct" {
			say("If you disagree, you may write to us and say why. We will keep your statement with the record and send it along whenever we send that part.",
				"If you do not write a statement, you may ask that your request and this letter go along whenever we send that part.")
		}
		if g.ID == "not_held" {
			say("If we know who has the record, we say so above.")
		}
		say(complain(a, &l))
	case "reviewed":
		if rev == nil {
			return l, none
		}
		l.Title = "Our decision was looked at again"
		say("Another licensed professional, "+rev.Judge+", who had no part in the first decision, looked at it. The result: "+cmp.Or(rev.Text, "[the result]"), complain(a, &l))
		if rev.Text == "" {
			l.Lacks = append(l.Lacks, "What the other professional decided")
		}
	case "list":
		if r.Kind != "list" {
			return l, none
		}
		l.Title = "Who received your health record"
		say(fmt.Sprintf("These are the times we gave out your record from %s to %s. As the rules allow, the list leaves out treatment, payment and running the business, what went to you or with your signed permission, and a few others.", day(list.From), day(list.To)))
		if len(list.Lines) == 0 {
			say("There were none.")
		} else {
			l.Table = [][]string{{"Day", "Who received it", "What", "Why"}}
			for _, x := range list.Lines {
				on := day(x.On)
				if x.Times > 1 {
					on = fmt.Sprintf("%s, and %d more times, the last on %s", on, x.Times-1, day(x.LastOn))
				}
				to := x.To
				if x.Address != "" {
					to += ", " + x.Address
				}
				l.Table = append(l.Table, []string{on, to, x.What, x.Why})
			}
		}
	default:
		return l, book.Refusal{Code: "no_letter", Text: "There is no letter called " + which + "."}
	}
	say("Sincerely,", a.Name)
	if a.Address == "" {
		l.Lacks = append(l.Lacks, "The agency's address")
	} else {
		say(a.Address)
	}
	return l, nil
}

// ForBreach writes to one person whose information was in it (45 CFR 164.404(c)).
func ForBreach(b *book.Breach, a book.Agency, p book.Person) Letter {
	to := p.Patient.Name
	l := Letter{Title: "Your health information was involved in a privacy breach", Lacks: []string{}}
	need := func(name, s string) string {
		if strings.TrimSpace(s) == "" {
			l.Lacks = append(l.Lacks, name)
			return "[" + strings.ToLower(name) + "]"
		}
		return s
	}
	if p.Patient.Died != "" {
		to = need("The next of kin", p.Kin)
		l.Lines = append(l.Lines, "Dear "+to+",", "We write to you about "+p.Patient.Name+". We are sorry for your loss.")
	} else {
		l.Lines = append(l.Lines, "Dear "+to+",")
	}
	l.To = to + "\n" + need("The address", p.Address)
	when := "We do not know the exact day it happened. We found it on " + day(b.FoundOn) + "."
	if b.HappenedOn != "" {
		when = "It happened on " + day(b.HappenedOn) + ", and we found it on " + day(b.FoundOn) + "."
	}
	what := slices.Clone(p.What)
	list := need("What information it was", strings.Join(what, ", "))
	l.Lines = append(l.Lines, "What happened: "+need("What happened", b.What)+" "+when, "What information it was: "+list+".",
		"What you can do: "+need("What they can do", b.Steps), "What we are doing: "+need("What we do", b.Doing), "Where you can ask: "+need("Where they can ask", b.Contact),
		"We are sorry that this happened.", "Sincerely,", a.Name)
	if a.Address != "" {
		l.Lines = append(l.Lines, a.Address)
	}
	return l
}
