// Package books reads the joined program's books and patient billing's: who somebody is, what happened to each of
// their trips, and which claims an insurer has not answered. It only reads.
package books

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Agency is one agency as the joined program's setup.json has it.
type Agency struct {
	AgencyID string  `json:"agency_id"`
	Name     string  `json:"name"`
	Phone    string  `json:"phone"`
	Zone     string  `json:"timezone"`
	NPI      string  `json:"npi"`
	TaxID    string  `json:"tax_id"`
	Address  string  `json:"address"`
	Payers   []Payer `json:"-"`
}

// Payer is one insurer of an agency.
type Payer struct {
	ID, Name, Kind, Number      string // Number is its number at the clearinghouse
	PayDays, AppealDays, FileIn int
}

// Key names an insurer the same way for every agency, so that one phone call can serve them all.
func (p Payer) Key() string {
	if p.Number != "" {
		return p.Number
	}
	return strings.ToLower(strings.Join(strings.Fields(p.Name), "-"))
}

// Entry is what a caller can be found by, for one trip.
type Entry struct {
	AgencyID, TripID, ClaimID, Person string
	Last, First, Born, Day            string
	Phones, Numbers                   []string // Numbers: claims, bills and member numbers
}

// Person is somebody with all their trips at one agency.
type Person struct {
	AgencyID, Key            string
	Last, First, Born        string
	Street, City, State, Zip string
	Phones, Members          []string
	Language                 string
	Died                     bool
	Guardian, Estate         string // who may act for them, as patient billing knows it
	Trips                    []Trip
}

// Trip is one ride and its money.
type Trip struct {
	TripID    string `json:"trip_id"`
	ClaimID   string `json:"claim_id"`
	Day       string `json:"service_date"`
	From      string `json:"from"`
	To        string `json:"to"`
	Stage     string `json:"stage"`
	Outcome   string `json:"outcome,omitempty"`
	Emergency bool   `json:"emergency"`
	Lines     []Line `json:"lines"`
	Moves     []Move `json:"-"`
	Money     Money  `json:"money"`
	Claims    []Sent `json:"claims"`
	Order     []string
	Bill      *Bill `json:"bill"`
	Asks      []Ask `json:"questions"`
}

// Line is one thing the agency charged for.
type Line struct {
	Code   string `json:"code"`
	Tenths int64  `json:"tenths"` // miles in tenths, or 10 for one
	Cents  int64  `json:"cents"`
}

// Money is where the charge went. The parts add up to the charge.
type Money struct {
	Charged     int64 `json:"charged_cents"`
	Insurers    int64 `json:"insurers_paid_cents"`
	Patient     int64 `json:"patient_paid_cents"`
	Contract    int64 `json:"taken_off_cents"`
	WrittenOff  int64 `json:"written_off_cents"`
	Collections int64 `json:"collections_cents"`
	Other       int64 `json:"other_cents"`
	Open        int64 `json:"open_cents"`
}

// Move is one payment by an insurer, money it took back, or money we gave back.
type Move struct {
	Payer, On  string
	Cents      int64
	Deductible int64 // what the insurer says is the patient's, by reason
	Coins      int64
	Copay      int64
	NotCovered int64
	Number     string // the insurer's own claim number
	Check      string
	GivenBack  bool // we returned it
}

// Sent is a claim to one insurer.
type Sent struct {
	FilingID   string `json:"filing_id"`
	PayerID    string `json:"payer_id"`
	Payer      string `json:"payer"`
	PayerKey   string `json:"payer_key"`
	Status     string `json:"status"`
	SentOn     string `json:"sent_on"`
	AcceptedOn string `json:"accepted_on"`
	Result     string `json:"result"` // paid, denied, or empty
	AnsweredOn string `json:"answered_on"`
	Denial     string `json:"denial"`
}

// Bill is what patient billing asks of the patient for one trip.
type Bill struct {
	Status      string  `json:"status"`
	To          string  `json:"bill_to"`
	Open        int64   `json:"open_cents"`
	Paid        int64   `json:"paid_cents"`
	Forgiven    int64   `json:"forgiven_cents"`
	First       string  `json:"first_statement_on"`
	Last        string  `json:"last_statement_on"`
	Due         string  `json:"due_on"`
	Sent        int     `json:"statements_sent"`
	Pauses      []Pause `json:"pauses"`
	PlanMonths  int     `json:"plan_months"`
	PlanNext    string  `json:"plan_next_on"`
	PlanAmount  int64   `json:"plan_next_cents"`
	Waiting     []Wait  `json:"requests"`
	Code        string  `json:"-"` // the code on the bill opens it on the website, so it never leaves this program
	Responsible string  `json:"-"`
}

