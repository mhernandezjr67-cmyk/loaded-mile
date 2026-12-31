package desk

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/workspace/records"
)

// Hold is how long an answer waits before the other parts may collect it. Until
// then undo takes it back as if it never happened.
const Hold = 5 * time.Minute

// Change is one thing a person did here. It is also one line of the journal.
type Change struct {
	ChangeID  string `json:"change_id"`
	RequestID string `json:"request_id,omitempty"`
	At        string `json:"at"`
	Unix      int64  `json:"unix"`
	UserID    string `json:"user_id"`
	Kind      string `json:"kind"` // answer, assign, park, unpark, note, flag, undo or collect
	Says      string `json:"says"`
	Text      string `json:"text,omitempty"` // a note, or why something was flagged
	Items     []Move `json:"items,omitempty"`
	AgencyID  string `json:"agency_id,omitempty"`
	TripID    string `json:"trip_id,omitempty"`
	Flag      *Flag  `json:"flag,omitempty"`
	Undoes    string `json:"undoes,omitempty"`
	Through   int    `json:"through,omitempty"`
	UndoneBy  string `json:"-"`
}

// Move is what a change did to one item.
type Move struct {
	ItemID   string `json:"item_id"`
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
	ClaimID  string `json:"claim_id"`
	Says     string `json:"says"`
	Before   State  `json:"before"`
	After    State  `json:"after"`
}

type Flag struct {
	AgencyID string       `json:"agency_id"`
	TripID   string       `json:"trip_id"`
	Item     records.Item `json:"item"`
}

// Ask is what the screen sends to change something.
type Ask struct {
	May       May    `json:"-"`
	RequestID string `json:"request_id"` // sending the same one twice changes things once
	Kind      string `json:"kind"`       // answer, assign, park, unpark, note or flag
	Items     []Pick `json:"items"`
	Match     *Match `json:"match"` // instead of items: everything the inbox shows
	AnswerID  string `json:"answer_id"`
	Typed     string `json:"typed"`
	OwnerID   string `json:"owner_id"` // for assign; empty takes the owner off
	Until     string `json:"until"`    // for park
	Text      string `json:"text"`     // for note and flag
	AgencyID  string `json:"agency_id"`
	TripID    string `json:"trip_id"`
	RecordID  string `json:"record_id"` // for flag: the history record that looks wrong
}

// Pick is one item, and which version of it the person was looking at.
type Pick struct {
	ItemID  string `json:"item_id"`
	Version int    `json:"version"` // 0 does not check
}

// Match is every item a filter shows, except some. Expect is how many the person
// was told, so a list that grew in the meantime is not changed unseen.
type Match struct {
	Filter
	Except []string `json:"except"`
	Expect int      `json:"expect"`
}

// Result is what happened.
type Result struct {
	ChangeID string    `json:"change_id"`
	Says     string    `json:"says"`
	Next     string    `json:"next"`
	Changed  []Row     `json:"changed"`
	Skipped  []Skipped `json:"skipped"`
	Seq      int       `json:"seq"`
}

type Skipped struct {
	ItemID string `json:"item_id"`
	Why    string `json:"why"`
}

// Refused is a change that cannot be made, in words for the person.
type Refused struct {
	Why      string
	Conflict bool // somebody or something got there first
}

func (r *Refused) Error() string { return r.Why }

func refuse(f string, a ...any) error   { return &Refused{Why: fmt.Sprintf(f, a...)} }
func conflict(f string, a ...any) error { return &Refused{Why: fmt.Sprintf(f, a...), Conflict: true} }

func flagID(agencyID, tripID, recordID string) string {
	return agencyID + "-" + tripID + "-look-" + recordID
}

// stamp is the time to show. A made-up book stays on its own day.
func (d *Desk) stamp(c *Change) {
	now := d.Now()
	c.Unix = now.Unix()
	c.At = now.Format("2006-01-02T15:04:05-07:00")
	if d.about.MadeUp {
		c.At = d.about.AsOf + c.At[10:]
	}
}

func (d *Desk) save(c Change) (Change, error) {
	c.ChangeID = fmt.Sprintf("change-%d", len(d.log)+1)
	d.stamp(&c)
	for i := range c.Items {
		c.Items[i].After.ChangeID, c.Items[i].After.At = c.ChangeID, c.At
	}
	if err := d.journal.add(c); err != nil {
		return c, fmt.Errorf("the change could not be saved, so nothing was changed: %w", err)
	}
	d.apply(c)
	return c, nil
}

