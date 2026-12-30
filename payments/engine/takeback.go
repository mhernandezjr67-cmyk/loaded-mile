package engine

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"loadedmile/demo/payments/x12"
)

// Takeback is money a payer paid and then took away again.
type Takeback struct {
	TakebackID   string   `json:"takeback_id"`
	ClaimID      string   `json:"claim_id,omitempty"`
	LineIDs      []string `json:"line_ids"`
	AgencyID     string   `json:"agency_id"`
	PayerID      string   `json:"payer_id"`
	RemitID      string   `json:"remit_id"`
	How          string   `json:"how"` // reversal or withheld
	Date         string   `json:"date"`
	Amount       Cents    `json:"taken_cents"`
	Repaid       Cents    `json:"paid_again_cents"`
	Net          Cents    `json:"net_loss_cents"`
	PaidOn       string   `json:"first_paid_on,omitempty"`
	DaysAfter    int      `json:"days_after_payment,omitempty"`
	PastLimit    bool     `json:"past_payer_limit"`
	RespondBy    string   `json:"respond_by,omitempty"`
	Reasons      []string `json:"reasons"`
	Status       string   `json:"status"`
	NextStep     string   `json:"next_step"`
	payer        *Payer
	reference    string
	unexplaining bool
}

// ProviderLevel is money moved on the whole payment instead of on one claim.
type ProviderLevel struct {
	RemitID     string `json:"remit_id"`
	AgencyID    string `json:"agency_id,omitempty"`
	PayerID     string `json:"payer_id,omitempty"`
	Code        string `json:"code"`
	Meaning     string `json:"meaning"`
	Reference   string `json:"reference,omitempty"`
	ClaimID     string `json:"claim_id,omitempty"`
	Cash        Cents  `json:"cash_cents"` // below zero means the payment was lowered
	NeedsPerson bool   `json:"needs_person"`
}

var providerWords = map[string]string{
	"WO": "Taken back for an earlier overpayment", "FB": "Balance carried to or from another payment", "L6": "Interest",
	"72": "Refund the agency sent, now credited", "CS": "Adjustment", "J1": "Not payable", "50": "Late charge", "AM": "Applied to borrower's account",
	"LE": "Levy", "IR": "Tax withholding", "AP": "Advance payment", "B2": "Rebate", "90": "Early payment allowance", "E3": "Withholding", "LS": "Lump sum", "BD": "Bad debt adjustment",
}

func (c *claim) takeback(rs *remit, how string) *Takeback {
	for _, t := range c.takebacks {
		if t.RemitID == rs.id && t.How == how {
			return t
		}
	}
	t := &Takeback{ClaimID: c.ClaimID, AgencyID: c.AgencyID, PayerID: rs.payer.PayerID, RemitID: rs.id, How: how, Date: rs.postDate, payer: rs.payer}
	c.takebacks = append(c.takebacks, t)
	return t
}

// byReference finds the claim a payment-level code talks about.
func (e *engine) byReference(p *Payer, ref string) *claim {
	key := loose(ref)
	if key == "" {
		return nil
	}
	var found *claim
	for _, c := range e.claims {
		hit := loose(c.ClaimID) == key
		for _, l := range c.lines {
			for _, a := range l.answers {
				icn := loose(a.payerClaimNo)
				hit = hit || a.payer == p && len(icn) >= 8 && strings.Contains(key, icn)
			}
		}
		if hit {
			if found != nil && found != c {
				return nil
			}
			found = c
		}
	}
	return found
}

func (e *engine) postProvider(rs *remit, p x12.ProviderAdj) {
	cash := -p.Amount
	rs.provider += cash
	if !rs.funded || p.Amount == 0 {
		return
	}
	item := ProviderLevel{RemitID: rs.id, PayerID: idOr(rs.payer), Code: p.Code, Reference: p.Ref, Cash: cash, Meaning: cmp.Or(providerWords[p.Code], "Code "+p.Code+", which the engine does not know")}
	if rs.agency != nil {
		item.AgencyID = rs.agency.AgencyID
	}
	book := func(kind string, cash Cents, c *claim) {
		x := Entry{Date: rs.postDate, Kind: kind, AgencyID: item.AgencyID, PayerID: item.PayerID, RemitID: rs.id, Cash: cash, Note: item.Meaning}
		if c != nil {
			x.ClaimID = c.ClaimID
		}
		e.post(x)
	}
	defer func() { e.out.ProviderLevel = append(e.out.ProviderLevel, item) }()
	var c *claim
	if rs.payer != nil {
		c = e.byReference(rs.payer, p.Ref)
	}
	if c != nil && c.AgencyID == item.AgencyID {
		item.ClaimID = c.ClaimID
	} else {
		c = nil
	}
	general := item.PayerID + "\x00" + item.AgencyID + "\x00"
	own := general + item.ClaimID
	switch p.Code {
	case "L6":
		book(KindInterest, cash, c)
	case "FB":
		e.carried[own] += cash
		book(KindForward, cash, c)
	case "WO":
		if p.Amount < 0 {
			e.giveBack(rs, c, cash, &item, book)
			return
		}
		left := p.Amount
		// The claim may already show this loss, from a reversal the payer carried
		// forward. Collecting it now must not count it twice.
		keys := []string{own}
		if own != general && slices.ContainsFunc(c.takebacks, func(t *Takeback) bool { return t.How == "reversal" }) {
			keys = append(keys, general)
		}
		for _, k := range keys {
			if use := min(left, e.carried[k]); use > 0 {
				e.carried[k] -= use
				left -= use
				book(KindForward, -use, c)
			}
		}
		if left > 0 {
			e.withhold(rs, c, left, &item, book)
		}
	default:
		item.NeedsPerson = true
		book(KindProvider, cash, c)
	}
}

