package book

import (
	"fmt"
	"strings"
	"time"
)

// Request asks to place one patient's debt. Another part sends it after a person has approved.
type Request struct {
	MessageID     string  `json:"message_id"`
	AgencyID      string  `json:"agency_id"`
	TripID        string  `json:"trip_id"`
	ClaimID       string  `json:"claim_id"`
	CollectorID   string  `json:"collector_id"` // empty: the first that may work
	AskedBy       string  `json:"asked_by"`
	ApprovedBy    string  `json:"approved_by"`
	ApprovedOn    string  `json:"approved_on"`
	DateOfService string  `json:"date_of_service"`
	Action        string  `json:"action"`  // what the billing rules say about this trip: bill, hold, do_not_bill or review
	BillTo        string  `json:"bill_to"` // patient, guardian or estate
	Paused        []Pause `json:"paused"`  // open pauses. Must be there, and empty
	Debtor        Debtor  `json:"debtor"`

	Statements    []string `json:"statements"`           // the day each one went out
	ItemizedOn    string   `json:"itemized_bill_on"`     // the day a bill with each service and its price went out
	BankruptcyOn  string   `json:"bankruptcy_on"`        // filed, if ever
	BankruptcyEnd string   `json:"bankruptcy_end"`       // empty, dismissed or discharged
	DiedOn        string   `json:"died_on"`              //
	Amounts       Amounts  `json:"amounts"`              //
	LastStatement int64    `json:"last_statement_cents"` // what the last statement asked for
	PaidSince     int64    `json:"paid_since_cents"`     // paid after it
	CreditsSince  int64    `json:"credits_since_cents"`  // taken off after it
	Mark          string   `json:"mark,omitempty"`       // up to where the sender\'s own books are in these amounts. It comes back with the account
}

type Pause struct {
	Reason string `json:"reason"`
	Since  string `json:"since"`
}

// Debtor is who owes: the patient, the parent or guardian, or the person who handles the estate.
type Debtor struct {
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	DateOfBirth string `json:"date_of_birth"` // used to see that no child is sent. It does not go out
	Address1    string `json:"address1"`
	Address2    string `json:"address2"`
	City        string `json:"city"`
	State       string `json:"state"`
	Zip         string `json:"zip"`
	Phone       string `json:"phone"`
	Language    string `json:"language"`
}

type Amounts struct {
	Charge    int64 `json:"charge_cents"`
	Insurance int64 `json:"insurance_paid_cents"`
	Adjusted  int64 `json:"adjustment_cents"`
	Paid      int64 `json:"patient_paid_cents"`
	Owed      int64 `json:"owed_cents"`
}

// Reason is why a debt may not go, or not yet.
type Reason struct {
	Code string `json:"code"`
	Text string `json:"text"`
	Law  string `json:"law,omitempty"`
	Ask  bool   `json:"a_person_may_allow_it"` // the rest nobody can allow; the facts must change
	Wait bool   `json:"passes_by_itself"`      // only time stands in the way
}

const (
	lawItemized = "Texas Health and Safety Code 185.002(e)"
	lawBankrupt = "11 U.S.C. 362(a), 524(a)"
	lawRegF     = "12 CFR 1006.30(b)(1)"
	lawNotice   = "12 CFR 1006.34(c)(2)"
	lawSue      = "Texas Civil Practice and Remedies Code 16.004"
	lawBond     = "Texas Finance Code 392.101"
	lawUse      = "Texas Finance Code 392.306"
	lawPrivacy  = "45 CFR 164.502(e)"
	lawAmount   = "Texas Finance Code 392.304(a)(8)"
	lawEstate   = "CFPB, debts of a person who has died"
	lawTimely   = "Texas Civil Practice and Remedies Code 146.002, 146.003"
)

