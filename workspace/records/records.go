// Package records is the agreement between the biller's screen and the parts
// that keep the real records: charting, claims, payments and mail. The screen
// only reads through Source, so any part that can fill a Trip can plug in.
package records

import (
	"fmt"
	"strings"
)

// Source is where trips come from.
type Source interface {
	// About describes the book: today's date, agencies and people.
	About() About
	// Each calls f once for every trip, in any order, from one goroutine. It
	// must be quick, because the whole index is built from it at start.
	Each(f func(Summary) error) error
	// Trip returns everything on one trip, or ErrNotFound.
	Trip(agencyID, tripID string) (*Trip, error)
}

// ErrNotFound means there is no such trip.
var ErrNotFound = fmt.Errorf("no such trip")

type About struct {
	AsOf     string   `json:"as_of"`
	MadeUp   bool     `json:"made_up"`
	Agencies []Agency `json:"agencies"`
	Users    []User   `json:"users"`
}

type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
}

type User struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
}

// Summary is one line in a list. It holds what search looks at, plus anything
// on the trip that needs a person.
type Summary struct {
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	ClaimID       string `json:"claim_id"`
	PatientName   string `json:"patient_name"` // Last, First
	BirthDate     string `json:"birth_date"`
	MemberID      string `json:"member_id"`
	DateOfService string `json:"date_of_service"`
	Payer         string `json:"payer"`
	Service       string `json:"service"` // such as A0429
	Status        string `json:"status"`  // one of Statuses
	StatusText    string `json:"status_text"`
	ChargeCents   int64  `json:"charge_cents"`
	BalanceCents  int64  `json:"balance_cents"`
	Recent        []Did  `json:"recent"` // what the software did in the last 14 days, oldest first
	Items         []Item `json:"items"`
}

// Did is one thing the software did, in short. The Event with the same record_id
// has the reason and the proof.
type Did struct {
	RecordID string `json:"record_id"`
	At       string `json:"at"`
	Kind     string `json:"kind"`
	Did      string `json:"did"`
}

// Statuses a trip can have.
var Statuses = map[string]string{
	"needs_person": "Needs a person", "with_payer": "With the payer", "with_patient": "With the patient",
	"with_agency": "With the agency", "sending": "Going out", "closed": "Closed",
}

// Trip is everything on one trip. Every part has a record_id, unique on the
// trip, so a reason can point at the exact place that proves it.
type Trip struct {
	Summary
	Patient  Patient   `json:"patient"`
	Chart    Chart     `json:"chart"`
	Claim    Claim     `json:"claim"`
	Payments []Payment `json:"payments"`
	Papers   []Paper   `json:"papers"`
	History  []Event   `json:"history"`
}

type Patient struct {
	Sex     string `json:"sex"`
	Address string `json:"address"`
	Phone   string `json:"phone"`
}

type Chart struct {
	Unit     string    `json:"unit"`
	Crew     []string  `json:"crew"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Sections []Section `json:"sections"` // dispatch, story, care, vitals, miles
}

type Section struct {
	RecordID string `json:"record_id"`
	Title    string `json:"title"`
	Text     string `json:"text"`
}

type Claim struct {
	RecordID    string  `json:"record_id"`
	SentOn      string  `json:"sent_on"` // empty until it is sent
	PayerNumber string  `json:"payer_claim_number"`
	Diagnoses   []Code  `json:"diagnoses"`
	Lines       []Line  `json:"lines"`
	Checks      []Check `json:"checks"`
	Replies     []Reply `json:"replies"`
}

type Code struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

type Line struct {
	RecordID    string   `json:"record_id"`
	HCPCS       string   `json:"hcpcs"`
	Text        string   `json:"text"`
	Modifiers   []string `json:"modifiers"`
	Units       string   `json:"units"`
	ChargeCents int64    `json:"charge_cents"`
}

type Check struct {
	RecordID string `json:"record_id"`
	Name     string `json:"name"`
	Result   string `json:"result"` // pass, stop or note
	Text     string `json:"text"`
}

type Reply struct {
	RecordID string `json:"record_id"`
	On       string `json:"on"`
	From     string `json:"from"`
	Text     string `json:"text"`
}

// Payment is anything that moved money, or refused to.
type Payment struct {
	RecordID    string `json:"record_id"`
	On          string `json:"on"`
	Kind        string `json:"kind"` // payment, denial, adjustment, takeback, patient_payment, statement
	From        string `json:"from"`
	AmountCents int64  `json:"amount_cents"`
	Code        string `json:"code"`
	Text        string `json:"text"`
}

type Paper struct {
	RecordID string `json:"record_id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	On       string `json:"on"`
	State    string `json:"state"` // on_file, problem or missing
	Text     string `json:"text"`
}

