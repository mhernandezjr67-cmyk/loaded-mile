package world

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"

	"loadedmile/app/parts"
	"loadedmile/claims/x12"
	"loadedmile/rulebook"
)

// This file is the payers and the bank. Payers decide from the claim file they
// got, by rules of their own, and write their own payment files.

type claim struct {
	ID, Freq, OA, Member, Last, First, Day, NPI string
	Lines                                       []svc
	Cents                                       int64
	Original                                    string // payer's number of the claim it replaces
}

type svc struct {
	Code, Mods, ID string
	Tenths         int64
	Cents          int64
}

func money(s string) int64 {
	whole, part, _ := strings.Cut(s, ".")
	var n, c int64
	fmt.Sscan(whole, &n)             //nolint:errcheck // checked against the total below
	fmt.Sscan((part + "00")[:2], &c) //nolint:errcheck // the same
	return n*100 + c
}

// sentClaim finds a claim in the files that just came in, or in one already read.
func (w *World) sentClaim(copies map[string]string, id string) (claim, bool) {
	if r, ok := w.byClaim[id]; ok && len(copies) == 0 {
		return r.c, true
	}
	for name, path := range copies {
		if path == "" {
			continue
		}
		copies[name] = "" // read each file once
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		f, err := x12.Parse(body)
		if err != nil {
			continue // cut short; the clearinghouse refused it too
		}
		for _, set := range f.Transactions() {
			c := claim{Freq: "1"}
			where := ""
			for _, s := range set.Segments {
				switch s.At(0) {
				case "NM1":
					where = s.At(1)
					switch {
					case where == "IL" && c.Member == "":
						c.Last, c.First, c.Member = s.At(3), s.At(4), s.At(9)
					case where == "PR" && c.OA == "":
						c.OA = s.At(9)
					case where == "85":
						c.NPI = s.At(9)
					}
				case "HI":
					for i := 1; i < 13; i++ {
						if _, code, ok := strings.Cut(s.At(i), ":"); ok && slices.Contains([]string{"S7991", "J969", "T07", "S9991"}, code) {
							w.Problems = append(w.Problems, "a claim went out with "+code+", which is only a heading in the code book")
						}
					}
				case "CLM":
					c.ID, c.Cents = s.At(1), money(s.At(2))
					if p := strings.Split(s.At(5), ":"); len(p) == 3 {
						c.Freq = p[2]
					}
				case "REF":
					if s.At(1) == "F8" {
						c.Original = s.At(2)
					} else if s.At(1) == "6R" && len(c.Lines) > 0 {
						c.Lines[len(c.Lines)-1].ID = s.At(2)
					}
				case "SV1":
					code := strings.SplitN(s.At(1), ":", 3)
					l := svc{Code: code[1], Cents: money(s.At(2)), Tenths: money(s.At(4)) / 10}
					if len(code) > 2 {
						l.Mods = code[2]
					}
					c.Lines = append(c.Lines, l)
				case "DTP":
					if s.At(1) == "472" {
						c.Day = s.At(3)[:4] + "-" + s.At(3)[4:6] + "-" + s.At(3)[6:]
					}
				}
			}
			w.byClaim[c.ID] = claimRef{c: c}
		}
	}
	r, ok := w.byClaim[id]
	return r.c, ok
}

func (w *World) find(c claim) *Truth {
	k := key(c.OA, c.Member, c.Day)
	if t := w.byKey[k]; t != nil {
		return t
	}
	leg := "0"
	if len(c.Lines) > 0 && strings.HasPrefix(c.Lines[0].Mods, "J") {
		leg = "1"
	}
	return w.byKey[k+leg]
}

