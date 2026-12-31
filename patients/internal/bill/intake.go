package bill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/patients/internal/rules"
)

// Balance is the JSON another system sends when a trip has a patient balance,
// or when anything about that balance changes. See README.md.
type Balance struct {
	MessageID     string `json:"message_id"`
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	ClaimID       string `json:"claim_id"`
	AsOf          string `json:"as_of"`
	DateOfService string `json:"date_of_service"`
	ServiceState  string `json:"service_state"`
	Transport     string `json:"transport"` // ground or air
	Emergency     bool   `json:"emergency"`
	FirstBilledOn string `json:"first_billed_on,omitempty"`
	RefileEventID string `json:"refile_event_id,omitempty"`

	Patient struct {
		FirstName         string  `json:"first_name"`
		LastName          string  `json:"last_name"`
		DateOfBirth       string  `json:"date_of_birth"`
		Language          string  `json:"language"`
		Email             string  `json:"email,omitempty"`
		EmailConsent      bool    `json:"email_consent"`
		Phone             string  `json:"phone,omitempty"`
		TextConsent       bool    `json:"text_consent"`
		Address           Address `json:"address"`
		DeceasedOn        string  `json:"deceased_on,omitempty"`
		BankruptcyFiledOn string  `json:"bankruptcy_filed_on,omitempty"`
	} `json:"patient"`
	GuardianName string `json:"guardian_name,omitempty"`

	Coverage struct {
		Type            string `json:"type"`
		PayerName       string `json:"payer_name,omitempty"`
		ClaimStatus     string `json:"claim_status"`
		DenialReason    string `json:"denial_reason,omitempty"`
		InNetwork       *bool  `json:"in_network,omitempty"`
		StateRegulated  *bool  `json:"state_regulated,omitempty"`
		QMB             bool   `json:"qmb"`
		AlsoMedicaid    bool   `json:"also_medicaid"`
		NoticeSigned    bool   `json:"notice_signed"`
		CompFinalDenial bool   `json:"comp_final_denial"`
	} `json:"coverage"`

	Amounts struct {
		Charge                int64 `json:"charge_cents"`
		InsurancePaid         int64 `json:"insurance_paid_cents"`
		Adjustment            int64 `json:"adjustment_cents"`
		Deductible            int64 `json:"deductible_cents"`
		Coinsurance           int64 `json:"coinsurance_cents"`
		Copay                 int64 `json:"copay_cents"`
		PatientResponsibility int64 `json:"patient_responsibility_cents"`
	} `json:"amounts"`
	Lines []Line `json:"lines"`
}

// Line is one charge on the bill.
type Line struct {
	Code        string `json:"code"`
	Description string `json:"description"`
	Spanish     string `json:"description_es,omitempty"`
	Quantity    string `json:"quantity"` // text, because miles have tenths
	ChargeCents int64  `json:"charge_cents"`
}

// Answer is what we send back, and what GET /v1/trips/{trip_id} returns.
type Answer struct {
	AgencyID        string      `json:"agency_id"`
	TripID          string      `json:"trip_id"`
	ClaimID         string      `json:"claim_id"`
	Action          string      `json:"action"`
	Status          string      `json:"status"`
	BillableCents   int64       `json:"billable_cents"`
	BalanceCents    int64       `json:"balance_cents"`
	PaidCents       int64       `json:"paid_cents"`
	BillTo          string      `json:"bill_to"`
	Paused          []string    `json:"paused"`
	StatementsSent  int         `json:"statements_sent"`
	NextStatementOn *string     `json:"next_statement_on"`
	Laws            []rules.Law `json:"laws"`
	Notes           []string    `json:"notes"`
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Strict decodes one JSON object and refuses fields it does not know, so a
// misspelled name is an error and not a silent zero.
func Strict(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return bad("bad_json", "%s", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return bad("bad_json", "Send exactly one JSON object.")
	}
	return nil
}

func parseDay(field, s string, required bool) (time.Time, error) {
	if s == "" && !required {
		return time.Time{}, nil
	}
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return d, bad("bad_date", "%s must be a date written YYYY-MM-DD.", field)
	}
	return d, nil
}

func oneOf(field, v string, allowed ...string) error {
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return bad("bad_value", "%s must be one of: %s.", field, strings.Join(allowed, ", "))
}

const maxCents = 100_000_000 // $1,000,000. Anything bigger is a mistake.

type parsed struct {
	asOf, dos, dob, firstBilled, deceased, bankrupt time.Time
}

