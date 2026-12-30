package engine

import (
	"cmp"
	"fmt"
	"slices"

	"loadedmile/demo/payments/x12"
)

// row is one payment line after any claim-level adjustment has been handed out.
type row struct {
	x12.Line
	whole bool // the payer sent no lines, only a claim total
	bad   string
}

func (r *row) balances() bool { return r.Charge-r.Paid == adjTotal(r.Adjs) }

func adjTotal(list []x12.Adj) (n Cents) {
	for _, a := range list {
		n += a.Amount
	}
	return n
}

func (e *engine) hold(rs *remit, rc *x12.Claim, c *claim, code string, amount Cents, reason, why string, options []string) {
	h := &Held{File: rs.file, RemitID: rs.id, PayerID: idOr(rs.payer), Code: code, Amount: amount, Reason: reason, Why: why, Candidates: options}
	if rs.agency != nil {
		h.AgencyID = rs.agency.AgencyID
	}
	if rc != nil {
		h.ClaimNo = rc.ClaimNo
	}
	if c != nil {
		h.ClaimID = c.ClaimID
		c.held = append(c.held, h)
	}
	h.HeldID = e.hash("hd", rs.id, h.ClaimNo, code, amount, reason)
	e.held = append(e.held, h)
	rs.heldCash += amount
	if rs.funded && amount != 0 {
		x := Entry{Date: rs.postDate, Kind: KindHeld, AgencyID: h.AgencyID, PayerID: h.PayerID, RemitID: rs.id, Cash: amount, Note: why}
		if c != nil {
			x.ClaimID = c.ClaimID
		}
		e.post(x)
	}
}

// postAll works every payment, oldest first.
func (e *engine) postAll() {
	order := slices.Clone(e.remits)
	slices.SortStableFunc(order, func(a, b *remit) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.Trace, b.Trace), cmp.Compare(a.file, b.file))
	})
	for _, rs := range order {
		if rs.copyOf != nil || rs.status == StatusTest {
			continue
		}
		// Reversals first, so a correction in the same payment lands on a clean line.
		for _, back := range []bool{true, false} {
			for i := range rs.Claims {
				if rc := &rs.Claims[i]; (rc.Status == "22") == back {
					e.postClaim(rs, rc)
				}
			}
		}
		for _, p := range rs.ProviderAdjs {
			e.postProvider(rs, p)
		}
	}
}

func (e *engine) postClaim(rs *remit, rc *x12.Claim) {
	all := func(c *claim, reason, why string, options []string) {
		e.hold(rs, rc, c, "", rc.Paid, reason, why, options)
	}
	if rs.payer == nil {
		all(nil, "payer_not_on_file", fmt.Sprintf("no payer on file matches %q", rs.PayerName), nil)
		return
	}
	c, reason, why, options := e.findClaim(rs, rc)
	if c == nil {
		all(nil, reason, why, options)
		return
	}
	switch {
	case len(rc.Problems) > 0:
		all(c, "damaged_data", rc.Problems[0], nil)
		return
	case rs.agency == nil:
		all(c, "agency_not_on_file", "the payment is made out to an agency that is not on file", nil)
		return
	case c.AgencyID != rs.agency.AgencyID:
		all(c, "wrong_agency", fmt.Sprintf("the claim belongs to agency %s but the money went to %s", c.AgencyID, rs.agency.AgencyID), nil)
		return
	case c.coverage(rs.payer.PayerID) == nil:
		all(c, "payer_not_on_claim", rs.payer.Name+" is not one of this claim's payers", nil)
		return
	}
	back := rc.Status == "22"
	rows, bad := layOut(*rc, back)
	if bad != "" {
		all(c, "claim_does_not_add_up", bad, nil)
		return
	}
	left := rc.Paid
	used := map[*line]bool{}
	for i := range rows {
		r := &rows[i]
		cash := r.Paid
		if back {
			cash = -cash
		}
		left -= cash
		if reason, why := e.postRow(rs, rc, c, r, used, back); reason != "" {
			e.hold(rs, rc, c, r.Code, cash, reason, why, nil)
		}
	}
	if left != 0 {
		e.hold(rs, rc, c, "", left, "claim_does_not_add_up", fmt.Sprintf("the claim total and its lines differ by %s", left), nil)
	}
	if rc.Forwarded != "" || slices.Contains([]string{"19", "20", "21"}, rc.Status) || hasAny(rc.Remarks, forwardedRemarks) {
		c.forwardedTo = cmp.Or(rc.Forwarded, "the next payer")
	}
}

