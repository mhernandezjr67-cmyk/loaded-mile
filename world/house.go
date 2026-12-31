package world

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// File is something that arrives from outside.
type File struct {
	Name, Day, Body string
	For             string // the claim file it answers; empty for a payment file
}

// Deposit is money that reached the bank.
type Deposit struct {
	DepositID, Day, Trace, PayerID string
	Cents                          int64
	Traces                         []string // instead of Trace, for a stack of checks paid in together
}

// House is everything outside one agency's billing office: the clearinghouse,
// the payers and the bank. Send it files; ask it what has arrived.
type House struct {
	w   *World
	a   *Agency
	Day string
	// Checks lets the payers that mail checks do so. Someone takes the stack to
	// the bank on Fridays, and the bank shows one deposit.
	Checks bool
	stack  []Deposit

	accounts map[string]*account // claim number and payer
	order    []*account
	byTrip   map[string][]*account // trip and payer
	members  map[string][]*Trip    // clearing number, member, day
	names    map[string]string     // clearing number, name, birth date: the right member number
	people   map[string]person     // clearing number, member
	controls map[string]bool
	events   map[string][]func()
	last     string

	due      map[string][]remit // decided, waiting for payday, by payer
	extra    map[string][]plb
	dropped  map[string]string // traces the bank left out, by deposit
	hidden   map[string]*File  // payment files that went astray, by trace
	files    []File
	deposits []Deposit
	control  int
	serial   int

	Lost     []string                    // claim files that vanished
	Got      map[string]int64            // money paid less money taken back, by trip and payer
	First    map[string]string           // the day a payer first had a claim for a trip
	sentOut  map[string]map[string]int64 // money by trip and payer, by the day its file was made
	Refunded map[string]int64
	Log      map[string]int // what happened, counted
}

type account struct {
	replaced bool // a newer version of the claim took its place
	c        *Filed
	p        *Payer
	t        *Trip // the first, when the claim holds several
	rides    []ride
	before   *account // the version this one replaces
	place    int      // the payer's true place in line for the trip
	payerNo  string
	received string
	trick    string // what this payer will get wrong
	tricked  bool
	denial   string
	state    string // lost, waiting, answered
	answer   *remit // what it last said
	paidOn   string
	trace    string // the payment that carried the last answer
	answered string
	twice    bool // a second payment is out
	copies   int
}

// Open starts the outside world for one agency on a day.
func (w *World) Open(agency, day string) *House {
	h := &House{w: w, a: w.Agency(agency), Day: day, accounts: map[string]*account{}, byTrip: map[string][]*account{}, members: map[string][]*Trip{}, names: map[string]string{}, people: map[string]person{},
		controls: map[string]bool{}, events: map[string][]func(){}, due: map[string][]remit{}, extra: map[string][]plb{}, hidden: map[string]*File{}, dropped: map[string]string{}, Got: map[string]int64{}, First: map[string]string{}, sentOut: map[string]map[string]int64{}, Refunded: map[string]int64{}, Log: map[string]int{}, control: 100000, serial: 700000000 + 10000000*slices.IndexFunc(w.Agencies, func(a *Agency) bool { return a.AgencyID == agency })} // one clearinghouse serves them all, so no two files get the same number
	know := func(p *Payer, member string, who person, t *Trip) {
		member = strings.ReplaceAll(member, "-", "")
		k := p.ClearingID + "|" + member
		h.people[k] = person{strings.ToUpper(who.Last), strings.ToUpper(who.First), who.Birth, who.Sex}
		h.names[p.ClearingID+"|"+strings.ToUpper(who.Last+"|"+who.First)+"|"+who.Birth] = member
		h.members[k+"|"+t.Date] = append(h.members[k+"|"+t.Date], t)
	}
	for _, t := range w.Of(agency) {
		for i, c := range t.Covers {
			know(c.Payer, c.Member, t.holderOf(i), t)
		}
		if t.Has("old_coverage") {
			know(w.Lapsed(t), "0Z"+t.Covers[0].Member[2:], t.holder(), t)
		}
	}
	return h
}

func (h *House) on(day string, f func()) {
	if day <= h.Day {
		day = AddDays(h.Day, 1)
	}
	h.events[day] = append(h.events[day], f)
}

// Until moves the world forward to a day.
func (h *House) Until(day string) {
	for h.Day < day {
		h.Day = AddDays(h.Day, 1)
		for i := 0; i < len(h.events[h.Day]); i++ {
			h.events[h.Day][i]()
		}
		delete(h.events, h.Day)
		wd := int(asTime(h.Day).Weekday())
		for _, p := range h.w.Payers {
			if p.Payday == wd && (len(h.due[p.PayerID]) > 0 || len(h.extra[p.PayerID]) > 0) {
				h.pay(p)
			}
		}
		if wd == 5 {
			h.payIn()
		}
	}
}