func (b *Balance) check(today time.Time) (p parsed, err error) {
	for _, f := range [][2]string{{"message_id", b.MessageID}, {"agency_id", b.AgencyID}, {"trip_id", b.TripID}, {"claim_id", b.ClaimID}} {
		if !idPattern.MatchString(f[1]) {
			return p, bad("bad_id", "%s must be 1 to 64 letters, digits, dashes or underscores.", f[0])
		}
	}
	for _, f := range []struct {
		name, v  string
		required bool
		to       *time.Time
	}{{"as_of", b.AsOf, true, &p.asOf}, {"date_of_service", b.DateOfService, true, &p.dos},
		{"patient.date_of_birth", b.Patient.DateOfBirth, true, &p.dob}, {"first_billed_on", b.FirstBilledOn, false, &p.firstBilled},
		{"patient.deceased_on", b.Patient.DeceasedOn, false, &p.deceased},
		{"patient.bankruptcy_filed_on", b.Patient.BankruptcyFiledOn, false, &p.bankrupt}} {
		if *f.to, err = parseDay(f.name, f.v, f.required); err != nil {
			return p, err
		}
		if f.to.After(today) {
			return p, bad("bad_date", "%s is in the future.", f.name)
		}
	}
	if p.dos.Before(p.dob) {
		return p, bad("bad_date", "date_of_service is before the patient was born.")
	}
	if !p.deceased.IsZero() && p.deceased.Before(p.dos) {
		return p, bad("bad_date", "patient.deceased_on is before the trip.")
	}
	pt := &b.Patient
	pt.FirstName, pt.LastName = strings.TrimSpace(pt.FirstName), strings.TrimSpace(pt.LastName)
	if pt.FirstName == "" || pt.LastName == "" {
		return p, bad("missing", "patient.first_name and patient.last_name are needed.")
	}
	if pt.Language == "" {
		pt.Language = "en"
	}
	c, m := b.Coverage, b.Amounts
	if err = errors.Join(oneOf("patient.language", pt.Language, "en", "es"), oneOf("transport", b.Transport, "ground", "air"),
		oneOf("coverage.type", c.Type, rules.CovNone, rules.CovMedicare, rules.CovAdvantage, rules.CovMedicaid, rules.CovCommercial, rules.CovWorkers, rules.CovVA, rules.CovOther),
		oneOf("coverage.claim_status", c.ClaimStatus, rules.ClaimNone, rules.ClaimPending, rules.ClaimPaid, rules.ClaimDenied)); err != nil {
		return p, bad("bad_value", "%s", err)
	}
	if c.ClaimStatus == rules.ClaimDenied {
		if err = oneOf("coverage.denial_reason", c.DenialReason, rules.DenyNotCovered, rules.DenyNotNecessary, rules.DenyProvider, rules.DenyInactive, rules.DenyOther); err != nil {
			return p, err
		}
	}
	if len(b.ServiceState) != 2 || strings.ToUpper(b.ServiceState) != b.ServiceState {
		return p, bad("bad_value", "service_state must be a two-letter state, such as TX.")
	}
	for _, v := range []int64{m.Charge, m.InsurancePaid, m.Adjustment, m.Deductible, m.Coinsurance, m.Copay, m.PatientResponsibility} {
		if v < 0 || v > maxCents {
			return p, bad("bad_amount", "Amounts are whole cents from 0 to %d.", maxCents)
		}
	}
	var sum int64
	for _, l := range b.Lines {
		if l.ChargeCents < 0 || l.ChargeCents > maxCents {
			return p, bad("bad_amount", "Amounts are whole cents from 0 to %d.", maxCents)
		}
		sum += l.ChargeCents
	}
	if len(b.Lines) == 0 || sum != m.Charge {
		return p, bad("bad_amount", "lines must add up to amounts.charge_cents.")
	}
	return p, nil
}

func personKey(first, last string, dob time.Time) string {
	n := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	return n(last) + "|" + n(first) + "|" + dob.Format(time.DateOnly)
}

