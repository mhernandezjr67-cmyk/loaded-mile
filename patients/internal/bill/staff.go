package bill

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"loadedmile/patients/internal/rules"
)

// Staff is a signed-in person. Role belongs to the agency being worked on.
type Staff struct {
	ID, Name, Role string
}

func needWords(s string) (string, error) {
	if s = strings.TrimSpace(s); s == "" || len(s) > 4000 {
		return "", bad("need_words", "Write a short explanation. The patient or the record needs it.")
	}
	return s, nil
}

// openRequest finds the open request of one kind on a trip.
func (t *Tx) openRequest(a *Account, kind string) (id string, err error) {
	var status string
	err = t.QueryRow(t.ctx, `SELECT request_id, status FROM requests WHERE agency_id=$1 AND trip_id=$2 AND kind=$3 AND status <> 'done'`,
		t.Agency.ID, a.TripID, kind).Scan(&id, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", conflict("no_request", "There is no open request.")
	}
	if err == nil && status == "awaiting_approval" {
		return "", conflict("already_waiting", "This is already waiting for approval.")
	}
	return
}

func (t *Tx) finishRequest(id, by, answer string) error {
	return t.exec(`UPDATE requests SET status='done', closed_at=$2, closed_by=$3, answer=$4 WHERE request_id=$1`, id, t.Now, by, answer)
}

// Answer closes an insurance, help or dispute request with no money change,
// tells the patient why, and lets billing start again.
func (s *Service) Answer(ctx context.Context, agencyID, trip string, who Staff, kind, words string) error {
	words, err := needWords(words)
	if err != nil {
		return err
	}
	reason := map[string]string{"insurance": PauseInsurance, "help": PauseHelp, "dispute": PauseDispute}[kind]
	if reason == "" {
		return bad("bad_value", "Unknown request.")
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		id, err := t.openRequest(a, kind)
		if err != nil {
			return err
		}
		if kind == "insurance" {
			// The claim people must stop working on a claim we are giving up on.
			if _, err := t.emit(a, "claim.refile_cancelled", map[string]any{"refile_event_id": a.pause(reason).Detail}); err != nil {
				return err
			}
		}
		if err := t.finishRequest(id, who.ID, words); err != nil {
			return err
		}
		if err := t.audit(trip, who.ID, kind+".answered", map[string]any{"request_id": id, "answer": words}); err != nil {
			return err
		}
		if err := t.closePause(a, reason, who.ID, "answered"); err != nil {
			return err
		}
		return t.send(a, "answer", "answer:"+id, "answer", map[string]any{"Words": words})
	})
}

// AskWriteOff asks for part or all of a balance to be forgiven. When kind is
// help, dispute, bankruptcy or death, approval also settles that matter.
func (s *Service) AskWriteOff(ctx context.Context, agencyID, trip string, who Staff, kind string, cents int64, words string) error {
	words, err := needWords(words)
	if err != nil {
		return err
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if cents <= 0 || cents > a.Balance {
			return bad("bad_amount", "The amount must be between 1 cent and %s.", Dollars(a.Balance))
		}
		var reqID, closes string
		var err error
		switch kind {
		case "help", "dispute":
			closes = map[string]string{"help": PauseHelp, "dispute": PauseDispute}[kind]
			if reqID, err = t.openRequest(a, kind); err != nil {
				return err
			}
		case PauseBankruptcy, PauseDeath:
			// Forgiving part of the bill does not make the rest collectable.
			if !a.PausedFor(kind) {
				return conflict("not_paused", "The trip is not paused for that.")
			}
			if cents != a.Balance {
				return bad("bad_amount", "Write off the whole balance, %s.", Dollars(a.Balance))
			}
			closes = kind
		case "":
		default:
			return bad("bad_value", "Unknown reason.")
		}
		if _, err = t.ask(a, "write_off", cents, words, who.ID, reqID, closes); err != nil {
			return err
		}
		if reqID == "" {
			return nil
		}
		return t.exec("UPDATE requests SET status='awaiting_approval' WHERE request_id=$1", reqID)
	})
}

