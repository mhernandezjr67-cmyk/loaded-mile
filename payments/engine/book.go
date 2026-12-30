package engine

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"loadedmile/demo/payments/x12"
)

// Entry is one movement on the books. Amount is the change in what is owed on
// the claim. Cash is the change in the bank.
type Entry struct {
	EntryID  string `json:"entry_id"`
	Date     string `json:"date"`
	Kind     string `json:"kind"`
	AgencyID string `json:"agency_id"`
	ClaimID  string `json:"claim_id,omitempty"`
	TripID   string `json:"trip_id,omitempty"`
	LineID   string `json:"line_id,omitempty"`
	PayerID  string `json:"payer_id,omitempty"`
	RemitID  string `json:"remit_id,omitempty"`
	Amount   Cents  `json:"amount_cents"`
	Cash     Cents  `json:"cash_cents"`
	Note     string `json:"note,omitempty"`
}

// Kinds of entry.
const (
	KindPayment     = "insurance_payment"
	KindReversal    = "payment_reversed"
	KindTakeback    = "payment_withheld"
	KindContract    = "contract_adjustment"
	KindSequester   = "sequestration"
	KindPatient     = "patient_payment"
	KindRefund      = "refund"
	KindWriteOff    = "write_off"
	KindHeld        = "held"
	KindInterest    = "interest"
	KindForward     = "carried_balance"
	KindProvider    = "provider_adjustment"
	KindUnexplained = "unexplained_difference"
)

// Held is money or an answer the engine would not post, and why.
type Held struct {
	HeldID     string   `json:"held_id"`
	File       string   `json:"file"`
	RemitID    string   `json:"remit_id"`
	AgencyID   string   `json:"agency_id,omitempty"`
	PayerID    string   `json:"payer_id,omitempty"`
	ClaimNo    string   `json:"claim_number_sent,omitempty"`
	ClaimID    string   `json:"claim_id,omitempty"`
	Code       string   `json:"code,omitempty"`
	Amount     Cents    `json:"amount_cents"`
	Reason     string   `json:"reason"`
	Why        string   `json:"why"`
	Candidates []string `json:"possible_claim_ids,omitempty"`
}

// answer is what one payer said about one claim line.
type answer struct {
	rs           *remit
	payer        *Payer
	rank         int
	status       string
	payerClaimNo string
	forwarded    bool
	charge, paid Cents
	code         string // the code the payer paid, when it changed ours
	adjs         []x12.Adj
	remarks      []string
	split        string // how a combined payment was divided, if it was
	date         string
	reversed     bool
	replaced     bool // a later answer took its place
	extra        bool // a second payment for the same thing
	cut, seq     Cents
	short        Cents // allowed below the agreed rate
	above        Cents // allowed above the agreed rate
	expected     Cents
	rated        bool
}

func (a *answer) sum(kind int) (n Cents) {
	for _, x := range a.adjs {
		if sortOf(x) == kind {
			n += x.Amount
		}
	}
	return n
}

func (a *answer) standing() bool { return !a.reversed && !a.replaced && !a.extra }

type line struct {
	*ClaimLine
	c       *claim
	answers []*answer
	owed    Cents // running balance, before patient money
	// Set by decisions a person made.
	refunded, forgiven Cents
}

// from returns the payer's answer that stands today, or nil.
func (l *line) from(payerID string) *answer {
	for _, a := range slices.Backward(l.answers) {
		if a.payer.PayerID == payerID && a.standing() {
			return a
		}
	}
	return nil
}

type claim struct {
	*Claim
	lines       []*line
	patientPaid Cents
	patientBack Cents // refunded to the patient
	held        []*Held
	takebacks   []*Takeback
	notes       []string
	status, why string
	forwardedTo string
	remitQMB    bool
	siblings    []*claim
}

func (c *claim) coverage(payerID string) *Coverage {
	for i := range c.Coverages {
		if c.Coverages[i].PayerID == payerID {
			return &c.Coverages[i]
		}
	}
	return nil
}

func (c *claim) charge() (n Cents) {
	for _, l := range c.lines {
		n += l.Charge
	}
	return n
}

func (c *claim) serviceDate() string {
	d := c.Trips[0].ServiceDate
	for _, t := range c.Trips {
		d = min(d, t.ServiceDate)
	}
	return d
}

func (c *claim) trip(id string) *Trip {
	for i := range c.Trips {
		if c.Trips[i].TripID == id {
			return &c.Trips[i]
		}
	}
	return nil
}

func (c *claim) note(format string, a ...any) {
	if s := fmt.Sprintf(format, a...); !slices.Contains(c.notes, s) {
		c.notes = append(c.notes, s)
	}
}

type engine struct {
	in      Input
	agency  map[string]*Agency
	payer   map[string]*Payer
	claims  []*claim
	byID    map[string]*claim
	byLoose map[string][]*claim // letters and digits only
	byWho   map[string][]*claim // patient and date
	docs    map[string][]*Document
	remits  []*remit
	ledger  []Entry
	byClaim map[string][]Entry
	held    []*Held
	ids     map[string]int
	carried map[string]Cents // money a payer said it would take later
	out     *Output

	verdicts map[string]*verdict
}

