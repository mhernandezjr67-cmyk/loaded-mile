// Package books reads everything app keeps for one agency, all as of one moment, and
// changes nothing.
package books

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Payer is an insurer in the agency's settings.
type Payer struct {
	ID           string `json:"payer_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	OfficeAllyID string `json:"office_ally_payer_id"`
}

// Agency is an agency in the settings of app.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Timezone string `json:"timezone"`
	Billing  struct {
		Name string `json:"name"`
	} `json:"billing"`
	Payers []Payer `json:"payers"`
}

// Books are the books of app.
type Books struct {
	DB    *pgxpool.Pool
	setup string
	mu    sync.Mutex
	list  []Agency
}

// Open connects and reads the settings.
func Open(ctx context.Context, dsn, setup string) (*Books, error) {
	b := &Books{setup: setup}
	if err := b.Reload(); err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 3
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	if b.DB, err = pgxpool.NewWithConfig(ctx, cfg); err != nil {
		return nil, err
	}
	return b, nil
}

// Reload reads the settings again, for an agency that was added since.
func (b *Books) Reload() error {
	raw, err := os.ReadFile(b.setup)
	if err != nil {
		return fmt.Errorf("the setup file of app: %w", err)
	}
	var s struct {
		Agencies []Agency `json:"agencies"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return fmt.Errorf("the setup file of app: %w", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.list = s.Agencies
	return nil
}

// Agencies are those in the settings.
func (b *Books) Agencies() []Agency {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.list)
}

// Agency finds one.
func (b *Books) Agency(id string) (*Agency, bool) {
	l := b.Agencies()
	i := slices.IndexFunc(l, func(a Agency) bool { return a.AgencyID == id })
	if i < 0 {
		return nil, false
	}
	return &l[i], true
}

// View is the books as of one moment.
type View struct {
	tx     pgx.Tx
	Agency *Agency
	At     time.Time
	zone   *time.Location
}

// See runs do with everything as it stands at this moment, whatever app does meanwhile.
func (b *Books) See(ctx context.Context, agency string, do func(*View) error) error {
	a, ok := b.Agency(agency)
	if !ok {
		return fmt.Errorf("agency %s is not in the setup", agency)
	}
	zone, err := time.LoadLocation(a.Timezone)
	if err != nil {
		zone = time.UTC
	}
	return pgx.BeginTxFunc(ctx, b.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true), set_config('patients.agency_id', $1, true)", agency); err != nil {
			return err
		}
		v := &View{tx: tx, Agency: a, zone: zone}
		if err := tx.QueryRow(ctx, "SELECT now()").Scan(&v.At); err != nil {
			return err
		}
		return do(v)
	})
}

// Table is one list of the package.
type Table struct {
	Name string
	What string // one sentence for the reader
	Cols []Col
	rows func(ctx context.Context, v *View, out func(...string) error) error
}

// Col is one column with what it means.
type Col struct{ Name, What string }

// Rows gives every row as text.
func (t *Table) Rows(ctx context.Context, v *View, out func(...string) error) error {
	return t.rows(ctx, v, func(c ...string) error {
		if len(c) != len(t.Cols) {
			return fmt.Errorf("%s: a row has %d values for %d columns", t.Name, len(c), len(t.Cols))
		}
		return out(c...)
	})
}

// Dollars writes cents as 1234.56, which every program reads.
func Dollars(c int64) string {
	s := ""
	if c < 0 {
		s, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", s, c/100, c%100)
}

func (v *View) stamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(v.zone).Format("2006-01-02 15:04:05 -0700")
}

func (v *View) payer(id string) string {
	for _, p := range v.Agency.Payers {
		if p.ID == id {
			return p.Name
		}
	}
	return id
}

func (v *View) byOfficeAlly(id string) string {
	for _, p := range v.Agency.Payers {
		if p.OfficeAllyID == id {
			return p.Name
		}
	}
	return id
}

type code struct {
	Code, Label string
}

func (c *code) label() string {
	if c == nil {
		return ""
	}
	return c.Label
}

type chart struct {
	Patient struct {
		Last    string `json:"last_name"`
		First   string `json:"first_name"`
		Middle  string `json:"middle_name"`
		Birth   string `json:"birth_date"`
		Phone   string `json:"phone"`
		Address string `json:"address"`
		City    string `json:"home_city"`
		State   string `json:"home_state"`
		ZIP     string `json:"home_zip"`
		Sex     *code  `json:"sex"`
	} `json:"patient"`
	Trip struct {
		Run  string `json:"run_number"`
		Unit string `json:"unit"`
	} `json:"trip"`
	Times struct {
		LeftScene string `json:"left_scene"`
		Arrived   string `json:"at_destination"`
	} `json:"times"`
	Situation struct {
		Complaint  string `json:"complaint"`
		Impression *code  `json:"impression"`
	} `json:"situation"`
	Transport struct {
		FromName    string `json:"pickup_name"`
		FromAddress string `json:"pickup_address"`
		FromCity    string `json:"pickup_city"`
		FromState   string `json:"pickup_state"`
		FromZIP     string `json:"pickup_zip"`
		ToName      string `json:"destination_name"`
		ToAddress   string `json:"destination_address"`
		ToCity      string `json:"destination_city"`
		ToState     string `json:"destination_state"`
		ToZIP       string `json:"destination_zip"`
	} `json:"transport"`
	Miles json.Number `json:"loaded_miles"`
}