// take is a payer's front door saying yes. A second yes for the same trip is
// proper only after the payer said no to the first claim, or as a replacement.
func (w *World) take(t *Truth, c claim) {
	for _, old := range t.Taken {
		if old.ClaimID == c.ID {
			return // the same news in another report
		}
	}
	for _, old := range t.Taken {
		if old.OA == c.OA && c.Freq != "7" && t.decided[c.OA] == 0 {
			w.Problems = append(w.Problems, fmt.Sprintf("trip %s was billed twice to %s: %s and %s", t.TripID, c.OA, old.ClaimID, c.ID))
		}
		if old.OA == c.OA && t.PayerPaid[c.OA] > 0 && !(t.changed && c.OA != t.first() && c.Freq == "7" && c.Original != "") {
			w.Problems = append(w.Problems, fmt.Sprintf("trip %s was billed to %s again after it had paid", t.TripID, c.OA))
		}
	}
	if t.late(c, w.today()) {
		w.Problems = append(w.Problems, fmt.Sprintf("trip %s: Texas Medicaid was given on %s, and its claim came only on %s", t.TripID, t.Added, w.today()))
	}
	t.Taken = append(t.Taken, Taken{OA: c.OA, ClaimID: c.ID, Frequency: c.Freq, Cents: c.Cents, On: w.today()})
	w.byClaim[c.ID] = claimRef{t: t, oa: c.OA, c: c}
	wait := 12 + w.r.IntN(8)
	if c.OA == t.first() {
		if t.Payer == "silent" {
			return
		}
		if t.Payer == "very_late" { // the office has given up by then
			wait = 190
		}
		w.later(wait, func() { w.decide(t, c) })
		return
	}
	if t.Second == "silent" || t.Second == "itself_silent" {
		return
	}
	w.later(wait, func() { w.decideSecond(t, c) })
}

// late says whether a claim came after the state's last day for it.
func (t *Truth) late(c claim, today string) bool {
	if t.Added == "" || c.OA != t.Hidden.OA || c.Freq == "7" {
		return false
	}
	return at(t.Added).AddDate(0, 0, 95+3).Format("2006-01-02") < today || at(t.Day).AddDate(1, 0, 0).Format("2006-01-02") < today // three days for a weekend
}

func (t *Truth) first() string {
	if len(t.Covers) > 0 {
		return t.Covers[0].OA
	}
	if t.Hidden != nil {
		return t.Hidden.OA
	}
	return ""
}

// answer is one claim's place in a payment file.
type answer struct {
	t      *Truth
	c      claim
	status string
	icn    string
	paid   int64
	lines  []answerLine
	share  int64
	denied bool
	day    []part // when the claim carried several rides, what each of them got
}

type answerLine struct {
	s    svc
	paid int64
	adj  []adj
}

type adj struct {
	group, reason string
	cents         int64
}

// adds adds up an answer that was priced and not sent.
func (a answer) adds() (n int64) {
	for _, l := range a.lines {
		n += l.paid
	}
	return
}

func (w *World) newICN(oa string) string {
	w.icn++
	return fmt.Sprintf("%s9%09d", oa[4:], w.icn)
}

func (w *World) say(t *Truth, c claim, a answer) {
	a.t, a.c = t, c
	if a.icn == "" {
		a.icn = w.newICN(c.OA)
	}
	w.byICN[a.icn] = t
	a.paid = 0
	for _, l := range a.lines {
		a.paid += l.paid
	}
	t.decided[c.OA]++
	k := c.OA + "|" + t.Agency
	w.answers[k] = append(w.answers[k], a)
}

func (w *World) deny(t *Truth, c claim, group, code string) {
	a := answer{status: "4"}
	for _, l := range c.Lines {
		a.lines = append(a.lines, answerLine{s: l, adj: []adj{{group, code, l.Cents}}})
	}
	w.say(t, c, a)
}

