// Package work says where each open point stands. It only counts: the store keeps, and gather reads.
package work

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/golive/gather"
)

// Refusal is an answer that a person can read.
type Refusal struct {
	Status     int
	Code, Text string
}

func (r Refusal) Error() string { return r.Text }

func no(code, f string, a ...any) error { return Refusal{400, code, fmt.Sprintf(f, a...)} }

// Event is one thing that somebody wrote down about a point. Nothing is ever changed: the last one counts.
type Event struct {
	Seq   int64     `json:"seq"`
	At    time.Time `json:"at"`
	By    string    `json:"by"`
	ID    string    `json:"id"`    // the point, or "role:lawyer" for whom we ask
	What  string    `json:"what"`  // see Words
	Print string    `json:"print"` // the words of the point as they were then
	Note
}

// Note is what a person fills in. Which fields count depends on What.
type Note struct {
	On      string `json:"on,omitempty"`       // the day it happened
	Name    string `json:"name,omitempty"`     // who was asked, or who answered
	Text    string `json:"text,omitempty"`     // the answer, the reason, or what was changed
	Proof   string `json:"proof,omitempty"`    // where the answer lies: a letter, a mail, a page of a manual
	Right   *bool  `json:"right,omitempty"`    // the program already does it so
	AgainOn string `json:"again_on,omitempty"` // when to ask again
	Who     string `json:"who,omitempty"`      // the role that can answer
	Must    *bool  `json:"must,omitempty"`     // before the first real patient
	Reach   string `json:"reach,omitempty"`    // telephone or mail of the person
	Until   string `json:"until,omitempty"`    // for a point of our own: what is done until somebody knows
}

// Words are the things that can be written down about a point, and what each needs.
var Words = map[string]string{
	"asked":    "Somebody was asked.",
	"settled":  "There is an answer.",
	"fixed":    "The program was changed, or the missing thing was built.",
	"accepted": "It stays as it is, and we know it.",
	"moved":    "Somebody else can answer it, or it can wait.",
	"kept":     "The words changed, and the answer still holds.",
	"opened":   "It is open again.",
	"noted":    "A remark.",
}

func date(s, name, today string, later bool) error {
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return no("date", "%s has to be a day, such as 2027-01-15.", name)
	}
	if !later && s > today {
		return no("date", "%s has not come yet.", name)
	}
	if later && s < today {
		return no("date", "%s is over.", name)
	}
	return nil
}

// Check says whether a note can be kept, and takes out what does not belong to it.
func (n *Note) Check(what, today string) error {
	for _, p := range []*string{&n.On, &n.Name, &n.Text, &n.Proof, &n.AgainOn, &n.Who, &n.Reach, &n.Until} {
		if *p = strings.TrimSpace(*p); len(*p) > 4000 {
			return no("too_long", "Keep each answer below 4,000 letters.")
		}
	}
	in, out := *n, Note{}
	switch what {
	case "asked":
		out = Note{On: cmp.Or(in.On, today), Name: in.Name, Text: in.Text, AgainOn: in.AgainOn}
		if out.Name == "" {
			return no("name", "Write down who was asked.")
		}
		if out.AgainOn != "" {
			if err := date(out.AgainOn, "The day to ask again", today, true); err != nil {
				return err
			}
		}
		if err := date(out.On, "The day", today, false); err != nil {
			return err
		}
	case "settled":
		out = Note{On: cmp.Or(in.On, today), Name: in.Name, Text: in.Text, Proof: in.Proof, Right: in.Right}
		switch {
		case out.Name == "":
			return no("name", "Write down who answered.")
		case out.Text == "":
			return no("text", "Write down the answer.")
		case out.Proof == "":
			return no("proof", "Write down where the answer can be read again, such as a letter, a mail or a page of a manual.")
		case out.Right == nil:
			return no("right", "Say whether the program already does it this way.")
		}
		if err := date(out.On, "The day", today, false); err != nil {
			return err
		}
	case "fixed":
		out = Note{On: cmp.Or(in.On, today), Text: in.Text}
		if out.Text == "" {
			return no("text", "Write down what was changed.")
		}
		if err := date(out.On, "The day", today, false); err != nil {
			return err
		}
	case "accepted", "opened", "noted":
		out = Note{Text: in.Text}
		if out.Text == "" {
			return no("text", "%s", map[string]string{"accepted": "Write down why it can stay.", "opened": "Write down why it is open again.", "noted": "The remark is empty."}[what])
		}
	case "moved":
		out = Note{Who: in.Who, Must: in.Must, Text: in.Text}
		if gather.RoleOf(out.Who) == nil {
			return no("who", "There is no %q on the list of people.", out.Who)
		}
		if out.Must == nil {
			return no("must", "Say whether it has to be settled before the first real patient.")
		}
	case "kept":
	default:
		return Refusal{404, "not_found", fmt.Sprintf("Nobody can write down %q here.", what)}
	}
	*n = out
	return nil
}

