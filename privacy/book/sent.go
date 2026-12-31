package book

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"loadedmile/privacy/law"
)

// Trip is what this program knows about a trip: whose it is, and what decides how long
// its papers are kept.
type Trip struct {
	AgencyID string  `json:"agency_id"`
	TripID   string  `json:"trip_id"`
	Patient  Patient `json:"patient"`
	Service  string  `json:"service_date"`
	Medicare bool    `json:"medicare"`           // Medicare or a Medicare plan was billed
	Closed   bool    `json:"books_closed"`       // no more money is expected either way
	Money    string  `json:"last_money_on"`      // the last payment, refund or takeback. Empty with closed books: there was none
	Gone     string  `json:"destroyed_on"`       // set when its papers were destroyed
	Batch    string  `json:"batch_id,omitempty"` // the batch that did it
}

// Sent is one time a record went out.
type Sent struct {
	Seq      int64   `json:"seq"`
	AgencyID string  `json:"agency_id"`
	TripID   string  `json:"trip_id"`
	Patient  Patient `json:"patient"`
	On       string  `json:"on"`
	To       string  `json:"to"`
	Address  string  `json:"address"`
	What     string  `json:"what"`
	Why      string  `json:"why"`
	Basis    string  `json:"basis"`     // one of law.Bases
	By       string  `json:"by"`        // who wrote it down
	Source   string  `json:"source"`    // typed, or the part it came from
	SourceID string  `json:"source_id"` // so the same thing is never written down twice
}

// Check says whether a line can be taken.
func (s *Sent) Check(today string) error {
	if _, err := law.Parse(s.On); err != nil || s.On > today {
		return no("on", "The day it went out is missing, is not a day, or is not here yet.")
	}
	if _, ok := law.Find(law.Bases, s.Basis); !ok {
		return no("basis", "Say why it was allowed to go out. Choose one from the list.")
	}
	for _, x := range [][2]string{{"Who got it", s.To}, {"What went out", s.What}, {"Why it went out", s.Why}} {
		if err := words(x[0], x[1], true); err != nil {
			return err
		}
	}
	if s.TripID == "" && (strings.TrimSpace(s.Patient.Name) == "" || s.Patient.DOB == "") {
		return no("patient", "Say which trip, or which patient with a birth date.")
	}
	if s.Patient.DOB != "" {
		if _, err := law.Parse(s.Patient.DOB); err != nil {
			return no("dob", "The birth date: %s.", err)
		}
	}
	return words("The address", s.Address, false)
}

// Pause is an official's request to leave something off a patient's list for a time.
type Pause struct {
	PauseID  string  `json:"pause_id"`
	AgencyID string  `json:"agency_id"`
	Patient  Patient `json:"patient"`
	To       string  `json:"to"` // the office that got the record
	Official string  `json:"official"`
	Written  bool    `json:"written"`
	From     string  `json:"from"`
	Until    string  `json:"until"` // written: as they say. By word: 30 days at most
	By       string  `json:"by"`
}

// Check says whether a pause can be taken, and fills in its last day when it came by word.
func (p *Pause) Check(today string) error {
	if err := words("The office", p.To, true); err != nil {
		return err
	}
	if err := words("The official's name and title", p.Official, true); err != nil {
		return err
	}
	if _, err := law.Parse(p.From); err != nil || p.From > today {
		return no("from", "The day they asked is missing or is not here yet.")
	}
	if p.Patient.DOB == "" || strings.TrimSpace(p.Patient.Name) == "" {
		return no("patient", "Say which patient, with a birth date.")
	}
	if !p.Written {
		most := law.Add(p.From, 30)
		if p.Until == "" {
			p.Until = most
		}
		if p.Until > most {
			return no("until", "Asked by word only, it holds until %s at most. For longer, get it in writing.", most)
		}
	}
	if _, err := law.Parse(p.Until); err != nil || p.Until < p.From {
		return no("until", "Say until when, as their letter does.")
	}
	return nil
}

// oneOffice compares names of places: capitals, points and spaces do not count.
func oneOffice(a, b string) bool {
	plain := func(s string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
	}
	return plain(a) == plain(b)
}

// Line is one line of a patient's list.
type Line struct {
	On      string `json:"on"`
	To      string `json:"to"`
	Address string `json:"address"`
	What    string `json:"what"`
	Why     string `json:"why"`
	Times   int    `json:"times"` // more than one: the same thing to the same place for the same reason
	LastOn  string `json:"last_on,omitempty"`
}