// decide is the first payer's decision on a claim.
func (w *World) decide(t *Truth, c claim) {
	if c.OA == oaStar && t.Emergency && !strings.Contains(c.Lines[0].Mods, "ET") {
		w.Problems = append(w.Problems, fmt.Sprintf("trip %s: a Texas Medicaid plan got an emergency without the mark ET, and denies it as a planned ride", t.TripID))
	}
	before := t.decided[c.OA]
	if before == 0 {
		switch t.Payer {
		case "necessity", "necessity_upheld":
			w.deny(t, c, "CO", "50")
			return
		case "new_number":
			w.deny(t, c, "CO", "31")
			for i := range w.house.Members { // from now on its front door knows the new number too
				if m := &w.house.Members[i]; m.PayerID == c.OA && m.MemberID == t.Covers[0].Old {
					m.MemberID = t.Covers[0].Number
				}
			}
			return
		case "no_auth":
			w.deny(t, c, "CO", "197")
			return
		case "records":
			w.deny(t, c, "CO", "252")
			return
		case "not_covered":
			if c.OA == oaMedicaid || c.OA == oaStar { // its patients never owe for this
				w.deny(t, c, "CO", "204")
			} else {
				w.deny(t, c, "PR", "204")
			}
			return
		case "ended":
			w.deny(t, c, "PR", "27")
			return
		}
	}
	first := w.price(t, c, 0)
	switch {
	case before == 0 && t.Payer == "short":
		low := w.price(t, c, -20)
		w.say(t, c, low)
		return // the rest comes if the agency asks for it
	case before == 0 && t.Payer == "takeback":
		high := w.price(t, c, 10)
		w.say(t, c, high)
		w.after(t, c, high)
		icn := fmt.Sprintf("%s9%09d", c.OA[4:], w.icn)
		w.later(55, func() { w.reverse(t, c, high, icn, first) })
		return
	case before == 0 && t.Payer == "taken_back":
		w.say(t, c, first)
		icn := fmt.Sprintf("%s9%09d", c.OA[4:], w.icn)
		w.later(9, func() {
			no := answer{}
			for _, l := range c.Lines {
				no.lines = append(no.lines, answerLine{s: l, adj: []adj{{"CO", "50", l.Cents}}})
			}
			no.denied = true
			w.reverse(t, c, first, icn, no)
		})
	case before == 0 && t.Payer == "twice":
		w.say(t, c, first)
		w.later(20, func() { w.say(t, c, first) })
	case before == 0 && t.Payer == "crossed": // pays twice, and keeps the second one back although our refund is on its way
		w.say(t, c, first)
		w.later(20, func() {
			again := first
			again.icn = w.newICN(c.OA)
			w.say(t, c, again)
			t.cross = func(cents int64) { w.keepBack(t, c, again.icn, cents) }
		})
	case before == 0 && t.Payer == "helps_itself": // pays twice, then takes the second one out of its next check
		w.say(t, c, first)
		w.later(20, func() {
			again := first
			again.icn = w.newICN(c.OA)
			w.say(t, c, again)
			w.later(1, func() { w.keepBack(t, c, again.icn, first.adds()) })
		})
	case before == 0 && t.Payer == "keeps_wrongly": // pays once, and takes it out of a later check by mistake
		first.icn = w.newICN(c.OA)
		w.say(t, c, first)
		w.later(30, func() { w.keepBack(t, c, first.icn, first.adds()) })
	default:
		w.say(t, c, first)
	}
	w.after(t, c, first)
}

// kept is money a payer keeps back from a check for other claims. Below zero it
// gives such money back.
type kept struct {
	t     *Truth
	ref   string
	cents int64
	wait  int
}

func (w *World) keepBack(t *Truth, c claim, icn string, cents int64) {
	if cents == 0 {
		return
	}
	k := c.OA + "|" + t.Agency
	x := &kept{t: t, ref: icn + " " + c.ID, cents: cents}
	w.keeps[k] = append(w.keeps[k], x)
	if cents < 0 { // with no other claims to pay, it sends the money by itself
		w.later(14, func() {
			if slices.Contains(w.keeps[k], x) && w.answers[k] == nil {
				w.answers[k] = []answer{}
			}
		})
	}
}

// keep picks what a payer takes out of this check. It never takes more than the
// check holds, nor money that has come back to it as a refund.
func (w *World) keep(k string, total int64) (now []*kept) {
	rest := []*kept{}
	for _, x := range w.keeps[k] {
		switch x.wait++; {
		case x.cents > 0 && x.t.Refunded > 0 && x.t.Payer != "crossed":
		case x.cents <= total && x.cents <= x.t.PayerPaid[strings.Split(k, "|")[0]]:
			total -= x.cents
			now = append(now, x)
		default:
			rest = append(rest, x)
		}
	}
	w.keeps[k] = rest
	return now
}

// after passes a paid claim on to the second payer when the first one does that itself.
func (w *World) after(t *Truth, c claim, a answer) {
	t.share[c.OA] = a.share
	if a.status != "19" {
		return
	}
	d := c
	d.OA, d.Member, d.Last = t.Covers[1].OA, t.Covers[1].Number, t.Person.Last
	if t.Second == "itself_silent" {
		return // it got lost on the way
	}
	w.later(6, func() { w.decideSecond(t, d) })
}

func (w *World) reverse(t *Truth, c claim, old answer, icn string, now answer) {
	back, was := answer{status: "22", icn: icn}, c
	if old.c.ID != "" { // a payer takes back under the number of the claim it had paid
		was = old.c
	}
	for _, l := range old.lines {
		x := answerLine{s: l.s, paid: -l.paid}
		x.s.Cents = -l.s.Cents
		for _, j := range l.adj {
			x.adj = append(x.adj, adj{j.group, j.reason, -j.cents})
		}
		back.lines = append(back.lines, x)
	}
	w.say(t, was, back)
	t.changed = true
	if now.status == "" || now.status == "19" {
		now.status = "1"
	}
	if now.denied {
		now.status = "4"
	}
	w.say(t, c, now)
}