func sex(c *code) string {
	switch {
	case c == nil:
		return ""
	case c.Code == "9919001":
		return "F"
	case c.Code == "9919003":
		return "M"
	}
	return c.Label
}

type line struct {
	Code   string   `json:"code"`
	ID     string   `json:"line_id"`
	Mods   []string `json:"modifiers"`
	Charge int64    `json:"charge_cents"`
	Tenths int64    `json:"units_tenths"`
}

func tenths(n int64) string {
	if n%10 == 0 {
		return strconv.FormatInt(n/10, 10)
	}
	return fmt.Sprintf("%d.%d", n/10, n%10)
}

// Stages are the words for where a trip stands.
var Stages = map[string]string{"waiting_for_chart": "waiting for the chart", "preparing": "being prepared", "in_core": "being billed", "settling": "being settled", "closed": "closed"}

var statuses = map[string]string{"queued": "waiting to go out", "in_file": "in a file", "sent": "sent", "received": "received by the clearinghouse", "at_payer": "at the insurer", "accepted": "accepted by the insurer",
	"refused": "refused before it was read", "needs_person": "waits for a person", "crossed_over": "passed on by the first insurer", "answered": "answered", "replaced": "replaced by a corrected one", "given_up": "given up"}

func c(name, what string) Col { return Col{name, what} }

// each runs a query and gives every row to do.
func (v *View) each(ctx context.Context, sql string, into []any, do func() error, args ...any) error {
	rows, err := v.tx.Query(ctx, sql, append([]any{v.Agency.AgencyID}, args...)...)
	if err != nil {
		return err
	}
	_, err = pgx.ForEachRow(rows, into, do)
	return err
}

