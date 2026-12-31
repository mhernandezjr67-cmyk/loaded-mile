package payments

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"loadedmile/demo/payments/edi835"
)

const stateVersion = 1

type engine struct {
	in       *Input
	out      *Output
	st       *State
	agency   map[string]*Agency
	payer    map[string]*Payer
	patient  map[string]*Patient
	trip     map[string]*Trip
	claim    map[string]*Claim
	round    map[string][]*Claim // round_trip_id to its claims
	posted   map[string]int      // posting id to its place in the ledger
	answers  map[string][]int    // answer id to its postings
	byClaim  map[string][]int
	reversed map[string]bool // answer ids taken back

	// Other ways to know a claim, by agency, payer and number. More than one claim
	// under a number means the number decides nothing.
	numbers  map[string][]string // numbers given for a payer, and numbers it answered under
	payerNos map[string][]string // the payer's own claim numbers

	// Indexes, so a year of payments does not slow every new one down.
	byTrace  map[string][]int     // postings, by payKey
	payments map[string][]int     // places in st.Payments, by payKey
	paidIn   map[string]int64     // patient payments, by claim
	held     map[string]*heldSum  // held money, by claim; set by work
	acts     map[string][]*Action // by subject and type; set by work
	unread   []unread             // money in the bank whose payment file never came; set by bank
	actsOn   map[string][]*Action // by claim; set by work

	// By claim and payer; set by work.
	undone    map[string]bool  // the payer reversed a payment
	withheld  map[string]int64 // kept back from later payments, without a reversal
	recovered map[string]int64 // the part of that which was extra money to begin with
}

type heldSum struct {
	cents int64
	back  bool // some of it is a takeback nobody could place
}

func payKey(agency, payer, trace string) string { return agency + "|" + payer + "|" + trace }

func newEngine(in *Input) *engine {
	e := &engine{in: in, agency: map[string]*Agency{}, payer: map[string]*Payer{}, patient: map[string]*Patient{}, trip: map[string]*Trip{}, claim: map[string]*Claim{},
		round: map[string][]*Claim{}, posted: map[string]int{}, answers: map[string][]int{}, byClaim: map[string][]int{}, reversed: map[string]bool{},
		byTrace: map[string][]int{}, payments: map[string][]int{}, paidIn: map[string]int64{}, numbers: map[string][]string{}, payerNos: map[string][]string{}}
	for _, p := range in.PatientPayments {
		e.paidIn[p.ClaimID] += p.AmountCents
	}
	for i := range in.Agencies {
		e.agency[in.Agencies[i].AgencyID] = &in.Agencies[i]
	}
	for i := range in.Payers {
		e.payer[in.Payers[i].PayerID] = &in.Payers[i]
	}
	for i := range in.Patients {
		e.patient[in.Patients[i].PatientID] = &in.Patients[i]
	}
	for i := range in.Trips {
		e.trip[in.Trips[i].TripID] = &in.Trips[i]
	}
	for i := range in.Claims {
		c := &in.Claims[i]
		e.claim[c.ClaimID] = c
		for _, v := range c.Coverages {
			for _, n := range v.ClaimNumbers {
				k := payKey(c.AgencyID, v.PayerID, n)
				e.numbers[k] = addOnce(e.numbers[k], c.ClaimID)
			}
		}
		done := map[string]bool{}
		for _, l := range c.Lines {
			if r := e.trip[l.TripID].RoundTripID; r != "" && !done[r] {
				done[r] = true
				e.round[r] = append(e.round[r], c)
			}
		}
	}
	e.st = copyState(in.State)
	for i, p := range e.st.Postings {
		e.index(i, p)
	}
	for i, r := range e.st.Payments {
		k := payKey(r.AgencyID, r.PayerID, r.Trace)
		e.payments[k] = append(e.payments[k], i)
	}
	return e
}

func (e *engine) index(i int, p Posting) {
	e.posted[p.PostingID] = i
	e.answers[p.AnswerID] = append(e.answers[p.AnswerID], i)
	e.byClaim[p.ClaimID] = append(e.byClaim[p.ClaimID], i)
	k := payKey(p.AgencyID, p.PayerID, p.Trace)
	e.byTrace[k] = append(e.byTrace[k], i)
	if p.Reverses != "" {
		e.reversed[p.Reverses] = true
	}
	if p.ClaimRef != "" {
		k := payKey(p.AgencyID, p.PayerID, p.ClaimRef)
		e.numbers[k] = addOnce(e.numbers[k], p.ClaimID)
	}
	// The first line of an answer is on the claim the payer named. Later lines may
	// be the other leg of a round trip.
	if len(p.PayerClaimNo) >= 6 && len(e.answers[p.AnswerID]) == 1 {
		k := payKey(p.AgencyID, p.PayerID, p.PayerClaimNo)
		e.payerNos[k] = addOnce(e.payerNos[k], p.ClaimID)
	}
}