// hash makes an ID that stays the same as long as the facts behind it do.
func (e *engine) hash(prefix string, parts ...any) string {
	key := prefix
	for _, p := range parts {
		key += "\x00" + fmt.Sprint(p)
	}
	e.ids[key]++
	if n := e.ids[key]; n > 1 {
		key += fmt.Sprint("\x00#", n)
	}
	return prefix + "-" + digest(key)
}

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func (e *engine) post(x Entry) {
	x.EntryID = e.hash("en", x.Kind, x.RemitID, x.AgencyID, x.ClaimID, x.LineID, x.PayerID, x.Amount, x.Cash)
	e.ledger = append(e.ledger, x)
	if x.ClaimID != "" {
		e.byClaim[x.ClaimID] = append(e.byClaim[x.ClaimID], x)
	}
}

// postLine books something against one claim line and keeps its balance.
func (e *engine) postLine(l *line, kind string, amount, cash Cents, date string, rs *remit, note string) {
	x := Entry{Date: date, Kind: kind, AgencyID: l.c.AgencyID, ClaimID: l.c.ClaimID, TripID: l.TripID, LineID: l.LineID, Amount: amount, Cash: cash, Note: note}
	if rs != nil {
		x.RemitID, x.PayerID = rs.id, rs.payer.PayerID
	}
	l.owed += amount
	e.post(x)
}

func loose(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 32
		}
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func who(last, first, day string) string { return loose(last) + "|" + loose(first) + "|" + day }

func newEngine(in Input) *engine {
	e := &engine{in: in, agency: map[string]*Agency{}, payer: map[string]*Payer{}, byID: map[string]*claim{}, byLoose: map[string][]*claim{},
		byWho: map[string][]*claim{}, docs: map[string][]*Document{}, ids: map[string]int{}, carried: map[string]Cents{}, byClaim: map[string][]Entry{}, out: &Output{}}
	for i := range e.in.Agencies {
		e.agency[e.in.Agencies[i].AgencyID] = &e.in.Agencies[i]
	}
	for i := range e.in.Payers {
		e.payer[e.in.Payers[i].PayerID] = &e.in.Payers[i]
	}
	for i := range e.in.Documents {
		d := &e.in.Documents[i]
		e.docs[d.TripID] = append(e.docs[d.TripID], d)
	}
	for i := range e.in.Claims {
		c := &claim{Claim: &e.in.Claims[i]}
		for j := range c.Lines {
			c.lines = append(c.lines, &line{ClaimLine: &c.Lines[j], c: c, owed: c.Lines[j].Charge})
		}
		e.claims = append(e.claims, c)
		e.byID[c.ClaimID] = c
		e.byLoose[loose(c.ClaimID)] = append(e.byLoose[loose(c.ClaimID)], c)
		for _, day := range c.days() {
			k := who(c.Patient.LastName, c.Patient.FirstName, day)
			e.byWho[k] = append(e.byWho[k], c)
		}
	}
	slices.SortFunc(e.claims, func(a, b *claim) int { return cmp.Compare(a.ClaimID, b.ClaimID) })
	// A round trip billed as two claims: same patient, same day, same agency.
	for _, c := range e.claims {
		for _, day := range c.days() {
			for _, o := range e.byWho[who(c.Patient.LastName, c.Patient.FirstName, day)] {
				if o != c && o.AgencyID == c.AgencyID && o.Patient.BirthDate == c.Patient.BirthDate && !slices.Contains(c.siblings, o) {
					c.siblings = append(c.siblings, o)
				}
			}
		}
	}
	for _, p := range e.in.PatientPayments {
		c := e.byID[p.ClaimID]
		c.patientPaid += p.Amount
		e.post(Entry{Date: p.Date, Kind: KindPatient, AgencyID: c.AgencyID, ClaimID: c.ClaimID, Amount: -p.Amount, Cash: p.Amount, Note: "payment " + p.PaymentID})
	}
	return e
}

func (c *claim) days() []string {
	var out []string
	for _, t := range c.Trips {
		if !slices.Contains(out, t.ServiceDate) {
			out = append(out, t.ServiceDate)
		}
	}
	return out
}

// expected works out what the payer should allow for a line. ok is false when
// no rate is on file.
func (e *engine) expected(l *line, p *Payer) (Cents, bool) {
	day := l.c.serviceDate()
	if t := l.c.trip(l.TripID); t != nil {
		day = t.ServiceDate
	}
	var best *Rate
	for i := range e.in.Rates {
		r := &e.in.Rates[i]
		if r.PayerID != p.PayerID || r.Code != l.Code || r.From > day || r.To != "" && r.To < day || r.AgencyID != "" && r.AgencyID != l.c.AgencyID {
			continue
		}
		if best == nil || (r.AgencyID != "") && best.AgencyID == "" || (r.AgencyID != "") == (best.AgencyID != "") && r.From > best.From {
			best = r
		}
	}
	if best == nil {
		return 0, false
	}
	allowed := roundDiv(int64(best.AllowedCents)*l.UnitsTenths, 10)
	if best.PercentOfCharge > 0 {
		allowed = roundBP(l.Charge, best.PercentOfCharge)
	}
	if p.DialysisCutBP > 0 && l.basicNonEmergency() && strings.ContainsAny(place(l.Modifiers), "GJ") {
		allowed = roundBP(allowed, 10000-p.DialysisCutBP)
	}
	return min(allowed, l.Charge), true
}

// basicNonEmergency is true for a BLS non-emergency trip and its mileage.
func (l *line) basicNonEmergency() bool {
	if l.Code == "A0428" {
		return true
	}
	return isMileage(l.Code) && slices.ContainsFunc(l.c.lines, func(o *line) bool { return o.TripID == l.TripID && o.Code == "A0428" })
}
