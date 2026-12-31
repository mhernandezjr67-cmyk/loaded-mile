// Package look finds the money in old claim and payment files that did not come, came too
// low or came twice.
package look

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"loadedmile/checkup/edi"
	"loadedmile/checkup/price"
)

// Ride is one ride with everything that was sent and answered about it.
type Ride struct {
	Day     string
	Claims  []*edi.Claim
	Answers []*edi.Answer
	Found   []Found
	share   int64
	extra   int64  // money kept back (below zero) or given outside the claim, but for it
	kept    string // who kept it back
	State   string // paid, nothing_due, or the kind of the finding that explains why no money came
}

// Share is what Medicare left on a ride, when the files know of no second insurer.
func (r *Ride) Share() int64 { return r.share }

// Found is one thing about a ride.
type Found struct {
	Kind   string
	No     string // the claim number in the agency's own program
	Payer  string
	Code   string // the payer's reason
	Cents  int64  // what it is likely worth to the agency
	Valued bool   // false when there is nothing to go by
	Until  string // the last day to act, when it is the same for everybody
	Time   string // yes, no, ask
	Do     string
	Repair bool // the agency can do something about it
}

// Kinds of findings, with the words of the report.
var Kinds = map[string]string{
	"denied":    "Refused, and left there",
	"silent":    "Sent, and never answered",
	"second":    "The second insurer was never billed",
	"partly":    "Part of the ride was refused",
	"low_price": "Your own price is below what Medicare pays",
	"underpaid": "Medicare paid less than its own price",
	"kept_back": "Paid, and later kept back from another payment",
	"no_miles":  "The miles were never billed",
	"twice":     "Paid twice: this has to go back",
	"waiting":   "Too new to say",
	"unseen":    "The answers are not in the files",
}

// Order is how the kinds are listed.
var Order = []string{"denied", "silent", "second", "partly", "low_price", "underpaid", "kept_back", "no_miles", "twice", "waiting", "unseen"}

func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return -1
	}, s)
}

func person(last, first string) string {
	f := letters(first)
	if len(f) > 3 { // some payers cut the first name off
		f = f[:3]
	}
	return letters(last) + "/" + f
}

// who is one patient. Two people can have the same name, so the birth date belongs to it.
type who struct{ name, birth string }

// after is an insurer that paid after another one.
type after struct {
	edi.Other
	first string
}

// way is where from and to, by the two letters every ambulance line carries.
func way(mods []string) string {
	for _, m := range mods {
		if len(m) == 2 && strings.Trim(m, "DEGHIJNPRSX") == "" {
			return m
		}
	}
	return ""
}

func base(ls []edi.Line) (l edi.Line, ok bool) {
	for _, l := range ls {
		if price.Ground(l.Code) || l.Code == "A0430" || l.Code == "A0431" || l.Code == "A0432" || l.Code == "A0998" {
			return l, true
		}
	}
	if len(ls) > 0 {
		return ls[0], false
	}
	return edi.Line{}, false
}

func paidLines(a *edi.Answer) []edi.Line {
	var out []edi.Line
	for _, l := range a.Lines {
		out = append(out, l.Line)
	}
	return out
}