// Files gives what has arrived and was not given before.
func (h *House) Files() []File {
	var out, later []File
	for _, f := range h.files {
		if f.Day <= h.Day {
			out = append(out, f)
		} else {
			later = append(later, f)
		}
	}
	h.files = later
	return out
}

// Deposits gives what has reached the bank and was not given before.
func (h *House) Deposits() []Deposit {
	var out, later []Deposit
	for _, d := range h.deposits {
		if d.Day <= h.Day {
			out = append(out, d)
		} else {
			later = append(later, d)
		}
	}
	h.deposits = later
	return out
}

func (h *House) roll(name ...string) *Dice { return Roll(h.w.Seed, name...) }

func (h *House) number() (control int, file string) {
	h.control++
	h.serial++
	return h.control, fmt.Sprint(h.serial)
}

// Send takes one claim file, as an upload would. Whatever happens to it, the
// sender only learns from the replies.
func (h *House) Send(name, body string) {
	h.Log["claim_files_received"]++
	d := h.roll("file", h.a.AgencyID, name)
	control, id := h.number()
	f, err := read837(body)
	if err != nil {
		h.Log["claim_files_unreadable"]++
		h.files = append(h.files, File{id + "_" + name + "_999.999", h.Day, fmt.Sprintf("ISA*00*          *00*          *ZZ*330897513      *ZZ*SENDER         *%s*0600*^*00501*%09d*0*T*:~\nTA1*000000000*%s*0600*R*024~\nIEA*0*%09d~\n", compact(h.Day)[2:], control, compact(h.Day)[2:], control), name})
		return
	}
	if d.Chance(70) && len(h.Lost) < 3 { // it vanishes, and nobody says so
		h.Lost = append(h.Lost, name)
		h.Log["claim_files_lost"]++
		return
	}
	if h.controls[f.control] {
		h.files = append(h.files, File{id + "_" + name + "_999.999", h.Day, fmt.Sprintf("ISA*00*          *00*          *ZZ*330897513      *ZZ*%-15s*%s*0600*^*00501*%09d*0*T*:~\nTA1*%s*%s*0600*R*025~\nIEA*0*%09d~\n", f.sender, compact(h.Day)[2:], control, f.control, compact(h.Day)[2:], control), name})
		return
	}
	h.controls[f.control] = true
	h.files = append(h.files, File{id + "_" + name + "_999.999", h.Day, reply999(f, h.Day, control), name})
	next := AddDays(h.Day, 1)
	var house []status
	byPayer := map[string][]status{}
	for _, c := range f.claims {
		if len(c.errs) > 0 {
			h.Log["claims_with_format_errors"]++
			continue
		}
		p := h.clearing(c.ClearingID)
		if p == nil {
			house = append(house, status{c, "A3:116", true, ""})
			h.Log["claims_refused_by_clearinghouse"]++
			continue
		}
		if badCode(c) {
			house = append(house, status{c, "A7:255", true, ""})
			h.Log["claims_refused_for_a_diagnosis_heading"]++
			continue
		}
		house = append(house, status{c, "A1:19:PR", false, ""})
		s := h.take(p, c)
		if s.verdict != "" {
			byPayer[p.PayerID] = append(byPayer[p.PayerID], s)
		}
	}
	if len(house) > 0 {
		control, _ := h.number()
		h.files = append(h.files, File{fmt.Sprintf("%s_%s_HCFA_277ca_%s.txt", "SAMPLEUSER", id, compact(next)), next, reply277("AY", "OFFICE ALLY", house, f.sender, next, control), name})
	}
	day2 := AddDays(h.Day, d.Between(1, 3))
	for _, p := range h.w.Payers {
		if l := byPayer[p.PayerID]; len(l) > 0 {
			control, n := h.number()
			h.files = append(h.files, File{fmt.Sprintf("%s_EDI_STATUS_HCFA_%s.277", n, compact(day2)), day2, reply277("PR", strings.ToUpper(p.Name), l, f.sender, day2, control), name})
		}
	}
}

func (h *House) clearing(id string) *Payer {
	for _, p := range h.w.Payers {
		if p.ClearingID == id {
			return p
		}
	}
	return nil
}

func accountKey(claim string, p *Payer) string { return claim + "|" + p.PayerID }

