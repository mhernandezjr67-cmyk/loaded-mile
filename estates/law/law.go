package law

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Task is one thing a person should do. By is a day that can be kept: a last day that
// falls on a weekend is moved to the Friday before.
type Task struct {
	Code   string `json:"code"`
	Text   string `json:"text"`
	By     string `json:"by"`
	Late   bool   `json:"late"`
	Hard   bool   `json:"hard"` // after this day something is lost
	Source string `json:"source,omitempty"`
}

// Bill says whether somebody may be asked for a debt.
type Bill struct {
	TripID string `json:"trip_id"`
	May    string `json:"may"` // yes, no, never, ask, estate (only its representative, by mail)
	Why    string `json:"why"`
	Class  string `json:"class,omitempty"` // last_illness or other, for a claim in an estate
	Paid   int64  `json:"paid_cents"`      // this debt's part of what came
}

// Answer is where a matter stands today.
type Answer struct {
	Stage     string   `json:"stage"`
	Tasks     []Task   `json:"tasks"`
	Notes     []string `json:"notes"`
	Bills     []Bill   `json:"bills"`
	Owed      int64    `json:"owed_cents"` // what belongs in the claim
	Claimed   int64    `json:"claimed_cents"`
	Paid      int64    `json:"paid_cents"`
	WriteOff  int64    `json:"write_off_cents"` // what is left for ever once the matter is closed
	By        string   `json:"by"`
	LastClaim string   `json:"last_claim_on"` // the last day for the claim, when there is one
	Counted   string   `json:"counted"`
	Limit     string   `json:"limit_on,omitempty"` // the day the oldest debt can no longer be sued for
}

// Stages in words.
var Stages = map[string]string{
	"look":     "Looking for an estate",
	"claim":    "A claim has to be filed",
	"wait":     "The claim is filed",
	"allowed":  "The claim was allowed",
	"rejected": "The claim was rejected",
	"nothing":  "Nothing to file for now",
	"decide":   "Somebody has to decide",
	"closed":   "Closed",
}

// Illness is how many days before the death a trip is taken for part of the last illness,
// until somebody says otherwise. The law gives no number.
const Illness = 30

// LastIllnessMost is how much of the last illness goes before other debts of an estate.
const LastIllnessMost = 15_000_00

type look struct {
	m      *Matter
	set    *Settings
	debts  []Debt
	es     []Event
	today  string
	a      *Answer
	claim  *Event // the newest
	answer *Event // allowed or rejected, after the claim
	sued   *Event
	close  *Event
	looks  []string
}

func (l *look) task(code, by string, hard bool, source, f string, x ...any) {
	if by != "" {
		by = workday(by)
	}
	l.a.Tasks = append(l.a.Tasks, Task{code, fmt.Sprintf(f, x...), by, by != "" && by < l.today, hard, source})
}

func (l *look) note(f string, x ...any) { l.a.Notes = append(l.a.Notes, fmt.Sprintf(f, x...)) }

// Limit is the last day to sue for a debt: four years, and twelve months more when the
// patient died before that.
func Limit(service, died string) string {
	end := Years(service, 4)
	if died != "" && died <= end {
		end = Years(end, 1)
	}
	return end
}