// Pause is why nobody is billed just now.
type Pause struct {
	Reason string `json:"reason"`
	Since  string `json:"since"`
}

// Wait is something the patient asked for that is not answered yet.
type Wait struct {
	Kind string `json:"kind"`
	On   string `json:"on"`
}

// Ask is an open question about a trip.
type Ask struct {
	Code  string `json:"code"`
	Why   string `json:"why"`
	Since string `json:"since"`
}

// Quiet is a claim that an insurer should be phoned about.
type Quiet struct {
	AgencyID, FilingID, TripID, ClaimID string
	Payer                               Payer
	Last, First, Born, Member           string
	Day, From, To                       string
	Cents                               int64
	SentOn, AcceptedOn, Accepted        string // Accepted is how the insurer itself said that it has the claim
	Replaces                            string // the insurer's number of the claim this one replaces
	Status                              string
	Approval                            string
	Lines                               []Line
	Diagnoses                           []string
	FileBy                              string
	Why                                 string
}

// Books is where a call's facts come from: the joined program, or made-up ones for a try.
type Books interface {
	Agencies() []Agency
	// Count is how many trips an agency has, so that one that slipped by is missed.
	Count(ctx context.Context, agency string) (int, error)
	// Changed gives entries of trips that changed since then, and the moment to ask from next time. A trip without a
	// patient yet has an entry without a name.
	Changed(ctx context.Context, agency string, since time.Time, f func([]Entry) error) (time.Time, error)
	Person(ctx context.Context, agency string, trips []string) (*Person, error)
	Quiet(ctx context.Context, agency, today string) ([]Quiet, error)
	// Answered says which of these claims have an answer or are gone, so that nobody phones about them.
	Answered(ctx context.Context, agency string, filings []string) (map[string]bool, error)
}

// Joined is the joined program (app) with patient billing in the same database.
type Joined struct {
	DB   *pgxpool.Pool
	File string // its setup.json
}

// Open connects with a login that may read.
func Open(ctx context.Context, dsn, file string) (*Joined, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return &Joined{db, file}, nil
}

// Agencies reads setup.json again each time, because agencies are added while this runs.
func (j *Joined) Agencies() []Agency {
	list, err := Setup(j.File)
	if err != nil {
		return nil
	}
	return list
}

// Setup reads the agencies and their insurers.
func Setup(file string) ([]Agency, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var in struct {
		Agencies []struct {
			AgencyID string `json:"agency_id"`
			Phone    string `json:"phone"`
			Zone     string `json:"timezone"`
			Billing  struct {
				Name    string  `json:"name"`
				NPI     string  `json:"npi"`
				TaxID   string  `json:"tax_id"`
				Address address `json:"address"`
			} `json:"billing"`
			Payers []struct {
				ID     string `json:"payer_id"`
				Name   string `json:"name"`
				Kind   string `json:"kind"`
				Number string `json:"office_ally_payer_id"`
				Pay    int    `json:"pay_days"`
				Appeal int    `json:"appeal_days"`
				File   int    `json:"filing_days"`
			} `json:"payers"`
		} `json:"agencies"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	out := []Agency{}
	for _, a := range in.Agencies {
		x := Agency{AgencyID: a.AgencyID, Name: a.Billing.Name, Phone: a.Phone, Zone: a.Zone, NPI: a.Billing.NPI, TaxID: a.Billing.TaxID, Address: a.Billing.Address.line()}
		for _, p := range a.Payers {
			x.Payers = append(x.Payers, Payer{p.ID, p.Name, p.Kind, p.Number, p.Pay, p.Appeal, p.File})
		}
		out = append(out, x)
	}
	return out, nil
}

type address struct {
	Street string `json:"street"`
	Line1  string `json:"line1"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

func (a address) line() string {
	s := a.Street + a.Line1
	if s == "" {
		return ""
	}
	return s + ", " + a.City + ", " + a.State + " " + a.Zip
}

func (j *Joined) agency(id string) *Agency {
	for _, a := range j.Agencies() {
		if a.AgencyID == id {
			return &a
		}
	}
	return nil
}

func (a *Agency) payer(id string) Payer {
	for _, p := range a.Payers {
		if p.ID == id {
			return p
		}
	}
	return Payer{ID: id, Name: id}
}

// read runs f in one look at the books, as one agency: the books show each agency only to who names it.
func (j *Joined) read(ctx context.Context, agency string, f func(pgx.Tx) error) error {
	ctx, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	return pgx.BeginTxFunc(ctx, j.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
			return err
		}
		return f(tx)
	})
}