// apply is the only place that changes anything. It runs the same way for a new
// change and for one read back from the journal.
func (d *Desk) apply(c Change) {
	n := len(d.log)
	d.log = append(d.log, c)
	d.byChg[c.ChangeID] = n
	if c.RequestID != "" {
		d.byReq[c.UserID+"\x00"+c.RequestID] = n
	}
	touched := map[string]bool{}
	if c.TripID != "" {
		touched[key(c.AgencyID, c.TripID)] = true
	}
	for _, m := range c.Items {
		d.states[m.ItemID] = m.After
		touched[key(m.AgencyID, m.TripID)] = true
	}
	for k := range touched {
		d.trip[k] = append(d.trip[k], n)
	}
	if c.Undoes != "" {
		d.log[d.byChg[c.Undoes]].UndoneBy = c.ChangeID
	}
	if c.Kind == "collect" {
		d.collect = c.Through
	}
}

// Do makes one change for one person.
func (d *Desk) Do(userID string, a Ask) (*Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.user(userID); !ok {
		return nil, refuse("There is nobody here called %q.", userID)
	}
	if n, ok := d.byReq[userID+"\x00"+a.RequestID]; ok && a.RequestID != "" {
		return d.result(d.log[n], nil), nil
	}
	a.Text, a.Typed = strings.TrimSpace(a.Text), strings.TrimSpace(a.Typed)
	if len(a.Text) > 4000 || len(a.Typed) > 400 {
		return nil, refuse("That is too long.")
	}
	switch a.Kind {
	case "note":
		return d.note(userID, a)
	case "flag":
		return d.flag(userID, a)
	case "answer", "assign", "park", "unpark":
	default:
		return nil, refuse("There is no change called %q.", a.Kind)
	}
	picks, err := d.picks(userID, a)
	if err != nil {
		return nil, err
	}
	if a.Kind == "assign" && a.OwnerID != "" {
		if _, ok := d.user(a.OwnerID); !ok {
			return nil, refuse("There is nobody here called %q.", a.OwnerID)
		}
	}
	if a.Kind == "park" {
		if _, err := time.Parse("2006-01-02", a.Until); err != nil || a.Until <= d.about.AsOf {
			return nil, refuse("Choose a day after today to bring it back.")
		}
		if a.Until > addDays(d.about.AsOf, 366) {
			return nil, refuse("Choose a day within a year.")
		}
	}
	c := Change{RequestID: a.RequestID, UserID: userID, Kind: a.Kind, Text: a.Text}
	skipped := []Skipped{}
	var why error
	for _, p := range picks {
		m, err := d.move(userID, a, p, len(picks) > 1)
		if err != nil {
			if why == nil {
				why = err
			}
			skipped = append(skipped, Skipped{p.ItemID, err.Error()})
			continue
		}
		c.Items = append(c.Items, m)
	}
	if len(c.Items) == 0 {
		if why == nil {
			why = refuse("Nothing was chosen.")
		}
		return nil, why
	}
	c.Says = c.Items[0].Says
	if n := len(c.Items); n > 1 {
		switch a.Kind {
		case "answer":
			_, label := d.answer(c.Items[0].ItemID, a.AnswerID)
			c.Says = fmt.Sprintf("Answered %d items: %s", n, label)
		case "assign":
			c.Says = fmt.Sprintf("Gave %d items to %s", n, d.userName(a.OwnerID))
			if a.OwnerID == "" {
				c.Says = fmt.Sprintf("Took the owner off %d items", n)
			}
		case "park":
			c.Says = fmt.Sprintf("Parked %d items until %s", n, nice(a.Until))
		case "unpark":
			c.Says = fmt.Sprintf("Brought back %d items", n)
		}
	}
	if c, err = d.save(c); err != nil {
		return nil, err
	}
	return d.result(c, skipped), nil
}

func (d *Desk) picks(me string, a Ask) ([]Pick, error) {
	if a.Match == nil {
		seen := map[string]bool{}
		return slices.DeleteFunc(slices.Clone(a.Items), func(p Pick) bool {
			twice := seen[p.ItemID]
			seen[p.ItemID] = true
			return twice
		}), nil
	}
	out, words := []Pick{}, searchWords(a.Match.Q)
	a.Match.May = a.May
	except := map[string]bool{}
	for _, id := range a.Match.Except {
		except[id] = true
	}
	for _, it := range d.order {
		if r, q, g, s := d.match(it, d.state(it), a.Match.Filter, me, words); r && q && g && s && !except[it.ItemID] {
			out = append(out, Pick{ItemID: it.ItemID})
		}
	}
	if len(out) != a.Match.Expect {
		return nil, conflict("The list changed: you chose %d and there are now %d. Look again, then repeat it.", a.Match.Expect, len(out))
	}
	return out, nil
}