// take is a payer's front desk. An empty verdict means silence.
func (h *House) take(p *Payer, c *Filed) status {
	refuse := func(v string) status { h.Log["claims_refused_by_payer"]++; return status{c, v, true, ""} }
	who, ok := h.people[p.ClearingID+"|"+c.Member]
	if !ok {
		if h.names[p.ClearingID+"|"+c.Last+"|"+c.First+"|"+c.Birth] != "" {
			return refuse("A7:164:IL")
		}
		return refuse("A3:33:IL")
	}
	switch {
	case who.Last != c.Last:
		return refuse("A7:504:IL")
	case who.First != c.First:
		return refuse("A7:505:IL")
	case who.Birth != c.Birth:
		return refuse("A7:158:IL")
	case who.Sex != c.Sex:
		return refuse("A7:157:IL")
	}
	if p.Texas() && c.Taxonomy == "" { // it finds the provider's enrollment by NPI and taxonomy together
		return refuse("A7:145:85")
	}
	rides := h.matchAll(p, c)
	if rides == nil || len(rides) > 1 && p.Kind != "texas_medicaid" { // only Texas Medicaid takes a whole day on one claim
		return refuse("A7:187") // no ride on that day, as far as the payer can tell
	}
	if old := h.accounts[accountKey(c.ClaimID, p)]; old != nil && old.answer == nil && old.state != "lost" {
		return refuse("A3:54") // still working on the first copy
	}
	ac := h.open(p, c, rides)
	if ac.trick == "refuse" && !ac.tricked {
		ac.tricked = true
		delete(h.accounts, accountKey(c.ClaimID, p))
		h.Log["claims_refused_by_mistake"]++
		return refuse("A7:562:85")
	}
	if ac.trick == "lost" && !ac.tricked {
		ac.tricked, ac.state = true, "lost"
		h.Log["claims_lost_by_payer"]++
		return status{}
	}
	h.wait(ac)
	return status{c, "A2:20:PR", false, ac.payerNo}
}

// match finds the ride a claim is about, the way a payer could: by member, day,
// route and miles. It prefers a ride nobody has billed yet.
func (h *House) match(p *Payer, c *Filed) *Trip { return h.matchBut(p, c, nil) }

func (h *House) matchBut(p *Payer, c *Filed, used map[*Trip]bool) *Trip {
	var best *Trip
	top := -1
	for _, t := range h.members[p.ClearingID+"|"+c.Member+"|"+c.Day] {
		if t.CopyOf != nil || !t.transported() || used[t] {
			continue
		}
		n := 0
		if len(c.Lines[0].Mods) > 0 && c.Lines[0].Mods[0] == t.route() {
			n += 8
		}
		taken := false
		for _, ac := range h.byTrip[t.TripID+"|"+p.PayerID] {
			taken = taken || ac.c.ClaimID != c.ClaimID
		}
		if !taken {
			n += 4
		}
		if len(c.Lines) > 1 && c.Lines[1].Tenths == t.billedMiles() {
			n += 2
		}
		if c.Lines[0].Code == t.Code {
			n++
		}
		if n > top {
			best, top = t, n
		}
	}
	return best
}

func (h *House) open(p *Payer, c *Filed, rides []ride) *account {
	h.serial++
	t := rides[0].t
	ac := &account{c: c, p: p, t: t, rides: rides, place: -1, received: h.Day, payerNo: fmt.Sprintf("%s%09d", p.ClearingID[1:3], h.serial-700000000)}
	for i, x := range t.Covers {
		if x.Payer == p {
			ac.place = i
		}
	}
	old := h.accounts[accountKey(c.ClaimID, p)]
	mates := h.byTrip[t.TripID+"|"+p.PayerID]
	for _, m := range mates { // a payer makes each mistake once
		ac.tricked = ac.tricked || m.tricked
	}
	if old != nil {
		ac.copies, ac.before = old.copies+1, old
	}
	ac.trick = h.w.trick(t, p)
	h.accounts[accountKey(c.ClaimID, p)] = ac
	for _, r := range rides {
		k := r.t.TripID + "|" + p.PayerID
		h.byTrip[k] = append(h.byTrip[k], ac)
		if h.First[k] == "" {
			h.First[k] = h.Day
		}
	}
	if len(rides) > 1 {
		h.Log["claims_for_a_whole_day"]++
	}
	h.order = append(h.order, ac)
	h.Log["claims_accepted"]++
	return ac
}

// trick is the one thing a payer will do wrong or slowly with a trip, if anything.
func (w *World) trick(t *Trip, p *Payer) string {
	d, x := Roll(w.Seed, "payer", t.TripID, p.PayerID), p.Trouble
	names := []string{"late", "lost", "denial", "short", "downcode", "takeback", "double", "refuse"}
	n := d.N(10000)
	for i, odds := range []int{x.late, x.lost, x.denial, x.short, x.downcode, x.takeback, x.double, x.refuse} {
		if n < odds {
			return names[i]
		}
		n -= odds
	}
	return ""
}

func (h *House) wait(ac *account) {
	ac.state = "waiting"
	d := h.roll("lag", ac.t.TripID, ac.p.PayerID, fmt.Sprint(ac.copies))
	days := d.Between(ac.p.Lag[0], ac.p.Lag[1])
	if ac.trick == "late" && !ac.tricked {
		ac.tricked = true
		days += d.Between(55, 130)
		h.Log["answers_very_late"]++
	}
	h.on(AddDays(h.Day, days), func() { h.decide(ac) })
}

