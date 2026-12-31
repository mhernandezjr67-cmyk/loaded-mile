// Package fake makes up a year of claim and payment files of an ambulance agency, with
// losses planted in it, and keeps the truth.
package fake

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"loadedmile/checkup/edi"
	"loadedmile/checkup/price"
)

// Truth is what was planted in one ride.
type Truth struct {
	Story string
	Kind  string // the finding that has to be there, or empty
	Cents int64  // -1 when the value can only be estimated
}

// Year is the files and the truth.
type Year struct {
	Files map[string][]byte
	Truth map[string]Truth // by claim number
	Last  string           // the last day of the files
}

type payer struct {
	name, onAnswers, id, kind, filing string
	cut                               int64 // percent of the charge it allows
	days                              int
}

var (
	medicare = payer{"MEDICARE PART B TX", "NOVITAS SOLUTIONS", "T0001", "medicare", "MB", 0, 15}
	medicaid = payer{"TEXAS MEDICAID", "TMHP", "86916", "medicaid", "MC", 28, 21}
	blue     = payer{"BLUE MESA HEALTH", "BLUE MESA HEALTH OF TEXAS", "84980", "commercial", "CI", 71, 26}
	lone     = payer{"LONE OAK LIFE", "LONE OAK LIFE", "60054", "commercial", "CI", 100, 31} // never cuts a price
	quiet    = payer{"PAPERWAYS MUTUAL", "", "99999", "commercial", "CI", 60, 30}            // answers on paper only
	suppl    = payer{"PELICAN SUPPLEMENT", "PELICAN SUPPLEMENT", "77001", "commercial", "CI", 0, 20}
)

var (
	lasts  = strings.Fields("Example Sample Mockwell Testerman Fakenham Pretendly Inventado Trialson Notreal Dummond Fictor Madeup")
	firsts = strings.Fields("Ada Milo Inez Otis Reese Lane Casey Arden Blair Quinn Sage Jules")
	zips   = []string{"77002", "77089", "78701", "75201", "76801", "79401", "73960", "79735"}
	list   = map[string]int64{"A0428": 85000, "A0429": 115000, "A0426": 110000, "A0427": 165000, "A0433": 195000, "A0425": 2200}
)

type ride struct {
	no, member, last, first, birth, zip, code, way string
	day, sent                                      time.Time
	tenths                                         int64
	p                                              payer
	own                                            payer // before the story changes it
	second                                         *payer
	own2                                           *payer // what the patient has, on every ride
	named                                          bool   // the claim names the second insurer
	noMiles                                        bool
	turn                                           int
	lines                                          []edi.Line
	price                                          []int64
}

type out struct {
	r        *rand.Rand
	claims   map[string][]string // by day sent: finished claim loops
	answers  map[string][]string // by payer/day: finished CLP loops
	paid     map[string]int64
	no       map[string]string // by claim number, the day of the newest refusal that can be put right
	y        *Year
	from, to time.Time
	n        int
	now      *ride
	again    *ride // the ride before, when this one is for the same patient
}

// part is what Medicare itself pays of a price.
func part(c int64) int64 { return (c*784 + 500) / 1000 }

func money(c int64) string {
	s := fmt.Sprintf("%d.%02d", c/100, abs(c%100))
	if c < 0 && c > -100 {
		s = "-" + s
	}
	return strings.TrimSuffix(strings.TrimSuffix(s, "00"), ".")
}

func abs(c int64) int64 { return max(c, -c) }