func (d *Desk) answer(itemID, answerID string) (*records.Answer, string) {
	if it := d.items[itemID]; it != nil {
		for i, x := range it.Answers {
			if x.AnswerID == answerID {
				return &it.Answers[i], cmp.Or(x.Together, x.Label)
			}
		}
	}
	return nil, ""
}

// move works out what the change does to one item, or why it cannot.
func (d *Desk) move(me string, a Ask, p Pick, many bool) (Move, error) {
	it := d.items[p.ItemID]
	if it == nil {
		return Move{}, refuse("There is no item %q.", p.ItemID)
	}
	t := &d.trips[it.trip]
	was := d.state(it)
	if was.State == "gone" || !a.May.ok(t.AgencyID) {
		return Move{}, refuse("There is no item %q.", p.ItemID)
	}
	if was.State == "done" {
		return Move{}, conflict("%s already answered this: %s.", d.userName(was.By), was.Says)
	}
	if p.Version != 0 && p.Version != was.Version {
		who := d.userName(was.By)
		if was.By == me {
			who = "You"
		}
		return Move{}, conflict("%s changed this while it was on your screen: %s. Look again before you answer.", who, was.Says)
	}
	now := State{State: was.State, Until: was.Until, OwnerID: was.OwnerID, Version: was.Version + 1, By: me}
	if was.State == "open" {
		now.Until = ""
	}
	cap := func(until string) string {
		if it.Due != "" && until > addDays(it.Due, -3) {
			return max(addDays(it.Due, -3), addDays(d.about.AsOf, 1))
		}
		return until
	}
	switch a.Kind {
	case "answer":
		x, _ := d.answer(p.ItemID, a.AnswerID)
		if x == nil {
			return Move{}, refuse("This item has no answer %q.", a.AnswerID)
		}
		if x.Input != nil {
			if many {
				return Move{}, refuse("\"%s\" needs something typed for each one, so answer them one at a time.", x.Label)
			}
			if a.Typed == "" {
				return Move{}, refuse("Type the %s first.", strings.ToLower(x.Input.Label))
			}
			if x.Input.Type == "date" {
				if day, err := time.Parse("2006-01-02", a.Typed); err != nil || day.Year() < 1880 || a.Typed > d.about.AsOf {
					return Move{}, refuse("%q is not a date that can be right.", a.Typed)
				}
			}
			now.Typed = a.Typed
		}
		now.AnswerID, now.Says, now.Next = x.AnswerID, x.Says, x.Next
		if now.Typed != "" {
			now.Says += ": " + now.Typed
		}
		now.State, now.Until = "done", ""
		if now.OwnerID == "" {
			now.OwnerID = me
		}
		if x.WaitDays > 0 {
			now.State, now.Until = "waiting", addDays(d.about.AsOf, x.WaitDays)
			if !x.MeetsDue {
				now.Until = cap(now.Until)
			}
		}
	case "assign":
		if was.OwnerID == a.OwnerID {
			if a.OwnerID == "" {
				return Move{}, conflict("Nobody has this one.")
			}
			return Move{}, conflict("%s already has this one.", d.userName(a.OwnerID))
		}
		now.OwnerID, now.Says = a.OwnerID, "Gave it to "+d.userName(a.OwnerID)
		if a.OwnerID == me {
			now.Says = "Took it"
		} else if a.OwnerID == "" {
			now.Says = "Took the owner off"
		}
	case "park":
		now.State, now.Until = "parked", cap(a.Until)
		now.Says = "Parked it until " + nice(now.Until)
		if now.Until != a.Until {
			now.Says += ", ahead of its due date"
		}
	case "unpark":
		if was.State == "open" {
			return Move{}, conflict("This one is already in the inbox.")
		}
		now.State, now.Until, now.Says = "open", "", "Brought it back to the inbox"
	}
	return Move{it.ItemID, t.AgencyID, t.TripID, t.ClaimID, now.Says, was, now}, nil
}