// layOut turns a claim payment into rows that each stand on their own. It moves
// claim-level adjustments down to the lines. For a reversal every sign is
// flipped, so the rest of the code sees the payment being undone.
func layOut(rc x12.Claim, back bool) (rows []row, bad string) {
	sign := Cents(1)
	if back {
		sign = -1
	}
	flip := func(list []x12.Adj) []x12.Adj {
		out := slices.Clone(list)
		for i := range out {
			out[i].Amount *= sign
		}
		return out
	}
	top := flip(rc.Adjs)
	if len(rc.Lines) == 0 {
		r := row{Line: x12.Line{Charge: rc.Charge * sign, Paid: rc.Paid * sign, Adjs: top, Remarks: rc.Remarks}, whole: true}
		if !r.balances() {
			return nil, fmt.Sprintf("charge %s less adjustments %s is not the payment of %s", r.Charge, adjTotal(top), r.Paid)
		}
		return []row{r}, ""
	}
	var gap, paid []Cents
	var gaps, pays Cents
	for _, l := range rc.Lines {
		r := row{Line: l}
		r.Charge, r.Paid, r.Adjs = l.Charge*sign, l.Paid*sign, flip(l.Adjs)
		r.Remarks = slices.Concat(l.Remarks, rc.Remarks)
		if len(l.Problems) > 0 {
			r.bad = l.Problems[0]
		}
		rows = append(rows, r)
		g := r.Charge - r.Paid - adjTotal(r.Adjs)
		gap, paid, gaps, pays = append(gap, g), append(paid, r.Paid), gaps+g, pays+r.Paid
	}
	if len(top) == 0 {
		return rows, ""
	}
	var amounts []Cents
	for _, a := range top {
		amounts = append(amounts, a.Amount)
	}
	total := adjTotal(top)
	give := func(cells [][]Cents, lower bool) {
		for k, part := range cells {
			for i, v := range part {
				if v == 0 {
					continue
				}
				rows[i].Adjs = append(rows[i].Adjs, x12.Adj{Group: top[k].Group, Reason: top[k].Reason, Amount: v})
				if lower {
					rows[i].Paid -= v
				}
			}
		}
	}
	switch {
	case gaps == total && pays == rc.Paid*sign:
		// The lines are short by exactly the claim-level amount: fill the gaps.
		if cells, ok := spread(amounts, gap); ok {
			give(cells, false)
			return rows, ""
		}
	case gaps == 0 && pays-total == rc.Paid*sign:
		// The lines are complete, and the claim-level amount comes off the payment.
		kept := append(slices.Clone(amounts), pays-total)
		if cells, ok := spread(kept, paid); ok {
			give(cells[:len(amounts)], true)
			return rows, ""
		}
	}
	return nil, "the claim-level adjustments cannot be tied to its lines"
}

