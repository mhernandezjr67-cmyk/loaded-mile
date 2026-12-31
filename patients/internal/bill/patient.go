package bill

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/patients/internal/rules"
)

// Trip numbers and codes are checked in auth.go. Everything here acts for a
// patient who has already signed in to one trip.

const patientWho = "patient"

// do loads and locks a trip, runs f, then puts the account in order.
func (s *Service) do(ctx context.Context, agencyID, trip string, f func(*Tx, *Account) error) error {
	return s.In(ctx, agencyID, func(t *Tx) error {
		a, err := t.Account(trip)
		if err != nil {
			return err
		}
		if err := f(t, a); err != nil {
			return err
		}
		return t.settle(a)
	})
}

// Insurance is what a patient tells us about coverage we did not know of.
type Insurance struct {
	Kind         string `json:"kind"` // medicare, medicare_advantage, medicaid, commercial, va, workers_comp, other
	PayerName    string `json:"payer_name"`
	MemberID     string `json:"member_id"`
	GroupNumber  string `json:"group_number"`
	HolderName   string `json:"holder_name"`
	HolderBirth  string `json:"holder_date_of_birth"`
	Relationship string `json:"relationship"` // self, spouse, child, other
	StartedOn    string `json:"started_on"`
}

var memberPattern = regexp.MustCompile(`^[A-Za-z0-9 -]{3,40}$`)

// AddInsurance pauses the bill and sends the trip back for claim filing.
func (s *Service) AddInsurance(ctx context.Context, agencyID, trip string, in Insurance) (eventID string, err error) {
	if err = in.check(); err != nil {
		return
	}
	err = s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		eventID, err = t.addInsurance(a, in)
		return err
	})
	return
}

func (in *Insurance) check() error {
	for _, p := range []*string{&in.PayerName, &in.MemberID, &in.GroupNumber, &in.HolderName} {
		if *p = strings.TrimSpace(*p); len(*p) > 100 {
			return bad("too_long", "That is too long.")
		}
	}
	if err := oneOf("kind", in.Kind, rules.CovMedicare, rules.CovAdvantage, rules.CovMedicaid, rules.CovCommercial, rules.CovVA, rules.CovWorkers, rules.CovOther); err != nil {
		return bad("need_kind", "Choose the kind of insurance.")
	}
	if in.PayerName == "" {
		return bad("need_payer", "Enter the name of the insurance.")
	}
	if !memberPattern.MatchString(in.MemberID) {
		return bad("need_member", "Enter the member number from the card.")
	}
	if err := oneOf("relationship", in.Relationship, "self", "spouse", "child", "other"); err != nil {
		return bad("need_relationship", "Say whose insurance it is.")
	}
	if in.Relationship != "self" && in.HolderName == "" {
		return bad("need_holder", "Enter the name of the person who has the insurance.")
	}
	for _, d := range []string{in.HolderBirth, in.StartedOn} {
		if _, err := parseDay("date", d, false); err != nil {
			return bad("bad_date", "Check the date.")
		}
	}
	return nil
}

func (t *Tx) addInsurance(a *Account, in Insurance) (eventID string, err error) {
	var replaces string
	if p := a.pause(PauseInsurance); p != nil {
		replaces = p.Detail // a correction: the new event takes over
		if err := t.exec(`UPDATE requests SET status='done', closed_at=$3, closed_by=$4, answer='replaced by a correction'
			WHERE agency_id=$1 AND trip_id=$2 AND kind='insurance' AND status <> 'done'`, t.Agency.ID, a.TripID, t.Now, t.by()); err != nil {
			return "", err
		}
	}
	id, err := t.request(a, "insurance", in)
	if err != nil {
		return "", err
	}
	eventID, err = t.emit(a, "claim.refile_requested", map[string]any{"insurance": in, "request_id": id,
		"date_of_service": a.ServiceDate.Format(time.DateOnly), "replaces_event_id": replaces})
	if err != nil {
		return "", err
	}
	if err := t.openPause(a, PauseInsurance, t.by(), eventID); err != nil {
		return "", err
	}
	return eventID, t.cardRead(a) // after the other pause, so billing does not start in between
}