// withhold books money kept back for an earlier claim.
func (e *engine) withhold(rs *remit, c *claim, amount Cents, item *ProviderLevel, book func(string, Cents, *claim)) {
	var lines []*line
	var paid []Cents
	var sum Cents
	if c != nil {
		for _, l := range c.lines {
			var n Cents
			for _, a := range l.answers {
				if a.payer == rs.payer && !a.reversed {
					n += a.paid
				}
			}
			for _, t := range c.takebacks {
				if t.How == "withheld" && slices.Contains(t.LineIDs, l.LineID) {
					n = max(0, n-t.byLine(l.LineID, e))
				}
			}
			if n > 0 {
				lines, paid, sum = append(lines, l), append(paid, n), sum+n
			}
		}
	}
	if amount > sum {
		// Not tied to money on the books. Keep it off every claim until a person looks.
		item.NeedsPerson = true
		book(KindProvider, -amount, c)
		t := &Takeback{AgencyID: item.AgencyID, PayerID: item.PayerID, RemitID: rs.id, How: "withheld", Date: rs.postDate, Amount: amount, payer: rs.payer, reference: item.Reference, unexplaining: true}
		if c != nil {
			t.ClaimID = c.ClaimID
			c.takebacks = append(c.takebacks, t)
		} else {
			e.out.Takebacks = append(e.out.Takebacks, t)
		}
		return
	}
	t := c.takeback(rs, "withheld")
	for i, part := range share(amount, paid) {
		if part == 0 {
			continue
		}
		e.postLine(lines[i], KindTakeback, part, -part, rs.postDate, rs, "kept back from this payment")
		t.Amount += part
		t.LineIDs = append(t.LineIDs, lines[i].LineID)
		for _, a := range lines[i].answers {
			if a.payer == rs.payer && a.paid > 0 {
				t.PaidOn = a.date
			}
		}
	}
}

func (t *Takeback) byLine(id string, e *engine) (n Cents) {
	for _, x := range e.byClaim[t.ClaimID] {
		if x.Kind == KindTakeback && x.LineID == id && x.RemitID == t.RemitID {
			n += x.Amount
		}
	}
	return n
}

// giveBack books money a payer returns after a takeback.
func (e *engine) giveBack(rs *remit, c *claim, cash Cents, item *ProviderLevel, book func(string, Cents, *claim)) {
	left := cash
	if c != nil {
		for _, t := range c.takebacks {
			if t.How != "withheld" || t.unexplaining || t.payer != rs.payer {
				continue
			}
			use := min(left, t.Amount-t.Repaid)
			var lines []*line
			var w []Cents
			for _, l := range c.lines {
				if n := t.byLine(l.LineID, e); n > 0 {
					lines, w = append(lines, l), append(w, n)
				}
			}
			if use <= 0 || len(lines) == 0 {
				continue
			}
			for i, part := range share(use, w) {
				if part != 0 {
					e.postLine(lines[i], KindTakeback, -part, part, rs.postDate, rs, "returned by the payer")
				}
			}
			t.Repaid += use
			left -= use
		}
	}
	if left > 0 {
		item.NeedsPerson = true
		book(KindProvider, left, c)
	}
}

// takebacks finishes every takeback with its size, limits and next step.
func (e *engine) finishTakebacks() {
	list := e.out.Takebacks
	for _, c := range e.claims {
		list = append(list, c.takebacks...)
	}
	for _, t := range list {
		if t.LineIDs == nil {
			t.LineIDs = []string{}
		}
		t.Reasons = []string{}
		c := e.byID[t.ClaimID]
		if t.How == "reversal" {
			for _, id := range t.LineIDs {
				for _, l := range c.lines {
					if l.LineID != id {
						continue
					}
					if a := l.from(t.PayerID); a != nil {
						t.Repaid += a.paid
						for _, x := range a.adjs {
							if sortOf(x) == adjDenial && !slices.Contains(t.Reasons, x.Tag()) {
								t.Reasons = append(t.Reasons, x.Tag())
							}
						}
					}
				}
			}
		}
		t.Net = t.Amount - t.Repaid
		if t.PaidOn != "" {
			t.DaysAfter = daysBetween(t.PaidOn, t.Date)
		}
		if t.payer != nil {
			t.RespondBy = addDays(t.Date, t.payer.AppealDays)
			t.PastLimit = t.payer.TakebackDays > 0 && t.DaysAfter > t.payer.TakebackDays
		}
		switch {
		case t.unexplaining:
			t.Status = "open"
			t.NextStep = fmt.Sprintf("Ask the payer what reference %q is for. No payment of that size is on the books.", t.reference)
		case t.Net <= 0:
			t.Status, t.NextStep = "made_whole", "Nothing to do. A payment for the same lines still stands."
		case t.PastLimit:
			t.Status = "open"
			t.NextStep = fmt.Sprintf("Dispute it. The payer took the money back %d days after paying, and its limit is %d.", t.DaysAfter, t.payer.TakebackDays)
		case len(t.Reasons) > 0:
			t.Status, t.NextStep = "open", "Work it as a denial. The reason and the evidence are in denials.json."
		default:
			t.Status, t.NextStep = "open", "Ask the payer for the reason in writing before the deadline."
		}
		t.TakebackID = e.hash("tb", t.ClaimID, t.RemitID, t.How, t.reference, t.Amount)
	}
	slices.SortStableFunc(list, func(a, b *Takeback) int {
		return cmp.Or(cmp.Compare(a.ClaimID, b.ClaimID), cmp.Compare(a.Date, b.Date), cmp.Compare(a.How, b.How))
	})
	e.out.Takebacks = list
}