// postRow books one line, or says why it cannot.
func (e *engine) postRow(rs *remit, rc *x12.Claim, c *claim, r *row, used map[*line]bool, back bool) (reason, why string) {
	switch {
	case r.bad != "":
		return "damaged_data", r.bad
	case !r.balances():
		return "line_does_not_add_up", fmt.Sprintf("charge %s less adjustments %s is not the payment of %s", r.Charge, adjTotal(r.Adjs), r.Paid)
	case r.Charge < 0 || r.Paid < 0:
		return "negative_payment", "the line is negative, but the payer did not mark it as a reversal"
	}
	var t target
	if r.whole {
		if t = wholeClaim(c, r.Charge); len(t.lines) == 0 {
			return "line_not_matched", fmt.Sprintf("the payer sent only a claim total of %s, and the claim is for %s", r.Charge, c.charge())
		}
	} else if t, why = findLines(c, &r.Line, used); why != "" {
		return "line_not_matched", why
	}
	for _, l := range t.lines {
		if l.c.coverage(rs.payer.PayerID) == nil {
			return "payer_not_on_claim", rs.payer.Name + " is not one of the payers on claim " + l.c.ClaimID
		}
	}
	parts, split, ok := divide(r, t)
	if !ok {
		return "line_not_matched", "the payer combined trips and mixed plus and minus adjustments, so they cannot be divided safely"
	}
	if back {
		return e.undo(rs, t.lines, parts, used)
	}
	if !rs.funded && r.Paid != 0 {
		return "money_not_in_bank", rs.why
	}
	for i, l := range t.lines {
		used[l] = true
		cov := l.c.coverage(rs.payer.PayerID)
		a := parts[i]
		a.rs, a.payer, a.rank, a.status, a.payerClaimNo, a.remarks, a.split = rs, rs.payer, cov.Rank, rc.Status, rc.PayerClaimNo, r.Remarks, split
		a.date = rs.Date
		if r.OrigCode != "" && r.OrigCode != r.Code {
			a.code = r.Code
		}
		if l.c != c {
			l.c.note("%s put this payment on claim %s, the other leg of the round trip", rs.payer.Name, c.ClaimID)
		}
		if hasAny(r.Remarks, qmbRemarks) {
			l.c.remitQMB = true
		}
		e.record(l, a)
	}
	rs.posted += r.Paid
	return "", ""
}

// wholeClaim picks the lines a claim total covers.
func wholeClaim(c *claim, charge Cents) target {
	list, sum := slices.Clone(c.lines), c.charge()
	const how = "the payer sent only a claim total; it was divided by what each line charged"
	if sum == charge {
		return target{list, how}
	}
	for _, s := range c.siblings {
		list, sum = append(list, s.lines...), sum+s.charge()
		if sum == charge {
			return target{list, how}
		}
	}
	return target{}
}

// divide splits one payment line over the claim lines it covers, to the penny.
func divide(r *row, t target) (parts []*answer, split string, ok bool) {
	for _, l := range t.lines {
		parts = append(parts, &answer{charge: l.Charge})
	}
	if len(t.lines) == 1 {
		parts[0].paid, parts[0].adjs = r.Paid, r.Adjs
		return parts, t.split, true
	}
	room := make([]Cents, len(t.lines))
	for i, l := range t.lines {
		room[i] = l.Charge
	}
	split = t.split
	var adjs []x12.Adj
	for _, a := range r.Adjs {
		// A refusal worth exactly one trip refused that trip, not half of each.
		if i := refusedLeg(a, t.lines, room); i >= 0 {
			parts[i].adjs, room[i] = append(parts[i].adjs, a), 0
			split = "the payer combined the trips and refused exactly one; the later trip was taken as the refused one"
			continue
		}
		adjs = append(adjs, a)
	}
	amounts := []Cents{r.Paid}
	for _, a := range adjs {
		amounts = append(amounts, a.Amount)
	}
	cells, ok := spread(amounts, room)
	if !ok {
		return nil, "", false
	}
	for i := range parts {
		parts[i].paid = cells[0][i]
		for k, a := range adjs {
			if v := cells[k+1][i]; v != 0 {
				parts[i].adjs = append(parts[i].adjs, x12.Adj{Group: a.Group, Reason: a.Reason, Amount: v})
			}
		}
	}
	return parts, split, true
}

func refusedLeg(a x12.Adj, lines []*line, room []Cents) int {
	if sortOf(a) != adjDenial {
		return -1
	}
	code := lines[0].Code
	hit := -1
	for i, l := range lines {
		if l.Code != code {
			return -1
		}
		if room[i] > 0 && l.Charge == a.Amount {
			hit = i
		}
	}
	return hit
}