// Tables are the lists, in the order they are explained.
var Tables = []*Table{
	{Name: "trips", What: "One line for each trip, with where its money went.", Cols: []Col{
		c("trip_number", "Our number for the trip"), c("claim_number", "Our number for the whole trip in the books"), c("service_date", "The day of the trip"), c("run_number", "The number the crew wrote"), c("unit", "The ambulance"),
		c("patient_number", "The patient, as in patients.csv"), c("patient_last_name", ""), c("patient_first_name", ""), c("patient_birth_date", ""),
		c("status", "Where the trip stands: "+list(Stages)), c("claim_status", "How it ended, when it is closed"), c("emergency", "yes or no"), c("procedure_code", "The code of the ride"), c("miles", "With the patient on board"),
		c("pickup_name", ""), c("pickup_address", ""), c("pickup_city", ""), c("pickup_state", ""), c("pickup_zip", ""), c("picked_up_at", ""),
		c("destination_name", ""), c("destination_address", ""), c("destination_city", ""), c("destination_state", ""), c("destination_zip", ""), c("arrived_at", ""), c("reason", "Why the patient was taken, from the report"),
		c("charge", "What was asked for"), c("insurance_paid", "Less what went back to them"), c("patient_paid", "Less what went back"), c("contractual_adjustment", "What contracts and laws take off"), c("written_off", "Given up"), c("sent_to_collections", ""), c("balance", "Still owed: the charge less the five columns before this one"),
	}, rows: trips},
	{Name: "patients", What: "One line for each patient, with what was known last.", Cols: []Col{
		c("patient_number", ""), c("last_name", ""), c("first_name", ""), c("middle_name", ""), c("birth_date", ""), c("sex", "F or M"), c("phone", ""), c("address", ""), c("city", ""), c("state", ""), c("zip", ""),
		c("insurance_1_name", "Pays first"), c("insurance_1_member_number", ""), c("insurance_2_name", ""), c("insurance_2_member_number", ""), c("insurance_3_name", ""), c("insurance_3_member_number", ""), c("trips", "How many"), c("last_trip_on", ""),
	}, rows: patients},
	{Name: "claims", What: "One line for each claim to one insurer. A claim that was corrected is there once for each time it went out.", Cols: []Col{
		c("claim_number", "The number the insurer sees"), c("trip_number", ""), c("payer_name", ""), c("payer_number", "The insurer's number at the clearinghouse"), c("payer_order", "1 pays first, 2 second"), c("attempt", ""), c("corrected", "yes when it replaces an earlier one"),
		c("status", "One of: "+list(statuses)), c("result", "What the insurer decided"), c("charge", ""), c("queued_at", ""), c("sent_on", ""), c("accepted_on", ""), c("carried_by", "The claim that carries it, when an insurer wants a whole day on one claim"), c("claim_file", "The file it went out in, under files/sent"),
	}, rows: claims},
	{Name: "claim_lines", What: "What was charged on each trip.", Cols: []Col{
		c("trip_number", ""), c("line_number", ""), c("procedure_code", ""), c("modifiers", ""), c("units", ""), c("charge", ""),
	}, rows: lines},
	{Name: "payer_payments", What: "What insurers answered, line by line. The files they came in are under files/received.", Cols: []Col{
		c("payment_number", ""), c("payment_date", ""), c("payer_name", ""), c("check_or_trace_number", ""), c("claim_number", ""), c("trip_number", ""), c("payer_claim_number", ""), c("line_number", ""), c("procedure_code", ""), c("charge", ""), c("paid", "Below zero when money was taken back"),
		c("reasons", "Why the rest was not paid, such as CO-45=12.00. The codes are the national ones"), c("payment_file", ""),
	}, rows: payments},
	{Name: "payments", What: "Everything that made a trip's balance smaller or larger after it was charged, one line each. Another billing program takes in this list, or money.csv, but not both.", Cols: []Col{
		c("entry_number", ""), c("payment_date", ""), c("trip_number", ""), c("claim_number", "Our number for the whole trip in the books, as in trips.csv"), c("paid_by", "insurance or patient, or empty"), c("payer_name", ""), c("check_number", ""), c("kind", "payment, refund, contractual adjustment, write off or sent to collections"), c("amount", "What it takes off the balance. Below zero adds to it"),
	}, rows: posted},
	{Name: "deposits", What: "What the bank showed.", Cols: []Col{c("deposit_number", ""), c("date", ""), c("amount", "Below zero when the bank took money back"), c("check_or_trace_number", "")}, rows: deposits},
	{Name: "money", What: "Every entry in the books. The entries of one entry_number add up to zero.", Cols: []Col{
		c("entry_number", ""), c("date", ""), c("trip_number", ""), c("kind", ""), c("account", "charges, owed, contractual, written_off, collections, card_payments, bank, payer_cash_due (paid by an insurer and not yet in the bank), payer_adjustments"), c("amount", ""), c("note", ""),
	}, rows: money},
	{Name: "patient_bills", What: "One line for each bill to a patient.", Cols: []Col{
		c("trip_number", ""), c("patient_number", ""), c("last_name", ""), c("first_name", ""), c("bill_to", "patient, guardian or estate"), c("status", ""), c("balance", ""), c("statements_sent", ""), c("first_statement_on", ""), c("last_statement_on", ""), c("next_statement_on", ""), c("due_on", ""),
		c("stopped_for", "Why no letters go out now, if so"), c("mail_address", ""), c("phone", ""), c("email", ""), c("language", ""), c("may_be_texted", ""), c("may_be_emailed", ""),
	}, rows: bills},
	{Name: "patient_bill_entries", What: "Everything that changed what a patient owes.", Cols: []Col{c("entry_number", ""), c("trip_number", ""), c("date", ""), c("kind", ""), c("amount", "Below zero makes the bill smaller"), c("note", "")}, rows: billEntries},
	{Name: "payment_plans", What: "Patients who pay by the month, one line for each month.", Cols: []Col{c("plan_number", ""), c("trip_number", ""), c("status", ""), c("month", ""), c("due_on", ""), c("amount", ""), c("paid", "")}, rows: plans},
	{Name: "patient_requests", What: "What patients asked for or told us, and the answer.", Cols: []Col{c("request_number", ""), c("trip_number", ""), c("asked_at", ""), c("kind", ""), c("status", ""), c("words", "As JSON"), c("answer", ""), c("closed_at", "")}, rows: requests},
	{Name: "letters", What: "Every letter to a patient. The letters themselves are under files/letters. The code that opens a bill on the patient page is taken out of them.", Cols: []Col{c("letter_number", ""), c("trip_number", ""), c("date", ""), c("kind", ""), c("channel", "mail, email or text"), c("language", ""), c("status", ""), c("sent_to", ""), c("letter_file", "")}, rows: letters},
	{Name: "questions", What: "What people were asked, and what they answered.", Cols: []Col{
		c("question_number", ""), c("trip_number", ""), c("asked_at", ""), c("about", ""), c("question", ""), c("amount", ""), c("answered_at", "Empty when it is still open"), c("answered_by", ""), c("answer", ""), c("words", ""),
	}, rows: questions},
	{Name: "history", What: "Every step of every trip, in order.", Cols: []Col{c("trip_number", ""), c("step", ""), c("at", ""), c("who", ""), c("what", ""), c("detail", "As JSON")}, rows: history},
	{Name: "still_open", What: "What is not finished on the day of this package.", Cols: []Col{
		c("trip_number", ""), c("service_date", ""), c("what", "claim, patient bill, question or trip"), c("with", "Who has to act or answer"), c("since", ""), c("amount", "What it is about"), c("words", ""),
	}, rows: open},
}