func (d *Desk) note(me string, a Ask) (*Result, error) {
	if a.Text == "" {
		return nil, refuse("Write something first.")
	}
	if _, ok := d.byID[key(a.AgencyID, a.TripID)]; !ok || !a.May.ok(a.AgencyID) {
		return nil, refuse("There is no such trip.")
	}
	c, err := d.save(Change{RequestID: a.RequestID, UserID: me, Kind: "note", Says: "Added a note", Text: a.Text, AgencyID: a.AgencyID, TripID: a.TripID})
	if err != nil {
		return nil, err
	}
	return d.result(c, nil), nil
}

// flag turns something the software did into an item for a second look.
func (d *Desk) flag(me string, a Ask) (*Result, error) {
	at, ok := d.byID[key(a.AgencyID, a.TripID)]
	if !ok || !a.May.ok(a.AgencyID) {
		return nil, refuse("There is no such trip.")
	}
	full, err := d.src.Trip(a.AgencyID, a.TripID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(full.History, func(e records.Event) bool {
		return e.RecordID == a.RecordID && e.UserID == records.Autopilot
	})
	if i < 0 {
		return nil, refuse("Only something the software did can be sent for a second look.")
	}
	e := full.History[i]
	id := flagID(a.AgencyID, a.TripID, a.RecordID)
	old := d.items[id]
	was := State{State: "gone"}
	if old != nil {
		if was = d.state(old); was.State != "gone" {
			return nil, conflict("This is already marked for a second look.")
		}
	}
	text := a.Text
	if text == "" {
		text = "No reason was given."
	}
	t := &d.trips[at]
	it := records.Item{
		ItemID: id, Queue: "odd", Kind: "second-look", Title: "Second look: " + e.Did, AmountCents: max(t.BalanceCents, 0), Since: d.about.AsOf,
		Why:   d.userName(me) + " says the software may have this wrong. " + text + " The software's reason was: " + e.Reason,
		Rule:  records.Rule{Text: "Compare the software's reason with the records it used.", Title: "House rule"},
		Proof: append([]records.Proof{{RecordID: e.RecordID, Label: "What the software did", Quote: e.Did}}, e.Proof...),
		Answers: []records.Answer{
			{AnswerID: "right", Label: "The software was right", Says: "Looked again. The software was right", Next: "Nothing changes."},
			{AnswerID: "wrong", Label: "It was wrong. Stop and fix it", Says: "Looked again. The software was wrong", Next: "The part that did it is told to stop on this trip and take the step back."},
			{AnswerID: "ask-lead", Label: "Ask a lead", Says: "Asked a lead to look", Next: "It comes back to you tomorrow.", WaitDays: 1},
		},
	}
	c := Change{RequestID: a.RequestID, UserID: me, Kind: "flag", Says: "Marked for a second look: " + e.Did, Text: a.Text, AgencyID: a.AgencyID, TripID: a.TripID, Flag: &Flag{a.AgencyID, a.TripID, it},
		Items: []Move{{ItemID: id, AgencyID: a.AgencyID, TripID: a.TripID, ClaimID: t.ClaimID, Says: "Marked for a second look: " + e.Did, Before: was, After: State{State: "open", OwnerID: me, Version: was.Version + 1, Says: "Marked for a second look", By: me}}}}
	if c, err = d.save(c); err != nil {
		return nil, err
	}
	d.items[id] = &item{Item: it, trip: at, flag: true}
	d.sort()
	return d.result(c, nil), nil
}

// Undo takes back one change, or this person's newest one that can be undone.
func (d *Desk) Undo(may May, userID, changeID, requestID string) (*Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.user(userID); !ok {
		return nil, refuse("There is nobody here called %q.", userID)
	}
	if n, ok := d.byReq[userID+"\x00"+requestID]; ok && requestID != "" {
		return d.result(d.log[n], nil), nil
	}
	at := -1
	if changeID != "" {
		n, ok := d.byChg[changeID]
		if !ok {
			return nil, refuse("There is no change %q.", changeID)
		}
		at = n
	} else {
		for i := len(d.log) - 1; i >= 0; i-- {
			if c := d.log[i]; c.UserID == userID && c.UndoneBy == "" && c.Kind != "undo" && c.Kind != "collect" {
				at = i
				break
			}
		}
		if at < 0 {
			return nil, conflict("There is nothing to undo.")
		}
	}
	old := d.log[at]
	if old.AgencyID != "" && !may.ok(old.AgencyID) || slices.ContainsFunc(old.Items, func(m Move) bool { return !may.ok(m.AgencyID) }) {
		return nil, refuse("There is no change %q.", old.ChangeID)
	}
	switch {
	case old.Kind == "undo" || old.Kind == "collect":
		return nil, refuse("That cannot be undone.")
	case old.UndoneBy != "":
		return nil, conflict("That is already undone.")
	case old.Kind == "answer" && d.firstDecision(at) < d.collect:
		return nil, conflict("It is too late to undo this: \"%s\" has already gone out. Open the trip to put it right.", old.Says)
	}
	c := Change{RequestID: requestID, UserID: userID, Kind: "undo", Undoes: old.ChangeID, AgencyID: old.AgencyID, TripID: old.TripID, Says: "Undid: " + old.Says}
	skipped := []Skipped{}
	for _, m := range old.Items {
		now := d.states[m.ItemID]
		if now.Version != m.After.Version {
			skipped = append(skipped, Skipped{m.ItemID, fmt.Sprintf("%s changed it after that: %s.", d.userName(now.By), now.Says)})
			continue
		}
		back := m.Before
		back.Version = now.Version + 1
		c.Items = append(c.Items, Move{m.ItemID, m.AgencyID, m.TripID, m.ClaimID, "Undid: " + m.Says, now, back})
	}
	if len(old.Items) > 0 && len(c.Items) == 0 {
		return nil, conflict("%s", skipped[0].Why)
	}
	c, err := d.save(c)
	if err != nil {
		return nil, err
	}
	return d.result(c, skipped), nil
}

func (d *Desk) result(c Change, skipped []Skipped) *Result {
	if skipped == nil {
		skipped = []Skipped{}
	}
	r := &Result{ChangeID: c.ChangeID, Says: c.Says, Changed: []Row{}, Skipped: skipped, Seq: len(d.log)}
	for _, m := range c.Items {
		if it := d.items[m.ItemID]; it != nil {
			r.Changed = append(r.Changed, d.row(it, d.state(it)))
		}
	}
	if len(c.Items) == 1 {
		r.Next = c.Items[0].After.Next
	}
	return r
}

// Decision is one answer, for the part that has to act on it.
type Decision struct {
	Seq      int    `json:"seq"`
	ChangeID string `json:"change_id"`
	At       string `json:"at"`
	UserID   string `json:"user_id"`
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
	ClaimID  string `json:"claim_id"`
	ItemID   string `json:"item_id"`
	Kind     string `json:"kind"`
	AnswerID string `json:"answer_id"`
	Typed    string `json:"typed"`
	Until    string `json:"until"`
}

// firstDecision is how many decisions come before change n.
func (d *Desk) firstDecision(n int) int {
	total := 0
	for _, c := range d.log[:n] {
		if c.Kind == "answer" {
			total += len(c.Items)
		}
	}
	return total
}

// Collect hands out every answer older than the hold. From then on it cannot be
// undone here. Decisions then returns them as often as asked.
func (d *Desk) Collect() (through int, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	total, limit := 0, d.Now().Add(-Hold).Unix()
	for _, c := range d.log {
		if c.Kind != "answer" {
			continue
		}
		if c.Unix > limit {
			break
		}
		total += len(c.Items)
	}
	if total > d.collect {
		if _, err := d.save(Change{Kind: "collect", Says: "The other parts collected the answers", Through: total}); err != nil {
			return d.collect, err
		}
	}
	return d.collect, nil
}

// Decisions lists the answers that were collected, after a number. Seq has gaps
// where a person undid an answer in time.
func (d *Desk) Decisions(after, limit int) []Decision {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out, seq := []Decision{}, 0
	for _, c := range d.log {
		if c.Kind != "answer" {
			continue
		}
		undone := map[string]bool{}
		if c.UndoneBy != "" {
			for _, m := range d.log[d.byChg[c.UndoneBy]].Items {
				undone[m.ItemID] = true
			}
		}
		for _, m := range c.Items {
			if seq++; seq > d.collect || len(out) >= limit {
				return out
			}
			if seq <= after || undone[m.ItemID] {
				continue
			}
			kind := ""
			if it := d.items[m.ItemID]; it != nil {
				kind = it.Kind
			}
			out = append(out, Decision{seq, c.ChangeID, c.At, c.UserID, m.AgencyID, m.TripID, m.ClaimID, m.ItemID, kind, m.After.AnswerID, m.After.Typed, m.After.Until})
		}
	}
	return out
}
