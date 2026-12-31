package bill

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

// What the office needs when a patient phones or a letter comes back.

type actorKey struct{}

// As says that a staff member does what comes next for the patient, for example
// on the phone. The log then shows their name and not the patient's.
func As(ctx context.Context, who Staff) context.Context {
	return context.WithValue(ctx, actorKey{}, who.ID)
}

// by is who acts: a staff member on the phone, or the patient.
func (t *Tx) by() string {
	if id, ok := t.ctx.Value(actorKey{}).(string); ok {
		return id
	}
	return patientWho
}

// Found is one search result.
type Found struct {
	TripID, Name string
	Born         time.Time
	ServiceDate  time.Time
	Status       string
	Cents        int64 // what is owed
	Paused       bool
}

var notCode = regexp.MustCompile(`[^A-Z0-9]`)

// Find looks for bills by trip number, claim number, the code on the bill, a
// phone number, or the start of a name: "ana", "ana lopez", "lopez" or
// "lopez, ana".
func (s *Service) Find(ctx context.Context, agencyID, q string) (out []Found, err error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	name := strings.Join(strings.Fields(strings.ToLower(q)), " ")
	if last, first, ok := strings.Cut(name, ","); ok {
		name = strings.TrimSpace(last) + "|" + strings.TrimSpace(first)
	}
	phone := digits(q)
	if len(phone) == 11 && phone[0] == '1' {
		phone = phone[1:]
	}
	if len(phone) != 10 {
		phone = "-" // matches nothing
	}
	code := notCode.ReplaceAllString(strings.ToUpper(q), "")
	err = s.In(ctx, agencyID, func(t *Tx) error {
		// Everything that starts with name sorts between name and name + the last
		// character there is. LIKE would not use an index behind row security.
		return collect(t, &out, `WITH hits AS (
				SELECT trip_id FROM accounts WHERE agency_id=$1 AND trip_id=$2
				UNION SELECT trip_id FROM accounts WHERE agency_id=$1 AND claim_id=$2
				UNION SELECT trip_id FROM bill_codes WHERE agency_id=$1 AND code=$3
				UNION SELECT trip_id FROM accounts WHERE agency_id=$1 AND phone_key=$4
				UNION SELECT trip_id FROM accounts WHERE agency_id=$1 AND person_key ~>=~ $5 AND person_key ~<~ $6
				UNION SELECT trip_id FROM accounts WHERE agency_id=$1 AND name_key ~>=~ $5 AND name_key ~<~ $6),
			best AS (SELECT a.trip_id, a.first_name, a.last_name, a.date_of_birth, a.date_of_service, a.status FROM hits JOIN accounts a USING (trip_id) WHERE a.agency_id=$1 ORDER BY a.date_of_service DESC, a.trip_id LIMIT 100)
			SELECT trip_id, first_name || ' ' || last_name, date_of_birth, date_of_service, status,
				(SELECT coalesce(sum(amount_cents),0)::bigint FROM ledger l WHERE l.agency_id=$1 AND l.trip_id=best.trip_id),
				EXISTS (SELECT 1 FROM pauses p WHERE p.agency_id=$1 AND p.trip_id=best.trip_id AND p.closed_on IS NULL)
			FROM best ORDER BY date_of_service DESC, trip_id`, agencyID, q, code, phone, name, name+"\U0010FFFF")
	})
	return
}

// Note writes a note on a bill, such as what the patient said on the phone. It
// goes in the audit log, so it cannot be changed later.
func (s *Service) Note(ctx context.Context, agencyID, trip string, who Staff, words string) error {
	words, err := needWords(words)
	if err != nil {
		return err
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		if _, err := t.Account(trip); err != nil {
			return err
		}
		return t.audit(trip, who.ID, "note.added", map[string]any{"words": words})
	})
}

var zipPattern = regexp.MustCompile(`^\d{5}(-\d{4})?$`)

// The states, D.C., the territories and the military's own three.
var states = strings.Fields(`AL AK AZ AR CA CO CT DE FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX
	UT VT VA WA WV WI WY DC PR GU VI AS MP AA AE AP`)

func (a *Address) check() error {
	for _, p := range []*string{&a.Line1, &a.Line2, &a.City, &a.State, &a.Zip} {
		if *p = strings.Join(strings.Fields(*p), " "); len(*p) > 100 {
			return bad("too_long", "That is too long.")
		}
	}
	a.State = strings.ToUpper(a.State)
	if a.Line1 == "" || a.City == "" || !slices.Contains(states, a.State) || !zipPattern.MatchString(a.Zip) {
		return bad("need_address", "Enter the street, city, two-letter state and ZIP code.")
	}
	return nil
}

