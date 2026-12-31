// Package learning studies past trips, claims, denials, payments and biller
// decisions. It predicts denials, finds lost money, proposes rules and writes
// reports. It never sends a claim, moves money or turns a rule on by itself.
//
// IDs are text. Money is whole cents. Dates are YYYY-MM-DD.
package learning

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Book is everything the package reads. See README.md for each field.
type Book struct {
	MadeUp    bool       `json:"made_up_data"`
	AsOf      string     `json:"as_of"`
	Agencies  []Agency   `json:"agencies"`
	Payers    []Payer    `json:"payers"`
	Trips     []Trip     `json:"trips"`
	Claims    []Claim    `json:"claims"`
	Denials   []Denial   `json:"denials"`
	Payments  []Payment  `json:"payments"`
	Decisions []Decision `json:"decisions"`
	Questions []Question `json:"questions"`

	trips  map[string]*Trip
	claims map[string]*Claim
	payers map[string]*Payer
	byTrip map[string][]*Claim
	denied map[string][]*Denial
	paid   map[string][]*Payment
	redone map[string]bool // claim_id that a later claim replaced
}

type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
}

type Payer struct {
	PayerID         string `json:"payer_id"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`              // medicare, medicare_advantage, medicaid, commercial, auto, self_pay
	FilingLimitDays int    `json:"filing_limit_days"` // from the trip date; 0 means none
	AppealLimitDays int    `json:"appeal_limit_days"` // from the denial date; 0 means none
}

type Trip struct {
	TripID               string  `json:"trip_id"`
	AgencyID             string  `json:"agency_id"`
	ServiceDate          string  `json:"date_of_service"`
	PayerID              string  `json:"payer_id"`
	BaseCode             string  `json:"base_code"`
	Origin               string  `json:"origin"`
	Destination          string  `json:"destination"`
	Emergency            bool    `json:"emergency"`
	Repetitive           bool    `json:"repetitive"`
	MilesTenths          int     `json:"miles_tenths"`
	CrewID               string  `json:"crew_id"`
	ChartDoneOn          *string `json:"chart_done_on"`
	NotBillableReason    string  `json:"not_billable_reason"`
	ExpectedAllowedCents *int64  `json:"expected_allowed_cents"`
}

// Facts are the papers and checks as they stood at one moment: when a claim
// was sent, or when a biller decided. They are copies, never updated later, so
// nothing learned afterwards can leak into a prediction.
type Facts struct {
	Authorization string `json:"authorization"`  // on_file, missing, not_needed
	Certification string `json:"certification"`  // on_file, missing, not_needed
	Signature     string `json:"signature"`      // on_file, missing
	Eligibility   string `json:"eligibility"`    // active, inactive, other_payer, unchecked
	PickupAddress string `json:"pickup_address"` // complete, incomplete
	RunReport     string `json:"run_report"`     // attached, not_attached
}

type Claim struct {
	ClaimID              string  `json:"claim_id"`
	TripID               string  `json:"trip_id"`
	AgencyID             string  `json:"agency_id"`
	PayerID              string  `json:"payer_id"`
	CreatedOn            string  `json:"created_on"`
	SentOn               *string `json:"sent_on"`
	ReplacesClaimID      string  `json:"replaces_claim_id"`
	ChargeCents          int64   `json:"charge_cents"`
	ExpectedAllowedCents *int64  `json:"expected_allowed_cents"`
	Facts                Facts   `json:"facts"`
}

type Denial struct {
	DenialID    string  `json:"denial_id"`
	ClaimID     string  `json:"claim_id"`
	TripID      string  `json:"trip_id"`
	AgencyID    string  `json:"agency_id"`
	DeniedOn    string  `json:"denied_on"`
	ReasonCode  string  `json:"reason_code"` // group and number, such as CO-197
	AmountCents int64   `json:"amount_cents"`
	WorkedOn    *string `json:"worked_on"`
}

type Payment struct {
	PaymentID          string `json:"payment_id"`
	ClaimID            string `json:"claim_id"`
	TripID             string `json:"trip_id"`
	AgencyID           string `json:"agency_id"`
	PaidOn             string `json:"paid_on"`
	AllowedCents       int64  `json:"allowed_cents"`
	PaidCents          int64  `json:"paid_cents"`
	PatientCents       int64  `json:"patient_cents"`
	SequestrationCents int64  `json:"sequestration_cents"`
}