// Rides brings claims and answers together, ride by ride: by the claim number, by the
// payer's number, and by patient, day and direction, as a claim that is sent again often
// gets a new number.
func Rides(f *edi.Files) []*Ride {
	n := len(f.Claims) + len(f.Answers)
	up := make([]int, n)
	for i := range up {
		up[i] = i
	}
	var top func(int) int
	top = func(i int) int {
		if up[i] != i {
			up[i] = top(up[i])
		}
		return up[i]
	}
	join := func(a, b int) { up[top(a)] = top(b) }
	type one struct {
		no, payerNo, who, day, way string
		code                       string
		charge, miles              int64
	}
	miles := func(ls []edi.Line) (n int64) {
		for _, l := range ls {
			if l.Code == "A0425" {
				n = max(n, l.Units)
			}
		}
		return n
	}
	at := make([]one, n)
	for i, c := range f.Claims {
		b, _ := base(c.Lines)
		at[i] = one{c.No, c.PayerNo, person(c.Last, c.First), c.Day, way(b.Mods), b.Code, c.Charge, miles(c.Lines)}
	}
	for i, a := range f.Answers {
		b, _ := base(paidLines(a))
		ch := a.Charge
		if ch < 0 {
			ch = -ch
		}
		at[len(f.Claims)+i] = one{a.No, a.PayerNo, person(a.Last, a.First), a.Day, way(b.Mods), b.Code, ch, miles(paidLines(a))}
	}
	first := map[string]int{}
	meet := func(k string, i int) {
		if j, ok := first[k]; ok {
			join(i, j)
		} else {
			first[k] = i
		}
	}
	known := func(s string) bool { return len(strings.Trim(s, "0 ")) > 0 }
	for i := range at { // a name that was cut off is nobody's
		if l, f, _ := strings.Cut(at[i].who, "/"); len(l) < 2 || f == "" {
			at[i].who = "/"
		}
	}
	for i, x := range at {
		// A number alone is not enough: some programs begin again at 1 each year.
		if known(x.no) {
			meet("n/"+x.no+"/"+x.day, i)
		}
		if known(x.payerNo) {
			meet("p/"+x.payerNo+"/"+x.day, i)
		}
		if x.way != "" && x.who != "/" && x.day != "" {
			// Two rides the same way on one day have another level or other miles.
			meet(fmt.Sprint("w/", x.who, "/", x.day, "/", x.way, "/", x.code, "/", x.miles), i)
		}
	}
	// What says no direction goes to the one ride of that patient and day with its charge.
	rides := map[string]map[int]bool{}
	for i, x := range at {
		if x.way != "" {
			k := x.who + "/" + x.day
			if rides[k] == nil {
				rides[k] = map[int]bool{}
			}
			rides[k][i] = true
		}
	}
	for i, x := range at {
		if x.way != "" || x.who == "/" || x.day == "" {
			continue
		}
		fits := map[int]int{}
		for j := range rides[x.who+"/"+x.day] {
			if at[j].charge == x.charge {
				fits[top(j)] = j
			}
		}
		if len(fits) == 1 {
			for _, j := range fits {
				join(i, j)
			}
		}
	}
	by := map[int]*Ride{}
	var out []*Ride
	for i := range n {
		r := by[top(i)]
		if r == nil {
			r = &Ride{Day: at[i].day}
			by[top(i)] = r
			out = append(out, r)
		}
		if i < len(f.Claims) {
			r.Claims = append(r.Claims, f.Claims[i])
		} else {
			r.Answers = append(r.Answers, f.Answers[i-len(f.Claims)])
		}
	}
	for _, r := range out {
		sorted(r)
	}
	out = corrected(out)
	slices.SortStableFunc(out, func(a, b *Ride) int { return cmp.Compare(a.Day, b.Day) })
	// Money that a payer kept back from a later payment names the claim it is for.
	named := map[string]*Ride{}
	for _, r := range out {
		for _, a := range r.Answers {
			for _, n := range []string{a.No, a.PayerNo} {
				if len(n) >= 5 { // a shorter number is met by chance
					named[a.Payer+"/"+n] = r
				}
			}
		}
	}
	for _, e := range f.Extras {
		for _, n := range e.About {
			if r := named[e.Payer+"/"+n]; r != nil && e.Reason != "L6" {
				r.extra += e.Cents
				r.kept = e.Payer
				break
			}
		}
	}
	return out
}

