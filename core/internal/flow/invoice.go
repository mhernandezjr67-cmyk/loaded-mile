package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// PatientBalance is the JSON the patients folder takes at POST /v1/balances.
type PatientBalance struct {
	MessageID     string `json:"message_id"`
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	ClaimID       string `json:"claim_id"`
	AsOf          string `json:"as_of"`
	DateOfService string `json:"date_of_service"`
	ServiceState  string `json:"service_state"`
	Transport     string `json:"transport"`
	Emergency     bool   `json:"emergency"`
	RefileEventID string `json:"refile_event_id"`
	Patient       struct {
		FirstName    string `json:"first_name"`
		LastName     string `json:"last_name"`
		DateOfBirth  string `json:"date_of_birth"`
		Language     string `json:"language"`
		Email        string `json:"email"`
		EmailConsent bool   `json:"email_consent"`
		Phone        string `json:"phone"`
		TextConsent  bool   `json:"text_consent"`
		Address      struct {
			Line1 string `json:"line1"`
			Line2 string `json:"line2"`
			City  string `json:"city"`
			State string `json:"state"`
			Zip   string `json:"zip"`
		} `json:"address"`
		DeceasedOn string `json:"deceased_on"`
	} `json:"patient"`
	GuardianName string `json:"guardian_name"`
	Coverage     struct {
		Type            string `json:"type"`
		PayerName       string `json:"payer_name"`
		ClaimStatus     string `json:"claim_status"`
		DenialReason    string `json:"denial_reason"`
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
	Lines []BalanceLine `json:"lines"`
}

// BalanceLine is one charge as the patient sees it.
type BalanceLine struct {
	Code        string `json:"code"`
	Description string `json:"description"`
	Spanish     string `json:"description_es"`
	Quantity    string `json:"quantity"`
	ChargeCents int64  `json:"charge_cents"`
}

var patientCoverage = map[string]string{Medicare: "medicare", Advantage: "medicare_advantage", Supplement: "other", TexasMedicaid: "medicaid",
	OtherMedicaid: "medicaid", Commercial: "commercial", Auto: "other", Liability: "other", WorkersComp: "workers_comp", VA: "va"}

// balance adds up a trip for patient billing. Whether the patient may be
// billed is that folder's decision, so everything it needs is passed along.
func (t *Tx) balance(tr *Trip) (*PatientBalance, error) {
	c, st := &tr.Chart, &tr.State
	all, err := t.claims(tr.ID)
	if err != nil {
		return nil, err
	}
	b := &PatientBalance{MessageID: fmt.Sprintf("core-%s-%d", tr.ID, st.Balances+1), AgencyID: t.Agency.ID, TripID: tr.ID, ClaimID: "SELF-" + tr.ID,
		AsOf: t.Today.Format(time.DateOnly), DateOfService: c.DateOfService, ServiceState: strings.ToUpper(c.Origin.Address.State), Transport: "ground",
		Emergency: isTrue(c.Call.ImmediateResponse), RefileEventID: st.RefileEventID, GuardianName: c.Patient.GuardianName}
	if len(b.MessageID) > 64 { // their limit
		b.MessageID = fmt.Sprintf("core-%x-%d", hash(tr.ID)[:16], st.Balances+1)
	}
	if strings.Contains(c.Vehicle, "air") || strings.Contains(c.Vehicle, "wing") {
		b.Transport = "air"
	}
	p := &b.Patient
	p.FirstName, p.LastName, p.DateOfBirth, p.Language = c.Patient.FirstName, c.Patient.LastName, c.Patient.BirthDate, c.Patient.Language
	p.Email, p.EmailConsent, p.Phone, p.TextConsent = c.Patient.Email, c.Patient.EmailConsent, c.Patient.Phone, c.Patient.TextConsent
	p.Address.Line1, p.Address.City, p.Address.State, p.Address.Zip = c.Patient.Address.Street, c.Patient.Address.City, c.Patient.Address.State, c.Patient.Address.Zip
	// A chart can say how the patient died and leave the date empty.
	if c.Patient.DeathDate >= c.DateOfService {
		p.DeceasedOn = c.Patient.DeathDate
	} else if oneOf(c.Outcome, diedBeforeCall, diedBeforeLoading, diedAfterLoading) {
		p.DeceasedOn = c.DateOfService
	}

	// The last payer that paid sets the patient's share. If none paid, the
	// last denial explains why the bill is the patient's.
	var main, last *Claim
	var paid int64
	for i := range all {
		switch all[i].Status {
		case "paid":
			paid += all[i].Paid
			main = &all[i]
		case "denied", "appealed":
			last = &all[i]
		}
	}
	cv := &b.Coverage
	cv.Type, cv.ClaimStatus = "none", "none"
	am := &b.Amounts
	am.Charge = total(st.Lines)
	lines := st.Lines
	if main == nil {
		main = last
	}
	if main != nil {
		b.ClaimID, lines, am.Charge = main.ID, main.Lines, main.Charge
		cv.Type, cv.PayerName, cv.ClaimStatus, cv.DenialReason = patientCoverage[main.Payer.Kind], main.Payer.Name, main.Status, main.DenialReason
		cv.InNetwork, cv.StateRegulated = main.Payer.InNetwork, main.Payer.TexasRegulated
		if main.Status == "paid" {
			am.InsurancePaid, am.Deductible, am.Coinsurance, am.Copay = paid, main.Deductible, main.Coinsurance, main.Copay
			am.Adjustment = max(0, am.Charge-paid-main.Deductible-main.Coinsurance-main.Copay)
		} else {
			cv.ClaimStatus = "denied"
		}
	}
	for i := range all {
		pr := all[i].Payer
		if oneOf(all[i].Status, "rejected") || all[i].DenialReason == "coverage_inactive" {
			continue
		}
		cv.QMB = cv.QMB || pr.QMB
		cv.AlsoMedicaid = cv.AlsoMedicaid || pr.medicaid() && cv.Type != "medicaid"
		// The payer that started the chain names the coverage.
		if all[i].Status == "paid" && pr.Kind != Supplement && cv.Type == "other" {
			cv.Type = patientCoverage[pr.Kind]
		}
	}
	am.PatientResponsibility = max(0, am.Charge-am.InsurancePaid-am.Adjustment)
	for _, l := range lines {
		b.Lines = append(b.Lines, BalanceLine{l.Code, l.Description, l.Spanish, l.Quantity, l.ChargeCents})
	}
	return b, nil
}

func (t *Tx) invoicing(tr *Trip) (Next, *Call, error) {
	agency, id := t.Agency.ID, tr.ID
	if !tr.State.BalanceSent {
		if tr.State.Balance == nil {
			b, err := t.balance(tr)
			if err != nil {
				return Next{}, nil, err
			}
			if b.Amounts.PatientResponsibility == 0 && tr.State.Balances == 0 {
				return Next{Finish: "paid_by_insurance"}, nil, nil
			}
			tr.State.Balance = b
			tr.State.Balances++
		}
		b := *tr.State.Balance
		return Next{}, &Call{Service: serviceOf[Invoicing],
			Do: func(ctx context.Context) error { return t.svc.Out.Bill(ctx, agency, b) },
			Then: func(t *Tx, tr *Trip, _ error) (Next, error) {
				tr.State.BalanceSent, tr.State.Balance, tr.State.RefileEventID = true, nil, ""
				return Next{At: t.Now.Add(time.Hour), Note: "patient billing has " + Dollars(b.Amounts.PatientResponsibility)}, nil
			}}, nil
	}
	var status string
	return Next{}, &Call{Service: serviceOf[Invoicing],
		Do: func(ctx context.Context) (err error) { status, err = t.svc.Out.PatientStatus(ctx, agency, id); return },
		Then: func(t *Tx, tr *Trip, _ error) (Next, error) {
			if end := map[string]string{"paid": "paid_by_patient", "closed": "written_off", "collections": "in_collections", "not_billable": "patient_owes_nothing"}[status]; end != "" {
				return Next{Finish: end}, nil
			}
			return waitUntil(t.Now.AddDate(0, 0, 7)), nil
		}}, nil
}

// patientEvent is the part of patient billing's events that core acts on.
type patientEvent struct {
	EventID   string `json:"event_id"`
	Type      string `json:"type"`
	TripID    string `json:"trip_id"`
	Replaces  string `json:"replaces_event_id"`
	Cancelled string `json:"refile_event_id"`
	Insurance struct {
		Kind        string `json:"kind"`
		PayerName   string `json:"payer_name"`
		MemberID    string `json:"member_id"`
		GroupNumber string `json:"group_number"`
	} `json:"insurance"`
}

// PullPatientEvents brings back what patients did: above all, insurance they
// told us about, which sends the trip back to be filed.
func (s *Service) PullPatientEvents(ctx context.Context, agencyID string) error {
	// Those that waited go first: they are older.
	failed := []error{s.heldEvents(ctx, agencyID)}
	events, err := s.Out.PatientEvents(ctx, agencyID)
	if err != nil {
		return errors.Join(append(failed, err)...)
	}
	for _, raw := range events {
		var e patientEvent
		if err := json.Unmarshal(raw, &e); err != nil || e.EventID == "" {
			slog.Error("patient event", "agency", agencyID, "error", err)
			continue
		}
		// One that fails must not hold up the ones behind it. It comes back.
		if err := s.patientEvent(ctx, agencyID, e, raw, false); err != nil && !isNotFound(err) {
			failed = append(failed, fmt.Errorf("event %s: %w", e.EventID, err))
			continue
		}
		if err := s.Out.AckPatientEvent(ctx, agencyID, e.EventID); err != nil {
			return errors.Join(append(failed, err)...)
		}
	}
	return errors.Join(failed...)
}

// heldEvents handles what waited for its trip, for every trip that is free now.
func (s *Service) heldEvents(ctx context.Context, agencyID string) error {
	var ready []json.RawMessage
	err := s.In(ctx, agencyID, func(t *Tx) error {
		rows, err := t.Query(ctx, `SELECT DISTINCT ON (h.trip_id) h.body FROM held_events h JOIN trips t USING (agency_id, trip_id)
			WHERE h.agency_id=$1 AND h.done_at IS NULL AND t.status <> 'needs_person' AND t.stage <> ALL($2) ORDER BY h.trip_id, h.seq LIMIT 500`, agencyID, claimOutStages)
		if err != nil {
			return err
		}
		ready, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		return err
	})
	failed := []error{err}
	for _, raw := range ready {
		var e patientEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			failed = append(failed, err)
			continue
		}
		if err := s.patientEvent(ctx, agencyID, e, raw, true); err != nil {
			failed = append(failed, fmt.Errorf("event %s: %w", e.EventID, err))
		}
	}
	return errors.Join(failed...)
}