// who is the patient as the books know them best: what the bill says, then the insurer, then the chart.
const who = `CROSS JOIN LATERAL (SELECT t.record#>'{chart,doc,patient}' AS c, t.record#>'{coverage,covers,0}' AS v, t.record#>'{bill,patient}' AS b) p
	CROSS JOIN LATERAL (SELECT coalesce(nullif(b->>'last_name',''), nullif(v->>'last_name',''), nullif(c->>'last_name',''), '') AS last,
		coalesce(nullif(b->>'first_name',''), nullif(v->>'first_name',''), nullif(c->>'first_name',''), '') AS first,
		coalesce(nullif(b->>'date_of_birth',''), nullif(v->>'birth_date',''), nullif(c->>'birth_date',''), '') AS born) n`

const changed = `SELECT t.trip_id, t.claim_id, t.person, n.last, n.first, n.born, coalesce(t.service_date::text, t.record#>>'{booking,service_date}', ''),
	ARRAY(SELECT DISTINCT x FROM unnest(ARRAY[c->>'phone', b->>'phone', a.phone]) x WHERE x <> ''),
	ARRAY(SELECT DISTINCT x FROM (SELECT filing_id FROM app.filings f WHERE f.agency_id = t.agency_id AND f.trip_id = t.trip_id UNION ALL SELECT v->>'member_id' UNION ALL SELECT t.record#>>'{chart,doc,coverage,member_id}' UNION ALL SELECT code FROM patients.bill_codes k WHERE k.agency_id = t.agency_id AND k.trip_id = t.trip_id) q(x) WHERE x <> '')
	FROM app.trips t ` + who + ` LEFT JOIN patients.accounts a ON a.agency_id = t.agency_id AND a.trip_id = t.trip_id
	WHERE t.agency_id = $1 AND t.trip_id = ANY($2)`

// Count counts an agency's trips.
func (j *Joined) Count(ctx context.Context, agency string) (n int, err error) {
	err = j.read(ctx, agency, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM app.trips WHERE agency_id = $1", agency).Scan(&n)
	})
	return n, err
}

// Changed gives entries of the trips with a step since then. Every change of a trip writes a step.
func (j *Joined) Changed(ctx context.Context, agency string, since time.Time, f func([]Entry) error) (next time.Time, err error) {
	var ids []string
	// A step is dated when it is made and seen when it is saved, so a long one can come late.
	next = time.Now().Add(-5 * time.Minute)
	if err := j.read(ctx, agency, func(tx pgx.Tx) error {
		q := "SELECT trip_id FROM app.trips WHERE agency_id = $1 ORDER BY trip_id"
		args := []any{agency}
		if !since.IsZero() {
			q, args = "SELECT DISTINCT trip_id FROM app.steps WHERE agency_id = $1 AND saved_at >= $2 ORDER BY trip_id", append(args, since)
		}
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		return since, err
	}
	for len(ids) > 0 {
		n := min(1000, len(ids))
		list := []Entry{}
		if err := j.read(ctx, agency, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, changed, agency, ids[:n])
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				e := Entry{AgencyID: agency}
				if err := rows.Scan(&e.TripID, &e.ClaimID, &e.Person, &e.Last, &e.First, &e.Born, &e.Day, &e.Phones, &e.Numbers); err != nil {
					return err
				}
				e.Phones = phones(e.Phones)
				list = append(list, e)
			}
			return rows.Err()
		}); err != nil {
			return since, err
		}
		if err := f(list); err != nil {
			return since, err
		}
		ids = ids[n:]
	}
	return next, nil
}

// ErrGone means that the trips are not in the books.
var ErrGone = errors.New("these trips are not in the books")