func (t *Tx) request(a *Account, kind string, body any) (string, error) {
	var n int
	if err := t.QueryRow(t.ctx, `SELECT count(*) FROM requests WHERE agency_id=$1 AND trip_id=$2 AND kind=$3 AND status <> 'done'`,
		t.Agency.ID, a.TripID, kind).Scan(&n); err != nil {
		return "", err
	}
	if n > 0 {
		return "", conflict("already_open", "We already have your request.")
	}
	j, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	id := NewID("req")
	if err := t.exec(`INSERT INTO requests (request_id, agency_id, trip_id, kind, body, created_at, group_id) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		id, t.Agency.ID, a.TripID, kind, j, t.Now, t.group); err != nil {
		return "", err
	}
	return id, t.audit(a.TripID, t.by(), kind+".requested", map[string]any{"request_id": id})
}

// Help is a request for financial help.
type Help struct {
	Household         int    `json:"household"`
	YearlyIncomeCents int64  `json:"yearly_income_cents"`
	Situation         string `json:"situation"`
	PovertyPercent    int64  `json:"poverty_percent"`
	SuggestedPercent  int    `json:"suggested_percent"` // a hint for staff, never a promise
}

func (s *Service) AskForHelp(ctx context.Context, agencyID, trip string, h Help) error {
	if err := h.check(); err != nil {
		return err
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error { return t.askForHelp(a, h) })
}

func (h *Help) check() error {
	if h.Household < 1 || h.Household > 30 {
		return bad("need_household", "Enter how many people live in the home.")
	}
	if h.YearlyIncomeCents < 0 || h.YearlyIncomeCents > 1_000_000_000 {
		return bad("need_income", "Enter the income as a number.")
	}
	if h.Situation = strings.TrimSpace(h.Situation); len(h.Situation) > 4000 {
		return bad("too_long", "That is too long.")
	}
	h.PovertyPercent = rules.PovertyPercent(h.Household, h.YearlyIncomeCents)
	h.SuggestedPercent = rules.SuggestDiscount(h.Household, h.YearlyIncomeCents)
	return nil
}

func (t *Tx) askForHelp(a *Account, h Help) error {
	if a.Balance <= 0 {
		return conflict("nothing_owed", "There is nothing to pay on this bill.")
	}
	if _, err := t.request(a, "help", h); err != nil {
		return err
	}
	return t.openPause(a, PauseHelp, t.by(), "")
}

// Dispute says why a patient thinks the bill is wrong.
type Dispute struct {
	Reason string `json:"reason"`
	Text   string `json:"text"`
}

// DisputeReasons are the choices on the form.
var DisputeReasons = []string{"not_me", "already_paid", "insurance_should_pay", "wrong_amount", "did_not_happen", "other"}

func (s *Service) Dispute(ctx context.Context, agencyID, trip string, d Dispute) error {
	if !slices.Contains(DisputeReasons, d.Reason) {
		return bad("need_reason", "Choose what is wrong.")
	}
	if d.Text = strings.TrimSpace(d.Text); len(d.Text) > 4000 {
		return bad("too_long", "That is too long.")
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if _, err := t.request(a, "dispute", d); err != nil {
			return err
		}
		return t.openPause(a, PauseDispute, t.by(), d.Reason)
	})
}

// Notice is news of a bankruptcy or a death, from the patient, family, staff
// or another system.
type Notice struct {
	TripID string `json:"trip_id"`
	Type   string `json:"type"` // bankruptcy, death or bad_address
	Date   string `json:"date"`
	Detail string `json:"detail"`
}

func (s *Service) TakeNotice(ctx context.Context, agencyID, by string, n Notice) error {
	if err := oneOf("type", n.Type, PauseBankruptcy, PauseDeath, PauseAddress); err != nil {
		return err
	}
	on, err := parseDay("date", n.Date, true)
	if err != nil {
		return err
	}
	if n.Detail = strings.TrimSpace(n.Detail); len(n.Detail) > 1000 {
		return bad("too_long", "That is too long.")
	}
	if n.Type == PauseAddress {
		return s.MailCameBack(ctx, agencyID, n.TripID, by, strings.TrimSpace("Reported "+n.Date+". "+n.Detail))
	}
	return s.do(ctx, agencyID, n.TripID, func(t *Tx, a *Account) error {
		if on.After(t.Today) {
			return bad("bad_date", "The date is in the future.")
		}
		if n.Type == PauseDeath && on.Before(a.ServiceDate) {
			return bad("bad_date", "The date of death is before the trip.")
		}
		return t.notice(a, n.Type, by, strings.TrimSpace(n.Date+" "+n.Detail))
	})
}

// Offer is one payment plan a patient can choose.
type Offer struct {
	Months                  int
	MonthlyCents, LastCents int64
	FirstDue                time.Time
}

// Offers lists plans that fit the agency's limits. No interest, no fees.
func (t *Tx) Offers(a *Account) []Offer {
	var out []Offer
	for _, m := range []int{2, 3, 4, 6, 9, 12, 18, 24, 36, 48, 60} {
		if m > t.Agency.PlanMaxMonths || a.Balance/int64(m) < t.Agency.PlanMinCents {
			break
		}
		// Round up so the last payment is the small one.
		each := (a.Balance + int64(m) - 1) / int64(m)
		last := a.Balance - each*int64(m-1)
		if last <= 0 {
			continue
		}
		out = append(out, Offer{m, each, last, t.Today.AddDate(0, 0, 30)})
	}
	return out
}

// monthsAfter adds months and stays at the end of a short month.
func monthsAfter(d time.Time, n int) time.Time {
	first := time.Date(d.Year(), d.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(d.Day(), last)-1)
}

func (s *Service) StartPlan(ctx context.Context, agencyID, trip string, months int) error {
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if err := payable(a); err != nil {
			return err
		}
		if a.Status == "collections" {
			return conflict("in_collections", "Call us to set up a plan for this bill.")
		}
		if a.Plan != nil {
			return conflict("already_open", "You already have a payment plan.")
		}
		offers := t.Offers(a)
		i := slices.IndexFunc(offers, func(o Offer) bool { return o.Months == months })
		if i < 0 {
			return bad("need_plan", "Choose one of the plans.")
		}
		o, id := offers[i], NewID("pln")
		if err := t.exec(`INSERT INTO plans (plan_id, agency_id, trip_id, total_cents, months, status, created_at) VALUES ($1,$2,$3,$4,$5,'active',$6)`,
			id, t.Agency.ID, trip, a.Balance, months, t.Now); err != nil {
			return err
		}
		for n := range months {
			cents := o.MonthlyCents
			if n == months-1 {
				cents = o.LastCents
			}
			if err := t.exec(`INSERT INTO installments (agency_id, plan_id, number, due_on, amount_cents) VALUES ($1,$2,$3,$4,$5)`,
				t.Agency.ID, id, n+1, monthsAfter(o.FirstDue, n), cents); err != nil {
				return err
			}
		}
		if err := t.cancelBills(a, "payment plan started"); err != nil {
			return err
		}
		if _, err := t.emit(a, "plan.started", map[string]any{"plan_id": id, "months": months, "total_cents": a.Balance}); err != nil {
			return err
		}
		return t.audit(trip, t.by(), "plan.started", map[string]any{"plan_id": id, "months": months, "total_cents": a.Balance})
	})
}

func payable(a *Account) error {
	if a.Paused() {
		return conflict("paused", "This bill is on hold. You do not need to pay now.")
	}
	if a.Balance <= 0 {
		return conflict("nothing_owed", "There is nothing to pay on this bill.")
	}
	return nil
}

// Test payment tokens. There is no real payment processor, and the site never
// asks for a card number.
const (
	TestCardOK       = "test_ok"
	TestCardDeclined = "test_declined"
)

// Pay takes a test payment. The same onceKey never charges twice.
func (s *Service) Pay(ctx context.Context, agencyID, trip string, cents int64, token, onceKey string) error {
	if err := goodPayment(token, onceKey); err != nil {
		return err
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if done, err := t.paidWith(trip, onceKey); err != nil || done {
			return err // a double tap or a reload
		}
		if err := payable(a); err != nil {
			return err
		}
		if cents <= 0 || cents > a.Balance {
			return bad("bad_amount", "Enter an amount up to what you owe.")
		}
		if token == TestCardDeclined {
			return errDeclined
		}
		return t.post(a, cents, onceKey)
	})
}

var errDeclined = &Problem{402, "declined", "The card was declined. You were not charged."}

func goodPayment(token, onceKey string) error {
	if !idPattern.MatchString(onceKey) {
		return bad("bad_id", "Go back and try again.")
	}
	if token != TestCardOK && token != TestCardDeclined {
		return bad("test_only", "Only test payments are turned on.")
	}
	return nil
}

func paymentKey(trip, onceKey string) string { return "payment:" + trip + ":" + onceKey }

func (t *Tx) paidWith(trip, onceKey string) (done bool, err error) {
	err = t.QueryRow(t.ctx, `SELECT EXISTS (SELECT 1 FROM ledger WHERE agency_id=$1 AND once_key=$2)
		OR EXISTS (SELECT 1 FROM audit_log WHERE agency_id=$1 AND trip_id=$3 AND action='payment.others' AND detail->>'once'=$4)`,
		t.Agency.ID, paymentKey(trip, onceKey), trip, onceKey).Scan(&done)
	return
}

// post writes down a payment that went through.
func (t *Tx) post(a *Account, cents int64, onceKey string) error {
	key := paymentKey(a.TripID, onceKey)
	if err := t.exec(`INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, note, created_at) VALUES ($1,$2,'payment',$3,$4,'test payment',$5)`,
		t.Agency.ID, a.TripID, -cents, key, t.Now); err != nil {
		return err
	}
	if a.Plan != nil { // oldest payment first
		left := cents
		for _, i := range a.Plan.Items {
			if put := min(left, i.Left()); put > 0 {
				if err := t.exec("UPDATE installments SET paid_cents = paid_cents + $3 WHERE plan_id=$1 AND number=$2", a.Plan.ID, i.Number, put); err != nil {
					return err
				}
				left -= put
			}
		}
	}
	if _, err := t.emit(a, "payment.posted", map[string]any{"amount_cents": cents, "test": true}); err != nil {
		return err
	}
	if err := t.audit(a.TripID, t.by(), "payment.posted", map[string]any{"amount_cents": cents}); err != nil {
		return err
	}
	if err := t.refresh(a); err != nil {
		return err
	}
	return t.send(a, "receipt", key, "receipt", map[string]any{"Paid": cents})
}

// SetContact saves how the patient wants to hear from us. Mail always stays on.
func (s *Service) SetContact(ctx context.Context, agencyID, trip, lang string, email, text bool) error {
	if err := oneOf("language", lang, "en", "es"); err != nil {
		return err
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		a.EmailOK, a.TextOK = email && a.Email != "", text && a.Phone != ""
		a.Language = lang
		if err := t.exec(`UPDATE accounts SET language=$3, email_stopped = NOT $4, text_stopped = NOT $5 WHERE agency_id=$1 AND trip_id=$2`,
			agencyID, trip, lang, email, text); err != nil {
			return err
		}
		return t.audit(trip, t.by(), "contact.changed", map[string]any{"language": lang, "email": a.EmailOK, "text": a.TextOK})
	})
}

var stopWords = []string{"stop", "stopall", "unsubscribe", "cancel", "end", "quit", "revoke", "optout", "opt out", "parar", "alto", "cancelar", "no mas", "no más"}

// TextReply handles a text a patient sent us. A stop word ends texts for every
// trip with that phone number at the agency.
func (s *Service) TextReply(ctx context.Context, agencyID, phone, body string) (stopped bool, err error) {
	word := strings.ToLower(strings.Trim(strings.TrimSpace(body), ".!¡"))
	if !slices.Contains(stopWords, word) {
		return false, nil
	}
	num := digits(phone)
	if len(num) == 11 && num[0] == '1' {
		num = num[1:]
	}
	if len(num) != 10 {
		return false, bad("bad_phone", "phone must have 10 digits.")
	}
	return true, s.In(ctx, agencyID, func(t *Tx) error {
		rows, err := t.Query(ctx, `UPDATE accounts SET text_ok = false, text_stopped = true
			WHERE agency_id=$1 AND phone_key = $2 RETURNING trip_id`, agencyID, num)
		if err != nil {
			return err
		}
		var trips []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			trips = append(trips, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, trip := range trips {
			if err := t.exec(`UPDATE messages SET status='cancelled' WHERE agency_id=$1 AND trip_id=$2 AND channel='text' AND status='queued'`, agencyID, trip); err != nil {
				return err
			}
			if err := t.audit(trip, patientWho, "texts.stopped", map[string]any{}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Dollars writes cents as $1,234.56, which reads the same in both languages here.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := strconv.FormatInt(c/100, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}