// known returns the one claim a payer knows by a number that is not our
// claim_id: one we gave it, one it answered under before, or its own number for
// a claim it has already answered.
func (e *engine) known(agency, payer, number, payerNo string) *Claim {
	if l := e.numbers[payKey(agency, payer, number)]; len(l) == 1 {
		return e.claim[l[0]]
	}
	if l := e.payerNos[payKey(agency, payer, payerNo)]; len(l) == 1 && payerNo != "" {
		return e.claim[l[0]]
	}
	return nil
}

func (e *engine) add(p Posting) {
	e.st.Postings = append(e.st.Postings, p)
	e.index(len(e.st.Postings)-1, p)
}

func (c *Claim) charge() (n int64) {
	for _, l := range c.Lines {
		n += l.ChargeCents
	}
	return
}

func (c *Claim) coverage(payer string) (int, *Coverage) {
	for i := range c.Coverages {
		if c.Coverages[i].PayerID == payer {
			return i, &c.Coverages[i]
		}
	}
	return -1, nil
}

type parsedPayment struct {
	file int
	tx   *edi835.Transaction
}

// readFiles parses every file, then posts payments oldest first, so a reversal
// finds the payment it takes back even when the files arrive out of order.
func (e *engine) readFiles() {
	results := make([]FileResult, len(e.in.PaymentFiles))
	var list []parsedPayment
	for i, pf := range e.in.PaymentFiles {
		r := &results[i]
		*r = FileResult{FileName: pf.FileName, Payments: []string{}, Problems: []string{}}
		f := edi835.Parse(pf.Content)
		r.Problems = append(r.Problems, f.Problems...)
		if f.Fatal != "" {
			r.Problems = append(r.Problems, f.Fatal)
			continue
		}
		for _, t := range f.Transactions {
			list = append(list, parsedPayment{i, t})
		}
	}
	sort.SliceStable(list, func(a, b int) bool { return list[a].tx.Date < list[b].tx.Date })
	for _, p := range list {
		e.postPayment(p.tx, &results[p.file])
	}
	for i := range results {
		r := &results[i]
		switch {
		case len(r.Payments) == 0:
			r.Status = "rejected"
		case r.NewLines == 0 && r.OldLines == 0 && r.HeldLines > 0:
			r.Status = "held"
		case r.NewLines == 0 && r.OldLines > 0:
			r.Status = "nothing_new"
		case r.HeldLines > 0 || len(r.Problems) > 0:
			r.Status = "partly_posted"
		default:
			r.Status = "posted"
		}
		if r.Status == "rejected" {
			keep := true
			for _, old := range e.st.Rejected {
				keep = keep && old.FileName != r.FileName
			}
			if keep {
				e.st.Rejected = append(e.st.Rejected, *r)
			}
		} else { // a good copy under the same name settles an earlier reject
			for k, old := range e.st.Rejected {
				if old.FileName == r.FileName {
					e.st.Rejected = append(e.st.Rejected[:k:k], e.st.Rejected[k+1:]...)
					break
				}
			}
		}
	}
	e.out.Files = results
}

func (e *engine) findPayer(ids []string) string {
	found := ""
	for _, p := range e.in.Payers {
		for _, n := range ids {
			if has(p.RemitIDs, n) {
				if found != "" && found != p.PayerID {
					return "" // the ids point at two payers
				}
				found = p.PayerID
			}
		}
	}
	return found
}

func (e *engine) findAgency(ids []string) string {
	found := ""
	for _, a := range e.in.Agencies {
		for _, n := range ids {
			if has(a.PayeeIDs, n) {
				if found != "" && found != a.AgencyID {
					return ""
				}
				found = a.AgencyID
			}
		}
	}
	return found
}

var providerMeaning = map[string]string{
	"WO": "money withheld to recover an overpayment", "FB": "balance carried between payments", "L6": "interest", "72": "refund the payer received",
	"CS": "adjustment", "AP": "advance payment applied", "J1": "nonreimbursable amount", "B2": "rebate", "IR": "tax withheld", "LE": "levy", "50": "late filing reduction", "51": "interest penalty", "AH": "origination fee", "E3": "withholding", "OB": "offset for affiliated providers",
}