// List is what a patient gets who asks where their record went.
type List struct {
	Patient Patient  `json:"patient"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Lines   []Line   `json:"lines"`
	Staff   []string `json:"for_staff"` // never on the patient's copy
	Free    bool     `json:"free"`
}

// MakeList makes the list for a request. all are the lines of this patient, pauses the
// ones that may touch them, before the days of earlier lists given to the same patient.
func MakeList(r *Request, all []Sent, pauses []Pause, before []string, today string) List {
	l := List{Patient: r.Patient, From: law.AddYears(r.ReceivedOn, -6), To: r.ReceivedOn, Lines: []Line{}, Staff: []string{}, Free: true}
	if r.Since > l.From {
		l.From = r.Since
	}
	year := law.AddYears(r.ReceivedOn, -1)
	for _, d := range before {
		if d > year && d <= r.ReceivedOn {
			l.Free = false
		}
	}
	slices.SortStableFunc(all, func(a, b Sent) int { return cmp.Or(cmp.Compare(a.On, b.On), cmp.Compare(a.Seq, b.Seq)) })
	at, left := map[[4]string]int{}, 0
	for _, s := range all {
		b, _ := law.Find(law.Bases, s.Basis)
		if !b.Shown || s.On < l.From || s.On > l.To {
			continue
		}
		if i := slices.IndexFunc(pauses, func(p Pause) bool {
			return p.Patient.Same(r.Patient) && oneOffice(p.To, s.To) && p.From <= today && today <= p.Until
		}); i >= 0 {
			left++
			continue
		}
		k := [4]string{s.To, s.Address, s.What, s.Why}
		if i, ok := at[k]; ok {
			l.Lines[i].Times++
			l.Lines[i].LastOn = s.On
			continue
		}
		at[k] = len(l.Lines)
		l.Lines = append(l.Lines, Line{s.On, s.To, s.Address, s.What, s.Why, 1, ""})
	}
	if left > 0 {
		l.Staff = append(l.Staff, fmt.Sprintf("%d left out because an official asked. Give them once that is over. Ask a lawyer what the patient may be told meanwhile.", left))
	}
	if !l.Free {
		l.Staff = append(l.Staff, "They had a list in the last 12 months. A fee for this one is allowed only if you tell them first and they still want it.")
	}
	return l
}

// Ask is the question another part has before it sends a record.
type Ask struct {
	AgencyID string  `json:"agency_id"`
	TripID   string  `json:"trip_id"`
	Patient  Patient `json:"patient"`
	To       string  `json:"to"`      // plan, patient, family, provider or other
	Name     string  `json:"name"`    // of the plan or the person
	Purpose  string  `json:"purpose"` // treatment, payment, operations or other
	Urgent   bool    `json:"emergency"`
}

// Answer says whether it may go, and what goes along.
type Answer struct {
	Go      string   `json:"go"` // yes, ask (a person decides) or no
	Why     []string `json:"why"`
	Address string   `json:"use_address"` // where this patient wants to be reached
	Along   []string `json:"send_along"`  // request_ids whose papers have to go with the record
}

// May answers it from the patient's own requests. Everything it does not know about is
// left to the person who sends.
func May(a Ask, mine []*Request, state, today string) Answer {
	out := Answer{Go: "yes", Why: []string{}, Along: []string{}}
	worse := func(g, why string) {
		if g == "no" || out.Go == "yes" {
			out.Go = g
		}
		out.Why = append(out.Why, why)
	}
	for _, r := range mine {
		if !r.Covers(a.Patient, a.TripID) {
			continue
		}
		v := r.Look(state, today)
		switch {
		case r.Kind == "limit" && v.Force && a.To == "plan" && r.Plan != "" && a.Name != "" && !oneOffice(a.Name, r.Plan):
			worse("ask", "The patient asked that "+r.Plan+" is not told ("+r.RequestID+"). Is "+a.Name+" the same plan, or does it pass things on to them?")
		case r.Kind == "limit" && v.Force && a.To == "plan" && r.Plan != "":
			if a.Purpose == "payment" || a.Purpose == "operations" {
				worse("no", "The patient asked that "+r.Plan+" is not told, and we agreed ("+r.RequestID+").")
			} else {
				worse("ask", "The patient asked that "+r.Plan+" is not told ("+r.RequestID+"). Is this required by law?")
			}
		case r.Kind == "limit" && v.Force && r.NotTold != "":
			if a.Urgent && a.To == "provider" {
				out.Why = append(out.Why, "An emergency: it may go. Ask them not to pass it on ("+r.RequestID+").")
			} else {
				worse("ask", "We agreed not to tell "+r.NotTold+" ("+r.RequestID+"). Is this them?")
			}
		case r.Kind == "limit" && v.State == "open" && a.To == "plan" && r.MustAgree():
			worse("ask", "The patient asked that "+r.Plan+" is not told, and nobody has answered yet ("+r.RequestID+").")
		case r.Kind == "reach" && v.Force && a.To == "patient":
			out.Address = r.Address
			out.Why = append(out.Why, "The patient wants to be reached there ("+r.RequestID+").")
		case r.Kind == "correct" && v.Force:
			out.Along = append(out.Along, r.RequestID)
			out.Why = append(out.Why, "The patient disagrees with this record. Their statement goes along ("+r.RequestID+").")
		}
	}
	return out
}

// Day gives today in a place.
func Day(now time.Time, zone *time.Location) string { return now.In(zone).Format("2006-01-02") }