// TakeBalance records a balance and decides what may be billed. Sending the
// same message twice gives the same answer and changes nothing.
func (s *Service) TakeBalance(ctx context.Context, agencyID string, raw []byte) (json.RawMessage, error) {
	var b Balance
	if err := Strict(raw, &b); err != nil {
		return nil, err
	}
	if b.AgencyID != agencyID {
		return nil, &Problem{403, "wrong_agency", "This key belongs to another agency."}
	}
	var out json.RawMessage
	err := s.In(ctx, agencyID, func(t *Tx) error {
		p, err := b.check(t.Today)
		if err != nil {
			return err
		}
		// One message at a time per agency person, so two trips for the same
		// patient cannot miss each other's bankruptcy or death notice.
		person := personKey(b.Patient.FirstName, b.Patient.LastName, p.dob)
		for _, k := range []string{agencyID + "/m/" + b.MessageID, agencyID + "/p/" + person} {
			if err := t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", k); err != nil {
				return err
			}
		}
		sum := hash(string(raw))
		var had []byte
		err = t.QueryRow(ctx, "SELECT body_hash, answer FROM intake WHERE agency_id = $1 AND message_id = $2", agencyID, b.MessageID).Scan(&had, &out)
		if err == nil {
			if !bytes.Equal(had, sum) {
				return conflict("message_reused", "message_id %s was already used for a different balance.", b.MessageID)
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		ans, err := t.takeBalance(&b, p, person)
		if err != nil {
			return err
		}
		if out, err = json.Marshal(ans); err != nil {
			return err
		}
		return t.exec("INSERT INTO intake (agency_id, message_id, body_hash, answer, received_at) VALUES ($1,$2,$3,$4,$5)",
			agencyID, b.MessageID, sum, out, t.Now)
	})
	return out, err
}

func (t *Tx) takeBalance(b *Balance, p parsed, person string) (*Answer, error) {
	old, err := t.Account(b.TripID)
	var pr *Problem
	if errors.As(err, &pr) && pr.Status == 404 {
		old, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	first := p.firstBilled
	if old != nil {
		if p.asOf.Before(old.AsOf) {
			return nil, conflict("out_of_date", "A newer balance, as of %s, is already on file.", old.AsOf.Format(time.DateOnly))
		}
		if old.PersonKey != person {
			return nil, conflict("different_patient", "This trip is on file for a different patient. A person must sort this out.")
		}
		if old.FirstBilled != nil && (first.IsZero() || old.FirstBilled.Before(first)) {
			first = *old.FirstBilled
		}
	}
	c, m := b.Coverage, b.Amounts
	d := rules.Decide(rules.Facts{Today: t.Today, DateOfService: p.dos, DateOfBirth: p.dob, FirstBilledOn: first,
		ServiceState: b.ServiceState, Air: b.Transport == "air", Emergency: b.Emergency,
		Coverage: c.Type, ClaimStatus: c.ClaimStatus, DenialReason: c.DenialReason, QMB: c.QMB, AlsoMedicaid: c.AlsoMedicaid,
		StateRegulated: c.StateRegulated, InNetwork: c.InNetwork, NoticeSigned: c.NoticeSigned, CompFinalDenial: c.CompFinalDenial,
		ChargeCents: m.Charge, InsurancePaidCents: m.InsurancePaid, AdjustmentCents: m.Adjustment,
		DeductibleCents: m.Deductible, CoinsuranceCents: m.Coinsurance, CopayCents: m.Copay, PatientResponsibilityCents: m.PatientResponsibility,
		HasGuardian: b.GuardianName != "" || old != nil && old.Guardian != ""})

	src, _ := json.Marshal(b)
	dec, _ := json.Marshal(d)
	addr, _ := json.Marshal(b.Patient.Address)
	var firstBilled *time.Time
	if !first.IsZero() {
		firstBilled = &first
	}
	if old == nil {
		// Estate details already on file for this person carry over.
		var estate string
		var estateAddr []byte
		err := t.QueryRow(t.ctx, `SELECT estate_rep, address FROM accounts WHERE agency_id = $1 AND person_key = $2 AND estate_rep <> '' LIMIT 1`,
			t.Agency.ID, person).Scan(&estate, &estateAddr)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		billTo, emailOK, textOK := d.BillTo, b.Patient.EmailConsent, b.Patient.TextConsent
		if estate != "" {
			billTo, addr, emailOK, textOK = "estate", estateAddr, false, false
		}
		if err := t.exec(`INSERT INTO accounts (agency_id, trip_id, claim_id, person_key, first_name, last_name, date_of_birth, language,
			email, phone, email_ok, text_ok, address, guardian_name, bill_to, date_of_service, balance_json, as_of, decision, billable_cents,
			status, next_statement_on, first_billed_on, created_at, estate_rep)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,0,'open',NULL,$20,$21,$22)`,
			t.Agency.ID, b.TripID, b.ClaimID, person, b.Patient.FirstName, b.Patient.LastName, p.dob, b.Patient.Language,
			b.Patient.Email, digits(b.Patient.Phone), emailOK, textOK, addr, b.GuardianName, billTo, p.dos,
			src, p.asOf, dec, firstBilled, t.Now, estate); err != nil {
			return nil, err
		}
		code := randomLetters(10)
		if err := t.exec("INSERT INTO bill_codes (code, agency_id, trip_id) VALUES ($1,$2,$3)", code, t.Agency.ID, b.TripID); err != nil {
			return nil, err
		}
	} else {
		// What the patient chose here (language, no texts, no email) stays in
		// force even if the sender's copy says otherwise.
		billTo := d.BillTo
		if old.BillTo == "estate" {
			billTo, addr = "estate", nil
		}
		// An address we were given here stands until the sender has a new one.
		moved := senderMoved(old, b)
		var ours bool
		if err := t.QueryRow(t.ctx, "SELECT address_ours FROM accounts WHERE agency_id=$1 AND trip_id=$2", t.Agency.ID, b.TripID).Scan(&ours); err != nil {
			return nil, err
		}
		if ours && !moved {
			addr = nil
		}
		if err := t.exec(`UPDATE accounts SET claim_id=$3, email=$4, phone=$5, email_ok = $6 AND NOT email_stopped, text_ok = $7 AND NOT text_stopped,
			address = coalesce($8, address), guardian_name = CASE WHEN $9 = '' THEN guardian_name ELSE $9 END, bill_to=$10, date_of_service=$11,
			balance_json=$12, as_of=$13, decision=$14, first_billed_on=$15, address_ours=$16 WHERE agency_id=$1 AND trip_id=$2`,
			t.Agency.ID, b.TripID, b.ClaimID, b.Patient.Email, digits(b.Patient.Phone), b.Patient.EmailConsent, b.Patient.TextConsent,
			addr, b.GuardianName, billTo, p.dos, src, p.asOf, dec, firstBilled, ours && !moved); err != nil {
			return nil, err
		}
	}
	a, err := t.Account(b.TripID)
	if err != nil {
		return nil, err
	}

	// Money: post only the change.
	if delta := d.BillableCents - a.Billable; delta != 0 {
		if err := t.exec(`INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, created_at) VALUES ($1,$2,'billed',$3,$4,$5)`,
			t.Agency.ID, a.TripID, delta, "billed:"+b.MessageID, t.Now); err != nil {
			return nil, err
		}
		a.Billable = d.BillableCents
		if old != nil {
			a.newCycle(t.Today)
			if err := t.reopenRequests(a); err != nil {
				return nil, err
			}
		}
	}

	// A new address from the sender ends the wait for one.
	if old != nil && senderMoved(old, b) && a.Address != old.Address && a.Address.Line1 != "" {
		if err := t.closePause(a, PauseAddress, "system", "new address received"); err != nil {
			return nil, err
		}
	}

	// Pauses that follow from the facts.
	type rule struct {
		reason, detail string
		on             bool
	}
	unreachable := a.Address.Line1 == "" && !(a.EmailOK && a.Email != "") && !(a.TextOK && a.Phone != "")
	reviewWhy := strings.Join(d.Notes, " ")
	if d.Action == rules.Bill && unreachable {
		reviewWhy = noContact
	}
	for _, r := range []rule{
		{PausePayer, c.PayerName, d.Action == rules.Hold},
		{PauseReview, reviewWhy, d.Action == rules.Review || d.Action == rules.Bill && unreachable},
	} {
		if r.on {
			err = t.openPause(a, r.reason, "system", r.detail)
		} else {
			err = t.closePause(a, r.reason, "system", "new balance received")
		}
		if err != nil {
			return nil, err
		}
	}
	// Only an answer to the claim we sent back ends an insurance pause. Late
	// news about the old claim does not.
	if ins := a.pause(PauseInsurance); ins != nil && d.Action != rules.Hold {
		if b.RefileEventID != "" && b.RefileEventID == ins.Detail {
			if err := t.exec(`UPDATE requests SET status='done', closed_at=$3, closed_by='system', answer='claim answered'
				WHERE agency_id=$1 AND trip_id=$2 AND kind='insurance' AND status <> 'done'`, t.Agency.ID, a.TripID, t.Now); err != nil {
				return nil, err
			}
			if err := t.closePause(a, PauseInsurance, "system", "claim answered"); err != nil {
				return nil, err
			}
		} else {
			d.Notes = append(d.Notes, "Still paused: the patient added insurance. Send refile_event_id "+ins.Detail+" when that claim is answered.")
		}
	}
	if err := t.audit(a.TripID, "system", "balance.received", map[string]any{"message_id": b.MessageID, "action": d.Action,
		"billable_cents": d.BillableCents, "laws": d.Why}); err != nil {
		return nil, err
	}
	if err := t.settle(a); err != nil {
		return nil, err
	}
	if err := t.personPauses(a, b); err != nil {
		return nil, err
	}
	ans := t.answer(a, d)
	return ans, nil
}

// personPauses applies a death or bankruptcy named in the balance, or already
// known from one of the person's other trips.
func (t *Tx) personPauses(a *Account, b *Balance) error {
	for _, n := range [][2]string{{PauseDeath, b.Patient.DeceasedOn}, {PauseBankruptcy, b.Patient.BankruptcyFiledOn}} {
		reason, on := n[0], n[1]
		if a.PausedFor(reason) || reason == PauseDeath && a.EstateRep != "" {
			continue
		}
		if on != "" {
			// Skip a notice that staff already settled for this trip.
			var settled bool
			if err := t.QueryRow(t.ctx, `SELECT EXISTS (SELECT 1 FROM pauses WHERE agency_id=$1 AND trip_id=$2 AND reason=$3 AND detail LIKE $4 || '%')`,
				t.Agency.ID, a.TripID, reason, on).Scan(&settled); err != nil {
				return err
			}
			if settled {
				continue
			}
			if err := t.notice(a, reason, "system", on); err != nil {
				return err
			}
			continue
		}
		var detail string
		err := t.QueryRow(t.ctx, `SELECT p.detail FROM pauses p JOIN accounts x USING (agency_id, trip_id)
			WHERE p.agency_id=$1 AND x.person_key=$2 AND p.reason=$3 AND p.closed_on IS NULL LIMIT 1`,
			t.Agency.ID, a.PersonKey, reason).Scan(&detail)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var before bool
		if err := t.QueryRow(t.ctx, `SELECT EXISTS (SELECT 1 FROM pauses WHERE agency_id=$1 AND trip_id=$2 AND reason=$3)`,
			t.Agency.ID, a.TripID, reason).Scan(&before); err != nil {
			return err
		}
		if before {
			continue
		}
		if err := t.openPause(a, reason, "system", detail); err != nil {
			return err
		}
		if err := t.settle(a); err != nil {
			return err
		}
	}
	return nil
}

// reopenRequests cancels write-offs that were sized for the old amount and
// puts the patient's request back in front of staff.
func (t *Tx) reopenRequests(a *Account) error {
	if err := t.exec(`UPDATE requests SET status = 'open' WHERE agency_id=$1 AND trip_id=$2 AND status = 'awaiting_approval'`, t.Agency.ID, a.TripID); err != nil {
		return err
	}
	return t.exec(`UPDATE approvals SET status = 'cancelled', decided_note = 'amount changed'
		WHERE agency_id=$1 AND trip_id=$2 AND kind = 'write_off' AND status = 'waiting'`, t.Agency.ID, a.TripID)
}

func (t *Tx) answer(a *Account, d rules.Decision) *Answer {
	ans := &Answer{AgencyID: t.Agency.ID, TripID: a.TripID, ClaimID: a.ClaimID, Action: d.Action, Status: a.Status,
		BillableCents: a.Billable, BalanceCents: a.Balance, PaidCents: a.Paid, BillTo: a.BillTo, Paused: []string{},
		StatementsSent: a.Sent, Laws: []rules.Law{}, Notes: d.Notes}
	for _, p := range a.Pauses {
		ans.Paused = append(ans.Paused, p.Reason)
	}
	for _, k := range d.Why {
		ans.Laws = append(ans.Laws, rules.Laws[k])
	}
	if a.NextStatement != nil {
		s := a.NextStatement.Format(time.DateOnly)
		ans.NextStatementOn = &s
	}
	return ans
}

// Trip reports where a trip stands.
func (s *Service) Trip(ctx context.Context, agencyID, trip string) (ans *Answer, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		a, err := t.Account(trip)
		if err != nil {
			return err
		}
		d, err := t.decision(trip)
		ans = t.answer(a, d)
		return err
	})
	return
}

func (t *Tx) decision(trip string) (d rules.Decision, err error) {
	var j []byte
	if err = t.QueryRow(t.ctx, "SELECT decision FROM accounts WHERE agency_id=$1 AND trip_id=$2", t.Agency.ID, trip).Scan(&j); err == nil {
		err = json.Unmarshal(j, &d)
	}
	return
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}