func (e *engine) postPayment(t *edi835.Transaction, r *FileResult) {
	where := "payment " + t.Trace
	if t.Trace == "" {
		where = "payment " + t.Control
	}
	reject := func(why string) { r.Problems = append(r.Problems, where+": "+why) }
	if t.Fatal != "" {
		reject(t.Fatal)
		return
	}
	payer, agency := e.findPayer(t.PayerIDs), e.findAgency(t.PayeeIDs)
	if payer == "" {
		reject(fmt.Sprintf("payer %q (%s) does not match one payer on file", t.PayerName, strings.Join(t.PayerIDs, ", ")))
		return
	}
	if agency == "" {
		reject(fmt.Sprintf("payee %s does not match one agency on file", strings.Join(t.PayeeIDs, ", ")))
		return
	}
	rec := &PaymentRecord{FileName: r.FileName, AgencyID: agency, PayerID: payer, Trace: t.Trace, Date: t.Date, PaymentCents: t.Payment, Provider: []ProviderAdjustment{}, Held: []HeldItem{}, Problems: append([]string{}, t.Problems...), Answers: []string{}}
	if rec.Date == "" {
		rec.Date = e.in.AsOf
		for _, d := range e.in.Deposits {
			if d.AgencyID == agency && d.Trace == t.Trace {
				rec.Date = d.Date
			}
		}
	}
	key := strings.Join([]string{agency, payer, t.Trace}, "|")
	seen := map[string]int{}
	ids := make([]string, len(t.Claims))
	for i, c := range t.Claims {
		kind := ""
		if c.Status == "22" {
			kind = "reversal"
		}
		k := strings.Join([]string{key, c.ID, c.PayerControl, kind}, "|")
		seen[k]++
		ids[i] = id("ans", k, fmt.Sprint(seen[k]))
		rec.Answers = append(rec.Answers, ids[i])
	}
	// Reversals go before the answers that replace them. One that takes back an
	// answer of this very file goes after that answer, in the file's own order.
	early := make([]bool, len(t.Claims))
	for i, c := range t.Claims {
		early[i] = c.Status == "22" && !e.takesBackOwn(payer, t.Claims[:i], c)
	}
	for _, first := range []bool{true, false} {
		for i, c := range t.Claims {
			if early[i] != first {
				continue
			}
			if c.PaidReadable {
				rec.ClaimPaidCents += c.Paid
			}
			p := &poster{e: e, rec: rec, r: r, c: c, answer: ids[i]}
			p.post()
			rec.PostedCents += p.posted
			if left := c.Paid - p.posted - p.held; left != 0 && c.PaidReadable {
				p.hold("claim_total_off", 0, left, fmt.Sprintf("the claim says it paid %s and its usable lines add to %s", dollars(c.Paid), dollars(c.Paid-left)))
			}
		}
	}
	rec.HeldCents = rec.ClaimPaidCents - rec.PostedCents
	for _, a := range t.PLB {
		m, ok := providerMeaning[a.Code]
		if !ok {
			m = "unrecognized"
		}
		rec.ProviderCents += a.Cents
		rec.Provider = append(rec.Provider, ProviderAdjustment{a.Code, a.Ref, a.Cents, m, e.claimByReference(agency, payer, a.Ref)})
	}
	rec.FileOffByCents = rec.PaymentCents - (rec.ClaimPaidCents - rec.ProviderCents)
	e.keep(rec)
	r.Payments = append(r.Payments, rec.PaymentID)
	r.HeldLines += len(rec.Held)
	for _, x := range t.Problems {
		r.Problems = append(r.Problems, where+": "+x)
	}
}

// takesBackOwn says whether a reversal is about an answer that stands before it in
// the same file: a payer that corrects a claim twice sends all of it at once. An
// answer under that number that is posted already comes first.
func (e *engine) takesBackOwn(payer string, before []*edi835.Claim, c *edi835.Claim) bool {
	here := slices.ContainsFunc(before, func(b *edi835.Claim) bool {
		return b.Status != "22" && b.ID == c.ID && b.PayerControl == c.PayerControl && c.PayerControl != "" && b.Paid == -c.Paid && b.Charge == -c.Charge
	})
	if !here {
		return false
	}
	paid := map[string]int64{}
	for _, q := range e.st.Postings {
		if q.PayerID == payer && q.PayerClaimNo == c.PayerControl && q.Reverses == "" && !e.reversed[q.AnswerID] {
			paid[q.AnswerID] += q.PaidCents
		}
	}
	for _, x := range paid {
		if x == -c.Paid {
			return false
		}
	}
	return true
}

// keep stores the payment. The same trace again is either a resend (same
// amount, or claims in common), which replaces a worse copy, or another part of
// one deposit.
func (e *engine) keep(rec *PaymentRecord) {
	n := 1
	key := payKey(rec.AgencyID, rec.PayerID, rec.Trace)
	for _, i := range e.payments[key] {
		old := e.st.Payments[i]
		n++
		resend := old.PaymentCents == rec.PaymentCents
		for _, a := range rec.Answers {
			resend = resend || has(old.Answers, a)
		}
		if resend {
			rec.PaymentID = old.PaymentID
			bad := func(r *PaymentRecord) int64 {
				return max(r.FileOffByCents, -r.FileOffByCents) + int64(len(r.Held)+len(r.Problems))
			}
			if bad(rec) < bad(old) || rec.disputes {
				e.st.Payments[i] = rec
			}
			e.settle(rec)
			return
		}
	}
	rec.PaymentID = id("pay", rec.AgencyID, rec.PayerID, rec.Trace, fmt.Sprint(n))
	e.payments[key] = append(e.payments[key], len(e.st.Payments))
	e.st.Payments = append(e.st.Payments, rec)
	e.settle(rec)
}