func (o *out) send(x *ride, on time.Time, no, freq string, p payer, order string) {
	var b strings.Builder
	w := func(s string, a ...any) { fmt.Fprintf(&b, s+"~", a...) }
	var charge int64
	for _, l := range x.lines {
		charge += l.Charge
	}
	w("HL*{hl}*1*22*0")
	w("SBR*%s*18*******%s", order, p.filing)
	w("NM1*IL*1*%s*%s****MI*%s", strings.ToUpper(x.last), strings.ToUpper(x.first), x.member)
	w("N3*1 MADE UP ST")
	w("N4*SOMEWHERE*TX*%s", x.zip)
	w("DMG*D8*%s*F", strings.ReplaceAll(x.birth, "-", ""))
	w("NM1*PR*2*%s*****PI*%s", p.name, p.id)
	w("CLM*%s*%s***41:B:%s*Y*A*Y*Y", no, money(charge), freq)
	w("CR1*LB*150**A*DH*%d.%d", x.tenths/10, x.tenths%10)
	w("HI*ABK:R0789")
	w("NM1*PW*2")
	w("N3*5 PICKUP RD")
	w("N4*SOMEWHERE*TX*%s0001", x.zip)
	w("NM1*45*2*MADE UP HOSPITAL")
	w("N3*9 HOSPITAL DR")
	w("N4*SOMEWHERE*TX*77030")
	if x.second != nil && x.named && order == "P" {
		w("SBR*S*18*******%s", x.second.filing)
		w("OI***Y***Y")
		w("NM1*IL*1*%s*%s****MI*S%s", strings.ToUpper(x.last), strings.ToUpper(x.first), x.member)
		w("NM1*PR*2*%s*****PI*%s", x.second.name, x.second.id)
	}
	for i, l := range x.lines {
		w("LX*%d", i+1)
		w("SV1*HC:%s:%s*%s*UN*%s***1**Y", l.Code, x.way, money(l.Charge), units(l.Units))
		w("DTP*472*D8*%s", x.day.Format("20060102"))
	}
	k := on.Format("20060102")
	o.claims[k] = append(o.claims[k], b.String())
}

func units(n int64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%03d", n/1000, n%1000), "0"), ".")
}

// answer writes what a payer said. lines holds for each line what it allowed and the reason
// when that is nothing.
type said struct {
	allowed int64
	why     string // group and code, such as CO*50
}

func (o *out) answer(x *ride, p payer, on time.Time, no, status string, lines []said, share int64, group string, remark, next string, back bool) (paid int64) {
	var b strings.Builder
	sign := int64(1)
	if back {
		sign = -1
	}
	var charge, all int64
	var body strings.Builder
	w := func(s string, a ...any) { fmt.Fprintf(&body, s+"~", a...) }
	for i, l := range x.lines {
		s := lines[i]
		own := s.allowed * share / 100
		cut := int64(0)
		if p.kind == "medicare" {
			cut = (s.allowed - own) * 2 / 100
		}
		got := s.allowed - own - cut
		w("SVC*HC:%s:%s*%s*%s**%s", l.Code, x.way, money(sign*l.Charge), money(sign*got), units(l.Units))
		w("DTM*472*%s", x.day.Format("20060102"))
		switch {
		case s.why != "":
			w("CAS*%s*%s", s.why, money(sign*l.Charge))
		default:
			if l.Charge > s.allowed {
				w("CAS*CO*45*%s", money(sign*(l.Charge-s.allowed)))
			}
			if own > 0 {
				w("CAS*PR*%s*%s", group, money(sign*own))
			}
			if cut > 0 {
				w("CAS*CO*253*%s", money(sign*cut))
			}
		}
		if s.why == "" && o.r.IntN(2) == 0 {
			w("AMT*B6*%s", money(sign*s.allowed))
		}
		if remark != "" && s.why != "" {
			w("LQ*HE*%s", remark)
		}
		charge += l.Charge
		all += own
		paid += got
	}
	o.n++
	filing := p.filing
	if o.r.IntN(4) == 0 {
		filing = "MB" // some payment files say the same for everybody
	}
	fmt.Fprintf(&b, "CLP*%s*%s*%s*%s*%s*%s*%s%07d*41*1~", no, status, money(sign*charge), money(sign*paid), money(sign*all), filing, p.id, o.n)
	fmt.Fprintf(&b, "NM1*QC*1*%s*%s****MI*%s~", strings.ToUpper(x.last), strings.ToUpper(x.first), x.member)
	if next != "" {
		fmt.Fprintf(&b, "NM1*TT*2*%s*****PI*1~", next)
	}
	if remark == "MA130" {
		b.WriteString("MOA***MA130~")
	}
	b.WriteString(body.String())
	if status == "4" && lines[0].why != "CO*29" {
		o.no[x.no] = on.Format(time.DateOnly)
	}
	k := p.onAnswers + "/" + on.Format("20060102")
	o.answers[k] = append(o.answers[k], b.String())
	o.paid[k] += sign * paid
	return paid
}