// Look works out where a matter stands.
func Look(m *Matter, set *Settings, debts []Debt, es []Event, today string) (a Answer) {
	a = Answer{Tasks: []Task{}, Notes: []string{}, Bills: []Bill{}}
	es = slices.Clone(es)
	slices.SortStableFunc(es, func(x, y Event) int { return cmp.Compare(x.On, y.On) })
	l := &look{m: m, set: set, debts: debts, es: es, today: today, a: &a}
	for i := range es {
		e := &es[i]
		switch e.Kind {
		case "looked":
			l.looks = append(l.looks, e.On)
		case "claim":
			l.claim, l.answer = e, nil
			a.Claimed = e.Cents
		case "allowed", "rejected":
			l.answer = e
		case "sued":
			l.sued = e
		case "paid":
			a.Paid += e.Cents
		case "close":
			l.close = e
		}
	}
	defer func() {
		slices.SortStableFunc(a.Tasks, func(p, q Task) int { return cmp.Compare(cmp.Or(p.By, "9"), cmp.Or(q.By, "9")) })
		if len(a.Tasks) > 0 {
			a.By = a.Tasks[0].By
		}
	}()
	if m.Estate != nil {
		l.estate(m.Estate)
	} else {
		l.bankruptcy(m.Bankruptcy)
	}
	l.share()
	if l.close != nil {
		a.Stage, a.Tasks, a.WriteOff = "closed", []Task{}, 0
		for i, b := range a.Bills {
			switch {
			case l.close.Why == "mistake":
				a.Bills[i].May, a.Bills[i].Why = "yes", "It was a mistake: "+cmp.Or(l.close.Text, "the patient owes as before")+"."
			case b.May == "yes" || b.May == "ask": // a trip after the bankruptcy, or a dismissed one
			default:
				a.Bills[i].May, a.Bills[i].Why = "never", Closings[l.close.Why]+"."
				a.WriteOff += max(0, l.debt(b.TripID).BalanceCents-b.Paid)
			}
		}
	}
	return a
}

func (l *look) debt(trip string) Debt {
	for _, d := range l.debts {
		if d.TripID == trip {
			return d
		}
	}
	return Debt{}
}

// share spreads what came over the debts of the claim: the last illness first, and
// inside a class by size, to the cent.
func (l *look) share() {
	left := l.a.Paid
	for _, class := range []string{"last_illness", "other", ""} {
		var at []int
		var sum int64
		for i, b := range l.a.Bills {
			if b.Class == class && b.May != "yes" && b.May != "ask" {
				at = append(at, i)
				sum += l.debt(b.TripID).BalanceCents
			}
		}
		give := min(left, sum)
		if give <= 0 {
			continue
		}
		type rest struct {
			i int
			r int64
		}
		var over []rest
		done := int64(0)
		for _, i := range at {
			x := l.debt(l.a.Bills[i].TripID).BalanceCents
			l.a.Bills[i].Paid = give * x / sum
			done += l.a.Bills[i].Paid
			over = append(over, rest{i, give * x % sum})
		}
		slices.SortStableFunc(over, func(p, q rest) int { return cmp.Compare(q.r, p.r) })
		for n := range give - done {
			l.a.Bills[over[n].i].Paid++
		}
		left -= give
	}
	if left > 0 {
		l.note("%s more came than the claim's debts. Find out what it is for.", Dollars(left))
	}
}

// ages are the days after a death on which to look for an estate. Texas lets nobody open
// an ordinary administration after four years.
var ages = []int{30, 90, 180, 365, 730, 1095, 1455}

func (l *look) nextLook(died string, small bool) string {
	last := ""
	if len(l.looks) > 0 {
		last = l.looks[len(l.looks)-1]
	}
	use := ages
	if small {
		use = []int{30, 180}
	}
	for _, n := range use {
		if d := Add(died, n); last == "" || d > Add(last, 14) { // a look some days early, before a weekend, counts
			if last == "" { // the first look has a week from the day we heard, however long ago the death was
				return max(d, Add(l.m.BeganOn, 7))
			}
			// Do not ask for a look every day when an old death comes in: go to the first one still ahead.
			if d >= l.today || !slices.ContainsFunc(use, func(k int) bool { return Add(died, k) > d && Add(died, k) <= l.today }) {
				return d
			}
		}
	}
	return ""
}

