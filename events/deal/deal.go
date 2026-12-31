// Package deal holds what an agency and the host of an event agree on, and what it costs. Everything a person does is an
// act. Acts are only added, and the state of an event is what comes out when they are read in order.
// It reads no clock, no file and no database.
package deal

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Price is one entry of the agency's price list.
type Price struct {
	PriceID   string `json:"price_id"`
	Name      string `json:"name"`
	Per       string `json:"per"` // hour, day or once
	Cents     int64  `json:"cents"`
	Nonprofit *int64 `json:"nonprofit_cents,omitempty"`
	Least     int    `json:"least_minutes,omitempty"` // hour: so many minutes are always charged
	Ambulance bool   `json:"ambulance"`               // needs a vehicle and a crew
}

// Terms are the conditions of the agency.
type Terms struct {
	Step       int      `json:"step_minutes"`       // time is charged in such steps, begun ones too
	FreeCancel int      `json:"free_cancel_hours"`  // until so many hours before the start
	Cancel     string   `json:"late_cancel_charge"` // none, least or all
	PayDays    int      `json:"pay_within_days"`
	Deposit    int      `json:"deposit_percent"`
	Notice     int      `json:"notice_days"` // a signed agreement should be here so many days before
	Valid      int      `json:"quote_valid_days"`
	Words      []string `json:"words"`
}

type Host struct {
	Name      string `json:"name"`
	Contact   string `json:"contact"`
	Phone     string `json:"phone"`
	Email     string `json:"email"`
	Address   string `json:"address"`
	Nonprofit bool   `json:"nonprofit"`
}

// Post is something that stands by, so many times, from one moment to another.
type Post struct {
	PostID  string    `json:"post_id"`
	PriceID string    `json:"price_id"`
	Count   int       `json:"count"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

// Facts are what the host asks for.
type Facts struct {
	Name   string `json:"name"`
	Where  string `json:"where"`
	Guide  string `json:"guide"` // whose rule about the number of ambulances holds there. "" when there is none
	People int    `json:"people"`
	Host   Host   `json:"host"`
	Posts  []Post `json:"posts"`
	Notes  string `json:"notes"`
}

// Line is one row of a quote or an invoice.
type Line struct {
	Text    string `json:"text"`
	Minutes int    `json:"minutes,omitempty"`
	Each    int64  `json:"each_cents"`
	Cents   int64  `json:"cents"`
}

// Paper is a quote, an invoice or a credit, as it was made. It never changes.
type Paper struct {
	Number  string  `json:"number"`
	Kind    string  `json:"kind"` // quote, invoice or credit
	Of      string  `json:"of,omitempty"`
	Version int     `json:"version"` // of the facts
	On      string  `json:"on"`
	Until   string  `json:"until"` // quote: valid until. invoice: to be paid by
	Lines   []Line  `json:"lines"`
	Cents   int64   `json:"cents"`
	Deposit int64   `json:"deposit_cents,omitempty"`
	Prices  []Price `json:"prices,omitempty"` // a quote freezes them, so a new price list changes no agreement
	Terms   *Terms  `json:"terms,omitempty"`
	Note    string  `json:"note,omitempty"`
}

type Agreed struct {
	Quote string `json:"quote"`
	Who   string `json:"who"` // the person who signed for the host, as a person read it on the paper
	On    string `json:"on"`
	Proof string `json:"proof"` // where the signed paper is
}

// Hold is the ambulance and crew that dispatch keeps free for a post.
type Hold struct {
	ShiftID string    `json:"shift_id"`
	Vehicle string    `json:"vehicle"`
	Crew    string    `json:"crew"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

// Worked is what really happened.
type Worked struct {
	Arrived  time.Time `json:"arrived"`
	Released time.Time `json:"released"`
	Away     []Away    `json:"away"`
	Note     string    `json:"note"`
}

// Away is a time when it had to leave, as for an emergency. The host does not pay for it.
type Away struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	Why  string    `json:"why"`
}

type Payment struct {
	Cents int64  `json:"cents"` // below zero: given back
	On    string `json:"on"`
	How   string `json:"how"`
}

type Cancelled struct {
	By  string    `json:"by"` // host or agency
	At  time.Time `json:"at"`
	Why string    `json:"why"`
}