func (o *out) allow(x *ride, p payer) []said {
	var l []said
	for i, c := range x.lines {
		a := c.Charge * p.cut / 100
		if p.kind == "medicare" {
			a = min(c.Charge, x.price[i])
		}
		l = append(l, said{allowed: a})
	}
	return l
}

func no(x *ride, why string) []said {
	l := make([]said, len(x.lines))
	for i := range l {
		l[i].why = why
	}
	return l
}

// Make makes a year that ends on last. The same seed gives the same year.
func Make(seed uint64, rides int, last time.Time) *Year {
	o := &out{r: rand.New(rand.NewPCG(seed, 7)), claims: map[string][]string{}, answers: map[string][]string{}, paid: map[string]int64{}, no: map[string]string{}, y: &Year{Files: map[string][]byte{}, Truth: map[string]Truth{}, Last: last.Format(time.DateOnly)}, from: last.AddDate(-1, 0, 0), to: last}
	span := int(last.Sub(o.from).Hours()/24) - 120 // the end of the year is for the answers
	for i := 0; i < rides; i++ {
		day := o.from.AddDate(0, 0, o.r.IntN(span))
		o.ride(i, day)
		// Dialysis: there and back on one day, and again two days later.
		if x := o.now; x.way == "RJ" || x.way == "JR" {
			for k := 1; k < 4 && i+1 < rides; k++ {
				i++
				o.again = x
				o.ride(i, day.AddDate(0, 0, k/2*2))
			}
			o.again = nil
		}
	}
	// A few rides so late that nobody can judge them yet.
	for i := range 1 + rides/40 {
		o.young(rides+i, last.AddDate(0, 0, -5-o.r.IntN(12)))
	}
	o.write()
	end := ""
	for k := range o.answers {
		if _, d, _ := strings.Cut(k, "/"); d > end && d <= last.Format("20060102") {
			end = d
		}
	}
	for no, on := range o.no { // a refusal of the last weeks may still be worked on
		t, _ := time.Parse(time.DateOnly, on)
		if o.y.Truth[no].Kind == "denied" && t.AddDate(0, 0, 45).Format("20060102") > end {
			o.y.Truth[no] = Truth{"refused lately", "waiting", 0}
		}
	}
	return o.y
}

func (o *out) one(i int, day time.Time) *ride {
	r := o.r
	x := &ride{no: fmt.Sprintf("PD%06d", 100000+i), member: fmt.Sprintf("M%08d", 10000000+i), last: lasts[r.IntN(len(lasts))] + string(rune('a'+i%26)) + string(rune('a'+i/26%26)), first: firsts[r.IntN(len(firsts))], birth: time.Date(1935+r.IntN(60), time.Month(1+r.IntN(12)), 1+r.IntN(28), 0, 0, 0, 0, time.UTC).Format(time.DateOnly),
		zip: zips[r.IntN(len(zips))], day: day, tenths: 10 + r.Int64N(320)}
	x.code = []string{"A0429", "A0429", "A0427", "A0427", "A0428", "A0428", "A0426", "A0433"}[r.IntN(8)]
	x.way = map[bool]string{true: []string{"HN", "NH", "RJ", "JR"}[r.IntN(4)], false: []string{"RH", "SH", "NH"}[r.IntN(3)]}[x.code == "A0428"]
	x.p = []payer{medicare, medicare, medicare, medicaid, blue, blue, lone}[r.IntN(7)]
	if b := o.again; b != nil { // the same patient the other way
		x.member, x.last, x.first, x.birth, x.code, x.p = b.member, b.last, b.first, b.birth, b.code, b.own
		x.way = map[bool]string{true: "JR", false: "RJ"}[i%2 == b.turn%2 == (b.way == "JR")]
	}
	x.turn, x.own = i, x.p
	x.sent = day.AddDate(0, 0, 2+r.IntN(9))
	if r.IntN(8) == 0 {
		x.sent = day.AddDate(0, 0, 31+r.IntN(20))
	}
	if y := r.IntN(3) > 0; o.again == nil && x.p.kind == "medicare" && y || o.again != nil && o.again.own2 != nil {
		x.second, x.own2, x.named = &suppl, &suppl, true
	}
	x.fill()
	o.now = x
	return x
}