func (h *House) later(ac *account, r remit) {
	r.c, r.payerNo, r.rides = ac.c, ac.payerNo, ac.rides
	if old := ac.before; old != nil && ac.c.Frequency == "7" && old.answer != nil && total(old.answer.lines) > 0 { // a replacement takes the first version's place
		back := *old.answer
		back.sign, back.status, back.passedTo = -1, "22", nil
		h.due[ac.p.PayerID] = append(h.due[ac.p.PayerID], back)
		h.Log["replaced_a_paid_claim"]++
		old.replaced = true // nothing more happens to it
	}
	ac.before = nil
	if r.sign == 0 {
		r.sign = 1
	}
	ac.answer, ac.state = &r, "answered"
	h.due[ac.p.PayerID] = append(h.due[ac.p.PayerID], r)
}

func deny(c *Filed, group, reason string, remarks ...string) remit {
	r := remit{status: "4", remarks: remarks}
	for _, l := range c.Lines {
		r.lines = append(r.lines, Paid{Code: l.Code, Adjs: []Adj{{group, reason, l.Charge}}})
	}
	return r
}

// right is the payment a correct payer would make for the claim as it was billed.
func (h *House) right(ac *account, code string) remit {
	if len(ac.rides) > 1 {
		all := remit{}
		for i, r := range ac.rides {
			one := h.right(&account{c: r.c, p: ac.p, t: r.t, place: ac.place, rides: []ride{r}}, map[bool]string{true: code}[i == 0])
			all.status, all.lines = one.status, append(all.lines, one.lines...)
		}
		return all
	}
	lines := append([]Line{}, ac.c.Lines...)
	if code != "" {
		lines[0].Code = code
	}
	t := ac.t
	area := t.Origin.Town.key()
	for _, town := range h.a.Towns { // a payer prices by the ZIP code on the claim
		if strings.HasPrefix(ac.c.PickupZip, town.zip) {
			area = town.key()
		}
	}
	if ac.place > 0 && len(ac.c.Prior) == len(lines) {
		return remit{status: fmt.Sprint(ac.place + 1), lines: h.w.second(ac.p, t.Covers[ac.place-1].Payer, h.a, area, t.Date, lines, t.Kind == Dialysis, ac.c.Prior)}
	}
	return remit{status: "1", lines: h.w.first(ac.p, h.a, area, t.Date, lines, t.Kind == Dialysis, t.Deductible)}
}

var wrongDenials = []struct {
	reason  string
	remarks []string
	weight  int
}{{"50", nil, 30}, {"197", nil, 16}, {"16", []string{"N382"}, 16}, {"252", []string{"M127"}, 14}, {"29", nil, 7}, {"18", nil, 6}, {"97", nil, 5}, {"22", nil, 4}, {"150", nil, 2}}

var lowerCode = map[string]string{"A0433": "A0427", "A0427": "A0429", "A0434": "A0426", "A0426": "A0428"}

