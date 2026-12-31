package desk

import (
	"context"
	"strings"

	"loadedmile/facilities/internal/owes"
)

// TripLine is one row of a list of trips.
type TripLine struct {
	TripID, ServiceDate, Patient, State, FacilityID, Facility, Since string
	Say                                                              string
}

// Trips lists trips in some states, longest waiting first.
func (s *Service) Trips(ctx context.Context, w *Who, agency, state, search string) (out []TripLine, err error) {
	if err = w.can(agency, Look); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(search)) + "%"
		out, err = rowsOf[TripLine](t, `SELECT t.trip_id, t.service_date::text, t.patient, t.state, t.facility_id, coalesce(f.name,''), t.since::text, coalesce(t.verdict->>'say','')
			FROM trips t LEFT JOIN facilities f ON f.agency_id=t.agency_id AND f.facility_id=t.facility_id
			WHERE t.agency_id=$1 AND ($2='' AND t.state <> 'insurer' OR $2='all' OR t.state=$2) AND ($3='%%' OR t.patient ILIKE $3 OR t.trip_id ILIKE $3) ORDER BY t.since, t.service_date, t.trip_id LIMIT 300`, agency, state, like)
		return
	})
	return
}

// Counts says how many trips stand where.
func (t *Tx) counts() (map[string]int, error) {
	l, err := rowsOf[struct {
		State string
		N     int
	}](t, "SELECT state, count(*)::int FROM trips WHERE agency_id=$1 GROUP BY 1", t.Agency.ID)
	m := map[string]int{}
	for _, x := range l {
		m[x.State] = x.N
	}
	return m, err
}

// Said is one answer a person gave.
type Said struct{ Field, Value, Why, By, On string }

// TripPage is everything about one trip.
type TripPage struct {
	Trip       TripLine
	Level      string
	Miles      int64
	Facts      *owes.Facts
	Verdict    *owes.Verdict
	Said       []Said
	Charges    []Charge
	BillBy     string // last day for the insurance claim
	Facilities []Facility
}

// Name gives a facility's name for its ID.
func (p *TripPage) Name(id string) string {
	for _, f := range p.Facilities {
		if f.FacilityID == id {
			return f.Name
		}
	}
	return id
}

// Trip reads one trip, and writes down who opened it.
func (s *Service) Trip(ctx context.Context, w *Who, agency, id string) (p *TripPage, err error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	return p, s.In(ctx, agency, func(t *Tx) error {
		r, f, said, err := t.facts(id, false)
		if err != nil {
			return err
		}
		p = &TripPage{Level: r.Level, Miles: r.Miles, Facts: f, Verdict: verdict(f, said), BillBy: owes.BillInsurerBy(f)}
		l, err := rowsOf[TripLine](t, `SELECT t.trip_id, t.service_date::text, t.patient, t.state, t.facility_id, coalesce(f.name,''), t.since::text, '' FROM trips t LEFT JOIN facilities f ON f.agency_id=t.agency_id AND f.facility_id=t.facility_id WHERE t.agency_id=$1 AND t.trip_id=$2`, agency, id)
		if err != nil {
			return err
		}
		p.Trip = l[0]
		if p.Said, err = rowsOf[Said](t, "SELECT field, value::text, why, by_whom, at::date::text FROM answers WHERE agency_id=$1 AND trip_id=$2 ORDER BY at", agency, id); err != nil {
			return err
		}
		if p.Charges, err = t.charges("AND c.trip_id=$2 ORDER BY c.made_at", id); err != nil {
			return err
		}
		if p.Facilities, err = t.facilities(); err != nil {
			return err
		}
		return t.log(w.Name, "trip.opened", id, nil)
	})
}

func (t *Tx) facilities() ([]Facility, error) {
	return rowsOf[Facility](t, "SELECT facility_id, version, name, kind, public_entity, monthly_board, address, email, contact FROM facilities WHERE agency_id=$1 ORDER BY name, facility_id", t.Agency.ID)
}