func (l *look) estate(e *Estate) {
	a := l.a
	var open bool
	var ill int64
	for _, d := range l.debts {
		b := Bill{TripID: d.TripID, Class: "other"}
		if d.LastIllness == "yes" || d.LastIllness == "" && d.Day <= e.DiedOn && d.Day >= Add(e.DiedOn, -Illness) {
			b.Class = "last_illness"
			ill += d.BalanceCents
		}
		b.May, b.Why = "no", "The patient has died. The family does not owe this, and nobody is known who speaks for the estate."
		if e.Found == "open" && e.Representative != "" {
			b.May, b.Why = "estate", "Only the estate's representative may be asked, by mail: "+e.Representative+"."
		}
		a.Bills = append(a.Bills, b)
		a.Owed += d.BalanceCents
		open = open || d.Insurance == "open"
		if end := Limit(d.Day, e.DiedOn); a.Limit == "" || end < a.Limit {
			a.Limit = end
		}
	}
	if e.State != "TX" {
		a.Stage = "decide"
		l.task("other_state", Add(l.m.BeganOn, 14), false, "", "The patient lived in %s. Its law sets other last days, some only a few months after the death. Ask a lawyer there.", e.State)
		return
	}
	if open {
		l.note("An insurer has not answered yet. It comes first; only what it leaves goes into the claim.")
	}
	if ill > 0 {
		l.note("%s of this belongs to the last illness%s. Up to $15,000 of that is paid in the first class, with the funeral (Texas Estates Code 355.102).", Dollars(ill), map[bool]string{true: ", as far as the days tell", false: ""}[slices.ContainsFunc(l.debts, func(d Debt) bool { return d.LastIllness == "" })])
	}
	if a.Owed == 0 && !open {
		a.Stage = "decide"
		l.task("close", Add(l.today, 7), false, "", "Nothing is owed any more. Close the matter.")
		return
	}
	small := a.Owed < l.set.SmallCents && !open
	switch e.Found {
	case "", "none":
		a.Stage = "look"
		if next := l.nextLook(e.DiedOn, small); next != "" {
			l.task("look", next, false, "Texas Estates Code 301.002", "Look in the probate records of %s for an estate of %s, and write down that you looked.", cmp.Or(prefixed(e.County, " County"), "the patient's county"), name(l.m))
			if small {
				l.note("%s is below %s, the agency's own limit, so the estate is looked for twice only.", Dollars(a.Owed), Dollars(l.set.SmallCents))
			}
			return
		}
		a.Stage = "decide"
		if small {
			l.task("close", Add(l.today, 14), false, "", "No estate was found, and %s is little. Close the matter, or look on.", Dollars(a.Owed))
		} else {
			l.task("close", Add(l.today, 14), false, "Texas Estates Code 301.002", "Four years have passed since the death, and nobody opened an estate. Close the matter.")
		}
	case "small":
		a.Stage = "decide"
		l.task("lawyer", Add(l.lastLook(), 30), false, "Texas Estates Code 205.001, 205.007", "The heirs used a small estate affidavit. It takes that the estate can pay its known debts, and who got something answers to people with an earlier right. Let a lawyer decide whether to ask them, or close the matter. Do not write to the heirs yourself.")
	case "muniment":
		a.Stage = "decide"
		l.task("lawyer", Add(l.lastLook(), 30), false, "Texas Estates Code chapter 257", "The will was filed only to pass on property, which takes that there are no unpaid debts. Nobody is there to take a claim. Let a lawyer decide, or close the matter.")
	case "closed":
		a.Stage = "decide"
		l.task("lawyer", Add(l.lastLook(), 30), false, "Texas Estates Code 355.001", "The estate is closed, and a claim can no longer be presented. Let a lawyer look if much is owed, or close the matter.")
	case "open":
		l.openEstate(e)
	}
}

func (l *look) lastLook() string {
	d := l.m.BeganOn
	if n := len(l.looks); n > 0 {
		d = max(d, l.looks[n-1])
	}
	return d
}

func prefixed(s, end string) string {
	if s == "" {
		return ""
	}
	return s + end
}

func name(m *Matter) string { return strings.TrimSpace(m.FirstName + " " + m.LastName) }