// corrected finds the claims that went out again with a new number and other miles or
// another amount: a refusal on one side, and on the other a claim for the same patient, day,
// direction and level that was sent after it.
func corrected(rides []*Ride) []*Ride {
	by := map[string][]*Ride{}
	for _, r := range rides {
		if len(r.Claims) == 0 {
			continue
		}
		c := r.Claims[0]
		b, _ := base(c.Lines)
		if who := person(c.Last, c.First); len(letters(c.Last)) > 1 && letters(c.First) != "" && c.Day != "" && way(b.Mods) != "" {
			k := strings.Join([]string{who, c.Birth, c.Member, c.Day, way(b.Mods), b.Code}, "/")
			by[k] = append(by[k], r)
		}
	}
	gone := map[*Ride]bool{}
	for _, l := range by {
		for _, a := range l {
			if gone[a] || len(a.Answers) == 0 || slices.ContainsFunc(a.Answers, yes) {
				continue
			}
			for _, b := range l {
				if b != a && !gone[b] && !gone[a] && b.Claims[0].Sent > a.Answers[0].On {
					b.Claims = append(a.Claims, b.Claims...)
					b.Answers = append(a.Answers, b.Answers...)
					sorted(b)
					gone[a] = true
				}
			}
		}
	}
	return slices.DeleteFunc(rides, func(r *Ride) bool { return gone[r] })
}

