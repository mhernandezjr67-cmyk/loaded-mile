package payments

import "sort"

// answer is one payer's answer to one line, after anything it reversed.
type answer struct {
	id, date, trace, payerNo, code, status string
	charge, paid                           int64
	adjs                                   []Adjustment
	remarks                                []string
	first                                  string // whom the payer names as the one to bill before it
}

func (a *answer) sum(kind string) (n int64) {
	for _, x := range a.adjs {
		if kindOf(x) == kind {
			n += x.AmountCents
		}
	}
	return
}

type part struct { // an amount that is denied, or that the payer puts on the patient
	adj    Adjustment
	amount int64
	cov    int // the coverage whose answer says so
}

// lineState obeys: charge + credit = paid + contractual + share + other + denied + none.
type lineState struct {
	c           *Claim
	l           *ClaimLine
	active      []*answer        // by coverage order; nil means no answer
	dup         map[string]int64 // cash from a payer that had already paid
	dupTraces   [][2]string      // payer and trace of that cash
	last        int              // the last coverage whose answer still counts; -1 for none
	top         int              // the last coverage that answered at all
	paid        int64
	contractual int64
	share       []part // deductible, coinsurance, copay
	owed        []part // other amounts the patient legally owes
	denied      []part
	none        int64 // no answer
	credit      int64 // paid beyond what the line can owe, duplicates included
	over        int64 // the part of credit that comes from two payers paying as primary
	stale       int64 // paid by payers whose answer is out of date
}

func total(ps []part) (n int64) {
	for _, p := range ps {
		n += p.amount
	}
	return
}

type claimState struct {
	c     *Claim
	lines []*lineState
	last  int
	pays  int64 // all payer cash, before refunds
	// cut is the first coverage whose answer is out of date, or the number of
	// coverages. It has to be billed again with the new numbers.
	cut      int
	disputes map[int]string // short payments still argued about: coverage to the day it paid; set by underpaid
	next     string         // what the claim waits for while a payer is left; set by nextPayer
}

// reply is one answer of one payer to a whole claim, taken back or not.
type reply struct {
	date, gone string // gone: the day the payer took it back
	paid       int64
	lines      map[string]*told
}

type told struct{ paid, share, denied, prior, contractual int64 }

// standing picks the answer that counted just before a day: the first that paid,
// or the latest.
func standing(list []*reply, day string) (r *reply) {
	for _, x := range list {
		if day != "" && (x.date >= day || x.gone != "" && x.gone < day) || day == "" && x.gone != "" {
			continue
		}
		if r == nil || r.paid <= 0 {
			r = x
		}
	}
	return
}

// outOfDate finds the first payer that answered before an earlier payer changed
// its own answer. Its money stays counted. Its word on who owes the rest does
// not, because it was given on numbers that no longer hold.
func (e *engine) outOfDate(c *Claim) int {
	n := len(c.Coverages)
	if n < 2 {
		return n
	}
	by, at := make([][]*reply, n), map[string]*reply{}
	for _, k := range e.byClaim[c.ClaimID] {
		p := &e.st.Postings[k]
		if p.Reverses != "" {
			if x := at[p.Reverses]; x != nil {
				x.gone = p.Date
			}
			continue
		}
		x := at[p.AnswerID]
		if x == nil {
			i, _ := c.coverage(p.PayerID)
			if i < 0 {
				continue
			}
			x = &reply{date: p.Date, lines: map[string]*told{}}
			at[p.AnswerID] = x
			by[i] = append(by[i], x)
		}
		l := x.lines[p.LineID]
		if l == nil {
			l = &told{}
			x.lines[p.LineID] = l
		}
		x.paid += p.PaidCents
		l.paid += p.PaidCents
		for _, a := range p.Adjustments {
			switch kindOf(a) {
			case "share":
				l.share += a.AmountCents
			case "denied":
				l.denied += a.AmountCents
			case "prior_payer":
				l.prior += a.AmountCents
			case "contractual":
				l.contractual += a.AmountCents
			}
		}
	}
	for j := 1; j < n; j++ {
		heard := "" // when this payer last spoke
		var latest *reply
		for _, x := range by[j] {
			if x.gone == "" && x.date >= heard {
				heard, latest = x.date, x
			}
		}
		if latest == nil {
			continue
		}
		for i := 0; i < j; i++ {
			now, then := standing(by[i], ""), standing(by[i], heard)
			if now == nil || then == nil || now == then || now.date < heard {
				continue
			}
			if now.date == heard && i == j-1 && sums(latest.lines, func(t *told) int64 { return t.prior }) == sums(now.lines, func(t *told) int64 { return t.paid + t.contractual }) {
				continue // both answered on one day, and this payer already knew
			}
			if e.changed(c, j, then, now) {
				return j
			}
		}
	}
	return n
}