// Account is what one facility owes.
type Account struct {
	Facility  Facility
	Open      int64    // on invoices that went out
	Disputed  int64    // of that
	Aging     [5]int64 // not due yet, then 1-30, 31-60, 61-90 and over 90 days late, without disputed lines
	Unbilled  int64    // ready, or on a draft
	Unmatched int64    // money that came and is not on any line
	Contract  *Contract
	Waiting   int // contracts to approve
}

func (t *Tx) accounts(only string) ([]Account, error) {
	fs, err := t.facilities()
	if err != nil {
		return nil, err
	}
	out, at := []Account{}, map[string]int{}
	for _, f := range fs {
		if only == "" || f.FacilityID == only {
			at[f.FacilityID] = len(out)
			out = append(out, Account{Facility: f})
		}
	}
	l, err := rowsOf[struct {
		Facility string
		Late     int
		Sent     bool
		Disputed bool
		Open     int64
	}](t, `SELECT x.facility_id, coalesce($2::date - i.due_on, 0)::int, i.number IS NOT NULL, x.dispute <> '', sum(x.cents - x.credited - x.paid)::bigint
		FROM (`+chargeSQL+`) x LEFT JOIN invoices i ON i.agency_id=$1 AND i.invoice_id=x.invoice_id WHERE x.cents <> x.credited + x.paid GROUP BY 1,2,3,4`, t.Agency.ID, t.Today)
	if err != nil {
		return nil, err
	}
	for _, r := range l {
		i, ok := at[r.Facility]
		if !ok {
			continue
		}
		a := &out[i]
		switch {
		case !r.Sent:
			a.Unbilled += r.Open
		case r.Disputed:
			a.Open += r.Open
			a.Disputed += r.Open
		default:
			a.Open += r.Open
			n := 0
			if r.Late > 0 {
				n = min((r.Late-1)/30, 3) + 1
			}
			a.Aging[n] += r.Open
		}
	}
	m, err := rowsOf[struct {
		Facility string
		Cents    int64
	}](t, `SELECT p.facility_id, (sum(p.cents) - coalesce((SELECT sum(a.cents) FROM applied a JOIN payments q ON q.agency_id=a.agency_id AND q.payment_id=a.payment_id WHERE a.agency_id=$1 AND q.facility_id=p.facility_id),0))::bigint
		FROM payments p WHERE p.agency_id=$1 GROUP BY 1`, t.Agency.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range m {
		if i, ok := at[r.Facility]; ok {
			out[i].Unmatched = r.Cents
		}
	}
	cs, err := t.contracts("AND facility_id <> '' ORDER BY starts_on")
	if err != nil {
		return nil, err
	}
	for i := range cs {
		c := &cs[i]
		n, ok := at[c.FacilityID]
		switch {
		case !ok:
		case c.ApprovedBy == "":
			out[n].Waiting++
		case c.StartsOn <= t.Today:
			if out[n].Contract = c; c.EndsOn != "" && c.EndsOn < t.Today {
				out[n].Contract = nil
			}
		}
	}
	return out, nil
}

// Home is where one agency stands.
type Home struct {
	Agency   *Agency
	Counts   map[string]int
	Accounts []Account
	Drafts   []Invoice
	Late     []Invoice // 90 days late: a person decides
	Credits  []CreditLine
	Waiting  []Contract // to approve
	Disputes []DisputeLine
	Total    Account
	Prices   bool // there is an approved price list
	ToMatch  int  // facilities with money that is not on any line
}

// Todo counts what waits for a person.
func (h *Home) Todo() int {
	return h.Counts["question"] + h.Counts["proof"] + h.Counts["price"] + h.Counts["pay_back"] + h.Counts["changed"] + len(h.Drafts) + len(h.Late) + len(h.Credits) + len(h.Waiting) + len(h.Disputes) + h.ToMatch
}

// Name gives a facility's name for its ID.
func (h *Home) Name(id string) string {
	for _, a := range h.Accounts {
		if a.Facility.FacilityID == id {
			return a.Facility.Name
		}
	}
	return id
}

// CreditLine is a credit that waits for approval.
type CreditLine struct {
	ID, ChargeID, Way, Why, Patient, ServiceDate, FacilityID, By string
	Cents                                                        int64
}

// DisputeLine is an open dispute.
type DisputeLine struct {
	ID, ChargeID, Reason, Says, OpenedOn, Patient, ServiceDate, FacilityID, InvoiceID string
	Number                                                                            int64
	Cents                                                                             int64
	CreditWaits                                                                       bool
}

func (t *Tx) credits(where string, a ...any) ([]CreditLine, error) {
	return rowsOf[CreditLine](t, `SELECT k.credit_id, k.charge_id, split_part(k.why,'|',1), substr(k.why, strpos(k.why,'|')+1), c.patient, c.service_date::text, c.facility_id, k.made_by_name, k.cents FROM credits k JOIN charges c USING (agency_id, charge_id)
		WHERE k.agency_id=$1 AND k.dropped_at IS NULL `+where, append([]any{t.Agency.ID}, a...)...)
}

func (t *Tx) disputes(where string, a ...any) ([]DisputeLine, error) {
	return rowsOf[DisputeLine](t, `SELECT d.dispute_id, d.charge_id, d.reason, d.says, d.opened_on::text, c.patient, c.service_date::text, c.facility_id, i.invoice_id, i.number, c.cents,
		EXISTS (SELECT 1 FROM credits k WHERE k.agency_id=d.agency_id AND k.dispute_id=d.dispute_id AND k.number IS NULL AND k.dropped_at IS NULL)
		FROM disputes d JOIN charges c USING (agency_id, charge_id) JOIN invoices i USING (agency_id, invoice_id) WHERE d.agency_id=$1 AND d.outcome IS NULL `+where+` ORDER BY d.opened_on, d.dispute_id`, append([]any{t.Agency.ID}, a...)...)
}

// Home adds up one agency.
func (s *Service) Home(ctx context.Context, w *Who, agency string) (*Home, error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	h := &Home{}
	return h, s.In(ctx, agency, func(t *Tx) (err error) {
		*h = Home{Agency: t.Agency}
		if h.Counts, err = t.counts(); err != nil {
			return
		}
		if h.Accounts, err = t.accounts(""); err != nil {
			return
		}
		for _, a := range h.Accounts {
			h.Total.Open += a.Open
			h.Total.Disputed += a.Disputed
			h.Total.Unbilled += a.Unbilled
			h.Total.Unmatched += a.Unmatched
			if a.Unmatched != 0 {
				h.ToMatch++
			}
			for i, n := range a.Aging {
				h.Total.Aging[i] += n
			}
		}
		if h.Drafts, err = t.invoices("AND number IS NULL AND EXISTS (SELECT 1 FROM charges c WHERE c.agency_id=invoices.agency_id AND c.invoice_id=invoices.invoice_id) ORDER BY through, invoice_id"); err != nil {
			return
		}
		late, err := t.invoices("AND EXISTS (SELECT 1 FROM notices n WHERE n.agency_id=invoices.agency_id AND n.invoice_id=invoices.invoice_id AND n.stage=$2) ORDER BY number", len(Stages))
		if err != nil {
			return
		}
		for _, i := range late {
			if i.Open > i.Disputed {
				h.Late = append(h.Late, i)
			}
		}
		if h.Credits, err = t.credits("AND k.number IS NULL ORDER BY k.made_at"); err != nil {
			return
		}
		if h.Waiting, err = t.contracts("AND approved_at IS NULL ORDER BY made_at"); err != nil {
			return
		}
		if h.Disputes, err = t.disputes(""); err != nil {
			return
		}
		list, err := t.contractFor("", t.Today)
		h.Prices = list != nil
		return
	})
}

// PaymentLine is one payment as the account page shows it.
type PaymentLine struct {
	ID, Date, Reference, By, Undone string
	Cents, Left                     int64
}

// AccountPage is one facility with its bills and payments.
type AccountPage struct {
	Account  Account
	Invoices []Invoice
	Payments []PaymentLine
	Disputes []DisputeLine
}

// Account reads one facility's account.
func (s *Service) Account(ctx context.Context, w *Who, agency, facility string) (p *AccountPage, err error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	return p, s.In(ctx, agency, func(t *Tx) error {
		l, err := t.accounts(facility)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		p = &AccountPage{Account: l[0]}
		if p.Invoices, err = t.invoices("AND facility_id=$2 AND EXISTS (SELECT 1 FROM charges c WHERE c.agency_id=invoices.agency_id AND c.invoice_id=invoices.invoice_id) ORDER BY number DESC NULLS FIRST LIMIT 200", facility); err != nil {
			return err
		}
		if p.Disputes, err = t.disputes("AND c.facility_id=$2", facility); err != nil {
			return err
		}
		p.Payments, err = rowsOf[PaymentLine](t, `SELECT p.payment_id, p.on_date::text, p.reference, p.by_whom,
			coalesce((SELECT string_agg(CASE WHEN u.why='refund' THEN 'Refunded' ELSE 'Returned: '||u.why END, '. ') FROM payments u WHERE u.agency_id=p.agency_id AND u.undoes=p.payment_id),''), p.cents,
			(p.cents + (SELECT coalesce(sum(u.cents),0) FROM payments u WHERE u.agency_id=p.agency_id AND u.undoes=p.payment_id) - (SELECT coalesce(sum(a.cents),0) FROM applied a WHERE a.agency_id=p.agency_id AND a.payment_id=p.payment_id))::bigint
			FROM payments p WHERE p.agency_id=$1 AND p.facility_id=$2 AND p.undoes='' ORDER BY p.on_date DESC, p.at DESC LIMIT 200`, agency, facility)
		return err
	})
}

// Notice is one reminder that went out.
type Notice struct {
	Stage int
	On    string
	Cents int64
}

// InvoicePage is one invoice.
type InvoicePage struct {
	Invoice  *Invoice
	Facility *Facility
	Agency   *Agency
	Interest *Interest
	Notices  []Notice
	Disputes []DisputeLine
	Credits  []CreditLine // waiting
	Issued   []CreditLine
}

// Invoice reads one invoice.
func (s *Service) Invoice(ctx context.Context, w *Who, agency, id string) (p *InvoicePage, err error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	return p, s.In(ctx, agency, func(t *Tx) error {
		l, err := t.invoices("AND invoice_id=$2", id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		p = &InvoicePage{Invoice: &l[0], Agency: t.Agency}
		if p.Facility, err = t.facility(l[0].FacilityID); err != nil {
			return err
		}
		if p.Interest, err = t.interest(p.Invoice); err != nil {
			return err
		}
		if p.Notices, err = rowsOf[Notice](t, "SELECT stage, on_date::text, cents FROM notices WHERE agency_id=$1 AND invoice_id=$2 ORDER BY stage", agency, id); err != nil {
			return err
		}
		if p.Disputes, err = t.disputes("AND c.invoice_id=$2", id); err != nil {
			return err
		}
		if p.Credits, err = t.credits("AND c.invoice_id=$2 AND k.number IS NULL ORDER BY k.made_at", id); err != nil {
			return err
		}
		if p.Issued, err = t.credits("AND c.invoice_id=$2 AND k.number IS NOT NULL ORDER BY k.number", id); err != nil {
			return err
		}
		return t.log(w.Name, "invoice.opened", id, nil)
	})
}

// LogLine is one line of who did what.
type LogLine struct{ At, Who, What, About string }

// Log lists the newest lines for one agency.
func (s *Service) Log(ctx context.Context, w *Who, agency string) (out []LogLine, err error) {
	if err = w.can(agency, Approve); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = rowsOf[LogLine](t, "SELECT to_char(at AT TIME ZONE $2,'YYYY-MM-DD HH24:MI'), who, what, about FROM log WHERE agency_id=$1 ORDER BY seq DESC LIMIT 300", agency, t.Agency.Timezone)
		return
	})
	return
}

// SetPrime writes down the prime rate that counts for a Texas fiscal year.
func (s *Service) SetPrime(ctx context.Context, year, bps int, source string) error {
	if year < 2000 || year > 2100 || bps < 0 || bps > 3000 || len(source) < 5 {
		return bad("bad_rate", "Give the fiscal year, the rate in hundredths of a percent, and where you read it.")
	}
	_, err := s.DB.Exec(ctx, "INSERT INTO prime_rates VALUES ($1,$2,$3) ON CONFLICT (fiscal_year) DO UPDATE SET bps=excluded.bps, source=excluded.source", year, bps, source)
	return err
}