// Autopilot is the user_id of the software itself.
const Autopilot = "autopilot"

// Event is one thing somebody did. Every event by Autopilot has a reason and proof.
type Event struct {
	RecordID string  `json:"record_id"`
	At       string  `json:"at"`
	UserID   string  `json:"user_id"`
	Kind     string  `json:"kind"`
	Did      string  `json:"did"`
	Reason   string  `json:"reason"`
	Proof    []Proof `json:"proof"`
}

// Proof points at a record. Quote is the exact words in it that matter, or empty
// when the whole record is the proof.
type Proof struct {
	RecordID string `json:"record_id"`
	Label    string `json:"label"`
	Quote    string `json:"quote"`
}

// Item is one thing that needs a person.
type Item struct {
	ItemID      string   `json:"item_id"`
	Queue       string   `json:"queue"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Why         string   `json:"why"`
	AmountCents int64    `json:"amount_cents"`
	Since       string   `json:"since"`
	Due         string   `json:"due"`
	DueWhy      string   `json:"due_why"`
	Rule        Rule     `json:"rule"`
	Proof       []Proof  `json:"proof"`
	Answers     []Answer `json:"answers"`
	OwnerID     string   `json:"owner_id"`
}

// Rule is what the answer has to respect. URL is empty when it is the agency's or
// the plan's own rule rather than a public one.
type Rule struct {
	Text  string `json:"text"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Answer is one choice. The first is the one the software suggests.
type Answer struct {
	AnswerID string `json:"answer_id"`
	Label    string `json:"label"`
	Together string `json:"together"`  // the label when many items are answered at once, if it differs
	Says     string `json:"says"`      // how the history will tell it
	Next     string `json:"next"`      // what happens after
	WaitDays int    `json:"wait_days"` // 0 settles it, otherwise it comes back after this many days
	MeetsDue bool   `json:"meets_due"` // the answer itself meets the deadline, such as sending the appeal
	Input    *Input `json:"input"`
}

// Input is something the person has to type for an answer to mean anything.
type Input struct {
	Label string `json:"label"`
	Type  string `json:"type"` // text or date
	Hint  string `json:"hint"`
}

// Queue is one kind of work.
type Queue struct {
	Queue string `json:"queue"`
	Name  string `json:"name"`
	Text  string `json:"text"`
}

// Queues, in the order a trip meets them.
var Queues = []Queue{
	{"papers", "Papers", "A certification, authorization or signature is missing or will not hold up."},
	{"coverage", "Coverage", "Who pays, and who pays first, is not settled."},
	{"details", "Patient details", "A name, birth date or address is missing or wrong."},
	{"coding", "Coding", "The records disagree about what to bill."},
	{"sentback", "Sent back", "The clearinghouse or the payer refused the claim before looking at it."},
	{"denials", "Denials", "The payer said no and the answer takes judgment."},
	{"money", "Money", "A payment does not match, or has to go back."},
	{"patients", "Patient bills", "A patient asked for something, or the statements have run out."},
	{"quiet", "Gone quiet", "The payer took the claim and never answered."},
	{"odd", "Second look", "Someone said the software got it wrong."},
}

// Text flattens any record on the trip to plain words. Search, the ask box and
// the proof check all read the same words.
func (t *Trip) Text(recordID string) (title, text string, ok bool) {
	for _, r := range t.All() {
		if r.RecordID == recordID {
			return r.Title, r.Text, true
		}
	}
	return "", "", false
}

// Record is any record as plain words.
type Record struct {
	RecordID string `json:"record_id"`
	Area     string `json:"area"` // chart, claim, payments, papers or history
	Title    string `json:"title"`
	On       string `json:"on"`
	Text     string `json:"text"`
}

// All lists every record on the trip as plain words.
func (t *Trip) All() []Record {
	out := []Record{}
	for _, s := range t.Chart.Sections {
		out = append(out, Record{s.RecordID, "chart", s.Title, t.DateOfService, s.Text})
	}
	c := t.Claim
	diag := []string{}
	for _, d := range c.Diagnoses {
		diag = append(diag, d.Code+" "+d.Text)
	}
	sent := "It has not been sent."
	if c.SentOn != "" {
		sent = "Sent on " + c.SentOn + "."
	}
	out = append(out, Record{c.RecordID, "claim", "Claim " + t.ClaimID, c.SentOn, fmt.Sprintf("Claim %s to %s for %s. %s Diagnoses: %s.", t.ClaimID, t.Payer, Money(t.ChargeCents), sent, strings.Join(diag, ", "))})
	for _, l := range c.Lines {
		out = append(out, Record{l.RecordID, "claim", l.HCPCS + " line", c.SentOn, fmt.Sprintf("%s, %s. Modifiers %s. Units %s. Charge %s.", l.HCPCS, l.Text, strings.Join(l.Modifiers, " "), l.Units, Money(l.ChargeCents))})
	}
	for _, k := range c.Checks {
		out = append(out, Record{k.RecordID, "claim", k.Name + " check", c.SentOn, k.Text})
	}
	for _, r := range c.Replies {
		out = append(out, Record{r.RecordID, "claim", "Reply from " + r.From, r.On, r.Text})
	}
	for _, p := range t.Payments {
		out = append(out, Record{p.RecordID, "payments", PaymentNames[p.Kind] + ", " + p.From, p.On, strings.TrimSpace(p.Code + " " + p.Text)})
	}
	for _, p := range t.Papers {
		out = append(out, Record{p.RecordID, "papers", p.Title, p.On, p.Text})
	}
	for _, e := range t.History {
		on, _, _ := strings.Cut(e.At, "T")
		out = append(out, Record{e.RecordID, "history", e.Did, on, strings.TrimSpace(e.Did + ". " + e.Reason)})
	}
	return out
}

// PaymentNames are the words for each kind of payment record.
var PaymentNames = map[string]string{
	"payment": "Payment", "denial": "Denial", "adjustment": "Adjustment", "takeback": "Takeback", "patient_payment": "Patient payment", "statement": "Statement",
}

// Money writes whole cents for a person.
func Money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	d := fmt.Sprint(c / 100)
	for i := len(d) - 3; i > 0; i -= 3 {
		d = d[:i] + "," + d[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, d, c%100)
}

// Check says what is wrong with a trip, or nil. A part that fills in trips can
// run it in its own tests: it is what keeps every reason tied to real proof.
func (t *Trip) Check() error {
	if t.AgencyID == "" || t.TripID == "" {
		return fmt.Errorf("a trip needs agency_id and trip_id")
	}
	seen := map[string]string{}
	for _, r := range t.All() {
		if r.RecordID == "" {
			return fmt.Errorf("trip %s: %q has no record_id", t.TripID, r.Title)
		}
		if _, twice := seen[r.RecordID]; twice {
			return fmt.Errorf("trip %s: record_id %q is used twice", t.TripID, r.RecordID)
		}
		seen[r.RecordID] = r.Text
	}
	proof := func(what string, ps []Proof) error {
		if len(ps) == 0 {
			return fmt.Errorf("trip %s: %s has no proof", t.TripID, what)
		}
		for _, p := range ps {
			text, ok := seen[p.RecordID]
			if !ok {
				return fmt.Errorf("trip %s: %s points at %q, which is not there", t.TripID, what, p.RecordID)
			}
			if !strings.Contains(text, p.Quote) {
				return fmt.Errorf("trip %s: %s quotes %q, but %s says %q", t.TripID, what, p.Quote, p.RecordID, text)
			}
			if p.Label == "" {
				return fmt.Errorf("trip %s: %s has a proof with no label", t.TripID, what)
			}
		}
		return nil
	}
	for _, e := range t.History {
		if e.UserID != Autopilot {
			continue
		}
		if e.Reason == "" {
			return fmt.Errorf("trip %s: %q has no reason", t.TripID, e.Did)
		}
		if err := proof(fmt.Sprintf("%q", e.Did), e.Proof); err != nil {
			return err
		}
	}
	for _, d := range t.Recent {
		if _, ok := seen[d.RecordID]; !ok || d.Did == "" {
			return fmt.Errorf("trip %s: recent points at %q, which is not there", t.TripID, d.RecordID)
		}
	}
	queues := map[string]bool{}
	for _, q := range Queues {
		queues[q.Queue] = true
	}
	for _, it := range t.Items {
		if it.ItemID == "" || !queues[it.Queue] || it.Title == "" || it.Why == "" || len(it.Answers) == 0 || len(it.Answers) > 9 {
			return fmt.Errorf("trip %s: item %q needs an ID, a known queue, a title, a reason and 1 to 9 answers", t.TripID, it.ItemID)
		}
		if err := proof("item "+it.ItemID, it.Proof); err != nil {
			return err
		}
	}
	return nil
}