func sums(m map[string]*told, f func(*told) int64) (n int64) {
	for _, t := range m {
		n += f(t)
	}
	return
}

// paysShare reports whether a plan simply pays the patient's share. Others,
// such as Medicaid, also look at what the payers before them paid.
func (e *engine) paysShare(c *Claim, cov int) bool {
	p := e.payer[c.Coverages[cov].PayerID]
	k := e.contract(p, c.AgencyID, e.trip[c.Lines[0].TripID].ServiceDate)
	return p.Kind == "supplement" || k != nil && k.Method == "patient_share"
}

// changed reports whether an earlier payer's new answer matters to a later one.
func (e *engine) changed(c *Claim, later int, then, now *reply) bool {
	shareOnly := e.paysShare(c, later)
	for i := range c.Lines {
		a, b := then.lines[c.Lines[i].LineID], now.lines[c.Lines[i].LineID]
		if a == nil || b == nil {
			if a != b {
				return true
			}
			continue
		}
		if a.share != b.share || a.denied != b.denied || !shareOnly && a.paid != b.paid {
			return true
		}
	}
	return false
}

// lineAnswers gathers unreversed answers to a line, by payer, oldest first.
func (e *engine) lineAnswers(c *Claim, l *ClaimLine) map[string][]*answer {
	out, at := map[string][]*answer{}, map[string]*answer{}
	for _, k := range e.byClaim[c.ClaimID] {
		p := &e.st.Postings[k]
		if p.LineID != l.LineID || p.Reverses != "" || e.reversed[p.AnswerID] {
			continue
		}
		a := at[p.AnswerID]
		if a == nil {
			a = &answer{id: p.AnswerID, date: p.Date, trace: p.Trace, payerNo: p.PayerClaimNo, code: p.PaidCode, status: p.ClaimStatus, first: p.BillFirst}
			at[p.AnswerID] = a
			out[p.PayerID] = append(out[p.PayerID], a)
		}
		a.charge += p.ChargeCents
		a.paid += p.PaidCents
		a.adjs = append(a.adjs, p.Adjustments...)
		for _, r := range p.Remarks {
			a.remarks = addOnce(a.remarks, r)
		}
	}
	return out
}

func (e *engine) line(c *Claim, l *ClaimLine, cut int) *lineState {
	s := &lineState{c: c, l: l, active: make([]*answer, len(c.Coverages)), dup: map[string]int64{}, last: -1, top: -1}
	all := e.lineAnswers(c, l)
	var first *answer
	for i, v := range c.Coverages {
		list := all[v.PayerID]
		if len(list) == 0 {
			continue
		}
		// The first payment stands. A second one from the same payer is a duplicate,
		// not a new reduction. With no payment at all, the latest answer stands.
		act := list[len(list)-1]
		for _, a := range list {
			if a.paid > 0 {
				act = a
				break
			}
		}
		for _, a := range list {
			if a != act && a.paid > 0 {
				s.dup[v.PayerID] += a.paid
				s.dupTraces = append(s.dupTraces, [2]string{v.PayerID, a.trace})
				s.credit += a.paid
			}
		}
		s.active[i], s.top = act, i
		if i < cut {
			s.last = i
		} else {
			s.stale += act.paid
		}
		s.paid += act.paid
		if first == nil {
			first = act
		}
	}
	if s.last < 0 {
		s.none = max(0, l.ChargeCents-s.paid)
		s.over = max(0, s.paid-l.ChargeCents)
		s.credit += s.over
		for _, n := range s.dup {
			s.paid += n
		}
		return s
	}
	f := s.active[s.last]
	net := l.ChargeCents
	if first.paid > 0 || first.sum("share") > 0 { // the first payer's price holds for everyone after it
		net -= first.sum("contractual")
	}
	left := net - s.paid
	if left < 0 {
		s.over = -left
		s.credit += -left
		left = 0
	}
	take := func(a Adjustment, cov int) part {
		n := min(max(a.AmountCents, 0), left)
		left -= n
		return part{a, n, cov}
	}
	deny := func(a Adjustment, cov int) {
		if p := take(a, cov); p.amount > 0 {
			if v, _, _ := e.patientRule(s, a, false); v == owes {
				s.owed = append(s.owed, p)
			} else {
				s.denied = append(s.denied, p)
			}
		}
	}
	for _, a := range f.adjs {
		if kindOf(a) == "share" {
			if p := take(a, s.last); p.amount > 0 {
				s.share = append(s.share, p)
			}
		}
	}
	// What an earlier payer denied stays denied, unless a later one dealt with it.
	// A later payer that only looked at the patient's share did not.
	for i, a := range s.active[:s.last] {
		if a == nil {
			continue
		}
		open := a.sum("denied")
		for _, b := range s.active[i+1 : s.last+1] {
			if b != nil {
				open -= max(0, b.paid+b.sum("contractual")+b.sum("share")+b.sum("denied")-a.sum("share"))
			}
		}
		for _, x := range a.adjs {
			if kindOf(x) == "denied" && open > 0 && x.AmountCents > 0 {
				x.AmountCents = min(x.AmountCents, open)
				open -= x.AmountCents
				deny(x, i)
			}
		}
	}
	for _, a := range f.adjs {
		if kindOf(a) == "denied" {
			deny(a, s.last)
		}
	}
	s.contractual = l.ChargeCents + s.over - s.paid - total(s.share) - total(s.owed) - total(s.denied)
	for _, n := range s.dup {
		s.paid += n
	}
	return s
}