// Check says why a debt may not go to a collection agency today. Nothing means it may.
func Check(a *Agency, q *Request, today string) (out []Reason) {
	stop := func(code, law, text string, v ...any) {
		out = append(out, Reason{Code: code, Law: law, Text: fmt.Sprintf(text, v...)})
	}
	wait := func(code, text string, v ...any) {
		out = append(out, Reason{Code: code, Text: fmt.Sprintf(text, v...), Wait: true})
	}
	ask := func(code, law, text string, v ...any) {
		out = append(out, Reason{Code: code, Law: law, Text: fmt.Sprintf(text, v...), Ask: true})
	}

	// Someone said yes.
	switch {
	case q.ApprovedBy == "" || q.ApprovedOn == "":
		stop("not_approved", "", "Nobody has approved this.")
	case q.ApprovedBy == q.AskedBy:
		stop("same_person", "", "The person who asked also approved it. Somebody else must.")
	case q.ApprovedOn > today:
		wait("approved_later", "The approval has a date that is still to come.")
	}

	// It is a debt this person owes.
	switch q.Action {
	case "bill":
	case "do_not_bill":
		stop("may_not_be_billed", "", "The billing rules say this trip may not be billed to the patient at all.")
	default:
		stop("not_settled", "", "The billing rules have not settled whether the patient owes this.")
	}
	for _, p := range q.Paused {
		text := map[string]string{
			"dispute": "The patient says something is wrong with the bill, and nobody has answered yet.", "bankruptcy": "The patient filed for bankruptcy.",
			"insurance_added": "The patient named insurance that has not answered yet.", "payer_pending": "A payer has not answered yet.",
			"help_request": "The patient asked for help with the bill, and nobody has answered yet.", "death": "The patient has died and nobody handles the estate yet.",
		}[p.Reason]
		if text == "" {
			text = "Billing is paused: " + p.Reason + "."
		}
		stop("paused_"+strings.ToLower(p.Reason), "", "%s", text)
	}
	if q.Paused == nil {
		stop("pauses_unknown", "", "The request does not say whether billing is paused.")
	}
	switch {
	case q.BankruptcyEnd == "discharged":
		stop("discharged", lawRegF, "A court ended this debt in a bankruptcy. It can never be collected.")
	case q.BankruptcyOn != "" && q.BankruptcyEnd != "dismissed":
		stop("bankruptcy", lawBankrupt, "The patient filed for bankruptcy on %s. All collection stops.", q.BankruptcyOn)
	}
	if q.DiedOn != "" && q.BillTo != "estate" {
		stop("died", lawEstate, "The patient died on %s. Only the estate owes this, not the family.", q.DiedOn)
	}

	// The person to write to.
	d := q.Debtor
	if q.BillTo != "patient" && q.BillTo != "guardian" && q.BillTo != "estate" {
		stop("bill_to", "", "It does not say who owes this: the patient, a guardian or the estate.")
	}
	if q.BillTo == "patient" {
		if d.DateOfBirth == "" {
			stop("age_unknown", "", "The patient's date of birth is missing, so nobody can see whether this is a child.")
		} else if yearsAfter(d.DateOfBirth, 18) > q.DateOfService {
			stop("child", "Texas Family Code 151.001", "The patient was under 18 on the day of the trip. A parent or guardian owes this, never the child.")
		}
	}
	if strings.TrimSpace(d.FirstName+d.LastName) == "" {
		stop("no_name", lawNotice, "The name of the person who owes this is missing.")
	}
	if d.Address1 == "" || d.City == "" || len(d.State) != 2 || len(d.Zip) < 5 {
		stop("no_address", lawNotice, "The mailing address is not complete, so the letter the law asks for cannot reach the person.")
	}

	// The amount.
	m := q.Amounts
	switch {
	case m.Owed <= 0:
		stop("nothing_owed", lawRegF, "Nothing is owed.")
	case m.Charge < 0 || m.Insurance < 0 || m.Adjusted < 0 || m.Paid < 0 || m.Charge-m.Insurance-m.Adjusted-m.Paid != m.Owed:
		stop("amount", lawAmount, "The amounts do not add up: %s charged, less %s from insurance, %s taken off and %s paid is not %s.", usd(m.Charge), usd(m.Insurance), usd(m.Adjusted), usd(m.Paid), usd(m.Owed))
	case q.LastStatement-q.PaidSince-q.CreditsSince != m.Owed || q.PaidSince < 0 || q.CreditsSince < 0:
		stop("itemization", lawNotice, "The last statement asked for %s. Less what was paid and taken off since, that is not %s. The patient must first see the right amount.", usd(q.LastStatement), usd(m.Owed))
	case m.Owed < a.SmallestCents:
		ask("small", "", "%s is less than the %s from which debts are sent.", usd(m.Owed), usd(a.SmallestCents))
	}

	// The patient had the time and the papers.
	first, last := "", ""
	for i, s := range q.Statements {
		if i == 0 || s < first {
			first = s
		}
		last = max(last, s)
	}
	switch {
	case len(q.Statements) < a.Statements:
		stop("statements", "", "%d of %d statements went out.", len(q.Statements), a.Statements)
	case last > today:
		wait("statement_later", "A statement has a date that is still to come.")
	case daysAfter(first, a.DaysFirst) > today:
		wait("too_soon", "The first statement went out on %s. A debt waits %d days.", first, a.DaysFirst)
	case daysAfter(last, a.DaysLast) > today:
		wait("last_statement", "The last statement went out on %s. The patient has %d days to pay it.", last, a.DaysLast)
	}
	if q.ItemizedOn == "" || q.ItemizedOn > today {
		stop("itemized_bill", lawItemized, "No bill that lists each service and its price has gone out.")
	}
	if first != "" && first > elevenths(q.DateOfService) {
		ask("billed_late", lawTimely, "The first bill went out on %s, after the first day of the 11th month. Some of this may no longer be owed.", first)
	}
	if q.DateOfService > today {
		stop("trip_later", "", "The trip has a date that is still to come.")
	} else if yearsAfter(q.DateOfService, a.YearsToSue) <= today {
		ask("old", lawSue, "The trip was more than %d years ago, too long ago for a lawsuit.", a.YearsToSue)
	}
	return out
}