const trip = `SELECT t.trip_id, t.claim_id, t.person, coalesce(t.service_date::text, ''), t.stage, t.outcome, coalesce((t.record->>'emergency')::boolean, false),
	n.last, n.first, n.born, coalesce(b->'address', jsonb_build_object('street', c->>'address', 'city', c->>'home_city', 'state', c->>'home_state', 'zip', c->>'home_zip')),
	ARRAY(SELECT DISTINCT x FROM unnest(ARRAY[c->>'phone', b->>'phone']) x WHERE x <> ''),
	ARRAY(SELECT DISTINCT x FROM (SELECT z->>'member_id' FROM jsonb_array_elements(CASE jsonb_typeof(t.record#>'{coverage,covers}') WHEN 'array' THEN t.record#>'{coverage,covers}' ELSE '[]' END) z UNION ALL SELECT t.record#>>'{chart,doc,coverage,member_id}') q(x) WHERE x <> ''),
	coalesce(b->>'language', ''), coalesce(b->>'deceased_on', '') <> '',
	coalesce(t.record->'lines', '[]'), coalesce(t.record->'order', '[]'),
	coalesce(nullif(t.record#>>'{chart,doc,transport,pickup_name}', ''), t.record#>>'{booking,origin_name}', ''),
	coalesce(nullif(t.record#>>'{chart,doc,transport,destination_name}', ''), t.record#>>'{booking,destination_name}', '')
	FROM app.trips t ` + who + ` WHERE t.agency_id = $1 AND t.trip_id = ANY($2) ORDER BY t.service_date DESC NULLS LAST, t.trip_id DESC`

