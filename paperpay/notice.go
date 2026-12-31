package main

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Notice is one payment notice on paper: a check (or a transfer, or no money at
// all) and what it says about each trip. Amounts are whole cents and written as
// they stand on the paper; only Back turns them round.
type Notice struct {
	ID       string  `json:"notice_id"`
	Version  int     `json:"version"` // counts changes, so that two people cannot write over each other
	AgencyID string  `json:"agency_id"`
	PayerID  string  `json:"payer_id"`
	Kind     string  `json:"kind"`   // check, transfer or no_money
	Number   string  `json:"number"` // of the check or transfer
	Date     string  `json:"date"`
	Total    int64   `json:"total_cents"`
	Doc      string  `json:"doc_id,omitempty"` // the mailroom's number for the scan
	Hints    []Hint  `json:"read_by_mailroom,omitempty"`
	Entries  []Entry `json:"trips"`
	Others   []Other `json:"others"`
	Status   string  `json:"status"` // draft, done or cancelled
	Fixes    string  `json:"puts_right,omitempty"`
	FixedBy  string  `json:"put_right_by,omitempty"`
	By       string  `json:"started_by"`
	On       string  `json:"started_on"`
	DoneBy   string  `json:"done_by,omitempty"`
	DoneOn   string  `json:"done_on,omitempty"`
	File     string  `json:"file_name,omitempty"`
	Slip     string  `json:"slip_id,omitempty"` // the deposit the check went to the bank with
}

// Hint is what the mailroom read on the scan about one trip. It is shown, never used.
type Hint struct {
	ClaimID string `json:"claim_id"`
	Patient string `json:"patient_name"`
	Day     string `json:"service_date"`
	Billed  *int64 `json:"billed_cents"`
	Allowed *int64 `json:"allowed_cents"`
	Paid    *int64 `json:"paid_cents"`
	Owes    *int64 `json:"patient_owes_cents"`
}

// Entry is what the notice says about one claim.
type Entry struct {
	ClaimID    string `json:"claim_id"` // the number this payer has for it
	PayerClaim string `json:"payer_claim_number"`
	Back       bool   `json:"taken_back,omitempty"` // the payer takes an earlier answer back
	Again      bool   `json:"answered_before,omitempty"`
	Lines      []Line `json:"lines"`
	Split      bool   `json:"split_by_us,omitempty"` // the notice had one sum for the trip
}

type Line struct {
	LineID string `json:"line_id"`
	Paid   int64  `json:"paid_cents"`
	Why    []Why  `json:"not_paid"`
}

// Why is a part of a charge that was not paid, and the payer's reason.
type Why struct {
	Kind  string `json:"why"`            // a word from the table below, or "code"
	Code  string `json:"code,omitempty"` // such as CO-45, only with "code"
	Cents int64  `json:"amount_cents"`
}

// Other is money on the notice that belongs to no line of a trip.
type Other struct {
	Kind    string `json:"kind"` // interest, kept_back, or given_back: money kept back before, and now returned
	ClaimID string `json:"claim_id,omitempty"`
	Cents   int64  `json:"amount_cents"`
}

// Reason is a plain word for one of the national reason codes.
type Reason struct{ Kind, Code, Say string }

// The five that stand on nearly every notice come first; they have a column each.
var reasons = []Reason{
	{"contract", "CO-45", "Above the plan's price"},
	{"deductible", "PR-1", "Deductible"},
	{"coinsurance", "PR-2", "Coinsurance"},
	{"copay", "PR-3", "Copay"},
	{"other_insurance", "OA-23", "Another insurance paid it"},
	{"not_covered", "CO-96", "Not covered, and the notice does not say that the patient owes it"},
	{"not_covered_patient", "PR-96", "Not covered, the patient owes it"},
	{"no_approval", "CO-197", "No approval was asked for before the ride"},
	{"not_needed", "CO-50", "They say an ambulance was not needed"},
	{"too_late", "CO-29", "The claim came too late"},
	{"no_cover_that_day", "CO-27", "The insurance had ended"},
	{"not_theirs", "CO-109", "Another insurance has to pay this"},
	{"benefit_used_up", "PR-119", "The benefit is used up"},
	{"twice", "CO-18", "They have this claim twice"},
	{"facts_missing", "CO-16", "They want more information"},
}

var aCode = regexp.MustCompile(`^(CO|PR|OA|PI)-([1-9][0-9]{0,2}|[A-Z][0-9]{1,2})$`)

func (w *Why) code() (group, reason string, ok bool) {
	c := w.Code
	if w.Kind != "code" {
		i := slices.IndexFunc(reasons, func(r Reason) bool { return r.Kind == w.Kind })
		if i < 0 {
			return "", "", false
		}
		c = reasons[i].Code
	}
	if !aCode.MatchString(c) {
		return "", "", false
	}
	return c[:2], c[3:], true
}

// Claim is one claim a payer has from us, as app's books have it.
type Claim struct {
	ID       string      `json:"claim_id"`
	AgencyID string      `json:"agency_id"`
	PayerID  string      `json:"payer_id"`
	Trips    []string    `json:"trip_ids"`
	Patient  string      `json:"patient_name"` // Last, First
	Member   string      `json:"member_id"`
	Day      string      `json:"service_date"`
	Order    int         `json:"payer_order"` // 1 when this payer comes first
	Sent     string      `json:"sent_on"`
	Lines    []ClaimLine `json:"lines"`
	Cents    int64       `json:"charge_cents"`
	Answered []string    `json:"answered_on"`         // the days this payer's answers were booked
	Paid     int64       `json:"paid_cents"`          // what it has paid so far
	Theirs   []string    `json:"payer_claim_numbers"` // the payer's own numbers for it
	Why      string      `json:"why_not,omitempty"`
}

type ClaimLine struct {
	LineID string   `json:"line_id"`
	Trip   string   `json:"trip_id"`
	Code   string   `json:"code"`
	Mods   []string `json:"modifiers"`
	Tenths int64    `json:"units_tenths"`
	Cents  int64    `json:"charge_cents"`
	Day    string   `json:"service_date"`
}

func isDay(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Format(time.DateOnly) == s && s > "2000"
}

func money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

const most = 1_000_000_000 // ten million dollars; more on one line is a slip of the finger

var aNumber = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,29}$`)

// sum is what a notice adds up to so far.
func (n *Notice) sum() (cents int64) {
	for _, e := range n.Entries {
		cents += e.paid()
	}
	for _, o := range n.Others {
		if o.Kind == "kept_back" {
			cents -= o.Cents
		} else {
			cents += o.Cents
		}
	}
	return
}

func (e *Entry) paid() (cents int64) {
	for _, l := range e.Lines {
		cents += l.Paid
	}
	if e.Back {
		return -cents
	}
	return
}

// head checks what stands at the top of a notice.
func (n *Notice) head(today string) (bad []string) {
	need := func(ok bool, what string) {
		if !ok {
			bad = append(bad, what)
		}
	}
	need(slices.Contains([]string{"check", "transfer", "no_money"}, n.Kind), "Say whether a check came, a transfer, or no money.")
	need(isDay(n.Date) && n.Date <= today, "The date on the notice is missing, or it is still to come.")
	if n.Kind == "no_money" {
		need(n.Total == 0, "With no money the total is $0.00.")
	} else {
		need(aNumber.MatchString(n.Number), "The check or transfer number is missing. Letters, digits and hyphens, up to 30.")
		need(n.Total > 0 && n.Total <= most, "The total of the check is missing.")
	}
	return bad
}

// trouble names everything that keeps the notice from going out. The claims are
// those the notice names, by number.
func (n *Notice) trouble(claims map[string]*Claim, today string) (bad []string) {
	bad = n.head(today)
	if len(n.Entries)+len(n.Others) == 0 {
		return append(bad, "No trip is entered yet.")
	}
	seen := map[string]bool{}
	for i := range n.Entries {
		e := &n.Entries[i]
		say := func(format string, a ...any) {
			bad = append(bad, fmt.Sprintf("Claim %s: ", e.ClaimID)+fmt.Sprintf(format, a...))
		}
		c := claims[e.ClaimID]
		if c == nil || c.AgencyID != n.AgencyID || c.PayerID != n.PayerID {
			say("this payer has no such claim from this agency.")
			continue
		}
		key := fmt.Sprint(e.ClaimID, e.Back)
		if seen[key] {
			say("it is on this notice twice.")
		}
		seen[key] = true
		if len(e.PayerClaim) > 30 {
			say("the payer's own claim number is too long.")
		}
		if n.Fixes == "" { // to put our own notice right, both are expected
			switch {
			case e.Back && len(c.Answered) == 0:
				say("nothing is booked that they could take back.")
			case !e.Back && len(c.Answered) > 0 && !e.Again:
				say("this payer has answered it before, on %s. If this is one more answer, say so.", strings.Join(c.Answered, " and "))
			}
		}
		if len(e.Lines) != len(c.Lines) {
			say("it has %d lines and %d are entered.", len(c.Lines), len(e.Lines))
			continue
		}
		for j, l := range e.Lines {
			b := c.Lines[j]
			if l.LineID != b.LineID {
				say("line %d is not one of ours.", j+1)
				continue
			}
			rest := b.Cents - l.Paid
			if l.Paid < 0 || l.Paid > most {
				say("%s: the amount paid cannot be right.", b.Code)
			}
			for _, w := range l.Why {
				if _, _, ok := w.code(); !ok {
					say("%s: %q is not a reason we know.", b.Code, strings.TrimSpace(w.Kind+" "+w.Code))
				}
				if w.Cents == 0 || w.Cents < 0 && l.Paid <= b.Cents || max(w.Cents, -w.Cents) > most {
					say("%s: an amount that was not paid cannot be right.", b.Code)
				}
				rest -= w.Cents
			}
			switch {
			case rest > 0:
				say("%s: we charged %s, and %s of it is not explained.", b.Code, money(b.Cents), money(rest))
			case rest < 0:
				say("%s: we charged %s, and the notice explains %s too much.", b.Code, money(b.Cents), money(-rest))
			}
		}
	}
	for _, o := range n.Others {
		if !slices.Contains([]string{"interest", "kept_back", "given_back"}, o.Kind) || o.Cents <= 0 || o.Cents > most {
			bad = append(bad, "Interest, or money kept back or given back: the amount is missing.")
		}
		if o.Kind != "interest" && claims[o.ClaimID] == nil {
			bad = append(bad, fmt.Sprintf("Money kept back or given back: this payer has no claim %q. Find it by the payer's own number, by name or by day.", o.ClaimID))
		}
	}
	if d := n.Total - n.sum(); d != 0 && len(bad) == 0 {
		if d > 0 {
			bad = append(bad, fmt.Sprintf("The check is %s and the trips add up to %s. %s is missing.", money(n.Total), money(n.sum()), money(d)))
		} else {
			bad = append(bad, fmt.Sprintf("The check is %s and the trips add up to %s. That is %s too much.", money(n.Total), money(n.sum()), money(-d)))
		}
	}
	return bad
}

// share cuts an amount in the proportion of the weights. The parts add up to it to
// the cent, and no part is larger than its weight when the amount fits.
func share(cents int64, weights []int64) []int64 {
	var all int64
	for _, w := range weights {
		all += w
	}
	out := make([]int64, len(weights))
	if all == 0 {
		if len(out) > 0 {
			out[0] = cents
		}
		return out
	}
	type piece struct {
		i    int
		rest int64
	}
	left, order := cents, []piece{}
	for i, w := range weights {
		out[i] = cents * w / all // up to 10^9 times 10^9 fits
		left -= out[i]
		order = append(order, piece{i, cents * w % all})
	}
	sort.SliceStable(order, func(a, b int) bool { return order[a].rest > order[b].rest })
	for i := 0; left > 0; i, left = i+1, left-1 {
		out[order[i].i]++
	}
	return out
}

// spread lays one sum for a whole claim over its lines by what each cost. Each
// reason is laid over what is still unexplained, so that every line comes out even.
func spread(c *Claim, paid int64, why []Why) []Line {
	rest := []int64{}
	out := []Line{}
	for _, l := range c.Lines {
		rest, out = append(rest, l.Cents), append(out, Line{LineID: l.LineID, Why: []Why{}})
	}
	for i, x := range share(paid, rest) {
		out[i].Paid = x
		rest[i] -= x
	}
	for _, w := range why {
		for i, x := range share(w.Cents, rest) {
			if x != 0 {
				out[i].Why = append(out[i].Why, Why{w.Kind, w.Code, x})
				rest[i] -= x
			}
		}
	}
	return out
}