// Act is one thing a person did.
type Act struct {
	Kind      string     `json:"kind"`
	Facts     *Facts     `json:"facts,omitempty"`
	Paper     *Paper     `json:"paper,omitempty"`
	Agreed    *Agreed    `json:"agreed,omitempty"`
	Unit      string     `json:"unit,omitempty"` // post and number, such as A/2
	Hold      *Hold      `json:"hold,omitempty"`
	Worked    *Worked    `json:"worked,omitempty"`
	Payment   *Payment   `json:"payment,omitempty"`
	Cancelled *Cancelled `json:"cancelled,omitempty"`
	Why       string     `json:"why,omitempty"`
}

// State is an event as it stands.
type State struct {
	Facts     Facts             `json:"facts"`
	Version   int               `json:"version"`
	Papers    []Paper           `json:"papers"`
	Agreed    *Agreed           `json:"agreed"`
	Signed    *Facts            `json:"signed,omitempty"` // what was asked for when it was agreed. A later change is not agreed yet
	Holds     map[string]Hold   `json:"holds"`
	Worked    map[string]Worked `json:"worked"`
	Payments  []Payment         `json:"payments"`
	Cancelled *Cancelled        `json:"cancelled"`
	Declined  string            `json:"declined"`
}

// No is why an act cannot be taken.
type No struct{ Code, Text string }

func (n *No) Error() string { return n.Text }

func no(code, format string, a ...any) error { return &No{code, fmt.Sprintf(format, a...)} }

// Units names everything that stands by: A/1, A/2, B/1.
func (f *Facts) Units() (out []string) {
	for _, p := range f.Posts {
		for i := range p.Count {
			out = append(out, fmt.Sprintf("%s/%d", p.PostID, i+1))
		}
	}
	return
}

func (f *Facts) Post(unit string) *Post {
	id, _, _ := strings.Cut(unit, "/")
	for i := range f.Posts {
		if f.Posts[i].PostID == id {
			return &f.Posts[i]
		}
	}
	return nil
}

// Start is the moment the first one begins.
func (f *Facts) Start() (t time.Time) {
	for _, p := range f.Posts {
		if t.IsZero() || p.Start.Before(t) {
			t = p.Start
		}
	}
	return
}

func (f *Facts) End() (t time.Time) {
	for _, p := range f.Posts {
		if p.End.After(t) {
			t = p.End
		}
	}
	return
}

// PriceOf finds an entry of a price list.
func PriceOf(list []Price, id string) *Price {
	for i := range list {
		if list[i].PriceID == id {
			return &list[i]
		}
	}
	return nil
}

// Check refuses a request that cannot be priced.
func (f *Facts) Check(prices []Price) error {
	for _, s := range []*string{&f.Name, &f.Where, &f.Host.Name, &f.Host.Contact, &f.Host.Phone, &f.Host.Email, &f.Host.Address, &f.Notes} {
		*s = strings.TrimSpace(*s)
	}
	switch {
	case f.Name == "" || f.Where == "" || f.Host.Name == "" || f.Host.Address == "":
		return no("missing", "Needed: the name of the event, where it is, who holds it, and the address for the invoice.")
	case f.Host.Phone == "" && f.Host.Email == "":
		return no("missing", "Give a telephone number or a mail address of the host.")
	case f.People < 0 || f.People > 10_000_000:
		return no("bad_value", "The number of people cannot be right.")
	case len(f.Posts) == 0 || len(f.Posts) > 100:
		return no("missing", "Say what should stand by, and when. At most 100 rows.")
	}
	seen := map[string]bool{}
	for i := range f.Posts {
		p := &f.Posts[i]
		if p.PostID == "" || seen[p.PostID] || strings.ContainsAny(p.PostID, "/ ") || len(p.PostID) > 10 {
			return no("bad_value", "Each row needs its own short name, such as A.")
		}
		seen[p.PostID] = true
		if PriceOf(prices, p.PriceID) == nil {
			return no("bad_value", "The price list has no %q.", p.PriceID)
		}
		if p.Count < 1 || p.Count > 50 {
			return no("bad_value", "Row %s: the number is 1 to 50.", p.PostID)
		}
		if d := p.End.Sub(p.Start); p.Start.IsZero() || d <= 0 || d > 24*time.Hour {
			return no("bad_time", "Row %s: the end must be after the start, and at most 24 hours later. Use a row for each day.", p.PostID)
		}
		p.Start, p.End = p.Start.UTC().Truncate(time.Minute), p.End.UTC().Truncate(time.Minute)
	}
	return nil
}

// up rounds minutes up to full steps.
func up(minutes, step int) int {
	if step < 1 {
		step = 1
	}
	return (minutes + step - 1) / step * step
}