func (l *look) openEstate(e *Estate) {
	a := l.a
	if e.NoticeOn != "" {
		a.LastClaim, a.Counted = Add(e.NoticeOn, 120), "before the 121st day after the notice to creditors came on "+e.NoticeOn
	}
	if e.Administration == "" {
		l.task("find_out", Add(l.lastLook(), 14), false, "", "Find out in the court's file whether the administration is independent or dependent. It decides what silence means.")
	}
	if l.claim == nil {
		a.Stage = "claim"
		if a.LastClaim != "" && l.today > a.LastClaim {
			a.Stage = "decide"
			l.task("close", Add(l.today, 7), false, "Texas Estates Code 355.060, 403.055", "The claim is barred: nothing was presented by %s. Close the matter, or let a lawyer look whether the notice was in order.", a.LastClaim)
			return
		}
		if e.Representative == "" || e.RepAddress == "" && e.LawyerAddress == "" {
			l.task("find_out", Add(l.lastLook(), 14), false, "", "Write down who represents the estate, with an address. It is in the court's file.")
		}
		by, hard, src := Add(l.lastLook(), 30), false, "Texas Estates Code 355.001, 355.004"
		if a.LastClaim != "" && a.LastClaim <= by {
			by, hard, src = a.LastClaim, true, "Texas Estates Code 308.054, 355.060, 403.055"
		}
		l.task("claim", by, hard, src, "Present the claim to the representative or the court, sworn to, by certified mail or another way that proves delivery.%s", lastOfAll(a.LastClaim))
		return
	}
	switch {
	case l.answer != nil && l.answer.Kind == "allowed":
		a.Stage = "allowed"
		if a.Paid >= l.answer.Cents {
			l.task("close", Add(l.today, 7), false, "", "What was allowed has been paid. Close the matter.")
		} else if d := Add(l.last(l.answer.On, "paid"), 180); l.today >= Add(d, -14) {
			l.task("chase", d, false, "", "%s was allowed and %s has come. Ask the representative when the rest will be paid, or whether the estate is not enough.", Dollars(l.answer.Cents), Dollars(a.Paid))
		}
		return
	case l.sued != nil:
		a.Stage = "wait"
		l.note("There is a lawsuit since %s. The lawyer has the matter.", l.sued.On)
		return
	}
	if e.Administration == "dependent" {
		from, why := Add(l.claim.On, 30), "said nothing for 30 days, which counts as a rejection"
		if l.answer != nil {
			from, why = l.answer.On, "rejected the claim on "+l.answer.On
		} else if l.today <= from {
			a.Stage = "wait"
			l.note("The representative has until %s to answer. Silence counts as a rejection.", from)
			return
		}
		a.Stage = "rejected"
		if end := Add(from, 90); l.today > end {
			a.Stage = "decide"
			l.task("close", Add(l.today, 7), false, "Texas Estates Code 355.064", "The representative %s, and nobody sued within 90 days, by %s. The claim is barred. Close the matter.", why, end)
		} else {
			l.task("lawyer", end, true, "Texas Estates Code 355.064", "The representative %s. The claim is lost unless a lawyer sues within 90 days, by %s. Decide whether that is worth it.", why, end)
		}
		return
	}
	// An independent executor may stay silent, and nothing but a lawsuit or a signed yes
	// stops the four years.
	a.Stage = "wait"
	if l.answer != nil {
		a.Stage = "rejected"
		l.task("lawyer", min(Add(l.answer.On, 60), a.Limit), false, "Texas Estates Code 403.058, 403.059", "The executor rejected the claim. That alone does not end it, but only a lawsuit goes on from here, by %s. Let a lawyer decide, or close the matter.", a.Limit)
		return
	}
	if l.today > a.Limit {
		a.Stage = "decide"
		l.task("close", Add(l.today, 7), false, "Texas Estates Code 403.057", "The time to sue ended on %s. Close the matter.", a.Limit)
		return
	}
	if l.today >= Add(a.Limit, -180) {
		l.task("lawyer", a.Limit, true, "Texas Estates Code 403.057", "The executor never answered. The claim does not stop the clock: after %s nobody can sue for the oldest debt. Let a lawyer decide.", a.Limit)
	} else if d := Add(l.claim.On, 60); l.today >= Add(d, -7) {
		l.task("chase", d, false, "Texas Estates Code 403.058", "Ask the executor for an answer to the claim of %s, best a signed yes. An independent executor may stay silent.", l.claim.On)
	}
}

