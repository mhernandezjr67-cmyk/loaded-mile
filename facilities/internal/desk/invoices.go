package desk

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// charge money: what a line was billed at, and what is still open on it.
const chargeSQL = `SELECT c.charge_id, c.facility_id, c.trip_id, c.kind, c.service_date::text, c.patient, c.lines, c.cents, c.why, c.laws, c.enclose, coalesce(c.invoice_id,'') AS invoice_id,
	(SELECT coalesce(sum(k.cents),0) FROM credits k WHERE k.agency_id=c.agency_id AND k.charge_id=c.charge_id AND k.number IS NOT NULL)::bigint AS credited,
	(SELECT coalesce(sum(p.cents),0) FROM applied p WHERE p.agency_id=c.agency_id AND p.charge_id=c.charge_id)::bigint AS paid,
	coalesce((SELECT d.dispute_id FROM disputes d WHERE d.agency_id=c.agency_id AND d.charge_id=c.charge_id AND d.outcome IS NULL),'') AS dispute
	FROM charges c WHERE c.agency_id=$1 AND c.void_at IS NULL `

// Charge is one trip, or interest, on a facility's bill.
type Charge struct {
	ID          string `json:"charge_id"`
	FacilityID  string `json:"facility_id"`
	TripID      string `json:"trip_id"`
	Kind        string `json:"kind"`
	ServiceDate string `json:"service_date"`
	Patient     string `json:"patient"`
	Lines       []Line `json:"lines"`
	Cents       int64  `json:"amount_cents"`
	Why         string `json:"why"`
	Laws        []struct {
		Cite string `json:"cite"`
		Link string `json:"link"`
	} `json:"laws"`
	Enclose   string `json:"enclose"` // the paper the law wants sent along
	InvoiceID string `json:"invoice_id"`
	Credited  int64  `json:"credited_cents"`
	Paid      int64  `json:"paid_cents"`
	Dispute   string `json:"dispute_id"` // open now
}

// Open is what the facility still owes on it.
func (c *Charge) Open() int64 { return c.Cents - c.Credited - c.Paid }

func (t *Tx) charges(where string, a ...any) ([]Charge, error) {
	return rowsOf[Charge](t, chargeSQL+where, append([]any{t.Agency.ID}, a...)...)
}

// Invoice is one bill to one facility.
type Invoice struct {
	ID          string `json:"invoice_id"`
	FacilityID  string `json:"facility_id"`
	Through     string `json:"through"`
	Number      int64  `json:"number"` // 0 until a person sends it
	IssuedOn    string `json:"issued_on"`
	ReceivedOn  string `json:"received_on"`
	DueOn       string `json:"due_on"`
	InterestBps int    `json:"interest_bps"`
	InterestOn  string `json:"interest_from"`

	Charges  []Charge `json:"charges" db:"-"`
	Total    int64    `json:"total_cents" db:"-"`
	Open     int64    `json:"open_cents" db:"-"`
	Disputed int64    `json:"disputed_cents" db:"-"`
}

const invoiceSQL = `SELECT invoice_id, facility_id, through::text, coalesce(number,0), coalesce(issued_on::text,''), coalesce(received_on::text,''), coalesce(due_on::text,''), interest_bps, coalesce(interest_from::text,'')
	FROM invoices WHERE agency_id=$1 `

type invoiceRow struct {
	ID, FacilityID, Through     string
	Number                      int64
	IssuedOn, ReceivedOn, DueOn string
	InterestBps                 int
	InterestOn                  string
}

func (t *Tx) invoices(where string, a ...any) ([]Invoice, error) {
	rows, err := rowsOf[invoiceRow](t, invoiceSQL+where, append([]any{t.Agency.ID}, a...)...)
	if err != nil || len(rows) == 0 {
		return []Invoice{}, err
	}
	out, at, ids := make([]Invoice, len(rows)), map[string]int{}, []string{}
	for i, r := range rows {
		out[i] = Invoice{ID: r.ID, FacilityID: r.FacilityID, Through: r.Through, Number: r.Number, IssuedOn: r.IssuedOn, ReceivedOn: r.ReceivedOn, DueOn: r.DueOn, InterestBps: r.InterestBps, InterestOn: r.InterestOn, Charges: []Charge{}}
		at[r.ID] = i
		ids = append(ids, r.ID)
	}
	l, err := t.charges("AND c.invoice_id = ANY($2) ORDER BY c.service_date, c.trip_id, c.charge_id", ids)
	if err != nil {
		return nil, err
	}
	for _, c := range l {
		inv := &out[at[c.InvoiceID]]
		inv.Charges = append(inv.Charges, c)
		inv.Total += c.Cents
		inv.Open += c.Open()
		if c.Dispute != "" {
			inv.Disputed += c.Open()
		}
	}
	return out, nil
}