// has gives the patient this second insurer or none. One who has another is somebody else then,
// as nobody has a second insurer on one ride and none on the next.
func (x *ride) has(p *payer) {
	if x.own2 != p {
		x.last += "x"
		x.member += "0"
	}
	x.second, x.own2 = p, p
}

func (x *ride) fill() {
	miles := x.tenths * 100
	x.lines = []edi.Line{{Code: x.code, Units: 1000, Charge: list[x.code]}}
	if !x.noMiles {
		x.lines = append(x.lines, edi.Line{Code: "A0425", Units: miles, Charge: (list["A0425"]*miles + 500) / 1000})
	}
	var ls []price.Line
	for _, l := range x.lines {
		ls = append(ls, price.Line{Code: l.Code, Units: l.Units})
	}
	p, ok := price.Medicare(x.day.Format(time.DateOnly), x.zip, ls, strings.Contains(x.way, "J"))
	if !ok {
		panic("no price for " + x.day.String() + x.zip + x.code)
	}
	x.price = p
}

var refusals = []struct{ why, remark string }{{"CO*50", ""}, {"CO*16", "MA130"}, {"CO*252", "M127"}, {"CO*197", ""}, {"PR*27", ""}, {"PR*31", ""}, {"CO*109", ""}, {"CO*22", ""}, {"PR*204", ""}}