// last is the day of the newest event of a kind, or the given one.
func (l *look) last(d, kind string) string {
	for _, e := range l.es {
		if e.Kind == kind && e.On > d {
			d = e.On
		}
	}
	return d
}

// before says whether a debt is older than the bankruptcy. When a case was turned into
// chapter 7, debts up to that day count as older (11 U.S.C. 348(d)).
func (b *Bankruptcy) before(d string) bool {
	return d <= b.FiledOn || b.Chapter == 7 && b.ConvertedOn != "" && d <= b.ConvertedOn
}

// LastClaim is the last day to file a proof of claim, and how it was counted. It is empty
// when there is none.
func (b *Bankruptcy) LastClaim(government bool) (string, string) {
	if b.BarOn != "" {
		return b.BarOn, "the court's own notice"
	}
	if b.Chapter == 11 {
		return "", "In chapter 11 the court sets the day. Find it in the court's notice"
	}
	if b.Chapter == 7 && b.Assets == "yes" {
		return "", "There is something to share out after all. The court's notice of that prints the last day for claims, at least 90 days ahead (Rule 3002(c)(5)). Write it down here"
	}
	from, how := b.FiledOn, "the filing on "+b.FiledOn
	if b.ConvertedOn != "" {
		from, how = b.ConvertedOn, "the change to chapter "+fmt.Sprint(b.Chapter)+" on "+b.ConvertedOn
	}
	switch {
	case government: // the 180 days run from the order for relief, which a conversion does not move
		return Add(b.FiledOn, 180), "180 days after the filing on " + b.FiledOn + ", for an agency of a government"
	case b.Chapter == 7 && b.Involuntary:
		return Add(from, 90), "90 days after " + how + ", as others forced the patient into it"
	}
	return Add(from, 70), "70 days after " + how
}