// price works out what a first payer owes. off changes the allowed amount by so
// many percent, for payers that pay too little or too much.
func (w *World) price(t *Truth, c claim, off int64) answer {
	a := answer{status: "1"}
	if strings.HasPrefix(t.Second, "itself") && len(t.Covers) > 1 && c.OA == oaMedicare {
		a.status = "19" // processed as first payer and passed on
	}
	allowed := make([]int64, len(c.Lines))
	pct := map[string]int64{oaCommercial: 6000, oaUnion: 7000, oaStar: 5500}[c.OA]
	fees := map[string]int64{}
	if pct == 0 {
		fees = w.fees(t, c)
	}
	for i, l := range c.Lines {
		if pct > 0 {
			allowed[i] = (l.Cents*pct + 5000) / 10000
		} else {
			fee := fees[l.Code]
			if c.OA == oaAdvantage { // its contract says Medicare's price and a tenth more
				fee = (fee*11000 + 5000) / 10000
			}
			allowed[i] = min(fee, l.Cents)
		}
		if off != 0 {
			allowed[i] = min(allowed[i]*(100+off)/100, l.Cents)
		}
	}
	ded := int64(0)
	if t.N%9 == 0 && (c.OA == oaMedicare || c.OA == oaCommercial) {
		ded = 7500
	}
	for i, l := range c.Lines {
		x := answerLine{s: l}
		if cut := l.Cents - allowed[i]; cut > 0 {
			x.adj = append(x.adj, adj{"CO", "45", cut})
		}
		left := allowed[i]
		switch c.OA {
		case oaMedicare, oaCommercial, oaUnion:
			d := min(ded, left)
			ded -= d
			left -= d
			coins := (left*2000 + 5000) / 10000
			left -= coins
			if d > 0 {
				x.adj = append(x.adj, adj{"PR", "1", d})
			}
			if coins > 0 {
				x.adj = append(x.adj, adj{"PR", "2", coins})
			}
			a.share += d + coins
			if c.OA == oaMedicare {
				if seq := (left*200 + 5000) / 10000; seq > 0 {
					x.adj = append(x.adj, adj{"CO", "253", seq})
					left -= seq
				}
			}
		case oaAdvantage:
			if i == 0 {
				copay := min(int64(15000), left)
				x.adj = append(x.adj, adj{"PR", "3", copay})
				a.share += copay
				left -= copay
			}
		}
		x.paid = left
		a.lines = append(a.lines, x)
	}
	return a
}

// fees are the published Medicare and Texas Medicaid prices.
func (w *World) fees(t *Truth, c claim) map[string]int64 {
	payer := rulebook.Medicare
	if c.OA == oaMedicaid {
		payer = "texas_medicaid"
	}
	miles := rulebook.Miles(0)
	charges := map[string]int64{}
	for _, l := range c.Lines {
		charges[l.Code] = l.Cents
		if l.Code == "A0425" {
			n := l.Tenths
			if c.OA == oaMedicaid { // counts whole miles; Medicare's claim before it may show tenths
				n = (n + 9) / 10 * 10
			}
			miles, _ = rulebook.ParseMiles(fmt.Sprintf("%d.%d", n/10, n%10))
		}
	}
	if t.Died { // the basic rate, whatever the crew did
		one := rulebook.Miles(0)
		one, _ = rulebook.ParseMiles("1.0")
		miles = max(miles, one)
	}
	doses, none := 0, []string{}
	letter := func(k string) string { return parts.PlaceLetter(k) }
	ans := w.book.Ask(rulebook.Request{Question: "claim", Payer: payer, AgencyID: t.Agency, TripID: t.TripID, TripDate: rulebook.Date(t.Day), Trip: rulebook.Trip{Vehicle: "ground", EmergencyResponse: ptr(t.Emergency), EmergencyCondition: ptr(t.Emergency),
		ALSIntervention: ptr(t.ALS && !t.Died), ALSAssessment: ptr(false), IVMedicationDoses: &doses, ALS2Procedures: &none, SpecialtyCare: ptr(false), Origin: letter(t.From.Kind), Destination: letter(t.To.Kind), NearestAppropriate: ptr(true), LoadedMiles: &miles, ESRD: ptr(t.Dx == "N18.6"),
		PatientsHome: ptr(true), SNFPartAStay: ptr(false), HospitalInpatient: ptr(false), PatientsOnBoard: 1, PickupZip: t.From.Address.Zip, ChargesCents: charges, CMSDataPenalty: ptr(false), InstitutionBased: ptr(false), Repetitive: ptr(t.Kind == "dialysis"), Signature: &rulebook.Signature{Signer: "patient"}}})
	out := map[string]int64{}
	if p := ans.Parts["price"]; p != nil {
		raw, _ := json.Marshal(p.Result["lines"])
		var lines []rulebook.Line
		if json.Unmarshal(raw, &lines) == nil {
			for _, l := range lines {
				out[l.HCPCS] = l.FeeScheduleCents
			}
		}
	}
	if t.Died && !slices.ContainsFunc(c.Lines, func(l svc) bool { return l.Code == "A0425" }) {
		delete(out, "A0425")
	}
	if len(out) != len(c.Lines) {
		w.Problems = append(w.Problems, fmt.Sprintf("the made-up payer has no price for trip %s: %v", t.TripID, ans.Why))
	}
	return out
}