// claimOutStages: a payer has the claim, or is about to.
var claimOutStages = []string{Transmission, AwaitingPayment, Appeal}

// patientEvent acts on one event, or keeps it until the trip is free. held says
// that it was kept already.
func (s *Service) patientEvent(ctx context.Context, agencyID string, e patientEvent, raw []byte, held bool) error {
	if e.Type != "claim.refile_requested" && e.Type != "claim.refile_cancelled" {
		return nil // patient billing keeps its own books; invoicing asks how it ended
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		tr, err := t.Trip(e.TripID)
		if err != nil {
			return err
		}
		if held {
			// Another program may have done it since the list was made.
			tag, err := t.Exec(ctx, "SELECT 1 FROM held_events WHERE agency_id=$1 AND event_id=$2 AND done_at IS NULL", agencyID, e.EventID)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
		} else {
			tag, err := t.Exec(ctx, "INSERT INTO intake (agency_id, message_id, body_hash, answer, received_at) VALUES ($1,$2,$3,'{}',$4) ON CONFLICT DO NOTHING", agencyID, e.EventID, hash(e.EventID), t.Now)
			if err != nil || tag.RowsAffected() == 0 {
				return err // we have it already
			}
			// The patient gave a better card, or this one was no good. If the
			// earlier one still waits here, nobody has billed it yet: forget it.
			tag, err = t.Exec(ctx, "UPDATE held_events SET done_at=$4 WHERE agency_id=$1 AND trip_id=$2 AND event_id=$3 AND done_at IS NULL",
				agencyID, tr.ID, e.Replaces+e.Cancelled, t.Now)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				if err := t.audit(tr.ID, "patient billing", "insurance.dropped", map[string]any{"event_id": e.Replaces + e.Cancelled}); err != nil || e.Cancelled != "" {
					return err
				}
			}
		}
		st := &tr.State
		claimOut := oneOf(tr.Stage, claimOutStages...)
		if tr.Status == "needs_person" || claimOut && e.Type == "claim.refile_requested" {
			if held {
				return nil // the trip got busy again
			}
			if err := t.exec("INSERT INTO held_events (agency_id, event_id, trip_id, body, held_at) VALUES ($1,$2,$3,$4,$5)", agencyID, e.EventID, tr.ID, raw, t.Now); err != nil {
				return err
			}
			if e.Type == "claim.refile_cancelled" {
				return nil
			}
			return t.audit(tr.ID, "patient billing", "insurance.waits", map[string]any{"event_id": e.EventID, "payer": e.Insurance.PayerName})
		}
		if e.Type == "claim.refile_cancelled" {
			if st.RefileEventID == e.Cancelled && !claimOut && tr.Stage != Finished {
				st.RefileEventID, st.BalanceSent, st.Balance = "", true, nil
				if err := t.move(tr, Next{Stage: Invoicing, At: t.Now.AddDate(0, 0, 7), Note: "that insurance was no good"}, "patient billing"); err != nil {
					return err
				}
			}
		} else {
			p := Payer{Kind: e.Insurance.Kind, Name: e.Insurance.PayerName, MemberID: e.Insurance.MemberID, GroupNumber: e.Insurance.GroupNumber}
			switch p.Kind {
			case "medicaid":
				p.Kind = OtherMedicaid
				if strings.EqualFold(tr.Chart.Origin.Address.State, "TX") {
					p.Kind = TexasMedicaid
				}
			case "other":
				p.Kind = Auto
			}
			list := slices.Clone(tr.Chart.Payers)
			at := slices.IndexFunc(list, func(x Payer) bool { return x.key() == p.key() })
			if at < 0 {
				at, list = len(list), append(list, p)
			}
			if err := tr.fix("payers", list); err != nil {
				return err
			}
			if err := tr.fix("core_self_pay", false); err != nil {
				return err
			}
			st.Payer, st.KnownPayers, st.RefileEventID, st.BalanceSent, st.Searched = at, len(list), e.EventID, false, true
			st.Replaces, st.Balance = "", nil
			if err := t.move(tr, Next{Stage: InsuranceReview, Note: "the patient added " + p.Name}, "patient billing"); err != nil {
				return err
			}
		}
		if held {
			return t.exec("UPDATE held_events SET done_at=$3 WHERE agency_id=$1 AND event_id=$2", agencyID, e.EventID, t.Now)
		}
		return nil
	})
}