func (o *out) ride(i int, day time.Time) {
	r := o.r
	x := o.one(i, day)
	at := func(t time.Time, days int) time.Time { return t.AddDate(0, 0, days+r.IntN(4)) }
	back := at(x.sent, x.p.days)
	worth := int64(-1)
	if x.p.kind == "medicare" {
		worth = 0
		for i, l := range x.lines {
			worth += min(l.Charge, x.price[i])
		}
		worth = part(worth)
	}
	truth := func(story, kind string, cents int64) { o.y.Truth[x.no] = Truth{story, kind, cents} }
	// Medicare pays the lower of its price and the charge, so a low list costs money each time.
	lowBy := func() (n int64) {
		if x.p.kind == "medicare" {
			for i, l := range x.lines {
				n += max(0, x.price[i]-l.Charge)
			}
		}
		return n
	}
	paid := func(story string) {
		if n := lowBy(); n > 2 {
			truth(story, "low_price", part(n))
		} else {
			truth(story, "", 0)
		}
	}
	share := func(on time.Time, num string, next string) {
		o.answer(x, x.p, on, num, map[bool]string{true: "19", false: "1"}[next != ""], o.allow(x, x.p), map[string]int64{"medicare": 20, "commercial": 15}[x.p.kind], "2", "", next, false)
	}
	// The second insurer pays what the first one left.
	rest := func(on time.Time) {
		var l []said
		for _, a := range o.allow(x, x.p) {
			l = append(l, said{allowed: a.allowed * 20 / 100})
		}
		o.answer(x, suppl, on, x.no, "2", l, 0, "", "", "", false)
	}
	first := func(story string) {
		if x.second != nil {
			share(back, x.no, suppl.name)
			rest(at(back, 12))
		} else {
			share(back, x.no, "")
		}
		paid(story)
	}
	why := refusals[r.IntN(len(refusals))]
	o0 := func() { o.send(x, x.sent, x.no, "1", x.p, "P") }
	switch n := r.IntN(100); {
	case n < 52:
		o0()
		first("paid at once")
	case n < 56: // all of it went to the deductible
		x.has(nil)
		o0()
		o.answer(x, x.p, back, x.no, "1", o.allow(x, x.p), 100, "1", "", "", false)
		paid("deductible")
	case n < 64:
		o0()
		o.answer(x, x.p, back, x.no, "4", no(x, why.why), 0, "", why.remark, "", false)
		truth("refused and dropped "+why.why, "denied", worth)
	case n < 66 && !x.day.AddDate(0, 0, 150).After(o.to):
		x.sent = x.day.AddDate(0, 0, 100)
		o0()
		o.answer(x, x.p, at(x.sent, x.p.days), x.no, "4", no(x, "CO*29"), 0, "", "", "", false)
		truth("too late", "denied", worth)
	case n < 66:
		o0()
		first("paid at once")
	case n < 73: // refused, corrected under the same or a new number, paid
		x.has(nil)
		o0()
		o.answer(x, x.p, back, x.no, "4", no(x, why.why), 0, "", why.remark, "", false)
		again, num := at(back, 9), x.no
		if r.IntN(2) == 0 {
			num = x.no + "B"
		}
		o.send(x, again, num, "7", x.p, "P")
		share(at(again, x.p.days), num, "")
		paid("won at the second try")
	case n < 76: // refused twice, the second time as a double
		o0()
		o.answer(x, x.p, back, x.no, "4", no(x, why.why), 0, "", why.remark, "", false)
		again := at(back, 9)
		o.send(x, again, x.no, "1", x.p, "P")
		o.answer(x, x.p, at(again, x.p.days), x.no, "4", no(x, "CO*18"), 0, "", "", "", false)
		truth("sent again without a change "+why.why, "denied", worth)
	case n < 80:
		o0()
		truth("never answered", "silent", worth)
	case n < 84:
		x.p = medicare
		if x.named = r.IntN(2) == 0; x.named {
			x.has(&suppl)
			x.own = medicare
		} else {
			x.has(nil)
		}
		o0()
		share(at(x.sent, x.p.days), x.no, "")
		var left int64
		for i, l := range x.lines {
			left += min(l.Charge, x.price[i]) * 20 / 100
		}
		if x.named {
			truth("second insurer forgotten", "second", left)
		} else {
			paid("only the patient owes the rest")
		}
	case n < 87: // the miles were refused, the ride paid
		x.has(nil)
		o0()
		l := o.allow(x, x.p)
		l[1] = said{why: "CO*16"}
		o.answer(x, x.p, back, x.no, "1", l, 0, "", "N56", "", false)
		c := int64(-1)
		if x.p.kind == "medicare" {
			c = part(min(x.price[1], x.lines[1].Charge))
		}
		truth("miles refused", "partly", c)
	case n < 90:
		x.p = medicare
		x.has(nil)
		x.fill()
		o0()
		l := o.allow(x, x.p)
		under := int64(0)
		for i := range l {
			a := l[i].allowed * 88 / 100
			under += l[i].allowed - a
			l[i].allowed = a
		}
		o.answer(x, x.p, at(x.sent, 15), x.no, "1", l, 20, "2", "", "", false)
		truth("paid below the price", "underpaid", part(under))
	case n < 93:
		x.noMiles = true
		x.has(nil)
		x.p = medicare
		full := x.price[1]
		x.fill()
		o0()
		share(back, x.no, "")
		truth("miles never billed", "no_miles", part(full))
	case n < 95:
		x.has(nil)
		o0()
		share(back, x.no, "")
		got := o.answer(x, x.p, at(back, 25), x.no, "1", o.allow(x, x.p), map[string]int64{"medicare": 20, "commercial": 15}[x.p.kind], "2", "", "", false)
		truth("paid twice", "twice", got)
	case n < 97: // taken back and paid again with another amount, which is no double payment
		x.has(nil)
		o0()
		pct := map[string]int64{"medicare": 20, "commercial": 15}[x.p.kind]
		share(back, x.no, "")
		later := at(back, 30)
		o.answer(x, x.p, later, x.no, "22", o.allow(x, x.p), pct, "2", "", "", true)
		l := o.allow(x, x.p)
		o.answer(x, x.p, later, x.no, "1", l, pct, "2", "", "", false)
		paid("corrected by the payer")
	case n < 98: // taken back for good
		x.has(nil)
		o0()
		pct := map[string]int64{"medicare": 20, "commercial": 15}[x.p.kind]
		share(back, x.no, "")
		later := at(back, 30)
		o.answer(x, x.p, later, x.no, "22", o.allow(x, x.p), pct, "2", "", "", true)
		o.answer(x, x.p, later, x.no, "4", no(x, "CO*50"), 0, "", "", "", false)
		truth("taken back", "denied", worth)
	default:
		x.p = quiet
		x.has(nil)
		o0()
		truth("answered on paper", "unseen", 0)
	}
}