// decideSecond is the second payer's decision: it looks only at what the first
// one left to the patient.
func (w *World) decideSecond(t *Truth, c claim) {
	if c.Freq == "7" && t.Refunded > 0 {
		return // the money it wanted back has come by itself
	}
	if t.decided[c.OA] == 0 && (t.Second == "deny" || t.Second == "itself_deny") { // and pays when somebody explains
		w.deny(t, c, "CO", "50")
		return
	}
	if t.Payer == "not_covered" { // the first one paid nothing, so this is a claim like any other
		if c.OA == oaMedicaid {
			w.say(t, c, w.price(t, c, 0))
		} else { // a supplement follows what Medicare decided
			w.deny(t, c, "PR", "204")
		}
		return
	}
	a := answer{status: "2"}
	was := w.price(t, claimAs(c, t.first()), 0)
	if t.Payer == "takeback" && !t.changed {
		was = w.price(t, claimAs(c, t.first()), 10)
	}
	for i, l := range c.Lines {
		x := answerLine{s: l}
		var ded, share int64
		for _, j := range was.lines[i].adj {
			if j.group == "PR" {
				share += j.cents
				if j.reason == "1" {
					ded += j.cents
				}
			}
		}
		if n := l.Cents - share; n > 0 {
			x.adj = append(x.adj, adj{"OA", "23", n})
		}
		if c.OA == oaMedicaid { // pays half and calls the rest settled
			x.paid = share / 2
			if rest := share - x.paid; rest > 0 {
				x.adj = append(x.adj, adj{"CO", "45", rest})
			}
		} else { // the supplement leaves the deductible to the patient
			x.paid = share - ded
			if ded > 0 {
				x.adj = append(x.adj, adj{"PR", "1", ded})
				a.share += ded
			}
		}
		a.lines = append(a.lines, x)
	}
	t.share[c.OA] = a.share
	a.icn = w.newICN(c.OA)
	if old := t.second; old != nil && c.Freq == "7" { // it takes the old payment back and pays by the new numbers
		w.reverse(t, c, *old, old.icn, a)
	} else {
		w.say(t, c, a)
	}
	a.c = c
	t.second = &a
}

func claimAs(c claim, oa string) claim { c.OA = oa; return c }

// ---- payment files and the bank ----

func dollars(c int64) string {
	s := ""
	if c < 0 {
		s, c = "-", -c
	}
	if c%100 == 0 {
		return fmt.Sprintf("%s%d", s, c/100)
	}
	return fmt.Sprintf("%s%d.%02d", s, c/100, c%100)
}