// record books an answer that has passed every check.
func (e *engine) record(l *line, a *answer) {
	id := a.payer.PayerID
	old := l.from(id)
	a.expected, a.rated = e.expected(l, a.payer)
	l.answers = append(l.answers, a)
	if old != nil && old.paid > 0 {
		// The payer already paid this line and took nothing back.
		a.extra = true
		if a.paid > 0 {
			e.postLine(l, KindPayment, -a.paid, a.paid, a.rs.postDate, a.rs, "second payment for the same line")
			l.c.note("%s paid %s twice", a.payer.Name, l.Code)
		} else {
			l.c.note("%s answered %s again after paying it; the first payment still stands", a.payer.Name, l.Code)
		}
		return
	}
	if old != nil {
		old.replaced = true
		e.unpost(l, old, a.rs, "replaced by a newer answer")
	}
	if a.paid > 0 {
		e.postLine(l, KindPayment, -a.paid, a.paid, a.rs.postDate, a.rs, a.split)
	}
	agreed, share, seq := a.sum(adjContract), a.sum(adjCostShare), a.sum(adjSequester)
	denied := a.sum(adjDenial)
	first := a.sum(adjPriorPayer) == 0 && !slices.ContainsFunc(l.answers, func(o *answer) bool { return o != a && o.rank < a.rank && o.standing() })
	if first {
		// A payer that comes later in line may have answered as if it were first.
		// Its price cut no longer counts once the real first payer has spoken.
		for _, o := range l.answers {
			if o.rank > a.rank && o.standing() && o.sum(adjPriorPayer) == 0 {
				e.unpost(l, o, a.rs, "the first payer has now answered")
			}
		}
		a.seq = min(seq, roundBP(a.paid+seq, a.payer.SequesterBP)+1)
		a.seq = max(a.seq, 0)
		a.cut = agreed
		if a.rated && denied == 0 {
			shown := a.paid + share + seq
			switch gap := a.expected - shown + (seq - a.seq); {
			case gap > 1:
				a.short = gap
				a.cut = min(agreed, l.Charge-a.expected)
			case gap < -1:
				a.above = -gap
			}
		}
	} else {
		// A second payer's price cut repeats the first one's. Only what is still
		// open can be cut again, and never the patient's part or a short payment
		// still in dispute. Medicaid's answer is payment in full, whatever it pays.
		if a.payer.Kind == Medicaid {
			agreed += a.sum(adjPriorPayer)
		}
		open := l.owed - share - denied
		for _, o := range l.answers {
			if o != a && o.standing() {
				open -= o.short
			}
		}
		a.cut = max(0, min(agreed, open))
	}
	if a.cut != 0 {
		e.postLine(l, KindContract, -a.cut, 0, a.rs.postDate, a.rs, "")
	}
	if a.seq != 0 {
		e.postLine(l, KindSequester, -a.seq, 0, a.rs.postDate, a.rs, "")
	}
}

func (e *engine) unpost(l *line, a *answer, rs *remit, note string) {
	if a.cut != 0 {
		e.postLine(l, KindContract, a.cut, 0, rs.postDate, rs, note)
	}
	if a.seq != 0 {
		e.postLine(l, KindSequester, a.seq, 0, rs.postDate, rs, note)
	}
	a.cut, a.seq = 0, 0
}

// undo books a reversal. It must match a payment that is on the books.
func (e *engine) undo(rs *remit, lines []*line, parts []*answer, used map[*line]bool) (reason, why string) {
	var olds []*answer
	var cash Cents
	for i, l := range lines {
		var old *answer
		for _, a := range slices.Backward(l.answers) {
			if a.payer.PayerID == rs.payer.PayerID && !a.reversed && !a.replaced && a.paid == parts[i].paid {
				old = a
				break
			}
		}
		if old == nil {
			return "nothing_to_reverse", fmt.Sprintf("the payer is taking back %s for %s, but no payment of that amount is on the books", parts[i].paid, l.Code)
		}
		olds, cash = append(olds, old), cash+old.paid
	}
	if !rs.funded && cash != 0 {
		return "money_not_in_bank", rs.why
	}
	for i, l := range lines {
		used[l] = true
		old := olds[i]
		if old.paid != 0 {
			e.postLine(l, KindReversal, old.paid, -old.paid, rs.postDate, rs, "taken back by the payer")
			t := l.c.takeback(rs, "reversal")
			t.Amount += old.paid
			t.LineIDs = append(t.LineIDs, l.LineID)
			t.PaidOn = old.date
		}
		e.unpost(l, old, rs, "the payment was taken back")
		old.reversed = true
	}
	rs.posted -= cash
	return "", ""
}