// nextCut is the last day of the billing period after a day.
func nextCut(after, every string) string {
	d, _ := time.Parse(time.DateOnly, after)
	if every == "week" { // weeks end on Sunday
		n := (7 - int(d.Weekday())) % 7
		if n == 0 {
			n = 7
		}
		return d.AddDate(0, 0, n).Format(time.DateOnly)
	}
	first := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
	if last := first.AddDate(0, 1, -1); last.After(d) {
		return last.Format(time.DateOnly)
	}
	return first.AddDate(0, 2, -1).Format(time.DateOnly)
}

// DraftDue puts ready charges on drafts, one for each facility, once a billing period is over.
// It returns how many periods it finished.
func (s *Service) DraftDue(ctx context.Context, agency string) (int, error) {
	for n := 0; ; n++ {
		again := false
		err := s.In(ctx, agency, func(t *Tx) error {
			again = false
			var through string
			if _, err := t.one("SELECT billed_through::text FROM agencies WHERE agency_id=$1 FOR NO KEY UPDATE", []any{agency}, &through); err != nil {
				return err
			}
			cut := nextCut(through, t.Agency.BillEvery)
			if t.Now.Format("2006-01-02 15:04") < addDays(cut, 1)+" 06:00" {
				return nil
			}
			again = true
			who, err := rowsOf[struct{ ID string }](t, "SELECT DISTINCT facility_id FROM charges WHERE agency_id=$1 AND invoice_id IS NULL AND void_at IS NULL AND service_date <= $2 ORDER BY 1", agency, cut)
			if err != nil {
				return err
			}
			for _, f := range who {
				id := "inv-" + cut + "-" + f.ID
				if err := t.exec("INSERT INTO invoices (agency_id, invoice_id, facility_id, through, made_at) VALUES ($1,$2,$3,$4,$5)", agency, id, f.ID, cut, t.Now); err != nil {
					return err
				}
				if err := t.exec("UPDATE charges SET invoice_id=$3 WHERE agency_id=$1 AND facility_id=$2 AND invoice_id IS NULL AND void_at IS NULL AND service_date <= $4", agency, f.ID, id, cut); err != nil {
					return err
				}
				if err := t.log("the program", "invoice.drafted", id, nil); err != nil {
					return err
				}
			}
			return t.exec("UPDATE agencies SET billed_through=$2 WHERE agency_id=$1", agency, cut)
		})
		if err != nil || !again {
			return n, err
		}
	}
}

// mailDays is how long we count for an invoice to arrive, until someone writes down the real day.
const mailDays = 5