// pick finds the collection agency for a debt, or says why there is none.
func pick(a *Agency, want string, cents int64, today string) (*Collector, *Reason) {
	why := func(c *Collector, text string) *Reason {
		law := ""
		switch {
		case c == nil:
		case c.Stopped != "":
			law = lawUse
		case c.PrivacyOn == "" || c.PrivacyOn > today:
			law = lawPrivacy
		case c.BondUntil < today:
			law = lawBond
		}
		return &Reason{Code: "collector", Law: law, Text: text}
	}
	if want != "" {
		c := a.collector(want)
		if c == nil {
			return nil, why(nil, "There is no collection agency "+want+" in the setup.")
		}
		if text := c.barred(today); text != "" {
			return nil, why(c, text)
		}
		return c, nil
	}
	var first *Reason
	for i := range a.Collectors {
		c := &a.Collectors[i]
		if text := c.barred(today); text != "" {
			if first == nil {
				first = why(c, text)
			}
			continue
		}
		if cents < c.FromCents {
			continue
		}
		return c, nil
	}
	if first == nil {
		first = why(nil, "No collection agency in the setup takes this debt.")
	}
	return nil, first
}

// Fee is the collection agency's part of a payment, rounded to the nearest cent, halves away from zero.
func Fee(cents, rateBP int64) int64 {
	if cents < 0 {
		return -Fee(-cents, rateBP)
	}
	return (cents*rateBP + 5000) / 10000
}

func date(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

func daysAfter(s string, n int) string { return date(s).AddDate(0, 0, n).Format(time.DateOnly) }

func yearsAfter(s string, n int) string { return date(s).AddDate(n, 0, 0).Format(time.DateOnly) }

// elevenths is the first day of the 11th month after a day.
func elevenths(s string) string {
	t := date(s)
	return time.Date(t.Year(), t.Month()+11, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

func usd(c int64) string {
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

// shape refuses a request that no person could have meant, before anything is stored.
func (q *Request) shape() error {
	if !idText.MatchString(q.TripID) || !idText.MatchString(q.ClaimID) {
		return no(400, "bad_id", "trip_id and claim_id have 1 to 40 letters, digits, - or _.")
	}
	if len(q.MessageID) < 1 || len(q.MessageID) > 100 {
		return no(400, "bad_id", "message_id has 1 to 100 letters.")
	}
	days := append([]string{q.ApprovedOn, q.ItemizedOn, q.BankruptcyOn, q.DiedOn, q.Debtor.DateOfBirth}, q.Statements...)
	for _, d := range days {
		if d != "" && !isDay(d) {
			return no(400, "bad_date", "%q is not a date like 2026-12-31.", d)
		}
	}
	for _, d := range append([]string{q.DateOfService}, q.Statements...) {
		if !isDay(d) || d < "2000-01-01" {
			return no(400, "bad_date", "%q is not a date like 2026-12-31.", d)
		}
	}
	if q.BankruptcyEnd != "" && q.BankruptcyEnd != "dismissed" && q.BankruptcyEnd != "discharged" {
		return no(400, "bad_word", "bankruptcy_end is empty, dismissed or discharged.")
	}
	for _, c := range []int64{q.Amounts.Charge, q.Amounts.Insurance, q.Amounts.Adjusted, q.Amounts.Paid, q.Amounts.Owed, q.LastStatement, q.PaidSince, q.CreditsSince} {
		if c > 1_000_000_00 || c < -1_000_000_00 {
			return no(400, "bad_amount", "An amount is over $1,000,000.")
		}
	}
	for _, s := range []string{q.Debtor.FirstName, q.Debtor.LastName, q.Debtor.Address1, q.Debtor.Address2, q.Debtor.City, q.Debtor.Phone, q.AskedBy, q.ApprovedBy} {
		if len(s) > 200 {
			return no(400, "too_long", "A name or address line is over 200 letters.")
		}
	}
	return nil
}