func (h *House) decide(ac *account) {
	c, p, t := ac.c, ac.p, ac.t
	ac.answered = h.Day
	say := func(r remit, what string) { h.Log[what]++; h.later(ac, r) }
	// Reasons to deny that are the biller's fault.
	deadline := t.FileBy(p)
	if len(c.Prior) > 0 {
		deadline = AddDays(c.Day, 540)
	}
	switch {
	case ac.place < 0, t.Added > ac.received && p.Kind == "texas_medicaid":
		ac.denial = "27"
		say(deny(c, "CO", "27"), "denied_no_coverage")
		return
	case ac.received > deadline:
		ac.denial = "29 true"
		say(deny(c, "CO", "29"), "denied_too_late")
		return
	case c.Frequency == "1" && h.repeated(ac):
		ac.denial = "18 true"
		say(deny(c, "OA", "18"), "denied_duplicate")
		return
	case ac.place > 0 && len(c.Prior) == 0:
		ac.denial = "22 true"
		say(deny(c, "CO", "22"), "denied_another_payer_first")
		return
	case ac.place == 0 && slices.ContainsFunc(ac.rides, func(r ride) bool { return r.t.needsApproval(p) && (r.t.Auth == nil || r.c.Auth != r.t.Auth.Number) }):
		ac.denial = "197 true"
		say(deny(c, "CO", "197"), "denied_no_authorization")
		return
	case ac.place == 0 && p.Texas() && slices.ContainsFunc(ac.rides, func(r ride) bool {
		return r.t.emergency() && !r.t.DiedBeforeLoading && !slices.Contains(r.c.Lines[0].Mods, "ET")
	}):
		ac.denial = "197 true" // without ET it is a planned ride, and nobody approved it (handbook 2.4.4)
		say(deny(c, "CO", "197"), "denied_emergency_without_et")
		return
	case ac.place == 0 && p.Texas() && slices.ContainsFunc(ac.rides, func(r ride) bool { return r.t.emergency() && !r.t.DiedBeforeLoading }) && !emergencyCode(c.Diagnoses):
		ac.denial = "16 true" // handbook 2.4.6
		say(deny(c, "CO", "16", "M76"), "denied_no_emergency_code")
		return
	}
	d := h.roll("mistake", t.TripID, p.PayerID)
	if !ac.tricked {
		switch ac.trick {
		case "denial":
			ac.tricked = true
			weights := []int{}
			for _, x := range wrongDenials {
				weights = append(weights, x.weight)
			}
			x := wrongDenials[d.weigh(weights...)]
			if ac.place > 0 {
				x = wrongDenials[d.weigh(3, 0, 2)] // a later payer has fewer excuses
			}
			ac.denial = x.reason
			say(deny(c, "CO", x.reason, x.remarks...), "denied_by_mistake")
			return
		case "short":
			r := h.right(ac, "")
			if total(r.lines) > 0 {
				ac.tricked = true
				for i := range r.lines {
					cut := pct(r.lines[i].Paid, int64(d.Between(800, 2600)))
					r.lines[i].Paid -= cut
					r.lines[i].Adjs = lowerBy(r.lines[i].Adjs, cut)
				}
				say(r, "paid_short")
				return
			}
		case "downcode":
			if low := lowerCode[c.Lines[0].Code]; low != "" && ac.place == 0 {
				ac.tricked = true
				say(h.right(ac, low), "paid_lower_level")
				return
			}
		}
	}
	h.settle(ac, "paid_right")
}

func lowerBy(adjs []Adj, cut int64) []Adj {
	for i := range adjs {
		if adjs[i].Reason == "45" {
			adjs[i].Cents += cut
			return adjs
		}
	}
	return append(adjs, Adj{"CO", "45", cut})
}

// settle pays the right amount and plans what follows from it.
func (h *House) settle(ac *account, what string) {
	r := h.right(ac, "")
	ac.denial, ac.answered = "", h.Day
	if ac.p.Kind == "medicare" && ac.place == 0 && len(ac.t.Covers) > 1 && owed(r.lines) > 0 && h.roll("cross", ac.t.TripID).Chance(9200) {
		r.passedTo, r.status = ac.t.Covers[1].Payer, "19"
	}
	h.Log[what]++
	h.later(ac, r)
	if ac.tricked || total(r.lines) == 0 {
		return
	}
	d := h.roll("after", ac.t.TripID, ac.p.PayerID)
	switch ac.trick {
	case "takeback":
		ac.tricked = true
		h.on(AddDays(h.Day, d.Between(50, 190)), func() {
			if ac.replaced || ac.answer == nil || total(ac.answer.lines) == 0 {
				return
			}
			h.Log["taken_back_by_mistake"]++
			back := *ac.answer
			back.sign, back.status, back.passedTo = -1, "22", nil
			h.due[ac.p.PayerID] = append(h.due[ac.p.PayerID], back)
			ac.denial = "50"
			h.later(ac, deny(ac.c, "CO", "50"))
		})
	case "double":
		ac.tricked = true
		h.on(AddDays(h.Day, d.Between(8, 20)), func() {
			if ac.replaced {
				return
			}
			h.Log["paid_twice"]++
			again := *ac.answer
			again.payerNo, again.passedTo = ac.payerNo+"R", nil
			if again.status == "19" {
				again.status = "1"
			}
			ac.twice = true
			h.due[ac.p.PayerID] = append(h.due[ac.p.PayerID], again)
			cents := total(again.lines)
			h.on(AddDays(h.Day, d.Between(60, 110)), func() {
				if ac.twice { // nobody sent it back, so the payer helps itself
					ac.twice = false
					h.Log["second_payment_recovered"]++
					h.extra[ac.p.PayerID] = append(h.extra[ac.p.PayerID], plb{"WO", ac.payerNo + "R " + ac.c.ClaimID, cents})
					h.credit(ac.rides, ac.p, ac.answer.lines, -1, "")
				}
			})
		})
	}
}

// repeated is true when this ride was already answered under another claim, or
// this same claim was answered in a way that a new copy cannot change.
func (h *House) repeated(ac *account) bool {
	for _, r := range ac.rides {
		for _, m := range h.byTrip[r.t.TripID+"|"+ac.p.PayerID] {
			if m == ac {
				break
			}
			if m.state == "waiting" || m.answer != nil && total(m.answer.lines) > 0 {
				return true
			}
		}
	}
	return false
}