// Decide approves or declines a write-off, refund or collections request. Only
// an approver may do it, and never the one who asked. The database checks this too.
func (s *Service) Decide(ctx context.Context, agencyID, approvalID string, who Staff, approve bool, words string) error {
	if who.Role != "approver" {
		return &Problem{403, "not_approver", "Only an approver can decide this."}
	}
	if len(words) > 4000 {
		return bad("too_long", "That is too long.")
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		var trip string
		err := t.QueryRow(ctx, "SELECT trip_id FROM approvals WHERE agency_id=$1 AND approval_id=$2", agencyID, approvalID).Scan(&trip)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("request")
		}
		if err != nil {
			return err
		}
		a, err := t.Account(trip) // lock first, then read what we are deciding
		if err != nil {
			return err
		}
		var kind, status, by, reason, reqID, closes string
		var cents int64
		if err := t.QueryRow(ctx, `SELECT kind, status, asked_by, reason, amount_cents, coalesce(request_id,''), coalesce(closes_pause,'')
			FROM approvals WHERE approval_id=$1`, approvalID).Scan(&kind, &status, &by, &reason, &cents, &reqID, &closes); err != nil {
			return err
		}
		if status != "waiting" {
			return conflict("already_decided", "This was already decided or withdrawn.")
		}
		if by == who.ID {
			return &Problem{403, "own_request", "You asked for this, so someone else must decide."}
		}
		word := "declined"
		if approve {
			word = "approved"
			switch {
			case kind == "write_off" && cents > a.Balance,
				kind == "refund" && cents != a.refundable(),
				kind == "collections" && cents != a.Balance:
				return conflict("amount_changed", "The balance changed since this was asked. Decline it and ask again.")
			case kind == "collections" && a.Paused():
				return conflict("paused", "Billing is paused for this trip.")
			}
		}
		if err := t.exec(`UPDATE approvals SET status=$2, decided_by=$3, decided_at=$4, decided_note=$5 WHERE approval_id=$1`,
			approvalID, word, who.ID, t.Now, words); err != nil {
			return err
		}
		if err := t.audit(trip, who.ID, kind+"."+word, map[string]any{"approval_id": approvalID, "amount_cents": cents, "note": words}); err != nil {
			return err
		}
		if !approve {
			if reqID != "" { // back to staff, still paused
				if err := t.exec("UPDATE requests SET status='open' WHERE request_id=$1", reqID); err != nil {
					return err
				}
			}
			if kind == "collections" {
				// "No" means not yet. A bill nobody writes about, asks about or
				// writes off would be forgotten, so the statements start over.
				a.newCycle(t.Today.AddDate(0, 0, t.Agency.EveryDays))
			}
			return t.settle(a)
		}
		post := func(amount int64) error {
			return t.exec(`INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, approval_id, note, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, agencyID, trip, kind, amount, "approval:"+approvalID, approvalID, reason, t.Now)
		}
		switch kind {
		case "write_off":
			if err := post(-cents); err != nil {
				return err
			}
			if _, err := t.emit(a, "write_off.posted", map[string]any{"amount_cents": cents}); err != nil {
				return err
			}
			if reqID != "" {
				if err := t.finishRequest(reqID, who.ID, reason); err != nil {
					return err
				}
			}
			if closes != "" {
				if err := t.closePause(a, closes, who.ID, "write-off approved"); err != nil {
					return err
				}
			}
			if err := t.refresh(a); err != nil {
				return err
			}
			// Do not write to someone in bankruptcy or to a grieving family about it.
			if reqID != "" {
				if err := t.send(a, "answer", "approval:"+approvalID, "helped", map[string]any{"Off": cents, "Words": reason}); err != nil {
					return err
				}
			}
		case "refund":
			if err := post(cents); err != nil { // test mode: no money moves
				return err
			}
			if _, err := t.emit(a, "refund.posted", map[string]any{"amount_cents": cents, "test": true}); err != nil {
				return err
			}
			if err := t.refresh(a); err != nil {
				return err
			}
			if err := t.send(a, "receipt", "approval:"+approvalID, "refund", map[string]any{"Paid": cents}); err != nil {
				return err
			}
		case "collections":
			a.Status = "collections"
			if _, err := t.emit(a, "collections.placed", map[string]any{"amount_cents": cents, "test": true}); err != nil {
				return err
			}
		}
		return t.settle(a)
	})
}

// Dismissed ends a bankruptcy pause when the court closed the case without a
// discharge. A discharge goes through AskWriteOff instead.
func (s *Service) Dismissed(ctx context.Context, agencyID, trip string, who Staff, words string) error {
	words, err := needWords(words)
	if err != nil {
		return err
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if !a.PausedFor(PauseBankruptcy) {
			return conflict("not_paused", "The trip is not paused for that.")
		}
		return t.closePause(a, PauseBankruptcy, who.ID, "case dismissed: "+words)
	})
}

// BillEstate sends a deceased patient's bill to the person who handles the
// estate, by mail only. Family members are never billed.
func (s *Service) BillEstate(ctx context.Context, agencyID, trip string, who Staff, rep string, addr Address) error {
	rep = strings.TrimSpace(rep)
	if rep == "" || addr.Line1 == "" || addr.City == "" || len(addr.State) != 2 || addr.Zip == "" {
		return bad("need_estate", "Enter the estate representative's name and full address.")
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if !a.PausedFor(PauseDeath) {
			return conflict("not_paused", "The trip is not paused for that.")
		}
		a.EstateRep, a.Address, a.BillTo, a.EmailOK, a.TextOK = rep, addr, "estate", false, false
		if err := t.exec(`UPDATE accounts SET email_stopped=true, text_stopped=true WHERE agency_id=$1 AND trip_id=$2`, agencyID, trip); err != nil {
			return err
		}
		if err := t.exec("DELETE FROM patient_sessions WHERE agency_id=$1 AND trip_id=$2", agencyID, trip); err != nil {
			return err
		}
		return t.closePause(a, PauseDeath, who.ID, "bill the estate")
	})
}

// Review settles a trip the rules sent to a person. Zero cents means the
// patient will not be billed.
func (s *Service) Review(ctx context.Context, agencyID, trip string, who Staff, cents int64, guardian, words string) error {
	words, err := needWords(words)
	if err != nil {
		return err
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if !a.PausedFor(PauseReview) {
			return conflict("not_paused", "The trip is not waiting for review.")
		}
		if cents > 0 && a.Address.Line1 == "" && !a.EmailOK && !a.TextOK {
			return conflict("no_address", "There is no way to reach the patient. Send the balance again with an address.")
		}
		m := a.Source.Amounts
		if limit := max(0, m.Charge-m.InsurancePaid-m.Adjustment); cents < 0 || cents > limit {
			return bad("bad_amount", "The amount must be from $0.00 to %s.", Dollars(limit))
		}
		if cents > 0 && rules.AgeOn(a.BirthDate, a.ServiceDate) < 18 {
			if guardian = strings.TrimSpace(guardian); guardian != "" {
				a.Guardian = guardian
			}
			if a.Guardian == "" {
				return bad("need_guardian", "The patient was under 18. Name the parent or guardian to bill.")
			}
			if a.BillTo == "patient" {
				a.BillTo = "guardian"
			}
		}
		d, err := t.decision(trip)
		if err != nil {
			return err
		}
		d.Action, d.BillableCents, d.BillTo = rules.Bill, cents, a.BillTo
		if cents == 0 {
			d.Action = rules.DoNotBill
		}
		d.Notes = append(d.Notes, "Decided by "+who.Name+": "+words)
		j, _ := json.Marshal(d)
		if err := t.exec("UPDATE accounts SET decision=$3 WHERE agency_id=$1 AND trip_id=$2", agencyID, trip, j); err != nil {
			return err
		}
		if delta := cents - a.Billable; delta != 0 {
			if err := t.exec(`INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, created_at) VALUES ($1,$2,'billed',$3,$4,$5)`,
				agencyID, trip, delta, "review:"+NewID("rev"), t.Now); err != nil {
				return err
			}
			a.Billable = cents
		}
		if err := t.audit(trip, who.ID, "review.decided", map[string]any{"billable_cents": cents, "why": words}); err != nil {
			return err
		}
		return t.closePause(a, PauseReview, who.ID, words)
	})
}

// WorkItem is one thing waiting for a person.
type WorkItem struct {
	Kind       string // approval, insurance, help, dispute, bankruptcy, death, needs_review, payer_pending
	ID, TripID string
	Name       string
	Cents      int64
	Text       string
	Body       json.RawMessage
	AskedBy    string
	Since      time.Time
}

// Work lists what is waiting at an agency, oldest first. Dates are the agency's own. A payer that has not
// answered shows up only after 45 days.
func (s *Service) Work(ctx context.Context, agencyID string) (items []WorkItem, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		rows, err := t.Query(ctx, `
			SELECT 'approval:' || p.kind, p.approval_id, p.trip_id, a.first_name || ' ' || a.last_name, p.amount_cents, p.reason, '{}'::jsonb, p.asked_by, (p.asked_at AT TIME ZONE $3)::date
			  FROM approvals p JOIN accounts a USING (agency_id, trip_id) WHERE p.agency_id=$1 AND p.status='waiting'
			UNION ALL
			SELECT r.kind, r.request_id, r.trip_id, a.first_name || ' ' || a.last_name, 0, '', r.body, 'patient', (r.created_at AT TIME ZONE $3)::date
			  FROM requests r JOIN accounts a USING (agency_id, trip_id) WHERE r.agency_id=$1 AND r.status='open'
			UNION ALL
			SELECT p.reason, p.pause_id, p.trip_id, a.first_name || ' ' || a.last_name, 0, p.detail, '{}'::jsonb, p.opened_by, p.opened_on
			  FROM pauses p JOIN accounts a USING (agency_id, trip_id) WHERE p.agency_id=$1 AND p.closed_on IS NULL
			   AND (p.reason IN ('bankruptcy','death','needs_review') OR p.reason='payer_pending' AND p.opened_on <= $2::date - 45)
			   AND NOT EXISTS (SELECT 1 FROM approvals w WHERE w.agency_id=p.agency_id AND w.trip_id=p.trip_id AND w.closes_pause=p.reason AND w.status='waiting')
			ORDER BY 9, 2 LIMIT 500`, agencyID, t.Today, t.Agency.Timezone)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[WorkItem])
		return err
	})
	return
}

// History is everything on file for one trip, for staff.
type History struct {
	Account  *Account
	Decision rules.Decision
	Ledger   []struct {
		At    time.Time
		Kind  string
		Cents int64
		Note  string
	}
	Pauses []struct {
		Reason, Detail, By string
		Opened             time.Time
		Closed             *time.Time
		Outcome            *string
	}
	Messages []Message
	Audit    []struct {
		At          time.Time
		Who, Action string
		Detail      string
	}
}

func (s *Service) History(ctx context.Context, agencyID, trip string) (h History, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		var err error
		if h.Account, err = t.Account(trip); err != nil {
			return err
		}
		if h.Decision, err = t.decision(trip); err != nil {
			return err
		}
		if err := collect(t, &h.Ledger, `SELECT created_at AT TIME ZONE $3, kind, amount_cents, note FROM ledger WHERE agency_id=$1 AND trip_id=$2 ORDER BY entry_id`, agencyID, trip, t.Agency.Timezone); err != nil {
			return err
		}
		if err := collect(t, &h.Pauses, `SELECT reason, detail, opened_by, opened_on, closed_on, outcome FROM pauses WHERE agency_id=$1 AND trip_id=$2 ORDER BY opened_on, pause_id`, agencyID, trip); err != nil {
			return err
		}
		if h.Messages, err = t.messages(trip); err != nil {
			return err
		}
		return collect(t, &h.Audit, `SELECT at AT TIME ZONE $3, who, action, detail::text FROM audit_log WHERE agency_id=$1 AND trip_id=$2 ORDER BY audit_id DESC LIMIT 200`, agencyID, trip, t.Agency.Timezone)
	})
	return
}

func collect[T any](t *Tx, into *[]T, sql string, args ...any) error {
	rows, err := t.Query(t.ctx, sql, args...)
	if err != nil {
		return err
	}
	*into, err = pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	return err
}