// settle takes each payment's posted total from the ledger, so the two can
// never disagree. Money an earlier copy posted and this one does not explain
// shows up as held.
func (e *engine) settle(rec *PaymentRecord) {
	var parts []*PaymentRecord
	key := payKey(rec.AgencyID, rec.PayerID, rec.Trace)
	for _, i := range e.payments[key] {
		r := e.st.Payments[i]
		r.PostedCents = 0
		parts = append(parts, r)
	}
	for _, i := range e.byTrace[key] {
		p := e.st.Postings[i]
		to := parts[0]
		for _, r := range parts {
			if has(r.Answers, p.AnswerID) {
				to = r
				break
			}
		}
		to.PostedCents += p.PaidCents
	}
	for _, r := range parts {
		r.HeldCents = r.ClaimPaidCents - r.PostedCents
	}
}

func (e *engine) claimByReference(agency, payer, ref string) string {
	if ref == "" {
		return ""
	}
	for _, part := range append(strings.Fields(ref), ref) {
		if c := e.claim[part]; c != nil && c.AgencyID == agency {
			return part
		}
		if c := e.known(agency, payer, part, part); c != nil {
			return c.ClaimID
		}
	}
	found := ""
	for _, p := range e.st.Postings {
		if p.AgencyID == agency && p.PayerID == payer && len(p.PayerClaimNo) >= 6 && strings.Contains(ref, p.PayerClaimNo) {
			if found != "" && found != p.ClaimID {
				return ""
			}
			found = p.ClaimID
		}
	}
	return found
}

// poster handles one CLP: one payer answer about one claim.
type poster struct {
	e            *engine
	rec          *PaymentRecord
	r            *FileResult
	c            *edi835.Claim
	answer       string
	claim        *Claim
	posted, held int64
}

func (p *poster) hold(code string, line int, amount int64, why string) {
	h := HeldItem{Code: code, ClaimRef: p.c.ID, Line: line, AmountCents: amount, Why: why, PayerClaimNo: p.c.PayerControl, ServiceDate: p.date(), PatientName: strings.Trim(p.c.Last+", "+p.c.First, ", ")}
	if p.claim != nil {
		h.ClaimID = p.claim.ClaimID
	}
	for _, k := range p.e.answers[p.answer] {
		if code != "changed_on_resend" && code != "claim_total_off" && line == 0 { // an earlier copy posted what this copy says is doubtful
			h.ClaimID, p.rec.disputes = p.e.st.Postings[k].ClaimID, true
		}
	}
	p.held += amount
	p.rec.Held = append(p.rec.Held, h)
}

func (p *poster) holdAll(code, why string) { p.hold(code, 0, p.c.Paid-p.posted-p.held, why) }

func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