// Item is a point with everything that people wrote about it.
type Item struct {
	gather.Point
	State   string `json:"state"`   // open, asked, change, changed, settled, accepted, know, gone
	Open    bool   `json:"open"`    // somebody still has to do something
	Last    int64  `json:"last"`    // send it back with a change, so that nobody writes over somebody else
	Own     bool   `json:"own"`     // written by us, and not by a part
	Moved   bool   `json:"moved"`   // a person said who can answer it
	Asked   *Event `json:"asked"`   // the last time somebody was asked, since it is open
	Answer  *Event `json:"answer"`  // the last answer
	Fixed   *Event `json:"fixed"`   // what was changed after it
	Late    bool   `json:"late"`    // it is time to ask again
	Remarks int    `json:"remarks"` // how many
}

// Seen is a point as the store remembers it.
type Seen struct {
	gather.Point
	Gone bool
	Own  bool
}

// Count is how far one person or one part is.
type Count struct {
	Must     int `json:"must"`      // have to be settled before the first real patient
	MustOpen int `json:"must_open"` // of these, still open
	Later    int `json:"later"`     // can wait, and are open
	Asked    int `json:"asked"`     // of the open ones, somebody was asked
	Settled  int `json:"settled"`
	Accepted int `json:"accepted"`
	Late     int `json:"late"` // time to ask again
	Know     int `json:"know"`
}

// View is the whole list.
type View struct {
	Today string           `json:"today"`
	Ready bool             `json:"ready"` // nothing is open that has to be settled first
	All   Count            `json:"all"`
	Roles map[string]Count `json:"roles"`
	Parts map[string]Count `json:"parts"`
	Items []Item           `json:"items"`
	Reach map[string]Event `json:"reach"` // whom we ask, by role
}

// Look puts the points and the events together. events come in their order.
func Look(seen []Seen, events []Event, today string) View {
	v := View{Today: today, Roles: map[string]Count{}, Parts: map[string]Count{}, Items: []Item{}, Reach: map[string]Event{}}
	by := map[string][]Event{}
	for _, e := range events {
		if role, ok := strings.CutPrefix(e.ID, "role:"); ok {
			v.Reach[role] = e
			continue
		}
		by[e.ID] = append(by[e.ID], e)
	}
	for _, s := range seen {
		it := stand(s, by[s.ID], today)
		v.Items = append(v.Items, it)
		if it.State == "gone" {
			continue
		}
		v.All = v.All.plus(it)
		v.Roles[it.Who] = v.Roles[it.Who].plus(it)
		v.Parts[it.Part] = v.Parts[it.Part].plus(it)
	}
	v.Ready = v.All.MustOpen == 0 && len(seen) > 0
	return v
}

func (c Count) plus(it Item) Count {
	if it.State == "know" {
		c.Know++
		return c
	}
	if it.Must {
		c.Must++
	}
	switch {
	case it.State == "settled":
		c.Settled++
	case it.State == "accepted":
		c.Accepted++
	case it.Must:
		c.MustOpen++
	default:
		c.Later++
	}
	if it.Open && it.Asked != nil {
		c.Asked++
	}
	if it.Late {
		c.Late++
	}
	return c
}