// Decision is one answer to one question, given by a person or by a rule.
type Decision struct {
	DecisionID string  `json:"decision_id"`
	TripID     string  `json:"trip_id"`
	ClaimID    string  `json:"claim_id"`
	AgencyID   string  `json:"agency_id"`
	PayerID    string  `json:"payer_id"` // the payer when the decision was made
	DecidedOn  string  `json:"decided_on"`
	MadeBy     string  `json:"made_by"` // person or rule
	BillerID   string  `json:"biller_id"`
	RuleID     string  `json:"rule_id"`
	Topic      string  `json:"topic"`
	Action     string  `json:"action"`
	UndoneOn   *string `json:"undone_on"`
	Facts      Facts   `json:"facts"`
}

// Question is waiting for an answer now.
type Question struct {
	QuestionID string `json:"question_id"`
	TripID     string `json:"trip_id"`
	ClaimID    string `json:"claim_id"`
	AgencyID   string `json:"agency_id"`
	PayerID    string `json:"payer_id"`
	AskedOn    string `json:"asked_on"`
	Topic      string `json:"topic"`
	Facts      Facts  `json:"facts"`
}

// Read loads and checks a book. It returns every problem it finds, not only the first.
func Read(r io.Reader) (*Book, error) {
	b := &Book{}
	if err := json.NewDecoder(r).Decode(b); err != nil {
		return nil, fmt.Errorf("the input is not valid JSON: %w", err)
	}
	return b, b.Prepare()
}

// ReadFile loads a book from disk.
func ReadFile(path string) (*Book, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// WriteJSON writes a file in one step, so a crash never leaves half a file.
func WriteJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteText(path, string(raw)+"\n")
}