func (p *Price) each(nonprofit bool) int64 {
	if nonprofit && p.Nonprofit != nil {
		return *p.Nonprofit
	}
	return p.Cents
}

// charge is one unit's row. away is the time it had to leave.
func (p *Price) charge(name string, span, away time.Duration, step int, nonprofit bool) Line {
	l := Line{Text: name, Each: p.each(nonprofit)}
	if p.Per != "hour" {
		l.Cents = l.Each
		return l
	}
	full := func(d time.Duration) int { return int((d + time.Minute - 1) / time.Minute) }
	l.Minutes = max(up(max(full(span), p.Least)-int(away/time.Minute), step), 0)
	l.Cents = (int64(l.Minutes)*l.Each + 30) / 60
	return l
}

func total(lines []Line) (n int64) {
	for _, l := range lines {
		n += l.Cents
	}
	return
}

// Quote prices what is planned.
func Quote(f *Facts, version int, prices []Price, t Terms, number, on, until string) *Paper {
	p := &Paper{Number: number, Kind: "quote", Version: version, On: on, Until: until, Prices: prices, Terms: &t, Lines: []Line{}}
	for _, u := range f.Units() {
		x := f.Post(u)
		k := PriceOf(prices, x.PriceID)
		p.Lines = append(p.Lines, k.charge(u+" "+k.Name, x.End.Sub(x.Start), 0, t.Step, f.Host.Nonprofit))
	}
	p.Cents = total(p.Lines)
	p.Deposit = (p.Cents*int64(t.Deposit) + 99) / 100
	return p
}

// Quoted is the quote that was agreed, with its prices and terms.
func (s *State) Quoted() *Paper {
	if s.Agreed == nil {
		return nil
	}
	return s.paper(s.Agreed.Quote)
}

func (s *State) paper(number string) *Paper {
	for i := range s.Papers {
		if s.Papers[i].Number == number {
			return &s.Papers[i]
		}
	}
	return nil
}

// Offer is the newest quote, if it is about the facts as they are now.
func (s *State) Offer() *Paper {
	for i := len(s.Papers) - 1; i >= 0; i-- {
		if p := &s.Papers[i]; p.Kind == "quote" {
			if p.Version == s.Version {
				return p
			}
			return nil
		}
	}
	return nil
}

// Firm says whether what is agreed is what is asked for now.
func (s *State) Firm() bool { q := s.Quoted(); return q != nil && q.Version == s.Version }

// Billed is the invoice that stands, if there is one that was not credited.
func (s *State) Billed() *Paper {
	var out *Paper
	for i := range s.Papers {
		switch p := &s.Papers[i]; p.Kind {
		case "invoice":
			out = p
		case "credit":
			out = nil
		}
	}
	return out
}

// Owed is what the host still has to pay. Below zero: the agency has to give money back.
func (s *State) Owed() (n int64) {
	if b := s.Billed(); b != nil {
		n = b.Cents
	}
	return n - s.Paid()
}

func (s *State) Paid() (n int64) {
	for _, p := range s.Payments {
		n += p.Cents
	}
	return
}

// Missing are the units whose hours nobody wrote down yet.
func (s *State) Missing() (out []string) {
	for _, u := range s.Facts.Units() {
		if _, ok := s.Worked[u]; !ok {
			out = append(out, u)
		}
	}
	return
}

// Invoice works out what the host has to pay, by the prices and terms of the agreement.
func (s *State) Invoice(number, on, until, note string) (*Paper, error) {
	q := s.Quoted()
	switch {
	case s.Billed() != nil:
		return nil, no("already_there", "Invoice %s stands. Credit it first if it is wrong.", s.Billed().Number)
	case q == nil:
		return nil, no("not_agreed", "Nothing was agreed, so nothing can be charged.")
	case s.Cancelled == nil && !s.Firm():
		return nil, no("not_agreed", "The request changed after it was agreed. Quote it again and have it agreed.")
	}
	p := &Paper{Number: number, Kind: "invoice", Version: q.Version, On: on, Until: until, Lines: []Line{}, Note: note}
	if c := s.Cancelled; c != nil {
		if c.By == "host" && q.Terms.Cancel != "none" {
			signed := &s.Facts
			if s.Signed != nil {
				signed = s.Signed
			}
			for _, u := range signed.Units() {
				x := signed.Post(u)
				k := PriceOf(q.Prices, x.PriceID)
				if k == nil || !x.Start.Before(c.At.Add(time.Duration(q.Terms.FreeCancel)*time.Hour)) {
					continue // early enough
				}
				span := x.End.Sub(x.Start)
				if q.Terms.Cancel == "least" {
					if k.Per != "hour" { // nothing is used up
						continue
					}
					span = 0
				}
				l := k.charge(u+" "+k.Name+", cancelled too late", span, 0, q.Terms.Step, signed.Host.Nonprofit)
				if l.Cents > 0 {
					p.Lines = append(p.Lines, l)
				}
			}
		}
	} else {
		if m := s.Missing(); len(m) > 0 {
			return nil, no("hours_missing", "Nobody wrote down the hours of %s.", strings.Join(m, ", "))
		}
		for _, u := range s.Facts.Units() {
			x, w := s.Facts.Post(u), s.Worked[u]
			k := PriceOf(q.Prices, x.PriceID)
			away := time.Duration(0)
			for _, a := range w.Away {
				away += a.To.Sub(a.From)
			}
			p.Lines = append(p.Lines, k.charge(u+" "+k.Name, w.Released.Sub(w.Arrived), away, q.Terms.Step, s.Facts.Host.Nonprofit))
		}
	}
	if p.Cents = total(p.Lines); p.Cents == 0 {
		return nil, no("nothing_to_charge", "By the agreement there is nothing to pay.")
	}
	return p, nil
}