func (t *Tx) facility(id string) (*Facility, error) {
	l, err := rowsOf[Facility](t, "SELECT facility_id, version, name, kind, public_entity, monthly_board, address, email, contact FROM facilities WHERE agency_id=$1 AND facility_id=$2", t.Agency.ID, id)
	if err == nil && len(l) == 0 {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

// publicDue gives the last day a public entity may pay without interest: Texas Government Code 2251.021.
func publicDue(f *Facility, received string) string {
	if f.MonthlyBoard {
		return addDays(received, 45)
	}
	return addDays(received, 30)
}

// Send gives a draft its number. After that its amounts are final.
func (s *Service) Send(ctx context.Context, w *Who, agency, id string) (number int64, err error) {
	if err := w.can(agency, Work); err != nil {
		return 0, err
	}
	return number, s.In(ctx, agency, func(t *Tx) error {
		// The agency's counter is locked first, so numbers have no gaps and a trip cannot leave the draft meanwhile.
		if _, err := t.one("SELECT last_number+1 FROM agencies WHERE agency_id=$1 FOR NO KEY UPDATE", []any{agency}, &number); err != nil {
			return err
		}
		if err := t.exec("SELECT 1 FROM trips WHERE agency_id=$1 AND trip_id IN (SELECT trip_id FROM charges WHERE agency_id=$1 AND invoice_id=$2) ORDER BY trip_id FOR UPDATE", agency, id); err != nil {
			return err
		}
		l, err := t.invoices("AND invoice_id=$2", id)
		if err != nil {
			return err
		}
		switch {
		case len(l) == 0:
			return ErrNotFound
		case l[0].Number != 0:
			return clash("already_sent", "This invoice has already gone out.")
		case len(l[0].Charges) == 0:
			return clash("empty", "Nothing is left on this draft.")
		}
		inv := &l[0]
		f, err := t.facility(inv.FacilityID)
		if err != nil {
			return err
		}
		days, bps, from := 30, 0, ""
		c, err := t.contractFor(f.FacilityID, t.Today)
		if err != nil {
			return err
		}
		if c != nil {
			days, bps = c.Terms.DueDays, c.Terms.InterestBps
		}
		due := addDays(t.Today, days)
		switch {
		case f.PublicEntity: // the law sets the time and the rate, whatever the contract says
			due, bps = publicDue(f, addDays(t.Today, mailDays)), 0
			from = addDays(due, 1)
		case bps > 0:
			from = addDays(due, 1)
		}
		var start any
		if from != "" {
			start = from
		}
		if err := t.exec("UPDATE invoices SET number=$3, issued_on=$4, due_on=$5, interest_bps=$6, interest_from=$7, approved_by=$8 WHERE agency_id=$1 AND invoice_id=$2", agency, id, number, t.Today, due, bps, start, w.Name); err != nil {
			return err
		}
		if err := t.exec("UPDATE agencies SET last_number=$2 WHERE agency_id=$1", agency, number); err != nil {
			return err
		}
		if err := t.exec("UPDATE trips SET state='billed', since=$3 WHERE agency_id=$1 AND trip_id IN (SELECT trip_id FROM charges WHERE agency_id=$1 AND invoice_id=$2 AND kind='trip')", agency, id, t.Today); err != nil {
			return err
		}
		inv.Number, inv.IssuedOn, inv.DueOn, inv.InterestOn, inv.InterestBps = number, t.Today, due, from, bps
		enclose := []string{}
		for _, c := range inv.Charges {
			if c.Enclose != "" {
				enclose = append(enclose, c.Enclose)
			}
		}
		if err := t.tell("invoice-"+fmt.Sprint(number), "invoice.issued", map[string]any{"invoice": inv, "facility": f, "remit_to": t.Agency.RemitTo, "enclose": enclose}); err != nil {
			return err
		}
		return t.log(w.Name, "invoice.sent", id, map[string]any{"number": number, "total_cents": inv.Total})
	})
}

// Received writes down the day a facility got an invoice. For a public entity the time to pay runs from it.
func (s *Service) Received(ctx context.Context, w *Who, agency, id, day string) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.exec("SELECT 1 FROM invoices WHERE agency_id=$1 AND invoice_id=$2 FOR UPDATE", agency, id); err != nil {
			return err
		}
		l, err := t.invoices("AND invoice_id=$2 AND number IS NOT NULL", id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		if !goodDay(day) || day < l[0].IssuedOn || day > t.Today {
			return bad("bad_date", "The day must be between %s and today.", l[0].IssuedOn)
		}
		f, err := t.facility(l[0].FacilityID)
		if err != nil {
			return err
		}
		due, from := l[0].DueOn, any(nil)
		if l[0].InterestOn != "" {
			from = l[0].InterestOn
		}
		if f.PublicEntity {
			var booked bool
			if _, err := t.one("SELECT EXISTS (SELECT 1 FROM interest_booked b JOIN charges c USING (agency_id, charge_id) WHERE b.agency_id=$1 AND c.invoice_id=$2)", []any{agency, id}, &booked); err != nil {
				return err
			}
			if booked {
				return clash("interest_booked", "Interest for this invoice is already on a bill, so the day cannot move.")
			}
			due = publicDue(f, day)
			from = addDays(due, 1)
		}
		if err := t.exec("UPDATE invoices SET received_on=$3, due_on=$4, interest_from=$5 WHERE agency_id=$1 AND invoice_id=$2", agency, id, day, due, from); err != nil {
			return err
		}
		return t.log(w.Name, "invoice.received", id, map[string]string{"day": day})
	})
}

// ---- interest ----

// fiscalYear is the Texas fiscal year of a day. It begins on September 1 of the year before.
func fiscalYear(day string) int {
	d, _ := time.Parse(time.DateOnly, day)
	if d.Month() >= time.September {
		return d.Year() + 1
	}
	return d.Year()
}

// Accrue adds up simple interest on one line from a day through another, both counted.
// base is what was rightly billed; paid lists payments by day, and a payment stops interest that same day.
func Accrue(base int64, paid []DayCents, from, through string, bps int) int64 {
	if base <= 0 || bps <= 0 || from == "" || through < from {
		return 0
	}
	slices.SortStableFunc(paid, func(a, b DayCents) int {
		if a.Day < b.Day {
			return -1
		}
		if a.Day > b.Day {
			return 1
		}
		return 0
	})
	var sum int64 // cents times days
	at, left := from, base
	for _, p := range paid {
		if p.Day > at && p.Day <= through {
			sum += max(left, 0) * days(at, p.Day)
			at = p.Day
		}
		if p.Day <= through {
			left -= p.Cents
		}
	}
	sum += max(left, 0) * (days(at, through) + 1)
	const year = 365 * 10000
	return (sum*int64(bps) + year/2) / year
}

// DayCents is an amount on a day.
type DayCents struct {
	Day   string
	Cents int64
}