// payIn takes the checks that have come to the bank.
func (h *House) payIn() {
	d, left := Deposit{Day: BankDay(h.Day)}, h.stack[:0]
	for _, x := range h.stack {
		if x.Day <= h.Day {
			d.Cents, d.Traces = d.Cents+x.Cents, append(d.Traces, x.Trace)
		} else {
			left = append(left, x)
		}
	}
	if h.stack = left; len(d.Traces) == 0 {
		return
	}
	if len(d.Traces) == 1 {
		d.Trace, d.Traces = d.Traces[0], nil
	}
	h.serial++
	h.Log["deposits"]++
	h.Log["deposits_of_checks"]++
	d.DepositID = fmt.Sprintf("%s-DEP-%06d", h.a.AgencyID, h.Log["deposits"])
	h.deposits = append(h.deposits, d)
}

func (h *House) pay(p *Payer) {
	list, extra := h.due[p.PayerID], h.extra[p.PayerID]
	h.due[p.PayerID], h.extra[p.PayerID] = nil, nil
	sort.SliceStable(list, func(i, j int) bool { return list[i].sign < list[j].sign }) // takebacks first
	var sum int64
	for _, r := range list {
		sum += r.paid()
	}
	for _, x := range extra {
		sum -= x.cents
	}
	if sum < 0 { // more was taken back than paid: the rest comes off the next payment
		extra = append(extra, plb{"FB", "FORWARD " + compact(h.Day), sum})
		h.extra[p.PayerID] = append(h.extra[p.PayerID], plb{"FB", "FORWARD " + compact(h.Day), -sum})
		sum = 0
	}
	control, _ := h.number()
	trace := fmt.Sprintf("%s%s%05d", p.ClearingID[1:], compact(h.Day)[2:], control%100000)
	name := fmt.Sprintf("%s_%s_%s.835", h.a.AgencyID, p.ClearingID, trace)
	check := h.Checks && mailsChecks[p.PayerID]
	if check { // the number printed on the check
		trace = fmt.Sprintf("%08d", number(p.RemitID[8:])*1000000+control%1000000)
	}
	body := file835(p, h.a, h.Day, trace, sum, list, extra, control, number(h.Day[:4]), check)
	h.Log["payment_files"]++
	d := h.roll("remit", h.a.AgencyID, p.PayerID, h.Day)
	f := File{Name: name, Day: AddDays(h.Day, 1), Body: body}
	switch x := d.N(10000); {
	case x < 130 && sum > 0: // the money comes and the file does not
		h.hidden[trace] = &f
		h.Log["payment_files_lost"]++
	case x < 230 && len(list) > 3: // it arrives cut off, and a good copy only if someone asks
		h.hidden[trace] = &File{Name: "RESENT_" + name, Body: body}
		f.Body = body[:len(body)*d.Between(55, 85)/100]
		h.files = append(h.files, f)
		h.Log["payment_files_cut_off"]++
	case x < 400: // it comes twice
		h.files = append(h.files, f, File{Name: "COPY_" + name, Day: AddDays(h.Day, 6), Body: body})
		h.Log["payment_files_sent_twice"]++
	default:
		h.files = append(h.files, f)
	}
	if sum > 0 && check {
		h.stack = append(h.stack, Deposit{Day: AddDays(h.Day, d.Between(2, 6)), Trace: trace, Cents: sum})
	} else if sum > 0 {
		h.serial++
		dropped := ""
		dep := Deposit{DepositID: fmt.Sprintf("%s-DEP-%06d", h.a.AgencyID, len(h.deposits)+h.Log["deposits"]+1), Day: AddDays(h.Day, d.Between(1, 3)), Trace: trace, PayerID: p.PayerID, Cents: sum}
		switch x := d.N(10000); {
		case x < 420:
			dep.Trace = "" // the bank dropped it
			dropped = trace
		case x < 490:
			dep.Day = AddDays(h.Day, d.Between(16, 34))
			h.Log["deposits_late"]++
		}
		dep.DepositID = fmt.Sprintf("%s-DEP-%06d", h.a.AgencyID, h.Log["deposits"]+1)
		h.Log["deposits"]++
		h.deposits = append(h.deposits, dep)
		if dropped != "" {
			h.dropped[dep.DepositID] = dropped
		}
	}
	for _, r := range list {
		ac := h.accounts[accountKey(r.c.ClaimID, p)]
		if ac == nil {
			continue
		}
		h.credit(r.rides, p, r.lines, r.sign, h.Day)
		ac.paidOn, ac.trace = h.Day, trace
		if r.passedTo != nil && r.sign > 0 {
			h.passOn(ac, r)
		}
	}
}