// pay writes one payment file for each payer and agency that has answers today.
func (w *World) pay() error {
	keys := []string{}
	for k := range w.answers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		oa, agency, _ := strings.Cut(k, "|")
		list := w.answers[k]
		if len(list) == 0 && !slices.ContainsFunc(w.keeps[k], func(x *kept) bool { return x.cents < 0 }) {
			delete(w.answers, k)
			continue
		}
		var total, interest int64
		trouble, again := "", false
		for _, a := range list {
			total += a.paid
			if a.t.Payer == "interest" && a.paid > 0 && oa == a.t.first() {
				interest += 137 + int64(a.t.N%200)
			}
			if a.t.DepositTrouble != "" && a.paid > 0 {
				trouble = a.t.DepositTrouble
			}
			again = again || a.t.Payer == "resent" && oa == a.t.first()
		}
		if total+interest < 0 {
			// A payer never sends a bill. It waits until it owes more than it takes
			// back, and after six weeks without other claims it lets the money go.
			if w.held[k]++; w.held[k] < 42 {
				w.later(1, func() {})
				continue
			}
			drop := map[*Truth]bool{}
			for _, a := range list {
				if a.status == "22" {
					drop[a.t] = true
				}
			}
			w.answers[k] = slices.DeleteFunc(list, func(a answer) bool { return drop[a.t] })
			delete(w.held, k)
			w.LetGo++
			w.later(1, func() {})
			continue
		}
		delete(w.answers, k)
		delete(w.held, k)
		w.trace++
		keeps := w.keep(k, total+interest)
		for _, x := range keeps {
			total -= x.cents
			x.t.PayerPaid[oa] -= x.cents
			w.KeptBack++
		}
		c := &Check{OA: oa, Agency: agency, Trace: fmt.Sprintf("%s%07d", oa[4:], w.trace), Date: w.today(), Cents: total + interest, Interest: interest, Claims: len(list)}
		w.Checks = append(w.Checks, c)
		body := w.remit(c, list, keeps)
		name := fmt.Sprintf("835_%s_%s_%s.835", oa, agency, c.Trace)
		if paper := oa == oaUnion && agency == "BAY"; paper { // this plan sends its notices and checks by mail
			w.later(2, func() { w.typed[agency] = append(w.typed[agency], typed{Name: name, body: body}) })
			again = false
			if c.Cents > 0 {
				trouble = "paper"
			}
		} else if err := w.clearing.Drop(name, body); err != nil {
			return err
		}
		if again { // the same file arrives a second time under another name
			w.later(3, func() { w.clearing.Drop(strings.Replace(name, "835_", "835_COPY_", 1), body) }) //nolint:errcheck // a lost copy is no loss
		}
		for _, a := range list {
			if len(a.day) == 0 {
				a.t.PayerPaid[oa] += a.paid
			}
			for _, p := range a.day {
				p.t.PayerPaid[oa] += p.paid
			}
		}
		if c.Cents == 0 {
			continue
		}
		d := Deposit{DepositID: "DEP" + c.Trace, AgencyID: agency, AmountCents: c.Cents, Trace: c.Trace}
		if trouble == "paper" {
			w.drawer(d)
			continue
		}
		days := 1
		if trouble == "late" {
			days = 11
		}
		w.later(days, func() {
			x := d
			x.Date = w.today()
			if trouble == "wrong" || trouble == "two_lines" {
				x.AmountCents = max(0, d.AmountCents-1000)
			}
			w.bank(x)
		})
		if trouble == "wrong" {
			w.later(16, func() { x := d; x.Date = w.today(); w.bank(x) })
		}
		if trouble == "returned" { // the bank sends the deposit back, and the payer pays it again
			for i, sign := range []int64{-1, 1} {
				w.later(6+6*i, func() {
					x := d
					x.Date, x.DepositID, x.AmountCents = w.today(), fmt.Sprintf("%s-%d", d.DepositID, i+2), sign*d.AmountCents
					w.bank(x)
				})
			}
		}
		if trouble == "two_lines" { // the bank puts it right with a line of its own
			w.later(16, func() {
				x := d
				x.Date, x.DepositID, x.AmountCents = w.today(), d.DepositID+"-2", min(d.AmountCents, 1000)
				w.bank(x)
			})
		}
	}
	return nil
}

type typed struct {
	Name string `json:"file_name"`
	body []byte
}

// drawer keeps checks until there are two, or a week has passed. Then they go to
// the bank together, and the bank shows one sum. Every other time somebody writes
// a slip that says which checks they were.
func (w *World) drawer(d Deposit) {
	k := d.AgencyID
	w.stack[k] = append(w.stack[k], d)
	take := func() {
		list := w.stack[k]
		if len(list) == 0 {
			return
		}
		w.stack[k] = nil
		x := list[0]
		if x.Date = w.today(); len(list) == 1 {
			w.bank(x)
			return
		}
		w.Stacks++
		slip := parts.Slip{DepositID: fmt.Sprintf("STACK%d", w.Stacks), Date: x.Date}
		for _, y := range list {
			slip.AmountCents, slip.Traces = slip.AmountCents+y.AmountCents, append(slip.Traces, y.Trace)
		}
		x.DepositID, x.Trace, x.AmountCents = slip.DepositID, "BANK-"+slip.DepositID, slip.AmountCents
		w.bank(x)
		if w.Stacks%2 == 1 {
			w.slips[k] = append(w.slips[k], slip)
		} else {
			w.stubs[x.Trace] = slip.Traces
		}
	}
	if len(w.stack[k]) >= 2 {
		w.later(1, take)
	} else {
		w.later(7, take)
	}
}

