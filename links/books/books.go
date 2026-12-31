// Package books reads trips out of the joined program (app) and its patient billing. It
// only reads; the login it is given can not write.
package books

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Agency is what the setup file says that is needed here.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Timezone string `json:"timezone"`
	Billing  struct {
		Name    string `json:"name"`
		Address struct {
			Street, City, State, Zip string
		} `json:"address"`
	} `json:"billing"`
	Phone  string `json:"phone"`
	Payers []struct {
		PayerID      string `json:"payer_id"`
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		OfficeAllyID string `json:"office_ally_payer_id"`
	} `json:"payers"`
}

// Place is one end of a trip.
type Place struct {
	Name, Type, Street, City, State, ZIP string
}

// Payer is one insurer of a trip and what became of its claim.
type Payer struct {
	ID, Name, Kind, MemberID string
	State                    string // open, paid, refused
	Paid                     int64
	Why                      string // not_covered, our_mistake, other
}

// Pause is why patient billing stopped, such as a death.
type Pause struct {
	Reason, Detail, OpenedOn, ClosedOn, Outcome string
}

// On is the day the pause speaks of: the one at the start of its text, or the day it was
// written down.
func (p *Pause) On() string {
	if len(p.Detail) >= 10 {
		if _, err := time.Parse("2006-01-02", p.Detail[:10]); err == nil {
			return p.Detail[:10]
		}
	}
	return p.OpenedOn
}

// Account is the patient's bill for one trip.
type Account struct {
	Balance       int64
	Status        string // open, paid, closed, not_billable, collections
	BillTo        string
	NextStatement string
	Pauses        []Pause
}

// Paused says whether a pause of a kind is open.
func (a *Account) Paused(reasons ...string) bool {
	return slices.ContainsFunc(a.Pauses, func(p Pause) bool {
		return p.ClosedOn == "" && (len(reasons) == 0 || slices.Contains(reasons, p.Reason))
	})
}

// Trip is one trip as billing knows it.
type Trip struct {
	ID, Person, Stage, Outcome, Day string
	Print                           string // changes whenever something about the trip does
	Steps                           int64
	Finished                        bool // the chart is finished
	Carried                         bool // a patient was carried
	Dead                            bool // died in the crew's care
	Last, First, Birth, Sex, Phone  string
	PickedUpAt, ArrivedAt           string
	From, To, Home                  Place
	Emergency, Closest              bool
	Reason, Injury                  string
	Government                      bool // the crew wrote "other government" insurance
	PayerSaid                       string
	Charge, Medicare                int64
	Payers                          []Payer
	NotCovered                      int64 // what no insurance covers, as the last answer says
	Account                         *Account
}

// Books are the joined program's books.
type Books struct {
	DB    *pgxpool.Pool
	setup string
	mu    sync.Mutex
	list  []Agency
}

// Open connects and reads the setup file.
func Open(ctx context.Context, dsn, setup string) (*Books, error) {
	b := &Books{setup: setup}
	if err := b.Reload(); err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 2
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	b.DB = db
	return b, nil
}

// Reload reads the setup file again, for an agency that was added since.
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

// Agencies are those of the setup file.
func (b *Books) Agencies() []Agency {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.list)
}

func (b *Books) read(ctx context.Context, agency string, do func(pgx.Tx) error) error {
	tx, err := b.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
		return err
	}
	return do(tx)
}