func sorted(r *Ride) {
	slices.SortStableFunc(r.Claims, func(a, b *edi.Claim) int { return cmp.Compare(a.Sent, b.Sent) })
	slices.SortStableFunc(r.Answers, func(a, b *edi.Answer) int {
		return cmp.Or(cmp.Compare(a.On, b.On), cmp.Compare(b2i(b.Reversal()), b2i(a.Reversal()))) // what is taken back comes before what replaces it
	})
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// left is what one answer leaves to the patient or a second insurer, and cut the refusal
// with the most money behind it.
func left(a *edi.Answer) (cents int64, code string) {
	var most int64 = -1
	each := func(cs []edi.Cut) {
		for _, c := range cs {
			switch {
			case c.Group == "PR" && share(c.Code):
				cents += c.Cents
			case !plain[c.Code] && c.Cents > most:
				most, code = c.Cents, c.Code
			}
		}
	}
	each(a.Cuts)
	for _, l := range a.Lines {
		each(l.Cuts)
	}
	if a.Torn && a.Paid > 0 { // the lines are not all there, but the sum at the top is
		cents = max(cents, a.Share)
	}
	return cents, code
}

// allowed is what the payer took as the price of one line.
func allowed(l *edi.Paid) int64 {
	if l.Allowed >= 0 {
		return l.Allowed
	}
	n := l.Paid
	for _, c := range l.Cuts {
		if c.Group == "PR" && share(c.Code) || c.Code == "253" {
			n += c.Cents
		}
	}
	return n
}

// yes says whether the payer accepted the claim, also when all of it went to the deductible.
func yes(a *edi.Answer) bool {
	n, _ := left(a)
	return !a.Reversal() && (a.Paid > 0 || n > 0)
}

type looker struct {
	today  string
	end    string            // the day of the newest answer
	names  map[string]string // payer on a claim -> payer on the answers
	last   map[string]string // payer on the answers -> its newest day
	wait   map[string]int    // payer on the answers -> days within which nearly all answers come
	kind   map[string]string // payer on the answers -> kind
	usual  map[string][]int64
	births map[string][]string // the birth dates the claims give for a name
	other  map[who][]after     // patient -> a second insurer that paid for another ride
}

// payerOf is who an answer or a claim is about, by the name on the answers.
func (k *looker) payer(c *edi.Claim) string { return k.names[letters(c.Payer)] }

// byName knows the insurers whose name leaves no doubt.
func byName(payer string) string {
	n := letters(payer)
	switch {
	case strings.Contains(n, "SUPPLEMENT") || strings.Contains(n, "MEDIGAP"):
		return "commercial"
	case strings.Contains(n, "ADVANTAGE"):
		return "medicare_plan"
	case strings.Contains(n, "NOVITAS") || strings.HasPrefix(n, "MEDICAREPART") || n == "MEDICARE":
		return "medicare"
	case strings.Contains(n, "TMHP") || strings.Contains(n, "TEXASMEDICAID") || n == "MEDICAID":
		return "medicaid"
	}
	return ""
}

func median(v []int64) int64 {
	v = slices.Clone(v)
	slices.Sort(v)
	return v[len(v)/2]
}

// insurers is what Medicare itself pays of its price: 80 percent, less 2 percent that the
// budget law takes off every payment.
func insurers(price int64) int64 { return (price*784 + 500) / 1000 }

const enough = 5 // rides before something counts as usual

// worth is what the payer usually pays for such a ride itself, without the patient's part.
func (k *looker) worth(payer, kind, code string) (int64, bool) {
	for _, x := range []string{"p/" + payer + "/" + code, "k/" + kind + "/" + code} {
		if v := k.usual[x]; len(v) >= enough {
			return median(v), true
		}
	}
	return 0, false
}

func (k *looker) time(until string) string {
	switch {
	case until == "":
		return "ask"
	case until >= k.today:
		return "yes"
	}
	return "no"
}

// medicarePrice is Medicare's price for a claim, when it is certain.
func medicarePrice(c *edi.Claim) ([]int64, bool) {
	var ls []price.Line
	dialysis := false
	for _, l := range c.Lines {
		if slices.Contains(l.Mods, "GM") { // several patients in one ambulance
			return nil, false
		}
		if w := way(l.Mods); strings.ContainsAny(w, "GJ") {
			dialysis = true
		}
		ls = append(ls, price.Line{Code: l.Code, Units: l.Units})
	}
	return price.Medicare(c.Day, c.Zip, ls, dialysis)
}

// Look judges every ride. today decides what can still be done.
func Look(f *edi.Files, today string) []*Ride {
	rides := Rides(f)
	k := &looker{today: today, names: map[string]string{}, last: map[string]string{}, wait: map[string]int{}, kind: map[string]string{}, usual: map[string][]int64{}, other: map[who][]after{}, births: map[string][]string{}}
	k.learn(rides)
	for _, r := range rides {
		k.judge(r)
	}
	return rides
}

// learn takes from the files how these payers behave.
func (k *looker) learn(rides []*Ride) {
	pairs := map[string]map[string]int{}
	days := map[string][]int64{}
	votes := map[string]map[string]int{}
	vote := func(payer, kind string, n int) {
		if votes[payer] == nil {
			votes[payer] = map[string]int{}
		}
		if kind != "" {
			votes[payer][kind] += n
		}
	}
	// What kind of insurer it is stands best on the agency's own claims. In payment files the
	// code is often the same for everybody.
	for _, r := range rides {
		for _, a := range r.Answers {
			k.end = max(k.end, a.On)
			k.last[a.Payer] = max(k.last[a.Payer], a.On)
			vote(a.Payer, a.Kind, 1)
			vote(a.Payer, byName(a.Payer), 1000)
		}
		if len(r.Claims) > 0 && len(r.Answers) > 0 && r.Claims[0].No == r.Answers[0].No {
			vote(r.Answers[0].Payer, r.Claims[0].Kind, 100)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(votes)) {
		best := ""
		for _, x := range slices.Sorted(maps.Keys(votes[p])) {
			if votes[p][x] > votes[p][best] {
				best = x
			}
		}
		k.kind[p] = best
	}
	for _, r := range rides {
		for _, a := range r.Answers {
			a.Kind = k.kind[a.Payer]
		}
	}
	for _, r := range rides {
		if len(r.Claims) > 0 && len(r.Answers) > 0 {
			c, a := r.Claims[0], r.Answers[0]
			n := letters(c.Payer)
			if pairs[n] == nil {
				pairs[n] = map[string]int{}
			}
			pairs[n][a.Payer]++
			if d := between(c.Sent, a.On); d >= 0 {
				days[a.Payer] = append(days[a.Payer], int64(d))
			}
		}
		// The first payer's money for a ride it accepted.
		if len(r.Answers) > 0 && yes(r.Answers[0]) {
			a := r.Answers[0]
			if b, ok := base(paidLines(a)); ok {
				got := a.Paid // also when all went to the deductible, as that will happen again
				for _, x := range []string{"p/" + a.Payer + "/" + b.Code, "k/" + a.Kind + "/" + b.Code} {
					k.usual[x] = append(k.usual[x], got)
				}
			}
			for i := range a.Lines { // what it pays of the charge for each code, in thousandths
				if l := &a.Lines[i]; l.Charge > 0 && allowed(l) > 0 {
					x := "part/" + a.Payer + "/" + l.Code
					k.usual[x] = append(k.usual[x], l.Paid*1000/l.Charge)
				}
			}
		}
		for _, c := range r.Claims {
			if n := person(c.Last, c.First); c.Birth != "" && !slices.Contains(k.births[n], c.Birth) {
				k.births[n] = append(k.births[n], c.Birth)
			}
		}
		if len(r.Claims) == 0 {
			continue
		}
		n := who{person(r.Claims[0].Last, r.Claims[0].First), r.Claims[0].Birth}
		for _, a := range r.Answers[min(1, len(r.Answers)):] {
			if a.Paid > 0 && a.Payer != r.Answers[0].Payer && a.Kind != "auto" && a.Kind != "work" && k.kind[a.Payer] != "auto" && k.kind[a.Payer] != "work" {
				o := edi.Other{Payer: a.Payer, Kind: a.Kind, Member: a.Member}
				k.other[n] = append([]after{{o, r.Answers[0].Payer}}, k.other[n]...) // the newest first
			}
		}
	}
	for n, m := range pairs {
		best, count := "", 0
		for _, p := range slices.Sorted(maps.Keys(m)) {
			if m[p] > count {
				best, count = p, m[p]
			}
		}
		if count >= 3 {
			k.names[n] = best
		}
	}
	for p, v := range days {
		slices.Sort(v)
		k.wait[p] = max(30, int(v[len(v)*95/100])+7)
	}
}

const fresh = 45 // days in which an office may still be working on a refusal

func (k *looker) judge(r *Ride) {
	add := func(x Found) {
		if x.Time == "" {
			x.Time = k.time(x.Until)
		}
		if x.No == "" {
			if len(r.Claims) > 0 {
				x.No = r.Claims[0].No
			} else {
				x.No = r.Answers[0].No
			}
		}
		r.Found = append(r.Found, x)
	}
	code := ""
	var sent *edi.Claim
	if len(r.Claims) > 0 {
		sent = r.Claims[0]
		b, _ := base(sent.Lines)
		code = b.Code
	} else {
		b, _ := base(paidLines(r.Answers[0]))
		code = b.Code
	}
	value := func(payer, kind string) (int64, bool) {
		if kind == "medicare" && sent != nil {
			if p, ok := medicarePrice(sent); ok {
				var n int64
				for i, c := range p {
					n += min(c, sent.Lines[i].Charge)
				}
				return insurers(n), true
			}
		}
		return k.worth(payer, kind, code)
	}

	// What stands, after everything that was taken back.
	var got int64
	var ok, last *edi.Answer
	for _, a := range r.Answers {
		got += a.Paid
		if a.Reversal() {
			if ok != nil && ok.Payer == a.Payer {
				ok = nil
			}
			continue
		}
		last = a
		if yes(a) && ok == nil {
			ok = a
		}
	}
	if len(r.Answers) > 0 && last == nil {
		last = r.Answers[len(r.Answers)-1]
	}

	if ok == nil {
		r.State = k.unpaid(r, last, value, add)
		return
	}
	r.State = "paid"
	if got <= 0 {
		r.State = "nothing_due" // all of it went to the deductible
	}
	k.second(r, ok, add)
	k.lines(r, ok, add)
	twice(r, got, add)
}

// full is what one answer takes as the price of the ride.
func full(a *edi.Answer) int64 {
	n, _ := left(a)
	n += a.Paid
	for _, c := range a.Cuts {
		if c.Code == "253" {
			n += c.Cents
		}
	}
	for _, l := range a.Lines {
		for _, c := range l.Cuts {
			if c.Code == "253" {
				n += c.Cents
			}
		}
	}
	return n
}

// twice looks for a payer that paid the same ride two times, and for two that each paid as
// if they were the first.
func twice(r *Ride, got int64, add func(Found)) {
	type sum struct {
		all, back, most int64
		paid            map[string]int // answers that paid something for a code
		twice           bool
	}
	torn := false
	by := map[string]*sum{}
	var names []string
	var top int64
	for _, a := range r.Answers {
		x := by[a.Payer]
		if x == nil {
			x = &sum{paid: map[string]int{}}
			by[a.Payer], names = x, append(names, a.Payer)
		}
		if a.Reversal() {
			x.back += a.Paid
			continue
		}
		top = max(top, full(a))
		torn = torn || a.Torn
		if a.Paid <= 0 {
			continue
		}
		for _, l := range a.Lines {
			if l.Paid > 0 {
				x.paid[l.Code]++
				x.twice = x.twice || x.paid[l.Code] > 1
			}
		}
		x.all += a.Paid
		x.most = max(x.most, a.Paid)
	}
	var over int64
	who := ""
	for _, n := range names {
		if x := by[n]; x.twice && x.all+x.back-x.most > 100 {
			over += x.all + x.back - x.most
			who = n
		}
	}
	if x := got - over - top; x > 100 && !torn {
		over += x
		who = cmp.Or(who, r.Answers[len(r.Answers)-1].Payer)
	}
	over += r.extra // what was kept back since is no longer too much
	if over < -100 {
		add(Found{Kind: "kept_back", No: r.Answers[0].No, Payer: r.kept, Cents: -over, Valued: true, Time: "ask", Repair: true, Do: "Read the letter that came with it. If the ride was paid only once, ask for the money back or appeal"})
	}
	if over > 100 {
		add(Found{Kind: "twice", No: r.Answers[0].No, Payer: who, Cents: over, Valued: true, Time: "yes", Repair: true, Do: "Make sure it did not go back already, and send it back. Medicare and Medicaid money has to go back within 60 days after it is found (42 CFR 401.305)"})
	}
}

// unpaid says why a ride brought nothing.
func (k *looker) unpaid(r *Ride, last *edi.Answer, value func(payer, kind string) (int64, bool), add func(Found)) string {
	// A claim that went out after the last refusal, or that nobody has answered at all.
	var open *edi.Claim
	for _, c := range r.Claims {
		if last == nil || c.Sent > last.On {
			open = c
		}
	}
	if open != nil {
		p := k.payer(open)
		if p == "" {
			add(Found{Kind: "unseen", No: open.No, Payer: open.Payer, Do: "Ask for this payer's payment files, or its paper notices", Time: "ask"})
			return "unseen"
		}
		if plus(open.Sent, 0, k.wait[p]) > k.last[p] {
			add(Found{Kind: "waiting", No: open.No, Payer: p, Do: "Wait for the answer", Time: "yes"})
			return "waiting"
		}
		x := Found{Kind: "silent", No: open.No, Payer: p, Repair: true, Do: "Ask the payer whether it has the claim, and send it again if not"}
		x.Cents, x.Valued = value(p, k.kind[p])
		switch k.kind[p] {
		case "medicare":
			x.Until = plus(open.Day, medicareYears, 0)
		case "medicaid":
			x.Until = plus(open.Day, 0, medicaidDays)
		}
		add(x)
		return "silent"
	}
	// A refusal as a double hides the refusal before it.
	why := last
	for _, a := range slices.Backward(r.Answers) {
		if _, c := left(a); !a.Reversal() && c != "18" && c != "" {
			why = a
			break
		}
	}
	_, code := left(why)
	n := reason(code)
	if n.Fix && plus(last.On, 0, fresh) > k.end {
		add(Found{Kind: "waiting", No: last.No, Payer: last.Payer, Code: code, Do: "The refusal is new. " + n.Do, Time: "yes", Repair: true})
		return "waiting"
	}
	x := Found{Kind: "denied", No: why.No, Payer: why.Payer, Code: code, Do: n.Do, Repair: n.Fix}
	x.Cents, x.Valued = value(why.Payer, why.Kind)
	switch {
	case !n.Fix:
		x.Time = "no"
	case why.Kind == "medicare" && slices.Contains(why.Remarks, "MA130"): // not judged at all, so a new claim is wanted and an appeal is not possible
		x.Until = plus(r.Day, medicareYears, 0)
	case why.Kind == "medicare":
		x.Until = plus(why.On, 0, medicareAppeal)
	case why.Kind == "medicaid":
		x.Until = plus(why.On, 0, medicaidAppeal)
	}
	add(x)
	return "denied"
}

// also is the insurer that paid second for another ride of the same person: best one that paid
// after this same first insurer. After an accident the health plan pays second, and on every
// other ride first, so the first insurer itself is not meant. Nobody has Medicare and a
// Medicare plan at once.
func (k *looker) also(n who, first *edi.Answer) edi.Other {
	if n.birth == "" {
		return edi.Other{}
	}
	fits := func(o after) bool {
		return o.Payer != first.Payer && !(strings.HasPrefix(o.Kind, "medicare") && strings.HasPrefix(first.Kind, "medicare"))
	}
	for _, same := range []bool{true, false} {
		for _, o := range k.other[n] {
			if fits(o) && (o.first == first.Payer || !same) {
				return o.Other
			}
		}
	}
	return edi.Other{}
}

// second looks for a second insurer that never got the claim.
func (k *looker) second(r *Ride, first *edi.Answer, add func(Found)) {
	owed, _ := left(first)
	if owed <= 0 || first.Next != "" || first.Status == "19" || first.Status == "20" || first.Status == "21" {
		return
	}
	for _, a := range r.Answers {
		if a.Payer != first.Payer {
			return // somebody else has answered
		}
	}
	var next edi.Other
	for _, c := range r.Claims {
		if c.Order >= 2 {
			p := k.payer(c)
			switch {
			case p == "":
				add(Found{Kind: "unseen", No: c.No, Payer: c.Payer, Do: "Ask for this payer's payment files, or its paper notices", Time: "ask"})
			case plus(c.Sent, 0, k.wait[p]) <= k.last[p]:
				x := Found{Kind: "silent", No: c.No, Payer: p, Cents: owed, Valued: true, Repair: true, Do: "Ask the second insurer whether it has the claim, and send it again if not"}
				if k.kind[p] == "medicaid" {
					x.Until = medicaidAfter(r.Day, first.On)
				}
				add(x)
			default:
				add(Found{Kind: "waiting", No: c.No, Payer: p, Do: "Wait for the answer", Time: "yes"})
			}
			return
		}
		if len(c.Others) > 0 && next.Payer == "" {
			next = c.Others[0]
		}
	}
	if next.Payer == "" {
		n := who{name: person(first.Last, first.First)}
		if len(r.Claims) > 0 {
			n.birth = r.Claims[0].Birth
		} else if b := k.births[n.name]; len(b) == 1 { // the payment files give no birth date
			n.birth = b[0]
		}
		next = k.also(n, first)
	}
	if next.Payer == "" {
		if first.Kind == "medicare" {
			r.share = owed
		}
		return
	}
	if plus(first.On, 0, fresh) > k.end {
		return // it is too early
	}
	x := Found{Kind: "second", No: first.No, Payer: next.Payer, Cents: owed, Valued: true, Repair: true, Do: "Bill " + next.Payer + " with the first insurer's answer"}
	if next.Kind == "medicaid" {
		x.Until = medicaidAfter(r.Day, first.On)
		x.Do += ". Medicaid often pays less than the whole share"
	}
	add(x)
}

// lines looks at the lines of a ride that was paid.
func (k *looker) lines(r *Ride, first *edi.Answer, add func(Found)) {
	// The newest answer of the payer that accepted it counts.
	for _, a := range r.Answers {
		if a.Payer == first.Payer && yes(a) {
			first = a
		}
	}
	var c *edi.Claim
	for _, x := range r.Claims {
		if x.No == first.No && x.Sent <= first.On && x.Order <= 1 {
			c = x
		}
	}
	paidLine := func(code string) bool {
		for _, a := range r.Answers {
			for i := range a.Lines {
				if a.Lines[i].Code == code && !a.Reversal() && allowed(&a.Lines[i]) > 0 {
					return true
				}
			}
		}
		return false
	}
	var prices []int64
	known := false
	if c != nil && first.Kind == "medicare" {
		prices, known = medicarePrice(c)
	}
	at := func(code string) (int64, bool) {
		if known {
			for i, l := range c.Lines {
				if l.Code == code {
					return prices[i], true
				}
			}
		}
		return 0, false
	}
	var low, under, charges int64
	for i := range first.Lines {
		l := &first.Lines[i]
		has := allowed(l)
		if has <= 0 {
			why := ""
			for _, x := range l.Cuts {
				if !plain[x.Code] && !share(x.Code) {
					why = x.Code
				}
			}
			if why == "" || l.Charge <= 0 || paidLine(l.Code) {
				continue
			}
			n := reason(why)
			x := Found{Kind: "partly", No: first.No, Payer: first.Payer, Code: why, Do: n.Do, Repair: n.Fix}
			if p, ok := at(l.Code); ok {
				x.Cents, x.Valued = insurers(min(p, l.Charge)), true
			} else if v := k.usual["part/"+first.Payer+"/"+l.Code]; len(v) >= enough {
				x.Cents, x.Valued = median(v)*l.Charge/1000, true
			}
			switch {
			case !n.Fix:
				x.Time = "no"
			case first.Kind == "medicare":
				x.Until = plus(first.On, 0, medicareAppeal)
			case first.Kind == "medicaid":
				x.Until = plus(first.On, 0, medicaidAppeal)
			}
			add(x)
			continue
		}
		p, ok := at(l.Code)
		if !ok {
			continue
		}
		switch d := p - has; {
		case d <= 2:
		case l.Charge < p: // Medicare pays the lower of its price and the charge
			low += p - l.Charge
			charges += p - l.Charge
			if d > p-l.Charge+2 {
				under += d - (p - l.Charge)
			}
		default:
			under += d
		}
	}
	if low > 0 {
		add(Found{Kind: "low_price", No: first.No, Payer: first.Payer, Cents: insurers(low), Valued: true, Time: "no", Do: "Raise the price list. Medicare pays the lower of its price and yours (42 CFR 414.610(a))"})
	}
	if under > 0 {
		add(Found{Kind: "underpaid", No: first.No, Payer: first.Payer, Cents: insurers(under), Valued: true, Repair: true, Until: plus(first.On, 0, medicareAppeal), Do: "Ask why. A cut for missing cost reports, or a shared ride, would explain it"})
	}
	// A ride with nothing for the miles.
	miles, carried := false, false
	each := func(ls []edi.Line) {
		for _, l := range ls {
			miles = miles || l.Code == "A0425" || l.Code == "A0435" || l.Code == "A0436" || l.Code == "S0215"
			carried = carried || price.Ground(l.Code)
		}
	}
	for _, x := range r.Claims {
		each(x.Lines)
	}
	for _, a := range r.Answers {
		each(paidLines(a))
	}
	if carried && !miles {
		x := Found{Kind: "no_miles", No: first.No, Payer: first.Payer, Repair: true, Do: "Look at the chart for the miles with the patient on board, and send a corrected claim"}
		if c != nil && c.Miles > 0 && first.Kind == "medicare" {
			b, _ := base(c.Lines)
			if p, ok := price.Medicare(c.Day, c.Zip, []price.Line{{Code: b.Code, Units: 1000}, {Code: "A0425", Units: c.Miles}}, strings.ContainsAny(way(b.Mods), "GJ")); ok {
				x.Cents, x.Valued = insurers(p[1]), true
			}
		}
		if first.Kind == "medicare" {
			x.Until = plus(r.Day, medicareYears, 0)
		} else if first.Kind == "medicaid" {
			x.Until = plus(first.On, 0, medicaidAppeal)
		}
		add(x)
	}
}