func (w *World) bank(d Deposit) {
	d.Seq = int64(len(w.Deposits) + 1)
	w.Deposits = append(w.Deposits, d)
}

func (w *World) remit(c *Check, list []answer, keeps []*kept) []byte {
	var npi, name string
	for _, a := range w.Set.Agencies {
		if a.AgencyID == c.Agency {
			npi, name = a.Billing.NPI, a.Billing.Name
		}
	}
	payer, remit := "", ""
	for _, p := range w.Set.Agencies[0].Payers {
		if p.OfficeAllyID == c.OA {
			payer, remit = strings.ToUpper(p.Name), p.RemitIDs[0]
		}
	}
	day := strings.ReplaceAll(c.Date, "-", "")
	segs := []string{"ST*835*0001", "BPR*I*" + dollars(c.Cents) + "*C*ACH*CCP*01*999999999*DA*0000*" + remit + "**01*999999999*DA*0000*" + day, "TRN*1*" + c.Trace + "*" + remit, "DTM*405*" + day,
		"N1*PR*" + payer + "*XV*" + remit, "N1*PE*" + strings.ToUpper(strings.NewReplacer("(", "", ")", "").Replace(name)) + "*XX*" + npi, "LX*1"}
	for _, a := range list {
		var charge int64
		for _, l := range a.lines {
			charge += l.s.Cents
		}
		id, member := a.c.ID, a.c.Member
		if first := c.OA == a.t.first() && len(a.day) < 2; first && a.t.Payer == "lost_number" { // nothing in the file settles whose money this is
			id, member = "0", "UNKNOWN"
		} else if first && a.t.Payer == "own_number" { // it lost our number and still has the right member
			id = "0"
		}
		segs = append(segs, fmt.Sprintf("CLP*%s*%s*%s*%s*%s*MB*%s*41*1", id, a.status, dollars(charge), dollars(a.paid), dollars(a.share), a.icn),
			fmt.Sprintf("NM1*QC*1*%s*%s****MI*%s", strings.ToUpper(a.c.Last), strings.ToUpper(a.c.First), member))
		if a.status == "19" {
			segs = append(segs, fmt.Sprintf("NM1*TT*2*%s*****PI*%05d", strings.ToUpper(w.secondName(a.t)), 30000+a.t.N%7))
		}
		for _, l := range a.lines {
			code := "HC:" + l.s.Code
			if l.s.Mods != "" {
				code += ":" + l.s.Mods
			}
			segs = append(segs, fmt.Sprintf("SVC*%s*%s*%s**%s", code, dollars(l.s.Cents), dollars(l.paid), trimTenths(l.s.Tenths)), "DTM*472*"+strings.ReplaceAll(a.c.Day, "-", ""))
			for _, j := range l.adj {
				segs = append(segs, fmt.Sprintf("CAS*%s*%s*%s", j.group, j.reason, dollars(j.cents)))
			}
			segs = append(segs, "REF*6R*"+l.s.ID)
		}
	}
	if c.Interest > 0 {
		segs = append(segs, fmt.Sprintf("PLB*%s*%s1231*L6:INTEREST*%s", npi, c.Date[:4], dollars(-c.Interest)))
	}
	for _, x := range keeps {
		segs = append(segs, fmt.Sprintf("PLB*%s*%s1231*WO:%s*%s", npi, c.Date[:4], x.ref, dollars(x.cents)))
	}
	segs = append(segs, fmt.Sprintf("SE*%d*0001", len(segs)+1))
	stamp := at(c.Date).Format("060102")
	head := fmt.Sprintf("ISA*00*          *00*          *ZZ*%-15s*ZZ*%-15s*%s*0900*^*00501*%09d*0*T*:~GS*HP*%s*LOADEDMILE*%s*0900*%d*X*005010X221A1~", remit, "LOADEDMILE", stamp, w.trace, remit, day, w.trace)
	body := head + strings.Join(segs, "~") + fmt.Sprintf("~GE*1*%d~IEA*1*%09d~", w.trace, w.trace)
	switch remit { // each payer writes its files its own way
	case "R0002":
		body = strings.ReplaceAll(body, "*", "|")
	case "R0004":
		body = strings.ReplaceAll(body, "~", "~\r\n")
	case "R0005":
		body = strings.ReplaceAll(body, "~", "~\n")
	}
	return []byte(body)
}

func trimTenths(n int64) string {
	if n%10 == 0 {
		return fmt.Sprint(n / 10)
	}
	return fmt.Sprintf("%d.%d", n/10, n%10)
}