func stand(s Seen, events []Event, today string) Item {
	it := Item{Point: s.Point, Own: s.Own}
	end := "" // how it ended, if it did
	print := ""
	for i := range events {
		e := &events[i]
		it.Last = e.Seq
		switch e.What {
		case "asked":
			it.Asked = e
			end = "" // asking anew opens it
		case "settled":
			it.Answer, it.Fixed, print, end = e, nil, e.Print, "settled"
			if !*e.Right {
				end = "change"
			}
		case "fixed":
			it.Fixed, print, end = e, e.Print, "settled"
		case "accepted":
			it.Answer, it.Fixed, print, end = e, nil, e.Print, "accepted"
		case "kept":
			print = e.Print
		case "opened":
			end, it.Asked = "", nil
		case "moved":
			it.Who, it.Must, it.Moved = e.Who, *e.Must, true
		case "noted":
			it.Remarks++
		}
	}
	switch {
	case s.Gone:
		it.State = "gone"
	case end != "" && end != "change" && print != s.Print:
		it.State, it.Open = "changed", true
	case end == "change":
		it.State, it.Open = "change", true
	case end != "":
		it.State = end
	case it.Who == "know":
		it.State = "know"
	case it.Asked != nil:
		it.State, it.Open = "asked", true
		it.Late = it.Asked.AgainOn != "" && it.Asked.AgainOn <= today
	default:
		it.State, it.Open = "open", true
	}
	return it
}

// May says whether this can be written about a point as it stands now.
func (it Item) May(what string) error {
	bad := func(t string) error { return Refusal{409, "not_now", t} }
	switch {
	case it.State == "gone" && what != "noted":
		return bad("The part does not say this any more, so there is nothing left to do.")
	case what == "kept" && it.State != "changed":
		return bad("Its words did not change.")
	case what == "opened" && it.State != "settled" && it.State != "accepted" && it.State != "change":
		return bad("It is open already.")
	}
	return nil
}

// Next is what a program of our own may ask: how far we are.
type Next struct {
	Today string           `json:"today"`
	Ready bool             `json:"ready"`
	All   Count            `json:"all"`
	Roles map[string]Count `json:"roles"`
	To    []Do             `json:"to_do"`
}

// Do is one thing for today.
type Do struct {
	Text string `json:"text"`
	Role string `json:"role"`
	Day  string `json:"day"`
	Late bool   `json:"late"`
}

// Todo says what to do today: whom to ask, whom to ask again, what to change.
func (v View) Todo() Next {
	n := Next{Today: v.Today, Ready: v.Ready, All: v.All, Roles: v.Roles, To: []Do{}}
	for _, r := range gather.Roles {
		c, name := v.Roles[r.ID], r.Name
		if r.ID == "know" {
			continue
		}
		change, changed, fresh := 0, 0, 0
		var again string
		for _, it := range v.Items {
			if it.Who != r.ID || !it.Open {
				continue
			}
			switch {
			case it.State == "change":
				change++
			case it.State == "changed":
				changed++
			case it.State == "open" && it.Must:
				fresh++
			case it.Late && (again == "" || it.Asked.AgainOn < again):
				again = it.Asked.AgainOn
			}
		}
		if c.Late > 0 {
			n.To = append(n.To, Do{fmt.Sprintf("Ask again: %s, about %s.", name, count(c.Late, "question")), r.ID, again, again < v.Today})
		}
		if change > 0 {
			n.To = append(n.To, Do{fmt.Sprintf("Change the program: %s from %s.", count(change, "answer"), name), r.ID, "", false})
		}
		if changed > 0 {
			n.To = append(n.To, Do{fmt.Sprintf("Read again: %s of %s.", count(changed, "answer"), name) + " The program describes itself in other words now.", r.ID, "", false})
		}
		if fresh > 0 && r.ID != "build" && r.ID != "owner" {
			n.To = append(n.To, Do{fmt.Sprintf("Ask: %s, %s.", name, count(fresh, "question")), r.ID, "", false})
		} else if fresh > 0 {
			n.To = append(n.To, Do{fmt.Sprintf("%s: %s.", name, count(fresh, "point")), r.ID, "", false})
		}
	}
	slices.SortStableFunc(n.To, func(a, b Do) int { return cmp.Compare(cmp.Or(a.Day, "9999"), cmp.Or(b.Day, "9999")) })
	return n
}

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}