// noContact is why a bill waits when there is no way to reach the patient.
const noContact = "There is no address, email or phone to send a bill to."

// withPerson runs f on a trip and on the person's other trips at the agency.
func (t *Tx) withPerson(a *Account, f func(*Account) error) error {
	others, err := t.samePerson(a)
	if err != nil {
		return err
	}
	if err := f(a); err != nil {
		return err
	}
	for _, id := range others {
		o, err := t.Account(id)
		if err != nil {
			return err
		}
		if err := f(o); err != nil {
			return err
		}
		if err := t.settle(o); err != nil {
			return err
		}
	}
	return nil
}

// SetAddress saves a new mailing address. A bill that waited for a good address
// goes on. An estate keeps its own address. With everywhere it covers all the
// person's bills at the agency, also those at another address. That is for staff only: a
// patient changes the bills that they see together on the website.
func (s *Service) SetAddress(ctx context.Context, agencyID, trip string, addr Address, everywhere bool) error {
	if err := addr.check(); err != nil {
		return err
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if a.EstateRep != "" {
			return conflict("estate_address", "This bill goes to the estate. Record the estate again to change where it goes.")
		}
		change := func(a *Account) error {
			if a.EstateRep != "" {
				return nil
			}
			if a.Address == addr { // it was right after all
				return t.addressIsGood(a)
			}
			a.Address = addr
			// Until the sender has a different address too, ours stands.
			if err := t.exec("UPDATE accounts SET address_ours=true WHERE agency_id=$1 AND trip_id=$2", agencyID, a.TripID); err != nil {
				return err
			}
			if err := t.audit(a.TripID, t.by(), "address.changed", map[string]any{"city": addr.City, "state": addr.State}); err != nil {
				return err
			}
			return t.addressIsGood(a)
		}
		if !everywhere {
			mine, err := t.together(a)
			if err != nil {
				return err
			}
			if err := change(a); err != nil {
				return err
			}
			for _, id := range mine {
				o, err := t.Account(id)
				if err != nil {
					return err
				}
				if err := errors.Join(change(o), t.settle(o)); err != nil {
					return err
				}
			}
			return nil
		}
		return t.withPerson(a, change)
	})
}

func (t *Tx) addressIsGood(a *Account) error {
	if err := t.closePause(a, PauseAddress, t.by(), "new address"); err != nil {
		return err
	}
	if p := a.pause(PauseReview); p != nil && p.Detail == noContact {
		return t.closePause(a, PauseReview, t.by(), "new address")
	}
	return nil
}

// MailCameBack pauses every bill that goes to the same address, because the
// patient never got them. Time does not run against someone who saw no bill.
func (s *Service) MailCameBack(ctx context.Context, agencyID, trip, by, detail string) error {
	if detail = strings.TrimSpace(detail); len(detail) > 1000 {
		return bad("too_long", "That is too long.")
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		if a.Address.Line1 == "" {
			return conflict("no_mail", "This bill has no mailing address, so no letter went out.")
		}
		from := a.Address
		why := strings.TrimSpace("Mail came back from " + strings.ReplaceAll(from.String(), "\n", ", ") + ". " + detail)
		return t.withPerson(a, func(o *Account) error {
			if o.TripID != a.TripID && (o.Address != from || o.Balance <= 0) {
				return nil
			}
			return t.openPause(o, PauseAddress, by, why)
		})
	})
}

// Copy mails the bill again, as it stands today. It does not count as another
// statement and changes no dates.
func (s *Service) Copy(ctx context.Context, agencyID, trip string, who Staff) error {
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		switch {
		case a.Paused():
			return conflict("paused", "This bill is on hold, so it cannot be sent.")
		case a.Balance <= 0:
			return conflict("nothing_owed", "There is nothing to pay on this bill.")
		case a.Address.Line1 == "":
			return conflict("no_mail", "Enter a mailing address first.")
		case a.Sent == 0:
			return conflict("not_yet", "The first statement has not gone out yet.")
		}
		// One copy a day is enough, however often the button is pressed.
		key := "copy:" + trip + ":" + t.Today.Format(time.DateOnly)
		if err := t.send(a, "statement", key, "statement", nil); err != nil {
			return err
		}
		return t.audit(trip, who.ID, "statement.copied", map[string]any{"balance_cents": a.Balance})
	})
}