func (e *engine) state(c *Claim) *claimState {
	s := &claimState{c: c, last: -1, cut: e.outOfDate(c), disputes: map[int]string{}}
	for i := range c.Lines {
		l := e.line(c, &c.Lines[i], s.cut)
		s.lines = append(s.lines, l)
		s.last = max(s.last, l.last)
		s.pays += l.paid
	}
	return s
}

// Verdicts on billing a patient.
const (
	owes  = "owes"
	never = "never"
	ask   = "ask"
)

func (e *engine) protected(p *Patient, kind, day string) bool {
	for _, x := range p.Protections {
		if x.Kind == kind && within(day, x.From, x.To) {
			return true
		}
	}
	return false
}

// sinceTrip reports whether a protection was in force at any time from the trip
// until now. One that has ended still counts: when a bankruptcy case closes, the
// old debts are usually wiped out, not owed again.
func (e *engine) sinceTrip(p *Patient, kind, day string) bool {
	for _, x := range p.Protections {
		if x.Kind == kind && x.From <= e.in.AsOf && (x.To == "" || x.To >= day) {
			return true
		}
	}
	return false
}

// billedLate returns the last day the first bill could go out, when nothing went
// out by then. Texas bars charging a patient after that (Civil Practice and
// Remedies Code 146.002 and 146.003): the first bill, to the health plan or the
// patient, is due by the first day of the 11th month after the trip.
func (e *engine) billedLate(c *Claim) string {
	if !texasZip(c.PickupZip) {
		return ""
	}
	day, first := "", ""
	for _, l := range c.Lines {
		if d := e.trip[l.TripID].ServiceDate; day == "" || d < day {
			day = d
		}
	}
	for _, v := range c.Coverages {
		if v.SubmittedOn != "" && (first == "" || v.SubmittedOn < first) {
			first = v.SubmittedOn
		}
	}
	if first == "" { // no payer was billed, so the patient's own bill is the first one
		first = e.st.Prepared["first_bill:"+c.ClaimID]
	}
	if first == "" {
		first = e.in.AsOf
	}
	if by := firstOfMonth(day, 11); first > by {
		return by
	}
	return ""
}

func lateWhy(by string) string {
	return "the first bill had to go out by " + by + ", and Texas law does not let the patient be charged after that"
}

func texasZip(zip string) bool {
	return len(zip) >= 5 && (zip[:2] >= "75" && zip[:2] <= "79" || zip[:3] == "733" || zip[:3] == "885")
}