// WriteText writes a file in one step.
func WriteText(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func validDate(s string) bool { _, err := time.Parse("2006-01-02", s); return err == nil }

func oneOf(v string, ok ...string) bool {
	for _, x := range ok {
		if v == x {
			return true
		}
	}
	return false
}

func (f Facts) problem() string {
	switch {
	case !oneOf(f.Authorization, "on_file", "missing", "not_needed"):
		return "authorization " + f.Authorization
	case !oneOf(f.Certification, "on_file", "missing", "not_needed"):
		return "certification " + f.Certification
	case !oneOf(f.Signature, "on_file", "missing"):
		return "signature " + f.Signature
	case !oneOf(f.Eligibility, "active", "inactive", "other_payer", "unchecked"):
		return "eligibility " + f.Eligibility
	case !oneOf(f.PickupAddress, "complete", "incomplete"):
		return "pickup_address " + f.PickupAddress
	case !oneOf(f.RunReport, "attached", "not_attached"):
		return "run_report " + f.RunReport
	}
	return ""
}

// Prepare checks the book and builds its lookups. Call it after building a Book by hand.
func (b *Book) Prepare() error {
	var bad []string
	no := func(format string, a ...any) { bad = append(bad, fmt.Sprintf(format, a...)) }
	if !b.MadeUp {
		return errors.New(`the input must say "made_up_data": true. This version is for made-up data only`)
	}
	if !validDate(b.AsOf) {
		return fmt.Errorf("as_of %q is not a YYYY-MM-DD date", b.AsOf)
	}
	agencies := map[string]bool{}
	seen := map[string]bool{}
	id := func(kind, v string) {
		if v == "" {
			no("a %s has no ID", kind)
		} else if seen[kind+v] {
			no("%s %s appears twice", kind, v)
		}
		seen[kind+v] = true
	}
	day := func(what, v string) {
		if !validDate(v) {
			no("%s: %q is not a YYYY-MM-DD date", what, v)
		}
	}
	dayp := func(what string, v *string) {
		if v != nil {
			day(what, *v)
		}
	}
	for _, a := range b.Agencies {
		id("agency", a.AgencyID)
		agencies[a.AgencyID] = true
	}
	b.trips, b.claims, b.payers = map[string]*Trip{}, map[string]*Claim{}, map[string]*Payer{}
	b.byTrip, b.denied, b.paid, b.redone = map[string][]*Claim{}, map[string][]*Denial{}, map[string][]*Payment{}, map[string]bool{}
	for i := range b.Payers {
		p := &b.Payers[i]
		id("payer", p.PayerID)
		b.payers[p.PayerID] = p
		if !oneOf(p.Kind, "medicare", "medicare_advantage", "medicaid", "commercial", "auto", "self_pay") {
			no("payer %s: kind %q is not known", p.PayerID, p.Kind)
		}
		if p.FilingLimitDays < 0 || p.AppealLimitDays < 0 {
			no("payer %s: a limit is negative", p.PayerID)
		}
	}
	payer := func(what, v string) {
		if b.payers[v] == nil {
			no("%s: payer %q is not in payers", what, v)
		}
	}
	// Charges and prices are never below zero, and nothing here is worth ten million dollars.
	// Payments may be negative: payers take money back.
	money := func(what string, below bool, l ...int64) {
		for _, v := range l {
			if v < 0 && !below || v > 1e9 || v < -1e9 {
				no("%s: %d cents is not a possible amount", what, v)
			}
		}
	}
	price := func(what string, v *int64) {
		if v != nil {
			money(what, false, *v)
		}
	}
	for i := range b.Trips {
		t := &b.Trips[i]
		price("trip "+t.TripID, t.ExpectedAllowedCents)
		if t.MilesTenths < 0 || t.MilesTenths > 1e6 {
			no("trip %s: %d tenths of a mile is not a possible distance", t.TripID, t.MilesTenths)
		}
		id("trip", t.TripID)
		b.trips[t.TripID] = t
		if !agencies[t.AgencyID] {
			no("trip %s: agency %q is not in agencies", t.TripID, t.AgencyID)
		}
		payer("trip "+t.TripID, t.PayerID)
		day("trip "+t.TripID, t.ServiceDate)
		dayp("trip "+t.TripID, t.ChartDoneOn)
	}
	// A row must belong to the same agency as its trip. This is what keeps one agency's numbers out of another's report.
	link := func(what, trip, agency string) {
		if t := b.trips[trip]; t == nil {
			no("%s: trip %q is not in trips", what, trip)
		} else if t.AgencyID != agency {
			no("%s: agency %q does not match its trip's agency %q", what, agency, t.AgencyID)
		}
	}
	for i := range b.Claims {
		c := &b.Claims[i]
		what := "claim " + c.ClaimID
		id("claim", c.ClaimID)
		b.claims[c.ClaimID] = c
		link(what, c.TripID, c.AgencyID)
		money(what, false, c.ChargeCents)
		price(what, c.ExpectedAllowedCents)
		payer(what, c.PayerID)
		day(what, c.CreatedOn)
		dayp(what, c.SentOn)
		if p := c.Facts.problem(); p != "" {
			no("%s: %s is not a known value", what, p)
		}
		b.byTrip[c.TripID] = append(b.byTrip[c.TripID], c)
	}
	for _, c := range b.Claims {
		if c.ReplacesClaimID == "" {
			continue
		}
		if old := b.claims[c.ReplacesClaimID]; old == nil || old.TripID != c.TripID {
			no("claim %s replaces %q, which is not a claim for the same trip", c.ClaimID, c.ReplacesClaimID)
		}
		b.redone[c.ReplacesClaimID] = true
	}
	claim := func(what, cid, trip string) {
		if c := b.claims[cid]; c == nil {
			no("%s: claim %q is not in claims", what, cid)
		} else if c.TripID != trip {
			no("%s: claim %q belongs to trip %q, not %q", what, cid, c.TripID, trip)
		}
	}
	for i := range b.Denials {
		d := &b.Denials[i]
		what := "denial " + d.DenialID
		id("denial", d.DenialID)
		link(what, d.TripID, d.AgencyID)
		money(what, false, d.AmountCents)
		claim(what, d.ClaimID, d.TripID)
		day(what, d.DeniedOn)
		dayp(what, d.WorkedOn)
		b.denied[d.ClaimID] = append(b.denied[d.ClaimID], d)
	}
	for i := range b.Payments {
		p := &b.Payments[i]
		what := "payment " + p.PaymentID
		id("payment", p.PaymentID)
		link(what, p.TripID, p.AgencyID)
		money(what, true, p.AllowedCents, p.PaidCents, p.PatientCents, p.SequestrationCents)
		claim(what, p.ClaimID, p.TripID)
		day(what, p.PaidOn)
		b.paid[p.ClaimID] = append(b.paid[p.ClaimID], p)
	}
	for _, d := range b.Decisions {
		what := "decision " + d.DecisionID
		id("decision", d.DecisionID)
		link(what, d.TripID, d.AgencyID)
		if d.ClaimID != "" {
			claim(what, d.ClaimID, d.TripID)
		}
		payer(what, d.PayerID)
		day(what, d.DecidedOn)
		dayp(what, d.UndoneOn)
		if !oneOf(d.MadeBy, "person", "rule") {
			no("%s: made_by %q must be person or rule", what, d.MadeBy)
		}
		if d.MadeBy == "rule" && d.RuleID == "" {
			no("%s: made by a rule but has no rule_id", what)
		}
		if p := d.Facts.problem(); p != "" {
			no("%s: %s is not a known value", what, p)
		}
	}
	for _, q := range b.Questions {
		what := "question " + q.QuestionID
		id("question", q.QuestionID)
		link(what, q.TripID, q.AgencyID)
		payer(what, q.PayerID)
		day(what, q.AskedOn)
		if p := q.Facts.problem(); p != "" {
			no("%s: %s is not a known value", what, p)
		}
	}
	if len(bad) > 0 {
		n := len(bad)
		if n > 20 {
			bad = append(bad[:20], fmt.Sprintf("and %d more", n-20))
		}
		return fmt.Errorf("the input has %d problems:\n  %s", n, strings.Join(bad, "\n  "))
	}
	for _, l := range b.denied {
		sort.Slice(l, func(i, j int) bool { return l[i].DeniedOn < l[j].DeniedOn })
	}
	for _, l := range b.paid {
		sort.Slice(l, func(i, j int) bool { return l[i].PaidOn < l[j].PaidOn })
	}
	return nil
}

// At returns the book as it looked at the end of an earlier day. Anything that
// happened later is gone, which is what makes a test on past data fair.
func (b *Book) At(date string) *Book {
	if date >= b.AsOf {
		date = b.AsOf
	}
	n := &Book{MadeUp: b.MadeUp, AsOf: date, Agencies: b.Agencies, Payers: b.Payers}
	cut := func(p *string) *string {
		if p != nil && *p > date {
			return nil
		}
		return p
	}
	for _, t := range b.Trips {
		if t.ServiceDate <= date {
			t.ChartDoneOn = cut(t.ChartDoneOn)
			n.Trips = append(n.Trips, t)
		}
	}
	for _, c := range b.Claims {
		if c.CreatedOn <= date {
			c.SentOn = cut(c.SentOn)
			n.Claims = append(n.Claims, c)
		}
	}
	for _, d := range b.Denials {
		if d.DeniedOn <= date {
			d.WorkedOn = cut(d.WorkedOn)
			n.Denials = append(n.Denials, d)
		}
	}
	for _, p := range b.Payments {
		if p.PaidOn <= date {
			n.Payments = append(n.Payments, p)
		}
	}
	for _, d := range b.Decisions {
		if d.DecidedOn <= date {
			d.UndoneOn = cut(d.UndoneOn)
			n.Decisions = append(n.Decisions, d)
		}
	}
	for _, q := range b.Questions {
		if q.AskedOn <= date {
			n.Questions = append(n.Questions, q)
		}
	}
	if err := n.Prepare(); err != nil {
		panic("learning: a checked book failed its own check: " + err.Error())
	}
	return n
}

func toTime(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }

// AddDays moves a date.
func AddDays(s string, n int) string { return toTime(s).AddDate(0, 0, n).Format("2006-01-02") }

// Days counts from a to b.
func Days(a, b string) int { return int(toTime(b).Sub(toTime(a)).Hours() / 24) }

func dollars(c int64) string {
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

func showDate(s string) string { return toTime(s).Format("Jan 2") }

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	if strings.HasSuffix(one, "y") && !strings.HasSuffix(one, "ay") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(one, "y"))
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// share is n of d in whole percent, rounded.
func share(n, d int) string {
	if d == 0 {
		return "none"
	}
	return fmt.Sprintf("%d%%", (200*n+d)/(2*d))
}

// Reason groups denial codes by what a biller has to do about them.
type Reason struct {
	Key, Words, Fix string
	Codes           []string
}

// Reasons is the full list. Codes are X12 claim adjustment reason codes. A code not listed here counts as "other".
var Reasons = []Reason{
	{"authorization", "No prior authorization", "Get the authorization number before sending.", []string{"197"}},
	{"coverage", "Wrong or inactive coverage", "Run eligibility again for the trip date and bill the plan it names.", []string{"22", "27", "109"}},
	{"information", "Something on the claim is missing or wrong", "Check the pickup address, modifiers and member ID against the chart.", []string{"4", "16"}},
	{"necessity", "Payer doubts the ambulance was needed", "Have a person read the crew's note and the certification before sending.", []string{"50"}},
	{"document", "Payer wants a document", "Attach the run report.", []string{"252"}},
	{"late", "Filed too late", "Send it today. If the limit has passed, look for proof of an earlier filing.", []string{"29"}},
	{"duplicate", "Payer sees a duplicate", "Check for another claim for the same ride.", []string{"18"}},
	{"other", "Another reason", "Read the denial code.", nil},
}

func reasonOf(code string) Reason {
	if i := strings.LastIndex(code, "-"); i >= 0 {
		code = code[i+1:]
	}
	for _, r := range Reasons {
		if oneOf(code, r.Codes...) {
			return r
		}
	}
	return Reasons[len(Reasons)-1]
}

func reasonByKey(k string) Reason {
	for _, r := range Reasons {
		if r.Key == k {
			return r
		}
	}
	return Reasons[len(Reasons)-1]
}