// ---- letters the program sends ----

func (w *World) letter(r *http.Request) (any, error) {
	var l parts.Letter
	if err := json.NewDecoder(r.Body).Decode(&l); err != nil {
		return nil, err
	}
	if _, again := w.Letters[l.LetterID]; again {
		return map[string]bool{"received": true}, nil // the same letter handed over twice
	}
	w.Letters[l.LetterID] = l
	switch l.Kind {
	case "paper_request":
		t := w.byTrip[l.ClaimNumber]
		if t == nil {
			return nil, fmt.Errorf("no trip %s", l.ClaimNumber)
		}
		kind := map[string]string{"signature": "signature_form", "physician_certification": "pcs"}[l.Text]
		asked := 0
		for _, x := range w.Letters {
			if x.Kind == l.Kind && x.ClaimNumber == l.ClaimNumber && x.Text == l.Text {
				asked++
			}
		}
		if kind == "signature_form" && (t.Paper != "signature_very_late" || asked > 1) {
			w.later(3+w.r.IntN(3), func() { w.paper(t, kind) })
		}
	case "appeal", "question":
		ref, ok := w.byClaim[l.ClaimNumber]
		if !ok {
			return nil, fmt.Errorf("no claim %s", l.ClaimNumber)
		}
		if ref.t == nil {
			w.Surprises["a payer was asked about a claim it never took"]++
			break
		}
		if len(ref.day) > 0 {
			t := ref.aboutTrip(l.Text)
			for _, p := range ref.day {
				if right := w.price(p.t, p.c, 0).adds(); l.Kind == "appeal" && p.t == t && right > 0 && t.PayerPaid[oaMedicaid] == right {
					w.Problems = append(w.Problems, fmt.Sprintf("trip %s: a payer that had paid the right price was told it paid %s short", t.TripID, dollars(l.AmountCents)))
				}
			}
			w.letterAboutDay(ref, l.Kind == "appeal")
			break
		}
		t, c := ref.t, ref.c
		if l.PayerID != "" {
			c.OA = l.PayerID
		}
		second := c.OA != t.first()
		if t.Payer == "very_late" && !second {
			break // it answers no letters either
		}
		if l.Kind == "appeal" && !second {
			if t.cross != nil && t.Refunded > 0 {
				w.later(20, func() { t.cross(-l.AmountCents) }) // it has the refund too, and gives back what it kept
				break
			}
			if t.Payer == "keeps_wrongly" && t.PayerPaid[c.OA] == 0 {
				w.later(20, func() { // it sees its mistake and adds the money to its next check
					w.keepBack(t, c, l.PayerClaim, -w.price(t, c, 0).adds())
				})
				break
			}
			if right := w.price(t, c, 0); right.adds() > 0 && t.PayerPaid[c.OA] == right.adds() {
				w.Problems = append(w.Problems, fmt.Sprintf("trip %s: a payer that had paid the right price was told it paid %s short", t.TripID, dollars(l.AmountCents)))
			}
		}
		w.later(25+w.r.IntN(8), func() {
			switch {
			case l.Kind == "question" && t.decided[c.OA] > 0 && !(second && c.Freq == "7" && t.second != nil && t.second.c.ID != c.ID && t.Refunded == 0):
				// It answered already; the letters crossed.
			case second:
				w.decideSecond(t, c)
			case t.Payer == "necessity_upheld":
				w.deny(t, c, "CO", "50")
			case t.Payer == "short" && t.PayerPaid[c.OA] > 0:
				low := w.price(t, c, -20)
				full := w.price(t, c, 0)
				w.reverse(t, c, low, "", full)
			default:
				w.decide(t, c)
			}
		})
	case "refund":
		t := w.byICN[l.PayerClaim]
		if t == nil {
			return nil, fmt.Errorf("no claim %s to refund", l.PayerClaim)
		}
		for _, r := range w.byClaim { // a refund for one ride of a day names it
			if len(r.day) > 1 && slices.ContainsFunc(r.day, func(p part) bool { return p.t == t }) {
				t = r.aboutTrip(l.Text)
				break
			}
		}
		if t.Refunded += l.AmountCents; t.cross != nil {
			w.later(6, func() { t.cross(l.AmountCents) })
		}
	case "bank_question":
		// The bank looks into it. The late deposit or the correction is already on its way.
	default:
		return nil, fmt.Errorf("nobody handles %q letters", l.Kind)
	}
	return map[string]bool{"received": true}, nil
}