// patientRule decides whether the patient legally owes one amount. The default
// is no: an amount needs a rule that says yes. share is the deductible,
// coinsurance or copay on an allowed service; anything else is a payer
// refusing to pay and naming the patient.
func (e *engine) patientRule(s *lineState, a Adjustment, share bool) (verdict, rule, why string) {
	t, p := e.trip[s.l.TripID], e.patient[s.c.PatientID]
	day := t.ServiceDate
	if a.Group != "PR" && a.Group != "" {
		return never, "payer_says_provider", "the payer did not make the patient responsible"
	}
	if s.last < 0 {
		return ask, "no_answer", "no payer has answered"
	}
	// Any payer on the claim counts, whatever its place in line.
	medicare, medicaid := false, false
	for _, v := range s.c.Coverages {
		k := e.payer[v.PayerID].Kind
		medicare = medicare || k == "medicare" || k == "medicare_advantage"
		medicaid = medicaid || k == "medicaid"
	}
	kind := e.payer[s.c.Coverages[s.last].PayerID].Kind
	if medicaid || e.protected(p, "medicaid", day) {
		return never, "medicaid", "the patient had Medicaid on the trip date, and Medicaid's payment is payment in full"
	}
	if kind == "workers_comp" || e.protected(p, "workers_comp", day) {
		return never, "workers_comp", "a work injury is billed to the employer's insurer, not the patient"
	}
	if by := e.billedLate(s.c); by != "" {
		return never, "billed_too_late", lateWhy(by)
	}
	if share {
		if e.protected(p, "membership", day) {
			return never, "membership", "the patient's ambulance membership covers their share"
		}
		qmb := e.protected(p, "qmb", day)
		for _, x := range s.active {
			if x != nil {
				qmb = qmb || has(x.remarks, "N781") || has(x.remarks, "N782") || has(x.remarks, "N783")
			}
		}
		if qmb && medicare {
			return never, "qmb", "the patient is a Qualified Medicare Beneficiary, who cannot be billed Medicare deductibles or coinsurance"
		}
		if qmb {
			return ask, "medicare_not_billed", "the patient is a Qualified Medicare Beneficiary, so they have Medicare, and it is not on this claim; bill it first"
		}
		return owes, "patient_share", ""
	}
	abn := false
	for _, d := range t.Documents {
		abn = abn || d.Kind == "abn" && d.Signed && d.Date <= day && !t.Emergency
	}
	switch c := cause(a); c {
	case "not_covered":
		if medicare && has(s.l.Modifiers, "GY") {
			return owes, "never_covered", "Medicare never covers this service, and it was billed with GY"
		}
		if medicare && abn {
			return owes, "signed_notice", "the patient signed a notice before the trip"
		}
		return ask, "not_covered", "the payer calls this not covered; a person must confirm the patient was liable for it"
	case "medical_necessity", "benefit_limit":
		if medicare && abn {
			return owes, "signed_notice", "the patient signed a notice before the trip"
		}
		if medicare && c == "medical_necessity" {
			return never, "no_signed_notice", "Medicare refused this as not necessary, and no notice was signed before the trip"
		}
		return ask, c, "a person must confirm the plan lets this be billed to the patient"
	case "eligibility":
		for _, d := range t.Documents {
			if d.Kind == "eligibility" && d.NoCoverageFound && d.Date >= day && len(s.c.Coverages) == 1 {
				return owes, "no_coverage", "no coverage was active on the trip date"
			}
		}
		return ask, "eligibility", "look for other coverage before billing the patient"
	case "balance_billing":
		if medicare {
			return never, "balance_billing", "Medicare's allowed amount is payment in full"
		}
		return ask, "balance_billing", "the payer passed its own price cut to the patient; a person must check the contract and state law"
	case "timely_filing", "authorization", "missing_information", "duplicate", "coding", "bundled", "records_requested", "level_of_service":
		return never, "provider_error", "a billing or paperwork problem is never the patient's debt"
	}
	return ask, "other", "a person must decide whether the patient owes this"
}

// patientHolds are reasons to stop and wait that apply to the whole claim.
func (e *engine) patientHolds(c *Claim) (out [][2]string) {
	p, day := e.patient[c.PatientID], ""
	for _, l := range c.Lines {
		day = max(day, e.trip[l.TripID].ServiceDate)
	}
	add := func(rule, why string) { out = append(out, [2]string{rule, why}) }
	if p.CoverageCheckedOn < day || p.CoverageCheckedOn == "" {
		add("coverage_not_checked", "nobody has looked for Medicaid, QMB or other coverage since the trip")
	}
	if e.sinceTrip(p, "bankruptcy", day) {
		add("bankruptcy", "the patient filed for bankruptcy; a debt from before the case may be wiped out for good, so a person must check")
	}
	if e.sinceTrip(p, "hardship", day) {
		add("hardship", "a hardship request is open or was approved")
	}
	if e.sinceTrip(p, "accident_claim", day) {
		add("accident_claim", "another person or insurer may owe this because of an accident")
	}
	if e.protected(p, "in_custody", day) {
		add("in_custody", "the patient was in custody on the trip date, and the agency that held them may owe this")
	}
	if p.Deceased {
		add("deceased", "the patient has died; a person decides whether to file with the estate")
	}
	if adult := addYears(p.BirthDate, 18); adult > day && p.GuarantorName == "" {
		add("minor", "the patient was a minor and no responsible adult is on file")
	}
	return
}

func addYears(day string, n int) string {
	if len(day) != 10 {
		return ""
	}
	y := 0
	for _, r := range day[:4] {
		y = y*10 + int(r-'0')
	}
	y += n
	return string([]byte{byte('0' + y/1000%10), byte('0' + y/100%10), byte('0' + y/10%10), byte('0' + y%10)}) + day[4:]
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