func list(m map[string]string) string {
	var l []string
	for _, x := range m {
		l = append(l, x)
	}
	slices.Sort(l)
	return strings.Join(l, ", ")
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

const chartOf = "coalesce(t.record#>'{chart,doc}', '{}')"

func trips(ctx context.Context, v *View, out func(...string) error) error {
	var id, claim, day, person, stage, outcome string
	var doc, ls, em []byte
	var charge, insurers, patient, contract, off, coll, owed int64
	return v.each(ctx, `SELECT t.trip_id, t.claim_id, coalesce(t.service_date::text, ''), t.person, t.stage, t.outcome, `+chartOf+`, coalesce(t.record->'lines', '[]'), coalesce(t.record->'emergency', 'false'),
			coalesce(m.charge, 0), coalesce(m.insurers, 0), coalesce(m.patient, 0), coalesce(m.contract, 0), coalesce(m.off, 0), coalesce(m.coll, 0), coalesce(m.owed, 0)
		FROM app.trips t LEFT JOIN (SELECT e.trip_id,
				sum(e.cents) FILTER (WHERE x.kind = 'charge')::bigint AS charge,
				-sum(e.cents) FILTER (WHERE x.kind IN ('payer_payment', 'refund_to_payer'))::bigint AS insurers,
				-sum(e.cents) FILTER (WHERE x.kind IN ('patient_payment', 'patient_refund'))::bigint AS patient,
				-sum(e.cents) FILTER (WHERE x.kind = 'terms')::bigint AS contract,
				-sum(e.cents) FILTER (WHERE x.kind NOT IN ('charge', 'payer_payment', 'refund_to_payer', 'patient_payment', 'patient_refund', 'terms', 'collections'))::bigint AS off,
				-sum(e.cents) FILTER (WHERE x.kind = 'collections')::bigint AS coll,
				sum(e.cents)::bigint AS owed
			FROM app.entries e JOIN app.txns x USING (agency_id, txn_id) WHERE e.agency_id = $1 AND e.account = 'owed' GROUP BY 1) m USING (trip_id)
		WHERE t.agency_id = $1 ORDER BY t.service_date, t.trip_id`,
		[]any{&id, &claim, &day, &person, &stage, &outcome, &doc, &ls, &em, &charge, &insurers, &patient, &contract, &off, &coll, &owed}, func() error {
			var d chart
			var l []line
			var e bool
			if err := errors.Join(json.Unmarshal(doc, &d), json.Unmarshal(ls, &l), json.Unmarshal(em, &e)); err != nil {
				return fmt.Errorf("trip %s: %w", id, err)
			}
			hcpcs := ""
			miles := d.Miles.String()
			for _, x := range l {
				switch x.Code {
				case "A0425", "A0435", "A0436":
					miles = tenths(x.Tenths)
				default:
					if hcpcs == "" {
						hcpcs = x.Code
					}
				}
			}
			why := d.Situation.Complaint
			if i := d.Situation.Impression.label(); i != "" {
				why = strings.TrimPrefix(why+"; "+i, "; ")
			}
			p, r := &d.Patient, &d.Transport
			return out(id, claim, day, d.Trip.Run, d.Trip.Unit, person, p.Last, p.First, p.Birth, Stages[stage], strings.ReplaceAll(outcome, "_", " "), yes(e), hcpcs, miles,
				r.FromName, r.FromAddress, r.FromCity, r.FromState, r.FromZIP, d.Times.LeftScene, r.ToName, r.ToAddress, r.ToCity, r.ToState, r.ToZIP, d.Times.Arrived, why,
				Dollars(charge), Dollars(insurers), Dollars(patient), Dollars(contract), Dollars(off), Dollars(coll), Dollars(owed))
		})
}

func patients(ctx context.Context, v *View, out func(...string) error) error {
	var person, last string
	var n int
	var doc, covers []byte
	return v.each(ctx, `SELECT DISTINCT ON (t.person) t.person, `+chartOf+`, coalesce(t.record#>'{coverage,covers}', '[]') || coalesce(t.record->'added', '[]'),
			count(*) OVER (PARTITION BY t.person)::int, coalesce(max(t.service_date) OVER (PARTITION BY t.person)::text, '')
		FROM app.trips t WHERE t.agency_id = $1 AND t.person <> '' ORDER BY t.person, t.service_date DESC NULLS LAST, t.trip_id DESC`,
		[]any{&person, &doc, &covers, &n, &last}, func() error {
			var d chart
			var cs []struct {
				OA     string `json:"office_ally_payer_id"`
				Member string `json:"member_id"`
			}
			if err := errors.Join(json.Unmarshal(doc, &d), json.Unmarshal(covers, &cs)); err != nil {
				return fmt.Errorf("patient %s: %w", person, err)
			}
			ins := make([]string, 6)
			for i := range min(3, len(cs)) {
				ins[2*i], ins[2*i+1] = v.byOfficeAlly(cs[i].OA), cs[i].Member
			}
			p := &d.Patient
			return out(append(append([]string{person, p.Last, p.First, p.Middle, p.Birth, sex(p.Sex), p.Phone, p.Address, p.City, p.State, p.ZIP}, ins...), strconv.Itoa(n), last)...)
		})
}

func claims(ctx context.Context, v *View, out func(...string) error) error {
	var id, trip, payer, freq, status, result, sent, accepted, joined, file string
	var cover, attempt int
	var charge int64
	var queued *time.Time
	return v.each(ctx, `SELECT f.filing_id, f.trip_id, f.payer_id, f.cover, f.attempt, f.frequency, f.status, coalesce(f.answer->>'result', ''), f.charge_cents, f.queued_at, coalesce(f.sent_on::text, ''), coalesce(f.accepted_on::text, ''), f.joined,
			coalesce((SELECT x.name FROM app.files x WHERE x.agency_id = f.agency_id AND (f.filing_id = ANY(x.claims) OR f.joined <> '' AND f.joined = ANY(x.claims)) ORDER BY x.control DESC LIMIT 1), '')
		FROM app.filings f WHERE f.agency_id = $1 ORDER BY f.trip_id, f.cover, f.attempt, f.filing_id`,
		[]any{&id, &trip, &payer, &cover, &attempt, &freq, &status, &result, &charge, &queued, &sent, &accepted, &joined, &file}, func() error {
			oa := ""
			for _, p := range v.Agency.Payers {
				if p.ID == payer {
					oa = p.OfficeAllyID
				}
			}
			return out(id, trip, v.payer(payer), oa, strconv.Itoa(cover+1), strconv.Itoa(attempt), yes(freq == "7"), statuses[status], strings.ReplaceAll(result, "_", " "), Dollars(charge), v.stamp(queued), sent, accepted, joined, file)
		})
}

func lines(ctx context.Context, v *View, out func(...string) error) error {
	var id string
	var ls []byte
	return v.each(ctx, `SELECT t.trip_id, coalesce(t.record->'lines', '[]') FROM app.trips t WHERE t.agency_id = $1 ORDER BY 1`, []any{&id, &ls}, func() error {
		var l []line
		if err := json.Unmarshal(ls, &l); err != nil {
			return fmt.Errorf("trip %s: %w", id, err)
		}
		for _, x := range l {
			if err := out(id, x.ID, x.Code, strings.Join(x.Mods, " "), tenths(x.Tenths), Dollars(x.Charge)); err != nil {
				return err
			}
		}
		return nil
	})
}

func payments(ctx context.Context, v *View, out func(...string) error) error {
	var id, trip, claim, payer, trace string
	var paid int64
	var body []byte
	return v.each(ctx, `SELECT posting_id, trip_id, claim_id, payer_id, trace, paid_cents, body FROM app.postings WHERE agency_id = $1 ORDER BY seq`, []any{&id, &trip, &claim, &payer, &trace, &paid, &body}, func() error {
		var b struct {
			Date    string `json:"date"`
			TripID  string `json:"trip_id"`
			Line    string `json:"line_id"`
			Code    string `json:"paid_code"`
			File    string `json:"file_name"`
			PayerNo string `json:"payer_claim_number"`
			Charge  int64  `json:"charge_cents"`
			Why     []struct {
				Group  string `json:"group"`
				Reason string `json:"reason"`
				Cents  int64  `json:"amount_cents"`
			} `json:"adjustments"`
		}
		if err := json.Unmarshal(body, &b); err != nil {
			return fmt.Errorf("payment %s: %w", id, err)
		}
		var why []string
		for _, x := range b.Why {
			why = append(why, x.Group+"-"+x.Reason+"="+Dollars(x.Cents))
		}
		return out(id, b.Date, v.payer(payer), trace, claim, trip, b.PayerNo, b.Line, b.Code, Dollars(b.Charge), Dollars(paid), strings.Join(why, " "), b.File)
	})
}

func posted(ctx context.Context, v *View, out func(...string) error) error {
	var id, n int64
	var day, trip, claim, kind, memo string
	return v.each(ctx, `SELECT x.txn_id, x.date::text, e.trip_id, coalesce((SELECT t.claim_id FROM app.trips t WHERE t.agency_id = e.agency_id AND t.trip_id = e.trip_id), ''), x.kind, -e.cents, x.memo
		FROM app.entries e JOIN app.txns x USING (agency_id, txn_id) WHERE e.agency_id = $1 AND e.account = 'owed' AND x.kind <> 'charge' ORDER BY x.txn_id`,
		[]any{&id, &day, &trip, &claim, &kind, &n, &memo}, func() error {
			by, payer, check, word := "", "", "", "write off"
			switch kind {
			case "payer_payment", "refund_to_payer":
				p, trace, _ := strings.Cut(memo, " ")
				by, payer, check, word = "insurance", v.payer(p), trace, "payment"
				if kind == "refund_to_payer" {
					word = "refund"
				}
			case "patient_payment":
				by, word = "patient", "payment"
			case "patient_refund":
				by, word = "patient", "refund"
			case "terms":
				by, word = "insurance", "contractual adjustment"
			case "collections":
				word = "sent to collections"
			}
			return out(strconv.FormatInt(id, 10), day, trip, claim, by, payer, check, word, Dollars(n))
		})
}

func deposits(ctx context.Context, v *View, out func(...string) error) error {
	var id, day, trace string
	var n int64
	return v.each(ctx, `SELECT deposit_id, date::text, amount_cents, trace FROM app.deposits WHERE agency_id = $1 ORDER BY date, deposit_id`, []any{&id, &day, &n, &trace}, func() error { return out(id, day, Dollars(n), trace) })
}

func money(ctx context.Context, v *View, out func(...string) error) error {
	var id, n int64
	var day, trip, kind, account, memo string
	return v.each(ctx, `SELECT x.txn_id, x.date::text, coalesce(nullif(e.trip_id, ''), x.trip_id), x.kind, e.account, e.cents, x.memo FROM app.entries e JOIN app.txns x USING (agency_id, txn_id) WHERE e.agency_id = $1 ORDER BY x.txn_id, e.account`,
		[]any{&id, &day, &trip, &kind, &account, &n, &memo}, func() error {
			return out(strconv.FormatInt(id, 10), day, trip, strings.ReplaceAll(kind, "_", " "), account, Dollars(n), memo)
		})
}

func bills(ctx context.Context, v *View, out func(...string) error) error {
	var trip, person, last, first, to, status, one, two, next, due, why, phone, email, lang string
	var bal int64
	var n int
	var text, mail bool
	var addr []byte
	return v.each(ctx, `SELECT a.trip_id, coalesce(t.person, ''), a.last_name, a.first_name, a.bill_to, a.status, coalesce(l.n, 0)::bigint, a.statements_sent, coalesce(a.first_statement_on::text, ''), coalesce(a.last_statement_on::text, ''), coalesce(a.next_statement_on::text, ''), coalesce(a.due_on::text, ''),
			coalesce((SELECT string_agg(replace(p.reason, '_', ' '), ', ' ORDER BY p.opened_on) FROM patients.pauses p WHERE p.agency_id = a.agency_id AND p.trip_id = a.trip_id AND p.closed_on IS NULL), ''), a.address, a.phone, a.email, a.language, a.text_ok AND NOT a.text_stopped, a.email_ok AND NOT a.email_stopped
		FROM patients.accounts a LEFT JOIN app.trips t USING (agency_id, trip_id) LEFT JOIN (SELECT trip_id, sum(amount_cents) AS n FROM patients.ledger WHERE agency_id = $1 GROUP BY 1) l USING (trip_id)
		WHERE a.agency_id = $1 ORDER BY a.trip_id`,
		[]any{&trip, &person, &last, &first, &to, &status, &bal, &n, &one, &two, &next, &due, &why, &addr, &phone, &email, &lang, &text, &mail}, func() error {
			var x struct{ Line1, Line2, City, State, Zip string }
			if err := json.Unmarshal(addr, &x); err != nil {
				return fmt.Errorf("bill of %s: %w", trip, err)
			}
			a := strings.TrimSpace(x.Line1 + " " + x.Line2)
			if a != "" || x.City != "" {
				a = strings.TrimSpace(a + ", " + x.City + ", " + x.State + " " + x.Zip)
			}
			return out(trip, person, last, first, to, strings.ReplaceAll(status, "_", " "), Dollars(bal), strconv.Itoa(n), one, two, next, due, why, a, phone, email, lang, yes(text), yes(mail))
		})
}

func plans(ctx context.Context, v *View, out func(...string) error) error {
	var id, trip, status, due string
	var n int
	var amount, paid int64
	return v.each(ctx, `SELECT p.plan_id, p.trip_id, p.status, i.number, i.due_on::text, i.amount_cents, i.paid_cents FROM patients.plans p JOIN patients.installments i USING (agency_id, plan_id) WHERE p.agency_id = $1 ORDER BY p.created_at, p.plan_id, i.number`,
		[]any{&id, &trip, &status, &n, &due, &amount, &paid}, func() error {
			return out(id, trip, status, strconv.Itoa(n), due, Dollars(amount), Dollars(paid))
		})
}

func requests(ctx context.Context, v *View, out func(...string) error) error {
	var id, trip, kind, status, body, answer string
	var at, closed *time.Time
	return v.each(ctx, `SELECT request_id, trip_id, created_at, kind, status, body::text, answer, closed_at FROM patients.requests WHERE agency_id = $1 ORDER BY created_at, request_id`,
		[]any{&id, &trip, &at, &kind, &status, &body, &answer, &closed}, func() error {
			return out(id, trip, v.stamp(at), strings.ReplaceAll(kind, "_", " "), status, body, answer, v.stamp(closed))
		})
}

const letterFile = "message_id || CASE WHEN body ILIKE '<!doctype%' THEN '.html' ELSE '.txt' END"

func letters(ctx context.Context, v *View, out func(...string) error) error {
	var id, trip, day, kind, channel, lang, status, to, file string
	return v.each(ctx, `SELECT message_id, trip_id, created_on::text, kind, channel, language, status, send_to, `+letterFile+` FROM patients.messages WHERE agency_id = $1 ORDER BY created_at, message_id`,
		[]any{&id, &trip, &day, &kind, &channel, &lang, &status, &to, &file}, func() error {
			return out(id, trip, day, strings.ReplaceAll(kind, "_", " "), channel, lang, strings.ReplaceAll(status, "_", " "), strings.ReplaceAll(to, "\n", ", "), file)
		})
}

func billEntries(ctx context.Context, v *View, out func(...string) error) error {
	var id, n int64
	var trip, kind, note string
	var at *time.Time
	return v.each(ctx, `SELECT entry_id, trip_id, created_at, kind, amount_cents, note FROM patients.ledger WHERE agency_id = $1 ORDER BY entry_id`, []any{&id, &trip, &at, &kind, &n, &note}, func() error {
		return out(strconv.FormatInt(id, 10), trip, v.stamp(at), strings.ReplaceAll(kind, "_", " "), Dollars(n), note)
	})
}

func questions(ctx context.Context, v *View, out func(...string) error) error {
	var id, trip, about, why, by, action, note string
	var n int64
	var opened, closed *time.Time
	return v.each(ctx, `SELECT ask_id, trip_id, opened_at, code, why, amount_cents, closed_at, coalesce(closed_by, ''), coalesce(action, ''), note FROM app.asks WHERE agency_id = $1 ORDER BY opened_at, ask_id`,
		[]any{&id, &trip, &opened, &about, &why, &n, &closed, &by, &action, &note}, func() error {
			amount := ""
			if n != 0 {
				amount = Dollars(n)
			}
			return out(id, trip, v.stamp(opened), strings.ReplaceAll(about, "_", " "), why, amount, v.stamp(closed), by, strings.ReplaceAll(action, "_", " "), note)
		})
}

func history(ctx context.Context, v *View, out func(...string) error) error {
	var trip, who, what, detail string
	var seq int
	var at *time.Time
	return v.each(ctx, `SELECT trip_id, seq, at, who, what, detail::text FROM app.steps WHERE agency_id = $1 ORDER BY trip_id, seq`, []any{&trip, &seq, &at, &who, &what, &detail}, func() error {
		return out(trip, strconv.Itoa(seq), v.stamp(at), who, what, detail)
	})
}

func open(ctx context.Context, v *View, out func(...string) error) error {
	var trip, day, what, with, since, words string
	var n int64
	return v.each(ctx, `WITH l AS (SELECT trip_id, sum(amount_cents)::bigint AS n FROM patients.ledger WHERE agency_id = $1 GROUP BY 1),
		all_of AS (
			SELECT f.trip_id, 'claim' AS what, f.payer_id AS who, coalesce(f.sent_on, f.queued_at::date)::text AS since, f.charge_cents AS n, f.status AS words FROM app.filings f WHERE f.agency_id = $1 AND f.status NOT IN ('answered', 'replaced', 'given_up')
			UNION ALL SELECT a.trip_id, 'patient bill', a.bill_to, coalesce(a.last_statement_on, a.as_of)::text, l.n, a.status FROM patients.accounts a JOIN l USING (trip_id) WHERE a.agency_id = $1 AND a.status = 'open' AND l.n > 0
			UNION ALL SELECT q.trip_id, 'question', 'the billing office', q.opened_at::date::text, q.amount_cents, q.why FROM app.asks q WHERE q.agency_id = $1 AND q.closed_at IS NULL)
		SELECT x.trip_id, coalesce(t.service_date::text, ''), x.what, x.who, x.since, x.n, x.words FROM all_of x LEFT JOIN app.trips t ON t.agency_id = $1 AND t.trip_id = x.trip_id
		UNION ALL SELECT t.trip_id, coalesce(t.service_date::text, ''), 'trip', 'the billing office', t.created_at::date::text, 0, t.stage FROM app.trips t WHERE t.agency_id = $1 AND t.stage <> 'closed' AND NOT EXISTS (SELECT 1 FROM all_of x WHERE x.trip_id = t.trip_id)
		ORDER BY 2, 1, 3, 5`, []any{&trip, &day, &what, &with, &since, &n, &words}, func() error {
		switch what {
		case "claim":
			with, words = v.payer(with), statuses[words]
		case "trip":
			words = Stages[words]
		}
		return out(trip, day, what, with, since, Dollars(n), words)
	})
}

// Sums are the totals of the books, asked for in another way than the lists.
type Sums struct {
	Trips, Claims, Payments, Entries, Steps, Questions, Bills, Sent, Received, Papers, Charts, Patients, Letters int64
	Charge, Owed, Bank, Paid, Balance                                                                            int64 // cents
}

// Sums counts.
func (v *View) Sums(ctx context.Context) (s Sums, err error) {
	err = v.tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM app.trips WHERE agency_id = $1), (SELECT count(*) FROM app.filings WHERE agency_id = $1), (SELECT count(*) FROM app.postings WHERE agency_id = $1), (SELECT count(*) FROM app.entries WHERE agency_id = $1),
		(SELECT count(*) FROM app.steps WHERE agency_id = $1), (SELECT count(*) FROM app.asks WHERE agency_id = $1), (SELECT count(*) FROM patients.accounts WHERE agency_id = $1), (SELECT count(*) FROM app.files WHERE agency_id = $1),
		(SELECT count(*) FROM app.inbox WHERE agency_id = $1), (SELECT count(*) FROM app.papers WHERE agency_id = $1), (SELECT count(*) FROM app.trips WHERE agency_id = $1 AND record#>'{chart,doc}' IS NOT NULL),
		(SELECT count(*) FROM patients.messages WHERE agency_id = $1),
		(SELECT count(DISTINCT person) FROM app.trips WHERE agency_id = $1 AND person <> ''),
		coalesce((SELECT -sum(cents) FROM app.entries WHERE agency_id = $1 AND account = 'charges'), 0)::bigint, coalesce((SELECT sum(cents) FROM app.entries WHERE agency_id = $1 AND account = 'owed'), 0)::bigint,
		coalesce((SELECT sum(cents) FROM app.entries WHERE agency_id = $1 AND account = 'bank'), 0)::bigint, coalesce((SELECT sum(paid_cents) FROM app.postings WHERE agency_id = $1), 0)::bigint,
		coalesce((SELECT sum(amount_cents) FROM patients.ledger WHERE agency_id = $1), 0)::bigint`, v.Agency.AgencyID).
		Scan(&s.Trips, &s.Claims, &s.Payments, &s.Entries, &s.Steps, &s.Questions, &s.Bills, &s.Sent, &s.Received, &s.Papers, &s.Charts, &s.Letters, &s.Patients, &s.Charge, &s.Owed, &s.Bank, &s.Paid, &s.Balance)
	return s, err
}

// Files gives everything that is kept byte for byte: what was sent, what came back, the
// patient reports and the papers. Folder is sent, received, charts, letters or papers.
func (v *View) Files(ctx context.Context, do func(folder, name string, at time.Time, body []byte) error) error {
	var name string
	var body []byte
	var at time.Time
	for _, q := range []struct{ folder, sql string }{
		{"sent", "SELECT name, changed_at, body FROM app.files WHERE agency_id = $1 ORDER BY control"},
		{"received", "SELECT name, received_at, body FROM app.inbox WHERE agency_id = $1 ORDER BY received_at, name"},
		{"charts", "SELECT trip_id || '.json', created_at, convert_to(jsonb_pretty(record#>'{chart,doc}'), 'UTF8') FROM app.trips WHERE agency_id = $1 AND record#>'{chart,doc}' IS NOT NULL ORDER BY trip_id"},
		{"letters", "SELECT " + letterFile + ", created_at, convert_to(regexp_replace(regexp_replace(body, '(<span class=\"code\">)[^<]*', '\\1(taken out)', 'g'), '\\m[0-9A-Z]{5}-[0-9A-Z]{5}\\M', '(taken out)', 'g'), 'UTF8') FROM patients.messages WHERE agency_id = $1 ORDER BY created_at, message_id"},
		{"papers", "SELECT doc_id || '.json', at, convert_to(jsonb_pretty(jsonb_build_object('trip_number', trip_id, 'kind', kind, 'paper', body)), 'UTF8') FROM app.papers WHERE agency_id = $1 ORDER BY doc_id"},
	} {
		if err := v.each(ctx, q.sql, []any{&name, &at, &body}, func() error { return do(q.folder, name, at, body) }); err != nil {
			return fmt.Errorf("%s: %w", q.folder, err)
		}
	}
	return nil
}

// Rest is how much of one kind is not finished.
type Rest struct {
	What  string `json:"what"`
	Count int    `json:"count"`
	Cents int64  `json:"cents"`
}

// OpenNow sums up what is not finished at this moment.
func (b *Books) OpenNow(ctx context.Context, agency string) ([]Rest, error) {
	out := []Rest{}
	err := b.See(ctx, agency, func(v *View) error {
		return open(ctx, v, func(c ...string) error {
			i := slices.IndexFunc(out, func(o Rest) bool { return o.What == c[2] })
			if i < 0 {
				i = len(out)
				out = append(out, Rest{What: c[2]})
			}
			d, _, _ := strings.Cut(c[5], ".")
			n, err := strconv.ParseInt(d+c[5][len(d)+1:], 10, 64)
			out[i].Count++
			out[i].Cents += n
			return err
		})
	})
	return out, err
}