// passOn is Medicare forwarding a claim to the next payer by itself.
func (h *House) passOn(ac *account, r remit) {
	next := ac.t.Covers[1]
	c := *ac.c
	c.Member, c.ClearingID, c.Prior = strings.ReplaceAll(next.Member, "-", ""), next.Payer.ClearingID, r.lines
	mates := h.byTrip[ac.t.TripID+"|"+next.Payer.PayerID]
	if len(mates) > 0 { // it has the claim already, so this only corrects what it knew
		to := mates[len(mates)-1]
		if to.answer == nil {
			to.c.Prior = r.lines
			return
		}
		right := *to.c
		right.Prior = r.lines
		h.on(AddDays(h.Day, 9), func() {
			if to.answer == nil || to.denial != "" {
				return
			}
			back := *to.answer
			back.sign, back.status = -1, "22"
			to.c = &right
			now := h.right(to, "")
			if total(now.lines) == total(to.answer.lines) {
				return
			}
			h.due[next.Payer.PayerID] = append(h.due[next.Payer.PayerID], back)
			h.Log["second_payer_corrected_itself"]++
			h.later(to, now)
		})
		return
	}
	to := h.open(next.Payer, &c, []ride{{c: &c, t: ac.t, to: len(c.Lines)}})
	h.Log["claims_passed_on"]++
	if to.trick == "lost" && !to.tricked {
		to.tricked, to.state = true, "lost"
		h.Log["claims_lost_by_payer"]++
		return
	}
	if to.trick == "refuse" {
		to.tricked = true
	}
	h.wait(to)
}

// ---- what a person at the billing office can do by hand ----

// ByHand files a claim on the payer's own web page: a claim the software could
// not send, a corrected one, or one the payer lost.
// It gives the payer's receipt number, or "".
func (h *House) ByHand(c *Filed) string {
	h.Log["claims_filed_by_hand"]++
	p := h.clearing(c.ClearingID)
	if p == nil {
		return ""
	}
	s := h.take(p, c)
	if s.verdict == "" || s.refused && s.verdict == "A7:562:85" { // the person sees it at once and tries again
		s = h.take(p, c)
	}
	if s.refused {
		return ""
	}
	return s.payerNo
}

// Call asks a payer about a claim. The answers are lost, waiting, answered or unknown.
func (h *House) Call(claim, payerID string) string {
	h.Log["calls"]++
	ac := h.accounts[accountKey(claim, h.w.payer[payerID])]
	if ac == nil {
		return "unknown"
	}
	if ac.state == "lost" {
		ac.state = "waiting"
		h.wait(ac) // the caller sends it again while on the phone
		return "lost"
	}
	return ac.state
}

// Dispute sends an appeal, or the records a payer asked for. It works when the
// payer was wrong and the appeal is in time.
func (h *House) Dispute(claim, payerID string) bool {
	h.Log["disputes"]++
	ac := h.accounts[accountKey(claim, h.w.payer[payerID])]
	if ac == nil || ac.answer == nil || strings.HasSuffix(ac.denial, "true") || ac.denial == "27" {
		return false
	}
	right := h.right(ac, "")
	settled := func() bool { return ac.denial == "" && total(ac.answer.lines) >= total(right.lines) }
	if settled() {
		return false
	}
	if ac.paidOn != "" && DaysBetween(ac.paidOn, h.Day) > ac.p.AppealDays {
		h.Log["disputes_too_late"]++
		return false
	}
	days := h.roll("dispute", ac.t.TripID, payerID).Between(18, 55)
	h.on(AddDays(h.Day, days), func() {
		if ac.replaced || ac.answer == nil || settled() {
			return
		}
		if total(ac.answer.lines) > 0 {
			back := *ac.answer
			back.sign, back.status, back.passedTo = -1, "22", nil
			h.due[ac.p.PayerID] = append(h.due[ac.p.PayerID], back)
		}
		ac.answer = nil
		h.settle(ac, "paid_after_dispute")
	})
	return true
}

// CheckFor is the number of the payment that carried a payer's last answer to a
// claim, as it says it on the phone. It is empty before payday.
func (h *House) CheckFor(claim, payerID string) string {
	if ac := h.accounts[accountKey(claim, h.w.payer[payerID])]; ac != nil && ac.answer != nil && ac.paidOn != "" {
		return ac.trace
	}
	return ""
}

// AskFile asks for a payment file again. trace may be empty when only the
// amount and the payer are known.
func (h *House) AskFile(trace, payerID string, amount int64) bool {
	for _, k := range sorted(h.hidden) {
		f := h.hidden[k]
		if k == trace || trace == "" && strings.Contains(f.Body, "*"+dollars(amount)+"*C*") {
			delete(h.hidden, k)
			f.Day = AddDays(h.Day, 4)
			h.files = append(h.files, *f)
			h.Log["payment_files_resent"]++
			return true
		}
	}
	return false
}