func (w *Worked) check(x *Post) error {
	w.Note = strings.TrimSpace(w.Note)
	if d := w.Released.Sub(w.Arrived); w.Arrived.IsZero() || d < 0 || d > 48*time.Hour {
		return no("bad_time", "The release must be after the arrival.")
	}
	if (w.Arrived.Sub(x.Start).Abs() > 6*time.Hour || w.Released.Sub(x.End).Abs() > 6*time.Hour) && w.Note == "" {
		return no("why", "That is more than six hours from the plan. Say why.")
	}
	slices.SortFunc(w.Away, func(a, b Away) int { return a.From.Compare(b.From) })
	last := w.Arrived
	for _, a := range w.Away {
		if a.From.Before(last) || a.To.Before(a.From) || a.To.After(w.Released) || strings.TrimSpace(a.Why) == "" {
			return no("bad_time", "A time away lies outside the hours, runs into another one or has no reason.")
		}
		last = a.To
	}
	return nil
}

func day(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

// Do takes one act, or says why not. The state that was given stays as it was.
func (s State) Do(a Act) (State, error) {
	s.Papers, s.Payments = append([]Paper{}, s.Papers...), append([]Payment{}, s.Payments...) // never null for those who read it
	holds, worked := map[string]Hold{}, map[string]Worked{}
	for k, v := range s.Holds {
		holds[k] = v
	}
	for k, v := range s.Worked {
		worked[k] = v
	}
	s.Holds, s.Worked = holds, worked
	over := s.Cancelled != nil || s.Declined != ""
	if s.Version == 0 && a.Kind != "ask" {
		return s, no("not_found", "There is no such event.")
	}
	if a.Unit != "" && !slices.Contains(s.Facts.Units(), a.Unit) {
		return s, no("not_found", "This event has no %s.", a.Unit)
	}
	switch a.Kind {
	case "ask", "change":
		if a.Kind == "ask" && s.Version > 0 {
			return s, no("already_there", "This event is there already.")
		}
		if over || s.Billed() != nil {
			return s, no("too_late", "This event is cancelled, declined or billed already.")
		}
		s.Facts, s.Version = *a.Facts, s.Version+1
		for _, u := range keys(s.Holds) { // what is no longer asked for is no longer there
			if !slices.Contains(s.Facts.Units(), u) {
				return s, no("held", "%s has an ambulance in dispatch. Give it back there first.", u)
			}
		}
		for _, u := range keys(s.Worked) {
			if !slices.Contains(s.Facts.Units(), u) {
				delete(s.Worked, u)
			}
		}
	case "quote":
		if over || s.Billed() != nil {
			return s, no("too_late", "This event is cancelled, declined or billed already.")
		}
		s.Papers = append(s.Papers, *a.Paper)
	case "agree":
		q := s.Offer()
		switch {
		case over || s.Billed() != nil:
			return s, no("too_late", "This event is cancelled, declined or billed already.")
		case q == nil || a.Agreed.Quote != q.Number:
			return s, no("not_quoted", "There is no such quote about what is asked for now.")
		case strings.TrimSpace(a.Agreed.Who) == "" || strings.TrimSpace(a.Agreed.Proof) == "" || !day(a.Agreed.On):
			return s, no("missing", "Write down who signed, on which day, and where the signed paper is.")
		case a.Agreed.On < q.On:
			return s, no("bad_date", "It cannot be signed before the quote was made.")
		case a.Agreed.On > q.Until && strings.TrimSpace(a.Why) == "":
			return s, no("why", "The quote was good until %s. Say why it still holds.", q.Until)
		}
		facts := s.Facts
		s.Agreed, s.Signed = a.Agreed, &facts
	case "decline":
		if over || s.Agreed != nil {
			return s, no("too_late", "What was agreed can only be cancelled.")
		}
		if s.Declined = strings.TrimSpace(a.Why); s.Declined == "" {
			return s, no("missing", "Say why nothing comes of it.")
		}
	case "hold":
		if over {
			return s, no("too_late", "This event is cancelled or declined.")
		}
		if h, ok := s.Holds[a.Unit]; ok {
			return s, no("already_there", "%s has %s already.", a.Unit, h.Vehicle)
		}
		s.Holds[a.Unit] = *a.Hold
	case "let_go":
		if _, ok := s.Holds[a.Unit]; !ok {
			return s, no("not_found", "%s has no ambulance.", a.Unit)
		}
		delete(s.Holds, a.Unit)
	case "worked":
		if over || s.Billed() != nil {
			return s, no("too_late", "This event is cancelled, declined or billed already. Credit the invoice first.")
		}
		w := *a.Worked
		if err := w.check(s.Facts.Post(a.Unit)); err != nil {
			return s, err
		}
		s.Worked[a.Unit] = w
	case "cancel":
		c := a.Cancelled
		switch {
		case over || s.Billed() != nil:
			return s, no("too_late", "This event is cancelled, declined or billed already.")
		case c.By != "host" && c.By != "agency" || strings.TrimSpace(c.Why) == "" || c.At.IsZero():
			return s, no("missing", "Say who cancelled (host or agency), when they said so, and why.")
		case len(s.Worked) > 0:
			return s, no("too_late", "Hours were worked already. Write down when it ended instead.")
		}
		s.Cancelled = c
	case "invoice":
		if s.Billed() != nil {
			return s, no("already_there", "Invoice %s stands.", s.Billed().Number)
		}
		s.Papers = append(s.Papers, *a.Paper)
	case "credit":
		b := s.Billed()
		if b == nil || a.Paper.Of != b.Number {
			return s, no("not_found", "There is no such invoice to credit.")
		}
		s.Papers = append(s.Papers, *a.Paper)
	case "pay":
		p := a.Payment
		switch {
		case p.Cents == 0 || !day(p.On) || strings.TrimSpace(p.How) == "":
			return s, no("missing", "Give the amount, the day, and how it was paid, such as the number of the check.")
		case p.Cents < 0 && -p.Cents > s.Paid():
			return s, no("bad_value", "More would be given back than was ever paid.")
		}
		s.Payments = append(s.Payments, *p)
	default:
		return s, no("bad_kind", "There is no act %q.", a.Kind)
	}
	return s, nil
}

func keys[V any](m map[string]V) (out []string) {
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return
}

// Guide is a place's rule about how many ambulances a crowd needs.
type Guide struct {
	Place  string `json:"place"`
	Each   int    `json:"one_for_each"` // so many people
	From   int    `json:"from_people"`  // below this the rule asks for none
	Source string `json:"source"`
}

func (g *Guide) Needs(people int) int {
	if people < g.From || people < 1 || g.Each < 1 {
		return 0
	}
	return (people + g.Each - 1) / g.Each
}

// Least is the smallest number of ambulances that stand by at any moment of the event. It goes on while anybody works there by
// the hour: a tent that is put up the day before does not count.
func (f *Facts) Least(prices []Price) int {
	var cuts []time.Time
	for _, p := range f.Posts {
		cuts = append(cuts, p.Start)
	}
	at := func(t time.Time) (n int) {
		for _, p := range f.Posts {
			if k := PriceOf(prices, p.PriceID); k != nil && k.Ambulance && !t.Before(p.Start) && t.Before(p.End) {
				n += p.Count
			}
		}
		return
	}
	for _, p := range f.Posts { // it also changes when one goes home
		cuts = append(cuts, p.End)
	}
	least := -1
	for _, t := range cuts {
		open := slices.ContainsFunc(f.Posts, func(p Post) bool {
			k := PriceOf(prices, p.PriceID)
			return k != nil && k.Per == "hour" && !t.Before(p.Start) && t.Before(p.End)
		})
		if n := at(t); open && (least < 0 || n < least) {
			least = n
		}
	}
	return max(least, 0)
}