func (l *look) bankruptcy(b *Bankruptcy) {
	a := l.a
	var old int
	for _, d := range l.debts {
		x := Bill{TripID: d.TripID}
		switch {
		case b.before(d.Day) && b.DismissedOn != "":
			x.May, x.Why = "yes", "The court dismissed the case on "+b.DismissedOn+". The patient owes as before."
		case b.before(d.Day) && b.DischargedOn != "":
			x.May, x.Why = "never", "The court ended this debt on "+b.DischargedOn+". Asking for it is against the law (11 U.S.C. 524)."
		case b.before(d.Day):
			x.May, x.Why = "no", "The bankruptcy"+prefix(" case ", b.CaseNumber)+" stops every letter, call and collector for this debt (11 U.S.C. 362). Insurance may still be billed."
		case b.Chapter == 7 || b.DischargedOn != "" && d.Day > b.DischargedOn || b.DismissedOn != "":
			x.May, x.Why = "yes", "The trip was after the filing, so the bankruptcy does not cover it."
		case b.Chapter == 0:
			x.May, x.Why = "ask", "The trip was after the filing. Whether the bankruptcy covers it depends on the chapter, and nobody has written that down yet."
		default:
			x.May, x.Why = "ask", fmt.Sprintf("The trip was after the filing, but in chapter %d the patient's later income belongs to the case. Ask a lawyer before anybody writes.", b.Chapter)
		}
		if b.before(d.Day) {
			old++
			a.Owed += d.BalanceCents
			if d.Insurance == "open" && b.DismissedOn == "" && b.DischargedOn == "" {
				l.note("An insurer has not answered for trip %s. Bill it as always; what it leaves goes into the claim.", d.TripID)
			}
		}
		a.Bills = append(a.Bills, x)
	}
	last, how := b.LastClaim(l.set.Government)
	a.LastClaim, a.Counted = last, how
	const rule = "Bankruptcy Rule 3002(c)"
	switch {
	case b.DismissedOn != "":
		a.Stage = "decide"
		a.LastClaim = ""
		l.task("close", Add(b.DismissedOn, 14), false, "11 U.S.C. 349, 362(c)", "The case was dismissed. Close the matter; billing may go on.")
		return
	case b.DischargedOn != "" && (b.Chapter != 7 || b.Assets != "yes"):
		a.Stage = "decide"
		l.task("close", Add(b.DischargedOn, 30), false, "11 U.S.C. 524, 727, 1328", "The patient was discharged. Write off what is left of the old debts and close the matter.")
		return
	case old == 0:
		a.Stage = "nothing"
		l.note("No debt here is older than the bankruptcy, so there is nothing to file.")
		l.task("close", Add(l.m.BeganOn, 14), false, "", "Close the matter: the bankruptcy covers none of these trips.")
		return
	}
	if b.Chapter == 0 || b.CaseNumber == "" {
		l.task("find_out", Add(cmp.Or(b.LearnedOn, l.m.BeganOn), 7), false, "", "Find out the chapter, the case number and the court, from the patient's lawyer, the court's notice or PACER. The last day for a claim hangs on them.")
	}
	if b.Listed == "no" {
		l.note("We are not on the court's list. Do not collect all the same: a debt we heard of in time ends with the others (11 U.S.C. 523(a)(3)).")
	}
	switch {
	case l.claim != nil:
		a.Stage = "wait"
		if l.answer != nil {
			a.Stage = l.answer.Kind
			if l.answer.Kind == "rejected" {
				l.task("lawyer", Add(l.answer.On, 14), true, "Bankruptcy Rule 3007", "Somebody objected to our claim. The court's notice gives the last day to answer; it can be earlier than this one. Give it to a lawyer.")
			}
		}
		if last != "" && l.claim.On > last {
			l.note("The claim was filed on %s, after the last day %s. It may be refused.", l.claim.On, last)
		}
		l.watch(b)
	case b.Chapter == 7 && b.Assets == "none":
		a.Stage = "nothing"
		a.LastClaim, a.Counted = "", "The court said that there is nothing to share out, so no claim is filed"
		l.watch(b)
	case last == "":
		a.Stage = "claim"
		l.task("find_out", Add(cmp.Or(b.LearnedOn, l.m.BeganOn), 14), false, "Bankruptcy Rules 3002(c)(5), 3003(c)", "%s.", how)
	case l.today > last:
		a.Stage = "decide"
		if learned := cmp.Or(b.LearnedOn, l.m.BeganOn); learned > Add(last, -21) {
			l.task("lawyer", Add(learned, 30), false, "Bankruptcy Rule 3002(c)(7)", "We heard of the case on %s, too late for the last day %s. The court can give up to 60 days more when a creditor was told too late. Ask a lawyer, or close the matter.", learned, last)
		} else {
			a.Stage = "nothing"
			l.note("The last day for a claim, %s, has passed, and none was filed, so nothing will come from the case. It stays open here until the patient is discharged or the case dismissed.", last)
			l.watch(b)
		}
	default:
		a.Stage = "claim"
		if b.Chapter == 7 && b.Assets == "" {
			l.task("find_out", min(Add(cmp.Or(b.LearnedOn, l.m.BeganOn), 14), last), false, "Bankruptcy Rule 2002(e)", "Look in the court's notice: does it say that there is nothing to share out, and not to file a claim?")
		}
		l.task("claim", last, true, rule, "File the proof of claim (Official Form 410) for %s. The last day is counted from %s.", Dollars(a.Owed), strings.TrimPrefix(how, "70 days after "))
	}
}

// watch asks now and then how a case ended, because a discharge can get lost in the mail.
func (l *look) watch(b *Bankruptcy) {
	first := 180
	if b.Chapter != 7 {
		first = 365
	}
	d := Add(max(b.FiledOn, b.ConvertedOn), first)
	for d < Add(l.today, -30) {
		d = Add(d, first)
	}
	if l.today >= Add(d, -14) {
		l.task("look_case", d, false, "", "Look up the case%s: was the patient discharged, or the case dismissed or changed?", prefix(" ", b.CaseNumber))
	}
}

func prefix(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

func lastOfAll(d string) string {
	if d == "" {
		return ""
	}
	return " The last day of all is " + d + "."
}