// Prints gives a short text for every trip that changes whenever the trip, a claim, the
// patient's bill or a pause does. It opens no chart, so it is quick.
func (b *Books) Prints(ctx context.Context, agency string) (map[string]string, error) {
	out := map[string]string{}
	err := b.read(ctx, agency, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.trip_id, concat_ws('/', t.steps, t.stage, a.status, a.bill_to, l.cents, p.n)
			FROM app.trips t
			LEFT JOIN patients.accounts a USING (agency_id, trip_id)
			LEFT JOIN (SELECT trip_id, sum(amount_cents) AS cents FROM patients.ledger WHERE agency_id = $1 GROUP BY 1) l USING (trip_id)
			LEFT JOIN (SELECT trip_id, count(*) || ':' || count(closed_on) AS n FROM patients.pauses WHERE agency_id = $1 GROUP BY 1) p USING (trip_id)
			WHERE t.agency_id = $1`, agency)
		if err != nil {
			return err
		}
		var id, print string
		_, err = pgx.ForEachRow(rows, []any{&id, &print}, func() error { out[id] = print; return nil })
		return err
	})
	return out, err
}

type code struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

type chart struct {
	Status  string `json:"status"`
	Patient struct {
		Last    string `json:"last_name"`
		First   string `json:"first_name"`
		Birth   string `json:"birth_date"`
		Phone   string `json:"phone"`
		Address string `json:"address"`
		City    string `json:"home_city"`
		State   string `json:"home_state"`
		ZIP     string `json:"home_zip"`
		Sex     *code  `json:"sex"`
	} `json:"patient"`
	Trip struct {
		Mode *code `json:"response_mode"`
	} `json:"trip"`
	Times struct {
		LeftScene string `json:"left_scene"`
		Arrived   string `json:"at_destination"`
	} `json:"times"`
	Coverage struct {
		Method *code  `json:"payment_method"`
		Payer  string `json:"payer_name"`
		Member string `json:"member_id"`
	} `json:"coverage"`
	Situation struct {
		Complaint  string `json:"complaint"`
		Impression *code  `json:"impression"`
		Injury     *code  `json:"possible_injury"`
	} `json:"situation"`
	Transport struct {
		Outcome     *code  `json:"outcome"`
		FinalAcuity *code  `json:"final_acuity"`
		FromType    *code  `json:"pickup_type"`
		FromName    string `json:"pickup_name"`
		FromAddress string `json:"pickup_address"`
		FromCity    string `json:"pickup_city"`
		FromState   string `json:"pickup_state"`
		FromZIP     string `json:"pickup_zip"`
		ToType      *code  `json:"destination_type"`
		ToName      string `json:"destination_name"`
		ToAddress   string `json:"destination_address"`
		ToCity      string `json:"destination_city"`
		ToState     string `json:"destination_state"`
		ToZIP       string `json:"destination_zip"`
		ToWhy       []code `json:"destination_reason"`
	} `json:"transport"`
}

func (c *code) is(of ...string) bool { return c != nil && slices.Contains(of, c.Code) }
func (c *code) label() string {
	if c == nil {
		return ""
	}
	return c.Label
}

// kinds of insurers, as app names them, in the few words other parts use.
func kind(k string) string {
	switch {
	case k == "medicare":
		return "medicare"
	case k == "va":
		return "va"
	case strings.Contains(k, "medicaid"):
		return "medicaid"
	case strings.HasPrefix(k, "workers"):
		return "workers"
	case k == "auto" || strings.HasPrefix(k, "auto_") || strings.Contains(k, "liability") || k == "no_fault":
		return "auto"
	}
	return "plan"
}

// what a payer's reason code says about whose fault a refusal is.
var (
	ours       = []string{"4", "16", "18", "22", "27", "29", "31", "197", "198", "226", "252"}
	notCovered = []string{"96", "204", "50", "256", "119"}
)

const details = `SELECT t.trip_id, t.person, t.stage, t.outcome, coalesce(t.service_date::text, ''), t.steps,
	coalesce(t.record#>'{chart,doc}', 'null'), coalesce(t.record->'order', '[]'), coalesce(t.record->'lines', '[]'), coalesce(t.record->'emergency', 'false'), coalesce(t.record->'fees', '{}'),
	coalesce(t.record#>'{coverage,covers}', '[]') || coalesce(t.record->'added', '[]'),
	coalesce((SELECT jsonb_agg(jsonb_build_object('payer_id', f.payer_id, 'status', f.status, 'result', f.answer->>'result', 'attempt', f.attempt) ORDER BY f.attempt) FROM app.filings f WHERE f.agency_id = t.agency_id AND f.trip_id = t.trip_id), '[]'),
	coalesce((SELECT jsonb_agg(jsonb_build_object('payer_id', p.payer_id, 'paid', p.paid_cents, 'adjustments', p.body->'adjustments') ORDER BY p.seq) FROM app.postings p WHERE p.agency_id = t.agency_id AND p.trip_id = t.trip_id), '[]'),
	(SELECT jsonb_build_object('Status', a.status, 'BillTo', a.bill_to, 'NextStatement', coalesce(a.next_statement_on::text, ''),
		'Balance', coalesce((SELECT sum(l.amount_cents) FROM patients.ledger l WHERE l.agency_id = a.agency_id AND l.trip_id = a.trip_id), 0),
		'Pauses', coalesce((SELECT jsonb_agg(jsonb_build_object('Reason', p.reason, 'Detail', p.detail, 'OpenedOn', p.opened_on::text, 'ClosedOn', coalesce(p.closed_on::text, ''), 'Outcome', coalesce(p.outcome, '')) ORDER BY p.opened_on, p.pause_id) FROM patients.pauses p WHERE p.agency_id = a.agency_id AND p.trip_id = a.trip_id), '[]'))
		FROM patients.accounts a WHERE a.agency_id = t.agency_id AND a.trip_id = t.trip_id)
	FROM app.trips t WHERE t.agency_id = $1 AND `

// Trips opens the trips named.
func (b *Books) Trips(ctx context.Context, agency string, ids []string) ([]*Trip, error) {
	return b.trips(ctx, agency, "t.trip_id = ANY($2) ORDER BY t.trip_id", ids)
}

// Person gives every trip of the people named.
func (b *Books) Person(ctx context.Context, agency string, people []string) ([]*Trip, error) {
	return b.trips(ctx, agency, "t.person = ANY($2) AND t.person <> '' ORDER BY t.trip_id", people)
}

func (b *Books) trips(ctx context.Context, agency, where string, arg any) ([]*Trip, error) {
	all := b.Agencies()
	i := slices.IndexFunc(all, func(a Agency) bool { return a.AgencyID == agency })
	if i < 0 {
		return nil, fmt.Errorf("agency %s is not in the setup", agency)
	}
	var out []*Trip
	err := b.read(ctx, agency, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, details+where, agency, arg)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t := &Trip{}
			var doc, order, lines, emergency, fees, covers, filings, postings, account []byte
			if err := rows.Scan(&t.ID, &t.Person, &t.Stage, &t.Outcome, &t.Day, &t.Steps, &doc, &order, &lines, &emergency, &fees, &covers, &filings, &postings, &account); err != nil {
				return err
			}
			if err := t.fill(&all[i], doc, order, lines, emergency, fees, covers, filings, postings, account); err != nil {
				return fmt.Errorf("trip %s: %w", t.ID, err)
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

func (t *Trip) fill(a *Agency, doc, order, lines, emergency, fees, covers, filings, postings, account []byte) error {
	var c chart
	var ids []string
	var ls []struct {
		Charge int64 `json:"charge_cents"`
	}
	var price map[string]map[string]struct {
		Cents int64 `json:"cents"`
	}
	var cs []struct {
		OfficeAllyID string `json:"office_ally_payer_id"`
		MemberID     string `json:"member_id"`
	}
	var fs []struct {
		PayerID string `json:"payer_id"`
		Status  string `json:"status"`
		Result  string `json:"result"`
	}
	var ps []struct {
		PayerID     string `json:"payer_id"`
		Paid        int64  `json:"paid"`
		Adjustments []struct {
			Group  string `json:"group"`
			Reason string `json:"reason"`
			Cents  int64  `json:"amount_cents"`
		} `json:"adjustments"`
	}
	if err := errors.Join(json.Unmarshal(doc, &c), json.Unmarshal(order, &ids), json.Unmarshal(lines, &ls), json.Unmarshal(emergency, &t.Emergency), json.Unmarshal(fees, &price), json.Unmarshal(covers, &cs), json.Unmarshal(filings, &fs), json.Unmarshal(postings, &ps)); err != nil {
		return err
	}
	if account != nil {
		t.Account = &Account{}
		if err := json.Unmarshal(account, t.Account); err != nil {
			return err
		}
	}
	t.Finished = c.Status == "finished"
	p, r := &c.Patient, &c.Transport
	t.Last, t.First, t.Birth, t.Phone = p.Last, p.First, p.Birth, p.Phone
	switch {
	case p.Sex.is("9919001"):
		t.Sex = "F"
	case p.Sex.is("9919003"):
		t.Sex = "M"
	}
	t.Home = Place{Street: p.Address, City: p.City, State: p.State, ZIP: p.ZIP}
	t.From = Place{r.FromName, r.FromType.label(), r.FromAddress, r.FromCity, r.FromState, r.FromZIP}
	t.To = Place{r.ToName, r.ToType.label(), r.ToAddress, r.ToCity, r.ToState, r.ToZIP}
	t.PickedUpAt, t.ArrivedAt = c.Times.LeftScene, c.Times.Arrived
	t.Carried = t.Finished && r.ToName+r.ToAddress != "" && t.PickedUpAt != "" && t.Outcome != "nobody_transported"
	t.Dead = strings.Contains(strings.ToLower(r.FinalAcuity.label()), "dead") || strings.Contains(strings.ToLower(r.Outcome.label()), "dead")
	t.Emergency = t.Emergency || c.Trip.Mode.is("2223001")
	t.Closest = slices.ContainsFunc(r.ToWhy, func(x code) bool { return x.Code == "4220001" })
	t.Reason = c.Situation.Complaint
	if l := c.Situation.Impression.label(); l != "" && !strings.Contains(strings.ToLower(t.Reason), strings.ToLower(l)) {
		t.Reason = strings.TrimPrefix(t.Reason+"; "+l, "; ")
	}
	t.Government, t.PayerSaid = c.Coverage.Method.is("2601009"), c.Coverage.Payer
	for _, l := range ls {
		t.Charge += l.Charge
	}
	for _, x := range a.Payers {
		if x.Kind == "medicare" {
			for _, f := range price[x.PayerID] {
				t.Medicare += f.Cents
			}
		}
	}
	for _, id := range ids {
		y := Payer{ID: id, State: "open", Kind: "plan", Name: id}
		oa := ""
		for _, x := range a.Payers {
			if x.PayerID == id {
				y.Name, y.Kind, oa = x.Name, kind(x.Kind), x.OfficeAllyID
			}
		}
		for _, x := range cs {
			if x.OfficeAllyID == oa {
				y.MemberID = x.MemberID
			}
		}
		result := ""
		for _, f := range fs {
			if f.PayerID == id && f.Status == "answered" {
				result = f.Result
			} else if f.PayerID == id && f.Status != "replaced" && f.Status != "given_up" {
				result = ""
			}
		}
		for _, x := range ps {
			if x.PayerID != id {
				continue
			}
			y.Paid += x.Paid
			for _, j := range x.Adjustments {
				switch {
				case slices.Contains(ours, j.Reason):
					y.Why = "our_mistake"
				case slices.Contains(notCovered, j.Reason) && y.Why == "":
					y.Why = "not_covered"
				}
			}
		}
		switch {
		case y.Paid > 0:
			y.State, y.Why = "paid", ""
		case result != "":
			y.State = "refused"
			if y.Why == "" {
				y.Why = "other"
			}
		default:
			y.Why = ""
		}
		t.Payers = append(t.Payers, y)
	}
	// What the newest insurer that answered says the patient owes because it is not covered.
	for i := len(t.Payers) - 1; i >= 0 && t.NotCovered == 0; i-- {
		if t.Payers[i].State != "paid" {
			continue
		}
		for _, x := range ps {
			if x.PayerID == t.Payers[i].ID {
				for _, j := range x.Adjustments {
					if j.Group == "PR" && slices.Contains(notCovered, j.Reason) {
						t.NotCovered += j.Cents
					}
				}
			}
		}
		break
	}
	return nil
}

var vet = regexp.MustCompile(`(?i)\bveterans?\b|\bV\.?A\.?\b|\bVAMC\b`)

// VA says whether a name is that of the Department of Veterans Affairs.
func VA(name string) bool { return vet.MatchString(name) }