func (o *out) young(i int, day time.Time) {
	x := o.one(i, day)
	x.sent = day.AddDate(0, 0, 1)
	x.has(nil)
	o.send(x, x.sent, x.no, "1", x.p, "P")
	o.y.Truth[x.no] = Truth{"too new", "waiting", 0}
}

// write puts the claims of a week into one file and the answers of a payer's day into
// another, each in the manner of a different program.
func (o *out) write() {
	n := 0
	frame := func(sender, gs, st, ver, body string, segs int, on string) string {
		n++
		el, end := "*", "~"
		switch n % 4 {
		case 1:
			end = "~\n"
		case 2:
			end = "~\r\n"
		}
		s := fmt.Sprintf("ISA*00*          *00*          *ZZ*%-15s*ZZ*%-15s*%s*0800*^*00501*%09d*0*T*:~GS*%s*%s*R*%s*0800*%d*X*%s~ST*%s*0001%s~%sSE*%d*0001~GE*1*%d~IEA*1*%09d~", sender, "RECEIVER", on[2:], n, gs, sender, on, n, ver, st, map[bool]string{true: "*" + ver, false: ""}[st == "837"], body, segs+2, n, n)
		s = strings.ReplaceAll(s, "~", end)
		if n%5 == 0 { // another separator, as some clearinghouses use
			s = strings.ReplaceAll(s, el, "|")
		}
		if n%7 == 3 { // broken after 80 letters
			t := s
			s = ""
			for len(t) > 80 {
				s, t = s+t[:80]+"\r\n", t[80:]
			}
			s += t
		}
		return s
	}
	weeks := map[string][]string{}
	for _, d := range slices.Sorted(maps.Keys(o.claims)) {
		if d <= o.to.Format("20060102") {
			weeks[d] = o.claims[d]
		}
	}
	for _, d := range slices.Sorted(maps.Keys(weeks)) {
		body := "BHT*0019*00*1*" + d + "*0800*CH~NM1*41*2*PALO DURO EMS*****46*1~NM1*40*2*CLEARING*****46*2~HL*1**20*1~NM1*85*2*PALO DURO EMS (MADE UP)*****XX*9000000015~N3*1 STATION RD~N4*SOMEWHERE*TX*770020001~REF*EI*001234567~"
		for i, c := range weeks[d] {
			body += strings.Replace(c, "{hl}", fmt.Sprint(i+2), 1)
		}
		o.y.Files["claims-"+d+".txt"] = []byte(frame("PALODURO", "HC", "837", "005010X222A1", body, strings.Count(body, "~"), d))
	}
	for _, k := range slices.Sorted(maps.Keys(o.answers)) {
		p, d, _ := strings.Cut(k, "/")
		if d > o.to.Format("20060102") {
			continue
		}
		body := fmt.Sprintf("BPR*I*%s*C*ACH*CCP*01*1*DA*1*1**01*1*DA*1*%s~TRN*1*%s%s*1~DTM*405*%s~N1*PR*%s~N3*1 PAYER WAY~N4*SOMEWHERE*TX*77001~N1*PE*PALO DURO EMS*XX*9000000015~LX*1~", money(o.paid[k]), d, p[:3], d, d, p)
		body += strings.Join(o.answers[k], "")
		o.y.Files["era-"+strings.ReplaceAll(strings.ToLower(p), " ", "-")+"-"+d+".835"] = []byte(frame(p[:min(15, len(p))], "HP", "835", "005010X221A1", body, strings.Count(body, "~"), d))
	}
}