const workItems = `
	SELECT 'approval:' || p.kind AS kind, p.approval_id AS id, p.trip_id, a.first_name || ' ' || a.last_name AS name, p.amount_cents, p.reason AS says, '{}'::jsonb AS body, p.asked_by, (p.asked_at AT TIME ZONE $3)::date AS since, p.group_id AS grp
	  FROM approvals p JOIN accounts a USING (agency_id, trip_id) WHERE p.agency_id=$1 AND p.status='waiting'
	UNION ALL
	SELECT r.kind, r.request_id, r.trip_id, a.first_name || ' ' || a.last_name, 0, '', r.body, 'patient', (r.created_at AT TIME ZONE $3)::date, r.group_id
	  FROM requests r JOIN accounts a USING (agency_id, trip_id) WHERE r.agency_id=$1 AND r.status='open'
	UNION ALL
	SELECT p.reason, p.pause_id, p.trip_id, a.first_name || ' ' || a.last_name, 0, p.detail, '{}'::jsonb, p.opened_by, p.opened_on, ''
	  FROM pauses p JOIN accounts a USING (agency_id, trip_id) WHERE p.agency_id=$1 AND p.closed_on IS NULL
	   AND (p.reason IN ('bankruptcy','death','needs_review','bad_address') OR p.reason='payer_pending' AND p.opened_on <= $2::date - 45)
	   AND NOT EXISTS (SELECT 1 FROM approvals w WHERE w.agency_id=p.agency_id AND w.trip_id=p.trip_id AND w.closes_pause=p.reason AND w.status='waiting')`

// Work lists what is waiting at an agency, oldest first. Dates are the agency's
// own. A payer that has not answered shows up only after 45 days.
func (s *Service) Work(ctx context.Context, agencyID string) ([]WorkItem, error) {
	return s.WorkPart(ctx, agencyID, "", "", 5000)
}

// WorkPart is the same for one kind of work, or for one trip.
func (s *Service) WorkPart(ctx context.Context, agencyID, kind, trip string, limit int) (items []WorkItem, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		return collect(t, &items, `SELECT w.*, CASE WHEN grp='' THEN 1 WHEN kind LIKE 'approval:%' THEN (SELECT count(*)::int FROM approvals o WHERE o.agency_id=$1 AND o.group_id=grp AND o.status='waiting' AND 'approval:'||o.kind=w.kind AND o.asked_by=w.asked_by)
				ELSE (SELECT count(*)::int FROM requests o WHERE o.agency_id=$1 AND o.group_id=grp AND o.status='open' AND o.kind=w.kind) END,
			CASE WHEN grp='' THEN amount_cents WHEN kind LIKE 'approval:%' THEN (SELECT coalesce(sum(o.amount_cents),0)::bigint FROM approvals o WHERE o.agency_id=$1 AND o.group_id=grp AND o.status='waiting' AND 'approval:'||o.kind=w.kind AND o.asked_by=w.asked_by)
				ELSE (SELECT coalesce(sum(l.amount_cents),0)::bigint FROM requests o JOIN ledger l USING (agency_id, trip_id) WHERE o.agency_id=$1 AND o.group_id=grp AND o.status='open' AND o.kind=w.kind) END
			FROM (`+workItems+") w WHERE ($4='' OR kind=$4) AND ($5='' OR trip_id=$5) ORDER BY since, id LIMIT $6",
			agencyID, t.Today, t.Agency.Timezone, kind, trip, limit)
	})
	return
}

// WorkKind is one kind of work with how much of it waits.
type WorkKind struct {
	Kind  string
	Count int
}

// WorkKinds counts the waiting work, most first.
func (s *Service) WorkKinds(ctx context.Context, agencyID string) (out []WorkKind, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		return collect(t, &out, "SELECT kind, count(*)::int FROM ("+workItems+") w GROUP BY 1 ORDER BY 2 DESC, 1", agencyID, t.Today, t.Agency.Timezone)
	})
	return
}

// senderMoved says whether the sender now has another address than the last time.
func senderMoved(old *Account, b *Balance) bool {
	return old.Source.Patient.Address != b.Patient.Address
}

// OfficeOffers are the payment plans a staff member can set up on the phone.
func (s *Service) OfficeOffers(ctx context.Context, agencyID, trip string) (out []Offer, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		out = nil
		a, err := t.Account(trip)
		if err == nil && !a.Paused() && a.Plan == nil && a.Status == "open" && a.Balance > 0 {
			out = t.Offers(a)
		}
		return err
	})
	return
}