func alnum(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

// placed is the claim a person put this answer on, if one did. An answer that
// posted before stays where it is.
func (p *poster) placed() *Claim {
	if len(p.e.answers[p.answer]) > 0 {
		return nil
	}
	for _, x := range p.e.in.Placements {
		if x.AgencyID == p.rec.AgencyID && x.PayerID == p.rec.PayerID && x.Trace == p.rec.Trace && x.ClaimRef == p.c.ID && x.PayerClaimNo == p.c.PayerControl {
			return p.e.claim[x.ClaimID]
		}
	}
	return nil
}

func (p *poster) find() (code, why string) {
	e, c := p.e, p.c
	if x := p.placed(); x != nil {
		if _, v := x.coverage(p.rec.PayerID); v == nil {
			return "payer_not_on_claim", fmt.Sprintf("a person put this on claim %s, and %s is not a payer on it", x.ClaimID, e.payer[p.rec.PayerID].Name)
		}
		p.claim = x
		return "", ""
	}
	if x := e.claim[c.ID]; x != nil {
		if x.AgencyID != p.rec.AgencyID {
			return "other_agency", fmt.Sprintf("claim %s belongs to another agency", c.ID)
		}
		if _, v := x.coverage(p.rec.PayerID); v == nil {
			return "payer_not_on_claim", fmt.Sprintf("%s is not a payer on claim %s", e.payer[p.rec.PayerID].Name, c.ID)
		} else if pt := e.patient[x.PatientID]; c.MemberID != "" && c.Last != "" && alnum(c.MemberID) != alnum(v.MemberID) && letters(c.Last) != letters(pt.LastName) {
			return "different_patient", fmt.Sprintf("the claim number matches %s, but the name and member number do not", c.ID)
		}
		p.claim = x
		return "", ""
	}
	if done := e.answers[p.answer]; len(done) > 0 { // another copy of an answer we have
		p.claim = e.claim[e.st.Postings[done[0]].ClaimID]
		return "", ""
	}
	if x := e.known(p.rec.AgencyID, p.rec.PayerID, c.ID, c.PayerControl); x != nil {
		_, v := x.coverage(p.rec.PayerID)
		if v != nil && (c.MemberID != "" && alnum(c.MemberID) == alnum(v.MemberID) || c.Last != "" && letters(c.Last) == letters(e.patient[x.PatientID].LastName)) {
			p.claim = x
			return "", ""
		}
	}
	// The payer lost our number. Accept only one claim that agrees on everything else.
	charge := c.Charge
	if c.Status == "22" { // a takeback repeats the claim with the signs changed
		charge = -charge
	}
	var hits []*Claim
	for i := range e.in.Claims {
		x := &e.in.Claims[i]
		_, v := x.coverage(p.rec.PayerID)
		if x.AgencyID != p.rec.AgencyID || v == nil || c.MemberID == "" || alnum(c.MemberID) != alnum(v.MemberID) || x.charge() != charge || charge == 0 || letters(c.Last) != letters(e.patient[x.PatientID].LastName) || !p.sameDay(x, p.date()) {
			continue
		}
		hits = append(hits, x)
	}
	// Two trips on one day often cost the same. The route tells the way there from
	// the way back, and a payer can only answer a claim it was sent.
	for _, fits := range []func(*Claim) bool{p.sameRoute, p.wasSent} {
		if len(hits) > 1 {
			if some := keep(hits, fits); len(some) > 0 {
				hits = some
			}
		}
	}
	switch len(hits) {
	case 1:
		p.claim = hits[0]
		return "", ""
	case 0:
		return "no_claim", fmt.Sprintf("no claim matches %q", c.ID)
	}
	return "several_claims", fmt.Sprintf("%d claims could match %q", len(hits), c.ID)
}

func keep(list []*Claim, ok func(*Claim) bool) (out []*Claim) {
	for _, c := range list {
		if ok(c) {
			out = append(out, c)
		}
	}
	return
}

// sameRoute reports whether every line the payer answered has a line on the
// claim with the same code and the same origin and destination.
func (p *poster) sameRoute(x *Claim) bool {
	for _, l := range p.c.Lines {
		code, mods := billed(l)
		found := false
		for _, o := range x.Lines {
			found = found || o.Code == code && place(mods) != "" && place(mods) == place(o.Modifiers)
		}
		if !found {
			return false
		}
	}
	return len(p.c.Lines) > 0
}

// wasSent reports whether the payer has the claim: we sent it, or the payer
// before said it passed the claim on.
func (p *poster) wasSent(x *Claim) bool {
	i, v := x.coverage(p.rec.PayerID)
	if v.SubmittedOn != "" {
		return true
	}
	for _, k := range p.e.byClaim[x.ClaimID] {
		q := p.e.st.Postings[k]
		if at, _ := x.coverage(q.PayerID); at == i-1 && (q.ClaimStatus == "19" || q.ClaimStatus == "20" || q.ClaimStatus == "21") {
			return true
		}
	}
	return false
}

// billed is the code and modifiers we billed, which the payer may have changed.
func billed(l *edi835.Line) (string, []string) {
	if l.OrigCode != "" {
		return l.OrigCode, l.OrigMods
	}
	return l.Code, l.Mods
}

func (p *poster) date() string {
	for _, l := range p.c.Lines {
		if l.Date != "" {
			return l.Date
		}
	}
	return p.c.Date
}

func (p *poster) sameDay(c *Claim, day string) bool {
	for _, l := range c.Lines {
		if day != "" && p.e.trip[l.TripID].ServiceDate == day {
			return true
		}
	}
	return false
}

// target is one claim line, on this claim or on the other leg of its round trip.
type target struct {
	c *Claim
	l *ClaimLine
}

func (p *poster) post() {
	c := p.c
	if len(c.Problems) > 0 {
		p.holdAll("unreadable_claim", strings.Join(c.Problems, "; "))
		return
	}
	if c.Status == "25" { // a cost estimate, not an answer
		p.holdAll("estimate_only", "this is a predetermination, not a payment decision")
		return
	}
	if c.Last == "" && c.MemberID == "" && p.placed() == nil {
		p.holdAll("no_patient", "the payer's answer names no patient, so it cannot be checked against our claim")
		return
	}
	if code, why := p.find(); code != "" {
		p.holdAll(code, why)
		return
	}
	if c.Status == "22" {
		p.reverse()
		return
	}
	var claimAdj []Adjustment
	var claimAdjSum int64
	for _, a := range c.Adjs {
		claimAdj = append(claimAdj, Adjustment{a.Group, a.Reason, a.Cents})
		claimAdjSum += a.Cents
	}
	targets := p.targets()
	if len(c.Lines) == 0 { // answered for the claim as a whole
		var total int64
		for _, t := range targets {
			total += t.l.ChargeCents
		}
		if total != c.Charge {
			p.holdAll("charge_mismatch", fmt.Sprintf("the payer answered for %s and we billed %s", dollars(c.Charge), dollars(total)))
			return
		}
		if c.Charge-claimAdjSum != c.Paid {
			p.holdAll("claim_does_not_balance", fmt.Sprintf("charge less adjustments is %s and the payer says it paid %s", dollars(c.Charge-claimAdjSum), dollars(c.Paid)))
			return
		}
		p.write(0, "", targets, claimAdj, c.Remarks)
		return
	}
	var sumPaid, sumRoom int64
	broken, roomy := false, true
	room := make([]int64, len(c.Lines)) // what each line leaves unexplained
	paidW := make([]int64, len(c.Lines))
	for i, l := range c.Lines {
		sumPaid += l.Paid
		broken = broken || len(l.Problems) > 0
		room[i], paidW[i] = l.Charge-l.Paid, l.Paid
		for _, a := range l.Adjs {
			room[i] -= a.Cents
		}
		sumRoom += room[i]
		roomy = roomy && room[i] >= 0
	}
	// Reductions on the claim itself. The standard takes them off the lines'
	// payments. Some payers instead leave the lines short by the same amount.
	var extra [][]Adjustment
	offPaid := false
	if len(claimAdj) > 0 {
		switch {
		case !broken && roomy && sumRoom != 0 && sumRoom == claimAdjSum && sumPaid == c.Paid:
			extra, _ = spread(room, claimAdj)
		case !broken && sumRoom == 0 && sumPaid-claimAdjSum == c.Paid:
			extra, _ = spread(paidW, claimAdj)
			offPaid = true
		default:
			p.holdAll("claim_does_not_balance", "the claim has reductions of its own and its lines do not add up to it")
			return
		}
	}
	match := p.matchLines(targets)
	for i, l := range c.Lines {
		n := i + 1
		paid := l.Paid
		var adjs []Adjustment
		var sum int64
		for _, a := range l.Adjs {
			adjs = append(adjs, Adjustment{a.Group, a.Reason, a.Cents})
			sum += a.Cents
		}
		if extra != nil {
			for _, a := range extra[i] {
				adjs = append(adjs, a)
				sum += a.AmountCents
				if offPaid {
					paid -= a.AmountCents
				}
			}
		}
		switch {
		case len(l.Problems) > 0:
			p.hold("unreadable_line", n, paid, strings.Join(l.Problems, "; "))
		case l.Charge-sum != paid:
			p.hold("line_does_not_balance", n, paid, fmt.Sprintf("charge %s less adjustments %s is not the %s paid", dollars(l.Charge), dollars(sum), dollars(paid)))
		case l.Charge < 0 || paid < 0:
			p.hold("negative_line", n, paid, "a negative line outside a reversal")
		case len(match[i]) == 0:
			p.hold("no_line", n, paid, fmt.Sprintf("no line on claim %s matches %s for %s", p.claim.ClaimID, l.Code, dollars(l.Charge)))
		case l.Date != "" && !p.onDay(match[i], l.Date):
			p.hold("different_date", n, paid, fmt.Sprintf("the payer's service date %s is not the trip's", l.Date))
		default:
			p.write(n, l.Code, match[i], adjs, append(append([]string{}, l.Remarks...), c.Remarks...))
		}
	}
}

func (p *poster) onDay(ts []target, day string) bool {
	for _, t := range ts {
		if p.e.trip[t.l.TripID].ServiceDate == day {
			return true
		}
	}
	return false
}

// targets lists our lines the answer may cover: the claim's own, plus the other
// leg's when the payer answered both legs of a round trip under one number.
func (p *poster) targets() []target {
	var out []target
	for i := range p.claim.Lines {
		out = append(out, target{p.claim, &p.claim.Lines[i]})
	}
	own := p.claim.charge()
	if p.c.Charge == own {
		return out
	}
	for _, l := range p.claim.Lines {
		for _, other := range p.e.round[p.e.trip[l.TripID].RoundTripID] {
			_, v := other.coverage(p.rec.PayerID)
			if other == p.claim || v == nil || other.AgencyID != p.claim.AgencyID || own+other.charge() != p.c.Charge {
				continue
			}
			for i := range other.Lines {
				out = append(out, target{other, &other.Lines[i]})
			}
			return out
		}
	}
	return out
}

// place returns the origin and destination letters among the modifiers.
func place(mods []string) string {
	for _, m := range mods {
		if len(m) == 2 && strings.Contains("DEGHIJNPRSX", m[:1]) && strings.Contains("DEGHIJNPRSX", m[1:]) {
			return m
		}
	}
	return ""
}

// matchLines pairs each payer line with ours: by our line number, then one to
// one, then one payer line for both legs, then several payer lines for one of ours.
func (p *poster) matchLines(ts []target) [][]target {
	lines := p.c.Lines
	out := make([][]target, len(lines))
	used := make([]bool, len(ts))
	ours := func(l *edi835.Line, t target) bool {
		code, mods := billed(l)
		pl := place(mods)
		return code == t.l.Code && (pl == "" || place(t.l.Modifiers) == "" || pl == place(t.l.Modifiers))
	}
	for i, l := range lines {
		hit := -1
		for k, t := range ts {
			if l.ControlNo != "" && t.l.LineID == l.ControlNo && !used[k] && l.Charge == t.l.ChargeCents {
				if hit >= 0 {
					hit = -2
					break
				}
				hit = k
			}
		}
		if hit >= 0 {
			out[i], used[hit] = []target{ts[hit]}, true
		}
	}
	// Two passes, so a line that names its leg claims it before one that does not.
	for _, exact := range []bool{true, false} {
		for i, l := range lines {
			_, mods := billed(l)
			if out[i] != nil || exact != (place(mods) != "") {
				continue
			}
			for k, t := range ts {
				if !used[k] && l.Charge == t.l.ChargeCents && ours(l, t) {
					out[i], used[k] = []target{t}, true
					break
				}
			}
		}
	}
	for i, l := range lines { // merged legs
		if out[i] != nil {
			continue
		}
		code, _ := billed(l)
		var group []int
		var sum int64
		for k, t := range ts {
			if !used[k] && t.l.Code == code {
				group = append(group, k)
				sum += t.l.ChargeCents
			}
		}
		if len(group) > 1 && sum == l.Charge {
			for _, k := range group {
				out[i], used[k] = append(out[i], ts[k]), true
			}
		}
	}
	for k, t := range ts { // one of our lines answered in pieces
		if used[k] {
			continue
		}
		var group []int
		var sum int64
		for i, l := range lines {
			if out[i] == nil && len(l.Problems) == 0 && ours(l, t) {
				group = append(group, i)
				sum += l.Charge
			}
		}
		if len(group) > 1 && sum == t.l.ChargeCents {
			used[k] = true
			for _, i := range group {
				out[i] = []target{t}
			}
		}
	}
	return out
}

// named puts a payer's name and number into words.
func named(name, number string) string {
	switch {
	case number == "":
		return name
	case name == "":
		return "payer " + number
	}
	return name + " (number " + number + ")"
}

// write posts one payer line to one or more of ours. A posting id names a place
// in a payment, so a resent file posts only what the first copy could not.
func (p *poster) write(n int, code string, ts []target, adjs []Adjustment, remarks []string) {
	charges := make([]int64, len(ts))
	var total int64
	for i, t := range ts {
		charges[i] = t.l.ChargeCents
		total += charges[i]
	}
	perLine, paid := [][]Adjustment{adjs}, []int64(nil)
	if len(ts) == 1 && n > 0 {
		charges[0] = p.c.Lines[n-1].Charge // a piece of the line, when the payer split it
		left := charges[0]
		for _, a := range adjs {
			left -= a.AmountCents
		}
		paid = []int64{left}
	} else {
		perLine, paid = spread(charges, adjs)
	}
	list := make([]Posting, len(ts))
	var sum, oldSum int64
	old, same := 0, true
	for i, t := range ts {
		pc := code
		if pc == "" {
			pc = t.l.Code
		}
		q := Posting{PostingID: id("pst", p.answer, fmt.Sprint(n), t.c.ClaimID, t.l.LineID), AnswerID: p.answer, AgencyID: p.rec.AgencyID, TripID: t.l.TripID, ClaimID: t.c.ClaimID, LineID: t.l.LineID,
			PayerID: p.rec.PayerID, PayerClaimNo: p.c.PayerControl, Trace: p.rec.Trace, FileName: p.rec.FileName, Date: p.rec.Date, ClaimStatus: p.c.Status, PaidCode: pc,
			ChargeCents: charges[i], PaidCents: paid[i], Adjustments: perLine[i], Remarks: remarks, BillFirst: named(p.c.Before, p.c.BeforeID), Split: len(ts) > 1}
		if q.Adjustments == nil {
			q.Adjustments = []Adjustment{}
		}
		if t.c == p.claim && p.c.ID != t.c.ClaimID {
			q.ClaimRef = p.c.ID
		}
		list[i] = q
		sum += q.PaidCents
		if k, ok := p.e.posted[q.PostingID]; ok {
			old++
			x := p.e.st.Postings[k]
			oldSum += x.PaidCents
			same = same && x.PaidCents == q.PaidCents && x.ChargeCents == q.ChargeCents && fmt.Sprint(x.Adjustments) == fmt.Sprint(q.Adjustments)
		} else if ch, pd, ok := p.otherCopy(t); ok {
			old++
			oldSum += pd
			same = same && ch == q.ChargeCents && pd == q.PaidCents
		}
	}
	if old > 0 {
		p.r.OldLines += old
		p.posted += oldSum
		if !same || old != len(list) {
			p.hold("changed_on_resend", n, sum-oldSum, "this payment was posted before with different amounts; the first posting stands until a person looks")
		}
		return
	}
	for _, q := range list {
		p.e.add(q)
	}
	p.r.NewLines += len(list)
	p.posted += sum
}

// otherCopy finds what an earlier, damaged copy of this same payment posted to a
// line under a claim number that this copy does not have. One payment never
// pays a line twice just because its file was sent twice.
func (p *poster) otherCopy(t target) (charge, paid int64, found bool) {
	for _, k := range p.e.byClaim[t.c.ClaimID] {
		q := p.e.st.Postings[k]
		if q.LineID == t.l.LineID && q.PayerID == p.rec.PayerID && q.Trace == p.rec.Trace && q.Reverses == "" && !p.e.reversed[q.AnswerID] && !has(p.rec.Answers, q.AnswerID) {
			charge, paid, found = charge+q.ChargeCents, paid+q.PaidCents, true
		}
	}
	return
}

// reverse takes back one earlier answer whole. The payer's numbers must be that
// answer's numbers with the sign changed, or a person looks.
func (p *poster) reverse() {
	e := p.e
	rid := func(q Posting) string { return id("pst", p.answer, "reversal", q.PostingID) }
	if done := e.answers[p.answer]; len(done) > 0 {
		for _, k := range done {
			p.posted += e.st.Postings[k].PaidCents
		}
		p.r.OldLines += len(done)
		return
	}
	var before int64
	n := 0
	for _, k := range e.byClaim[p.claim.ClaimID] {
		if q := e.st.Postings[k]; q.PayerID == p.rec.PayerID && q.Trace == p.rec.Trace && q.Reverses != "" && !has(p.rec.Answers, q.AnswerID) {
			before += q.PaidCents
			n++
		}
	}
	if n > 0 && before == p.c.Paid { // a damaged copy of this payment already did it
		p.posted += before
		p.r.OldLines += n
		return
	}
	pick, rank := "", -1
	var order []string
	for _, k := range e.byClaim[p.claim.ClaimID] {
		order = addOnce(order, e.st.Postings[k].AnswerID)
	}
	for _, a := range order {
		if e.reversed[a] {
			continue
		}
		var paid, charge int64
		ok, sameNo := true, false
		for _, k := range e.answers[a] {
			q := e.st.Postings[k]
			ok = ok && q.PayerID == p.rec.PayerID && q.Reverses == ""
			sameNo = q.PayerClaimNo == p.c.PayerControl
			paid += q.PaidCents
			charge += q.ChargeCents
		}
		if !ok || paid != -p.c.Paid || charge != -p.c.Charge {
			continue
		}
		score := 0
		if sameNo {
			score = 1
		}
		if score >= rank { // same payer claim number first, then the latest
			pick, rank = a, score
		}
	}
	picks := []string{pick}
	if pick == "" { // one payment may have been posted in halves, from two damaged copies
		type sums struct {
			charge, paid int64
			ids          []string
		}
		by := map[string]*sums{}
		var traces []string
		for _, a := range order {
			for _, k := range e.answers[a] {
				q := e.st.Postings[k]
				if e.reversed[a] || q.Reverses != "" || q.PayerID != p.rec.PayerID || q.PayerClaimNo != p.c.PayerControl {
					continue
				}
				if by[q.Trace] == nil {
					by[q.Trace] = &sums{}
					traces = append(traces, q.Trace)
				}
				x := by[q.Trace]
				x.charge, x.paid, x.ids = x.charge+q.ChargeCents, x.paid+q.PaidCents, addOnce(x.ids, a)
			}
		}
		for _, tr := range traces {
			if x := by[tr]; x.charge == -p.c.Charge && x.paid == -p.c.Paid {
				pick, picks = x.ids[0], x.ids
			}
		}
	}
	if pick == "" {
		p.holdAll("reversal_without_match", fmt.Sprintf("no posted answer on claim %s has charge %s and payment %s to reverse", p.claim.ClaimID, dollars(-p.c.Charge), dollars(-p.c.Paid)))
		return
	}
	var take []int
	for _, a := range picks {
		take = append(take, e.answers[a]...)
	}
	for _, k := range take {
		q := e.st.Postings[k]
		q.PostingID, q.Reverses, q.AnswerID = rid(q), q.AnswerID, p.answer
		q.Trace, q.FileName, q.Date, q.ClaimStatus = p.rec.Trace, p.rec.FileName, p.rec.Date, "22"
		q.ChargeCents, q.PaidCents = -q.ChargeCents, -q.PaidCents
		adj := make([]Adjustment, len(q.Adjustments))
		for i, a := range q.Adjustments {
			adj[i] = Adjustment{a.Group, a.Reason, -a.AmountCents}
		}
		q.Adjustments = adj
		e.add(q)
		p.posted += q.PaidCents
		p.r.NewLines++
	}
}