func days(a, b string) int64 {
	x, _ := time.Parse(time.DateOnly, a)
	y, _ := time.Parse(time.DateOnly, b)
	return int64(y.Sub(x).Hours() / 24)
}

// Interest is what an invoice has earned so far.
type Interest struct {
	Bps       int    // a year
	From      string // empty when none runs
	Earned    int64  // through today, in all
	Booked    int64  // of that, already on a bill
	NoRate    bool   // a public entity, and nobody entered the prime rate for the year
	Year      int
	perCharge map[string][2]int64 // earned, booked
}

func (t *Tx) interest(inv *Invoice) (*Interest, error) {
	x := &Interest{Bps: inv.InterestBps, From: inv.InterestOn, perCharge: map[string][2]int64{}}
	if x.From == "" || inv.Number == 0 {
		x.From = ""
		return x, nil
	}
	if inv.InterestBps == 0 { // a public entity: the prime rate and one percent
		x.Year = fiscalYear(x.From)
		ok, err := t.one("SELECT bps + 100 FROM prime_rates WHERE fiscal_year=$1", []any{x.Year}, &x.Bps)
		if err != nil {
			return nil, err
		}
		x.NoRate = !ok
	}
	for i := range inv.Charges {
		c := &inv.Charges[i]
		if c.Kind != "trip" {
			continue // no interest on interest
		}
		var booked int64
		if _, err := t.one("SELECT coalesce(sum(cents),0)::bigint FROM interest_booked WHERE agency_id=$1 AND charge_id=$2", []any{t.Agency.ID, c.ID}, &booked); err != nil {
			return nil, err
		}
		x.Booked += booked
		var earned int64
		if c.Dispute == "" && t.Today >= x.From { // while a line is disputed none is asked for; if the bill stands, it runs from the first day
			paid, err := rowsOf[DayCents](t, "SELECT on_date::text, cents FROM applied WHERE agency_id=$1 AND charge_id=$2 ORDER BY on_date, seq", t.Agency.ID, c.ID)
			if err != nil {
				return nil, err
			}
			earned = Accrue(c.Cents-c.Credited, paid, x.From, t.Today, x.Bps)
		}
		x.Earned += max(earned, booked)
		x.perCharge[c.ID] = [2]int64{earned, booked}
	}
	return x, nil
}

// BookInterest puts what an invoice has earned, and is not on a bill yet, on the next invoice.
func (s *Service) BookInterest(ctx context.Context, w *Who, agency, id string) (cents int64, err error) {
	if err := w.can(agency, Work); err != nil {
		return 0, err
	}
	return cents, s.In(ctx, agency, func(t *Tx) error {
		cents = 0
		if err := t.exec("SELECT 1 FROM invoices WHERE agency_id=$1 AND invoice_id=$2 FOR UPDATE", agency, id); err != nil {
			return err
		}
		l, err := t.invoices("AND invoice_id=$2 AND number IS NOT NULL", id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		x, err := t.interest(&l[0])
		if err != nil {
			return err
		}
		for _, p := range x.perCharge {
			cents += max(p[0]-p[1], 0)
		}
		if cents == 0 {
			return clash("no_interest", "There is no new interest on this invoice.")
		}
		c := newID("chg")
		how := fmt.Sprintf("%d.%02d%% a year, %s through %s", x.Bps/100, x.Bps%100, x.From, t.Today)
		why := "Interest under our contract."
		if l[0].InterestBps == 0 {
			why = "Interest on a late payment by a public entity: the prime rate and one percent."
		}
		if err := t.exec(`INSERT INTO charges (agency_id, charge_id, facility_id, kind, service_date, patient, lines, cents, why, laws, contract_id, made_at) VALUES ($1,$2,$3,'interest',$4,'',$5,$6,$7,$8,'',$9)`,
			agency, c, l[0].FacilityID, t.Today, mustJSON([]Line{{fmt.Sprintf("Interest on invoice %d", l[0].Number), how, cents}}), cents, why, interestLaw(l[0].InterestBps == 0), t.Now); err != nil {
			return err
		}
		for charge, p := range x.perCharge {
			if p[0] > p[1] {
				if err := t.exec("INSERT INTO interest_booked VALUES ($1,$2,$3,$4,$5)", agency, charge, t.Today, p[0]-p[1], c); err != nil {
					return err
				}
			}
		}
		return t.log(w.Name, "interest.booked", id, map[string]int64{"amount_cents": cents})
	})
}

func interestLaw(public bool) []byte {
	if public {
		return []byte(`[{"cite":"Texas Government Code 2251.021 and 2251.025","link":"https://tcss.legis.texas.gov/resources/gv/pdf/gv.2251.pdf"}]`)
	}
	return []byte("[]")
}