// Refund returns money to a payer.
func (h *House) Refund(claim, payerID string, cents int64) {
	h.Log["refunds"]++
	ac := h.accounts[accountKey(claim, h.w.payer[payerID])]
	if ac == nil {
		return
	}
	ac.twice = false
	h.Got[ac.t.TripID+"|"+payerID] -= cents
	h.Refunded[ac.t.TripID+"|"+payerID] += cents
}

// Standing says where a payer's part of a trip stands: never, lost, waiting,
// denied, due (decided, not paid out yet) or paid. With a denial comes its reason.
func (h *House) Standing(t *Trip, payerID string) (state, denial string) {
	state = "never"
	for _, ac := range h.byTrip[t.TripID+"|"+payerID] {
		switch {
		case ac.answer == nil:
			state = ac.state
		case total(ac.answer.lines) == 0 && ac.denial != "":
			if state != "paid" {
				state, denial = "denied", ac.denial
			}
		default:
			if state = "paid"; ac.paidOn == "" || ac.paidOn < ac.answered {
				state = "due"
			}
		}
	}
	return
}

// InTransit is money already counted as paid whose file cannot have arrived by a day.
func (h *House) InTransit(t *Trip, payerID, day string) int64 {
	return h.sentOut[t.TripID+"|"+payerID][day]
}

// PayerErred says whether some payer handles this trip wrongly, so that a
// person is needed however good the software is.
func (w *World) PayerErred(t *Trip) bool {
	for _, c := range t.Covers {
		if x := w.trick(t, c.Payer); x != "" && x != "double" {
			return true
		}
	}
	return false
}

// About names the ride behind a claim number, for the scorekeeper only.
func (h *House) About(claim, payerID string) *Trip {
	if ac := h.accounts[accountKey(claim, h.w.payer[payerID])]; ac != nil {
		return ac.t
	}
	return nil
}

// Truth builds the claim that is right for a trip and payer, for a person who
// types it by hand.
func (h *House) Truth(t *Trip, place int, claim string, prior []Paid) *Filed {
	c := t.Covers[place]
	who := t.holderOf(place)
	f := &Filed{ClaimID: claim, ClearingID: c.Payer.ClearingID, Member: strings.ReplaceAll(c.Member, "-", ""), Last: strings.ToUpper(who.Last), First: strings.ToUpper(who.First), Birth: who.Birth, Sex: who.Sex,
		PatientLast: strings.ToUpper(t.Patient.Last), PatientFirst: strings.ToUpper(t.Patient.First), NPI: h.a.NPI, Taxonomy: taxonomy, Day: t.Date, PickupZip: t.Origin.Town.zip + t.Origin.Zip4, Frequency: "1", Diagnoses: []string{undotted(t.Diagnosis())}, Prior: prior}
	if x := strings.ReplaceAll(t.EmergencyCode(), ".", ""); x != "" && x != f.Diagnoses[0] && c.Payer.Texas() {
		f.Diagnoses = append(f.Diagnoses, x)
	}
	f.Lines = t.billed(c.Payer.Texas())
	for i := range f.Lines {
		f.Lines[i].ID = fmt.Sprintf("%s-%d", claim, i+1)
		f.Total += f.Lines[i].Charge
	}
	if t.Auth != nil {
		f.Auth = t.Auth.Number
	}
	return f
}

// ByNumber finds the claim that a payer keeps under its own number.
func (h *House) ByNumber(no string) (claim string) {
	no = strings.TrimSuffix(no, "R") // a second payment by mistake has the same number with a letter
	for _, ac := range h.order {
		if ac.payerNo == no {
			return ac.c.ClaimID
		}
	}
	return ""
}

// TraceOf is what the bank says when someone asks which payment a deposit without a trace was.
func (h *House) TraceOf(depositID string) string { return h.dropped[depositID] }

// CallAbout is a phone call about a trip by someone who has no claim number at hand.
func (h *House) CallAbout(t *Trip, payerID string) string {
	for _, ac := range h.order {
		if ac.t == t && ac.p.PayerID == payerID {
			return h.Call(ac.c.ClaimID, payerID)
		}
	}
	return "unknown"
}

// PaidBy is the money a payer has sent for one trip, by the day of its payment
// file. Money taken back stands below zero.
func (h *House) PaidBy(t *Trip, payerID string) map[string]int64 {
	return maps.Clone(h.sentOut[t.TripID+"|"+payerID])
}

// Notice is what a payer's last answer to a trip's claim says, line by line, as
// it stands on the paper that goes behind a claim to the next payer.
func (h *House) Notice(t *Trip, payerID string) (lines []Paid) {
	for _, ac := range h.byTrip[t.TripID+"|"+payerID] {
		if ac.answer != nil {
			lines = append([]Paid{}, ac.answer.lines...)
		}
	}
	return
}