// Person reads somebody with these trips. The newest trip says how they are called and where they live.
func (j *Joined) Person(ctx context.Context, agency string, trips []string) (*Person, error) {
	a := j.agency(agency)
	if a == nil {
		return nil, ErrGone
	}
	p := &Person{AgencyID: agency}
	at := map[string]*Trip{}
	err := j.read(ctx, agency, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, trip, agency, trips)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Trip
			var person, last, first, born, lang string
			var home address
			var tel, members []string
			var died bool
			var lines []struct {
				Code   string `json:"code"`
				Cents  int64  `json:"charge_cents"`
				Tenths int64  `json:"units_tenths"`
			}
			if err := rows.Scan(&t.TripID, &t.ClaimID, &person, &t.Day, &t.Stage, &t.Outcome, &t.Emergency, &last, &first, &born, &home, &tel, &members, &lang, &died, &lines, &t.Order, &t.From, &t.To); err != nil {
				return err
			}
			for _, l := range lines {
				t.Lines = append(t.Lines, Line{l.Code, l.Tenths, l.Cents})
			}
			if p.Last == "" {
				p.Key, p.Last, p.First, p.Born, p.Language = person, last, first, born, lang
				p.Street, p.City, p.State, p.Zip = home.Street+home.Line1, home.City, home.State, home.Zip
			}
			p.Died = p.Died || died
			p.Phones, p.Members = union(p.Phones, phones(tel)), union(p.Members, members)
			t.Claims, t.Asks = []Sent{}, []Ask{}
			p.Trips = append(p.Trips, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(p.Trips) == 0 {
			return ErrGone
		}
		for i := range p.Trips {
			at[p.Trips[i].TripID] = &p.Trips[i]
		}
		for _, f := range []func(context.Context, pgx.Tx, *Agency, []string, map[string]*Trip) error{money, shares, sent, asks} {
			if err := f(ctx, tx, a, trips, at); err != nil {
				return err
			}
		}
		return bills(ctx, tx, a, p, trips, at)
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Digits is a phone number as its last ten digits, so that two ways to write one number are the same.
func Digits(s string) string {
	d := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
	return d[max(0, len(d)-10):]
}

func phones(list []string) (out []string) {
	for _, x := range list {
		if d := Digits(x); d != "" {
			out = union(out, []string{d})
		}
	}
	return out
}

func union(a, b []string) []string {
	for _, x := range b {
		there := false
		for _, y := range a {
			there = there || x == y
		}
		if !there {
			a = append(a, x)
		}
	}
	return a
}

// each reads rows into v and calls f after each.
func each(rows pgx.Rows, err error, f func() error, v ...any) error {
	if err != nil {
		return err
	}
	_, err = pgx.ForEachRow(rows, v, f)
	return err
}

// money reads the ledger, so that what is said adds up to what is booked. The payment files say less: they know nothing
// of money that was paid twice and given back.
func money(ctx context.Context, tx pgx.Tx, _ *Agency, trips []string, at map[string]*Trip) error {
	var id, kind, memo, on, account string
	var cents int64
	rows, err := tx.Query(ctx, `SELECT e.trip_id, x.kind, x.memo, x.date::text, e.account, sum(e.cents)::bigint FROM app.entries e JOIN app.txns x USING (agency_id, txn_id)
		WHERE e.agency_id = current_setting('app.agency_id') AND e.trip_id = ANY($1) GROUP BY 1, 2, 3, 4, 5 HAVING sum(e.cents) <> 0 ORDER BY 4, min(x.txn_id)`, trips)
	return each(rows, err, func() error {
		t := at[id]
		m := &t.Money
		payer, check, _ := strings.Cut(memo, " ")
		switch account {
		case "charges":
			m.Charged -= cents
		case "owed":
			m.Open += cents
		case "contractual":
			m.Contract += cents
		case "written_off":
			if kind == "refund_after_review" { // money that went back to an insurer. Nobody was forgiven anything
				m.Contract += cents
			} else {
				m.WrittenOff += cents
			}
		case "collections":
			m.Collections += cents
		case "card_payments":
			m.Patient += cents
		case "payer_cash_due", "bank":
			m.Insurers += cents
			if cents < 0 && strings.HasPrefix(kind, "refund") {
				t.Moves = append(t.Moves, Move{Payer: payer, On: on, Cents: cents, GivenBack: true})
			} else {
				t.Moves = append(t.Moves, Move{Payer: payer, On: on, Cents: cents, Check: check})
			}
		default:
			m.Other += cents
		}
		return nil
	}, &id, &kind, &memo, &on, &account, &cents)
}

// shares adds what each insurer said is the patient's part.
func shares(ctx context.Context, tx pgx.Tx, _ *Agency, trips []string, at map[string]*Trip) error {
	var id string
	var body struct {
		Payer  string `json:"payer_id"`
		Date   string `json:"date"`
		Trace  string `json:"trace"`
		Number string `json:"payer_claim_number"`
		Adj    []struct {
			Group  string `json:"group"`
			Reason string `json:"reason"`
			Cents  int64  `json:"amount_cents"`
		} `json:"adjustments"`
	}
	rows, err := tx.Query(ctx, "SELECT trip_id, body FROM app.postings WHERE agency_id = current_setting('app.agency_id') AND trip_id = ANY($1) ORDER BY seq", trips)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		body.Adj, body.Number = nil, ""
		if err := rows.Scan(&id, &body); err != nil {
			return err
		}
		t := at[id]
		var m *Move
		for i := range t.Moves {
			if x := &t.Moves[i]; x.Payer == body.Payer && x.Check == body.Trace && !x.GivenBack {
				m = x
			}
		}
		if m == nil { // an answer without money, such as one that leaves everything to the deductible
			t.Moves = append(t.Moves, Move{Payer: body.Payer, On: body.Date, Check: body.Trace})
			m = &t.Moves[len(t.Moves)-1]
		}
		m.Number = body.Number
		for _, a := range body.Adj {
			switch {
			case a.Group != "PR":
			case a.Reason == "1":
				m.Deductible += a.Cents
			case a.Reason == "2":
				m.Coins += a.Cents
			case a.Reason == "3":
				m.Copay += a.Cents
			default:
				m.NotCovered += a.Cents
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range at {
		slices.SortStableFunc(t.Moves, func(a, b Move) int { return cmp.Compare(a.On, b.On) })
	}
	return nil
}

func sent(ctx context.Context, tx pgx.Tx, a *Agency, trips []string, at map[string]*Trip) error {
	var id string
	var s Sent
	rows, err := tx.Query(ctx, `SELECT trip_id, filing_id, payer_id, status, coalesce(sent_on::text, ''), coalesce(accepted_on::text, ''), coalesce(answer->>'result', ''), coalesce(answer->>'answered_on', ''), coalesce(answer->>'denial_text', '')
		FROM app.filings WHERE agency_id = $1 AND trip_id = ANY($2) AND status NOT IN ('replaced', 'given_up') ORDER BY cover, attempt, filing_id`, a.AgencyID, trips)
	return each(rows, err, func() error {
		p := a.payer(s.PayerID)
		s.Payer, s.PayerKey = p.Name, p.Key()
		at[id].Claims = append(at[id].Claims, s)
		return nil
	}, &id, &s.FilingID, &s.PayerID, &s.Status, &s.SentOn, &s.AcceptedOn, &s.Result, &s.AnsweredOn, &s.Denial)
}

func asks(ctx context.Context, tx pgx.Tx, a *Agency, trips []string, at map[string]*Trip) error {
	var id string
	var q Ask
	var since time.Time
	rows, err := tx.Query(ctx, "SELECT trip_id, code, why, opened_at FROM app.asks WHERE agency_id = $1 AND trip_id = ANY($2) AND closed_at IS NULL ORDER BY opened_at", a.AgencyID, trips)
	return each(rows, err, func() error {
		q.Since = since.In(zone(a.Zone)).Format(time.DateOnly)
		at[id].Asks = append(at[id].Asks, q)
		return nil
	}, &id, &q.Code, &q.Why, &since)
}

func zone(name string) *time.Location {
	z, err := time.LoadLocation(name)
	if err != nil || name == "" {
		z, _ = time.LoadLocation("America/Chicago")
	}
	return z
}

func bills(ctx context.Context, tx pgx.Tx, a *Agency, p *Person, trips []string, at map[string]*Trip) error {
	var id, phone, guardian, estate, lang string
	var home address
	var b Bill
	rows, err := tx.Query(ctx, `SELECT a.trip_id, a.status, a.bill_to, coalesce(l.open, 0), coalesce(l.paid, 0), coalesce(l.gone, 0), coalesce(a.first_statement_on::text, ''), coalesce(a.last_statement_on::text, ''), coalesce(a.due_on::text, ''), a.statements_sent,
		a.phone, a.guardian_name, a.estate_rep, a.language, a.address, coalesce(k.code, ''), coalesce(n.months, 0), coalesce(i.due, ''), coalesce(i.cents, 0)
		FROM patients.accounts a
		LEFT JOIN LATERAL (SELECT sum(amount_cents)::bigint AS open, -coalesce(sum(amount_cents) FILTER (WHERE kind IN ('payment', 'refund')), 0)::bigint AS paid, -coalesce(sum(amount_cents) FILTER (WHERE kind = 'write_off'), 0)::bigint AS gone FROM patients.ledger l WHERE l.agency_id = a.agency_id AND l.trip_id = a.trip_id) l ON true
		LEFT JOIN patients.bill_codes k ON k.agency_id = a.agency_id AND k.trip_id = a.trip_id
		LEFT JOIN patients.plans n ON n.agency_id = a.agency_id AND n.trip_id = a.trip_id AND n.status = 'active'
		LEFT JOIN LATERAL (SELECT due_on::text AS due, amount_cents - paid_cents AS cents FROM patients.installments i WHERE i.plan_id = n.plan_id AND paid_cents < amount_cents ORDER BY number LIMIT 1) i ON true
		WHERE a.agency_id = $1 AND a.trip_id = ANY($2) ORDER BY a.date_of_service DESC`, a.AgencyID, trips)
	newest := true
	if err := each(rows, err, func() error {
		x := b
		x.Pauses, x.Waiting = []Pause{}, []Wait{}
		at[id].Bill = &x
		if phone != "" {
			p.Phones = union(p.Phones, phones([]string{phone}))
		}
		if newest { // what the patient told billing since counts more than the chart
			if home.Line1 != "" {
				p.Street, p.City, p.State, p.Zip = home.Line1, home.City, home.State, home.Zip
			}
			p.Language, newest = lang, false
		}
		if p.Guardian == "" {
			p.Guardian = guardian
		}
		if p.Estate == "" {
			p.Estate = estate
		}
		home = address{}
		return nil
	}, &id, &b.Status, &b.To, &b.Open, &b.Paid, &b.Forgiven, &b.First, &b.Last, &b.Due, &b.Sent, &phone, &guardian, &estate, &lang, &home, &b.Code, &b.PlanMonths, &b.PlanNext, &b.PlanAmount); err != nil {
		return err
	}
	var w Pause
	rows, err = tx.Query(ctx, "SELECT trip_id, reason, opened_on::text FROM patients.pauses WHERE agency_id = $1 AND trip_id = ANY($2) AND closed_on IS NULL ORDER BY opened_on", a.AgencyID, trips)
	if err := each(rows, err, func() error {
		if b := at[id].Bill; b != nil {
			b.Pauses = append(b.Pauses, w)
		}
		p.Died = p.Died || w.Reason == "death"
		return nil
	}, &id, &w.Reason, &w.Since); err != nil {
		return err
	}
	var q Wait
	rows, err = tx.Query(ctx, "SELECT trip_id, kind, (created_at AT TIME ZONE $3)::date::text FROM patients.requests WHERE agency_id = $1 AND trip_id = ANY($2) AND status <> 'done' ORDER BY created_at", a.AgencyID, trips, zone(a.Zone).String())
	return each(rows, err, func() error {
		if b := at[id].Bill; b != nil {
			b.Waiting = append(b.Waiting, q)
		}
		return nil
	}, &id, &q.Kind, &q.On)
}
